package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/pipozzz/flotila/internal/sharedfs"
)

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
	local, err := net.Listen("tcp", c.Local)
	if err != nil {
		return err
	}
	fail := make(chan error, 2)
	go func() { fail <- p.Serve(local) }()

	db, err := sharedfs.Open(ctx, p, c.Role, c.Password, 8)
	if err != nil {
		return err
	}
	defer db.Close()
	n := &sharedfs.Node{ID: c.NodeID, HostDir: c.HostDir, Records: sharedfs.NodeRecords{DB: db},
		Mounts: &sharedfs.JuiceFS{Binary: c.JuiceFS, HostDir: c.HostDir, RunDir: c.RunDir, LogFile: "/var/log/flotila-storage.log", Meta: c.Local}}
	os.Remove(c.Socket)
	l, err := net.Listen("unix", c.Socket)
	if err != nil {
		return err
	}
	go func() { fail <- n.Listen(ctx, l) }()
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
	case <-ctx.Done(): // the mounts go on
		return nil
	case err := <-fail:
		return err
	}
}
