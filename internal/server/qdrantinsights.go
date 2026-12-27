package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Qdrant insights: the server's version and its collections with points,
// indexed vectors, segments, the vector parameters, aliases and the size
// on disk and in RAM summed from the telemetry's segments. The Qdrant
// image has no curl or wget, so the control plane reads the REST API
// itself at the running instance's address (as flotila proxy reaches it)
// with the service's API key.

// qdrantMaxCollections caps the collections described one by one.
const qdrantMaxCollections = 200

// qdrantInsightsView is GET /api/addons/{name}/insights for qdrant.
type qdrantInsightsView struct {
	Kind string             `json:"kind"` // qdrant
	Data qdrantInsightsData `json:"data"`
}

type qdrantInsightsData struct {
	Version     string             `json:"version"`
	Collections []qdrantCollection `json:"collections"` // most points first
	// CollectionCount: collections on the server; Truncated: more than
	// were described.
	CollectionCount int  `json:"collection_count"`
	Truncated       bool `json:"truncated,omitempty"`
	// Sizes: the telemetry answered with segment sizes.
	Sizes bool `json:"sizes"`
}

type qdrantCollection struct {
	Name           string         `json:"name"`
	Status         string         `json:"status"` // green, yellow, grey, red
	Optimizer      string         `json:"optimizer,omitempty"`
	Points         int64          `json:"points"`
	IndexedVectors int64          `json:"indexed_vectors"`
	Segments       int64          `json:"segments"`
	Vectors        []qdrantVector `json:"vectors"`
	Aliases        []string       `json:"aliases,omitempty"`
	DiskBytes      int64          `json:"disk_bytes"`
	RAMBytes       int64          `json:"ram_bytes"`
}

// qdrantVector is one (named) vector of a collection; Name is "" for the
// unnamed default vector.
type qdrantVector struct {
	Name     string `json:"name,omitempty"`
	Size     int64  `json:"size"`
	Distance string `json:"distance"`
	OnDisk   bool   `json:"on_disk,omitempty"`
}

// qdrantClient reads the REST API of one Qdrant service.
type qdrantClient struct {
	base, key string
	hc        *http.Client
}

func (c qdrantClient) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("api-key", c.key)
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("qdrant %s: HTTP %d %.200s", path, resp.StatusCode, b)
	}
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return fmt.Errorf("qdrant %s: %w", path, err)
	}
	if env.Result == nil { // GET / answers without the envelope
		env.Result = b
	}
	return json.Unmarshal(env.Result, out)
}

// qdrantVectors reads a collection's params.vectors: one unnamed vector
// ({"size":…}) or a map of named ones.
func qdrantVectors(raw json.RawMessage) []qdrantVector {
	type vp struct {
		Size     int64  `json:"size"`
		Distance string `json:"distance"`
		OnDisk   bool   `json:"on_disk"`
	}
	var one vp
	if json.Unmarshal(raw, &one) == nil && one.Size > 0 {
		return []qdrantVector{{Size: one.Size, Distance: one.Distance, OnDisk: one.OnDisk}}
	}
	var named map[string]vp
	out := []qdrantVector{}
	if json.Unmarshal(raw, &named) == nil {
		for _, n := range slices.Sorted(maps.Keys(named)) {
			v := named[n]
			out = append(out, qdrantVector{Name: n, Size: v.Size, Distance: v.Distance, OnDisk: v.OnDisk})
		}
	}
	return out
}

// qdrantSizes sums ram_usage_bytes and disk_usage_bytes of the segments
// of each collection's local shards in GET /telemetry; ok is false when
// the answer has no segments (an older or a different telemetry shape).
func qdrantSizes(raw json.RawMessage) (sizes map[string][2]int64, ok bool) {
	var t struct {
		Collections struct {
			Collections []struct {
				ID     string `json:"id"`
				Shards []struct {
					Local *struct {
						Segments []struct {
							Info struct {
								RAM  int64 `json:"ram_usage_bytes"`
								Disk int64 `json:"disk_usage_bytes"`
							} `json:"info"`
						} `json:"segments"`
					} `json:"local"`
				} `json:"shards"`
			} `json:"collections"`
		} `json:"collections"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return nil, false
	}
	sizes = map[string][2]int64{}
	for _, c := range t.Collections.Collections {
		var s [2]int64
		for _, sh := range c.Shards {
			if sh.Local == nil {
				continue
			}
			for _, seg := range sh.Local.Segments {
				ok = true
				s[0] += seg.Info.Disk
				s[1] += seg.Info.RAM
			}
		}
		sizes[c.ID] = s
	}
	return sizes, ok
}

// qdrantInsights reads the version, the collections and their sizes.
func qdrantInsights(ctx context.Context, c qdrantClient) (qdrantInsightsData, error) {
	d := qdrantInsightsData{Collections: []qdrantCollection{}}
	var root struct {
		Version string `json:"version"`
	}
	if err := c.get(ctx, "/", &root); err != nil {
		return d, err
	}
	d.Version = root.Version
	var list struct {
		Collections []struct {
			Name string `json:"name"`
		} `json:"collections"`
	}
	if err := c.get(ctx, "/collections", &list); err != nil {
		return d, err
	}
	var aliases struct {
		Aliases []struct {
			Alias      string `json:"alias_name"`
			Collection string `json:"collection_name"`
		} `json:"aliases"`
	}
	if err := c.get(ctx, "/aliases", &aliases); err != nil {
		return d, err
	}
	byColl := map[string][]string{}
	for _, a := range aliases.Aliases {
		byColl[a.Collection] = append(byColl[a.Collection], a.Alias)
	}
	names := make([]string, 0, len(list.Collections))
	for _, l := range list.Collections {
		names = append(names, l.Name)
	}
	slices.Sort(names)
	d.CollectionCount = len(names)
	if len(names) > qdrantMaxCollections {
		names, d.Truncated = names[:qdrantMaxCollections], true
	}
	var sizes map[string][2]int64
	var tel json.RawMessage
	if c.get(ctx, "/telemetry?details_level=4", &tel) == nil {
		sizes, d.Sizes = qdrantSizes(tel)
	}
	for _, n := range names {
		var info struct {
			Status         string          `json:"status"`
			Optimizer      json.RawMessage `json:"optimizer_status"`
			Points         int64           `json:"points_count"`
			IndexedVectors int64           `json:"indexed_vectors_count"`
			Segments       int64           `json:"segments_count"`
			Config         struct {
				Params struct {
					Vectors json.RawMessage `json:"vectors"`
				} `json:"params"`
			} `json:"config"`
		}
		if err := c.get(ctx, "/collections/"+url.PathEscape(n), &info); err != nil {
			return d, err
		}
		col := qdrantCollection{Name: n, Status: info.Status, Points: info.Points, IndexedVectors: info.IndexedVectors,
			Segments: info.Segments, Vectors: qdrantVectors(info.Config.Params.Vectors), Aliases: byColl[n]}
		// optimizer_status: "ok" or {"error": "…"}.
		var opt string
		if json.Unmarshal(info.Optimizer, &opt) == nil {
			col.Optimizer = opt
		} else {
			var oe struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(info.Optimizer, &oe) == nil && oe.Error != "" {
				col.Optimizer = "error: " + oe.Error
			}
		}
		if s, ok := sizes[n]; ok {
			col.DiskBytes, col.RAMBytes = s[0], s[1]
		}
		d.Collections = append(d.Collections, col)
	}
	slices.SortStableFunc(d.Collections, func(a, b qdrantCollection) int {
		switch {
		case a.Points > b.Points:
			return -1
		case a.Points < b.Points:
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return d, nil
}

func (s *Server) getQdrantInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	addr := portAddr(al, "db")
	if addr == "" {
		httpErr(w, 409, fmt.Errorf("the qdrant instance has no address yet"))
		return
	}
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	data, err := qdrantInsights(ctx, qdrantClient{base: "http://" + addr, key: pw, hc: http.DefaultClient})
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, qdrantInsightsView{Kind: d.Kind, Data: data})
}
