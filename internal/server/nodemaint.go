package server

// Scheduled node maintenance (admin): a window on a node, from a start
// time for a duration, with a reason. When it starts, the loop drains the
// node (its allocations move elsewhere within the drain deadline, system
// jobs such as the edge stay) and so marks it ineligible; when it ends (or
// on "end now") the drain is lifted and the node is eligible again.
// node_down is muted for a node in an active window, and node_maintenance
// notifications/events tell when a window started, ended or failed.
//
// Windows live in flotila/node-maintenance/<id>. Each status change is a
// check-and-set write (one replica wins) followed by the Nomad call; the
// record says whether that call went through (Applied) and the winner's
// lease, after which another replica retries it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	nodeMaintLease    = 2 * time.Minute
	nodeMaintRetry    = time.Minute
	nodeMaintKeep     = 30 * 24 * time.Hour // finished windows are listed this long
	nodeMaintMaxAhead = 90 * 24 * time.Hour
	nodeMaintMaxLen   = 7 * 24 * time.Hour
)

// NodeMaintenance starts and ends maintenance windows every interval
// until ctx ends.
func (s *Server) NodeMaintenance(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("node-maintenance", func() { s.nodeMaintOnce(time.Now().UTC()) })
		}
	}
}

// nodeMaintAction is what the loop does with a window now: "" nothing,
// "start", "end", "apply" (retry the Nomad call of its status), "expire"
// (it never started and its time is over) or "purge" (an old finished
// one).
func nodeMaintAction(m *store.NodeMaint, now time.Time) string {
	switch m.Status {
	case "scheduled":
		switch {
		case !now.Before(m.End):
			return "expire"
		case !now.Before(m.Start):
			return "start"
		}
	case "active":
		switch {
		case !now.Before(m.End):
			return "end"
		case !m.Applied && !now.Before(m.LeaseUntil): // its lease ran out
			return "apply"
		}
	case "ended":
		if !m.Applied && !now.Before(m.LeaseUntil) {
			return "apply"
		}
		if m.Applied && now.Sub(m.Ended) > nodeMaintKeep {
			return "purge"
		}
	case "cancelled", "failed":
		at := m.Ended
		if at.IsZero() {
			at = m.Created
		}
		if now.Sub(at) > nodeMaintKeep {
			return "purge"
		}
	}
	return ""
}

func (s *Server) nodeMaintOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	recs, err := s.store.ListNodeMaint()
	if err != nil {
		slog.Warn("node maintenance: list", "err", err)
		return
	}
	for _, m := range recs {
		s.stepNodeMaint(m, nodeMaintAction(m, now), "schedule", now)
	}
}

// stepNodeMaint carries out an action on a window (by: who ends it).
func (s *Server) stepNodeMaint(m *store.NodeMaint, action, by string, now time.Time) {
	if action == "expire" || action == "start" || action == "end" {
		defer func() {
			if m.Status == "ended" || m.Status == "failed" {
				s.endAnnouncementsFrom("node-maintenance:" + m.ID) // its banner goes with it
			}
		}()
	}
	switch action {
	case "purge":
		s.store.DeleteNodeMaint(m.ID)
	case "expire":
		m.Status, m.Ended, m.Error, m.Waiting = "failed", now, "the window was over before it could start: "+orDefault(m.Waiting, "no replica got to it in time"), ""
		s.store.PutNodeMaint(m)
	case "start":
		if why := s.nodeMaintBlocked(m); why != "" {
			if m.Waiting != why {
				m.Waiting = why
				s.store.PutNodeMaint(m)
			}
			return
		}
		node, _, err := s.nomad.Nodes().Info(m.Node, nil)
		if err != nil {
			if !isNotFound(err) {
				slog.Warn("node maintenance: node", "node", m.NodeName, "err", err)
				return // retried on the next run
			}
			m.Status, m.Ended, m.Error, m.Waiting = "failed", now, "the node is gone", ""
			s.store.PutNodeMaint(m)
			return
		}
		if !m.Force {
			if ok, err := s.otherEligible(node); err != nil {
				slog.Warn("node maintenance: nodes", "err", err)
				return
			} else if !ok {
				m.Status, m.Ended, m.Waiting = "failed", now, ""
				m.Error = fmt.Sprintf("no other eligible node in pool %s would take its work (force drains it anyway)", node.NodePool)
				s.store.PutNodeMaint(m)
				return
			}
		}
		m.Status, m.Started, m.Waiting = "active", now, ""
		s.claimAndApply(m, now)
	case "end":
		m.Status, m.Ended = "ended", now
		if m.EndedBy == "" {
			m.EndedBy = by
		}
		s.claimAndApply(m, now)
	case "apply":
		s.claimAndApply(m, now)
	}
}

// claimAndApply writes the window's status under a lease (check-and-set:
// another replica that changed it first wins), then applies it to Nomad.
func (s *Server) claimAndApply(m *store.NodeMaint, now time.Time) {
	m.Applied, m.Owner, m.LeaseUntil = false, replicaID, now.Add(nodeMaintLease)
	if err := s.store.PutNodeMaint(m); err != nil {
		return // another replica has it
	}
	err := s.applyNodeMaint(m)
	m.Owner = ""
	if err != nil {
		slog.Warn("node maintenance: "+m.Status, "node", m.NodeName, "err", err)
		m.Error, m.LeaseUntil = err.Error(), now.Add(nodeMaintRetry)
	} else {
		m.Applied, m.Error, m.LeaseUntil = true, "", time.Time{}
	}
	if err := s.store.PutNodeMaint(m); err != nil {
		slog.Warn("node maintenance: record", "id", m.ID, "err", err)
	}
	if err == nil {
		slog.Info("node maintenance "+m.Status, "node", m.NodeName, "id", m.ID)
	}
}

// applyNodeMaint drains the node of an active window, or lifts the drain
// and makes it eligible for an ended one. A node that is gone has nothing
// to apply.
func (s *Server) applyNodeMaint(m *store.NodeMaint) error {
	var opts *api.DrainOptions
	switch m.Status {
	case "active":
		spec := &api.DrainSpec{Deadline: time.Duration(m.Deadline) * time.Second, IgnoreSystemJobs: true}
		if m.Deadline == 0 {
			spec.Deadline = -1 // Nomad: force, now
		}
		opts = &api.DrainOptions{DrainSpec: spec, Meta: map[string]string{"by": "flotila:maintenance/" + m.ID}}
	case "ended":
		opts = &api.DrainOptions{DrainSpec: nil, MarkEligible: true}
	default:
		return nil
	}
	_, err := s.nomad.Nodes().UpdateDrainOpts(m.Node, opts, nil)
	if err != nil && isNotFound(err) {
		m.Error = "the node is gone"
		return nil
	}
	return err
}

// nodeMaintBlocked: why a due window waits; a rolling upgrade working on
// the node goes first (it restarts the node's agents and checks the node
// is ready again).
func (s *Server) nodeMaintBlocked(m *store.NodeMaint) string {
	u, err := s.store.GetUpgrade()
	if err != nil || u.State != "running" {
		return ""
	}
	if i := u.Current(); i >= 0 && u.Steps[i].Node == m.Node && u.Steps[i].State == "upgrading" {
		return "waiting for the rolling upgrade of this node"
	}
	return ""
}

// otherEligible: another ready, eligible node in the node's pool could
// take its allocations.
func (s *Server) otherEligible(n *api.Node) (bool, error) {
	nodes, _, err := s.nomad.Nodes().List(nil)
	if err != nil {
		return false, err
	}
	for _, o := range nodes {
		if o.ID != n.ID && o.NodePool == n.NodePool && o.Status == "ready" && !o.Drain && o.SchedulingEligibility == api.NodeSchedulingEligible {
			return true, nil
		}
	}
	return false, nil
}

// maintainedNodes are the nodes in an active window (node_down is muted
// for them).
func (s *Server) maintainedNodes() map[string]bool {
	out := map[string]bool{}
	recs, err := s.store.ListNodeMaint()
	if err != nil {
		return out
	}
	for _, m := range recs {
		if m.Status == "active" {
			out[m.Node] = true
		}
	}
	return out
}

// nodeMaintEvents: windows that started, ended or failed since from
// (node_maintenance).
func (s *Server) nodeMaintEvents(from time.Time) []event {
	recs, err := s.store.ListNodeMaint()
	if err != nil {
		return nil
	}
	var out []event
	for _, m := range recs {
		reason := ""
		if m.Reason != "" {
			reason = " (" + m.Reason + ")"
		}
		name := "node " + m.NodeName
		if !m.Started.IsZero() && !m.Started.Before(from) && (m.Status == "active" || m.Status == "ended") {
			out = append(out, event{Key: "nodemaint/" + m.ID + "/started", Event: "node_maintenance", Name: name, Time: m.Started,
				Detail: fmt.Sprintf("maintenance of %s started%s: drained until %s", m.NodeName, reason, m.End.Format(time.RFC3339))})
		}
		if m.Status == "ended" && !m.Ended.Before(from) {
			by := ""
			if m.EndedBy != "" && m.EndedBy != "schedule" {
				by = " early by " + m.EndedBy
			}
			out = append(out, event{Key: "nodemaint/" + m.ID + "/ended", Event: "node_maintenance", Name: name, Time: m.Ended,
				Detail: fmt.Sprintf("maintenance of %s ended%s%s: the node is eligible again", m.NodeName, by, reason)})
		}
		if m.Status == "failed" && !m.Ended.Before(from) {
			out = append(out, event{Key: "nodemaint/" + m.ID + "/failed", Event: "node_maintenance", Name: name, Time: m.Ended,
				Detail: fmt.Sprintf("maintenance of %s%s did not start: %s", m.NodeName, reason, m.Error)})
		}
	}
	return out
}

// ---------- API ----------

func (s *Server) listNodeMaint(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.ListNodeMaint()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if node := r.URL.Query().Get("node"); node != "" {
		recs = slices.DeleteFunc(recs, func(m *store.NodeMaint) bool { return m.Node != node && m.NodeName != node })
	}
	writeJSON(w, recs)
}

// addNodeMaint: {"start": RFC 3339 (default now), "duration": "2h",
// "reason": "...", "deadline_seconds": 600, "force": false}.
func (s *Server) addNodeMaint(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	var body struct {
		Start    string `json:"start"`
		Duration string `json:"duration"`
		Reason   string `json:"reason"`
		Deadline *int   `json:"deadline_seconds"`
		Force    bool   `json:"force"`
		// Announce: also show a banner to every user until the window
		// ends (announcements.go).
		Announce bool `json:"announce"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	now := time.Now().UTC()
	m := &store.NodeMaint{ID: "nm-" + randomHex(6), Node: n.ID, NodeName: n.Name, Reason: strings.TrimSpace(body.Reason),
		Start: now, Deadline: 600, Force: body.Force, By: who(r).Name, Created: now, Status: "scheduled"}
	if body.Start != "" {
		t, err := time.Parse(time.RFC3339, body.Start)
		if err != nil {
			httpErr(w, 422, errors.New("start: an RFC 3339 time such as 2026-12-24T02:00:00Z"))
			return
		}
		if t.After(now) {
			m.Start = t.UTC().Truncate(time.Second)
		}
	}
	d, err := time.ParseDuration(body.Duration)
	switch {
	case err != nil || d < time.Minute || d > nodeMaintMaxLen:
		httpErr(w, 422, errors.New("duration: from 1m to 168h, such as 2h or 90m"))
		return
	case m.Start.Sub(now) > nodeMaintMaxAhead:
		httpErr(w, 422, errors.New("start: at most 90 days ahead"))
		return
	case len(m.Reason) > 200 || strings.ContainsAny(m.Reason, "\r\n"):
		httpErr(w, 422, errors.New("reason: one line, at most 200 characters"))
		return
	}
	m.End = m.Start.Add(d)
	if body.Deadline != nil {
		m.Deadline = *body.Deadline
	}
	if m.Deadline < 0 || m.Deadline > 86400 {
		httpErr(w, 422, errors.New("deadline_seconds: 0 to 86400 (0: stop allocations at once)"))
		return
	}
	if n.Status == "down" {
		httpErr(w, 409, fmt.Errorf("node %s is down", n.Name))
		return
	}
	recs, err := s.store.ListNodeMaint()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for _, o := range recs {
		if o.Node == n.ID && o.Open() && o.Start.Before(m.End) && m.Start.Before(o.End) {
			httpErr(w, 409, fmt.Errorf("it overlaps window %s (%s to %s)", o.ID, o.Start.Format(time.RFC3339), o.End.Format(time.RFC3339)))
			return
		}
	}
	if !m.Force {
		ok, err := s.otherEligible(n)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		if !ok {
			httpErr(w, 409, fmt.Errorf("no other eligible node in pool %s: draining %s would leave its apps nowhere to run (force: drain it anyway)", n.NodePool, n.Name))
			return
		}
	}
	if err := s.store.PutNodeMaint(m); err != nil {
		httpErr(w, 502, err)
		return
	}
	if body.Announce {
		title := fmt.Sprintf("Maintenance of node %s: %s for %s", m.NodeName, m.Start.Format("Mon 2006-01-02 15:04 UTC"), shortDuration(d))
		text := "Apps on this node move to other nodes during the window; expect short interruptions of apps with a single instance."
		if m.Reason != "" {
			text = m.Reason + "\n\n" + text
		}
		s.announceFrom("node-maintenance:"+m.ID, title, text, m.By, m.End)
	}
	writeJSONCode(w, http.StatusCreated, m)
}

func (s *Server) nodeMaintByID(w http.ResponseWriter, r *http.Request) *store.NodeMaint {
	m, err := s.store.GetNodeMaint(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("maintenance window not found"))
		return nil
	} else if err != nil {
		httpErr(w, 502, err)
		return nil
	}
	return m
}

// endNodeMaint ends an active window now: the drain is lifted and the
// node is eligible again.
func (s *Server) endNodeMaint(w http.ResponseWriter, r *http.Request) {
	m := s.nodeMaintByID(w, r)
	if m == nil {
		return
	}
	if m.Status != "active" {
		httpErr(w, 409, fmt.Errorf("the window is %s: only an active one ends (cancel a scheduled one)", m.Status))
		return
	}
	now := time.Now().UTC()
	m.EndedBy = who(r).Name
	s.stepNodeMaint(m, "end", m.EndedBy, now)
	if cur, err := s.store.GetNodeMaint(m.ID); err == nil {
		m = cur
	}
	writeJSON(w, m)
}

// deleteNodeMaint cancels a scheduled window or removes a finished one;
// an active one has to end first.
func (s *Server) deleteNodeMaint(w http.ResponseWriter, r *http.Request) {
	m := s.nodeMaintByID(w, r)
	if m == nil {
		return
	}
	switch m.Status {
	case "active":
		httpErr(w, 409, errors.New("the window is active: end it first (POST …/end)"))
		return
	case "scheduled":
		m.Status, m.Ended, m.EndedBy, m.Waiting = "cancelled", time.Now().UTC(), who(r).Name, ""
		if err := s.store.PutNodeMaint(m); err != nil {
			httpErr(w, 409, fmt.Errorf("the window changed meanwhile, try again: %w", err))
			return
		}
		s.endAnnouncementsFrom("node-maintenance:" + m.ID)
		writeJSON(w, m)
		return
	}
	if err := s.store.DeleteNodeMaint(m.ID); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
