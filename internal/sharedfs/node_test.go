package sharedfs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
)

type fakeRecords struct {
	mine    map[string]Attachment
	idle    map[string]Attachment
	refuse  bool
	down    bool
	grants  int
	release []string
}

func (f *fakeRecords) Mine(context.Context) (l []Attachment, err error) {
	if f.down {
		return nil, errors.New("no database")
	}
	for _, a := range f.mine {
		l = append(l, a)
	}
	return
}
func (f *fakeRecords) Take(_ context.Context, v string) (bool, error) {
	a, ok := f.idle[v]
	if ok {
		f.mine[v] = a
		delete(f.idle, v)
	}
	return ok, nil
}
func (f *fakeRecords) Read(_ context.Context, v string) (Attachment, error) {
	return Attachment{Name: v, Role: v + ".ro"}, nil
}
func (f *fakeRecords) Want(_ context.Context, v, req string, _ bool) error {
	if !f.refuse {
		f.grants++
		f.mine[v] = Attachment{Name: v, Role: v + "." + req, Req: req}
	}
	return nil
}
func (f *fakeRecords) Release(_ context.Context, v, role string, clean bool) error {
	if a := f.mine[v]; a.Role == role {
		delete(f.mine, v)
		if clean {
			f.idle[v] = a
		}
		f.release = append(f.release, v)
	}
	return nil
}

type fakeMounts struct {
	roles map[string]string // path -> role
	inUse bool
	fail  bool
	dirty bool
	abort int
}

func (m *fakeMounts) Mounted(p string) bool { _, ok := m.roles[p]; return ok }
func (m *fakeMounts) Start(_ context.Context, a Attachment, p string) error {
	if m.fail {
		return errors.New("S3 does not answer")
	}
	m.roles[p] = a.Role
	return nil
}
func (m *fakeMounts) Stop(p string) bool {
	if m.dirty {
		return false
	}
	delete(m.roles, p)
	return true
}
func (m *fakeMounts) InUse(string) bool    { return m.inUse }
func (m *fakeMounts) Abort(p string)       { m.abort++; delete(m.roles, p) }
func (m *fakeMounts) Role(p string) string { return m.roles[p] }
func (m *fakeMounts) Staged() map[string]string {
	if len(m.roles) == 0 {
		return nil
	}
	return map[string]string{"v": stagedAt}
}
func (m *fakeMounts) Bind(from, to string) error { return nil }
func (m *fakeMounts) Unbind(string) error        { return nil }

const stagedAt = "/host/staging/default/v/rw"

func TestNode(t *testing.T) {
	ctx := t.Context()
	r := &fakeRecords{mine: map[string]Attachment{}, idle: map[string]Attachment{}}
	m := &fakeMounts{roles: map[string]string{}}
	n := &Node{ID: "n1", HostDir: "/host", Records: r, Mounts: m, Wait: 400 * time.Millisecond}
	stage := func() error {
		_, err := n.NodeStageVolume(ctx, &csi.NodeStageVolumeRequest{VolumeId: "v", StagingTargetPath: StageDir + "/staging/default/v/rw"})
		return err
	}
	unstage := func() {
		if _, err := n.NodeUnstageVolume(ctx, &csi.NodeUnstageVolumeRequest{VolumeId: "v", StagingTargetPath: StageDir + "/staging/default/v/rw"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := stage(); err != nil || r.grants != 1 {
		t.Fatal(err, r.grants)
	}
	if err := stage(); err != nil || r.grants != 1 || m.abort != 0 { // asked again: the mount stays
		t.Fatal("staged twice:", err, r.grants, m.abort)
	}
	m.inUse = true // another instance started while the last one ended
	unstage()
	if m.inUse = false; !m.Mounted(stagedAt) || len(r.release) != 0 {
		t.Fatal("unmounted below an instance")
	}
	// Two instances at once: the second waits for the first's mount.
	n.lock("v")
	go func() { time.Sleep(150 * time.Millisecond); n.unlock("v") }()
	if err := stage(); err != nil || r.grants != 1 {
		t.Fatal("beside another operation:", err, r.grants)
	}
	unstage()
	if err := stage(); err != nil || r.grants != 1 { // taken back without the control plane
		t.Fatal(err, r.grants)
	}
	m.dirty = true
	unstage()
	m.dirty = false
	if err := stage(); err != nil || r.grants != 2 {
		t.Fatal("after a mount that did not end cleanly:", err, r.grants)
	}

	// Fenced and given back to this very node under another role: the old
	// mount goes, whatever node the record names.
	r.mine["v"] = Attachment{Name: "v", Role: "v.other"}
	r.down = true
	if n.Reconcile(ctx) == nil || !m.Mounted(stagedAt) {
		t.Fatal("a mount was ended while the records cannot be read")
	}
	r.down = false
	if err := n.Reconcile(ctx); err != nil || m.Mounted(stagedAt) {
		t.Fatal("the old mount stays", err)
	}
	// Held without a mount (a reboot): given up, not in the first round.
	r.release = nil
	n.Reconcile(ctx)
	first := len(r.release)
	n.Reconcile(ctx)
	if first != 0 || len(r.release) != 1 || len(r.idle) != 0 {
		t.Fatal("not given up:", first, r.release, r.idle)
	}

	m.fail = true
	if stage() == nil || len(r.mine) != 0 {
		t.Fatal("a failed mount keeps the volume")
	}
	m.fail = false
	r.refuse = true
	if err := stage(); err == nil || m.Mounted(stagedAt) {
		t.Fatal("mounted without a grant")
	}

	// Only below the plugin's directory, and never an empty directory.
	for _, p := range []string{"/etc", StageDir + "/../../etc", StageDir, ""} {
		if _, err := n.NodeUnpublishVolume(ctx, &csi.NodeUnpublishVolumeRequest{VolumeId: "v", TargetPath: p}); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if _, err := n.NodePublishVolume(ctx, &csi.NodePublishVolumeRequest{VolumeId: "v", StagingTargetPath: StageDir + "/staging/default/v/rw", TargetPath: StageDir + "/per-alloc/x"}); err == nil {
		t.Error("published without a mount")
	}
}
