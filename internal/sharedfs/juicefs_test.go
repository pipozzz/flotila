package sharedfs

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Two nodes with real mounts of one volume. By hand, as root with /dev/fuse:
// FLOTILA_TEST_POSTGRES, FLOTILA_TEST_JUICEFS (the binary) and FLOTILA_TEST_S3
// ("<http://host/bucket> <access key> <secret key>").
func TestJuiceFSMany(t *testing.T) {
	base, bin, s3 := os.Getenv("FLOTILA_TEST_POSTGRES"), os.Getenv("FLOTILA_TEST_JUICEFS"), strings.Fields(os.Getenv("FLOTILA_TEST_S3"))
	if base == "" || bin == "" || len(s3) != 3 {
		t.Skip("no Postgres, JuiceFS and S3 to test with")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	admin.Exec(ctx, "drop database if exists "+Database+" with (force)")
	if _, err := admin.Exec(ctx, "create database "+Database); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + Database
	as := func(role, pass string) *pgxpool.Pool {
		w := *u
		if role != "" {
			w.User = url.UserPassword(role, pass)
		}
		p, err := pgxpool.New(ctx, w.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	var mu sync.Mutex
	several, down := true, ""
	s := &Store{DB: as("", ""),
		Down:    func(_ context.Context, n string) (bool, error) { mu.Lock(); defer mu.Unlock(); return n == down, nil },
		Several: func(context.Context, string) (bool, error) { mu.Lock(); defer mu.Unlock(); return several, nil }}
	if err := s.Init(ctx, S3{s3[0], s3[1], s3[2]}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ; ctx.Err() == nil; time.Sleep(time.Second) {
			if err := s.FenceOnce(ctx); err != nil {
				t.Log("fence:", err)
			}
		}
	}()
	v, err := s.Ensure(ctx, "p--e--a.data-data")
	if err != nil {
		t.Fatal(err)
	}
	type machine struct {
		*Node
		j *JuiceFS
	}
	node := func(id string) machine {
		dir := filepath.Join("/srv", id)
		j := &JuiceFS{Binary: bin, HostDir: dir + "/csi", RunDir: dir + "/run", Cache: dir + "/cache", LogFile: dir + "/log", Meta: net.JoinHostPort(u.Hostname(), u.Port())}
		os.MkdirAll(j.HostDir, 0o700)
		return machine{&Node{ID: id, HostDir: j.HostDir, Records: addNode(t, s, as, id), Mounts: j}, j}
	}
	a, b := node("a"), node("b")
	stage := StageDir + "/staging/default/x/rw"
	up := func(n machine, alloc string) (string, error) {
		if _, err := n.NodeStageVolume(ctx, &csi.NodeStageVolumeRequest{VolumeId: v, StagingTargetPath: stage}); err != nil {
			return "", err
		}
		at := "/per-alloc/" + alloc
		_, err := n.NodePublishVolume(ctx, &csi.NodePublishVolumeRequest{VolumeId: v, StagingTargetPath: stage, TargetPath: StageDir + at})
		return n.HostDir + at, err
	}
	stop := func(n machine, alloc string, last bool) {
		t.Helper()
		if _, err := n.NodeUnpublishVolume(ctx, &csi.NodeUnpublishVolumeRequest{VolumeId: v, TargetPath: StageDir + "/per-alloc/" + alloc}); err != nil {
			t.Fatal(err)
		}
		if last {
			if _, err := n.NodeUnstageVolume(ctx, &csi.NodeUnstageVolumeRequest{VolumeId: v, StagingTargetPath: stage}); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer func() { a.j.Abort(a.HostDir + "/staging/default/x/rw"); b.j.Abort(b.HostDir + "/staging/default/x/rw") }()

	// A new volume, asked for by both at once, twice on one node.
	paths := make([]string, 3)
	errs := make([]error, 3)
	var wg sync.WaitGroup
	for i, n := range []machine{a, b, a} {
		wg.Go(func() { paths[i], errs[i] = up(n, fmt.Sprint(i)) })
	}
	start := time.Now()
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			l, _ := os.ReadFile([]machine{a, b, a}[i].j.LogFile)
			t.Fatalf("%d: %v\n%s", i, err, tail(l))
		}
	}
	t.Log("three instances on two nodes in", time.Since(start))

	// Everybody sees what the others write once it is closed.
	for i, p := range paths {
		if err := os.WriteFile(filepath.Join(p, fmt.Sprint("from", i)), bytes.Repeat([]byte{byte('a' + i)}, 300_000), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(1100 * time.Millisecond) // names are cached for a second
	for _, p := range paths {
		for i := range paths {
			if got, err := os.ReadFile(filepath.Join(p, fmt.Sprint("from", i))); err != nil || len(got) != 300_000 || got[0] != byte('a'+i) {
				t.Fatal(p, i, len(got), err)
			}
		}
	}
	os.WriteFile(filepath.Join(paths[0], "from1"), []byte("changed"), 0o644) // on another node than it was made
	if got, _ := os.ReadFile(filepath.Join(paths[1], "from1")); string(got) != "changed" {
		t.Fatalf("an old copy on the other node: %d bytes", len(got))
	}
	// Other keys of the bucket while both write: the old ones are deleted
	// meanwhile (FLOTILA_TEST_S3_NEXT "<access key> <secret key>").
	if k := strings.Fields(os.Getenv("FLOTILA_TEST_S3_NEXT")); len(k) == 2 {
		if err := s.SetKeys(ctx, S3{s3[0], k[0], k[1]}); err != nil {
			t.Fatal(err)
		}
		if err := s.Init(ctx, S3{s3[0], k[0], k[1]}); err != nil {
			t.Fatal(err)
		}
		fmt.Println("KEYS CHANGED")
		time.Sleep(60 * time.Second)
		for i, p := range paths[:2] {
			if err := os.WriteFile(filepath.Join(p, fmt.Sprint("new", i)), bytes.Repeat([]byte{'n'}, 3_000_000), 0o644); err != nil {
				t.Fatal("with the new keys:", err)
			}
		}
		time.Sleep(1100 * time.Millisecond)
		for i := range 2 {
			if got, err := os.ReadFile(filepath.Join(paths[1-i], fmt.Sprint("new", i))); err != nil || len(got) != 3_000_000 {
				t.Fatal("read with the new keys:", len(got), err)
			}
		}
		t.Log("the keys changed below running mounts")
	}

	// A lock holds across nodes.
	lock := func(p string) (*os.File, error) {
		f, err := os.OpenFile(filepath.Join(p, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err == nil {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		}
		return f, err
	}
	fa, err := lock(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock(paths[1]); err == nil {
		t.Fatal("two nodes have one lock")
	}

	// One of node a's two instances ends: the other's mount stays, also when
	// Nomad unstages because it lost count.
	stop(a, "2", true)
	if _, err := os.Stat(filepath.Join(paths[0], "from1")); err != nil {
		t.Fatal("unmounted below an instance:", err)
	}

	// Node a is lost while it writes: it is cut off, b goes on, and a's lock
	// is free after a while.
	mu.Lock()
	down = "a"
	mu.Unlock()
	if err := s.FenceLost(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths[1], "after"), []byte("b"), 0o644); err != nil {
		t.Fatal("the other node:", err)
	}
	a.j.Abort(a.HostDir + "/staging/default/x/rw") // what Reconcile does
	fa.Close()
	start = time.Now()
	for {
		f, err := lock(paths[1])
		if err == nil {
			f.Close()
			break
		}
		if time.Since(start) > 6*time.Minute {
			t.Fatal("the lock of the lost node is never freed")
		}
		time.Sleep(time.Second)
	}
	t.Log("the lost node's lock was free after", time.Since(start))

	// It comes back, and gets the volume beside b.
	mu.Lock()
	down = ""
	mu.Unlock()
	syscall.Unmount(paths[0], syscall.MNT_DETACH)
	p, err := up(a, "3")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(p, "after")); err != nil || string(got) != "b" {
		t.Fatal(string(got), err)
	}
	stop(a, "3", true)
	stop(b, "1", true)
	if l, err := s.Volumes(ctx); err != nil || len(l[0].Holders) != 2 || l[0].State != "idle" {
		t.Fatalf("%+v %v", l, err)
	}

	// Alone again.
	mu.Lock()
	several = false
	mu.Unlock()
	if _, err := up(a, "4"); err != nil {
		t.Fatal(err)
	}
	b.Wait = 4 * time.Second
	if _, err := up(b, "5"); err == nil {
		t.Fatal("beside another, though one at a time")
	}
	stop(a, "4", true)
	b.Wait = 0
	if _, err := up(b, "6"); err != nil {
		t.Fatal(err)
	}
	stop(b, "6", true)
}
