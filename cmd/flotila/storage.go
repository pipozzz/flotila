package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The two programs of shared storage on a node (internal/sharedfs). They are
// started by systemd and by a Nomad job, not by people, so `flotila help`
// does not list them.
//
//	flotila storage-node CONFIG       the daemon (root, outside Nomad)
//	flotila storage-csi LISTEN TO     the plugin task: passes Nomad's calls on
func runStorage(args []string) (bool, error) {
	if len(args) < 2 {
		return false, nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	switch {
	case args[1] == "storage-node" && len(args) == 3:
		return true, storageNode(ctx, args[2])
	case args[1] == "storage-csi" && len(args) == 4:
		return true, storageCSI(ctx, args[2], args[3])
	}
	return false, nil
}

// storageConfig is written by the node agent (root only: it has a password).
type storageConfig struct {
	NodeID   string   `json:"node_id"`
	Servers  []string `json:"servers"` // the Postgres servers' addresses
	CA       string   `json:"ca"`      // file
	Database string   `json:"database"`
	Role     string   `json:"role"`
	Password string   `json:"password"`
	Socket   string   `json:"socket"`    // for the plugin task
	HostDir  string   `json:"host_dir"`  // <nomad data_dir>/client/csi/node/<plugin>
	StateDir string   `json:"state_dir"` // the servers learnt since
	RunDir   string   `json:"run_dir"`   // cleared by a reboot
	JuiceFS  string   `json:"juicefs"`
	Local    string   `json:"local"` // the mounts' way to the primary
}

func readStorageConfig(path string) (c storageConfig, err error) {
	c = storageConfig{CA: "/etc/flotila/storage/ca.pem", Database: "shared", Socket: "/run/flotila-storage/csi/node.sock",
		HostDir: "/opt/nomad/data/client/csi/node/flotila-shared", StateDir: "/var/lib/flotila-storage", RunDir: "/run/flotila-storage/mounts",
		JuiceFS: "/usr/local/lib/flotila/juicefs", Local: "127.0.0.1:6432"}
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if c.NodeID == "" || c.Role == "" || c.Password == "" || len(c.Servers) == 0 {
		return c, fmt.Errorf("%s: node_id, servers, role and password are required", path)
	}
	for _, s := range c.Servers {
		if net.ParseIP(s) == nil {
			return c, fmt.Errorf("%s: %q is not an IP address", path, s)
		}
	}
	if h, _, err := net.SplitHostPort(c.Local); err != nil || !net.ParseIP(h).IsLoopback() {
		return c, errors.New("local must be a loopback address: connections to it are not encrypted")
	}
	return c, nil
}

// learntServers: addresses Patroni named after the config was written.
func learntServers(dir string) []string {
	b, _ := os.ReadFile(filepath.Join(dir, "servers"))
	return strings.Fields(string(b))
}

func writeServers(dir string, l []string) {
	tmp := filepath.Join(dir, "servers.new")
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(tmp, []byte(strings.Join(l, "\n")+"\n"), 0o600), os.Rename(tmp, filepath.Join(dir, "servers"))); err != nil {
		slog.Warn("shared storage: servers not saved", "err", err)
	}
}

func storageCSI(ctx context.Context, listen, to string) error {
	os.Remove(listen)
	l, err := net.Listen("unix", listen)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); l.Close() }()
	for {
		a, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer a.Close()
			b, err := net.DialTimeout("unix", to, 5*time.Second)
			if err != nil {
				slog.Error("the storage daemon of this node does not answer: systemctl status flotila-storage", "err", err)
				return
			}
			defer b.Close()
			go func() { io.Copy(b, a); b.Close(); a.Close() }()
			io.Copy(a, b)
		}()
	}
}
