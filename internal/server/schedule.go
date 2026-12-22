package server

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Scheduled scaling (app/schedule.go). A replica holding the lease looks
// every 30 s for apps whose schedule entry in force changed, records it
// and deploys: the render takes the count (or autoscale bounds) from the
// record, so every other deploy keeps it. A sleeping service stays
// asleep (its count is 0 whatever the schedule says) and gets the
// scheduled count when it wakes.

var scheduleMu sync.Mutex // one pass at a time

// Schedules runs on every replica; the one holding the lease does the work.
func (s *Server) Schedules(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("schedules", func() { s.scheduleOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) scheduleOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	scheduleMu.Lock()
	defer scheduleMu.Unlock()
	if held, err := s.store.TakeScheduleLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	names, err := s.store.List()
	if err != nil {
		slog.Warn("schedule: apps", "err", err)
		return
	}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || (len(a.Scheduled) == 0 && !a.HasSchedule()) || a.IsPaused() {
			continue
		}
		if err := s.applySchedule(a.ID, now); err != nil {
			slog.Warn("schedule", "app", a.ID, "err", err)
		}
	}
}

// applySchedule records and deploys the app's schedule entries in force,
// if they changed (under the lock sleeps and wakes take).
func (s *Server) applySchedule(id string, now time.Time) error {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil || a.IsPaused() { // a resume applies the entry in force
		return err
	}
	before := a.Scheduled
	if !a.ApplySchedule(now) {
		return nil
	}
	if err := s.store.Put(a); err != nil {
		return err
	}
	if _, err := s.deployApp(a); err != nil {
		return err
	}
	for svc, sc := range a.Scheduled {
		if old, ok := before[svc]; !ok || old.Cron != sc.Cron {
			slog.Info("scheduled scaling", "app", a.ID, "service", svc, "cron", sc.Cron, "count", sc.Count, "min", sc.Min, "max", sc.Max)
		}
	}
	return nil
}
