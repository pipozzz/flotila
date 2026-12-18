package render

import (
	"fmt"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// StaticCaddyImage serves static sites.
const StaticCaddyImage = "caddy:2.11-alpine"

// StaticDockerfile is the Dockerfile of a static site build: the build
// command (if any) in its image, then the files in Caddy with the site's
// Caddyfile. Heredocs keep everything in one file, so the build needs
// nothing besides the context.
func StaticDockerfile(s *app.StaticSite) string {
	var b strings.Builder
	dir := s.Dir
	if dir == "" {
		dir = "."
	}
	if s.Command != "" {
		fmt.Fprintf(&b, "FROM %s AS build\nWORKDIR /src\nCOPY . .\nRUN <<'FLOTILA'\nset -e\n%s\nFLOTILA\n", s.Image, s.Command)
	}
	fmt.Fprintf(&b, "FROM %s\n", StaticCaddyImage)
	if s.Command != "" {
		fmt.Fprintf(&b, "COPY --from=build /src/%s/ /srv/\n", dir)
	} else {
		fmt.Fprintf(&b, "COPY %s/ /srv/\n", dir)
	}
	fmt.Fprintf(&b, "COPY <<'FLOTILA' /etc/caddy/Caddyfile\n%sFLOTILA\n", StaticCaddyfile(s))
	return b.String()
}

// StaticCaddyfile serves /srv on $PORT: compressed, hashed assets cached
// for a year and everything else revalidated, the redirects, and the
// SPA fallback to /index.html or the site's /404.html.
func StaticCaddyfile(s *app.StaticSite) string {
	var b strings.Builder
	b.WriteString(`{
	admin off
	auto_https off
	persist_config off
}

:{$PORT:8080} {
	root * /srv
	encode zstd gzip
	@hashed path_regexp ` + "`[.-][A-Za-z0-9_-]{8,}\\.(js|mjs|css|map|woff2?|ttf|otf|png|jpe?g|gif|svg|webp|avif|ico|wasm)$`" + `
	header @hashed Cache-Control "public, max-age=31536000, immutable"
	@other not path_regexp ` + "`[.-][A-Za-z0-9_-]{8,}\\.(js|mjs|css|map|woff2?|ttf|otf|png|jpe?g|gif|svg|webp|avif|ico|wasm)$`" + `
	header @other Cache-Control "no-cache"
`)
	for _, r := range s.Redirects {
		fmt.Fprintf(&b, "\tredir %s %s %d\n", r.From, r.To, r.Code)
	}
	if s.SPA {
		b.WriteString("\ttry_files {path} {path}/ /index.html\n\tfile_server\n")
	} else {
		b.WriteString("\ttry_files {path} {path}/ {path}.html\n\tfile_server\n\thandle_errors 404 {\n\t\t@page file /404.html\n\t\trewrite @page /404.html\n\t\tfile_server\n\t}\n")
	}
	b.WriteString("}\n")
	return b.String()
}
