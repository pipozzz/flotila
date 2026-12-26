package store

// Share links: frozen, masked snapshots of a log search, a trace, a
// deploy diff or an error group behind a link /s/<token>.
//
//	flotila/shares/<sha256 of the token>        the record (item "share")
//	flotila/share-data/<sha256 of the token>/<n> the snapshot: gzip'd JSON,
//	                                            base64, in chunks (item "data")
//	flotila/shares-lease                        the purge loop's lease
//
// Keyed by the token's hash like badges and deploy hooks: a view finds the
// record with one read and the token itself is never stored. The snapshot
// is kept apart from the record so counting a view rewrites a small
// variable, and in chunks because a variable holds at most 64 KiB.

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	sharesPrefix    = "flotila/shares/"
	shareDataPrefix = "flotila/share-data/"
	// ShareChunk is the base64 text one data variable holds.
	ShareChunk = 48 << 10
	// ShareDataMax is the compressed snapshot's limit (base64 included).
	ShareDataMax = 512 << 10
	// SharesMax is how many live shares a project takes.
	SharesMax = 200
	// ShareProjectChunks caps the data variables of a project's live
	// shares (256 × 48 KiB = 12 MiB in Raft).
	ShareProjectChunks = 256
)

// ErrShareTooLarge: the snapshot does not fit even compressed.
var ErrShareTooLarge = errors.New("the snapshot is too large to share")

// Share kinds.
const (
	ShareLogs   = "logs"
	ShareTrace  = "trace"
	ShareDeploy = "deploy"
	ShareError  = "error"
)

// Share is one link's record; its token (in the URL) is shown once.
type Share struct {
	Hash        string    `json:"-"`
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Project     string    `json:"project"`
	App         string    `json:"app,omitempty"` // an app ID (deploy, error; logs of one app)
	Title       string    `json:"title"`
	MembersOnly bool      `json:"members_only"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
	By          string    `json:"by"`
	Views       int       `json:"views"`
	LastView    time.Time `json:"last_view,omitzero"`
	Size        int       `json:"size"`   // bytes of the snapshot (JSON, uncompressed)
	Chunks      int       `json:"chunks"` // data variables
}

// Expired: the link no longer opens.
func (s *Share) Expired(now time.Time) bool { return !now.Before(s.Expires) }

// Shares lists every share record, newest first.
func (s *Store) Shares() ([]*Share, error) {
	metas, _, err := s.c.Variables().PrefixList(sharesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Share{}
	for _, m := range metas {
		sh, err := s.share(m.Path[len(sharesPrefix):], Stale)
		if err != nil || sh == nil {
			continue
		}
		out = append(out, sh)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

func (s *Store) share(hash string, q *api.QueryOptions) (*Share, error) {
	v, _, err := s.c.Variables().Peek(sharesPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var sh Share
	if err := json.Unmarshal([]byte(v.Items["share"]), &sh); err != nil {
		return nil, err
	}
	sh.Hash = hash
	return &sh, nil
}

// ShareByToken finds the share of a token (nil: none), read from the
// leader so a revoked link stops at once.
func (s *Store) ShareByToken(token string) (*Share, error) {
	return s.share(HookHash(token), nil)
}

// EncodeShareData compresses a snapshot into its chunks.
func EncodeShareData(data []byte) ([]string, error) {
	var b bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	zw.Write(data)
	zw.Close()
	enc := base64.StdEncoding.EncodeToString(b.Bytes())
	if len(enc) > ShareDataMax {
		return nil, ErrShareTooLarge
	}
	var out []string
	for len(enc) > ShareChunk {
		out = append(out, enc[:ShareChunk])
		enc = enc[ShareChunk:]
	}
	return append(out, enc), nil
}

// DecodeShareData joins and uncompresses a snapshot's chunks.
func DecodeShareData(chunks []string) ([]byte, error) {
	var enc bytes.Buffer
	for _, c := range chunks {
		enc.WriteString(c)
	}
	raw, err := base64.StdEncoding.DecodeString(enc.String())
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	// The cap keeps a broken record from filling memory.
	return io.ReadAll(io.LimitReader(zr, 32<<20))
}

// PutShare stores a new share: the data first, then the record.
func (s *Store) PutShare(sh *Share, data []byte) error {
	chunks, err := EncodeShareData(data)
	if err != nil {
		return err
	}
	sh.Size, sh.Chunks = len(data), len(chunks)
	for i, c := range chunks {
		p := shareDataPrefix + sh.Hash + "/" + strconv.Itoa(i)
		if _, _, err := s.c.Variables().Create(&api.Variable{Path: p, Items: api.VariableItems{"data": c}}, nil); err != nil {
			s.deleteShareData(sh.Hash, i)
			return err
		}
	}
	j, _ := json.Marshal(sh)
	if _, _, err := s.c.Variables().CheckedCreate(&api.Variable{Path: sharesPrefix + sh.Hash, Items: api.VariableItems{"share": string(j)}}, nil); err != nil {
		s.deleteShareData(sh.Hash, len(chunks))
		return err
	}
	return nil
}

// ShareData reads a share's snapshot.
func (s *Store) ShareData(sh *Share) ([]byte, error) {
	chunks := make([]string, sh.Chunks)
	for i := range chunks {
		v, _, err := s.c.Variables().Peek(shareDataPrefix+sh.Hash+"/"+strconv.Itoa(i), Stale)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, fmt.Errorf("share %s: part %d of its snapshot is missing", sh.ID, i)
		}
		chunks[i] = v.Items["data"]
	}
	return DecodeShareData(chunks)
}

// CountShareView adds a view (check-and-set, a few tries; best effort).
func (s *Store) CountShareView(hash string, n int, now time.Time) {
	for range 3 {
		v, _, err := s.c.Variables().Peek(sharesPrefix+hash, nil)
		if err != nil || v == nil {
			return
		}
		var sh Share
		if json.Unmarshal([]byte(v.Items["share"]), &sh) != nil {
			return
		}
		sh.Views += n
		sh.LastView = now.UTC()
		j, _ := json.Marshal(sh)
		v.Items["share"] = string(j)
		if _, _, err := s.c.Variables().CheckedUpdate(v, nil); err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return
		}
	}
}

// DeleteShare removes a share: the record first (the link stops), then
// its data.
func (s *Store) DeleteShare(sh *Share) error {
	if _, err := s.c.Variables().Delete(sharesPrefix+sh.Hash, nil); err != nil {
		return err
	}
	s.deleteShareData(sh.Hash, sh.Chunks)
	return nil
}

func (s *Store) deleteShareData(hash string, n int) {
	for i := range n {
		s.c.Variables().Delete(shareDataPrefix+hash+"/"+strconv.Itoa(i), nil)
	}
}

// DeleteSharesOf removes the shares of a project (app "": all of them) or
// of one app. Best effort.
func (s *Store) DeleteSharesOf(project, app string) {
	shs, err := s.Shares()
	if err != nil {
		return
	}
	for _, sh := range shs {
		if sh.Project == project && (app == "" || sh.App == app) {
			s.DeleteShare(sh)
		}
	}
}

// DeleteOrphanShareData removes snapshot data without a record (a
// create that died half way; data younger than a minute may still get
// its record) and says how many variables went.
func (s *Store) DeleteOrphanShareData(now time.Time) int {
	metas, _, err := s.c.Variables().PrefixList(shareDataPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return 0
	}
	recs, _, err := s.c.Variables().PrefixList(sharesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return 0
	}
	have := map[string]bool{}
	for _, m := range recs {
		have[m.Path[len(sharesPrefix):]] = true
	}
	young := map[string]bool{}
	for _, m := range metas {
		h, _, _ := cutSlash(m.Path[len(shareDataPrefix):])
		if now.Sub(time.Unix(0, m.CreateTime)) < time.Minute {
			young[h] = true
		}
	}
	n := 0
	for _, m := range metas {
		h, _, _ := cutSlash(m.Path[len(shareDataPrefix):])
		if !have[h] && !young[h] {
			if _, err := s.c.Variables().Delete(m.Path, nil); err == nil {
				n++
			}
		}
	}
	return n
}

func cutSlash(s string) (string, string, bool) {
	for i := range len(s) {
		if s[i] == '/' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

// TakeSharesLease is the lease of the loop that purges expired shares.
func (s *Store) TakeSharesLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/shares-lease", owner, now, until)
}
