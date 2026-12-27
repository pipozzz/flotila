package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mcpServer(t *testing.T) (*Server, *[]string) {
	t.Helper()
	s := &Server{token: "root-token"}
	var seen []string
	fake := http.NewServeMux()
	fake.HandleFunc("GET /api/apps", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		writeJSON(w, []map[string]any{{"id": "shop--prod--web", "project": "shop", "environment": "prod"}, {"id": "blog--prod--ghost", "project": "blog", "environment": "prod"}})
	})
	fake.HandleFunc("PATCH /api/apps/{name}", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		httpErr(w, 403, errInScope)
	})
	fake.HandleFunc("GET /api/apps/{name}/logs", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Write([]byte(strings.Repeat("x", mcpMaxText+10)))
	})
	s.mux = fake
	return s, &seen
}

// get walks a decoded JSON value: get(v, "app", "services", 0, "count").
func get(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			a, _ := v.([]any)
			if k >= len(a) {
				return nil
			}
			v = a[k]
		}
	}
	return v
}

var errInScope = &json.UnsupportedValueError{Str: "not in your projects"}

func mcpPost(t *testing.T, s *Server, body string, hdr map[string]string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer root-token")
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	s.mcp(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Body.String()
}

func TestMCPProtocol(t *testing.T) {
	s, seen := mcpServer(t)

	if code, _, _ := mcpPost(t, s, `{}`, map[string]string{"Authorization": ""}); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _, _ := mcpPost(t, s, `{}`, map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("foreign origin: %d", code)
	}
	_, out, _ := mcpPost(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`, nil)
	if get(out, "result", "protocolVersion") != "2025-03-26" || get(out, "result", "serverInfo", "name") != "flotila" ||
		get(out, "result", "capabilities", "tools") == nil {
		t.Fatalf("initialize: %v", out)
	}
	_, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"1999-01-01"}}`, nil)
	if get(out, "result", "protocolVersion") != mcpVersions[0] || get(out, "id") != "a" {
		t.Fatalf("initialize, unknown version: %v", out)
	}
	if code, _, body := mcpPost(t, s, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); code != 202 || body != "" {
		t.Fatalf("notification: %d %q", code, body)
	}
	if _, out, _ = mcpPost(t, s, `{nope`, nil); get(out, "error", "code") != -32700.0 {
		t.Fatalf("parse error: %v", out)
	}
	if _, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`, nil); get(out, "error", "code") != -32601.0 {
		t.Fatalf("unknown method: %v", out)
	}
	if _, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope"}}`, nil); get(out, "error", "code") != -32602.0 {
		t.Fatalf("unknown tool: %v", out)
	}

	_, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`, nil)
	names := map[string]bool{}
	for _, tl := range get(out, "result", "tools").([]any) {
		names[get(tl, "name").(string)] = true
		if get(tl, "inputSchema", "type") != "object" {
			t.Fatalf("schema of %v", tl)
		}
	}
	for _, n := range []string{"list_apps", "deploy", "set_env", "list_events", "compare_environments", "promote", "clone_app", "pause_app", "resume_app", "bulk_apps", "addon_schema", "addon_explain", "addon_saved_query", "search", "inspect_image"} {
		if !names[n] {
			t.Fatalf("tools/list lacks %s: %v", n, names)
		}
	}

	// A call goes through the routes with the caller's token.
	_, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_apps","arguments":{"project":"shop"}}}`, nil)
	txt := get(out, "result", "content", 0, "text").(string)
	if get(out, "result", "isError") != false || !strings.Contains(txt, "shop--prod--web") || strings.Contains(txt, "blog") {
		t.Fatalf("list_apps: %v", out)
	}
	if (*seen)[0] != "GET /api/apps Bearer root-token" {
		t.Fatalf("request: %v", *seen)
	}
	// A refused write is a tool error, not a protocol error.
	_, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"deploy","arguments":{"app":"shop--prod--web","image":"x:1"}}}`, nil)
	if get(out, "result", "isError") != true || !strings.Contains(get(out, "result", "content", 0, "text").(string), "HTTP 403") {
		t.Fatalf("refused deploy: %v", out)
	}
	_, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_app","arguments":{}}}`, nil)
	if get(out, "result", "isError") != true {
		t.Fatalf("missing argument: %v", out)
	}
	// Long text is cut to its end.
	_, out, _ = mcpPost(t, s, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"app_logs","arguments":{"app":"shop--prod--web","instance":"abcdef12","bytes":99999999}}}`, nil)
	if txt := get(out, "result", "content", 0, "text").(string); !strings.HasPrefix(txt, "[…cut") || len(txt) > mcpMaxText+100 {
		t.Fatalf("logs: %d bytes", len(txt))
	}
	if last := (*seen)[len(*seen)-1]; !strings.Contains(last, "tail=65536") || !strings.Contains(last, "alloc=abcdef12") {
		t.Fatalf("logs request %q", last)
	}

	// A batch: answers for the requests only.
	_, _, body := mcpPost(t, s, `[{"jsonrpc":"2.0","id":8,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/x"},{"jsonrpc":"2.0","id":9,"method":"ping"}]`, nil)
	var batch []map[string]any
	if json.Unmarshal([]byte(body), &batch); len(batch) != 2 || batch[1]["id"] != 9.0 {
		t.Fatalf("batch: %s", body)
	}
}
