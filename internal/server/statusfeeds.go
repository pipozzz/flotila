package server

// Status page feeds and widgets: Atom 1.0 and RSS 2.0 feeds of a page's
// incidents and maintenance windows, a tiny script-free page to embed in
// an iframe (/embed, allowed only for the page's embed_origins) and an
// SVG badge of the page's state. All are public like the page, built from
// its cached view (statusTTL) and served on the page path and on the
// page's own domain.
//
// A feed has one entry per incident (all its updates, newest first, in
// the entry's content; the entry's updated time is its latest update) and
// one per maintenance window (its state: scheduled, in progress,
// completed). Entry ids are tag: URIs of the page and the incident's or
// window's id, so they do not change with the page's domain.

import (
	"encoding/xml"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	_ "embed"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	feedEntriesMax  = 50
	embedOriginsMax = 10
	// feedTagPrefix starts every feed and entry id (RFC 4151).
	feedTagPrefix = "tag:flotila.dev,2026:status/"
)

var feedRoutes = []string{"feed.atom", "feed.rss", "embed", "badge.svg"}

// feedEntry is an incident or a maintenance window as a feed shows it.
type feedEntry struct {
	ID        string // tag: URI
	Anchor    string // incident-<id> | maintenance-<id>
	Title     string
	Category  string // minor | major | maintenance
	Published time.Time
	Updated   time.Time
	HTML      string // the content, escaped HTML
}

// feedEntries lists the page's incidents and maintenance windows, the
// most recently changed first, at most feedEntriesMax.
func feedEntries(p *store.StatusPage, now time.Time) []feedEntry {
	var out []feedEntry
	tag := feedTagPrefix + p.Name
	for _, in := range p.Incidents {
		e := feedEntry{ID: tag + "/incident/" + in.ID, Anchor: "incident-" + in.ID, Category: in.Impact,
			Title: in.Title + " (" + upperFirst(in.Status) + ")", Published: in.Created, Updated: in.Created}
		var b strings.Builder
		fmt.Fprintf(&b, "<p><b>Impact:</b> %s", html.EscapeString(in.Impact))
		if len(in.Components) > 0 {
			fmt.Fprintf(&b, " · <b>Components:</b> %s", html.EscapeString(strings.Join(in.Components, ", ")))
		}
		b.WriteString("</p>")
		for _, u := range in.Updates {
			if u.Time.After(e.Updated) {
				e.Updated = u.Time
			}
			fmt.Fprintf(&b, "<p><b>%s</b> · %s<br>%s</p>", html.EscapeString(upperFirst(u.Status)), feedWhen(u.Time),
				strings.ReplaceAll(html.EscapeString(u.Message), "\n", "<br>"))
		}
		e.HTML = b.String()
		out = append(out, e)
	}
	for _, mt := range p.Maintenance {
		state, upd := "scheduled", mt.Created
		switch {
		case !now.Before(mt.Until):
			state, upd = "completed", mt.Until
		case !now.Before(mt.From):
			state, upd = "in progress", mt.From
		}
		if upd.IsZero() {
			upd = mt.From
		}
		var b strings.Builder
		fmt.Fprintf(&b, "<p><b>%s</b> · %s – %s", upperFirst(state), feedWhen(mt.From), feedWhen(mt.Until))
		if len(mt.Components) > 0 {
			fmt.Fprintf(&b, " · <b>Components:</b> %s", html.EscapeString(strings.Join(mt.Components, ", ")))
		}
		b.WriteString("</p>")
		if mt.Message != "" {
			fmt.Fprintf(&b, "<p>%s</p>", strings.ReplaceAll(html.EscapeString(mt.Message), "\n", "<br>"))
		}
		pub := mt.Created
		if pub.IsZero() {
			pub = upd
		}
		out = append(out, feedEntry{ID: tag + "/maintenance/" + mt.ID, Anchor: "maintenance-" + mt.ID, Category: "maintenance",
			Title: "Maintenance: " + mt.Title + " (" + state + ")", Published: pub, Updated: upd, HTML: b.String()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	if len(out) > feedEntriesMax {
		out = out[:feedEntriesMax]
	}
	return out
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func feedWhen(t time.Time) string { return t.UTC().Format("Jan 2, 15:04 UTC") }

// validEmbedOrigins normalizes a page's embed_origins: https origins
// (scheme, host, optional port; a leading *. for subdomains), no paths.
func validEmbedOrigins(in []string) ([]string, error) {
	if len(in) > embedOriginsMax {
		return nil, fmt.Errorf("embed_origins: at most %d", embedOriginsMax)
	}
	var out []string
	for i, o := range in {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		u, err := url.Parse(o)
		bad := err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != ""
		var host string
		if !bad {
			host = strings.ToLower(u.Hostname())
			port := u.Port()
			bad = !app.ValidDomain(strings.TrimPrefix(host, "*.")) || strings.HasSuffix(u.Host, ":") ||
				(port != "" && strings.Trim(port, "0123456789") != "")
			if port != "" {
				host += ":" + port
			}
		}
		if bad {
			return nil, fmt.Errorf("embed_origins[%d] %q: an https origin like https://example.com", i, o)
		}
		out = append(out, "https://"+host)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// embedCSP: the widget may be framed by the page's origins only.
func embedCSP(origins []string) string {
	fa := "'none'"
	if len(origins) > 0 {
		fa = strings.Join(origins, " ")
	}
	return "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors " + fa
}

// pageURL is the page's address as the request reached it.
func pageURL(r *http.Request, base string) string {
	if base == "" { // its own domain, through the edge
		return "https://" + r.Host + "/"
	}
	return publicBase(r) + base
}

// serveStatusExtra serves feed.atom, feed.rss, embed and badge.svg.
func (s *Server) serveStatusExtra(w http.ResponseWriter, r *http.Request, v *publicStatus, name, base, rest string) {
	switch rest {
	case "badge.svg":
		val, color := pageBadge(v.Status)
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		w.Write(badgeSVG("status", val, color))
		return
	case "embed":
		bv := brandingFor(v.Branding, base)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", embedCSP(v.embedOrigins))
		framable(w) // frame-ancestors decides (secheaders.go)
		home := base
		if home == "" {
			home = "/"
		}
		embedTmpl.Execute(w, embedData{Title: v.Title, Status: v.Status, Text: statusText(v.Status), Link: home, Branding: bv})
		return
	}
	page := pageURL(r, base)
	updated := v.Updated
	if len(v.feed) > 0 {
		updated = v.feed[0].Updated
	}
	var doc any
	if rest == "feed.atom" {
		w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
		doc = atomFor(v, name, page, updated)
	} else {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		doc = rssFor(v, page, updated)
	}
	w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", " ")
	enc.Encode(doc)
}

func statusText(st string) string {
	switch st {
	case "operational":
		return "All systems operational"
	case "degraded":
		return "Some systems are having problems"
	case "outage":
		return "Major outage"
	}
	return "Maintenance in progress"
}

// ---- Atom 1.0 (RFC 4287) ----

type atomFeed struct {
	XMLName  xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title    string      `xml:"title"`
	Subtitle string      `xml:"subtitle,omitempty"`
	ID       string      `xml:"id"`
	Updated  string      `xml:"updated"`
	Links    []atomLink  `xml:"link"`
	Author   atomAuthor  `xml:"author"`
	Entries  []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomAuthor struct {
	Name string `xml:"name"`
}

type atomCategory struct {
	Term string `xml:"term,attr"`
}

type atomText struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

type atomEntry struct {
	Title     string       `xml:"title"`
	ID        string       `xml:"id"`
	Published string       `xml:"published"`
	Updated   string       `xml:"updated"`
	Link      atomLink     `xml:"link"`
	Category  atomCategory `xml:"category"`
	Content   atomText     `xml:"content"`
}

func atomFor(v *publicStatus, name, page string, updated time.Time) *atomFeed {
	self := strings.TrimSuffix(page, "/") + "/feed.atom"
	f := &atomFeed{Title: v.Title + " status", Subtitle: v.Description, ID: feedTagPrefix + name, Updated: updated.UTC().Format(time.RFC3339),
		Links:  []atomLink{{Rel: "alternate", Type: "text/html", Href: page}, {Rel: "self", Type: "application/atom+xml", Href: self}},
		Author: atomAuthor{Name: v.Title}, Entries: []atomEntry{}}
	for _, e := range v.feed {
		f.Entries = append(f.Entries, atomEntry{Title: e.Title, ID: e.ID, Published: e.Published.UTC().Format(time.RFC3339),
			Updated: e.Updated.UTC().Format(time.RFC3339), Link: atomLink{Rel: "alternate", Type: "text/html", Href: page + "#" + e.Anchor},
			Category: atomCategory{Term: e.Category}, Content: atomText{Type: "html", Body: e.HTML}})
	}
	return f
}

// ---- RSS 2.0 ----

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	Self          atomLink  `xml:"atom:link"`
	LastBuildDate string    `xml:"lastBuildDate"`
	TTL           int       `xml:"ttl"`
	Items         []rssItem `xml:"item"`
}

type rssGUID struct {
	IsPermaLink string `xml:"isPermaLink,attr"`
	Value       string `xml:",chardata"`
}

type rssItem struct {
	Title       string  `xml:"title"`
	Link        string  `xml:"link"`
	GUID        rssGUID `xml:"guid"`
	PubDate     string  `xml:"pubDate"`
	Category    string  `xml:"category"`
	Description string  `xml:"description"`
}

func rssFor(v *publicStatus, page string, updated time.Time) *rssFeed {
	desc := v.Description
	if desc == "" {
		desc = "Incidents and maintenance of " + v.Title
	}
	self := strings.TrimSuffix(page, "/") + "/feed.rss"
	f := &rssFeed{Version: "2.0", Atom: "http://www.w3.org/2005/Atom", Channel: rssChannel{Title: v.Title + " status", Link: page, Description: desc,
		Self: atomLink{Rel: "self", Type: "application/rss+xml", Href: self}, LastBuildDate: updated.UTC().Format(time.RFC1123Z), TTL: 1}}
	for _, e := range v.feed {
		// RSS has one date per item: the latest change.
		f.Channel.Items = append(f.Channel.Items, rssItem{Title: e.Title, Link: page + "#" + e.Anchor,
			GUID: rssGUID{IsPermaLink: "false", Value: e.ID}, PubDate: e.Updated.UTC().Format(time.RFC1123Z),
			Category: e.Category, Description: e.HTML})
	}
	return f
}

// ---- the embeddable widget ----

type embedData struct {
	Title, Status, Text, Link string
	Branding                  brandingView
}

//go:embed statusembed.html
var statusEmbedHTML string

var embedTmpl = template.Must(template.New("embed").Parse(statusEmbedHTML))
