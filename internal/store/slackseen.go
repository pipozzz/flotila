package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/hashicorp/nomad/api"
)

// slackSeenPath keeps the Slack request signatures taken lately, so a
// request replayed to another replica within its timestamp's window is
// answered, not run (server/slack.go also remembers them per replica).
const slackSeenPath = "flotila/slack-seen"

// slackSeenMax bounds the list; button clicks are rare.
const slackSeenMax = 500

// MarkSlackSeen records key (hashed) as taken at now, dropping entries
// older than keep; false when it was taken already.
func (s *Store) MarkSlackSeen(key string, now time.Time, keep time.Duration) (bool, error) {
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:16])
	for i := 0; i < 5; i++ {
		v, _, err := s.c.Variables().Peek(slackSeenPath, nil)
		if err != nil {
			return true, err
		}
		seen := map[string]int64{}
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			_ = json.Unmarshal([]byte(v.Items["seen"]), &seen)
		}
		for k, t := range seen {
			if now.Sub(time.Unix(t, 0)) > keep {
				delete(seen, k)
			}
		}
		if _, ok := seen[h]; ok {
			return false, nil
		}
		if len(seen) >= slackSeenMax {
			var oldest string
			for k, t := range seen {
				if oldest == "" || t < seen[oldest] {
					oldest = k
				}
			}
			delete(seen, oldest)
		}
		seen[h] = now.Unix()
		b, _ := json.Marshal(seen)
		_, _, err = s.c.Variables().CheckedUpdate(&api.Variable{Path: slackSeenPath, Items: api.VariableItems{"seen": string(b)}, ModifyIndex: idx}, nil)
		if err == nil {
			return true, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return true, err
		}
	}
	return true, ErrChanged
}
