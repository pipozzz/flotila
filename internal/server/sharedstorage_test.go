package server

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/jackc/pgx/v5"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// sharedTest is a database server as the component has them (TLS and
// Patroni's API in front of the real Postgres of FLOTILA_TEST_POSTGRES), a
// bucket, and a Nomad with nodes.
type sharedTest struct {
	*Server
	ca, caKey, user, pass string
	s3                    string

	mu      sync.Mutex
	nodes   map[string]string // ID -> status
	jobs    map[string]*api.Job
	csi     map[string]*api.CSIVolume          // namespace/id
	objects map[string]bool                    // in the bucket
	allocs  map[string]*api.AllocationListStub // by job
	stopped []string                           // allocations
	forced  int                                // runs of periodic jobs asked for
}

func (x *sharedTest) node(id, status string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.nodes[id] = status; status == "" {
		delete(x.nodes, id)
	}
}

func newSharedTest(t *testing.T) *sharedTest {
	base := os.Getenv("FLOTILA_TEST_POSTGRES")
	if base == "" {
		t.Skip("FLOTILA_TEST_POSTGRES is not set")
	}
	u, _ := url.Parse(base)
	x := &sharedTest{user: u.User.Username(), nodes: map[string]string{}, jobs: map[string]*api.Job{}, csi: map[string]*api.CSIVolume{}}
	x.pass, _ = u.User.Password()
	admin := func(sql string) {
		c, err := pgx.Connect(context.Background(), base)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(context.Background())
		if _, err := c.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	admin("drop database if exists " + sharedfs.Database + " with (force)")
	admin("create database " + sharedfs.Database)
	t.Cleanup(func() { admin("drop database if exists " + sharedfs.Database + " with (force)") })

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(90 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	x.ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	kd, _ := x509.MarshalPKCS8PrivateKey(key)
	x.caKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}))
	tc := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}

	patroni := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cluster" {
			io.WriteString(w, `{"members":[{"name":"g1","host":"127.0.0.1","role":"leader","state":"running"},{"name":"g2","host":"127.0.0.1","role":"sync_standby","state":"streaming","lag":0}]}`)
		}
	}))
	patroni.TLS = tc
	patroni.StartTLS()
	t.Cleanup(patroni.Close)
	pg, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pg.Close() })
	go func() {
		for {
			c, err := pg.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.ReadFull(c, make([]byte, 8))
				c.Write([]byte("S"))
				a := tls.Server(c, tc)
				b, err := net.Dial("tcp", u.Host)
				if err != nil {
					return
				}
				defer b.Close()
				go func() { io.Copy(b, a); b.Close() }()
				io.Copy(a, b)
			}()
		}
	}()
	bucket := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		if r.Method == "GET" { // a page of two
			var page, more string
			for i, k := range slices.Sorted(maps.Keys(x.objects)) {
				if !strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
					continue
				}
				if strings.Count(page, "<Key>") == 2 {
					more = "<IsTruncated>true</IsTruncated><NextContinuationToken>" + strconv.Itoa(i) + "</NextContinuationToken>"
					break
				}
				page += "<Contents><Key>" + k + "</Key></Contents>"
			}
			io.WriteString(w, "<ListBucketResult>"+page+more+"</ListBucketResult>")
			return
		}
		if r.Method == "DELETE" {
			delete(x.objects, strings.TrimPrefix(r.URL.Path, "/volumes/"))
			w.WriteHeader(204)
		}
	}))
	t.Cleanup(bucket.Close)
	x.s3 = bucket.URL

	vars, stop := fakeVars(t)
	t.Cleanup(stop)
	vu, _ := url.Parse(vars.Address())
	rest := httputil.NewSingleHostReverseProxy(vu)
	nomad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		job := func(id string) {
			if j := x.jobs[id]; j != nil {
				json.NewEncoder(w).Encode(j)
			} else {
				http.NotFound(w, r)
			}
		}
		switch p := r.URL.Path; {
		case p == "/v1/status/peers":
			io.WriteString(w, `["10.0.0.1:4647"]`)
		case p == "/v1/nodes":
			l := []*api.NodeListStub{}
			for id, st := range x.nodes {
				l = append(l, &api.NodeListStub{ID: id, Name: "name-" + id, Status: st})
			}
			json.NewEncoder(w).Encode(l)
		case strings.HasPrefix(p, "/v1/node/"):
			id := strings.TrimPrefix(p, "/v1/node/")
			if st := x.nodes[id]; st != "" {
				json.NewEncoder(w).Encode(&api.Node{ID: id, Status: st})
			} else {
				http.Error(w, "node not found", 404)
			}
		case strings.HasPrefix(p, "/v1/plugin/csi/"):
			json.NewEncoder(w).Encode(&api.CSIPlugin{Nodes: map[string]*api.CSIInfo{"a": {Healthy: true}}})
		case p == "/v1/volumes":
			l := []*api.CSIVolumeListStub{}
			for k, v := range x.csi {
				if ns, id, _ := strings.Cut(k, "/"); ns == cmp.Or(r.URL.Query().Get("namespace"), "default") && strings.HasPrefix(id, r.URL.Query().Get("prefix")) {
					l = append(l, &api.CSIVolumeListStub{ID: v.ID, ExternalID: v.ExternalID, PluginID: v.PluginID})
				}
			}
			json.NewEncoder(w).Encode(l)
		case strings.HasPrefix(p, "/v1/volume/csi/"):
			k := cmp.Or(r.URL.Query().Get("namespace"), "default") + "/" + strings.TrimPrefix(p, "/v1/volume/csi/")
			switch {
			case r.Method == "PUT":
				var b api.CSIVolumeRegisterRequest
				json.NewDecoder(r.Body).Decode(&b)
				x.csi[k] = b.Volumes[0]
				io.WriteString(w, "{}")
			case x.csi[k] == nil:
				http.Error(w, "volume not found", 404)
			case r.Method == "DELETE":
				delete(x.csi, k)
				io.WriteString(w, "{}")
			default:
				json.NewEncoder(w).Encode(x.csi[k])
			}
		case p == "/v1/jobs" && r.Method == "GET":
			l := []*api.JobListStub{}
			for id, j := range x.jobs {
				if j.ParentID != nil && strings.HasPrefix(id, r.URL.Query().Get("prefix")) {
					l = append(l, &api.JobListStub{ID: id, ParentID: *j.ParentID, Status: *j.Status, SubmitTime: *j.SubmitTime})
				}
			}
			json.NewEncoder(w).Encode(l)
		case strings.HasPrefix(p, "/v1/allocation/") && strings.HasSuffix(p, "/stop"):
			x.stopped = append(x.stopped, strings.Split(p, "/")[3])
			io.WriteString(w, "{}")
		case strings.HasSuffix(p, "/periodic/force"):
			x.forced++
			io.WriteString(w, "{}")
		case strings.HasSuffix(p, "/allocations"):
			l := []*api.AllocationListStub{}
			if a := x.allocs[strings.TrimSuffix(strings.TrimPrefix(p, "/v1/job/"), "/allocations")]; a != nil {
				l = append(l, a)
			}
			json.NewEncoder(w).Encode(l)
		case p == "/v1/jobs" && r.Method == "PUT":
			var b api.JobRegisterRequest
			json.NewDecoder(r.Body).Decode(&b)
			b.Job.Version = new(uint64)
			x.jobs[*b.Job.ID] = b.Job
			io.WriteString(w, "{}")
		case strings.HasPrefix(p, "/v1/job/") && r.Method == "DELETE":
			delete(x.jobs, strings.TrimPrefix(p, "/v1/job/"))
			io.WriteString(w, "{}")
		case strings.HasPrefix(p, "/v1/job/"):
			job(strings.TrimPrefix(p, "/v1/job/"))
		default:
			x.mu.Unlock()
			rest.ServeHTTP(w, r)
			x.mu.Lock()
		}
	}))
	t.Cleanup(nomad.Close)
	nc, err := api.NewClient(&api.Config{Address: nomad.URL})
	if err != nil {
		t.Fatal(err)
	}
	cp := api.NewServiceJob("flotila", "flotila", "", 50).AddTaskGroup(api.NewTaskGroup("cp", 1).AddTask(api.NewTask("cp", "docker").SetConfig("image", "flotila:1")))
	x.jobs["flotila"] = cp
	x.Server = &Server{nomad: nc, store: store.New(nc)}
	if err := x.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	x.sharedPrimary = func(servers []string, ca string) *sharedfs.Primary {
		p := sharedfs.NewPrimary(servers, func() []byte { return []byte(ca) })
		_, p.PGPort, _ = net.SplitHostPort(pg.Addr().String())
		_, p.APIPort, _ = net.SplitHostPort(patroni.Listener.Addr().String())
		p.Every = 50 * time.Millisecond
		return p
	}
	t.Cleanup(func() {
		x.sharedMu.Lock()
		defer x.sharedMu.Unlock()
		if x.sharedConn != nil {
			x.sharedConn.stop()
		}
	})
	return x
}

func (x *sharedTest) do(t *testing.T, h http.HandlerFunc, method, target string, body any) (int, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, target, strings.NewReader(string(b)))
	if _, after, ok := strings.Cut(r.URL.Path, "/volumes/"); ok {
		r.SetPathValue("name", strings.TrimSuffix(after, "/detach"))
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w.Code, w.Body.String()
}

func (x *sharedTest) body(change ...string) map[string]any {
	b := map[string]any{"servers": []string{"127.0.0.1"}, "user": x.user, "password": x.pass, "ca": x.ca,
		"endpoint": x.s3, "bucket": "volumes", "access_key": "ak-secret", "secret_key": "sk-secret"}
	for i := 0; i < len(change); i += 2 {
		b[change[i]] = change[i+1]
	}
	return b
}

func TestSharedStorage(t *testing.T) {
	x := newSharedTest(t)
	ctx := t.Context()
	get := func() (v sharedStorageView) {
		t.Helper()
		code, out := x.do(t, x.getSharedStorage, "GET", "/api/shared-storage", nil)
		if code != 200 || strings.Contains(out, "-secret") || json.Unmarshal([]byte(out), &v) != nil {
			t.Fatalf("%d %s", code, out)
		}
		return v
	}
	if v := get(); v.Configured {
		t.Fatal("set up from the start")
	}
	if l := x.checkSharedStorageHealth(ctx); len(l) != 0 {
		t.Fatal("a health check without shared storage")
	}
	x.sharedGrantOnce(ctx)
	if err := x.sharedSyncOnce(ctx, time.Now()); err != nil || x.jobs[render.StorageCSIJob] != nil {
		t.Fatalf("the loops did something without a setting: %v", err)
	}

	for _, c := range [][3]string{{"password", "wrong", "signing in"}, {"ca", "x", "ca:"}, {"bucket", "A/B", "bucket"},
		{"endpoint", "http://s3.example.com", "https"}, {"user", "a b", "user"}} {
		if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", x.body(c[0], c[1])); code != 422 || !strings.Contains(out, c[2]) {
			t.Errorf("%s=%s: %d %s", c[0], c[1], code, out)
		}
	}
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", x.body()); code != 200 {
		t.Fatalf("PUT: %d %s", code, out)
	}
	// Kept secrets, and nothing lost by saving twice.
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", x.body("password", "", "ca", "", "secret_key", "", "access_key", "")); code != 200 {
		t.Fatalf("PUT again: %d %s", code, out)
	}

	x.node("a", "ready")
	x.node("b", "ready")
	x.node("c", "down")
	if err := x.sharedSyncOnce(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	job := x.jobs[render.StorageCSIJob]
	if job == nil || job.TaskGroups[0].Tasks[0].Config["image"] != "flotila:1" {
		t.Fatalf("plugin job %+v", job)
	}
	sign := func(id string) *store.StorageNode {
		t.Helper()
		n, err := x.store.GetStorageNode(id)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := sign("c"); n != nil {
		t.Error("a node that is down got a sign-in")
	}
	a := sign("a")
	if a == nil || !a.Ready || a.CA != x.ca || len(a.Servers) != 1 {
		t.Fatalf("node a: %+v", a)
	}
	_, conn, err := x.shared(true)
	if err != nil {
		t.Fatal(err)
	}
	as := func(id string) sharedfs.NodeRecords {
		n := sign(id)
		db, err := sharedfs.Open(ctx, conn.primary, n.Role, n.Password, 2)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return sharedfs.NodeRecords{DB: db}
	}
	na, nb := as("a"), as("b")
	if _, err := na.Mine(ctx); err != nil {
		t.Fatalf("node a cannot sign in: %v", err)
	}
	// A sync cut off before the database knew the node: same password.
	if err := conn.store.RemoveNode(ctx, storageRole("a")); err != nil {
		t.Fatal(err)
	}
	if err := x.sharedSyncOnce(ctx, time.Now()); err != nil || sign("a").Password != a.Password || !sign("a").Ready {
		t.Fatalf("not repaired: %v", err)
	}
	na = as("a")

	// The fence through the server's loop.
	vol, err := conn.store.Ensure(ctx, "shop--prod--web.data-data")
	if err != nil {
		t.Fatal(err)
	}
	holds := func(n sharedfs.NodeRecords) bool {
		t.Helper()
		l, err := n.Mine(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(l) == 1
	}
	na.Want(ctx, vol, "r1", false)
	x.sharedGrantOnce(ctx)
	if !holds(na) {
		t.Fatalf("not granted: %s", x.sharedErr)
	}
	nb.Want(ctx, vol, "r2", false)
	x.sharedGrantOnce(ctx)
	if holds(nb) || !holds(na) {
		t.Fatal("taken from a node that is ready")
	}
	v := get()
	if v.Status != "warn" || !strings.Contains(strings.Join(v.Problems, "|"), "in use on name-a; name-b waits") || !strings.Contains(strings.Join(v.Problems, "|"), "do not mount on name-b") {
		t.Errorf("problems %q", v.Problems)
	}
	if v.DatabaseMS <= 0 || v.S3MS <= 0 || v.S3Error != "" {
		t.Errorf("probe %+v", v.storageProbe)
	}
	keys := func() string {
		x.sharedSeen.at = time.Time{}
		obs, unknown := x.storageObservations()
		out := unknown
		for _, o := range obs {
			out = append(out, o.kind+"/"+o.target)
		}
		return strings.Join(out, " ")
	}
	if k := keys(); !strings.Contains(k, "storage_degraded/mount/b") || !strings.Contains(k, "storage_degraded/volume/"+vol) || strings.Contains(k, "storage_down") {
		t.Errorf("alerts %q", k)
	}
	x.sharedConn.last.S3Error = "403 Forbidden"
	if k := keys(); !strings.Contains(k, "storage_down/s3") {
		t.Errorf("alerts %q", k)
	}
	x.sharedConn.last.S3Error = ""
	if v.Primary != "127.0.0.1" || len(v.Members) != 2 || len(v.Volumes) != 1 || v.CAExpires.IsZero() {
		t.Errorf("view %+v", v)
	}
	if code, out := x.do(t, x.detachSharedVolume, "POST", "/api/shared-storage/volumes/"+vol+"/detach", nil); code != 204 {
		t.Fatalf("detach: %d %s", code, out)
	}
	if holds(na) {
		t.Fatal("detached and still held")
	}
	if v := get(); v.Volumes[0].State != "fencing" || v.Volumes[0].WaitingNodeName != "name-b" || !strings.Contains(strings.Join(v.Problems, "|"), "being taken from name-a") {
		t.Errorf("after the detach %+v %q", v.Volumes, v.Problems)
	}
	x.sharedGrantOnce(ctx)
	if !holds(nb) {
		t.Fatalf("not granted after the detach: %s", x.sharedErr)
	}
	lone, err := conn.store.Ensure(ctx, "shop--prod--web.lone-data")
	if err != nil {
		t.Fatal(err)
	}
	nb.Want(ctx, lone, "r9", false)
	x.sharedGrantOnce(ctx)
	if code, out := x.do(t, x.detachSharedVolume, "POST", "/api/shared-storage/volumes/"+lone+"/detach", nil); code != 204 {
		t.Fatalf("detach: %d %s", code, out)
	}
	if v := get(); !strings.Contains(strings.Join(v.Problems, "|"), lone+" was taken from name-b") {
		t.Errorf("detached with nobody waiting: %q", v.Problems)
	}
	if _, err := conn.db.Exec(ctx, "delete from flotila.volumes where name = $1", lone); err != nil {
		t.Fatal(err)
	}
	if code, _ := x.do(t, x.detachSharedVolume, "POST", "/api/shared-storage/volumes/nope/detach", nil); code != 404 {
		t.Errorf("detach of an unknown volume: %d", code)
	}
	// An app that allows several instances: both nodes hold its volume, but not
	// while it waits for a restore.
	multi, err := conn.store.Ensure(ctx, "shop--prod--files.data-data")
	if err != nil {
		t.Fatal(err)
	}
	files := &app.App{ID: "shop--prod--files", Project: "shop", Environment: "prod", Name: "files", Image: "nginx:1", Services: []app.Service{{Name: "web", Port: 80, Count: 2,
		ConcurrentVolumes: true, Volumes: []app.Volume{{Name: "data", Path: "/data", Storage: "shared"}}}}}
	if err := x.store.Put(files); err != nil {
		t.Fatal(err)
	}
	nb.Want(ctx, multi, "m1", false)
	x.sharedGrantOnce(ctx)
	if _, err := conn.db.Exec(ctx, `create table "`+multi+`".jfs_setting(name text, value text); insert into "`+multi+`".jfs_setting values ('format', '{}')`); err != nil {
		t.Fatal(err)
	}
	mine := func(n sharedfs.NodeRecords) (role string) {
		l, _ := n.Mine(ctx)
		for _, a := range l {
			if a.Name == multi {
				role = a.Role
			}
		}
		return
	}
	files.Restoring = &app.VolumeRestore{Service: "web"}
	if err := x.store.Put(files); err != nil {
		t.Fatal(err)
	}
	na.Want(ctx, multi, "m2", false)
	x.sharedGrantOnce(ctx)
	if mine(na) != "" || mine(nb) == "" {
		t.Fatalf("a restore is not alone: %s", x.sharedErr)
	}
	files.Restoring = nil
	if err := x.store.Put(files); err != nil {
		t.Fatal(err)
	}
	x.sharedGrantOnce(ctx)
	if mine(na) == "" || mine(nb) == "" {
		t.Fatalf("not both: %s", x.sharedErr)
	}
	for _, y := range get().Volumes {
		if y.Name == multi && (len(y.Holders) != 2 || y.Holders[0].NodeName != "name-a" || y.State != "held") {
			t.Errorf("holders %+v", y)
		}
	}
	if code, out := x.do(t, x.detachSharedVolume, "POST", "/api/shared-storage/volumes/"+multi+"/detach?node=a", nil); code != 204 || mine(na) != "" || mine(nb) == "" {
		t.Fatalf("detach of one: %d %s", code, out)
	}
	if err := conn.store.Delete(ctx, multi); err != nil {
		t.Fatal(err)
	}
	if err := conn.store.Destroy(ctx, multi); err != nil {
		t.Fatal(err)
	}
	x.node("b", "down")
	na.Want(ctx, vol, "r3", false)
	x.sharedGrantOnce(ctx)
	if !holds(na) || holds(nb) {
		t.Fatalf("not taken from the lost node: %s", x.sharedErr)
	}

	// Another bucket would leave the volumes behind.
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", x.body("bucket", "other")); code != 409 {
		t.Errorf("bucket changed under a volume: %d %s", code, out)
	}
	if code, out := x.do(t, x.deleteSharedStorage, "DELETE", "/api/shared-storage", nil); code != 409 {
		t.Errorf("removed with a volume: %d %s", code, out)
	}

	// A node that left Nomad loses its access; its volume is free to take.
	x.node("b", "")
	if err := x.sharedSyncOnce(ctx, time.Now()); err != nil || sign("b") != nil {
		t.Fatalf("node b still there: %v", err)
	}
	if known, _ := conn.store.Nodes(ctx); known["b"] != "" || known["a"] == "" {
		t.Errorf("database nodes %v", known)
	}
	x.node("a", "")
	x.node("d", "ready")
	if err := x.sharedSyncOnce(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	nd := as("d")
	nd.Want(ctx, vol, "r4", false)
	x.sharedGrantOnce(ctx)
	if !holds(nd) {
		t.Fatalf("not taken from a removed node: %s", x.sharedErr)
	}

	// A setting that says nothing new keeps the connection.
	if _, again, _ := x.shared(true); again != conn {
		t.Error("connected again without a reason")
	}
	if _, err := conn.db.Exec(ctx, "delete from flotila.volumes"); err != nil {
		t.Fatal(err)
	}
	if code, out := x.do(t, x.deleteSharedStorage, "DELETE", "/api/shared-storage", nil); code != 204 {
		t.Fatalf("DELETE: %d %s", code, out)
	}
	if x.jobs[render.StorageCSIJob] != nil || sign("d") != nil || get().Configured {
		t.Error("something was left behind")
	}
}

// An app's volumes: made once, found again, deleted with their files, and
// never deleted while an app has them.
func TestAppSharedVolumes(t *testing.T) {
	x := newSharedTest(t)
	ctx := t.Context()
	a := &app.App{ID: "shop--prod--blog", Project: "shop", Environment: "prod", Name: "blog", Image: "ghost:6", Services: []app.Service{
		{Name: "web", Port: 80, Count: 1, Volumes: []app.Volume{{Name: "data", Path: "/data", UID: 1000}}}}}
	a.Defaults()
	if x.sharedUsable() {
		t.Fatal("usable before it is set up")
	}
	if _, err := x.ensureSharedVolume(a.VolumeName("web", "data"), 0); err == nil || !strings.Contains(err.Error(), "not set up") {
		t.Fatal(err)
	}
	x.node("a", "ready")
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", x.body()); code != 200 {
		t.Fatalf("%d %s", code, out)
	}
	if !x.sharedUsable() {
		t.Fatal("not usable")
	}
	late := false
	a.DefaultVolumeStorage(nil, func() bool { return x.sharedNow(&late) })
	if late {
		t.Error("late, but usable")
	}
	if err := x.ensureAppVolumes(a); err != nil {
		t.Fatal(err)
	}
	name := "shop--prod--blog.data-data"
	made := x.csi["default/"+name]
	if made == nil || made.Context["uid"] != "1000" || x.csi["flotila-system/flotila-shared-"+made.ExternalID] == nil {
		t.Fatalf("%+v", x.csi)
	}
	if err := x.ensureAppVolumes(a); err != nil || len(x.csi) != 2 {
		t.Fatal(err, x.csi)
	}
	locs, err := x.volumeLocs(a)
	if err != nil || len(locs) != 1 || locs[0].NodeID != "" || locs[0].Shared != "flotila-shared-"+made.ExternalID {
		t.Fatal(locs, err)
	}
	if sizes, err := x.sharedVolumeSizes(); err != nil || len(sizes) != 1 {
		t.Fatal(sizes, err)
	}
	if err := x.store.Put(a); err != nil {
		t.Fatal(err)
	}
	if code, out := x.do(t, x.deleteSharedVolume, "DELETE", "/api/shared-storage/volumes/"+made.ExternalID, nil); code != 409 {
		t.Fatalf("an app's volume: %d %s", code, out)
	}

	// Deleted: the files go an hour later, only this volume's.
	if err := x.deleteAppVolumes(a.ID); err != nil || len(x.csi) != 0 {
		t.Fatal(err, x.csi)
	}
	rec, conn, _ := x.shared(true)
	x.objects = map[string]bool{"other/1": true, made.ExternalID + "x/1": true}
	for i := range 5 {
		x.objects[fmt.Sprintf("%s/chunks/%d", made.ExternalID, i)] = true
	}
	if err := x.purgeSharedVolumes(ctx, rec, conn); err != nil || len(x.objects) != 7 {
		t.Fatal("removed too early:", err, x.objects)
	}
	if _, err := conn.db.Exec(ctx, "update flotila.volumes set deleted_at = now() - interval '2 hours'"); err != nil {
		t.Fatal(err)
	}
	if err := x.purgeSharedVolumes(ctx, rec, conn); err != nil || len(x.objects) != 2 {
		t.Fatal(err, x.objects)
	}
	if n, err := sharedVolumeCount(ctx, rec, conn); err != nil || n != 0 {
		t.Fatal(n, err)
	}

	// Made again: an app that kept its record gets a new, empty one.
	if err := x.ensureAppVolumes(a); err != nil || x.csi["default/"+name].ExternalID == made.ExternalID {
		t.Fatal(err)
	}
	// Removed from the app: no app has it, so it can go by hand.
	a.Services[0].Volumes = nil
	x.store.Put(a)
	if code, out := x.do(t, x.deleteSharedVolume, "DELETE", "/api/shared-storage/volumes/"+x.csi["default/"+name].ExternalID, nil); code != 204 || len(x.csi) != 0 {
		t.Fatalf("%d %s", code, out)
	}
}

func TestVolumeMoveRecord(t *testing.T) {
	a := &app.App{ID: "p--e--n", Services: []app.Service{{Name: "web", Volumes: []app.Volume{{Name: "a", Path: "/a"}}}, {Name: "job", Volumes: []app.Volume{{Name: "a", Path: "/a"}}}}}
	next := withStorage(a, "web", "shared")
	if !next.Services[0].SharedStorage() || next.Services[1].SharedStorage() || a.Services[0].SharedStorage() {
		t.Fatalf("%+v %+v", next.Services, a.Services)
	}
	s := &Server{}
	if code, _ := s.checkVolumeStorage(next, a); code != 422 {
		t.Error("a save moves data:", code)
	}
	a.VolumeMove = &app.VolumeMove{Service: "web", Status: "copying"}
	more := withStorage(a, "web", "node")
	more.Services[0].Volumes = append(more.Services[0].Volumes, app.Volume{Name: "b", Path: "/b"})
	if code, _ := s.checkVolumeStorage(more, a); code != 409 {
		t.Error("volumes changed during a move:", code)
	}
	if code, err := s.checkVolumeStorage(withStorage(a, "web", "node"), a); code != 0 {
		t.Error(code, err)
	}
}

// The copy of the files: registered, its runs recorded, a restore that keeps
// it off until one succeeds, and all of it gone when it is turned off.
func TestStorageCopy(t *testing.T) {
	x := newSharedTest(t)
	x.allocs = map[string]*api.AllocationListStub{}
	ctx := t.Context()
	backup := func(files any) map[string]any {
		b := x.body()
		b["backup"] = map[string]any{"endpoint": x.s3, "bucket": "backups", "access_key": "AK2", "secret_key": "copy-secret", "files": files}
		return b
	}
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", backup(false)); code != 422 || !strings.Contains(out, "files") {
		t.Fatalf("own servers, nothing to back up: %d %s", code, out)
	}
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", backup(nil)); code != 200 {
		t.Fatalf("PUT: %d %s", code, out)
	}
	x.node("a", "ready")
	sync := func() *store.StorageCopy {
		t.Helper()
		if err := x.sharedSyncOnce(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		cr, err := x.store.GetStorageCopy()
		if err != nil {
			t.Fatal(err)
		}
		return cr
	}
	run := func(id, status string, at time.Time) {
		x.mu.Lock()
		defer x.mu.Unlock()
		dead, parent, ns := "dead", render.StorageCopyJob, at.UnixNano()
		x.jobs[id] = &api.Job{ID: &id, ParentID: &parent, Status: &dead, SubmitTime: &ns}
		x.allocs[id] = &api.AllocationListStub{ID: "al", ClientStatus: status, ModifyTime: ns}
	}
	if cr := sync(); cr.Since.IsZero() || x.jobs[render.StorageCopyJob] == nil || x.forced != 1 {
		t.Fatalf("the copy did not start: %+v, %d", cr, x.forced)
	}
	env, err := x.store.GetVar(render.SystemNamespace, store.EnvPath(render.StorageCopyJob))
	if err != nil || env["RCLONE_CONFIG_COPY_SECRET_ACCESS_KEY"] != "copy-secret" || env["BUCKET"] != "volumes" || !strings.HasPrefix(env["COPY"], "backups/flotila-shared-storage-files/") || strings.HasSuffix(env["COPY"], "/") {
		t.Fatalf("%v %v", env, err)
	}
	code, out := x.do(t, x.restoreSharedStorage, "POST", "/api/shared-storage/copy/restore", nil)
	if code != 409 || !strings.Contains(out, "no finished copy") {
		t.Errorf("restore without a copy: %d %s", code, out)
	}

	now := time.Now().Add(-time.Hour)
	run(render.StorageCopyJob+"/periodic-1", "complete", now)
	run(render.StorageCopyJob+"/periodic-2", "failed", now.Add(time.Minute))
	cr := sync()
	if cr.LastOK == nil || cr.LastOK.ID != render.StorageCopyJob+"/periodic-1" || cr.LastRun.Status != "failed" || x.forced != 1 {
		t.Fatalf("%+v %+v", cr.LastOK, cr.LastRun)
	}
	if h := x.checkSharedStorageHealth(ctx); h[0].Status != "warn" || !strings.Contains(strings.Join(h[0].Items, " "), "last copy of the files") {
		t.Errorf("health %+v", h)
	}
	if code, out := x.do(t, x.restoreSharedStorage, "POST", "/api/shared-storage/copy/restore", nil); code != 409 || !strings.Contains(out, "no shared volumes") {
		t.Errorf("restore without volumes: %d %s", code, out)
	}
	_, c, err := x.shared(true)
	if err != nil {
		t.Fatal(err)
	}
	name, err := c.store.Ensure(ctx, "shop--prod--web.data-data")
	if err != nil {
		t.Fatal(err)
	}

	for _, end := range []string{"failed", "complete"} {
		if code, out := x.do(t, x.restoreSharedStorage, "POST", "/api/shared-storage/copy/restore", nil); code != 202 {
			t.Fatalf("restore: %d %s", code, out)
		}
		if code, _ := x.do(t, x.copySharedStorage, "POST", "/api/shared-storage/copy", nil); code != 409 {
			t.Errorf("a copy during a restore: %d", code)
		}
		cr = sync()
		env, _ = x.store.GetVar(render.SystemNamespace, store.EnvPath(render.StorageRestoreJob))
		if !cr.Restoring() || x.jobs[render.StorageCopyJob] != nil || x.jobs[render.StorageRestoreJob] == nil || env["VOLUMES"] != name {
			t.Fatalf("restore %+v, volumes %q", cr.Restore, env["VOLUMES"])
		}
		x.mu.Lock()
		x.allocs[render.StorageRestoreJob] = &api.AllocationListStub{ID: "r", ClientStatus: end, ModifyTime: time.Now().UnixNano()}
		x.mu.Unlock()
		sync() // records the end
		x.mu.Lock()
		delete(x.allocs, render.StorageRestoreJob)
		x.mu.Unlock()
		cr = sync()
		if on := x.jobs[render.StorageCopyJob] != nil; cr.Restoring() || on != (end == "complete") {
			t.Fatalf("after a restore that ended %s: %+v, copying %v", end, cr.Restore, on)
		}
	}

	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", x.body()); code != 200 {
		t.Fatalf("PUT without backup: %d %s", code, out)
	}
	if cr = sync(); cr.Index != 0 || x.jobs[render.StorageCopyJob] != nil {
		t.Errorf("still there: %+v", cr)
	}
	if env, _ = x.store.GetVar(render.SystemNamespace, store.EnvPath(render.StorageCopyJob)); len(env) != 0 {
		t.Error("the keys stayed")
	}
}

// The metadata from its backup: a setup of its own, for which the servers'
// document names the backups; then the nodes sign in again, missing files come
// back and the apps start again. And a database made new is never used.
func TestStorageRestoreMetadata(t *testing.T) {
	x := newSharedTest(t)
	x.allocs = map[string]*api.AllocationListStub{}
	ctx := t.Context()
	x.node("a", "ready")
	rec := managedRecord(t, time.Now())
	rec.User, rec.Password, rec.CA, rec.CAKey, rec.Endpoint = x.user, x.pass, x.ca, x.caKey, x.s3
	rec.Servers, rec.Hosts = []string{"127.0.0.1"}, []store.StorageHost{{Name: "storage-1", Address: "127.0.0.1"}}
	if err := x.store.PutSharedStorage(rec); err != nil {
		t.Fatal(err)
	}
	old := rec.Setup
	get := func() *store.SharedStorage {
		t.Helper()
		r, err := x.store.GetSharedStorage(nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	restore := func(at string) (int, string) {
		return x.do(t, x.restoreStorageMetadata, "POST", "/api/shared-storage/restore", map[string]any{"time": at})
	}
	sync := func() error { return x.sharedSyncOnce(ctx, time.Now()) }
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	if err := sync(); err != nil || get().Used != old {
		t.Fatalf("%v, used %q", err, get().Used)
	}
	_, c, err := x.shared(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.store.Ensure(ctx, "shop--prod--web.data-data"); err != nil {
		t.Fatal(err)
	}
	a := &app.App{Project: "shop", Environment: "prod", Name: "web", Image: "nginx:1", Services: []app.Service{{Name: "web", Port: 80, Volumes: []app.Volume{{Name: "data", Path: "/data", Storage: app.StorageShared}}}}}
	a.Normalize()
	if err := x.store.Put(a); err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	x.allocs[a.ID] = &api.AllocationListStub{ID: "al1", TaskGroup: "web", DesiredStatus: "run", ClientStatus: "running"}
	x.mu.Unlock()

	if code, out := restore(""); code != 409 || !strings.Contains(out, "back it up first") {
		t.Fatalf("without a backup: %d %s", code, out)
	}
	if err := x.store.PutVar("", "flotila/cluster/storage/reports/storage-1", map[string]string{"backup": "1"}); err != nil {
		t.Fatal(err)
	}
	if code, out := restore("2999-01-01T00:00:00Z"); code != 422 {
		t.Fatalf("the future: %d %s", code, out)
	}
	if code, out := restore("2026-01-02T03:04:05+01:00"); code != 202 {
		t.Fatalf("%d %s", code, out)
	}
	rec = get()
	if rec.Setup == old || rec.FilesSetup != old || !rec.Restoring() || rec.Restore.From != old {
		t.Fatalf("%+v %+v", rec, rec.Restore)
	}
	d, err := storageServerDoc(rec, rec.Hosts[0], nil, nil, time.Now())
	if err != nil || d["setup"] != rec.Setup || d["restore_from"] != old || d["restore_time"] != "2026-01-02 02:04:05+00" {
		t.Errorf("%v %q %q", err, d["restore_from"], d["restore_time"])
	}
	if p := storageCopyPrefix(rec); !strings.HasSuffix(p, "-files/"+old) {
		t.Error("the copy of the files moved:", p)
	}
	if code, out := x.do(t, x.putSharedStorage, "PUT", "/api/shared-storage", map[string]any{"managed": true, "bucket": "volumes"}); code != 409 || !strings.Contains(out, "being restored") {
		t.Errorf("PUT meanwhile: %d %s", code, out)
	}
	if err := sync(); !errors.Is(err, sharedfs.ErrNotRestored) || len(x.stopped) > 0 {
		t.Fatalf("still the old database: %v %v", err, x.stopped)
	}
	if code, _ := restore(""); code != 202 || get().Restore.From != old {
		t.Fatalf("again: %d %+v", code, get().Restore)
	}
	rec = get()
	exec := func(sql string) {
		t.Helper()
		if _, err := c.store.DB.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, c, err = x.shared(true); err != nil {
		t.Fatal(err)
	}
	if err := c.primary.Await(ctx); err != nil {
		t.Fatal(err)
	}
	exec("alter role node_a nologin")
	exec("comment on database " + sharedfs.Database + " is 'restored " + rec.Setup + "'")
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	rec = get()
	var login bool
	if err := c.store.DB.QueryRow(ctx, "select rolcanlogin from pg_roles where rolname = 'node_a'").Scan(&login); err != nil || !login {
		t.Errorf("the node cannot sign in: %v", err)
	}
	if rec.Restoring() || rec.Restore.Status != "succeeded" || rec.Used != rec.Setup || !slices.Equal(x.stopped, []string{"al1"}) {
		t.Errorf("%+v, used %q, stopped %v", rec.Restore, rec.Used, x.stopped)
	}
	if d, _ := storageServerDoc(rec, rec.Hosts[0], nil, nil, time.Now()); d["restore_from"] != "" {
		t.Error("a server made new would take the old backup")
	}

	// Once more, to before the first restore: from the backups of back then.
	if code, out := restore(rec.Restore.Started.Add(-time.Hour).Format(time.RFC3339)); code != 202 || get().Restore.From != old || get().FilesSetup != old {
		t.Errorf("before the last restore: %d %s", code, out)
	}

	// The servers are lost and made new.
	if _, c, err = x.shared(true); err != nil {
		t.Fatal(err)
	}
	if err := c.primary.Await(ctx); err != nil {
		t.Fatal(err)
	}
	exec("drop schema flotila cascade")
	c.ready = false
	if err := c.init(ctx, rec); !errors.Is(err, sharedfs.ErrEmpty) {
		t.Errorf("an empty database: %v", err)
	}
}

func TestFilesMissing(t *testing.T) {
	now := time.Now()
	run := &store.CopyRun{Status: "succeeded", Started: now, Bytes: 10}
	last := *run // as read from the store: another pointer
	cr := &store.StorageCopy{LastRun: &last, LastOK: run}
	if !filesMissing(cr, 1<<30) || filesMissing(cr, 100) {
		t.Error("nearly nothing of 1 GiB, nor all of a small volume")
	}
	if cr.Restore = (&store.CopyRun{Finished: now.Add(time.Minute)}); filesMissing(cr, 1<<30) {
		t.Error("restored since")
	}
}

func TestStorageSamples(t *testing.T) {
	now := time.Now()
	v := &sharedStorageView{Members: []sharedfs.Member{{Name: "s1", Role: "leader", Lag: 0.0}, {Name: "s2", Role: "sync_standby", Lag: 2048.0}},
		Installed: []storageHostView{{StorageHost: store.StorageHost{Name: "s1"}, State: "running", Seen: now, DiskFree: 25, DiskSize: 100, Load: &storageLoad{CPUPercent: 7, MemoryFree: 1, MemorySize: 4}},
			{StorageHost: store.StorageHost{Name: "s2"}, State: "streaming", Seen: now.Add(-time.Hour)}},
		Volumes: []sharedVolumeView{{Bytes: 3}, {Bytes: 4}}}
	v.S3MS = 20
	got := map[string]float64{}
	for _, x := range storageSamples(v) {
		if storageGauges[x.name] == nil {
			t.Errorf("no gauge %s", x.name)
		}
		got[strings.Join(append([]string{x.name}, x.labels...), "/")] = x.value
	}
	want := map[string]float64{"up": 1, "s3_latency_seconds": 0.02, "server_up/s1": 1, "server_up/s2": 0, "server_disk_percent/s1": 75, "server_cpu_percent/s1": 7,
		"server_memory_percent/s1": 75, "replica_lag_bytes/s2": 2048, "volumes": 2, "bytes": 7}
	if !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
}
