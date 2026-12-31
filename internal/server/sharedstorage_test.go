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
	ca, user, pass string
	s3             string

	mu      sync.Mutex
	nodes   map[string]string // ID -> status
	jobs    map[string]*api.Job
	csi     map[string]*api.CSIVolume // namespace/id
	objects map[string]bool           // in the bucket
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
		case p == "/v1/jobs" && r.Method == "PUT":
			var b api.JobRegisterRequest
			json.NewDecoder(r.Body).Decode(&b)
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
	if v.Status != "warn" || !strings.Contains(strings.Join(v.Problems, "|"), "in use on name-a; name-b waits") || !strings.Contains(strings.Join(v.Problems, "|"), "do not mount on: name-b") {
		t.Errorf("problems %q", v.Problems)
	}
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
	a.DefaultVolumeStorage(nil, x.sharedUsable)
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
