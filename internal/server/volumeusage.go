package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Volume usage: every hour one replica (lease) starts a batch job that
// measures the dynamic host volumes with du, a task group per node with
// the host paths bind-mounted read-only (render.VolumeUsageJob), reads
// its output when it ends and keeps per volume the last size and a daily
// history (store.VolumeUsage), and per node the disk holding them. The
// app and database pages, project usage, costs, the volume_high alert and
// a health check read them.

const (
	volumeUsageEvery   = time.Hour
	volumeUsageTimeout = 30 * time.Minute // a job running longer is stopped
	volumeUsageLease   = 2 * time.Minute
	volumeUsageStale   = 3 * time.Hour // the health check warns about older measurements
)

// VolumeUsage runs on every replica; the one holding the lease measures.
func (s *Server) VolumeUsage(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("volume-usage", func() { s.volumeUsageOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) volumeUsageOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	st, idx, err := s.store.VolumeUsageState()
	if err != nil {
		return
	}
	if st.Job == "" && !st.Requested && now.Sub(st.Last) < volumeUsageEvery {
		return
	}
	if held, err := s.store.TakeVolumeUsageLease(replicaID, now, now.Add(volumeUsageLease)); err != nil || !held {
		return
	}
	if st.Job != "" {
		if !s.finishVolumeUsage(st, now) {
			return // still running
		}
		job := st.Job
		st.Job, st.Started, st.Last = "", time.Time{}, now
		if err := s.store.PutVolumeUsageState(st, idx); err != nil {
			// Asked for meanwhile (measureVolumes): keep that, store the run.
			if cur, idx2, err := s.store.VolumeUsageState(); err == nil && cur.Job == job {
				cur.Job, cur.Started, cur.Last, cur.Error, cur.Nodes = "", time.Time{}, now, st.Error, st.Nodes
				s.store.PutVolumeUsageState(cur, idx2)
			}
		}
		return // the next run starts after the interval (or when asked)
	}
	vols, err := s.hostVolumes()
	if err != nil {
		slog.Warn("volume usage: list volumes", "err", err)
		return
	}
	byNode, aliases := s.volumeMounts(vols)
	st.Requested, st.Error = false, ""
	if len(byNode) == 0 { // nothing to measure: records of volumes gone go too
		s.storeVolumeUsage(st, vols, nil, nil, now)
		st.Last = now
		s.store.PutVolumeUsageState(st, idx)
		return
	}
	id := render.VolumeUsageJobID(now)
	if _, _, err := s.nomad.Jobs().Register(render.VolumeUsageJob(id, s.volumeUsageImage, byNode, aliases), sysW); err != nil {
		slog.Warn("volume usage: register", "err", err)
		st.Error, st.Last = "the measuring job could not be registered: "+err.Error(), now
		s.store.PutVolumeUsageState(st, idx)
		return
	}
	st.Job, st.Started = id, now
	if err := s.store.PutVolumeUsageState(st, idx); err != nil {
		s.purgeJob(id, sysW) // someone else changed the state; try again later
	}
}

// volumeMounts groups the volumes by node, each with its directory in the
// alias of its node's volumes directory where the node has the alias plugin
// (aliases: node → alias). Aliases of volumes gone are removed here.
func (s *Server) volumeMounts(vols []hostVolume) (map[string][]render.VolumeMount, map[string]string) {
	byNode := map[string][]render.VolumeMount{}
	aliases := map[string]string{}
	dirs := map[string]string{}
	ids, nodes := map[string]bool{}, map[string]bool{}
	existing, err := s.systemVolumes()
	if err != nil {
		slog.Warn("volume usage: list aliases", "err", err)
	}
	for _, v := range vols {
		ids[v.ID], nodes[v.NodeID] = true, true
		if _, seen := dirs[v.NodeID]; !seen && existing != nil {
			name, dir, err := s.nodeVolumesAlias(existing, v.NodeID)
			if err != nil {
				slog.Warn("volume usage: alias of the volumes directory", "node", v.NodeID, "err", err)
			}
			if name != "" && err == nil {
				aliases[v.NodeID] = name
			}
			dirs[v.NodeID] = dir
		}
		m := render.VolumeMount{Name: v.Name, HostPath: v.HostPath}
		if aliases[v.NodeID] != "" {
			m.Dir = volumeDir(dirs[v.NodeID], v.HostPath)
		}
		byNode[v.NodeID] = append(byNode[v.NodeID], m)
	}
	if existing != nil {
		if err := s.pruneAliases(ids, nodes); err != nil {
			slog.Warn("volume usage: remove aliases of volumes gone", "err", err)
		}
	}
	return byNode, aliases
}

// hostVolume is a ready dynamic host volume with its node and host path.
type hostVolume struct {
	ID, Name, NodeID, HostPath string
}

// hostVolumes lists the ready host volumes of the default namespace with
// their host paths.
func (s *Server) hostVolumes() ([]hostVolume, error) {
	stubs, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []hostVolume
	for _, st := range stubs {
		if st.Namespace != "default" || st.State != api.HostVolumeStateReady || st.NodeID == "" {
			continue
		}
		hv, _, err := s.nomad.HostVolumes().Get(st.ID, &api.QueryOptions{Namespace: "default", AllowStale: true})
		if err != nil || hv == nil || hv.HostPath == "" || strings.ContainsAny(hv.HostPath, ":\n") {
			continue
		}
		out = append(out, hostVolume{ID: st.ID, Name: st.Name, NodeID: st.NodeID, HostPath: hv.HostPath})
	}
	return out, nil
}

// finishVolumeUsage stores what a finished measuring job printed and
// removes it; it reports false while the job still runs.
func (s *Server) finishVolumeUsage(st *store.VolumeUsageState, now time.Time) bool {
	job, _, err := s.nomad.Jobs().Info(st.Job, sysQ)
	gone := isNotFound(err)
	if err != nil && !gone {
		return false
	}
	timedOut := now.Sub(st.Started) > volumeUsageTimeout
	if !gone && job.Status != nil && *job.Status != "dead" && !timedOut {
		return false
	}
	results := map[string]render.VolumeUsageOutput{} // node ID →
	nodeErr := map[string]string{}
	if gone { // the nodes' and volumes' last numbers stay
		st.Error = "the measuring job disappeared before it was read"
		return true
	}
	allocs, _, err := s.nomad.Jobs().Allocations(st.Job, true, sysQ)
	if err != nil {
		return false // read again on the next round
	}
	latest := map[string]*api.AllocationListStub{} // per group
	for _, al := range allocs {
		if cur := latest[al.TaskGroup]; cur == nil || al.CreateIndex > cur.CreateIndex {
			latest[al.TaskGroup] = al
		}
	}
	for _, tg := range job.TaskGroups {
		node := strings.TrimPrefix(ptrStr(tg.Name), "node-")
		al := latest[ptrStr(tg.Name)]
		if al == nil {
			nodeErr[node] = "the measuring job was not placed on the node"
			continue
		}
		var out []byte
		if full, _, err := s.nomad.Allocations().Info(al.ID, sysQ); err == nil {
			out = s.logFiles(full, "du", "stdout", 1<<20)
		}
		res := render.ParseVolumeUsage(string(out))
		if len(res.KiB) > 0 {
			results[node] = res
			continue
		}
		msg := "the measuring job printed nothing"
		if timedOut && !failed(al) {
			msg = "the measuring job took too long and was stopped"
		}
		if ts := al.TaskStates["du"]; ts != nil {
			for _, e := range slices.Backward(ts.Events) {
				if e.DisplayMessage != "" && (e.Type == "Driver Failure" || e.FailsTask || e.Type == "Terminated") {
					msg += ": " + e.DisplayMessage
					break
				}
			}
		}
		nodeErr[node] = msg
	}
	s.purgeJob(st.Job, sysW)
	vols, err := s.hostVolumes()
	if err != nil {
		st.Error = "listing the volumes: " + err.Error()
		return true
	}
	s.storeVolumeUsage(st, vols, results, nodeErr, now)
	return true
}

// storeVolumeUsage records the measurements (results per node; nodeErr:
// the nodes whose group failed) in the owners' records and the nodes'
// disks in st; records of volumes that no longer exist are dropped.
func (s *Server) storeVolumeUsage(st *store.VolumeUsageState, vols []hostVolume, results map[string]render.VolumeUsageOutput,
	nodeErr map[string]string, now time.Time) {
	names := map[string]string{} // node ID → name
	if nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true}); err == nil {
		for _, n := range nodes {
			names[n.ID] = n.Name
		}
	}
	existing, err := s.store.ListVolumeUsage("")
	if err != nil {
		st.Error = "reading the stored sizes: " + err.Error()
		return
	}
	records := map[string]*store.VolumeUsage{}
	for _, r := range existing {
		records[r.Owner] = r
	}
	live := map[string]bool{} // volume names
	touched := map[string]bool{}
	for _, hv := range vols {
		owner, _, _, _, _, ok := app.VolumeOwner(hv.Name)
		if !ok {
			continue
		}
		live[hv.Name] = true
		r := records[owner]
		if r == nil {
			r = &store.VolumeUsage{Owner: owner}
			records[owner] = r
		}
		touched[owner] = true
		v := r.Volume(hv.Name)
		if v == nil {
			v = &store.VolumeSize{Name: hv.Name}
			r.Volumes = append(r.Volumes, v)
		}
		v.Shared = false
		v.NodeID, v.Node = hv.NodeID, cmp.Or(names[hv.NodeID], v.Node)
		res, measured := results[hv.NodeID]
		kib, listed := res.KiB[hv.Name]
		switch {
		case measured && listed && kib >= 0:
			v.Record(kib*1024, now)
		case measured && listed:
			v.Error = "du could not read the volume"
		case nodeErr[hv.NodeID] != "":
			v.Error = nodeErr[hv.NodeID]
		}
	}
	// Those on shared storage: JuiceFS counts them itself.
	shared, serr := s.sharedVolumeSizes()
	if serr != nil {
		slog.Warn("volume usage: shared storage", "err", serr)
	}
	for name, bytes := range shared {
		owner, _, _, _, isApp, ok := app.VolumeOwner(name)
		if !ok || !isApp {
			continue
		}
		live[name], touched[owner] = true, true
		r := records[owner]
		if r == nil {
			r = &store.VolumeUsage{Owner: owner}
			records[owner] = r
		}
		v := r.Volume(name)
		if v == nil {
			v = &store.VolumeSize{Name: name}
			r.Volumes = append(r.Volumes, v)
		}
		v.Shared, v.Node, v.NodeID = true, "", ""
		v.Record(bytes, now)
	}
	if serr != nil { // not known: the last sizes stay
		for owner, r := range records {
			for _, v := range r.Volumes {
				if v.Shared {
					live[v.Name], touched[owner] = true, true
					v.Error = "shared storage: " + serr.Error()
				}
			}
		}
	}
	// The nodes' disks, with their volumes' sizes and growth.
	nodes := map[string]*store.NodeDisk{}
	for id, res := range results {
		d := &store.NodeDisk{Name: names[id], Measured: now}
		if res.DiskParsed {
			d.TotalBytes, d.FreeBytes = res.TotalKiB*1024, res.AvailKiB*1024
		}
		nodes[id] = d
	}
	for id, msg := range nodeErr {
		d := &store.NodeDisk{Name: names[id], Error: msg}
		if old := st.Nodes[id]; old != nil { // keep the last numbers
			d.TotalBytes, d.FreeBytes, d.Measured = old.TotalBytes, old.FreeBytes, old.Measured
		}
		nodes[id] = d
	}
	for owner, r := range records {
		r.Volumes = slices.DeleteFunc(r.Volumes, func(v *store.VolumeSize) bool { return !live[v.Name] })
		slices.SortFunc(r.Volumes, func(a, b *store.VolumeSize) int { return strings.Compare(a.Name, b.Name) })
		for _, v := range r.Volumes {
			if d := nodes[v.NodeID]; d != nil && !v.Measured.IsZero() {
				d.Volumes++
				d.VolumeBytes += v.Bytes
				if g, ok := v.GrowthPerDay(); ok {
					d.GrowthPerDay += g
				}
			}
		}
		if !touched[owner] {
			r.Volumes = nil // removes the record
		}
		if err := s.store.PutVolumeUsage(r); err != nil {
			slog.Warn("volume usage: store", "owner", owner, "err", err)
		}
	}
	st.Nodes = nodes
}

// sharedVolumeSizes: the sizes of the volumes on shared storage by name.
func (s *Server) sharedVolumeSizes() (map[string]int64, error) {
	if rec, _, err := s.shared(false); rec == nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, c, err := s.sharedReady(ctx)
	if err != nil {
		return nil, err
	}
	vols, err := c.store.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	used, err := c.store.Used(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, v := range vols {
		if v.Label != "" && v.State != "deleting" {
			out[v.Label] = used[v.Name]
		}
	}
	return out, nil
}

// ownerSizes are the measured sizes of each owner's volumes.
type ownerSizes map[string]*store.VolumeUsage

// volumeSizes reads the measured sizes of the owners with the prefix (a
// project: "<project>--"); nil when they cannot be read (the volumes are
// then priced at the assumed size).
func (s *Server) volumeSizes(prefix string) ownerSizes {
	rs, err := s.store.ListVolumeUsage(prefix)
	if err != nil {
		return nil
	}
	out := ownerSizes{}
	for _, r := range rs {
		out[r.Owner] = r
	}
	return out
}

// apply adds owner's measured sizes to u (at most u.Volumes of them).
func (o ownerSizes) apply(owner string, u *app.Usage) {
	r := o[owner]
	if r == nil {
		return
	}
	sum, n := r.Bytes()
	if n > u.Volumes { // volumes no longer in the spec: price what the spec has
		sum, n = sum*int64(u.Volumes)/int64(n), u.Volumes
	}
	u.VolumeBytes += sum
	u.VolumesSized += n
}

// volumeView is one volume as the API shows it.
type volumeView struct {
	Name         string              `json:"name"`
	Owner        string              `json:"owner,omitempty"`
	Kind         string              `json:"kind,omitempty"` // app | addon
	Service      string              `json:"service,omitempty"`
	Volume       string              `json:"volume,omitempty"`
	Member       int                 `json:"member,omitempty"` // a database replica's volume
	Node         string              `json:"node,omitempty"`
	Shared       bool                `json:"shared,omitempty"` // on shared storage
	Bytes        *int64              `json:"bytes"`            // null: not measured yet
	GrowthPerDay *int64              `json:"growth_per_day"`
	Measured     time.Time           `json:"measured,omitzero"`
	Error        string              `json:"error,omitempty"`
	History      []store.VolumePoint `json:"history,omitempty"`
}

func viewVolume(v *store.VolumeSize, history bool) volumeView {
	owner, svc, vol, member, isApp, _ := app.VolumeOwner(v.Name)
	out := volumeView{Name: v.Name, Owner: owner, Kind: "addon", Service: svc, Volume: vol, Member: member, Node: v.Node, Shared: v.Shared,
		Measured: v.Measured, Error: v.Error}
	if isApp {
		out.Kind = "app"
	}
	if !v.Measured.IsZero() {
		b := v.Bytes
		out.Bytes = &b
		if g, ok := v.GrowthPerDay(); ok {
			out.GrowthPerDay = &g
		}
	}
	if history {
		out.History = v.History
	}
	return out
}

// ownerVolumes lists the volumes of an owner: the measured ones, and the
// expected ones (names) not measured yet.
func (s *Server) ownerVolumes(owner string, expected []string) []volumeView {
	out := []volumeView{}
	seen := map[string]bool{}
	if r, err := s.store.VolumeUsage(owner); err == nil {
		for _, v := range r.Volumes {
			out = append(out, viewVolume(v, true))
			seen[v.Name] = true
		}
	}
	for _, n := range expected {
		if !seen[n] {
			out = append(out, viewVolume(&store.VolumeSize{Name: n}, false))
		}
	}
	slices.SortFunc(out, func(a, b volumeView) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// volumesOut is the answer of an app's or database's volumes.
func (s *Server) volumesOut(owner string, expected []string) map[string]any {
	st, _, _ := s.store.VolumeUsageState()
	out := map[string]any{"volumes": s.ownerVolumes(owner, expected), "every_seconds": int(volumeUsageEvery.Seconds())}
	if st != nil && !st.Last.IsZero() {
		out["last_run"] = st.Last
	}
	return out
}

// GET /api/apps/{name}/volumes
func (s *Server) getAppVolumes(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var names []string
	for _, sv := range a.Services {
		for _, v := range sv.OwnVolumes() { // a shared one is listed with its owner
			names = append(names, a.VolumeName(sv.Name, v.Name))
		}
	}
	writeJSON(w, s.volumesOut(a.ID, names))
}

// GET /api/addons/{name}/volumes
func (s *Server) getDBVolumes(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	d.Defaults()
	n := 1
	if d.HA() {
		n = d.Members()
	}
	var names []string
	for i := range n {
		names = append(names, d.MemberVolume(i))
	}
	writeJSON(w, s.volumesOut(d.ID, names))
}

type nodeDiskView struct {
	ID string `json:"id"`
	*store.NodeDisk
	DaysToFull *float64 `json:"days_to_full,omitempty"` // at the volumes' growth
}

func nodeDisks(st *store.VolumeUsageState) []nodeDiskView {
	out := []nodeDiskView{}
	for id, d := range st.Nodes {
		v := nodeDiskView{ID: id, NodeDisk: d}
		if d.GrowthPerDay > 0 && d.TotalBytes > 0 {
			days := float64(d.FreeBytes) / float64(d.GrowthPerDay)
			v.DaysToFull = &days
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b nodeDiskView) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return out
}

// GET /api/volumes (admin): every volume, the nodes' disks, the last run.
func (s *Server) listVolumes(w http.ResponseWriter, r *http.Request) {
	st, _, err := s.store.VolumeUsageState()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	rs, err := s.store.ListVolumeUsage("")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	vols := []volumeView{}
	for _, rec := range rs {
		for _, v := range rec.Volumes {
			vols = append(vols, viewVolume(v, false))
		}
	}
	slices.SortFunc(vols, func(a, b volumeView) int {
		return cmp.Or(cmp.Compare(sizeOrNone(b.Bytes), sizeOrNone(a.Bytes)), strings.Compare(a.Name, b.Name))
	})
	out := map[string]any{"volumes": vols, "nodes": nodeDisks(st), "every_seconds": int(volumeUsageEvery.Seconds()),
		"running": st.Job != "", "requested": st.Requested}
	if !st.Last.IsZero() {
		out["last_run"] = st.Last
	}
	if st.Error != "" {
		out["error"] = st.Error
	}
	writeJSON(w, out)
}

// sizeOrNone sorts volumes not measured yet last.
func sizeOrNone(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

// POST /api/volumes/measure (admin): measure on the next round (within a
// minute) instead of waiting for the hour; while a run is in flight, once
// more after it.
func (s *Server) measureVolumes(w http.ResponseWriter, r *http.Request) {
	var err error
	for range 3 {
		st, idx, e := s.store.VolumeUsageState()
		if e != nil {
			err = e
			break
		}
		if !st.Requested {
			st.Requested = true
			if err = s.store.PutVolumeUsageState(st, idx); err != nil {
				continue
			}
		}
		accepted(w, map[string]any{"requested": true, "running": st.Job != ""})
		return
	}
	httpErr(w, 500, err)
}

func accepted(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(v)
}

// projectVolumes lists a project's volumes, largest first.
func (s *Server) projectVolumes(project string) ([]volumeView, error) {
	rs, err := s.store.ListVolumeUsage(project + app.Sep)
	if err != nil {
		return nil, err
	}
	out := []volumeView{}
	for _, rec := range rs {
		for _, v := range rec.Volumes {
			out = append(out, viewVolume(v, false))
		}
	}
	slices.SortFunc(out, func(a, b volumeView) int {
		return cmp.Or(cmp.Compare(sizeOrNone(b.Bytes), sizeOrNone(a.Bytes)), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

// ---------- the volume_high alert ----------

// volumeObservations: each measured volume's size and growth per day, in
// GB (a rule of kind volume_high with growth looks at the growth).
func (s *Server) volumeObservations(refs map[string]workloadRef) ([]observation, error) {
	rs, err := s.store.ListVolumeUsage("")
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, rec := range rs {
		ref, ok := refs[rec.Owner]
		if !ok {
			continue
		}
		for _, v := range rec.Volumes {
			if v.Measured.IsZero() {
				continue
			}
			vv := viewVolume(v, false)
			what := "volume " + v.Name
			switch {
			case vv.Volume != "":
				what = fmt.Sprintf("volume %s of service %s", vv.Volume, vv.Service)
			case vv.Member > 0:
				what = fmt.Sprintf("the data volume of member %d", vv.Member)
			default:
				what = "the data volume"
			}
			gb := float64(v.Bytes) / app.GiB
			out = append(out, observation{kind: "volume_high", target: v.Name, name: rec.Owner, project: ref.project, env: ref.env, ws: ref.name,
				value: gb, detail: func(th float64) string {
					return fmt.Sprintf("%s holds %s on node %s (alert at %g GB)", what, fmtBytes(v.Bytes), v.Node, th)
				}})
			if g, ok := v.GrowthPerDay(); ok {
				ggb := float64(g) / app.GiB
				out = append(out, observation{kind: "volume_high", target: v.Name + "/growth", growth: true, name: rec.Owner, project: ref.project,
					env: ref.env, ws: ref.name, value: ggb, detail: func(th float64) string {
						return fmt.Sprintf("%s grows by %s a day, now %s on node %s (alert at %g GB a day)", what, fmtBytes(g), fmtBytes(v.Bytes), v.Node, th)
					}})
			}
		}
	}
	return out, nil
}

// fmtBytes: 1.2 GB, 340 MB, 12 KB (powers of 1024, like the prices).
func fmtBytes(b int64) string {
	neg := b < 0
	if neg {
		b = -b
	}
	f, unit := float64(b), "B"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if f < 1024 {
			break
		}
		f, unit = f/1024, u
	}
	s := fmt.Sprintf("%.0f %s", f, unit)
	if unit != "B" && f < 10 {
		s = fmt.Sprintf("%.1f %s", f, unit)
	}
	if neg {
		s = "-" + s
	}
	return s
}

// ---------- the health check ----------

// checkVolumes: the nodes' disks against their volumes' growth, and
// whether measuring works.
func (s *Server) checkVolumes() healthCheck {
	const id, cat, title = "volumes", "data", "Volume disk space"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Docs: "/guide/volumes#disk-usage"}
	st, _, err := s.store.VolumeUsageState()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	if len(st.Nodes) == 0 && st.Last.IsZero() {
		c.Finding = "no volume measured yet"
		if st.Error != "" {
			c.Status, c.Finding = "warn", "measuring the volumes failed: "+st.Error
		}
		return c
	}
	var fails, warns []string
	for _, d := range nodeDisks(st) {
		name := cmp.Or(d.Name, d.ID)
		pctFree := 100.0
		if d.TotalBytes > 0 {
			pctFree = 100 * float64(d.FreeBytes) / float64(d.TotalBytes)
		}
		switch {
		case d.Error != "":
			warns = append(warns, fmt.Sprintf("%s: %s", name, d.Error))
		case pctFree < 100-healthDiskFail || (d.DaysToFull != nil && *d.DaysToFull < 3):
			fails = append(fails, diskLine(name, d))
		case pctFree < 100-healthDiskWarn || (d.DaysToFull != nil && *d.DaysToFull < 14):
			warns = append(warns, diskLine(name, d))
		}
	}
	if !st.Last.IsZero() && time.Since(st.Last) > volumeUsageStale && st.Job == "" {
		warns = append(warns, fmt.Sprintf("the last measurement is %s old", time.Since(st.Last).Round(time.Minute)))
	}
	switch {
	case len(fails) > 0:
		c.Status, c.Items = "fail", append(fails, warns...)
		c.Finding = "a node's disk is about to fill up with volumes: " + strings.Join(fails, "; ")
		c.Hint = "free space (delete unused volumes or data), grow the disk, or move a database to another node"
	case len(warns) > 0:
		c.Status, c.Items = "warn", warns
		c.Finding = strings.Join(warns, "; ")
		c.Hint = "see Cluster → Volumes for the largest and fastest-growing volumes"
	default:
		var total int64
		n := 0
		for _, d := range st.Nodes {
			total += d.VolumeBytes
			n += d.Volumes
		}
		c.Finding = fmt.Sprintf("%d volume(s) hold %s; every node has room for their growth", n, fmtBytes(total))
	}
	return c
}

func diskLine(name string, d nodeDiskView) string {
	s := fmt.Sprintf("%s: %s free of %s, volumes %s", name, fmtBytes(d.FreeBytes), fmtBytes(d.TotalBytes), fmtBytes(d.VolumeBytes))
	if d.DaysToFull != nil {
		s += fmt.Sprintf(", full in about %.0f days at %s a day", *d.DaysToFull, fmtBytes(d.GrowthPerDay))
	}
	return s
}
