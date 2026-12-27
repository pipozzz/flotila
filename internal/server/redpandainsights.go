package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Redpanda insights: the broker (version, disk), the topics with their
// partitions, messages and retention, and the consumer groups with their
// lag per topic. Read by rpk through exec in the broker's task against its
// loopback listeners; rpk takes the superuser's credentials from its
// environment (RPK_USER, RPK_PASS), derived from the task's own
// RP_BOOTSTRAP_USER, so the password is on no command line.

const (
	redpandaInsightsSep = "@@flotila-insights@@"
	redpandaMaxTopics   = 500
	redpandaMaxGroups   = 500
)

// redpandaInsightsScript prints the brokers, the topics and the groups as
// rpk's JSON, and the data directory's size in KiB, separated by
// redpandaInsightsSep.
func redpandaInsightsScript() string {
	return `set -e
RPK_PASS="${RP_BOOTSTRAP_USER#*:}"
export RPK_USER=` + app.DBUser + ` RPK_PASS RPK_SASL_MECHANISM=` + app.RedpandaMechanism + ` RPK_BROKERS=127.0.0.1:` + strconv.Itoa(app.RedpandaLocalPort) + ` RPK_ADMIN_HOSTS=127.0.0.1:` + strconv.Itoa(app.RedpandaAdminPort) + `
rpk redpanda admin brokers list --format json 2>/dev/null || echo '[]'
echo; echo ` + redpandaInsightsSep + `
rpk topic describe -r '.*' --format json
echo; echo ` + redpandaInsightsSep + `
rpk group describe -r '.*' --format json
echo; echo ` + redpandaInsightsSep + `
du -sk ` + app.Kinds["redpanda"].DataDir + ` 2>/dev/null | cut -f1 || true`
}

// redpandaInsightsView is GET /api/addons/{name}/insights for redpanda.
type redpandaInsightsView struct {
	Kind string               `json:"kind"` // redpanda
	Data redpandaInsightsData `json:"data"`
}

type redpandaInsightsData struct {
	Version   string `json:"version,omitempty"`
	Alive     *bool  `json:"alive,omitempty"`
	DiskFree  int64  `json:"disk_free,omitempty"`
	DiskTotal int64  `json:"disk_total,omitempty"`
	DataBytes int64  `json:"data_bytes,omitempty"`
	// Topics: most messages first; internal topics left out.
	Topics     []redpandaTopic `json:"topics"`
	TopicCount int             `json:"topic_count"`
	Partitions int             `json:"partitions"`
	Messages   int64           `json:"messages"`
	Groups     []redpandaGroup `json:"groups"` // most lag first
	GroupCount int             `json:"group_count"`
	TotalLag   int64           `json:"total_lag"`
	// Truncated: more topics or groups than were listed.
	Truncated bool `json:"truncated,omitempty"`
}

type redpandaTopic struct {
	Name       string `json:"name"`
	Partitions int    `json:"partitions"`
	Replicas   int    `json:"replicas"`
	// Messages: offsets between each partition's start and high
	// watermark (compacted topics hold fewer).
	Messages       int64  `json:"messages"`
	CleanupPolicy  string `json:"cleanup_policy,omitempty"`
	RetentionMS    *int64 `json:"retention_ms,omitempty"` // -1: forever
	RetentionBytes *int64 `json:"retention_bytes,omitempty"`
	Error          string `json:"error,omitempty"`
}

type redpandaGroup struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Members int    `json:"members"`
	Lag     int64  `json:"lag"`
	// Topics: the lag per topic the group has committed offsets for.
	Topics []redpandaGroupTopic `json:"topics"`
}

type redpandaGroupTopic struct {
	Topic      string `json:"topic"`
	Partitions int    `json:"partitions"`
	Lag        int64  `json:"lag"`
}

// redpandaInternalTopic: Redpanda's and Kafka's own topics.
func redpandaInternalTopic(name string, internal bool) bool {
	return internal || strings.HasPrefix(name, "__") || name == "_schemas" || strings.HasPrefix(name, "_redpanda")
}

// rpkJSON reads one section of rpk's output: JSON, or a message such as
// "did not match any groups, exiting." (nothing to list).
func rpkJSON(section string, v any) error {
	section = strings.TrimSpace(section)
	if section == "" || section == "null" || (!strings.HasPrefix(section, "[") && !strings.HasPrefix(section, "{")) {
		return nil
	}
	return json.Unmarshal([]byte(section), v)
}

// parseRedpandaInsights reads the script's sections.
func parseRedpandaInsights(out string) (redpandaInsightsData, error) {
	d := redpandaInsightsData{Topics: []redpandaTopic{}, Groups: []redpandaGroup{}}
	parts := strings.Split(out, redpandaInsightsSep)
	if len(parts) != 4 {
		return d, fmt.Errorf("unexpected answer from rpk: %.200s", out)
	}

	type broker struct {
		Version   string `json:"version"`
		IsAlive   *bool  `json:"is_alive"`
		DiskSpace []struct {
			Free  int64 `json:"free"`
			Total int64 `json:"total"`
		} `json:"disk_space"`
	}
	// rpk prints a list of brokers, or (newer) the cluster's metadata
	// with them.
	var brokers []broker
	if b := strings.TrimSpace(parts[0]); strings.HasPrefix(b, "{") {
		var meta struct {
			Brokers []broker `json:"brokers"`
		}
		if err := json.Unmarshal([]byte(b), &meta); err != nil {
			return d, fmt.Errorf("brokers: %w", err)
		}
		brokers = meta.Brokers
	} else if err := rpkJSON(b, &brokers); err != nil {
		return d, fmt.Errorf("brokers: %w", err)
	}
	if len(brokers) > 0 {
		b := brokers[0]
		d.Version, d.Alive = b.Version, b.IsAlive
		if len(b.DiskSpace) > 0 {
			d.DiskFree, d.DiskTotal = b.DiskSpace[0].Free, b.DiskSpace[0].Total
		}
	}

	var topics []struct {
		Summary struct {
			Name       string `json:"name"`
			Internal   bool   `json:"internal"`
			Partitions int    `json:"partitions"`
			Replicas   int    `json:"replicas"`
			Error      string `json:"error"`
		} `json:"summary"`
		Configs []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"configs"`
		Partitions []struct {
			Start int64 `json:"log_start_offset"`
			High  int64 `json:"high_watermark"`
		} `json:"partitions"`
	}
	if err := rpkJSON(parts[1], &topics); err != nil {
		return d, fmt.Errorf("topics: %w", err)
	}
	for _, t := range topics {
		if t.Summary.Name == "" || redpandaInternalTopic(t.Summary.Name, t.Summary.Internal) {
			continue
		}
		rt := redpandaTopic{Name: t.Summary.Name, Partitions: t.Summary.Partitions, Replicas: t.Summary.Replicas, Error: t.Summary.Error}
		for _, p := range t.Partitions {
			if p.High > p.Start && p.Start >= 0 {
				rt.Messages += p.High - p.Start
			}
		}
		for _, c := range t.Configs {
			switch c.Key {
			case "cleanup.policy":
				rt.CleanupPolicy = c.Value
			case "retention.ms":
				if n, err := strconv.ParseInt(c.Value, 10, 64); err == nil {
					rt.RetentionMS = &n
				}
			case "retention.bytes":
				if n, err := strconv.ParseInt(c.Value, 10, 64); err == nil {
					rt.RetentionBytes = &n
				}
			}
		}
		d.Partitions += rt.Partitions
		d.Messages += rt.Messages
		d.Topics = append(d.Topics, rt)
	}
	d.TopicCount = len(d.Topics)
	slices.SortStableFunc(d.Topics, func(a, b redpandaTopic) int {
		if a.Messages != b.Messages {
			return cmpDesc(a.Messages, b.Messages)
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(d.Topics) > redpandaMaxTopics {
		d.Topics, d.Truncated = d.Topics[:redpandaMaxTopics], true
	}

	var groups []struct {
		Name       string `json:"group_name"`
		State      string `json:"state"`
		Members    int    `json:"members"`
		TotalLag   int64  `json:"total_lag"`
		Partitions []struct {
			Topic string `json:"topic"`
			Lag   int64  `json:"lag"`
		} `json:"partitions"`
	}
	if err := rpkJSON(parts[2], &groups); err != nil {
		return d, fmt.Errorf("groups: %w", err)
	}
	for _, g := range groups {
		rg := redpandaGroup{Name: g.Name, State: g.State, Members: g.Members, Topics: []redpandaGroupTopic{}}
		idx := map[string]int{}
		for _, p := range g.Partitions {
			if p.Topic == "" {
				continue
			}
			i, ok := idx[p.Topic]
			if !ok {
				i = len(rg.Topics)
				idx[p.Topic] = i
				rg.Topics = append(rg.Topics, redpandaGroupTopic{Topic: p.Topic})
			}
			rg.Topics[i].Partitions++
			if p.Lag > 0 {
				rg.Topics[i].Lag += p.Lag
				rg.Lag += p.Lag
			}
		}
		if rg.Lag == 0 && g.TotalLag > 0 {
			rg.Lag = g.TotalLag
		}
		slices.SortStableFunc(rg.Topics, func(a, b redpandaGroupTopic) int { return strings.Compare(a.Topic, b.Topic) })
		d.TotalLag += rg.Lag
		d.Groups = append(d.Groups, rg)
	}
	d.GroupCount = len(d.Groups)
	slices.SortStableFunc(d.Groups, func(a, b redpandaGroup) int {
		if a.Lag != b.Lag {
			return cmpDesc(a.Lag, b.Lag)
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(d.Groups) > redpandaMaxGroups {
		d.Groups, d.Truncated = d.Groups[:redpandaMaxGroups], true
	}

	if kb, err := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64); err == nil && kb > 0 {
		d.DataBytes = kb << 10
	}
	return d, nil
}

func cmpDesc(a, b int64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

func (s *Server) getRedpandaInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	out, err := s.execOutFor(r.Context(), al, d.Kind, []string{"sh", "-c", redpandaInsightsScript()}, 30*time.Second)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	data, err := parseRedpandaInsights(out)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, redpandaInsightsView{Kind: d.Kind, Data: data})
}
