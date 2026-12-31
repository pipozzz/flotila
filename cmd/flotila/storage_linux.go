package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/pipozzz/flotila/internal/sharedfs"
)

// localListener is the socket systemd keeps for the daemon
// (flotila-storage.socket): while the daemon restarts, connections of the
// mounts wait in its queue. Refused ones would be I/O errors in the apps.
func localListener(addr string) (net.Listener, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return net.Listen("tcp", addr)
	}
	const fd = 3            // SD_LISTEN_FDS_START
	syscall.CloseOnExec(fd) // the mounts are children
	f := os.NewFile(fd, "flotila-storage.socket")
	defer f.Close()
	l, err := net.FileListener(f)
	if err == nil && l.Addr().String() != addr {
		return nil, errors.Join(errors.New("flotila-storage.socket listens on "+l.Addr().String()+", not on "+addr), l.Close())
	}
	return l, err
}

func storageNode(ctx context.Context, path string) error {
	c, err := readStorageConfig(path)
	if err != nil {
		return err
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(c.Socket), 0o700), os.MkdirAll(c.RunDir, 0o700), os.MkdirAll(c.StateDir, 0o700)); err != nil {
		return err
	}
	servers := c.Servers
	if l := learntServers(c.StateDir); len(l) > 0 {
		servers = append(l, servers...)
	}
	p := sharedfs.NewPrimary(servers, func() []byte { b, _ := os.ReadFile(c.CA); return b })
	p.Changed = func(l []string) { writeServers(c.StateDir, l) }
	go p.Run(ctx)
	local, err := localListener(c.Local)
	if err != nil {
		return err
	}
	fail := make(chan error, 2)
	served := make(chan struct{})
	go func() { defer close(served); fail <- p.Serve(ctx, local) }()

	db, err := sharedfs.Open(ctx, p, c.Role, c.Password, 8)
	if err != nil {
		return err
	}
	defer db.Close()
	mounts := &sharedfs.JuiceFS{Binary: c.JuiceFS, HostDir: c.HostDir, RunDir: c.RunDir, LogFile: "/var/log/flotila-storage.log", Cache: "/var/cache/flotila-storage", Meta: c.Local}
	n := &sharedfs.Node{ID: c.NodeID, HostDir: c.HostDir, Records: sharedfs.NodeRecords{DB: db},
		Mounts: mounts}
	os.Remove(c.Socket)
	l, err := net.Listen("unix", c.Socket)
	if err != nil {
		return err
	}
	go func() { fail <- n.Listen(ctx, l) }()
	go func() {
		for ; ctx.Err() == nil; time.Sleep(time.Hour) {
			mounts.Sweep(24 * time.Hour)
		}
	}()
	go func() {
		p.Await(ctx)
		for ; ctx.Err() == nil; time.Sleep(5 * time.Second) {
			one, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := n.Reconcile(one); err != nil && ctx.Err() == nil {
				slog.Warn("shared storage", "err", err)
			}
			cancel()
		}
	}()
	slog.Info("shared storage daemon", "node", c.NodeID)
	select {
	case <-ctx.Done(): // the mounts go on, once their transactions are done
		<-served
		return nil
	case err := <-fail:
		return err
	}
}
