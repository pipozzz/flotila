package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/mask"
	"github.com/pipozzz/flotila/internal/store"
)

// workload resolves {name} to its job and main task: apps and databases share
// the default namespace, so one set of handlers serves both.
func (s *Server) workload(w http.ResponseWriter, r *http.Request) (job, task string, ok bool) {
	name := r.PathValue("name")
	if strings.HasPrefix(r.URL.Path, "/api/addons/") {
		d, okDB := s.loadDB(w, name)
		if !okDB {
			return "", "", false
		}
		return name, d.Kind, true
	}
	a, err := s.store.Get(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return "", "", false
	} else if err != nil {
		httpErr(w, 500, err)
		return "", "", false
	}
	// ?task= picks a sidecar or init task of a service (app/sidecars.go);
	// the app's own task by default.
	task = app.MainTask
	if t := r.URL.Query().Get("task"); t != "" && t != app.MainTask {
		if a.TaskService(t) == "" {
			httpErr(w, 404, fmt.Errorf("no task %q: the app's own task (app) or a service's sidecar", t))
			return "", "", false
		}
		q := r.URL.Query()
		if q.Get("run") != "" || q.Get("release") != "" {
			httpErr(w, 400, errors.New("task: not with run or release (they have one task)"))
			return "", "", false
		}
		task = t
	}
	return name, task, true
}

// allocHasTask refuses an instance of an app whose group has no such
// sidecar (one of another service).
func allocHasTask(w http.ResponseWriter, r *http.Request, al *api.Allocation, task string) bool {
	if task == app.MainTask || strings.HasPrefix(r.URL.Path, "/api/addons/") {
		return true // every app group has it; databases choose their own
	}
	if al.Job != nil && al.TaskGroup != "" {
		if tg := al.Job.LookupTaskGroup(al.TaskGroup); tg != nil && !slices.ContainsFunc(tg.Tasks, func(t *api.Task) bool { return t.Name == task }) {
			httpErr(w, 404, fmt.Errorf("instance %s (service %s) has no task %s", al.ID[:8], al.TaskGroup, task))
			return false
		}
	}
	return true
}

// findAlloc returns the job's allocation whose ID starts with prefix.
func (s *Server) findAlloc(job, prefix string) (*api.Allocation, error) {
	if len(prefix) < 8 {
		return nil, errors.New("alloc: at least 8 characters")
	}
	stubs, _, err := s.nomad.Jobs().Allocations(job, true, store.Stale)
	if err != nil {
		return nil, err
	}
	for _, st := range stubs {
		if strings.HasPrefix(st.ID, prefix) {
			al, _, err := s.nomad.Allocations().Info(st.ID, store.Stale)
			return al, err
		}
	}
	return nil, errors.New("no such instance")
}

// logs streams an instance's stdout+stderr as plain text: the last ?tail=
// bytes (default 16 KiB), then, with ?follow=true, new output until the
// client disconnects. Only an allocation of this app/database can be read.
func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	job, task, ok := s.workload(w, r)
	if !ok {
		return
	}
	appID, source := "", "logs" // an app's output is masked (masksecrets.go)
	if strings.HasPrefix(r.URL.Path, "/api/apps/") {
		appID = job
	}
	alloc := r.URL.Query().Get("alloc")
	// ?run=<job> reads a one-off run of this app (GET …/runs lists them);
	// alloc may be left out (the run has one).
	if run := r.URL.Query().Get("run"); strings.HasPrefix(run, job+app.Sep+"run-") && task == "app" {
		j, err := s.runJob(job, run)
		if err != nil {
			httpErr(w, 404, errors.New("not a run of this app"))
			return
		}
		job, source = *j.ID, "run output"
		if alloc == "" {
			alloc = s.runState(j).Alloc
		}
	} else if run != "" && task == "app" {
		// ?run=<child job> reads a cron run of this app (GET …/cron lists them).
		j, _, err := s.nomad.Jobs().Info(run, store.Stale)
		if err != nil || !strings.HasPrefix(run, job+app.Sep+"cron-") || !(strings.Contains(run, api.JobPeriodicLaunchSuffix) || strings.Contains(run, api.JobDispatchLaunchSuffix)) ||
			j.Meta["flotila.app"] != job {
			httpErr(w, 404, errors.New("not a cron run of this app"))
			return
		}
		job, source = run, "cron run"
	}
	// ?release=true reads the app's release run (GET …/release has its alloc).
	if r.URL.Query().Get("release") == "true" && task == "app" {
		job, source = app.ReleaseJobID(job), "release command"
	}
	al, err := s.findAlloc(job, alloc)
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	if !allocHasTask(w, r, al, task) {
		return
	}
	tail := int64(16 << 10)
	if n, err := strconv.ParseInt(r.URL.Query().Get("tail"), 10, 64); err == nil && n >= 0 && n <= 1<<20 {
		tail = n
	}
	follow := r.URL.Query().Get("follow") == "true"

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	fl, _ := w.(http.Flusher)
	w.WriteHeader(200)
	if fl != nil {
		fl.Flush()
	}
	out := mask.NewWriter(w, s.appMask(appID), func(keys []string) { s.maskHit(appID, source, keys) })
	defer out.Flush()

	// A finished instance: read its log files, which end, instead of the
	// streaming API, which may send nothing before the idle timeout when
	// the node is slow to answer (short runs, release commands).
	if st := al.ClientStatus; !follow && (st == "complete" || st == "failed" || st == "lost") {
		for _, typ := range []string{"stdout", "stderr"} {
			out.Write(s.logFiles(al, task, typ, tail))
			out.Flush()
		}
		return
	}

	cancel := make(chan struct{})
	var mu sync.Mutex // one writer at a time; frames are whole chunks
	var wg sync.WaitGroup
	for _, typ := range []string{"stdout", "stderr"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			frames, errs := s.nomad.AllocFS().Logs(al, follow, task, typ, api.OriginEnd, tail, cancel, nil)
			// Without follow, an empty stream never closes: give up when
			// nothing came for a while (counted from the last frame).
			var idle <-chan time.Time
			if !follow {
				idle = time.After(3 * time.Second)
			}
			for {
				select {
				case f, ok := <-frames:
					if !ok {
						return
					}
					if len(f.Data) == 0 {
						continue
					}
					if !follow {
						idle = time.After(3 * time.Second)
					}
					mu.Lock()
					out.Write(f.Data)
					if fl != nil {
						fl.Flush()
					}
					mu.Unlock()
				case <-errs:
					return
				case <-idle:
					return
				case <-cancel:
					return
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	// An unfinished line (a prompt) held back by the masking goes out
	// when it is still unfinished one to two seconds later.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	held := false // something was held back at the last tick
wait:
	for {
		select {
		case <-r.Context().Done(): // client went away
			break wait
		case <-done:
			break wait
		case <-tick.C:
			if !out.Pending() {
				held = false
			} else if held {
				held = false
				mu.Lock()
				out.Flush()
				if fl != nil {
					fl.Flush()
				}
				mu.Unlock()
			} else {
				held = true
			}
		}
	}
	close(cancel)
	<-done
	mu.Lock()
	out.Flush()
	mu.Unlock()
}

type metric struct {
	Alloc    string  `json:"alloc"`
	Node     string  `json:"node"`
	CPUMHz   float64 `json:"cpu_mhz"`
	CPULimit int     `json:"cpu_limit_mhz"`
	MemBytes uint64  `json:"mem_bytes"`
	MemLimit uint64  `json:"mem_limit_bytes"`
}

// metrics is a point-in-time reading per running instance (Nomad client
// stats). flotila keeps no history: the UI plots what it has seen.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	job, task, ok := s.workload(w, r)
	if !ok {
		return
	}
	stubs, _, err := s.nomad.Jobs().Allocations(job, false, store.Stale)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := []metric{}
	for _, st := range stubs {
		if st.ClientStatus != "running" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			al, _, err := s.nomad.Allocations().Info(st.ID, store.Stale)
			if err != nil {
				return
			}
			m := metric{Alloc: st.ID[:8], Node: st.NodeName}
			if al.AllocatedResources != nil {
				if tr := al.AllocatedResources.Tasks[task]; tr != nil {
					m.CPULimit = int(tr.Cpu.CpuShares)
					// What it may use: memory_max when it bursts (memory_max_mb).
					m.MemLimit = uint64(max(tr.Memory.MemoryMB, tr.Memory.MemoryMaxMB)) << 20
				}
			}
			if st, err := s.nomad.Allocations().Stats(al, &api.QueryOptions{AllowStale: true}); err == nil && st.Tasks[task] != nil && st.Tasks[task].ResourceUsage != nil {
				ru := st.Tasks[task].ResourceUsage
				if ru.CpuStats != nil {
					m.CPUMHz = ru.CpuStats.TotalTicks
				}
				if ms := ru.MemoryStats; ms != nil {
					// cgroup v2 reports Usage; v1 reports RSS.
					m.MemBytes = max(ms.Usage, ms.RSS)
				}
			}
			mu.Lock()
			out = append(out, m)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Alloc < out[j].Alloc })
	writeJSON(w, out)
}

// logFiles returns the last tail bytes of a task's log files (all
// rotations, oldest first) of a finished allocation.
func (s *Server) logFiles(al *api.Allocation, task, typ string, tail int64) []byte {
	files, _, err := s.nomad.AllocFS().List(al, "alloc/logs", nil)
	if err != nil {
		return nil
	}
	prefix := task + "." + typ + "."
	var idx []int
	for _, f := range files {
		if n, err := strconv.Atoi(strings.TrimPrefix(f.Name, prefix)); err == nil && strings.HasPrefix(f.Name, prefix) {
			idx = append(idx, n)
		}
	}
	sort.Ints(idx)
	var out []byte
	for _, n := range idx {
		rc, err := s.nomad.AllocFS().Cat(al, "alloc/logs/"+prefix+strconv.Itoa(n), nil)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, 64<<20))
		rc.Close()
		out = append(out, b...)
		if int64(len(out)) > 2*tail {
			out = out[int64(len(out))-tail:]
		}
	}
	if int64(len(out)) > tail {
		out = out[int64(len(out))-tail:]
	}
	return out
}
