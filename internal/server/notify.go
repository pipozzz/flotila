package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Events a channel can subscribe to.
var notifyEvents = append([]string{"deploy_failed", "build_failed", "backup_failed", "cron_failed", "release_failed", "drill_failed", "deploy_succeeded", "build_succeeded", "drill_succeeded", "rollout_failed", "rollout_succeeded", "update_available", "vulnerabilities_found", "db_failover", "db_moved", "db_move_failed", "volume_moved", "volume_move_failed", "app_sleep", "app_wake", "approval_requested", "approval_partial", "approval_decided", "admin_approval_requested", "admin_approval_decided", "admin_approval_bypassed", "deploy_verified", "deploy_rolled_back", "db_rotated", "db_rotation_failed", "db_maintenance_failed", "db_refreshed", "db_refresh_failed", "db_imported", "db_import_failed", "db_update_available", "db_updated", "db_update_failed", "base_image_updated", "secrets_found", "access_requested", "access_decided", "access_break_glass", "gitops_applied", "gitops_failed", "gitops_drift", "env_expiring", "env_expired", "health_check_failed", "auth_new_device", "auth_failures", "root_token_used", "token_expiring", "token_expired", "user_invited", "invite_accepted", "node_maintenance", "deploy_scheduled", "scheduled_deploy_done", "scheduled_deploy_failed", "app_paused", "app_resumed", "env_paused", "env_resumed", "pipeline_promoted", "pipeline_held", "app_idle", "audit_stream_failed", "access_review_due", "account_dormant", "token_dormant", "suspicious_activity", "lockdown_enabled", "lockdown_lifted", "announcement_created", "flotila_update_available", "template_update_available", "project_archived", "project_unarchived", "secret_rotation_failed"}, alertEvents...)

var defaultEvents = append([]string{"deploy_failed", "deploy_rolled_back", "build_failed", "backup_failed", "cron_failed", "release_failed", "drill_failed", "vulnerabilities_found", "secrets_found", "db_failover", "db_move_failed", "volume_move_failed", "db_rotation_failed", "db_maintenance_failed", "db_refresh_failed", "db_import_failed", "db_update_available", "db_update_failed", "access_break_glass", "gitops_failed", "auth_failures", "root_token_used", "admin_approval_requested", "admin_approval_bypassed", "audit_stream_failed", "suspicious_activity", "lockdown_enabled", "lockdown_lifted", "flotila_update_available", "secret_rotation_failed"}, alertEvents...)

var chanNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

type event struct {
	Key     string    `json:"-"`       // dedupe key
	Event   string    `json:"event"`   // one of notifyEvents, or "test"
	Name    string    `json:"name"`    // app or database ("" for the cluster snapshot)
	Project string    `json:"project"` // of the app or database
	Detail  string    `json:"detail"`
	Time    time.Time `json:"time"`
	// Resolved: an alert (alertEvents) whose condition cleared.
	Resolved bool `json:"resolved,omitempty"`
	// Rule: the alert rule that fired it.
	Rule string `json:"rule,omitempty"`
	// Runbook: an alert's runbook link (runbooks.go); a #/ address of the
	// UI (notes without a public URL) is not printed in messages.
	Runbook string `json:"runbook,omitempty"`
	// On-call (oncall.go): the incident paging for this alert and the
	// link that acknowledges it.
	Incident string `json:"incident,omitempty"`
	AckURL   string `json:"ack_url,omitempty"`
	// Lead: seconds from commit to this deploy (dora.go).
	Lead int64 `json:"-"`

	version   uint64 // deploy events: the job version (who deployed it, notifyprefs.go)
	versioned bool   // version is set (version 0 is a job's first)
	// more: the rest of Detail, computed only for an event not sent yet
	// (a build's explanation reads its log).
	more  func() string
	owner string // token events: the user whose token it is (tokens.go)
	// subject: the user the event concerns (who asked for an approval or
	// access, who scheduled a deploy), recorded as the event log's user
	// for the in-app inbox (inbox.go); unlike owner it limits nothing.
	subject string

	alertKey string     // the condition's key (alerts)
	channels []string   // the rule's channels; empty = by subscription
	html     string     // email: an HTML part next to the text (digests)
	files    []mailFile // email: attachments (cost reports)
	silenced bool       // recorded, not sent
	custom   string     // the text from the channel's template (notifytemplates.go)
	// Buttons in Slack messages (slack.go): the pending approval to
	// approve or reject, an incident still to acknowledge (Incident).
	approval string
	ackable  bool
	link     string // a link to the event in the UI, for templates
}

// text is the message: the channel's template's output, or the built-in
// text.
func (e event) text() string {
	if e.custom != "" {
		return e.custom
	}
	return e.builtinText()
}

func (e event) builtinText() string {
	if e.Event == "digest" { // Name: its title, Detail: the summary
		return "📊 flotila: " + e.Name + "\n" + e.Detail
	}
	icon, what := "❌", strings.ReplaceAll(e.Event, "_", " ")
	if strings.HasSuffix(e.Event, "_succeeded") {
		icon = "✅"
	} else if e.Resolved {
		icon, what = "✅", what+" resolved"
	} else if slices.Contains(alertEvents, e.Event) || e.Event == "suspicious_activity" {
		icon = "🚨"
	} else if e.Event == "test" {
		icon, what = "🔔", "test notification"
	} else if e.Event == "user_invited" || e.Event == "invite_accepted" {
		icon = "👤"
	} else if e.Event == "comment_mention" {
		icon, what = "💬", "you were mentioned"
	} else if e.Event == "flotila_update_available" {
		icon, what = "🆕", "a new release"
	}
	s := fmt.Sprintf("%s flotila: %s", icon, what)
	if e.Name != "" {
		s += ": " + strings.ReplaceAll(e.Name, app.Sep, "/")
	}
	if e.Project != "" && !strings.Contains(e.Name, app.Sep) {
		s += " (" + e.Project + ")"
	}
	if e.Detail != "" {
		s += "\n" + e.Detail
	}
	if rb := absoluteRunbook(e.Runbook); rb != "" && !e.Resolved {
		s += "\nRunbook: " + rb
	}
	if e.AckURL != "" {
		s += "\nAcknowledge: " + e.AckURL
	}
	return s
}

// notifyHTTP sends to notification channels (admins set them up, private
// networks allowed: self-hosted Gotify, Matrix, ntfy, Mattermost);
// contactHTTP to users' own contact methods (private networks only when
// an admin allows "contacts"; outbound.go).
var (
	notifyHTTP  = netguard.Private.Client(10 * time.Second)
	contactHTTP = optIn(outContacts).Client(10 * time.Second)
)

func notifyClient(c *store.Channel) *http.Client {
	if c.Contact {
		return contactHTTP
	}
	return notifyHTTP
}

// deliver sends one event to one channel.
func deliver(c *store.Channel, e event) error {
	e.Runbook = absoluteRunbook(e.Runbook) // a #/ address means nothing outside the UI
	if e.custom == "" {
		e = applyTemplate(c, e)
	}
	var target string
	var payload any
	hdr := http.Header{}
	switch c.Kind {
	case "email":
		return sendMail(c, e)
	case "slack":
		target, payload = c.URL, slackMessage(c, e)
	case "discord":
		// Discord refuses content over 2000 characters, Telegram text
		// over 4096 (UTF-16 units; a template may write up to 8 KiB).
		target, payload = c.URL, map[string]string{"content": truncRunes(e.text(), 1900)}
	case "telegram":
		target = "https://api.telegram.org/bot" + c.Token + "/sendMessage"
		payload = map[string]string{"chat_id": c.Chat, "text": truncRunes(e.text(), 4000)}
	case "ntfy":
		target, payload = c.URL, ntfyMessage(c, e)
		if c.Token != "" {
			hdr.Set("Authorization", "Bearer "+c.Token)
		}
	case "teams":
		target, payload = c.URL, teamsCard(e)
	case "mattermost":
		target, payload = c.URL, mattermostMessage(e)
	case "googlechat":
		target, payload = c.URL, googleChatMessage(e)
	case "gotify":
		target, payload = c.URL+"/message", gotifyMessage(e)
		hdr.Set("X-Gotify-Key", c.Token)
	case "pushover":
		return sendPushover(c, e)
	case "matrix":
		return sendMatrix(c, e)
	case "opsgenie":
		return sendOpsgenie(c, e)
	case "pagerduty":
		target, payload = pagerDutyEvent(c, e, "")
		if e.Event == "test" {
			// A test opens an incident: close it again right away.
			if err := post(c, target, payload, hdr); err != nil {
				return err
			}
			target, payload = pagerDutyEvent(c, e, "resolve")
		}
	default: // webhook: the event as JSON, plus a ready-made text
		target = c.URL
		payload = struct {
			event
			Text string `json:"text"`
		}{e, e.text()}
	}
	return post(c, target, payload, hdr)
}

// post sends JSON, retrying server errors and rate limits.
func post(c *store.Channel, target string, payload any, hdr http.Header) error {
	return sendJSON(c, "POST", target, payload, hdr)
}

// sendJSON sends JSON with the method (Matrix sends with PUT), retrying
// server errors and rate limits.
func sendJSON(c *store.Channel, method, target string, payload any, hdr http.Header) error {
	body, _ := json.Marshal(payload)
	hdr.Set("Content-Type", "application/json")
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		req, rerr := http.NewRequest(method, target, bytes.NewReader(body))
		if rerr != nil {
			return errors.New("invalid URL")
		}
		req.Header = hdr.Clone()
		var resp *http.Response
		if resp, err = notifyClient(c).Do(req); err != nil {
			// The URL carries the secret: never put it in an error or the log.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			if netguard.Refused(err) {
				break // the address stays refused
			}
			continue
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		resp.Body.Close()
		if resp.StatusCode < 300 {
			return nil
		}
		err = fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
		if resp.StatusCode < 500 && resp.StatusCode != 429 {
			break
		}
	}
	return err
}

// addedSince are the events that came after 0.97, the last version whose
// channels do not say which events they knew.
var addedSince = []string{"volume_move_failed", "storage_down", "storage_degraded"}

// channelEvents are what c is subscribed to: what was chosen and, when that
// was every alert there was, the default events added since. Nobody edits
// their channels after an upgrade to hear about a new kind of trouble.
func channelEvents(c *store.Channel) []string {
	known := func(e string) bool {
		if c.Known == nil {
			return !slices.Contains(addedSince, e)
		}
		return slices.Contains(c.Known, e)
	}
	for _, e := range alertEvents {
		if known(e) && !slices.Contains(c.Events, e) {
			return c.Events
		}
	}
	out := c.Events
	for _, e := range defaultEvents {
		if !known(e) && !slices.Contains(out, e) {
			out = append(out[:len(out):len(out)], e)
		}
	}
	return out
}

// dispatch sends an event to the channels subscribed to it, or to the
// channels its alert rule names (whatever they subscribe to).
func (s *Server) dispatch(chans []*store.Channel, e event) {
	if e.silenced {
		return
	}
	for _, c := range chans {
		if len(e.channels) > 0 {
			if !slices.Contains(e.channels, c.Name) {
				continue
			}
		} else if !slices.Contains(channelEvents(c), e.Event) || (len(c.Projects) > 0 && !slices.Contains(c.Projects, e.Project)) {
			continue
		}
		if len(c.Templates) > 0 && e.link == "" {
			e.link = s.eventLink(e)
		}
		if err := deliver(c, e); err != nil {
			slog.Warn("notify: delivery failed", "channel", c.Name, "event", e.Event, "name", e.Name, "err", err)
		} else {
			slog.Info("notified", "channel", c.Name, "event", e.Event, "name", e.Name)
		}
	}
}

// Notify runs on every replica. Each replica finds the same finished
// deployments, builds and backups; before sending, it records their keys in
// one Nomad variable with a check-and-set write, so only the replica whose
// write wins sends (at most once: a crash between claim and send loses it).
func (s *Server) Notify(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("notify", func() { s.notifyOnce() })
		}
	}
}

const notifyWindow = 24 * time.Hour

func (s *Server) notifyOnce() {
	if s.writable() != nil {
		return
	}
	s.flushHeld(time.Now().UTC())
	st, idx, err := s.store.NotifyState()
	if err != nil {
		slog.Warn("notify: state", "err", err)
		return
	}
	now := time.Now().UTC()
	if st.Since.IsZero() {
		st.Since = now // first run: nothing that already happened is news
	}
	from := st.Since
	if w := now.Add(-notifyWindow); w.After(from) {
		from = w
	}
	var fresh []event
	for _, e := range s.findEvents(from) {
		if _, seen := st.Seen[e.Key]; !seen {
			if e.more != nil {
				e.Detail += e.more()
			}
			fresh = append(fresh, e)
		}
	}
	conds, unknown := s.alertConditions(now)
	silences, _, err := s.store.Silences()
	if err != nil {
		slog.Warn("notify: silences", "err", err)
	}
	changed, alerts := evalAlerts(st, conds, unknown, now, func(rule, key string) bool {
		return slices.ContainsFunc(silences, func(m store.Silence) bool {
			return now.Before(m.Until) && ((m.Rule != "" && m.Rule == rule) || (m.Key != "" && m.Key == key))
		})
	})
	fresh = append(fresh, alerts...)
	if len(fresh) == 0 && !changed && idx != 0 {
		return
	}
	if st.Seen == nil {
		st.Seen = map[string]time.Time{}
	}
	for k, t := range st.Seen {
		if now.Sub(t) > notifyWindow+time.Hour {
			delete(st.Seen, k)
		}
	}
	for _, e := range fresh {
		st.Seen[e.Key] = now
	}
	if err := s.store.ClaimNotifyState(st, idx); err != nil {
		slog.Info("notify: not claimed (another replica sends)", "err", err)
		return
	}
	if len(fresh) == 0 {
		return
	}
	s.logNotified(fresh)
	var recs []store.AlertRecord
	for _, e := range fresh {
		if e.alertKey != "" {
			recs = append(recs, store.AlertRecord{Time: e.Time, Key: e.alertKey, Rule: e.Rule, Kind: e.Event, Name: e.Name,
				Project: e.Project, Detail: truncate(e.Detail, 300), Resolved: e.Resolved, Silenced: e.silenced})
		}
	}
	if len(recs) > 0 {
		if err := s.store.AddAlertHistory(recs); err != nil {
			slog.Warn("notify: alert history", "err", err)
		}
	}
	s.pageOncall(fresh, now)
	chans, err := s.store.ListChannels()
	if err != nil {
		slog.Warn("notify: channels", "err", err)
		return
	}
	for _, e := range fresh {
		s.dispatch(chans, e)
	}
	s.notifyUsers(fresh, chans, now)
}

// findEvents lists finished deployments, builds and backups since from.
func (s *Server) findEvents(from time.Time) []event {
	var out []event
	project := map[string]string{}
	names, _ := s.store.List()
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		project[n] = a.Project
		if a.NeedsRelease() {
			// The release of the current image failed: once per attempt.
			if v, err := s.release(a); err == nil && v.Status == "failed" && v.Image == a.Image && !v.Finished.Before(from) {
				out = append(out, event{Key: fmt.Sprintf("release/%s/%s/%d", n, v.Image, v.Attempt), Event: "release_failed", Name: n,
					Project: a.Project, Detail: fmt.Sprintf("release of %s: %s (the previous version keeps running)", v.Image, v.Error), Time: v.Finished})
			}
		}
		if !a.Builds() { // a follower's builds are its source's
			continue
		}
		bs, _ := s.builds(n)
		for _, b := range bs {
			// Build IDs start with their UTC timestamp.
			t, err := time.Parse("20060102-150405", b.ID[:min(len(b.ID), 15)])
			if err != nil || t.Before(from.Add(-time.Hour)) || (b.Status != "failed" && b.Status != "succeeded") {
				continue
			}
			if b.Error != "" {
				// Built, but its repository config file was invalid: not
				// deployed (a key of its own: build_succeeded may be out).
				out = append(out, event{Key: "build/" + n + "/" + b.ID + "/config", Event: "build_failed", Name: n, Project: a.Project,
					Detail: "build " + b.ID + " of " + b.Ref + " not deployed: " + b.Error, Time: t, subject: b.By})
				continue
			}
			e := event{Key: "build/" + n + "/" + b.ID, Event: "build_" + b.Status, Name: n, Project: a.Project,
				Detail: "build " + b.ID + " of " + b.Ref, Time: t, subject: b.By}
			if b.Status == "failed" {
				// Why, in one line (buildexplain.go): only for an event not sent yet.
				e.more = func() string { return s.buildFailedLine(n, &b) }
			}
			out = append(out, e)
		}
	}
	dbs, _ := s.store.ListDBs()
	for _, n := range dbs {
		if d, err := s.store.GetDB(n); err == nil {
			project[n] = d.Project
		}
	}

	// Rollouts of apps and databases (default namespace).
	deps, _, err := s.nomad.Deployments().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		slog.Warn("notify: deployments", "err", err)
	}
	byJob := map[string][]*api.Deployment{}
	for _, d := range deps {
		byJob[d.JobID] = append(byJob[d.JobID], d)
	}
	for _, d := range deps {
		p, ours := project[d.JobID]
		t := time.Unix(0, max(d.ModifyTime, d.CreateTime)) // ModifyTime is 0 until first change
		if !ours || t.Before(from) {
			continue
		}
		switch d.Status {
		case "failed":
			out = append(out, event{Key: "deploy/" + d.ID, Event: "deploy_failed", Name: d.JobID, Project: p,
				Detail: fmt.Sprintf("version %d: %s", d.JobVersion, deployEnd(d.StatusDescription)) + s.failedReason(d), Time: t, version: d.JobVersion, versioned: true})
		case "successful":
			if revertedFrom(byJob[d.JobID], d.JobVersion) != nil {
				continue // the failed deploy's event says which version runs again
			}
			e := event{Key: "deploy/" + d.ID, Event: "deploy_succeeded", Name: d.JobID, Project: p,
				Detail: fmt.Sprintf("version %d is live", d.JobVersion), Time: t, version: d.JobVersion, versioned: true}
			if lead, ok := s.deployLead(d, t); ok {
				e.Lead = int64(lead.Seconds())
			}
			out = append(out, e)
		}
	}

	// Newer images found by watches (notify watches; rollout watches report
	// through their rollouts).
	if ws, err := s.store.ListWatches(); err == nil {
		for _, wt := range ws {
			if wt.Action != "notify" {
				continue
			}
			for _, a := range wt.Apps {
				if a.Status != "update" || a.Found.Before(from) {
					continue
				}
				p, _, _ := strings.Cut(a.ID, app.Sep)
				out = append(out, event{Key: "update/" + a.ID + "/" + a.Newest, Event: "update_available", Name: a.ID, Project: p,
					Detail: fmt.Sprintf("%s → %s (watch %s)", a.Image, a.Newest, wt.Name), Time: a.Found})
			}
		}
	}

	// Scans that found new critical vulnerabilities.
	out = append(out, s.scanEvents(from)...)

	// Builds whose secret scan found credentials (secretscan.go).
	out = append(out, s.secretScanEvents(from)...)

	// Apps found idle (once per idle window, idle.go).
	out = append(out, s.idleEvents(from)...)

	// Newer versions of the templates apps came from (templateupdates.go).
	out = append(out, s.templateUpdateEvents(from)...)

	// Projects whose access review came due (accessreview.go).
	out = append(out, s.accessReviewEvents(from, time.Now())...)

	// Rollouts that finished.
	if ros, err := s.store.ListRollouts(); err == nil {
		for _, ro := range ros {
			if (ro.Status != "failed" && ro.Status != "succeeded") || ro.Updated.Before(from) {
				continue
			}
			out = append(out, event{Key: "rollout/" + ro.ID, Event: "rollout_" + ro.Status, Name: "rollout " + ro.ID,
				Project: ro.Selector.Project, Detail: fmt.Sprintf("%d apps: %s", len(ro.Targets), ro.Message), Time: ro.Updated})
		}
	}

	// Cron runs of apps that failed: children of the apps' periodic jobs
	// (they carry the parent's meta).
	runs, _, err := s.nomad.Jobs().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		slog.Warn("notify: jobs", "err", err)
	}
	for _, j := range runs {
		if j.ParentID == "" || j.Meta["flotila"] != "cron" || j.Status != "dead" || j.JobSummary == nil ||
			time.Unix(0, j.SubmitTime).Before(from) {
			continue
		}
		failed := 0
		for _, tg := range j.JobSummary.Summary {
			failed += tg.Failed + tg.Lost
		}
		if failed == 0 {
			continue
		}
		a := j.Meta["flotila.app"]
		out = append(out, event{Key: "cron/" + j.ID, Event: "cron_failed", Name: a, Project: project[a],
			Detail: "cron " + j.Meta["flotila.cron"] + " failed (run " + strings.TrimPrefix(j.ID, j.ParentID+"/") + ")",
			Time:   time.Unix(0, j.SubmitTime)})
	}

	out = append(out, s.drillEvents(from, project)...)
	out = append(out, s.volumeDrillEvents(from, project)...)
	out = append(out, s.failoverEvents(from)...)
	out = append(out, s.moveEvents(from)...)
	out = append(out, s.volumeMoveEvents(from)...)
	out = append(out, s.sleepEvents(from)...)
	out = append(out, s.pauseEvents(from)...)
	out = append(out, s.envScheduleEvents(from)...)
	out = append(out, s.archiveEvents(from)...)
	out = append(out, s.approvalEvents(from)...)
	out = append(out, s.accessEvents(from)...)
	out = append(out, s.verifyEvents(from)...)
	out = append(out, s.rotationEvents(from, project)...)
	out = append(out, s.maintEvents(from, project)...)
	out = append(out, s.refreshEvents(from, project)...)
	out = append(out, s.importEvents(from, project)...)
	out = append(out, s.updateEvents(from, project)...)
	out = append(out, s.baseEvents(from)...)
	out = append(out, s.nodeMaintEvents(from)...)
	out = append(out, s.scheduledDeployEvents(from)...)
	out = append(out, s.pipelineEvents(from)...)
	out = append(out, s.secretRotationEvents(from)...)
	out = append(out, s.gitopsEvents(from)...)
	out = append(out, s.ephemeralEvents(from)...)
	out = append(out, s.healthEvents(from)...)
	out = append(out, s.updateCheckEvents(from)...)
	out = append(out, s.auditStreamEvents(from)...)
	out = append(out, s.anomalyEvents(from)...)
	out = append(out, s.tokenEvents(from)...)
	out = append(out, s.dormancyEvents(from)...)

	// Backup runs: children of the periodic jobs in the system namespace,
	// and of the Raft snapshot job in the ops namespace.
	jobs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: "flotila-", AllowStale: true})
	if err != nil {
		slog.Warn("notify: jobs", "err", err)
	}
	ops, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.OpsNamespace, Prefix: render.SnapshotJob + "/", AllowStale: true})
	if err != nil && !isNotFound(err) {
		slog.Warn("notify: jobs", "namespace", render.OpsNamespace, "err", err)
	}
	jobs = append(jobs, ops...)
	for _, j := range jobs {
		if j.ParentID == "" || j.Status != "dead" || j.JobSummary == nil || time.Unix(0, j.SubmitTime).Before(from) {
			continue
		}
		name, isBackup := strings.CutPrefix(j.ParentID, "flotila-backup-")
		if !isBackup && j.ParentID != render.SnapshotJob {
			continue
		}
		done := 0
		for _, tg := range j.JobSummary.Summary {
			done += tg.Complete
		}
		if done > 0 {
			continue
		}
		e := event{Key: "backup/" + j.ID, Event: "backup_failed", Name: name, Project: project[name],
			Detail: "the scheduled backup did not finish; see job " + j.ID, Time: time.Unix(0, j.SubmitTime)}
		if !isBackup {
			e.Detail = "the cluster state snapshot did not finish; see job " + j.ID
		}
		out = append(out, e)
	}
	return out
}

// ---------- API (admin) ----------

type channelView struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Target   string   `json:"target"` // where it goes, without the secret
	Events   []string `json:"events"`
	Projects []string `json:"projects"`
	// Settings that are not secrets, for the edit form.
	Chat  string   `json:"chat,omitempty"`
	URL   string   `json:"url,omitempty"` // ntfy's, gotify's and matrix's server only
	Topic string   `json:"topic,omitempty"`
	Host  string   `json:"host,omitempty"`
	Port  int      `json:"port,omitempty"`
	TLS   string   `json:"tls,omitempty"`
	User  string   `json:"user,omitempty"`
	From  string   `json:"from,omitempty"`
	To    []string `json:"to,omitempty"`
	// pushover (User: the user or group key)
	Retry  int `json:"retry,omitempty"`
	Expire int `json:"expire,omitempty"`
	// opsgenie: us or eu
	Region string `json:"region,omitempty"`
	// HasToken: ntfy has an access token set (gotify, pushover, matrix
	// and opsgenie always).
	HasToken bool `json:"has_token,omitempty"`
	// Templates: message templates by event kind or "default".
	Templates map[string]string `json:"templates,omitempty"`
	// slack: buttons (a signing secret is set), the path of the Slack
	// app's Interactivity Request URL, SSO email matching (slack.go).
	Interactive     bool   `json:"interactive,omitempty"`
	InteractionPath string `json:"interaction_path,omitempty"`
	HasBotToken     bool   `json:"has_bot_token,omitempty"`
	EmailMatch      bool   `json:"email_match,omitempty"`
}

func viewChannel(c *store.Channel) channelView {
	v := channelView{Name: c.Name, Kind: c.Kind, Events: channelEvents(c), Projects: c.Projects, Templates: c.Templates}
	switch c.Kind {
	case "telegram":
		v.Target, v.Chat = "chat "+c.Chat, c.Chat
	case "email":
		v.Target = strings.Join(c.To, ", ") + " via " + c.Host
		v.Host, v.Port, v.TLS, v.User, v.From, v.To = c.Host, c.Port, c.TLS, c.User, c.From, c.To
	case "ntfy":
		v.URL, v.Topic, v.HasToken = c.URL, c.Topic, c.Token != ""
		v.Target = strings.TrimPrefix(strings.TrimPrefix(c.URL, "https://"), "http://") + "/" + c.Topic
	case "pagerduty":
		v.Target = "PagerDuty Events API"
	case "gotify":
		v.URL, v.HasToken = c.URL, c.Token != ""
		v.Target = strings.TrimPrefix(strings.TrimPrefix(c.URL, "https://"), "http://")
	case "pushover":
		v.User, v.Retry, v.Expire, v.HasToken = c.User, c.Retry, c.Expire, c.Token != ""
		v.Target = "Pushover user " + trunc(c.User, 6) + "…"
	case "matrix":
		v.URL, v.Chat, v.HasToken = c.URL, c.Chat, c.Token != ""
		v.Target = c.Chat + " on " + strings.TrimPrefix(strings.TrimPrefix(c.URL, "https://"), "http://")
	case "opsgenie":
		v.Region, v.HasToken = c.Region, c.Token != ""
		v.Target = "Opsgenie Alert API (" + strings.ToUpper(c.Region) + ")"
	case "slack":
		if u, err := url.Parse(c.URL); err == nil {
			v.Target = u.Host
		}
		if c.SigningSecret != "" {
			v.Interactive, v.InteractionPath = true, "/hooks/slack/"+c.Name
		}
		v.HasBotToken, v.EmailMatch = c.BotToken != "", c.EmailMatch
	default:
		if u, err := url.Parse(c.URL); err == nil {
			v.Target = u.Host
		}
	}
	return v
}

func (s *Server) listChannels(w http.ResponseWriter, _ *http.Request) {
	cs, err := s.store.ListChannels()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []channelView{}
	for _, c := range cs {
		out = append(out, viewChannel(c))
	}
	writeJSON(w, map[string]any{"channels": out, "events": notifyEvents, "template_fields": tmplFields, "template_functions": tmplAllowed})
}

// putChannel creates or updates a channel. The URL/token is write-only:
// omit it to keep the stored one. Omitted templates keep the stored ones;
// {} removes them.
func (s *Server) putChannel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var in struct {
		store.Channel
		// RemoveInteractivity: drop a slack channel's signing secret and
		// bot token (they are write-only: omitted keeps them).
		RemoveInteractivity bool `json:"remove_interactivity"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192+tmplMaxCount*tmplMaxBytes)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	c := in.Channel
	keepTemplates := c.Templates == nil
	c.Name = name
	if !chanNameRe.MatchString(name) {
		httpErr(w, 422, errors.New("name: lowercase letters, digits and dashes"))
		return
	}
	old, oldErr := s.store.GetChannel(name)
	if oldErr == nil && old.Kind == c.Kind {
		if c.URL == "" {
			c.URL = old.URL
		}
		if c.Token == "" {
			c.Token = old.Token
		}
		if c.Password == "" && c.User == old.User {
			c.Password = old.Password
		}
		if c.Region == "" {
			c.Region = old.Region
		}
		if c.SigningSecret == "" {
			c.SigningSecret = old.SigningSecret
		}
		if c.BotToken == "" {
			c.BotToken = old.BotToken
		}
	}
	if in.RemoveInteractivity {
		c.SigningSecret, c.BotToken, c.EmailMatch = "", "", false
	}
	// Templates are text, not tied to the kind: kept on a kind change too
	// (checked again below in the new kind's format).
	if oldErr == nil && keepTemplates {
		c.Templates = old.Templates
	}
	if len(c.Events) == 0 {
		c.Events = defaultEvents
	}
	c.Known = notifyEvents
	for _, e := range c.Events {
		if !slices.Contains(notifyEvents, e) {
			httpErr(w, 422, fmt.Errorf("event %q: one of %s", e, strings.Join(notifyEvents, ", ")))
			return
		}
	}
	switch c.Kind {
	case "slack", "discord", "webhook":
		u, err := url.Parse(c.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			httpErr(w, 422, errors.New("url: an http(s) URL is required"))
			return
		}
		c.Token, c.Chat, c.Topic = "", "", ""
		clearMail(&c)
		if c.Kind == "slack" {
			if err := checkSlackInteractivity(&c); err != nil {
				httpErr(w, 422, err)
				return
			}
		}
	case "telegram":
		if !regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`).MatchString(c.Token) || c.Chat == "" {
			httpErr(w, 422, errors.New("telegram needs token (from @BotFather) and chat (chat id)"))
			return
		}
		c.URL, c.Topic = "", ""
		clearMail(&c)
	case "email", "ntfy", "teams", "pagerduty", "mattermost", "googlechat", "gotify", "pushover", "matrix", "opsgenie":
		if err := checkChannel(&c); err != nil {
			httpErr(w, 422, err)
			return
		}
	default:
		httpErr(w, 422, errors.New("kind: one of slack, discord, telegram, webhook, email, ntfy, teams, pagerduty, mattermost, googlechat, gotify, pushover, matrix, opsgenie"))
		return
	}
	if c.Kind != "slack" {
		c.SigningSecret, c.BotToken, c.EmailMatch = "", "", false
	}
	if err := checkChannelTarget(&c); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := checkTemplates(&c); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutChannel(&c); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewChannel(&c))
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteChannel(r.PathValue("name")); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testChannel sends a test message now and reports the result.
func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.GetChannel(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	e := event{Event: "test", Detail: "sent by " + who(r).Name + "; this channel works", Time: time.Now().UTC()}
	e.link = s.eventLink(e)
	if err := deliver(c, e); err != nil {
		httpErr(w, 502, fmt.Errorf("delivery failed: %w", err))
		return
	}
	writeJSON(w, map[string]string{"status": "sent"})
}

// checkChannelTarget refuses a channel's URL or SMTP server that names a
// loopback, link-local or metadata address or a cluster port (connections
// are checked again when made: netguard.Private).
func checkChannelTarget(c *store.Channel) error {
	if c.URL != "" {
		if err := netguard.Private.CheckURL(c.URL); err != nil {
			return fmt.Errorf("url: %w", err)
		}
	}
	if c.Host != "" {
		if err := checkHostPort(netguard.Private, net.JoinHostPort(c.Host, strconv.Itoa(c.Port))); err != nil {
			return fmt.Errorf("host: %w", err)
		}
	}
	return nil
}
