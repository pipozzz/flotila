package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/store"
)

// Watching shared storage: the problems GET /api/shared-storage lists are
// also the alerts storage_down and storage_degraded, one per problem, and
// the replica that keeps shared storage in line exports numbers of it on
// /metrics for the charts of its page.

// problemFunc reports a problem. key names it for alerts; "" is a state of
// the setup rather than something that broke.
type problemFunc func(key, format string, a ...any)

type storageIssue struct {
	key, text string
	down      bool
}

func (v *sharedStorageView) issue(key, text string, down bool) {
	if key != "" {
		v.issues = append(v.issues, storageIssue{key, text, down})
	}
}

// storageProbe: how long a commit of the metadata (with its copy on the
// standby) and a request to the bucket take from the control plane.
type storageProbe struct {
	DatabaseMS float64 `json:"database_ms,omitempty"`
	S3MS       float64 `json:"s3_ms,omitempty"`
	S3Error    string  `json:"s3_error,omitempty"`
}

const (
	storageProbeEvery = 25 * time.Second
	storageSeenFor    = 25 * time.Second
)

var storageHTTP = sync.OnceValue(func() *http.Client { return netguard.Private.Client(5 * time.Second) })

func (c *sharedConn) probe(ctx context.Context, rec *store.SharedStorage, db bool) storageProbe {
	c.probeMu.Lock()
	defer c.probeMu.Unlock()
	if time.Since(c.probed) < storageProbeEvery {
		return c.last
	}
	ms := func(from time.Time) float64 { return float64(time.Since(from).Microseconds()) / 1000 }
	var p storageProbe
	if db {
		if t := time.Now(); c.store.Ping(ctx) == nil {
			p.DatabaseMS = ms(t)
		}
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	t := time.Now()
	err := s3check.Ping(sctx, s3check.Config{Endpoint: rec.Endpoint, Region: rec.Region, Bucket: rec.Bucket, AccessKey: rec.AccessKey, SecretKey: rec.SecretKey}, storageHTTP())
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		p.S3Error = "no answer within 5 seconds"
	case err != nil:
		p.S3Error = err.Error()
	default:
		p.S3MS = ms(t)
	}
	c.last, c.probed = p, time.Now()
	return p
}

// sharedSeen is this replica's last look, for alerts and metrics.
type sharedSeen struct {
	sync.Mutex
	at   time.Time
	view *sharedStorageView
	err  error
}

func (s *Server) sharedLook(ctx context.Context) (*sharedStorageView, error) {
	l := &s.sharedSeen
	l.Lock()
	defer l.Unlock()
	if time.Since(l.at) > storageSeenFor {
		l.view, l.err = s.sharedView(ctx)
		l.at = time.Now()
	}
	return l.view, l.err
}

// storageObservations: a condition per problem. The key prefixes not looked
// at are returned: their alerts stay as they are.
func (s *Server) storageObservations() (out []observation, unknown []string) {
	v, err := s.sharedLook(context.Background())
	if err != nil {
		return nil, []string{"storage_down/", "storage_degraded/"}
	}
	for _, i := range v.issues {
		kind := "storage_degraded"
		if i.down {
			kind = "storage_down"
		}
		out = append(out, observation{kind: kind, target: i.key, name: "shared storage", detail: func(float64) string { return i.text }})
	}
	for _, k := range v.unread {
		unknown = append(unknown, "storage_degraded/"+k)
	}
	return out, unknown
}

// ---------- metrics ----------

var storageGauges = func() map[string]interface {
	Set(float64, ...string)
	Delete(...string)
} {
	g := map[string]interface {
		Set(float64, ...string)
		Delete(...string)
	}{}
	for _, x := range []struct{ name, help string }{
		{"server_up", "1 while a database server of shared storage runs and reports."},
		{"server_cpu_percent", "CPU use of a database server of shared storage."},
		{"server_memory_percent", "Memory in use on a database server of shared storage."},
		{"server_disk_percent", "How full the disk of a database server of shared storage is."},
		{"replica_lag_bytes", "How far a standby database of shared storage is behind the primary."},
	} {
		g[x.name] = cp.reg.Gauge("flotila_shared_storage_"+x.name, x.help, "server")
	}
	for _, x := range []struct{ name, help string }{
		{"up", "1 while volumes on shared storage can be read and written."},
		{"database_latency_seconds", "A commit in the metadata database of shared storage, with its copy on the standby."},
		{"s3_latency_seconds", "A request to the bucket of shared storage."},
		{"volumes", "Volumes on shared storage."},
		{"bytes", "Size of the volumes on shared storage."},
	} {
		g[x.name] = cp.reg.Gauge("flotila_shared_storage_"+x.name, x.help)
	}
	return g
}()

// storageExported: what this replica exports, so that it takes back what is
// no longer true, or no longer its to say.
var storageExported struct {
	sync.Mutex
	at  time.Time
	set map[string][]string // name + labels → labels
}

type storageSample struct {
	name   string
	value  float64
	labels []string
}

func storageSamples(v *sharedStorageView) (out []storageSample) {
	add := func(name string, x float64, labels ...string) {
		out = append(out, storageSample{name, x, labels})
	}
	down := false
	for _, i := range v.issues {
		down = down || i.down
	}
	add("up", map[bool]float64{true: 0, false: 1}[down])
	if v.DatabaseMS > 0 {
		add("database_latency_seconds", v.DatabaseMS/1000)
	}
	if v.S3MS > 0 {
		add("s3_latency_seconds", v.S3MS/1000)
	}
	for _, h := range v.Installed {
		if h.Seen.IsZero() {
			continue
		}
		if time.Since(h.Seen) > storageReportStale {
			add("server_up", 0, h.Name)
			continue
		}
		add("server_up", map[bool]float64{true: 1, false: 0}[h.State == "running" || h.State == "streaming"], h.Name)
		if h.DiskSize > 0 {
			add("server_disk_percent", 100-100*float64(h.DiskFree)/float64(h.DiskSize), h.Name)
		}
		if l := h.Load; l != nil && l.MemorySize > 0 {
			add("server_cpu_percent", float64(l.CPUPercent), h.Name)
			add("server_memory_percent", 100-100*float64(l.MemoryFree)/float64(l.MemorySize), h.Name)
		}
	}
	for _, m := range v.Members {
		if lag, ok := m.Lag.(float64); ok && m.Role != "leader" {
			add("replica_lag_bytes", lag, m.Name)
		}
	}
	if len(v.Members) > 0 { // the database answered
		var bytes int64
		for _, x := range v.Volumes {
			bytes += x.Bytes
		}
		add("volumes", float64(len(v.Volumes)))
		add("bytes", float64(bytes))
	}
	return out
}

func (s *Server) exportStorage(ctx context.Context) {
	v, err := s.sharedLook(ctx)
	if err != nil || !v.Configured {
		return
	}
	setStorage(storageSamples(v), time.Now())
}

func setStorage(l []storageSample, now time.Time) {
	e := &storageExported
	e.Lock()
	defer e.Unlock()
	old := e.set
	e.set, e.at = map[string][]string{}, now
	for _, x := range l {
		storageGauges[x.name].Set(x.value, x.labels...)
		k := fmt.Sprint(x.name, x.labels)
		e.set[k] = append([]string{x.name}, x.labels...)
		delete(old, k)
	}
	for _, x := range old {
		storageGauges[x[0]].Delete(x[1:]...)
	}
}

// pruneStorage: another replica keeps shared storage now, or it is gone.
func pruneStorage(now time.Time) {
	storageExported.Lock()
	late := len(storageExported.set) > 0 && now.Sub(storageExported.at) > 2*sharedLease
	storageExported.Unlock()
	if late {
		setStorage(nil, now)
	}
}

func storageCharts() []chartSpec {
	q := func(name string) string { return "max(flotila_shared_storage_" + name + ")" }
	per := func(name string) []query {
		return []query{{promQL: "max by (server) (flotila_shared_storage_" + name + ")", label: "server"}}
	}
	return []chartSpec{
		{"storage_latency", "Response time", "seconds", []query{{promQL: q("database_latency_seconds"), name: "database commit"}, {promQL: q("s3_latency_seconds"), name: "S3"}}},
		{"storage_bytes", "Size of the volumes", "bytes", []query{{promQL: q("bytes"), name: "all volumes"}}},
		{"storage_lag", "Standby behind the primary", "bytes", per("replica_lag_bytes")},
		{"storage_cpu", "CPU of the database servers", "percent", per("server_cpu_percent")},
		{"storage_memory", "Memory of the database servers", "percent", per("server_memory_percent")},
		{"storage_disk", "Disk of the database servers", "percent", per("server_disk_percent")},
	}
}

// storageHistory: GET /api/shared-storage/metrics?range=1h.
func (s *Server) storageHistory(w http.ResponseWriter, r *http.Request) {
	s.runHistory(w, r, func(_, _ time.Duration) []chartSpec { return storageCharts() })
}
