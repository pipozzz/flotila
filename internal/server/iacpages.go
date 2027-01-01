package server

// Status pages, webhooks and environment schedules in flotila.yaml
// (iacwatch.go has the rules lists follow). A page's incidents, windows,
// subscribers and password, and a webhook's signing secret, are not part
// of the file.

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// webhookFile is a webhook as the file has it.
type webhookFile struct {
	URL    string   `json:"url"`
	Events []string `json:"events"` // empty: all
	Paused bool     `json:"paused"`
}

func canonWebhook(h *webhookFile) map[string]any {
	m := map[string]any{"url": h.URL}
	if len(h.Events) > 0 {
		m["events"] = norm(h.Events)
	}
	if h.Paused {
		m["paused"] = true
	}
	return m
}

// pageFile is a status page as the file has it.
type pageFile struct {
	Title         string                   `json:"title"`
	Description   string                   `json:"description,omitempty"`
	Domain        string                   `json:"domain,omitempty"`
	Components    []store.Component        `json:"components,omitempty"`
	Subscriptions *store.PageSubscriptions `json:"subscriptions,omitempty"`
	Branding      *store.StatusBranding    `json:"branding,omitempty"`
	EmbedOrigins  []string                 `json:"embed_origins,omitempty"`
	Access        string                   `json:"access,omitempty"`
	SignIn        *store.StatusSignIn      `json:"sign_in,omitempty"`
}

// canonPage is a page as the file has it: its checks by their name alone,
// without defaults.
func canonPage(p *store.StatusPage) map[string]any {
	f := pageFile{Title: p.Title, Description: p.Description, Domain: p.Domain, Subscriptions: p.Subscriptions,
		Branding: p.Branding, EmbedOrigins: p.EmbedOrigins, Access: p.Access, SignIn: p.SignIn}
	for _, c := range p.Components {
		c.Check = strings.TrimPrefix(c.Check, p.Project+app.Sep)
		f.Components = append(f.Components, c)
	}
	if f.Access == accessPublic {
		f.Access = ""
	}
	if f.Subscriptions != nil && !f.Subscriptions.Email {
		f.Subscriptions = nil
	}
	return norm(&f).(map[string]any)
}

// projectPages lists the project's pages by name, and every page's name.
func (s *Server) projectPages(project string) (map[string]*store.StatusPage, map[string]bool, error) {
	list, err := s.store.ListStatusPages()
	if err != nil {
		return nil, nil, err
	}
	mine, all := map[string]*store.StatusPage{}, map[string]bool{}
	for _, p := range list {
		all[p.Name] = true
		if p.Project == project {
			mine[p.Name] = p
		}
	}
	return mine, all, nil
}

func (s *Server) projectWebhooks(project string) (map[string]*webhookFile, error) {
	list, err := s.store.ListWebhooks()
	if err != nil {
		return nil, err
	}
	out := map[string]*webhookFile{}
	for _, h := range list {
		if h.Project == project {
			out[h.Name] = &webhookFile{URL: h.URL, Events: h.Events, Paused: h.Paused}
		}
	}
	return out, nil
}

// exportPages adds the project's status pages and, for its admins, its
// webhooks to an export.
func (s *Server) exportPages(r *http.Request, project string, doc map[string]any) error {
	pages, _, err := s.projectPages(project)
	if err != nil {
		return err
	}
	out := map[string]any{}
	for n, p := range pages {
		out[n] = canonPage(p)
	}
	if len(out) > 0 {
		doc["status_pages"] = out
	}
	if !who(r).roleIn(project).Allows(auth.Admin) {
		return nil
	}
	hooks, err := s.projectWebhooks(project)
	if err != nil {
		return err
	}
	hs := map[string]any{}
	for n, h := range hooks {
		hs[n] = canonWebhook(h)
	}
	if len(hs) > 0 {
		doc["webhooks"] = hs
	}
	return nil
}

// planPages plans the file's status pages, webhooks and environment
// schedules. old is the stored project, nil for a new one.
func (s *Server) planPages(pl *plan, d *iacDoc, old *app.Project, admin, prune bool) error {
	if d.StatusPages != nil {
		cur, all, err := s.projectPages(d.Project)
		if err != nil {
			return err
		}
		want := map[string]*store.StatusPage{}
		for n, entry := range d.StatusPages {
			if all[n] && cur[n] == nil {
				return fmt.Errorf("status page %s: another project has a page of this name; pick another", n)
			}
			if want[n], err = s.planPage(d, n, entry); err != nil {
				return fmt.Errorf("status page %s: %w", n, err)
			}
		}
		planNamed(pl, "status_page", "status page", want, cur, canonPage, func(n string) string { return n }, prune)
		// A check goes only after the pages that showed it.
		rest, gone := []change{}, []change{}
		for _, c := range pl.Changes {
			if c.Kind == "check" && c.Action == "delete" {
				gone = append(gone, c)
			} else {
				rest = append(rest, c)
			}
		}
		pl.Changes = append(rest, gone...)
	}
	before := len(pl.Changes)
	if d.Webhooks != nil {
		cur, err := s.projectWebhooks(d.Project)
		if err != nil {
			return err
		}
		want := map[string]*webhookFile{}
		for n, entry := range d.Webhooks {
			h := &webhookFile{}
			if err := fileEntry(entry, h); err != nil {
				return fmt.Errorf("webhook %s: %w", n, err)
			}
			h.URL = strings.TrimSpace(h.URL)
			if !hookNameRe.MatchString(n) || strings.Contains(n, app.Sep) {
				return fmt.Errorf("webhook %s: name: lowercase letters, digits and single dashes, up to 31", n)
			}
			if err := validWebhookURL(h.URL); err != nil {
				return fmt.Errorf("webhook %s: %w", n, err)
			}
			events := []string{}
			for _, e := range h.Events {
				if !slices.Contains(eventTypes, e) {
					return fmt.Errorf("webhook %s: unknown event type %q", n, e)
				}
				if !slices.Contains(events, e) {
					events = append(events, e)
				}
			}
			h.Events = events // [] in the PUT: all (omitted would keep the old)
			if cur[n] == nil {
				pl.Notes = append(pl.Notes, "webhook "+n+" gets a signing secret of its own: rotate it to see it")
			}
			want[n] = h
		}
		planNamed(pl, "webhook", "webhook", want, cur, canonWebhook, func(n string) string { return n }, prune)
	}
	if err := s.planSchedules(pl, d, old); err != nil {
		return err
	}
	if len(pl.Changes) > before && !admin {
		return errors.New("webhooks, schedule: only an admin of the project changes them")
	}
	return nil
}

// planPage reads and checks one page, as far as a plan can: a check it
// shows may only come with this file (apply checks all).
func (s *Server) planPage(d *iacDoc, name string, entry map[string]any) (*store.StatusPage, error) {
	if err := app.ValidSegment("status page", name); err != nil {
		return nil, err
	}
	if _, ok := entry["password"]; ok {
		return nil, errors.New("password: not in a file; set it on the Uptime page")
	}
	f := pageFile{}
	if err := fileEntry(entry, &f); err != nil {
		return nil, err
	}
	p := &store.StatusPage{Name: name, Project: d.Project, Title: strings.TrimSpace(f.Title), Description: f.Description,
		Domain: strings.ToLower(strings.TrimSpace(f.Domain)), Components: []store.Component{}, Subscriptions: f.Subscriptions,
		Branding: f.Branding, Access: f.Access, SignIn: f.SignIn}
	stored := true
	for i, c := range f.Components {
		c.Name = strings.TrimSpace(c.Name)
		check := strings.TrimPrefix(c.Check, d.Project+app.Sep)
		c.Check = d.Project + app.Sep + check
		p.Components = append(p.Components, c)
		_, err := s.store.GetCheck(c.Check)
		if err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if _, ok := d.Checks[check]; !ok {
			return nil, fmt.Errorf("components[%d].check: no check %q in the project or under checks", i, check)
		}
		stored = false
	}
	origins, err := validEmbedOrigins(f.EmbedOrigins)
	if err != nil {
		return nil, err
	}
	p.EmbedOrigins = origins
	if stored {
		if _, err := s.store.GetProject(d.Project); err == nil {
			if err := s.validStatusPage(p, name); err != nil {
				return nil, err
			}
		}
	}
	if err := validStatusAccess(p); err != nil {
		return nil, err
	}
	if p.Access == accessPassword {
		if a, err := s.store.GetStatusAccess(name); errors.Is(err, store.ErrNotFound) || err == nil && a.Hash == "" {
			return nil, errors.New("access password: set the password on the Uptime page first")
		} else if err != nil {
			return nil, err
		}
	}
	if err := s.validSubscriptions(p); err != nil {
		return nil, err
	}
	_, keep, err := validBranding(p.Branding)
	if err != nil {
		return nil, err
	}
	if err := s.checkKeptImages(name, p.Branding, keep); err != nil {
		return nil, err
	}
	if b := p.Branding; b != nil && defaultLook(b) {
		p.Branding = nil
	}
	return p, nil
}

// planSchedules plans the schedule of each environment that names one.
func (s *Server) planSchedules(pl *plan, d *iacDoc, old *app.Project) error {
	for _, env := range slices.Sorted(maps.Keys(d.Environments)) {
		sch := d.Environments[env].Schedule
		if sch == nil {
			continue
		}
		var cur *app.EnvSchedule
		if old != nil {
			if rec, err := s.store.GetEnvSchedule(d.Project, env); err == nil {
				cur = &rec.Schedule
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		if len(sch.Pause)+len(sch.Resume) == 0 && sch.TimeZone == "" && len(sch.Exclude) == 0 && !sch.SuspendCron {
			if cur != nil {
				pl.Changes = append(pl.Changes, change{Kind: "schedule", ID: env, Action: "delete"})
			}
			continue
		}
		if err := sch.Validate(); err != nil {
			return fmt.Errorf("environment %s: %w", env, err)
		}
		p := &app.Project{Protected: d.Protected}
		if d.Protected == nil && old != nil {
			p.Protected = old.Protected
		}
		if p.ProtectionOf(env) != nil {
			return fmt.Errorf("environment %s is protected: its changes wait for approvals, so it cannot have a schedule", env)
		}
		canon := func(x *app.EnvSchedule) map[string]any { return norm(x).(map[string]any) }
		if cur == nil {
			pl.Changes = append(pl.Changes, change{Kind: "schedule", ID: env, Action: "create", body: sch})
		} else if f := diff(canon(cur), canon(sch)); len(f) > 0 {
			pl.Changes = append(pl.Changes, change{Kind: "schedule", ID: env, Action: "update", Fields: f, body: sch})
		}
	}
	return nil
}
