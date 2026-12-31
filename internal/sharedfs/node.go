package sharedfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// PluginID is the CSI plugin's ID in Nomad.
	PluginID = "flotila-shared"
	// PluginName is what the plugin calls itself.
	PluginName = "shared.flotila.dev"
	// StageDir is the plugin task's directory Nomad names paths in
	// (csi_plugin's stage_publish_base_dir). The same directory on the
	// host is <data_dir>/client/csi/node/<PluginID>.
	StageDir = "/local/csi"
)

// Attachment is a volume this node holds, with what its mount needs.
type Attachment struct {
	Name, Role, Pass, Req string
	Passphrase, PEM       string
	S3
	UID int // owner of a new volume's root (0: root)
}

// dataDir is what the apps see of a volume: JuiceFS has files of its own
// (.trash, .accesslog) in the root.
const dataDir = "data"

// reader: the attachment only reads (a backup), next to the holder.
func reader(role string) bool { return strings.HasSuffix(role, ".ro") }

// Records is a node's access to the holder records.
type Records interface {
	Mine(ctx context.Context) ([]Attachment, error)
	Take(ctx context.Context, volume string) (bool, error)
	// Read gives access to read a volume, whoever holds it.
	Read(ctx context.Context, volume string) (Attachment, error)
	Want(ctx context.Context, volume, req string, fresh bool) error
	Release(ctx context.Context, volume, role string, clean bool) error
}

// NodeRecords: the functions of schema.sql, signed in as the node's role.
type NodeRecords struct{ DB *pgxpool.Pool }

func (r NodeRecords) Mine(ctx context.Context) ([]Attachment, error) {
	return r.attachments(ctx, "flotila.mine()")
}
func (r NodeRecords) Read(ctx context.Context, v string) (Attachment, error) {
	l, err := r.attachments(ctx, "flotila.read($1)", v)
	if err != nil || len(l) != 1 {
		return Attachment{}, cmp.Or(err, ErrNoVolume)
	}
	return l[0], nil
}
func (r NodeRecords) attachments(ctx context.Context, from string, args ...any) ([]Attachment, error) {
	rows, err := r.DB.Query(ctx, "select name, role, pass, req, passphrase, pem, bucket, access_key, secret_key from "+from, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (a Attachment, err error) {
		err = r.Scan(&a.Name, &a.Role, &a.Pass, &a.Req, &a.Passphrase, &a.PEM, &a.Bucket, &a.AccessKey, &a.SecretKey)
		return
	})
}
func (r NodeRecords) Take(ctx context.Context, v string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, "select flotila.take($1)", v).Scan(&ok)
	return
}
func (r NodeRecords) Want(ctx context.Context, v, req string, fresh bool) error {
	_, err := r.DB.Exec(ctx, "select flotila.want($1, $2, $3)", v, req, fresh)
	return err
}
func (r NodeRecords) Release(ctx context.Context, v, role string, clean bool) error {
	_, err := r.DB.Exec(ctx, "select flotila.release($1, $2, $3)", v, role, clean)
	return err
}

// Mounts are the filesystems on the machine (mount_linux.go).
type Mounts interface {
	// Mounted says whether something is mounted at path.
	Mounted(path string) bool
	// Start formats the volume if it is new and mounts it at path. The
	// mount's process outlives this one.
	Start(ctx context.Context, a Attachment, path string) error
	// Stop unmounts; clean says whether everything was written.
	Stop(path string) (clean bool)
	// Abort ends a mount at once: open requests on it fail.
	Abort(path string)
	// InUse says whether an instance still has the mount at path.
	InUse(path string) bool
	// Role of the mount at path ("" when it is not known).
	Role(path string) string
	// Staged lists the volumes mounted under the plugin's directory, not
	// those only read.
	Staged() map[string]string // volume -> path
	Bind(from, to string) error
	Unbind(path string) error
}

// Node is the CSI node service: a daemon on the machine, outside Nomad, so
// that neither a restart of Nomad nor of the plugin's task ends a mount.
type Node struct {
	csi.UnimplementedNodeServer
	csi.UnimplementedIdentityServer
	ID      string // the Nomad node's
	HostDir string // StageDir on the host
	Records Records
	Mounts  Mounts
	Wait    time.Duration // for a grant (default 50 s, below wantTTL)

	mu   sync.Mutex
	busy map[string]bool // volumes being staged or unstaged
	idle map[string]int  // held without a mount: rounds seen
}

// Listen serves CSI on a unix socket.
func (n *Node) Listen(ctx context.Context, l net.Listener) error {
	g := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, r any, i *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		start := time.Now()
		o, err := h(ctx, r)
		if v, ok := r.(interface{ GetVolumeId() string }); ok || err != nil {
			id := ""
			if ok {
				id = v.GetVolumeId()
			}
			slog.Info("csi", "call", filepath.Base(i.FullMethod), "volume", id, "took", time.Since(start).Round(time.Millisecond), "err", err)
		}
		return o, err
	}))
	csi.RegisterIdentityServer(g, n)
	csi.RegisterNodeServer(g, n)
	go func() { <-ctx.Done(); g.Stop() }()
	return g.Serve(l)
}

func (*Node) GetPluginInfo(context.Context, *csi.GetPluginInfoRequest) (*csi.GetPluginInfoResponse, error) {
	return &csi.GetPluginInfoResponse{Name: PluginName, VendorVersion: "1"}, nil
}
func (*Node) GetPluginCapabilities(context.Context, *csi.GetPluginCapabilitiesRequest) (*csi.GetPluginCapabilitiesResponse, error) {
	return &csi.GetPluginCapabilitiesResponse{}, nil
}
func (*Node) Probe(context.Context, *csi.ProbeRequest) (*csi.ProbeResponse, error) {
	return &csi.ProbeResponse{}, nil
}
func (n *Node) NodeGetInfo(context.Context, *csi.NodeGetInfoRequest) (*csi.NodeGetInfoResponse, error) {
	return &csi.NodeGetInfoResponse{NodeId: n.ID, MaxVolumesPerNode: 100}, nil
}
func (*Node) NodeGetCapabilities(context.Context, *csi.NodeGetCapabilitiesRequest) (*csi.NodeGetCapabilitiesResponse, error) {
	return &csi.NodeGetCapabilitiesResponse{Capabilities: []*csi.NodeServiceCapability{{Type: &csi.NodeServiceCapability_Rpc{
		Rpc: &csi.NodeServiceCapability_RPC{Type: csi.NodeServiceCapability_RPC_STAGE_UNSTAGE_VOLUME}}}}}, nil
}

// host is a path Nomad named, on the machine; only below the plugin's
// directory, whatever the caller asks.
func (n *Node) host(p string) (string, error) {
	rest, ok := strings.CutPrefix(filepath.Clean(p), StageDir+"/")
	if !ok {
		return "", status.Errorf(codes.InvalidArgument, "path %q is not below %s", p, StageDir)
	}
	return filepath.Join(n.HostDir, rest), nil
}

func (n *Node) lock(v string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.busy[v] {
		return false
	}
	if n.busy == nil {
		n.busy, n.idle = map[string]bool{}, map[string]int{}
	}
	n.busy[v] = true
	delete(n.idle, v)
	return true
}
func (n *Node) unlock(v string) { n.mu.Lock(); delete(n.busy, v); n.mu.Unlock() }

// await locks the volume once what runs on it is done: a second instance on
// this node, or a new one while the last one leaves.
func (n *Node) await(ctx context.Context, v string) bool {
	for end := time.Now().Add(n.wait()); !n.lock(v); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) || ctx.Err() != nil {
			return false
		}
	}
	return true
}

var errBusy = status.Error(codes.Aborted, "another operation on the volume is running")

func (n *Node) held(ctx context.Context, v string) (Attachment, bool, error) {
	l, err := n.Records.Mine(ctx)
	for _, a := range l {
		if a.Name == v {
			return a, true, nil
		}
	}
	return Attachment{}, false, err
}

// acquire takes the volume for this node: at once when this node had it last
// and unmounted it cleanly, else when the control plane has fenced it
// wherever it was.
func (n *Node) acquire(ctx context.Context, v string) (Attachment, error) {
	if ok, err := n.Records.Take(ctx, v); err != nil {
		return Attachment{}, err
	} else if ok {
		if a, ok, err := n.held(ctx, v); ok || err != nil {
			return a, err
		}
	}
	_, fresh, err := n.held(ctx, v) // held, but no mount of it: it died
	if err != nil {
		return Attachment{}, err
	}
	req := random()
	if err := n.Records.Want(ctx, v, req, fresh); err != nil {
		return Attachment{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, n.wait())
	defer cancel()
	for {
		one, stop := context.WithTimeout(ctx, 3*time.Second)
		a, ok, err := n.held(one, v)
		stop()
		if ok && a.Req == req {
			return a, nil
		}
		select {
		case <-ctx.Done():
			if err != nil {
				return a, fmt.Errorf("shared volume %s: %w", v, err)
			}
			return a, status.Errorf(codes.Unavailable, "shared volume %s is still in use on another node", v)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (n *Node) NodeStageVolume(ctx context.Context, r *csi.NodeStageVolumeRequest) (*csi.NodeStageVolumeResponse, error) {
	v := r.GetVolumeId()
	p, err := n.host(r.GetStagingTargetPath())
	if err != nil {
		return nil, err
	}
	if !ValidName(v) {
		return nil, status.Errorf(codes.InvalidArgument, "invalid volume %q", v)
	}
	switch r.GetVolumeCapability().GetAccessMode().GetMode() {
	case csi.VolumeCapability_AccessMode_SINGLE_NODE_READER_ONLY, csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY:
		return n.stageReader(ctx, v, p)
	}
	// Staged at another path (for a job of another namespace): that mount
	// goes on, and this one waits for its end.
	for end := time.Now().Add(n.wait()); ; {
		at := n.Mounts.Staged()[v]
		if at == "" || at == p {
			break
		}
		if a, ok, err := n.held(ctx, v); err != nil {
			return nil, err
		} else if !ok || n.Mounts.Role(at) != a.Role {
			break // fenced: Reconcile ends it
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return nil, status.Errorf(codes.Unavailable, "shared volume %s is still in use on this node", v)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if !n.await(ctx, v) {
		return nil, errBusy
	}
	defer n.unlock(v)
	if n.Mounts.Mounted(p) {
		// Staged already (Nomad asks again after a restart): keep it, if
		// it is still the holder's.
		if a, ok, err := n.held(ctx, v); err != nil {
			return nil, err
		} else if ok && n.Mounts.Role(p) == a.Role {
			return &csi.NodeStageVolumeResponse{}, nil
		}
		n.Mounts.Abort(p)
	}
	a, err := n.acquire(ctx, v)
	if err != nil {
		return nil, err
	}
	a.UID, _ = strconv.Atoi(r.GetVolumeContext()["uid"])
	if err := n.Mounts.Start(ctx, a, p); err != nil {
		n.Mounts.Abort(p)
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		n.Records.Release(c, v, a.Role, false)
		return nil, err
	}
	return &csi.NodeStageVolumeResponse{}, nil
}

// stageReader mounts a volume read-only, whoever holds it.
func (n *Node) stageReader(ctx context.Context, v, p string) (*csi.NodeStageVolumeResponse, error) {
	if !n.await(ctx, p) {
		return nil, errBusy
	}
	defer n.unlock(p)
	if n.Mounts.Mounted(p) {
		return &csi.NodeStageVolumeResponse{}, nil
	}
	a, err := n.Records.Read(ctx, v)
	if err != nil {
		return nil, err
	}
	if err := n.Mounts.Start(ctx, a, p); err != nil {
		n.Mounts.Abort(p)
		return nil, err
	}
	return &csi.NodeStageVolumeResponse{}, nil
}

func (n *Node) wait() time.Duration { return cmp.Or(n.Wait, 50*time.Second) }

func (n *Node) NodeUnstageVolume(ctx context.Context, r *csi.NodeUnstageVolumeRequest) (*csi.NodeUnstageVolumeResponse, error) {
	v := r.GetVolumeId()
	p, err := n.host(r.GetStagingTargetPath())
	if err != nil {
		return nil, err
	}
	if reader(n.Mounts.Role(p)) {
		v = p // not in the way of the holder's mount
	}
	if !n.lock(v) {
		return nil, errBusy
	}
	defer n.unlock(v)
	if !n.Mounts.Mounted(p) { // Reconcile gives it up if it is still held
		return &csi.NodeUnstageVolumeResponse{}, nil
	}
	if n.Mounts.InUse(p) {
		// An instance that started while the last one ended: the mount is
		// its now, and Nomad unstages again when it ends.
		slog.Info("shared volume: kept, another instance has it", "volume", v)
		return &csi.NodeUnstageVolumeResponse{}, nil
	}
	role := n.Mounts.Role(p)
	clean := n.Mounts.Stop(p)
	if !clean {
		n.Mounts.Abort(p)
	}
	if role != "" && !reader(role) {
		if err := n.Records.Release(ctx, v, role, clean); err != nil {
			slog.Warn("shared volume not released yet", "volume", v, "err", err) // Reconcile does it later
		}
	}
	return &csi.NodeUnstageVolumeResponse{}, nil
}

func (n *Node) NodePublishVolume(_ context.Context, r *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	from, err1 := n.host(r.GetStagingTargetPath())
	to, err2 := n.host(r.GetTargetPath())
	if err := errors.Join(err1, err2); err != nil {
		return nil, err
	}
	if !n.Mounts.Mounted(from) { // never a directory of the node's own disk
		return nil, status.Error(codes.FailedPrecondition, "the volume is not mounted on this node")
	}
	if n.Mounts.Mounted(to) {
		return &csi.NodePublishVolumeResponse{}, nil
	}
	return &csi.NodePublishVolumeResponse{}, n.Mounts.Bind(filepath.Join(from, dataDir), to)
}

func (n *Node) NodeUnpublishVolume(_ context.Context, r *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	to, err := n.host(r.GetTargetPath())
	if err != nil {
		return nil, err
	}
	return &csi.NodeUnpublishVolumeResponse{}, n.Mounts.Unbind(to)
}

// Reconcile brings mounts and records in line. A mount whose role is not the
// holder's was fenced while this node was away: it can commit nothing, but
// would try to sign in for ever. A volume held without a mount (the machine
// was restarted) is given up, so another node need not wait for this one.
func (n *Node) Reconcile(ctx context.Context) error {
	staged := n.Mounts.Staged()
	mine, err := n.Records.Mine(ctx)
	if err != nil {
		return err // not known: nothing is touched
	}
	roles := map[string]string{}
	for _, a := range mine {
		roles[a.Name] = a.Role
	}
	for v, p := range staged {
		if role := n.Mounts.Role(p); role != "" && role == roles[v] || !n.lock(v) {
			continue
		}
		// Asked again under the lock: it may have been staged just now.
		a, ok, err := n.held(ctx, v)
		if err == nil && (!ok || n.Mounts.Role(p) != a.Role) {
			slog.Warn("shared volume: ending a mount that is not the holder's any more", "volume", v)
			n.Mounts.Abort(p)
		}
		n.unlock(v)
	}
	for _, a := range mine {
		if _, ok := staged[a.Name]; ok {
			continue
		}
		n.mu.Lock()
		if n.idle == nil {
			n.busy, n.idle = map[string]bool{}, map[string]int{}
		}
		again := !n.busy[a.Name] && n.idle[a.Name] >= 1
		if !n.busy[a.Name] {
			n.idle[a.Name]++
		}
		n.mu.Unlock()
		if again && n.lock(a.Name) {
			if len(n.Mounts.Staged()[a.Name]) == 0 {
				slog.Warn("shared volume: held without a mount, giving it up", "volume", a.Name)
				if err := n.Records.Release(ctx, a.Name, a.Role, false); err != nil {
					slog.Warn("shared volume not released", "volume", a.Name, "err", err)
				}
			}
			n.unlock(a.Name)
		}
	}
	return nil
}
