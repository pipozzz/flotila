package server

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
)

// Redis key browser (on the Insights tab, next to the biggest-keys scan):
// keys by a SCAN pattern a page at a time, one key's value as a preview,
// and for the project's admin a TTL, persist or delete. Everything runs
// as a Lua script through redis-cli in the database's task, like the
// other redis insights. Key names are binary-safe in redis and the exec
// API carries the command as JSON strings, so keys and patterns travel
// hex-encoded in both directions and the script decodes them: no byte of
// a key is ever part of a command line or lost to UTF-8.

const (
	redisBrowseBudget  = 2 * time.Second // a page stops after this
	redisBrowseDefault = 100             // keys per page
	redisBrowseMax     = 500
	redisKeyMax        = 16 << 10 // bytes of a key name
	redisPatternMax    = 1 << 10
	redisPreviewItems  = 50   // items of a collection in a preview
	redisPreviewBytes  = 1024 // of each string in a preview
	redisTTLMax        = 10 * 365 * 86400
)

// redisLuaHex are the helpers every key script starts with.
const redisLuaHex = `local function hex(s) return (string.gsub(s, '.', function(c) return string.format('%02x', string.byte(c)) end)) end
local function unhex(h) return (string.gsub(h, '..', function(x) return string.char(tonumber(x, 16)) end)) end
`

// redisBrowseScript scans from cursor ARGV[1] for keys matching the
// hex-encoded pattern ARGV[2] until it has ARGV[3] of them (a SCAN step
// may add up to about 100 more), the cursor is back at 0 or it made 100
// steps. It answers [cursor, [[hex key, type, pttl, bytes], ...]].
const redisBrowseScript = redisLuaHex + `local cur, pat, want = ARGV[1], unhex(ARGV[2]), tonumber(ARGV[3])
local keys, rounds = {}, 0
repeat
  local r = redis.call('SCAN', cur, 'MATCH', pat, 'COUNT', 100)
  cur = r[1]
  for _, k in ipairs(r[2]) do
    local t = redis.call('TYPE', k)['ok']
    if t ~= 'none' then
      keys[#keys + 1] = {hex(k), t, redis.call('PTTL', k), redis.call('MEMORY', 'USAGE', k) or 0}
    end
  end
  rounds = rounds + 1
until cur == '0' or #keys >= want or rounds >= 100
return cjson.encode({cur, keys})`

// redisKeyScript previews the hex-encoded key ARGV[1]: the first ARGV[2]
// items of a collection, each string cut at ARGV[3] bytes (strings as
// [hex, full length]). It answers [type, pttl, bytes, length, items] or
// ["none"]. Items: string [blob], list and set [blob, ...], hash
// [[field, value], ...], zset [[member, score], ...], stream [[id,
// [[field, value], ...]], ...]; other types (modules) none.
const redisKeyScript = redisLuaHex + `local k, n, max = unhex(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local t = redis.call('TYPE', k)['ok']
if t == 'none' then return cjson.encode({t}) end
local function b(s) return {hex(string.sub(s, 1, max)), #s} end
local len, items = -1, {}
if t == 'string' then
  len = redis.call('STRLEN', k)
  items[1] = {hex(redis.call('GETRANGE', k, 0, max - 1)), len}
elseif t == 'list' then
  len = redis.call('LLEN', k)
  for _, v in ipairs(redis.call('LRANGE', k, 0, n - 1)) do items[#items + 1] = b(v) end
elseif t == 'set' or t == 'hash' then
  local set = t == 'set'
  len = redis.call(set and 'SCARD' or 'HLEN', k)
  local cur, rounds = '0', 0
  repeat
    local r = redis.call(set and 'SSCAN' or 'HSCAN', k, cur, 'COUNT', n)
    cur = r[1]
    local step = set and 1 or 2
    for i = 1, #r[2], step do
      if #items < n then
        if set then items[#items + 1] = b(r[2][i]) else items[#items + 1] = {b(r[2][i]), b(r[2][i + 1])} end
      end
    end
    rounds = rounds + 1
  until cur == '0' or #items >= n or rounds >= 10
elseif t == 'zset' then
  len = redis.call('ZCARD', k)
  local r = redis.call('ZRANGE', k, 0, n - 1, 'WITHSCORES')
  for i = 1, #r, 2 do items[#items + 1] = {b(r[i]), r[i + 1]} end
elseif t == 'stream' then
  len = redis.call('XLEN', k)
  for _, e in ipairs(redis.call('XRANGE', k, '-', '+', 'COUNT', n)) do
    local f = {}
    for i = 1, #e[2], 2 do f[#f + 1] = {b(e[2][i]), b(e[2][i + 1])} end
    items[#items + 1] = {e[1], f}
  end
end
return cjson.encode({t, redis.call('PTTL', k), redis.call('MEMORY', 'USAGE', k) or 0, len, items})`

// redisKeyWriteScript changes the hex-encoded key ARGV[1]: ARGV[2]
// expire (ARGV[3] seconds), persist or delete (UNLINK). -2: no such key;
// otherwise the command's answer.
const redisKeyWriteScript = redisLuaHex + `local k, op = unhex(ARGV[1]), ARGV[2]
if redis.call('EXISTS', k) == 0 then return -2 end
if op == 'expire' then return redis.call('EXPIRE', k, tonumber(ARGV[3])) end
if op == 'persist' then return redis.call('PERSIST', k) end
return redis.call('UNLINK', k)`

// redisBlob is a key name or a value as shown: the text when the bytes
// are UTF-8, otherwise Go-style escapes with binary set.
type redisBlob struct {
	Text      string `json:"text"`
	Binary    bool   `json:"binary,omitempty"`
	Size      int64  `json:"size"`                // bytes of the whole string
	Truncated bool   `json:"truncated,omitempty"` // text is the first part
}

func redisShow(b []byte) (string, bool) {
	if utf8.Valid(b) {
		return string(b), false
	}
	q := strconv.Quote(string(b))
	return q[1 : len(q)-1], true
}

// redisBrowseKey is one key of a browse page.
type redisBrowseKey struct {
	Key    string `json:"key"`     // the name as text (escaped when binary)
	KeyHex string `json:"key_hex"` // the exact bytes, for the key routes
	Binary bool   `json:"binary,omitempty"`
	Type   string `json:"type"`
	TTLMS  int64  `json:"ttl_ms"` // -1: no expiry
	Bytes  int64  `json:"bytes"`  // MEMORY USAGE (sampled for collections)
}

// redisBrowseView is GET /api/addons/{name}/insights/keys/browse.
type redisBrowseView struct {
	DB      int              `json:"db"`
	Pattern string           `json:"pattern"`
	Cursor  string           `json:"cursor"` // the next page's; "0": the end
	Keys    []redisBrowseKey `json:"keys"`
	MS      int64            `json:"ms"`
}

// redisKeyItem is one item of a collection's preview.
type redisKeyItem struct {
	Field  *redisBlob     `json:"field,omitempty"` // hash
	Score  string         `json:"score,omitempty"` // zset
	ID     string         `json:"id,omitempty"`    // stream entry
	Value  *redisBlob     `json:"value,omitempty"` // list, set, hash, zset member
	Fields []redisKeyItem `json:"fields,omitempty"`
}

// redisKeyView is GET /api/addons/{name}/insights/key.
type redisKeyView struct {
	DB     int            `json:"db"`
	Key    string         `json:"key"`
	KeyHex string         `json:"key_hex"`
	Binary bool           `json:"binary,omitempty"`
	Type   string         `json:"type"`
	TTLMS  int64          `json:"ttl_ms"`
	Bytes  int64          `json:"bytes"`
	Length int64          `json:"length"`          // string: bytes; collections: items; -1: unknown (a module's type)
	Value  *redisBlob     `json:"value,omitempty"` // string
	Items  []redisKeyItem `json:"items"`           // collections: the first ones
	More   bool           `json:"more"`            // more items than shown
}

var redisCursorRe = regexp.MustCompile(`^[0-9]{1,20}$`)

// redisDBParam reads ?db= (0-255).
func redisDBParam(q string) (int, error) {
	if q == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(q)
	if err != nil || n < 0 || n > 255 {
		return 0, errors.New("db: a database number (0-255)")
	}
	return n, nil
}

// redisKeyParam reads a key given as key_hex (exact bytes) or key (text).
func redisKeyParam(key, keyHex string) ([]byte, error) {
	var b []byte
	if keyHex != "" {
		var err error
		if b, err = hex.DecodeString(keyHex); err != nil {
			return nil, errors.New("key_hex: hex-encoded bytes")
		}
	} else {
		b = []byte(key)
	}
	if len(b) == 0 || len(b) > redisKeyMax {
		return nil, fmt.Errorf("key: 1-%d bytes (key or key_hex)", redisKeyMax)
	}
	return b, nil
}

// redisKeysDB is insightsDB for the key routes: a running redis database.
func (s *Server) redisKeysDB(w http.ResponseWriter, r *http.Request) (*app.Database, func(...string) (string, error)) {
	d, al := s.insightsDB(w, r)
	if d == nil {
		return nil, nil
	}
	if !app.RedisLike(d.Kind) {
		httpErr(w, 422, errors.New("the key browser is for redis and valkey databases"))
		return nil, nil
	}
	return d, func(args ...string) (string, error) {
		return s.redisCLI(r.Context(), d, al, 10*time.Second, args...)
	}
}

// redisEval runs a script in database number db with redis-cli --raw.
func redisEval(cli func(...string) (string, error), db int, script string, args ...string) (string, error) {
	return cli(append([]string{"redis-cli", "--no-auth-warning", "-n", strconv.Itoa(db), "--raw", "EVAL", script, "0"}, args...)...)
}

func (s *Server) redisBrowseKeys(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	db, err := redisDBParam(q.Get("db"))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	pattern := q.Get("pattern")
	if pattern == "" {
		pattern = "*"
	}
	if len(pattern) > redisPatternMax {
		httpErr(w, 400, fmt.Errorf("pattern: at most %d bytes", redisPatternMax))
		return
	}
	cursor := q.Get("cursor")
	if cursor == "" {
		cursor = "0"
	}
	if !redisCursorRe.MatchString(cursor) {
		httpErr(w, 400, errors.New("cursor: the number a page returned"))
		return
	}
	count := redisBrowseDefault
	if c := q.Get("count"); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 1 || n > redisBrowseMax {
			httpErr(w, 400, fmt.Errorf("count: 1-%d", redisBrowseMax))
			return
		}
		count = n
	}
	d, cli := s.redisKeysDB(w, r)
	if d == nil {
		return
	}
	start := time.Now()
	v := redisBrowseView{DB: db, Pattern: pattern, Keys: []redisBrowseKey{}}
	seen := map[string]bool{}
	for {
		out, err := redisEval(cli, db, redisBrowseScript, cursor, hex.EncodeToString([]byte(pattern)), strconv.Itoa(count-len(v.Keys)))
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		next, keys, err := parseRedisBrowse(out)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		for _, k := range keys { // SCAN may return a key twice
			if !seen[k.KeyHex] {
				seen[k.KeyHex] = true
				v.Keys = append(v.Keys, k)
			}
		}
		cursor = next
		if cursor == "0" || len(v.Keys) >= count || time.Since(start) >= redisBrowseBudget {
			break
		}
	}
	v.Cursor = cursor
	v.MS = time.Since(start).Milliseconds()
	writeJSON(w, v)
}

// jsonInt reads a cjson number (which may be printed as 1e+15).
func jsonInt(raw json.RawMessage) int64 {
	var f float64
	json.Unmarshal(raw, &f)
	return int64(f)
}

// parseRedisBrowse reads redisBrowseScript's answer.
func parseRedisBrowse(out string) (string, []redisBrowseKey, error) {
	var raw []json.RawMessage
	var cursor string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &raw); err != nil || len(raw) < 2 || json.Unmarshal(raw[0], &cursor) != nil || !redisCursorRe.MatchString(cursor) {
		return "", nil, fmt.Errorf("unexpected answer from the key scan: %.300s", strings.TrimSpace(out))
	}
	var keys []redisBrowseKey
	var list [][]json.RawMessage // cjson encodes an empty table as {}: no keys
	if json.Unmarshal(raw[1], &list) == nil {
		for _, e := range list {
			if len(e) < 4 {
				continue
			}
			var h string
			json.Unmarshal(e[0], &h)
			b, err := hex.DecodeString(h)
			if err != nil {
				continue
			}
			k := redisBrowseKey{KeyHex: h, TTLMS: jsonInt(e[2]), Bytes: jsonInt(e[3])}
			k.Key, k.Binary = redisShow(b)
			json.Unmarshal(e[1], &k.Type)
			keys = append(keys, k)
		}
	}
	return cursor, keys, nil
}

func (s *Server) redisGetKey(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	db, err := redisDBParam(q.Get("db"))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	key, err := redisKeyParam(q.Get("key"), q.Get("key_hex"))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	d, cli := s.redisKeysDB(w, r)
	if d == nil {
		return
	}
	out, err := redisEval(cli, db, redisKeyScript, hex.EncodeToString(key), strconv.Itoa(redisPreviewItems), strconv.Itoa(redisPreviewBytes))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v, err := parseRedisKey(out)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if v == nil {
		httpErr(w, 404, fmt.Errorf("no key %q in db %d", redisShowKey(key), db))
		return
	}
	v.DB, v.KeyHex = db, hex.EncodeToString(key)
	v.Key, v.Binary = redisShow(key)
	writeJSON(w, v)
}

func redisShowKey(b []byte) string {
	s, _ := redisShow(b)
	return truncate(s, 200)
}

// parseRedisBlob reads [hex, full length].
func parseRedisBlob(raw json.RawMessage) *redisBlob {
	var e []json.RawMessage
	if json.Unmarshal(raw, &e) != nil || len(e) < 2 {
		return nil
	}
	var h string
	json.Unmarshal(e[0], &h)
	b, err := hex.DecodeString(h)
	if err != nil {
		return nil
	}
	v := &redisBlob{Size: jsonInt(e[1])}
	v.Text, v.Binary = redisShow(b)
	v.Truncated = int64(len(b)) < v.Size
	return v
}

// parseRedisKey reads redisKeyScript's answer; nil: no such key.
func parseRedisKey(out string) (*redisKeyView, error) {
	var raw []json.RawMessage
	bad := fmt.Errorf("unexpected answer from the key preview: %.300s", strings.TrimSpace(out))
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &raw); err != nil || len(raw) == 0 {
		return nil, bad
	}
	v := &redisKeyView{Items: []redisKeyItem{}}
	if json.Unmarshal(raw[0], &v.Type) != nil {
		return nil, bad
	}
	if v.Type == "none" {
		return nil, nil
	}
	if len(raw) < 5 {
		return nil, bad
	}
	v.TTLMS, v.Bytes, v.Length = jsonInt(raw[1]), jsonInt(raw[2]), jsonInt(raw[3])
	var items []json.RawMessage // {} when empty
	json.Unmarshal(raw[4], &items)
	seen := map[string]bool{}
	pair := func(e json.RawMessage) (json.RawMessage, json.RawMessage, bool) {
		var p []json.RawMessage
		if json.Unmarshal(e, &p) != nil || len(p) < 2 {
			return nil, nil, false
		}
		return p[0], p[1], true
	}
	for _, e := range items {
		switch v.Type {
		case "string":
			v.Value = parseRedisBlob(e)
		case "list", "set":
			if b := parseRedisBlob(e); b != nil {
				if v.Type == "set" && seen[string(e)] { // SSCAN may return a member twice
					continue
				}
				seen[string(e)] = true
				v.Items = append(v.Items, redisKeyItem{Value: b})
			}
		case "hash":
			if f, val, ok := pair(e); ok {
				fb, vb := parseRedisBlob(f), parseRedisBlob(val)
				if fb == nil || vb == nil || seen[string(f)] {
					continue
				}
				seen[string(f)] = true
				v.Items = append(v.Items, redisKeyItem{Field: fb, Value: vb})
			}
		case "zset":
			if m, sc, ok := pair(e); ok {
				it := redisKeyItem{Value: parseRedisBlob(m)}
				json.Unmarshal(sc, &it.Score)
				if it.Value != nil {
					v.Items = append(v.Items, it)
				}
			}
		case "stream":
			if id, fs, ok := pair(e); ok {
				it := redisKeyItem{Fields: []redisKeyItem{}}
				json.Unmarshal(id, &it.ID)
				var list []json.RawMessage
				json.Unmarshal(fs, &list)
				for _, f := range list {
					if name, val, ok := pair(f); ok {
						if fb, vb := parseRedisBlob(name), parseRedisBlob(val); fb != nil && vb != nil {
							it.Fields = append(it.Fields, redisKeyItem{Field: fb, Value: vb})
						}
					}
				}
				v.Items = append(v.Items, it)
			}
		}
	}
	if v.Type != "string" {
		v.More = v.Length > int64(len(v.Items))
	}
	return v, nil
}

// redisKeyWrite is POST /api/addons/{name}/insights/key.
type redisKeyWrite struct {
	DB     int    `json:"db"`
	Key    string `json:"key"`
	KeyHex string `json:"key_hex"`
	Action string `json:"action"` // expire, persist, delete
	TTLS   int64  `json:"ttl_s"`  // expire
}

func (s *Server) redisWriteKey(w http.ResponseWriter, r *http.Request) {
	var req redisKeyWrite
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	if req.DB < 0 || req.DB > 255 {
		httpErr(w, 422, errors.New("db: a database number (0-255)"))
		return
	}
	key, err := redisKeyParam(req.Key, req.KeyHex)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	switch req.Action {
	case "expire":
		if req.TTLS < 1 || req.TTLS > redisTTLMax {
			httpErr(w, 422, fmt.Errorf("ttl_s: 1-%d seconds", redisTTLMax))
			return
		}
	case "persist", "delete":
		req.TTLS = 0
	default:
		httpErr(w, 422, errors.New("action: expire, persist or delete"))
		return
	}
	d, cli := s.redisKeysDB(w, r)
	if d == nil {
		return
	}
	note := fmt.Sprintf("redis key %q in db %d: %s", redisShowKey(key), req.DB, req.Action)
	if req.Action == "expire" {
		note += fmt.Sprintf(" %ds", req.TTLS)
	}
	addAuditNote(r, note)
	out, err := redisEval(cli, req.DB, redisKeyWriteScript, hex.EncodeToString(key), req.Action, strconv.FormatInt(req.TTLS, 10))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		httpErr(w, 502, fmt.Errorf("unexpected answer from redis: %.300s", strings.TrimSpace(out)))
		return
	}
	if n == -2 {
		httpErr(w, 404, fmt.Errorf("no key %q in db %d", redisShowKey(key), req.DB))
		return
	}
	text, binary := redisShow(key)
	res := map[string]any{"db": req.DB, "key": text, "key_hex": hex.EncodeToString(key), "action": req.Action, "changed": n > 0}
	if binary {
		res["binary"] = true
	}
	if req.Action == "expire" {
		res["ttl_s"] = req.TTLS
	}
	writeJSON(w, res)
}
