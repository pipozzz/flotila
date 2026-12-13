package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// The edge's page for hosts without an app (plain HTTP and wildcard sites):
// HTML in the edge job's variable (UNKNOWN_APP_PAGE), which the edge's
// Caddyfile template puts into a heredoc. Pages of a service (maintenance,
// 502/503/504) travel with its Consul registration instead (app/edge.go).

const (
	unknownPageItem   = "UNKNOWN_APP_PAGE"
	maxUnknownPage    = 32 << 10
	unknownPageMarker = "FLOTILA_PAGE"
)

// unsafePlaceholderRe: placeholders that would read the edge's environment
// or files ({$X} when the Caddyfile is parsed, {env.X} and {file.X} when a
// request is answered). Other placeholders ({http.request.host}) work.
var unsafePlaceholderRe = regexp.MustCompile(`\{(\$|env\.|file\.)`)

type edgePages struct {
	UnknownApp string `json:"unknown_app"`
}

func (s *Server) getEdgePages(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.EdgeVarItem(unknownPageItem)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, edgePages{UnknownApp: p})
}

func (s *Server) putEdgePages(w http.ResponseWriter, r *http.Request) {
	var p edgePages
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxUnknownPage)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	p.UnknownApp = strings.TrimSpace(strings.ReplaceAll(p.UnknownApp, "\r\n", "\n"))
	if err := checkUnknownPage(p.UnknownApp); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.SetEdgeVar(unknownPageItem, p.UnknownApp); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, p)
}

func checkUnknownPage(p string) error {
	switch {
	case len(p) > maxUnknownPage:
		return fmt.Errorf("unknown_app: too long (%d bytes, at most %d)", len(p), maxUnknownPage)
	case strings.Contains(p, unknownPageMarker):
		return fmt.Errorf("unknown_app: must not contain %s", unknownPageMarker)
	case unsafePlaceholderRe.MatchString(p):
		return fmt.Errorf("unknown_app: {$…}, {env.…} and {file.…} placeholders are not allowed")
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 && r != '\n' && r != '\t' }):
		return fmt.Errorf("unknown_app: control characters are not allowed")
	}
	return nil
}
