package server

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// Shared storage: app volumes that are not tied to a node (DESIGN.md,
// internal/sharedfs). The control plane keeps which node holds a volume in
// the component's own Postgres and is the only one that moves a volume: a
// loop on every replica grants what the nodes ask for, taking a volume only
// from a node Nomad calls down. A second loop, under a lease, gives every
// node a sign-in and runs the CSI plugin. Without the control plane mounted
// volumes go on; they only cannot move.

const (
	sharedRecordFor = 5 * time.Second // the record is read again after this
	sharedLease     = time.Minute
	sharedWaitWarn  = 45 * time.Second
	sharedCertWarn  = 30 * 24 * time.Hour
	sharedSyncEvery = 30 * time.Second
)

// sharedConn is this replica's connection for one version of the record.
type sharedConn struct {
	primary *sharedfs.Primary
	db      *pgxpool.Pool
	store   *sharedfs.Store
	stop    context.CancelFunc

	initMu sync.Mutex
	ready  bool // the schema is there

	probeMu sync.Mutex
	probed  time.Time
	last    storageProbe
}

type sharedStorageState struct {
	sharedMu   sync.Mutex
	sharedRec  *store.SharedStorage
	sharedConn *sharedConn
	sharedRead time.Time
	sharedErr  string // the fence's last error, logged once
	sharedSeen sharedSeen
	// sharedPrimary makes the follower (tests: other ports).
	sharedPrimary func(servers []string, ca string) *sharedfs.Primary
}

func (s *Server) followPrimary(servers []string, ca string) *sharedfs.Primary {
	if s.sharedPrimary != nil {
		return s.sharedPrimary(servers, ca)
	}
	return sharedfs.NewPrimary(servers, func() []byte { return []byte(ca) })
}

func (s *Server) openShared(rec *store.SharedStorage) (*sharedConn, error) {
	ctx, cancel := context.WithCancel(context.Background())
	p := s.followPrimary(rec.Servers, rec.CA)
	db, err := sharedfs.Open(ctx, p, rec.User, rec.Password, 8)
	if err != nil {
		cancel()
		return nil, err
	}
	go p.Run(ctx)
	return &sharedConn{primary: p, db: db, stop: func() { cancel(); go db.Close() },
		store: &sharedfs.Store{DB: db, Down: s.nodeLost, Several: s.severalHolders}}, nil
}

// nodeLost: Nomad's leader calls the node down, or does not know it any more.
// Whoever is wrong about that loses no data: the fence cuts the node off
// before anybody else writes.
func (s *Server) nodeLost(ctx context.Context, id string) (bool, error) {
	n, _, err := s.nomad.Nodes().Info(id, (&api.QueryOptions{}).WithContext(ctx))
	if isNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("node %s: %w", id, err)
	}
	return n.Status == api.NodeStatusDown || n.Status == "disconnected", nil
}

// severalHolders: whether several instances may have the volume now, as the
// app is stored: not while its service waits for a restore or a move, whose
// job must be alone.
func (s *Server) severalHolders(_ context.Context, label string) (bool, error) {
	id, svc, _, _, isApp, ok := app.VolumeOwner(label)
	if !ok || !isApp {
		return false, nil
	}
	a, err := s.store.GetFresh(id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sv := a.Service(svc)
	return sv != nil && len(sv.Volumes) > 0 && !sv.OneWriter() && !a.RestoringService(svc), nil
}

func s3Endpoint(endpoint, region string) string {
	if endpoint == "" {
		return "https://s3." + cmpOrStr(region, "us-east-1") + ".amazonaws.com"
	}
	return strings.TrimSuffix(endpoint, "/")
}

// sharedS3 is the bucket as JuiceFS takes it.
func sharedS3(r *store.SharedStorage) sharedfs.S3 {
	return sharedfs.S3{Bucket: s3Endpoint(r.Endpoint, r.Region) + "/" + r.Bucket, AccessKey: r.AccessKey, SecretKey: r.SecretKey}
}

func sameSharedConn(a, b *store.SharedStorage) bool {
	return a.Setup == b.Setup && a.User == b.User && a.CA == b.CA && a.SharedStorageSecrets == b.SharedStorageSecrets && sharedS3(a) == sharedS3(b)
}

func sameServers(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// shared returns the record and this replica's connection, both nil when
// shared storage is not set up. fresh reads the record from the leader.
func (s *Server) shared(fresh bool) (*store.SharedStorage, *sharedConn, error) {
	s.sharedMu.Lock()
	defer s.sharedMu.Unlock()
	if !fresh && time.Since(s.sharedRead) < sharedRecordFor {
		return s.sharedRec, s.sharedConn, nil
	}
	q := store.Stale
	if fresh {
		q = nil
	}
	rec, err := s.store.GetSharedStorage(q)
	if err != nil {
		// Go on with what is known: grants need no Nomad variables.
		return s.sharedRec, s.sharedConn, err
	}
	s.sharedRead = time.Now()
	if old := s.sharedRec; old != nil && s.sharedConn != nil {
		if rec != nil && !fresh && rec.Index < old.Index {
			return old, s.sharedConn, nil // a server that is behind
		}
		if rec != nil && sameSharedConn(old, rec) && (sameServers(old.Servers, rec.Servers) || sameServers(rec.Servers, s.sharedConn.primary.Servers())) {
			s.sharedRec = rec
			return rec, s.sharedConn, nil
		}
		s.sharedConn.stop()
	}
	s.sharedRec, s.sharedConn = nil, nil
	if rec == nil {
		return nil, nil, nil
	}
	c, err := s.openShared(rec)
	if err != nil {
		s.sharedRead = time.Time{}
		return rec, nil, err
	}
	s.sharedRec, s.sharedConn = rec, c
	return rec, c, nil
}

// init makes the schema once per connection.
func (c *sharedConn) init(ctx context.Context, rec *store.SharedStorage) error {
	c.initMu.Lock()
	defer c.initMu.Unlock()
	if c.ready {
		return nil
	}
	if rec.Restoring() {
		if err := c.store.Restored(ctx, rec.Setup); err != nil {
			return err
		}
	} else if rec.Managed && rec.Used == rec.Setup {
		if err := c.store.There(ctx); err != nil {
			return err // apps must not start with empty volumes
		}
	}
	if err := c.store.Init(ctx, sharedS3(rec)); err != nil {
		return err
	}
	c.ready = true
	return nil
}

// SharedStorage runs on every replica until ctx ends.
func (s *Server) SharedStorage(ctx context.Context, every time.Duration) {
	go func() {
		t := time.NewTicker(sharedSyncEvery)
		defer t.Stop()
		for {
			s.loopRun("shared-storage", func() {
				if err := s.sharedSyncOnce(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
					slog.Warn("shared storage: " + err.Error())
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("shared-storage-grants", func() { s.sharedGrantOnce(ctx) })
		}
	}
}

// sharedGrantOnce gives volumes to the nodes that wait for them. Without a
// lease: a volume's record changes check-and-set, and an app must not wait
// for the lease of a replica that died with its node.
func (s *Server) sharedGrantOnce(ctx context.Context) {
	rec, c, _ := s.shared(false)
	if c == nil || c.primary.Address() == "" {
		return // not set up, or the health check says so
	}
	if s.writable() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := c.init(ctx, rec)
	if err == nil {
		err = c.store.FenceOnce(ctx)
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != "" && msg != s.sharedErr {
		slog.Warn("shared storage grants: " + msg)
	}
	s.sharedErr = msg
}

func storageRole(node string) string { return "node_" + strings.ReplaceAll(node, "-", "_") }

// sharedSyncOnce keeps the plugin, the nodes' sign-ins and the servers'
// addresses in line with the cluster.
func (s *Server) sharedSyncOnce(ctx context.Context, now time.Time) error {
	pruneStorage(now)
	if s.writable() != nil {
		return nil
	}
	if rec, _, err := s.shared(false); rec == nil {
		return err
	}
	if ok, err := s.store.TakeSharedStorageLease(replicaID, now, now.Add(sharedLease)); err != nil || !ok {
		return err
	}
	rec, c, err := s.shared(true)
	if rec == nil || c == nil {
		return err
	}
	if changed, err := s.followStorageRepository(rec); err != nil {
		slog.Warn("shared storage: " + err.Error()) // the bucket it had stays
	} else if changed {
		if rec, c, err = s.shared(true); rec == nil || c == nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, sharedLease-10*time.Second) // within the lease
	defer cancel()
	if rec.Managed {
		if err := s.syncStorageServers(rec, now); err != nil {
			return err
		}
		if len(rec.Servers) == 0 {
			return nil // none installed yet
		}
	}
	if rec.Restoring() {
		if err := s.finishStorageRestore(ctx, rec, c, now); err != nil {
			return fmt.Errorf("restore of the metadata: %w", err)
		}
	} else if rec.Managed && rec.Used != rec.Setup && c.init(ctx, rec) == nil {
		next := *rec
		next.Used = rec.Setup
		if err := s.store.PutSharedStorage(&next); err != nil {
			return err
		}
	}
	s.exportStorage(ctx)
	s.replaceStorageServer(ctx, rec, c, now)
	return errors.Join(s.syncStorageCSI(), s.syncStorageNodes(ctx, rec, c), s.limitSharedVolumes(ctx, c), c.store.SetKeys(ctx, sharedS3(rec)), c.store.FenceLost(ctx), s.syncStorageCopy(ctx, rec, c), s.purgeSharedVolumes(ctx, rec, c), s.updateStorageOnce(ctx, now))
}

func (s *Server) syncStorageNodes(ctx context.Context, rec *store.SharedStorage, c *sharedConn) error {
	if err := c.primary.Await(ctx); err != nil {
		return err
	}
	if err := c.init(ctx, rec); err != nil {
		return err
	}
	servers := slices.Sorted(slices.Values(c.primary.Servers()))
	if rec.Managed {
		servers = slices.Sorted(slices.Values(rec.Servers))
	}
	if !sameServers(servers, rec.Servers) { // one was replaced
		next := *rec
		next.Servers = servers
		if err := s.store.PutSharedStorage(&next); err != nil {
			return fmt.Errorf("the servers' addresses: %w", err)
		}
		slog.Info("shared storage: database servers", "were", rec.Servers, "are", servers)
	}
	nodes, _, err := s.nomad.Nodes().List((&api.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return fmt.Errorf("nodes: %w", err)
	}
	if len(nodes) == 0 {
		return nil // never take that for a cluster without nodes
	}
	known, err := c.store.Nodes(ctx)
	if err != nil {
		return err
	}
	var errs []error
	there := map[string]bool{}
	for _, n := range nodes {
		there[n.ID] = true
		if n.Status == api.NodeStatusReady {
			if err := s.syncStorageNode(ctx, n.ID, servers, rec.CA, c, known[n.ID] != ""); err != nil {
				errs = append(errs, fmt.Errorf("node %s: %w", n.Name, err))
			}
		}
	}
	// Nodes that left Nomad for good.
	ids, err := s.store.ListStorageNodes()
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			known[id] = storageRole(id)
		}
	}
	for id, role := range known {
		if there[id] {
			continue
		}
		if err := errors.Join(c.store.RemoveNode(ctx, role), s.store.DeleteStorageNode(id), s.store.DeleteStorageReport(id)); err != nil {
			errs = append(errs, fmt.Errorf("removing node %s: %w", id, err))
			continue
		}
		slog.Info("shared storage: node removed", "node", id)
	}
	return errors.Join(errs...)
}

// syncStorageNode: first the variable (not ready), then the database, then
// ready, so a crash in between repeats the rest with the same password.
func (s *Server) syncStorageNode(ctx context.Context, id string, servers []string, ca string, c *sharedConn, known bool) error {
	cur, err := s.store.GetStorageNode(id)
	if err != nil {
		return err
	}
	if cur != nil && cur.Ready && known && slices.Equal(cur.Servers, servers) && cur.CA == ca && cur.Version == releaseVersion() {
		return nil
	}
	next := &store.StorageNode{NodeID: id, Role: storageRole(id), Password: store.NewPassword()}
	if cur != nil {
		next = cur
	}
	next.Servers, next.CA, next.Version = servers, ca, releaseVersion()
	put := func() error {
		if err := s.store.PutStorageNode(next); err != nil {
			return err
		}
		got, err := s.store.GetStorageNode(id)
		if err == nil && (got == nil || got.Password != next.Password) {
			err = errors.New("its sign-in changed meanwhile")
		}
		if err == nil {
			next.Index = got.Index
		}
		return err
	}
	if !next.Ready || !known {
		next.Ready = false
		if err := put(); err != nil {
			return err
		}
		if err := c.store.AddNode(ctx, id, next.Role, next.Password); err != nil {
			return err
		}
	}
	next.Ready = true
	return put()
}

// controlPlaneImage is the image flotila itself runs as a job.
func (s *Server) controlPlaneImage() (string, error) {
	job, _, err := s.nomad.Jobs().Info("flotila", &api.QueryOptions{AllowStale: true})
	if err != nil {
		return "", fmt.Errorf("the control plane's job: %w", err)
	}
	for _, g := range job.TaskGroups {
		for _, t := range g.Tasks {
			if img, _ := t.Config["image"].(string); img != "" {
				return img, nil
			}
		}
	}
	return "", errors.New("the control plane's job has no image")
}

// syncStorageCSI registers the plugin when it is missing or another release's.
func (s *Server) syncStorageCSI() error {
	img, err := s.controlPlaneImage()
	if err != nil {
		return err
	}
	job := render.Stamp(render.StorageCSI(img))
	live, _, err := s.nomad.Jobs().Info(render.StorageCSIJob, &api.QueryOptions{Namespace: render.SystemNamespace})
	switch {
	case isNotFound(err):
	case err != nil:
		return err
	case live.Meta[render.SpecMeta] == job.Meta[render.SpecMeta] && (live.Stop == nil || !*live.Stop):
		return nil
	}
	if _, _, err := s.nomad.Jobs().Register(job, sysNS); err != nil {
		return fmt.Errorf("run %s: %w", render.StorageCSIJob, err)
	}
	s.noteJob(render.SystemNamespace, render.StorageCSIJob, "platform", "shared-storage")
	return nil
}

// ---------- API ----------

type sharedNodeView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// SignIn: the node has its access to the database.
	SignIn bool `json:"sign_in"`
	// Ready: its storage daemon answers Nomad, so volumes mount there.
	Ready bool `json:"ready"`
	// Agent: what the node agent says about the daemon it installs.
	Agent   string `json:"agent,omitempty"`
	Message string `json:"message,omitempty"`
}

type sharedVolumeView struct {
	sharedfs.Volume
	// App, Service and Volume the label names; Unused: no app has it.
	App             string `json:"app,omitempty"`
	Service         string `json:"service,omitempty"`
	Mount           string `json:"volume,omitempty"`
	Bytes           int64  `json:"bytes"`
	Unused          bool   `json:"unused,omitempty"`
	LimitBytes      int64  `json:"limit_bytes,omitempty"` // size_gb
	NodeName        string `json:"node_name,omitempty"`
	WaitingNodeName string `json:"waiting_node_name,omitempty"`
	// Holders are Volume's with the nodes' names.
	Holders []sharedHolderView `json:"holders,omitempty"`
}

type sharedHolderView struct {
	sharedfs.Holder
	NodeName string `json:"node_name"`
}

type sharedStorageView struct {
	Configured bool `json:"configured"`
	*store.SharedStorage
	CAExpires time.Time          `json:"ca_expires,omitzero"`
	Status    string             `json:"status,omitempty"`   // ok, warn, fail
	Problems  []string           `json:"problems,omitempty"` // the worst first
	Primary   string             `json:"primary,omitempty"`
	Members   []sharedfs.Member  `json:"members,omitempty"`
	Installed []storageHostView  `json:"installed,omitempty"`
	Nodes     []sharedNodeView   `json:"nodes,omitempty"`
	Volumes   []sharedVolumeView `json:"volumes,omitempty"`
	Copy      *storageCopyView   `json:"copy,omitempty"`
	// Repository: the cluster's backup repository, for the backup.
	Repository *storageRepoView `json:"repository,omitempty"`
	storageProbe
	issues []storageIssue // the problems alerts watch (storagemonitor.go)
	unread []string       // keys of issues not looked at this time
}

func (s *Server) sharedView(ctx context.Context) (*sharedStorageView, error) {
	rec, c, err := s.shared(true)
	if err != nil && rec == nil {
		return nil, err
	}
	if rec == nil {
		return &sharedStorageView{Repository: s.storageRepoView()}, nil
	}
	v := &sharedStorageView{Configured: true, SharedStorage: rec, Status: "ok", Repository: s.storageRepoView()}
	var fails, warns []string
	if rec.Restoring() {
		if since := time.Since(rec.Restore.Started); since < storageRestoreFor {
			warns = append(warns, "the metadata is being restored from its backup; apps with shared volumes start again when it is done")
		} else {
			warns = append(warns, fmt.Sprintf("the restore of the metadata has not finished for %d minutes: what its servers say below is the reason; it can be started again", int(since.Minutes())))
		}
	}
	fail := func(key, f string, a ...any) {
		fails = append(fails, fmt.Sprintf(f, a...))
		v.issue(key, fails[len(fails)-1], true)
	}
	warn := func(key, f string, a ...any) {
		warns = append(warns, fmt.Sprintf(f, a...))
		v.issue(key, warns[len(warns)-1], false)
	}
	if p := rec.Replaced; p != nil && p.Status == "failed" && len(rec.Hosts) > 0 {
		warn("server/"+p.Name, "replacing the lost database server %s failed: %s; flotila tries again an hour later", p.Name, p.Error)
	} else if p != nil && p.Status == "running" && time.Since(p.At) < storageLostFor {
		warn("", "the lost database server %s is being replaced", p.Name)
	}
	if u := rec.Update; u != nil && u.Status == "failed" && len(rec.Hosts) > 0 {
		warn("", "the update of the database servers stopped: %s", u.Error)
	}
	if v.CAExpires = caExpiry(rec.CA); time.Until(v.CAExpires) < sharedCertWarn {
		warn("ca", "the database servers' CA expires on %s", v.CAExpires.Format(time.DateOnly))
	}
	if rec.Backup != nil && rec.Backup.Repository && v.Repository.Reason != "" {
		warn("", "the backup still goes to %s, no longer to the cluster's backup repository: %s", rec.Backup.Bucket, v.Repository.Reason)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	names := map[string]string{}
	nodes, _, nerr := s.nomad.Nodes().List((&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if nerr != nil {
		warn("", "nodes: %v", nerr)
	}
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	reports, rerr := s.store.StorageReports()
	if rerr != nil {
		warn("", "reports: %v", rerr)
	}
	if rec.Managed {
		v.Installed = storageHosts(rec, reports, time.Now(), fail, warn)
	}
	if c == nil {
		fail("database", "%v", err)
	} else if rec.Managed && len(rec.Servers) == 0 {
		// storageHosts said so
	} else {
		known, dbErr := s.sharedDatabase(ctx, rec, c, v, names)
		if dbErr != nil {
			fail("database", "the metadata database: %v; mounted volumes cannot write until it is back", dbErr)
			v.unread = append(v.unread, "standby", "volume/")
		} else {
			streaming := 0
			for _, m := range v.Members {
				switch {
				case m.Role != "leader" && m.State == "streaming":
					streaming++
				case m.State != "running" && m.State != "streaming":
					warn("server/"+m.Name, "database server %s (%s) is %s", m.Name, m.Host, m.State)
				}
			}
			if streaming == 0 {
				key := "standby"
				if len(rec.Servers) < 2 {
					key = "" // there never was one
				}
				warn(key, "no standby database server follows the primary: losing the primary now stops every shared volume")
			}
		}
		v.storageProbe = c.probe(ctx, rec, dbErr == nil)
		if v.S3Error != "" {
			fail("s3", "the bucket %s does not answer: %s; files cannot be read or saved", rec.Bucket, v.S3Error)
		}
		healthy, perr := s.storagePluginNodes(ctx)
		if perr != nil {
			warn("", "the CSI plugin: %v", perr)
			v.unread = append(v.unread, "mount/")
		}
		for _, n := range nodes {
			nv := sharedNodeView{ID: n.ID, Name: n.Name, Status: n.Status, SignIn: known[n.ID] != "", Ready: healthy[n.ID],
				Agent: reports[n.ID]["state"], Message: reports[n.ID]["message"]}
			v.Nodes = append(v.Nodes, nv)
			if n.Status == api.NodeStatusReady && !nv.Ready && perr == nil {
				why := n.Name
				if nv.Message != "" {
					why += " (" + nv.Message + ")"
				}
				warn("mount/"+n.ID, "shared volumes do not mount on %s", why)
			}
		}
		for _, x := range v.Volumes {
			var on []string
			for _, h := range x.Holders {
				if h.State == "held" && h.Node != x.WaitingNode {
					on = append(on, h.NodeName)
				}
			}
			// Beside others a node gets it within a second or two.
			if x.WaitingNode != "" && len(on) > 0 && (len(on) == 1 || time.Since(x.WaitingSince) > 15*time.Second) {
				warn("volume/"+x.Name, "volume %s is in use on %s; %s waits for it", x.Name, strings.Join(on, ", "), x.WaitingNodeName)
			} else if x.State == "fencing" && x.WaitingNode == "" { // detached by hand
				warn("volume/"+x.Name, "volume %s was taken from %s and no node asks for it: restart the app if its instance has I/O errors", x.Name, x.NodeName)
			} else if x.State == "fencing" {
				warn("volume/"+x.Name, "volume %s is being taken from %s", x.Name, x.NodeName)
			}
		}
	}
	var held int64
	for _, x := range v.Volumes {
		if x.State != "deleting" {
			held += x.Bytes
		}
	}
	v.Copy = s.storageCopyView(rec, held, warn)
	if v.Problems = append(fails, warns...); len(fails) > 0 {
		v.Status = "fail"
	} else if len(warns) > 0 {
		v.Status = "warn"
	}
	return v, nil
}

func (s *Server) sharedDatabase(ctx context.Context, rec *store.SharedStorage, c *sharedConn, v *sharedStorageView, names map[string]string) (map[string]string, error) {
	wait, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := c.primary.Await(wait); err != nil {
		return nil, err
	}
	v.Primary = c.primary.Address()
	if err := c.init(ctx, rec); err != nil {
		return nil, err
	}
	var err error
	if v.Members, err = c.primary.Members(ctx); err != nil {
		return nil, err
	}
	vols, err := c.store.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	sizes, err := c.store.Used(ctx)
	if err != nil {
		return nil, err
	}
	used, uerr := s.sharedVolumesUsed()
	if uerr != nil {
		return nil, uerr
	}
	for _, x := range vols {
		limit, isUsed := used[x.Label]
		vv := sharedVolumeView{Volume: x, Bytes: sizes[x.Name], Unused: x.State != "deleting" && !isUsed, LimitBytes: limit,
			NodeName: cmpOrStr(names[x.Node], x.Node), WaitingNodeName: cmpOrStr(names[x.WaitingNode], x.WaitingNode)}
		for _, h := range x.Holders {
			vv.Holders = append(vv.Holders, sharedHolderView{h, cmpOrStr(names[h.Node], h.Node)})
		}
		vv.App, vv.Service, vv.Mount, _, _, _ = app.VolumeOwner(x.Label)
		v.Volumes = append(v.Volumes, vv)
	}
	return c.store.Nodes(ctx)
}

// storagePluginNodes: the nodes whose daemon answers Nomad.
func (s *Server) storagePluginNodes(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	p, _, err := s.nomad.CSIPlugins().Info(sharedfs.PluginID, (&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if isNotFound(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	for id, n := range p.Nodes {
		out[id] = n != nil && n.Healthy
	}
	return out, nil
}

// caCerts parses a PEM bundle of CA certificates.
func caCerts(text string) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for rest := []byte(text); ; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("%s: only certificates belong here", b.Type)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, err
		}
		if !c.IsCA {
			return nil, fmt.Errorf("%s is not a CA", c.Subject)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("no PEM certificate")
	}
	return out, nil
}

// caExpiry: until when at least one CA of the bundle is valid.
func caExpiry(text string) (end time.Time) {
	l, _ := caCerts(text)
	for _, c := range l {
		if c.NotAfter.After(end) {
			end = c.NotAfter
		}
	}
	return end.UTC()
}

// GET /api/shared-storage (admin): the setting without its secrets, the
// database servers, nodes and volumes.
func (s *Server) getSharedStorage(w http.ResponseWriter, r *http.Request) {
	v, err := s.sharedView(r.Context())
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

type sharedStorageBody struct {
	// Managed: flotila installs the database servers; servers, user,
	// password and ca are its own then.
	Managed   bool               `json:"managed"`
	Backup    *storageBackupBody `json:"backup"`
	Replace   *bool              `json:"replace"` // omitted: kept
	Servers   []string           `json:"servers"`
	User      string             `json:"user"`
	Password  string             `json:"password"`
	CA        string             `json:"ca"`
	Endpoint  string             `json:"endpoint"`
	Region    string             `json:"region"`
	Bucket    string             `json:"bucket"`
	AccessKey string             `json:"access_key"`
	SecretKey string             `json:"secret_key"`
}

var pgUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func checkSharedStorage(r *store.SharedStorage) error {
	if len(r.Servers) == 0 && !r.Managed || len(r.Servers) > 5 {
		return errors.New("servers: the IP addresses of the database servers (1 to 5)")
	}
	for i, h := range r.Servers {
		a, err := netip.ParseAddr(h)
		if err != nil {
			return fmt.Errorf("servers: %q is not an IP address", h)
		}
		if slices.Contains(r.Servers[:i], h) {
			return fmt.Errorf("servers: %s is there twice", h)
		}
		if err := netguard.Private.CheckAddr(netip.AddrPortFrom(a, 5432)); err != nil {
			return fmt.Errorf("servers: %w", err)
		}
	}
	if !pgUserRe.MatchString(r.User) {
		return errors.New("user: the owner role in the database")
	}
	if r.Password == "" {
		return errors.New("password: required")
	}
	if _, err := caCerts(r.CA); err != nil {
		return fmt.Errorf("ca: %w", err)
	}
	if time.Until(caExpiry(r.CA)) <= 0 {
		return errors.New("ca: expired")
	}
	return checkStorageBucket(r.Endpoint, r.Region, r.Bucket, r.AccessKey, r.SecretKey)
}

func checkStorageBucket(endpoint, region, bucket, access, secret string) error {
	if !s3BucketRe.MatchString(bucket) {
		return errors.New("bucket: not a bucket name")
	}
	if region != "" && !s3RegionRe.MatchString(region) {
		return errors.New("region: not a region")
	}
	if access == "" || secret == "" {
		return errors.New("access_key and secret_key are required")
	}
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
		return errors.New("endpoint: https://<host> of the S3 service, without the bucket")
	}
	if u.Scheme != "https" {
		if a, err := netip.ParseAddr(u.Hostname()); u.Scheme != "http" || err != nil || !a.IsPrivate() && !a.IsLoopback() {
			return errors.New("endpoint: https is required (http only to a private IP address)")
		}
	}
	if err := netguard.Private.CheckURL(endpoint); err != nil {
		return fmt.Errorf("endpoint: %w", err)
	}
	return nil
}

// trySharedStorage signs in and writes a test object, so that a wrong
// setting never gets to the nodes.
func (s *Server) trySharedStorage(ctx context.Context, r *store.SharedStorage) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !r.Managed { // its own servers may be starting right now
		if err := s.tryDatabase(ctx, r); err != nil {
			return err
		}
	}
	if err := s3check.Check(ctx, s3check.Config{Endpoint: r.Endpoint, Region: r.Region, Bucket: r.Bucket, AccessKey: r.AccessKey, SecretKey: r.SecretKey}, "", nil); err != nil {
		return fmt.Errorf("bucket: %w", err)
	}
	if b := r.Backup; b != nil {
		if err := s3check.Check(ctx, s3check.Config{Endpoint: b.Endpoint, Region: b.Region, Bucket: b.Bucket, AccessKey: r.BackupAccessKey, SecretKey: r.BackupSecretKey}, b.Path+"/", nil); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
	}
	return nil
}

func (s *Server) tryDatabase(ctx context.Context, r *store.SharedStorage) error {
	c, err := s.openShared(r)
	if err != nil {
		return err
	}
	defer c.stop()
	if err := c.primary.Await(ctx); err != nil {
		return fmt.Errorf("servers: %w answers on port 8008 of %s with a certificate of this CA", err, strings.Join(r.Servers, ", "))
	}
	var super bool
	if err := c.db.QueryRow(ctx, "select rolsuper from pg_roles where rolname = current_user").Scan(&super); err != nil {
		return fmt.Errorf("signing in to database %s: %w", sharedfs.Database, err)
	}
	if !super {
		return fmt.Errorf("user: %s must be a superuser of this database server (it makes a role per mount and ends its sessions)", r.User)
	}
	return nil
}

// PUT /api/shared-storage (admin): the database servers and the bucket.
// Omitted secrets are kept. Both are tried before anything is saved.
func (s *Server) putSharedStorage(w http.ResponseWriter, r *http.Request) {
	var b sharedStorageBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	old, conn, err := s.shared(true)
	if err != nil && old == nil {
		httpErr(w, 502, err)
		return
	}
	next := &store.SharedStorage{User: cmpOrStr(b.User, "postgres"), CA: strings.TrimSpace(b.CA) + "\n",
		Endpoint: strings.TrimSuffix(strings.TrimSpace(b.Endpoint), "/"), Region: strings.TrimSpace(b.Region), Bucket: strings.TrimSpace(b.Bucket),
		ChangedBy: who(r).Name, ChangedAt: time.Now().UTC(),
		SharedStorageSecrets: store.SharedStorageSecrets{Password: b.Password, AccessKey: b.AccessKey, SecretKey: b.SecretKey}}
	for _, h := range b.Servers {
		h = strings.TrimSpace(h)
		if ip := net.ParseIP(h); ip != nil {
			h = ip.String()
		}
		next.Servers = append(next.Servers, h)
	}
	if old != nil {
		next.Index = old.Index
		next.Password = cmpOrStr(next.Password, old.Password)
		next.AccessKey = cmpOrStr(next.AccessKey, old.AccessKey)
		next.SecretKey = cmpOrStr(next.SecretKey, old.SecretKey)
		if strings.TrimSpace(b.CA) == "" {
			next.CA = old.CA
		}
	}
	if b.Backup != nil && b.Backup.Repository {
		if err := s.fillStorageRepository(b.Backup); err != nil {
			httpErr(w, 422, fmt.Errorf("backup: %w", err))
			return
		}
	}
	if old != nil && old.Restoring() {
		httpErr(w, 409, errors.New("the metadata is being restored: change the settings when it is done"))
		return
	}
	if err := manageStorage(next, old, &b, time.Now()); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := checkSharedStorage(next); err != nil {
		httpErr(w, 422, err)
		return
	}
	if old != nil && sharedS3(old).Bucket != sharedS3(next).Bucket {
		// The files are there. (Other keys go to the volumes with the next sync.)
		if n, err := sharedVolumeCount(r.Context(), old, conn); err != nil {
			httpErr(w, 409, fmt.Errorf("the bucket cannot change while it is not known whether there are volumes: %w", err))
			return
		} else if n > 0 {
			httpErr(w, 409, fmt.Errorf("the bucket cannot change while there are shared volumes (%d)", n))
			return
		}
	}
	if err := s.trySharedStorage(r.Context(), next); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutSharedStorage(next); err != nil {
		if errors.As(err, new(api.ErrCASConflict)) {
			httpErr(w, 409, errors.New("the shared storage setting changed meanwhile; try again"))
			return
		}
		httpErr(w, 502, err)
		return
	}
	slog.Info("shared storage set", "servers", next.Servers, "bucket", next.Bucket, "by", next.ChangedBy)
	s.getSharedStorage(w, r)
}

func sharedVolumeCount(ctx context.Context, rec *store.SharedStorage, c *sharedConn) (int, error) {
	if c == nil {
		return 0, errors.New("no connection to the metadata database")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.primary.Await(ctx); err != nil {
		return 0, err
	}
	if err := c.init(ctx, rec); err != nil {
		return 0, err
	}
	l, err := c.store.Volumes(ctx)
	return len(l), err
}

// DELETE /api/shared-storage (admin): the plugin stops and the nodes lose
// their access; the servers and the bucket are left as they are. ?force=true:
// also when the database does not answer.
func (s *Server) deleteSharedStorage(w http.ResponseWriter, r *http.Request) {
	rec, c, err := s.shared(true)
	if rec == nil {
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		httpErr(w, 404, errors.New("shared storage is not set up"))
		return
	}
	n, err := sharedVolumeCount(r.Context(), rec, c)
	if n > 0 {
		httpErr(w, 409, fmt.Errorf("there are shared volumes (%d): delete them first", n))
		return
	}
	if err != nil && r.URL.Query().Get("force") != "true" {
		httpErr(w, 409, fmt.Errorf("it is not known whether there are volumes: %w (?force=true removes it anyway)", err))
		return
	}
	// The record first: without it no replica puts the rest back.
	if err := s.store.DeleteSharedStorage(rec.Index); err != nil {
		httpErr(w, 409, fmt.Errorf("the shared storage setting changed meanwhile; try again: %w", err))
		return
	}
	s.shared(true)
	errs := []error{s.purgeJob(render.StorageCSIJob, sysNS), s.removeStorageCopy()}
	ids, err := s.store.ListStorageNodes()
	errs = append(errs, err)
	for _, id := range ids {
		errs = append(errs, s.store.DeleteStorageNode(id), s.store.DeleteStorageReport(id))
	}
	for _, h := range rec.Hosts {
		errs = append(errs, s.retireStorageServer(h.Name))
	}
	if err := errors.Join(errs...); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("shared storage removed", "by", who(r).Name)
	w.WriteHeader(204)
}

// POST /api/shared-storage/volumes/{name}/detach (admin): take a volume from
// the node that holds it although Nomad calls the node ready. ?node=ID: only
// from that one, when several have it.
func (s *Server) detachSharedVolume(w http.ResponseWriter, r *http.Request) {
	rec, c, err := s.shared(true)
	if c == nil {
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		httpErr(w, 404, errors.New("shared storage is not set up"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	name := r.PathValue("name")
	err = c.primary.Await(ctx)
	if err == nil {
		err = c.init(ctx, rec)
	}
	if err == nil {
		err = c.store.Detach(ctx, name, r.URL.Query().Get("node"))
	}
	switch {
	case errors.Is(err, sharedfs.ErrNoVolume):
		httpErr(w, 404, err)
		return
	case err != nil:
		httpErr(w, 502, err)
		return
	}
	slog.Info("shared volume detached", "volume", name, "by", who(r).Name)
	w.WriteHeader(204)
}

// checkSharedStorageHealth is the health check (none while it is not set up).
func (s *Server) checkSharedStorageHealth(ctx context.Context) []healthCheck {
	const id, cat, title = "shared_storage", "data", "Shared storage"
	v, err := s.sharedView(ctx)
	if err != nil {
		return []healthCheck{unknownCheck(id, cat, title, err)}
	}
	if !v.Configured {
		return nil
	}
	c := healthCheck{ID: id, Category: cat, Title: title, Status: v.Status, Docs: "/guide/shared-storage"}
	if len(v.Problems) == 0 {
		c.Finding = fmt.Sprintf("%d database servers in sync, %d volumes, %d nodes ready", len(v.Members), len(v.Volumes), len(v.Nodes))
		return []healthCheck{c}
	}
	c.Finding, c.Items = v.Problems[0], v.Problems
	c.Hint = "GET /api/shared-storage shows the database servers, nodes and volumes"
	return []healthCheck{c}
}
