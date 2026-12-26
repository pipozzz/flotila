package server

// Client certificate authentication per web service (app.ClientAuth):
// the edge's TLS site for the service's domains asks for a client
// certificate and verifies it against the service's CAs. The record keeps
// the PEM (CA certificates are public); the edge reads the CAs as base64
// DER from the caddy task's own variable (store/clientcas.go), keyed by
// the set's hash, which the service meta flotila_mtls names. putApp adds
// the sets before the job and keeps the previous record's until the next
// save, so a site never names a set the edge lacks (and if it did, the
// edge answers 503 rather than going without).
//
// A TLS handshake knows the host, not the path: every service on a domain
// must have the same client_auth, checked within an app by Validate and
// across the apps of a project (path routing) here.

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// clientCASets is an app's CA sets for the edge: hash → base64 DER.
func clientCASets(a *app.App) map[string]string {
	out := map[string]string{}
	if a == nil {
		return out
	}
	for _, sv := range a.Services {
		if h := sv.ClientAuth.Hash(); h != "" {
			out[h] = sv.ClientAuth.DER()
		}
	}
	return out
}

// syncClientCAs adds the app's CA sets for the edge before the record and
// the job that name them; the sets it had stay (the running job names
// them until the new one replaces it). A save that fails leaves them: a
// set nobody's meta names is never used.
func (s *Server) syncClientCAs(a *app.App) error {
	return s.store.AddClientCAs(a.ID, clientCASets(a))
}

// pruneClientCAs, after the record is stored, keeps the sets of the new
// record and of the previous one (still running while the new one
// deploys, so rotating a CA never leaves a site without its CAs) and
// drops older ones.
func (s *Server) pruneClientCAs(a, old *app.App) {
	sets := clientCASets(a)
	maps.Copy(sets, clientCASets(old))
	if err := s.store.SetClientCAs(a.ID, sets); err != nil {
		slog.Warn("client certificate CAs", "app", a.ID, "err", err)
	}
}

// releaseClientCAs drops a stopped or deleted app's CA sets (also those a
// previous save left).
func (s *Server) releaseClientCAs(id string) {
	if err := s.store.SetClientCAs(id, nil); err != nil {
		slog.Warn("client certificate CAs", "app", id, "err", err)
	}
}

// checkClientAuth is putApp's check of the CAs a save adds or changes:
// none expired (a set kept as it was is not checked again, so an
// unrelated change still saves; the cert_expiring alert reports it).
func checkClientAuth(a, old *app.App, now time.Time) error {
	for _, sv := range a.Services {
		if sv.ClientAuth == nil {
			continue
		}
		if old != nil {
			if p := old.Service(sv.Name); p != nil && p.ClientAuth.Hash() == sv.ClientAuth.Hash() {
				continue
			}
		}
		if _, err := app.ParseClientCAs(sv.ClientAuth.CA, now); err != nil {
			return fmt.Errorf("service %s: client_auth: ca: %w", sv.Name, err)
		}
	}
	return nil
}

// clientAuthConflict: a's services agree on client_auth with the other
// apps' services on the same domains. Only domains whose settings this
// save adds or changes are checked.
func clientAuthConflict(a, old *app.App, others []*app.App) error {
	mine := domainClientAuth(a)
	had := domainClientAuth(old)
	type owner struct{ app, svc, edge string }
	theirs := map[string]owner{}
	for _, o := range others {
		for _, sv := range o.Services {
			for _, d := range sv.Domains {
				if _, ok := theirs[d]; !ok {
					theirs[d] = owner{o.ID, sv.Name, sv.ClientAuth.Edge()}
				}
			}
		}
	}
	domains := make([]string, 0, len(mine))
	for d := range mine {
		domains = append(domains, d)
	}
	slices.Sort(domains)
	for _, d := range domains {
		e := mine[d]
		if prev, ok := had[d]; ok && prev == e {
			continue
		}
		if o, ok := theirs[d]; ok && o.edge != e {
			return fmt.Errorf("%s is shared with app %s (service %s), which has %s; client certificates are per domain (TLS), so every service on it needs the same client_auth: change both, or give one of them another domain",
				d, o.app, o.svc, app.DescribeClientAuth(o.edge))
		}
	}
	return nil
}

// domainClientAuth maps an app's domains to their client_auth (Edge()).
func domainClientAuth(a *app.App) map[string]string {
	out := map[string]string{}
	if a == nil {
		return out
	}
	for _, sv := range a.Services {
		if sv.Port == 0 || sv.Layer4() {
			continue
		}
		for _, d := range sv.Domains {
			out[d] = sv.ClientAuth.Edge()
		}
	}
	return out
}

// clientCAViews: the CA certificates of each service with client_auth,
// as facts (GET /api/apps/{id}).
func clientCAViews(a *app.App, now time.Time) map[string][]app.ClientCA {
	out := map[string][]app.ClientCA{}
	for _, sv := range a.Services {
		if cs := sv.ClientAuth.Certificates(); len(cs) > 0 {
			out[sv.Name] = app.ClientCAFacts(cs, now)
		}
	}
	return out
}

// clientCAObservations: CAs of client_auth within certExpiringDays of
// their end, or past it (cert_expiring: then no client gets through).
func clientCAObservations(apps []*app.App, now time.Time) []observation {
	var out []observation
	for _, a := range apps {
		for _, sv := range a.Services {
			for _, c := range app.ClientCAFacts(sv.ClientAuth.Certificates(), now) {
				if c.DaysLeft >= certExpiringDays {
					continue
				}
				d := fmt.Sprintf("the client certificate CA %s of %s/%s expires on %s, in %d days; add its successor to client_auth before then",
					c.Subject, a.ID, sv.Name, c.NotAfter.Format(time.DateOnly), c.DaysLeft)
				if now.After(c.NotAfter) {
					d = fmt.Sprintf("the client certificate CA %s of %s/%s expired on %s: the edge accepts no certificate it issued; replace it in client_auth",
						c.Subject, a.ID, sv.Name, c.NotAfter.Format(time.DateOnly))
				}
				out = append(out, observation{kind: "cert_expiring", target: "client-ca/" + a.ID + "/" + sv.Name + "/" + c.Fingerprint[:16],
					name: "client CA " + c.Subject, project: a.Project, env: a.Environment, ws: a.Name,
					value: float64(c.DaysLeft), detail: func(float64) string { return d }})
			}
		}
	}
	return out
}

// clientAuthChanged: a's client_auth settings differ from old's (a
// service with client_auth added or changed).
func clientAuthChanged(a, old *app.App) bool {
	for _, sv := range a.Services {
		if sv.ClientAuth == nil {
			continue
		}
		if old == nil {
			return true
		}
		if p := old.Service(sv.Name); p == nil || p.ClientAuth.Edge() != sv.ClientAuth.Edge() {
			return true
		}
	}
	return false
}

// edgeKnowsClientAuth: an edge job that predates client certificates
// would serve the service without them (its template ignores the meta),
// so a save that turns them on waits for the edge's update. No edge job
// yet: the one installed later is this release's.
func (s *Server) edgeKnowsClientAuth() error {
	ok, err := s.edgeTemplateHas("flotila_mtls")
	if err != nil {
		return fmt.Errorf("client_auth: the edge job: %w", err)
	}
	if !ok {
		return errEdgeTooOld
	}
	return nil
}

// edgeTemplateHas: the running edge job's templates mention marker (a
// service meta key its template reads), or there is no edge job yet.
func (s *Server) edgeTemplateHas(marker string) (bool, error) {
	job, _, err := s.nomad.Jobs().Info(edgeJob, &api.QueryOptions{Namespace: "default"})
	if isNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			for _, tm := range t.Templates {
				if tm.EmbeddedTmpl != nil && strings.Contains(*tm.EmbeddedTmpl, marker) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

var errEdgeTooOld = fmt.Errorf("client_auth: the edge job predates client certificates and would serve the service without them; update the edge on the Components page first")
