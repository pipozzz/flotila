package server

import (
	"strings"
	"testing"
)

func TestParseRedisBrowse(t *testing.T) {
	// A binary key (0xff, NUL, newline) comes back as hex.
	cur, keys, err := parseRedisBrowse(`["1792",[["62696eff000a206b6579","hash",-1,100],["757365723a32","list",5000,1e+15],["757365723a32","list",5000,1e+15]]]` + "\n")
	if err != nil || cur != "1792" || len(keys) != 3 {
		t.Fatalf("%q %+v %v", cur, keys, err)
	}
	if k := keys[0]; k.Key != `bin\xff\x00\n key` || !k.Binary || k.KeyHex != "62696eff000a206b6579" || k.Type != "hash" || k.TTLMS != -1 || k.Bytes != 100 {
		t.Fatalf("binary key %+v", k)
	}
	if k := keys[1]; k.Key != "user:2" || k.Binary || k.TTLMS != 5000 || k.Bytes != 1e15 {
		t.Fatalf("key %+v", k)
	}
	if cur, keys, err := parseRedisBrowse(`["0",{}]`); err != nil || cur != "0" || len(keys) != 0 {
		t.Fatalf("empty: %q %v %v", cur, keys, err)
	}
	for _, bad := range []string{"ERR Error running script", `["x1",{}]`, `["0"]`} {
		if _, _, err := parseRedisBrowse(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestParseRedisKey(t *testing.T) {
	v, err := parseRedisKey(`["string",-1,100,2000,[["6162616261626162",2000]]]`)
	if err != nil || v.Type != "string" || v.Length != 2000 || v.Value == nil || v.Value.Text != "abababab" || !v.Value.Truncated || v.Value.Size != 2000 || v.More || len(v.Items) != 0 {
		t.Fatalf("string %+v %v", v, err)
	}
	v, _ = parseRedisKey(`["list",5000,100,3,[["61",1],["62fe",2]]]`)
	if v.TTLMS != 5000 || len(v.Items) != 2 || v.Items[1].Value.Text != `b\xfe` || !v.Items[1].Value.Binary || !v.More {
		t.Fatalf("list %+v", v)
	}
	v, _ = parseRedisKey(`["hash",-1,100,2,[[["66",1],["76",1]],[["6701",2],["77",1]],[["66",1],["76",1]]]]`)
	if len(v.Items) != 2 || v.Items[1].Field.Text != "g\x01" || v.Items[1].Value.Text != "w" || v.More {
		t.Fatalf("hash %+v", v)
	}
	v, _ = parseRedisKey(`["zset",-1,100,2,[[["6d31",2],"1.5"],[["6d32",2],"2"]]]`)
	if len(v.Items) != 2 || v.Items[0].Value.Text != "m1" || v.Items[0].Score != "1.5" {
		t.Fatalf("zset %+v", v)
	}
	v, _ = parseRedisKey(`["set",-1,100,2,[["78",1],["78",1],["79",1]]]`)
	if len(v.Items) != 2 {
		t.Fatalf("set %+v", v)
	}
	v, _ = parseRedisKey(`["stream",-1,100,1,[["1-0",[[["66",1],["6531",2]],[["67",1],["78",1]]]]]]`)
	if len(v.Items) != 1 || v.Items[0].ID != "1-0" || len(v.Items[0].Fields) != 2 || v.Items[0].Fields[0].Field.Text != "f" || v.Items[0].Fields[0].Value.Text != "e1" {
		t.Fatalf("stream %+v", v)
	}
	v, _ = parseRedisKey(`["ReJSON-RL",-1,100,-1,{}]`)
	if v.Type != "ReJSON-RL" || len(v.Items) != 0 || v.More {
		t.Fatalf("module type %+v", v)
	}
	if v, err := parseRedisKey(`["none"]`); v != nil || err != nil {
		t.Fatalf("none: %v %v", v, err)
	}
	if _, err := parseRedisKey("ERR wrong"); err == nil {
		t.Fatal("error answer accepted")
	}
}

func TestRedisKeyParam(t *testing.T) {
	if b, err := redisKeyParam("ignored", "ff00"); err != nil || string(b) != "\xff\x00" {
		t.Fatalf("hex: %q %v", b, err)
	}
	if b, err := redisKeyParam("user:1", ""); err != nil || string(b) != "user:1" {
		t.Fatalf("text: %q %v", b, err)
	}
	for _, c := range [][2]string{{"", ""}, {"", "zz"}, {strings.Repeat("k", redisKeyMax+1), ""}} {
		if _, err := redisKeyParam(c[0], c[1]); err == nil {
			t.Fatalf("%.20q accepted", c)
		}
	}
	if _, err := redisDBParam("256"); err == nil {
		t.Fatal("db 256 accepted")
	}
	if s, bin := redisShow([]byte("čaj\n")); s != "čaj\n" || bin {
		t.Fatalf("utf-8 shown as %q %v", s, bin)
	}
}
