package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

type dbSummary struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Version     string `json:"version"`
	Status      string `json:"status"`
	Updating    bool   `json:"updating,omitempty"` // as in appSummary
	Running     int    `json:"running"`
	Node        string `json:"node,omitempty"` // where the data volume lives
	Backup      bool   `json:"backup"`
	ID          string `json:"id"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Replicas    int    `json:"replicas,omitempty"`
	Pooler      bool   `json:"pooler,omitempty"`
}

// listDBs answers in one pass: the records read a few at a time, one job
// list, one host volume list and one node list for all of them (before
// #550 each database read its job twice, every volume and its node).
func (s *Server) listDBs(w http.ResponseWriter, r *http.Request) {
	names, err := s.store.ListDBs()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	id := who(r)
	f := s.readDBFacts()
	out := []dbSummary{}
	for _, d := range s.store.GetDBs(names) {
		if d == nil || !id.sees(d.Project) {
			continue
		}
		out = append(out, s.dbSummaryWith(d, f))
	}
	writeJSON(w, out)
}

// dbFacts: what a database's summary needs from Nomad, read once for a
// list. A nil part is read per database (Nomad did not answer the list).
type dbFacts struct {
	jobs     map[string]*api.JobListStub
	updating map[string]bool       // jobs being deployed
	vols     []*api.HostVolumeStub // nil: findVolume per database
	nodes    map[string]string     // node ID → name; nil: read each node
}

func (s *Server) readDBFacts() *dbFacts {
	f := &dbFacts{jobs: s.jobStubs(), updating: s.updating()}
	if vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, &api.QueryOptions{AllowStale: true, Prefix: ""}); err == nil {
		f.vols = vols
		if f.vols == nil {
			f.vols = []*api.HostVolumeStub{}
		}
	}
	if nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true}); err == nil {
		f.nodes = make(map[string]string, len(nodes))
		for _, n := range nodes {
			f.nodes[n.ID] = n.Name
		}
	}
	return f
}

func (s *Server) dbSummary(d *app.Database) dbSummary { return s.dbSummaryWith(d, &dbFacts{}) }

func (s *Server) dbSummaryWith(d *app.Database, f *dbFacts) dbSummary {
	sum := dbSummary{ID: d.ID, Name: d.Name, Kind: d.Kind, Version: d.Version, Status: "missing", Updating: f.updating[d.ID], Backup: d.Backup != nil,
		Project: d.Project, Environment: d.Environment, Replicas: d.Replicas, Pooler: d.Pooler != nil}
	var groups map[string]api.TaskGroupSummary
	if f.jobs == nil {
		if job, _, err := s.nomad.Jobs().Info(d.ID, store.Stale); err == nil && job.Status != nil {
			sum.Status = *job.Status
		} else if d.Origin != nil && d.Origin.Status != "ready" {
			sum.Status = d.Origin.Status // restoring | failed
		}
		if js, _, err := s.nomad.Jobs().Summary(d.ID, store.Stale); err == nil {
			groups = js.Summary
		}
	} else if j := f.jobs[d.ID]; j != nil {
		sum.Status = j.Status
		if j.JobSummary != nil {
			groups = j.JobSummary.Summary
		}
	} else if d.Origin != nil && d.Origin.Status != "ready" {
		sum.Status = d.Origin.Status
	}
	sum.Status = liveStatus(sum.Status, groups)
	for name, tg := range groups {
		if name != "pool" { // Running counts database servers
			sum.Running += tg.Running
		}
	}
	var vol *api.HostVolumeStub
	if f.vols == nil {
		vol, _ = s.findVolume(d.VolumeName())
	} else {
		for _, v := range f.vols {
			if v.Name == d.VolumeName() && v.Namespace == "default" {
				vol = v
				break
			}
		}
	}
	if vol != nil {
		sum.Node = vol.NodeID
		if len(sum.Node) > 8 {
			sum.Node = sum.Node[:8]
		}
		if f.nodes != nil {
			if n, ok := f.nodes[vol.NodeID]; ok {
				sum.Node = n
			}
		} else if n, _, err := s.nomad.Nodes().Info(vol.NodeID, store.Stale); err == nil {
			sum.Node = n.Name
		}
	}
	return sum
}

func (s *Server) getDB(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	linked, _ := s.linkedApps(d.ID)
	if id := who(r); len(id.Projects) > 0 { // do not name apps of other projects
		linked = slices.DeleteFunc(linked, func(n string) bool {
			a, err := s.store.Get(n)
			return err != nil || !id.sees(a.Project)
		})
	}
	// Databases of the same kind: their backups can be restored here (clone).
	peers := []string{d.ID}
	if names, err := s.store.ListDBs(); err == nil {
		for _, n := range names {
			if o, err := s.store.GetDB(n); err == nil && n != d.ID && o.Kind == d.Kind && who(r).sees(o.Project) {
				peers = append(peers, n)
			}
		}
	}
	out := map[string]any{"addon": d, "summary": s.dbSummary(d), "linked_apps": linked, "peers": peers}
	if app.RedisLike(d.Kind) {
		if job, _, err := s.nomad.Jobs().Info(d.ID, (&api.QueryOptions{Namespace: "default", AllowStale: true}).WithContext(r.Context())); err == nil {
			out["redis_limit"] = runningRedisLimit(job)
		}
	}
	if et := s.setETag(w, "db", d.ID, store.Stale); et != "" {
		out["etag"] = et // for If-Match (etag.go)
	}
	writeJSON(w, out)
}

var redisLimitRe = regexp.MustCompile(` --maxmemory ([0-9]+[a-z]*)`)

// runningRedisLimit is the maxmemory a redis runs with; "": none (its job is
// from before limits were automatic and was not saved since).
func runningRedisLimit(job *api.Job) string {
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if m := redisLimitRe.FindStringSubmatch(fmt.Sprint(t.Config["args"])); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

// dbCredentials is a separate call so the password is only fetched on demand.
func (s *Server) dbCredentials(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d, err := s.store.GetDB(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	pw, err := s.store.DBPassword(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := credentialsOf(d, pw, s.dbAddress(name, app.MemberGroup(d.Primary)))
	// A secret read: in the audit log (mass secret reads, anomalies.go).
	s.audit(who(r).Name, "READ", r, http.StatusOK, "via "+who(r).Via+": database credentials")
	if d.Kind == "rabbitmq" {
		if addr := s.dbPortAddress(name, app.MemberGroup(d.Primary), "management"); addr != "" {
			out["management_url"] = fmt.Sprintf("http://%s:%s@%s", app.DBUser, pw, addr)
		}
	}
	if d.Kind == "qdrant" {
		if addr := s.dbPortAddress(name, app.MemberGroup(d.Primary), "grpc"); addr != "" {
			out["grpc_url"] = "http://" + addr
		}
	}
	if d.Kind == "clickhouse" {
		if addr := s.dbPortAddress(name, app.MemberGroup(d.Primary), "native"); addr != "" {
			out["native_url"] = clickhouseNativeURL(pw, addr, app.EngineDB(d.Kind, d.Name))
			out["native_address"] = addr
		}
	}
	writeJSON(w, out)
}

// clickhouseNativeURL is the clickhouse:// URL of the native protocol.
func clickhouseNativeURL(pw, addr, db string) string {
	return fmt.Sprintf("clickhouse://%s:%s@%s/%s", app.DBUser, pw, addr, db)
}

// credentialsOf is what a client needs, per kind; addr (ip:port) may be "".
func credentialsOf(d *app.Database, pw, addr string) map[string]string {
	k := app.Kinds[d.Kind]
	dbName := app.EngineDB(d.Kind, d.Name)
	out := map[string]string{"user": app.DBUser, "password": pw, "database": dbName}
	switch d.Kind {
	case "redis", "valkey", "nats":
		out = map[string]string{"password": pw}
		if d.Kind == "nats" {
			out["user"] = app.DBUser
		}
	case "libsql":
		out = map[string]string{"token": pw}
	case "meilisearch":
		out = map[string]string{"master_key": pw}
	case "qdrant":
		out = map[string]string{"api_key": pw}
	case "redpanda":
		out = map[string]string{"user": app.DBUser, "password": pw, "sasl_mechanism": app.RedpandaMechanism}
	case "rabbitmq":
		out = map[string]string{"user": app.DBUser, "password": pw, "vhost": d.Name}
	case "s3":
		id, secret := app.S3Key(pw)
		out = map[string]string{"access_key_id": id, "secret_access_key": secret, "bucket": d.Name, "region": app.S3Region}
	}
	if addr == "" {
		return out
	}
	out["address"] = addr
	switch d.Kind {
	case "redis", "valkey":
		out["url"] = fmt.Sprintf("redis://default:%s@%s/0", pw, addr)
	case "nats":
		out["url"] = fmt.Sprintf("nats://%s:%s@%s", app.DBUser, pw, addr)
	case "rabbitmq":
		out["url"] = fmt.Sprintf("amqp://%s:%s@%s/%s", app.DBUser, pw, addr, url.PathEscape(d.Name))
	case "libsql", "meilisearch", "s3", "qdrant":
		out["url"] = "http://" + addr
	case "redpanda":
		// Kafka clients take the bootstrap brokers as host:port.
		out["brokers"] = addr
	default:
		out["url"] = fmt.Sprintf("%s://%s:%s@%s/%s%s", k.Scheme, app.DBUser, pw, addr, dbName, k.URLQuery)
	}
	return out
}

// dbAddress is ip:port of the running instance (cluster-internal) of the
// task group (the primary's, for a database with replicas).
func (s *Server) dbAddress(name, group string) string {
	return s.dbPortAddress(name, group, "db")
}

// dbPortAddress is ip:port of a port label of the running instance.
func (s *Server) dbPortAddress(name, group, label string) string {
	allocs, _, err := s.nomad.Jobs().Allocations(name, false, store.Stale)
	if err != nil {
		return ""
	}
	for _, stub := range allocs {
		if stub.ClientStatus != "running" || stub.TaskGroup != group {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(stub.ID, store.Stale)
		if err != nil {
			continue
		}
		if a := allocPort(al, label); a != "" {
			return a
		}
	}
	return ""
}

// allocPort is ip:port of an allocation's port label.
func allocPort(al *api.Allocation, label string) string {
	if al.AllocatedResources == nil {
		return ""
	}
	for _, n := range al.AllocatedResources.Shared.Networks {
		for _, p := range append(slices.Clone(n.DynamicPorts), n.ReservedPorts...) {
			if p.Label == label {
				return fmt.Sprintf("%s:%d", n.IP, p.Value)
			}
		}
	}
	return ""
}

func (s *Server) putDB(w http.ResponseWriter, r *http.Request) {
	expect, ok := s.ifMatch(w, r, "db", r.PathValue("name"))
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var d app.Database
	if err := json.Unmarshal(body, &d); err != nil {
		httpErr(w, 400, err)
		return
	}
	d.ID = r.PathValue("name")
	d.Origin = nil  // set by a point-in-time restore only
	d.Upgrade = nil // set by an upgrade only
	d.Primary = 0   // set by a promote only
	d.Failovers = nil
	d.Updating = nil                            // set by a minor update only
	d.MemberPort = 0                            // assigned below
	d.Move, d.Moves, d.JobPools = nil, nil, nil // set by a move only (dbmove.go)
	old, err := s.savedDB(d.ID)
	switch {
	case err == nil:
		if old.Origin != nil && old.Origin.Status != "ready" {
			httpErr(w, 409, fmt.Errorf("the database is a point-in-time restore that is %s; wait for it, or delete it", old.Origin.Status))
			return
		}
		d.Origin, d.Primary, d.Failovers, d.Upgrade, d.Updating = old.Origin, old.Primary, old.Failovers, old.Upgrade, old.Updating
		d.MemberPort = old.MemberPort
		d.Move, d.Moves, d.JobPools = old.Move, old.Moves, old.JobPools
		if d.Version != "" && d.Version != old.Version {
			if m, err := s.store.GetDBUpdate(old.ID); err == nil && m.Running != nil && m.Running.Status != "waiting" {
				httpErr(w, 409, fmt.Errorf("a minor update to %s is %s; the version changes when it is done", m.Running.To, m.Running.Status))
				return
			}
		}
		if old.Upgrading() {
			httpErr(w, 409, fmt.Errorf("the database is being filled by an upgrade (%s); wait for it, or delete it", old.Upgrade.Status))
			return
		}
		if d.Version != "" && d.Version != old.Version && slices.Contains(app.UpgradeKinds, old.Kind) {
			a, b := app.MajorVersion(old.Kind, old.Version), app.MajorVersion(old.Kind, d.Version)
			if c := app.CompareMajor(a, b); c > 0 || c < 0 && old.Kind == "postgres" {
				httpErr(w, 422, fmt.Errorf("version: %s cannot move from %s to %s in place; upgrade into a new database instead (POST /api/addons/%s/upgrade)", old.Kind, old.Version, d.Version, old.ID))
				return
			}
		}
		d.Name, d.Project, d.Environment = old.Name, old.Project, old.Environment // part of the ID
		if d.Kind == "" {
			d.Kind = old.Kind
		}
		if d.Kind != old.Kind {
			httpErr(w, 422, errors.New("kind cannot change"))
			return
		}
		if d.Insights == nil {
			d.Insights = old.Insights
		}
		if d.Masking == nil { // omitted keeps the rules; [] removes them
			d.Masking = old.Masking
		}
		// The data stays where its volume is: the pool cannot change.
		if d.Placement == nil {
			d.Placement = old.Placement
		}
		if poolOf(old.Placement) != poolOf(d.Placement) {
			how := "create a new one there and restore a backup into it"
			if slices.Contains(app.MoveKinds, old.Kind) {
				how = "move it (POST /api/addons/" + old.ID + "/move)"
			}
			httpErr(w, 422, errors.New("placement: the pool cannot change in the settings, the data lives on a node of it: "+how))
			return
		}
		// Omitted keeps them; removing one would break tables that use it.
		if d.Extensions == nil {
			d.Extensions = old.Extensions
		}
		for _, e := range old.Extensions {
			if !d.HasExtension(e) {
				httpErr(w, 422, fmt.Errorf("extension %q cannot be removed (tables may use it)", e))
				return
			}
		}
		// Omitted keeps them; [] takes them off the list (never dropped).
		if d.PGExtensions == nil {
			d.PGExtensions = old.PGExtensions
		}
	case errors.Is(err, store.ErrNotFound):
		if d.Project, d.Environment, d.Name, err = s.newID(d.ID, d.Project, d.Environment, d.Name); err != nil {
			httpErr(w, 422, err)
			return
		}
		if err := app.ReservedDBName(d.Kind, d.Name); err != nil { // new records only
			httpErr(w, 422, err)
			return
		}
		if _, err := s.store.Get(d.ID); err == nil {
			httpErr(w, 409, fmt.Errorf("an app named %q exists in this environment", d.Name))
			return
		}
		if err := s.trashConflict(d.ID); err != nil {
			httpErr(w, 409, err)
			return
		}
		if d.Insights == nil && d.Kind == "postgres" {
			on := true // query statistics from the start
			d.Insights = &on
		}
		if err := s.defaultDBPool(&d); err != nil {
			httpErr(w, 500, err)
			return
		}
	default:
		httpErr(w, 500, err)
		return
	}
	if err := s.checkProject(r, d.Project); err != nil {
		httpErr(w, 422, err)
		return
	}
	d.Defaults()
	if err := d.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := d.ServiceNamesFit(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkPools(d.Placement); err != nil {
		httpErr(w, 422, err)
		return
	}
	if old == nil {
		if err := s.checkVolumeHome(d.Placement); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	ps, err := s.policiesFor(d.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	viol := dbViolations(ps, &d)
	if err := viol.Error(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if dbBacksUp(&d) {
		if m := s.backupRepoWarning(); m != "" {
			viol.Warn = append(viol.Warn, m)
		}
	}
	if d.Backup != nil && d.Backup.Copy {
		if keys, err := s.copyKeys(); err != nil {
			httpErr(w, 500, err)
			return
		} else if keys == nil {
			httpErr(w, 422, errors.New("backup.copy: no second backup repository is configured (PUT /api/backups/copy)"))
			return
		}
	}
	var oldDB *app.Database
	if old != nil && old.ID == d.ID {
		oldDB = old
	}
	if err := s.dbQuota(&d, oldDB); err != nil {
		httpErr(w, 422, err)
		return
	}
	// Whether its servers fit the pool's free resources (capacity.go).
	if cv := s.dbCapacity(r.Context(), ps, &d, oldDB); len(cv.Deny) > 0 {
		httpErr(w, 422, cv.Error())
		return
	} else {
		viol.Warn = append(viol.Warn, cv.Warn...)
	}
	if code, err := s.checkRefresh(r, &d, oldDB); err != nil {
		httpErr(w, code, err)
		return
	}
	if oldDB != nil && oldDB.HA() && !d.HA() {
		if apps, err := s.linksTo(d.ID, func(l app.DBLink) bool { return l.Replica }); err != nil {
			httpErr(w, 500, err)
			return
		} else if len(apps) > 0 {
			httpErr(w, 409, fmt.Errorf("apps link to the replicas: %s", strings.Join(apps, ", ")))
			return
		}
	}
	if oldDB != nil && oldDB.Pooler != nil && d.Pooler == nil {
		if apps, err := s.linksTo(d.ID, func(l app.DBLink) bool { return l.Pooled }); err != nil {
			httpErr(w, 500, err)
			return
		} else if len(apps) > 0 {
			httpErr(w, 409, fmt.Errorf("apps link through the pooler: %s", strings.Join(apps, ", ")))
			return
		}
	}
	if err := s.assignMemberPort(&d); err != nil {
		httpErr(w, 502, err)
		return
	}
	d.Expect = expect
	if err := s.store.PutDB(&d); err != nil {
		if !s.writeConflict(w, "db", d.ID, err) {
			httpErr(w, 500, err)
		}
		return
	}
	warning, err := s.ensureDBVolumes(&d)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("volume: %w", err))
		return
	}
	readdressed, err := s.setStableAddress(&d, oldDB)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	s.setETag(w, "db", d.ID, nil)
	if err := s.syncDBRole(&d); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.syncDBBackup(&d); err != nil {
		httpErr(w, 502, err)
		return
	}
	resp, _, err := s.nomad.Jobs().Register(render.DBJob(&d), nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	s.noteJob(defaultNS, d.ID, "db", d.ID)
	slog.Info("db deployed", "db", d.ID, "kind", d.Kind, "eval", resp.EvalID)
	if readdressed && oldDB != nil {
		s.moveLinks(who(r), &d)
	}
	out := map[string]any{"addon": d.ID, "eval_id": resp.EvalID}
	if warning != "" {
		out["warning"] = warning
	}
	if st, why := s.pgExtOnSave(r.Context(), &d); st != "" {
		out["pg_extensions"] = st
		if why != "" {
			out["pg_extensions_note"] = why
		}
	}
	writeJSON(w, withWarnings(out, viol))
}

func (s *Server) findVolume(name string) (*api.HostVolumeStub, error) {
	vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, &api.QueryOptions{AllowStale: true, Prefix: ""})
	if err != nil {
		return nil, err
	}
	for _, v := range vols {
		if v.Name == name && v.Namespace == "default" {
			return v, nil
		}
	}
	return nil, nil
}

// ensureVolume creates the data volume once. Nomad picks the node; the job
// then always runs there (the data does not move).
func (s *Server) ensureVolume(d *app.Database) error {
	node := ""
	if d.Placement != nil && d.Placement.Pool != "" {
		if v, err := s.findVolume(d.VolumeName()); err != nil {
			return err
		} else if v == nil {
			if node = s.placedNode(d.Placement, nil); node == "" {
				return fmt.Errorf("no ready node in pool %s for the database's volume", d.Placement.Pool)
			}
		}
	}
	_, err := s.ensureVol(d.VolumeName(), node, app.VolumeUID(d.Kind))
	return err
}

const volumeReadyTimeout = 15 * time.Second

// ensureVol creates the dynamic host volume unless it exists and returns
// its node. node pins a new volume (an app's volumes must share a node);
// uid, if set, owns the directory.
func (s *Server) ensureVol(name, node string, uid int) (string, error) {
	if v, err := s.findVolume(name); err != nil || v != nil {
		if v != nil {
			s.awaitVolume(v.ID, v.State)
			return v.NodeID, nil
		}
		return "", err
	}
	if node == "" {
		// The job follows its volume, so put the volume where the job fits:
		// left alone, Nomad may pick a node with no CPU or memory left.
		if node = s.placedNode(nil, nil); node == "" {
			if err := s.checkVolumeHome(nil); err != nil {
				return "", err
			}
		}
	}
	var params map[string]string
	if uid > 0 {
		params = map[string]string{"uid": strconv.Itoa(uid), "gid": strconv.Itoa(uid)}
	}
	resp, _, err := s.nomad.HostVolumes().Create(&api.HostVolumeCreateRequest{Volume: &api.HostVolume{
		Namespace:  "default",
		Name:       name,
		NodeID:     node,
		Parameters: params,
		PluginID:   "mkdir",
		// Both modes: a volume services of an app share (#672) is claimed
		// with the multi-writer mode, the others with the single writer.
		RequestedCapabilities: volumeCapabilities(),
		Constraints:           []*api.Constraint{{LTarget: "${attr.driver.docker}", Operand: "is_set"}},
	}}, nil)
	if err != nil {
		return "", err
	}
	s.awaitVolume(resp.Volume.ID, resp.Volume.State)
	return resp.Volume.NodeID, nil
}

// awaitVolume waits until the node has reported a new volume. A job
// registered before that finds no node with its volume, and Nomad does not
// look again when the volume appears: the job would wait forever.
func (s *Server) awaitVolume(id string, state api.HostVolumeState) {
	for deadline := time.Now().Add(volumeReadyTimeout); state != api.HostVolumeStateReady && state != api.HostVolumeStateUnavailable && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		if v, _, err := s.nomad.HostVolumes().Get(id, &api.QueryOptions{Namespace: "default"}); err == nil {
			state = v.State
		}
	}
	if state != api.HostVolumeStateReady {
		slog.Warn("a volume is not ready", "volume", id, "state", state)
	}
}

// ensureAppVolumes creates the volumes of each service, all of a service's
// on the node of its first.
func (s *Server) ensureAppVolumes(a *app.App) error {
	if slices.ContainsFunc(a.Services, func(sv app.Service) bool { return len(sv.Volumes) > 0 }) {
		s.setImageArchs(a) // a new volume goes where the image runs
	}
	for _, sv := range a.Services {
		if err := s.ensureServiceVolumes(a, sv); err != nil {
			return fmt.Errorf("service %s: %w", sv.Name, err)
		}
	}
	return nil
}

func (s *Server) ensureServiceVolumes(a *app.App, sv app.Service) error {
	if sv.SharedStorage() {
		for _, v := range sv.Volumes {
			if _, err := s.ensureSharedVolume(a.VolumeName(sv.Name, v.Name), v.UID); err != nil {
				return fmt.Errorf("volume %s: %w", v.Name, err)
			}
		}
		return nil
	}
	node := ""
	for _, v := range sv.Volumes { // an existing volume decides the node
		if hv, err := s.findVolume(a.VolumeSource(sv.Name, v)); err != nil {
			return err
		} else if hv != nil {
			node = hv.NodeID
			break
		}
	}
	placed := sv.Placement != nil && sv.Placement.Pool != ""
	archs := a.Archs()
	if node == "" && len(sv.Volumes) > 0 && (placed || len(archs) > 0) {
		var ok func(string) bool
		of := ""
		if nodes := s.nodeArchs(); len(archs) > 0 && len(nodes) > 0 {
			ok = func(id string) bool { return slices.Contains(archs, nodes[id].arch) }
			of = " of architecture " + strings.Join(archs, " or ")
		}
		if node = s.placedNode(sv.Placement, ok); node == "" && (placed || ok != nil) {
			return fmt.Errorf("no ready node%s in pool %s for the service's volumes", of, poolOf(sv.Placement))
		}
	}
	for _, v := range sv.Volumes {
		n, err := s.ensureVol(a.VolumeSource(sv.Name, v), node, sharedVolumeUID(a, sv.Name, v))
		if err != nil {
			return fmt.Errorf("volume %s: %w", v.Name, err)
		}
		if a.VolumeShared(sv.Name, v) {
			if err := s.ensureMultiWriter(a.VolumeSource(sv.Name, v)); err != nil {
				return fmt.Errorf("volume %s: %w", v.Name, err)
			}
		}
		if node != "" && n != node {
			return fmt.Errorf("volume %s lives on another node than the service's other volumes; delete the app with its data and re-create it", v.Name)
		}
		node = n
	}
	return nil
}

// deleteAppVolumes removes every volume of the app, also ones no longer in
// its spec.
func (s *Server) deleteAppVolumes(name string) error {
	if err := s.deleteAppSharedVolumes(name); err != nil {
		return err
	}
	vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return err
	}
	for _, v := range vols {
		if v.Namespace == "default" && strings.HasPrefix(v.Name, name+".") {
			if err := s.deleteVolume(v.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) syncDBBackup(d *app.Database) error {
	if err := s.syncWAL(d); err != nil {
		return err
	}
	if err := s.syncDrill(d); err != nil {
		return err
	}
	return s.syncDBBackupJob(d)
}

// syncDBBackupJob registers the backup job of a database with its
// variable, or removes both.
func (s *Server) syncDBBackupJob(d *app.Database) error {
	id := render.BackupJobID(d.ID)
	if d.Backup == nil {
		if err := s.purgeWithRuns(id, sysW); err != nil {
			return err
		}
		return s.store.PutVar(render.SystemNamespace, store.EnvPath(id), nil)
	}
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		return err
	}
	vars := map[string]string{"PASSWORD": pw}
	if d.Backup.Copy {
		if vars, err = s.withCopyKeys(vars); err != nil {
			return err
		}
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(id), vars); err != nil {
		return err
	}
	if _, _, err = s.nomad.Jobs().Register(render.Stamp(render.DBBackupJob(d)), sysW); err == nil {
		s.noteJob(render.SystemNamespace, id, "platform", d.ID)
	}
	return err
}

// syncWAL runs the WAL stream of a database with point-in-time recovery,
// or removes it.
func (s *Server) syncWAL(d *app.Database) error {
	id := render.WALJobID(d.ID)
	if !d.PITR() {
		if err := s.purgeJob(id, sysW); err != nil {
			return err
		}
		return s.store.PutVar(render.SystemNamespace, store.EnvPath(id), nil)
	}
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		return err
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(id), map[string]string{"PASSWORD": pw}); err != nil {
		return err
	}
	if _, _, err = s.nomad.Jobs().Register(render.Stamp(render.WALJob(d)), sysW); err == nil {
		s.noteJob(render.SystemNamespace, id, "platform", d.ID)
	}
	return err
}

// linkedApps lists apps that use the database.
func (s *Server) linkedApps(db string) ([]string, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		// Explicit links, and references (${{db.URL}}) of the same
		// environment, in the app's env or its groups.
		if a.DerivedEnv() && s.resolveEnv(a) != nil {
			a.Resolved = nil // unresolvable: the explicit links only
		}
		used := slices.ContainsFunc(a.AllLinks(), func(l app.DBLink) bool { return l.DB == db })
		if p, e, name := splitID(db); !used && a.Project == p && a.Environment == e {
			used = fileRefsTo(a, name) // ${{db.URL}} in a config file
		}
		if used {
			out = append(out, n)
		}
	}
	return out, nil
}

// deleteDB removes the job and secrets. The data volume is kept unless
// ?purge_data=true, so deleting and re-creating a database keeps its data.
// In a project that keeps a trash (trash_days) the database is stopped
// and moved to the trash (trash.go) unless ?purge=true.
func (s *Server) deleteDB(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.ifMatch(w, r, "db", name); !ok {
		return
	}
	purge := r.URL.Query().Get("purge") == "true"
	purgeData := r.URL.Query().Get("purge_data") == "true"
	if code, err := s.checkPurge(r, name, purge); err != nil {
		httpErr(w, code, err)
		return
	}
	d, err := s.store.GetDB(name)
	if errors.Is(err, store.ErrNotFound) && isDryRun(r) {
		s.trashImpact(w, r, store.TrashDB, name, purge, purgeData)
		return
	}
	if err == nil && isDryRun(r) { // what the delete would do (deleteimpact.go)
		s.dbImpact(w, r, d, purge, purgeData)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		if e, terr := s.store.GetTrash(name); terr == nil && e.Kind == store.TrashDB {
			if !purge {
				httpErr(w, 409, fmt.Errorf("%s is in the trash: restore it, or purge it (?purge=true)", name))
				return
			}
			if err := s.purgeTrash(r, e, purgeData); err != nil {
				httpErr(w, 502, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if linked, err := s.linkedApps(name); err != nil {
		httpErr(w, 500, err)
		return
	} else if len(linked) > 0 {
		httpErr(w, 409, fmt.Errorf("database is linked to: %s", strings.Join(linked, ", ")))
		return
	}
	if !purge {
		if days := s.trashDays(d.Project); days > 0 && store.TrashPath(name) != "" {
			e, code, err := s.trashDB(r, d, days, purgeData)
			if err != nil {
				httpErr(w, code, err)
				return
			}
			w.Header().Set("X-Flotila-Trash", e.Expires.Format(time.RFC3339)) // in the trash until
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if code, err := s.removeDB(name, purgeData); err != nil {
		httpErr(w, code, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// stopDB takes what runs of a database off the cluster: its job, the
// backup, WAL and drill jobs (with their copies of the password), and
// the jobs and records of work in progress (a refresh, a rotation,
// maintenance, a table restore, an upgrade, an import, dumps). The record, the
// password, the volumes, the backups and the links' users stay: both a
// delete and a move to the trash start here.
func (s *Server) stopDB(name string) (int, error) {
	if err := s.purgeJob(name, nil); err != nil {
		return 502, err
	}
	if err := s.syncDBBackup(&app.Database{ID: name}); err != nil {
		return 502, err
	}
	if err := s.store.DeleteRotation(name); err != nil {
		slog.Warn("delete db: rotation record", "db", name, "err", err)
	}
	if err := s.store.DeleteMaint(name); err != nil {
		slog.Warn("delete db: maintenance record", "db", name, "err", err)
	}
	if err := s.store.DeleteDBHealth(name); err != nil {
		slog.Warn("delete db: health record", "db", name, "err", err)
	}
	s.dropRefresh(name)  // resumes the apps a running refresh paused
	s.dropImport(name)   // an import's job, credentials and record (dbimport.go)
	s.dropDBUpdate(name) // its minor update record (dbupdates.go)
	s.removeTableRestore(name)
	// A restore leaves its job and the password behind, a listing of the
	// second repository its job and keys.
	s.purgeJob(render.RestoreJobID(name), sysW)
	s.purgeJob(render.SnapshotsJobID(name), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.RestoreJobID(name)), nil)
	s.purgeJob(render.CopySnapshotsJobID(name), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.CopySnapshotsJobID(name)), nil)
	if err := s.removePITRJob(name); err != nil {
		return 502, err
	}
	// An upgrade's copy job and its credentials.
	s.purgeJob(render.UpgradeJobID(name), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.UpgradeJobID(name)), nil)
	s.purgeJob(render.DumpJobID(name), sysW) // dumps for download (dumps.go)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.DumpJobID(name)), nil)
	s.store.PutVar("default", dumpsPrefix+name, nil)
	return 0, nil
}

// removeDB deletes a database for good: stopDB, then its records, and
// with purgeData its volumes and password.
func (s *Server) removeDB(name string, purgeData bool) (int, error) {
	if code, err := s.stopDB(name); err != nil {
		return code, err
	}
	if err := s.store.DeleteDrills(name); err != nil {
		slog.Warn("delete db: drill records", "db", name, "err", err)
	}
	if err := s.store.DeleteNote(name); err != nil {
		slog.Warn("delete db: note", "db", name, "err", err)
	}
	s.removePins(name)                                        // pinned backups' notes (backuppins.go)
	s.store.DeleteBackupStats(name)                           // backup run statistics (backupstats.go)
	if cs, err := s.store.TempCredentials(name); err == nil { // its users went with it
		for _, c := range cs {
			s.store.DeleteTempCredential(name, c.User)
		}
	}
	if purgeData {
		// The replicas' volumes too (also of members since removed).
		vols := []string{name + "-data"}
		for i := 1; i <= app.MaxReplicas; i++ {
			vols = append(vols, fmt.Sprintf("%s-data-%d", name, i))
		}
		for _, v := range vols {
			if err := s.deleteVolume(v); err != nil {
				return 502, fmt.Errorf("volume: %w", err)
			}
		}
	}
	if err := s.store.DeleteDB(name, purgeData); err != nil {
		return 500, err
	}
	s.store.PutVar("default", dbUsersPath(name), nil) // the links' own users' passwords
	return 0, nil
}

// deleteVolume waits for the stopped alloc to release the volume.
func (s *Server) deleteVolume(name string) error {
	var err error
	for range 30 {
		var v *api.HostVolumeStub
		if v, err = s.findVolume(name); err != nil || v == nil {
			return err
		}
		if _, _, err = s.nomad.HostVolumes().Delete(&api.HostVolumeDeleteRequest{ID: v.ID}, nil); err == nil {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return err
}

// resolveLinks fills each link's kind and default env name and checks the
// database exists. Returns {db: password} for LinkPath.
func (s *Server) resolveLinks(r *http.Request, a *app.App) (map[string]string, error) {
	pw := map[string]string{}
	had := map[string]bool{}
	if old, err := s.store.Get(a.ID); err == nil {
		for _, l := range old.Databases {
			had[l.DB] = true
		}
	}
	for i := range a.Databases {
		l := &a.Databases[i]
		d, err := s.store.GetDB(l.DB)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("database %q does not exist", l.DB)
		} else if err != nil {
			return nil, err
		}
		// Apps link to databases of their own environment: staging must not
		// write to production. (Older cross-project links stay editable.)
		if !had[l.DB] && (d.Project != a.Project || d.Environment != a.Environment) {
			return nil, fmt.Errorf("database %q is not in %s/%s", l.DB, a.Project, a.Environment)
		}
		if !who(r).sees(d.Project) && !had[l.DB] {
			return nil, fmt.Errorf("database %q is not in your projects", l.DB)
		}
		if l.Replica && !d.HA() {
			return nil, fmt.Errorf("database %q has no replicas (replica: true links to them)", l.DB)
		}
		if l.Pooled && d.Pooler == nil {
			return nil, fmt.Errorf("database %q has no pooler (pooled: true links through it)", l.DB)
		}
		if l.Pooled && l.Replica {
			return nil, fmt.Errorf("database %q: a link is pooled or to a replica, not both (the pooler serves the primary)", l.DB)
		}
		l.Kind, l.Name = d.Kind, d.Name
		if l.Database != "" && l.Role == "" {
			l.Role = "owner"
		}
		if err := l.ValidateRole(); err != nil {
			return nil, err
		}
		if err := l.ValidateParts(); err != nil {
			return nil, err
		}
		if l.Env == "" {
			l.Env = app.Kinds[d.Kind].EnvVar
		}
		if pw[l.DB], err = s.store.DBPassword(l.DB); err != nil {
			return nil, err
		}
	}
	if err := s.checkOwners(a); err != nil {
		return nil, err
	}
	if err := s.linkUserPasswords(a, pw); err != nil {
		return nil, err
	}
	return pw, nil
}

// roomiestNode returns the ready, eligible node with the most free CPU and
// memory (the smaller share of the two), or "" to let Nomad choose; ok,
// if set, limits the candidates.
func (s *Server) roomiestNode(ok func(nodeID string) bool) string {
	return s.roomiestNodeIn(app.DefaultPool, ok)
}

// placedNode is where a new volume of something placed by p goes: the
// roomiest node of its pool (a preferred pool, else the default one) that
// may hold volumes: one of an autoscaling group only with allow_volumes.
func (s *Server) placedNode(p *app.Placement, ok func(nodeID string) bool) string {
	no := s.autoscaledNodes().noVolumes
	may := func(id string) bool { return !no[id] && (ok == nil || ok(id)) }
	if p == nil || p.Pool == "" {
		return s.roomiestNodeIn(app.DefaultPool, may)
	}
	if n := s.roomiestNodeIn(p.Pool, may); n != "" || !p.Prefer {
		return n
	}
	return s.roomiestNodeIn(app.DefaultPool, may)
}

// checkVolumeHome refuses new data placed by p when the only nodes for it
// are ones autoscaling made and may remove again.
func (s *Server) checkVolumeHome(p *app.Placement) error {
	if len(s.autoscaledNodes().noVolumes) > 0 && s.placedNode(p, nil) == "" && s.anyNode(p) {
		return fmt.Errorf("placement: every ready node in pool %s was made by an autoscaling group, which does not keep data: add a node of your own (Cluster → Add node), pick another pool, or allow databases and volumes in the group", poolOf(p))
	}
	return nil
}

// anyNode: whether p's pools have a node at all, whoever made it.
func (s *Server) anyNode(p *app.Placement) bool {
	return s.roomiestNodeIn(poolOf(p), nil) != "" || p != nil && p.Prefer && s.roomiestNodeIn(app.DefaultPool, nil) != ""
}

// roomyShare: a node with this much of its CPU and memory free has room
// for a new volume's job.
const roomyShare = 0.2

// roomiestNodeIn is the node of a pool with the most CPU and memory free
// ("" = none fits). Volumes go to nodes autoscaling did not make while one
// has room: a volume keeps its node from being removed.
func (s *Server) roomiestNodeIn(pool string, ok func(nodeID string) bool) string {
	nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{Params: map[string]string{"resources": "true"}})
	if err != nil {
		return ""
	}
	allocs, _, err := s.nomad.Allocations().List(&api.QueryOptions{Namespace: "*", Params: map[string]string{"resources": "true"}})
	if err != nil {
		return ""
	}
	usedCPU, usedMem := map[string]int64{}, map[string]int64{}
	for _, a := range allocs {
		if a.ClientStatus != "running" && a.ClientStatus != "pending" || a.DesiredStatus != "run" || a.AllocatedResources == nil {
			continue
		}
		for _, t := range heldTasks(a) {
			usedCPU[a.NodeID] += t.Cpu.CpuShares
			usedMem[a.NodeID] += t.Memory.MemoryMB
		}
	}
	best, bestFree := "", -1.0
	own, ownFree := "", roomyShare
	autoscaled := s.autoscaledNodes()
	for _, n := range nodes {
		if n.Status != "ready" || n.SchedulingEligibility != "eligible" || n.Drain || n.NodeResources == nil || ok != nil && !ok(n.ID) ||
			cmp.Or(n.NodePool, app.DefaultPool) != pool {
			continue
		}
		if d, ok := n.Drivers["docker"]; !ok || !d.Healthy {
			continue
		}
		cpu, mem := float64(n.NodeResources.Cpu.CpuShares), float64(n.NodeResources.Memory.MemoryMB)
		if n.ReservedResources != nil {
			cpu -= float64(n.ReservedResources.Cpu.CpuShares)
			mem -= float64(n.ReservedResources.Memory.MemoryMB)
		}
		if cpu <= 0 || mem <= 0 {
			continue
		}
		free := min((cpu-float64(usedCPU[n.ID]))/cpu, (mem-float64(usedMem[n.ID]))/mem)
		if free > bestFree {
			best, bestFree = n.ID, free
		}
		if free >= ownFree && !autoscaled.all[n.ID] {
			own, ownFree = n.ID, free
		}
	}
	return cmp.Or(own, best)
}

// poolOf names the pool a placement asks for (the default one if none).
func poolOf(p *app.Placement) string {
	if p == nil || p.Pool == "" {
		return app.DefaultPool
	}
	return p.Pool
}
