package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// DB-IP's free IP to Country Lite as the edge's country database. A new
// file comes out every month and only the last two can be downloaded, so a
// URL set once stops working, and an edge that starts then cannot. flotila
// therefore moves the edge to the new month's file, for any database whose
// URL is DB-IP's, also one entered by hand. The wanted database is the one
// in the edge component's saved settings; nothing else is stored.

// dbipBase is where the files are (tests swap it).
var dbipBase = "https://download.db-ip.com/free/"

const dbipFile = "dbip-country-lite-2006-01.mmdb.gz"

func dbipURL(month time.Time) string { return dbipBase + month.Format(dbipFile) }

// dbipMonth is the month (2026-12) of a DB-IP file's URL ("": another).
func dbipMonth(url string) string {
	name, ok := strings.CutPrefix(url, dbipBase)
	if !ok {
		return ""
	}
	t, err := time.Parse(dbipFile, name)
	if err != nil {
		return ""
	}
	return t.Format("2006-01")
}

func monthOf(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// latestDBIP finds the newest file: this month's, or the last one's in the
// first days of a month.
func latestDBIP(ctx context.Context, now time.Time) (url, sum string, err error) {
	this := monthOf(now)
	for _, m := range []time.Time{this, this.AddDate(0, -1, 0)} {
		url = dbipURL(m)
		if sum, err = fetchGeoDB(ctx, url); err == nil {
			return url, sum, nil
		} else if !errors.Is(err, errGeoGone) {
			break
		}
	}
	return "", "", fmt.Errorf("DB-IP's country database: %w", err)
}

// GeoDB keeps DB-IP's country database current until ctx ends.
func (s *Server) GeoDB(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.loopRun("geo-db", func() { s.geoDBOnce(ctx, time.Now()) })
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// geoDBDue: whether to look for a newer file. The edge restarts with it,
// so a file that can still be downloaded waits for the night (2-5 h UTC).
func geoDBDue(cur edgeGeo, now time.Time) bool {
	now = now.UTC()
	this := monthOf(now)
	switch {
	case cur.Month == this.Format("2006-01"):
		return false
	case cur.Month == this.AddDate(0, -1, 0).Format("2006-01"):
		return now.Hour() >= 2 && now.Hour() < 5
	}
	return true
}

func (s *Server) geoDBOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	st := s.storedComponent("edge")
	if st == nil || dbipMonth(st.Values["geo_db_url"]) == "" {
		return
	}
	c, _ := componentByKey("edge")
	job := s.installedJob(c)
	if job == nil {
		return
	}
	cur := jobGeo(job)
	if cur.On && cur.Month == "" || !geoDBDue(cur, now) {
		return
	}
	if ok, err := s.store.TakeGeoDBLease(replicaID, now, now.Add(10*time.Minute)); err != nil || !ok {
		return
	}
	url, sum, err := latestDBIP(ctx, now)
	if err != nil {
		slog.Warn("country database: looking for the new month's file", "err", err)
		return
	}
	if dbipMonth(url) <= cur.Month {
		return // not out yet
	}
	if _, err := s.setEdgeGeo(ctx, url, sum, "flotila (country database)"); err != nil {
		slog.Warn("country database: updating the edge", "err", err)
		return
	}
	slog.Info("country database updated", "from", cmp.Or(cur.Month, "none"), "to", dbipMonth(url))
}

// checkGeoDB is the health check of the country database (none: no
// service needs one and none is set).
func (s *Server) checkGeoDB(now time.Time) []healthCheck {
	job := s.installedJob(componentDef{Job: edgeJob, Namespace: "default"})
	if job == nil {
		return nil
	}
	g := jobGeo(job)
	users, err := s.geoUsers(1000)
	if err != nil {
		return nil
	}
	return geoHealth(g, users, now)
}

func geoHealth(g edgeGeo, users []string, now time.Time) []healthCheck {
	c := healthCheck{ID: "geo_db", Category: "edge", Title: "Country database", Status: "ok", Docs: "/guide/edge#country-rules"}
	switch {
	case !g.On && len(users) == 0:
		return nil
	case !g.On:
		c.Status, c.Items = "fail", users
		c.Finding = fmt.Sprintf("%d service(s) have country rules, but the edge has no country database: an allow list refuses everyone", len(users))
		c.Hint = "turn it on at the Edge page (Country database)"
	case g.Month != "" && g.Month < monthOf(now).AddDate(0, -1, 0).Format("2006-01"):
		c.Status = "warn"
		c.Finding = "the edge uses DB-IP's file of " + g.Month + ", which can no longer be downloaded: an edge node that starts now stays down"
		c.Hint = "flotila could not get the newer file: see the control plane's log, or set another database on the Edge page"
	case g.Month != "":
		c.Finding = "DB-IP, " + g.Month
	default:
		c.Finding = "in use"
	}
	return []healthCheck{c}
}
