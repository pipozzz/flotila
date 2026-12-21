package server

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func dataURL(ctype string, b []byte) string {
	return "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(b)
}

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func TestValidBranding(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><defs><linearGradient id="g"/></defs><rect fill="url(#g)" width="10" height="10"/><use href="#g"/></svg>`)
	b := &store.StatusBranding{Accent: "#1A2B3C", Footer: "  Acme Inc.  ",
		Logo:    &store.BrandImage{Data: dataURL("image/png", pngBytes)},
		Favicon: &store.BrandImage{Data: dataURL("image/svg+xml", svg)},
		Links:   []store.BrandLink{{Label: "Website", URL: "https://acme.example"}, {Label: "Support", URL: "mailto:help@acme.example"}}}
	up, keep, err := validBranding(b)
	if err != nil {
		t.Fatal(err)
	}
	if b.Accent != "#1a2b3c" || b.Theme != "auto" || b.Footer != "Acme Inc." || len(keep) != 0 {
		t.Fatalf("normalized: %+v", b)
	}
	if up["logo"].Type != "image/png" || b.Logo.Hash != up["logo"].Hash || b.Logo.Data != "" || b.Logo.Size != len(pngBytes) || up["favicon"].Type != "image/svg+xml" {
		t.Fatalf("uploads: %+v %+v", up, b.Logo)
	}
	// Kept by hash, or a URL.
	if _, keep, err := validBranding(&store.StatusBranding{Logo: &store.BrandImage{Hash: "abc"}, Favicon: &store.BrandImage{URL: "https://cdn.example/f.png"}}); err != nil || keep["logo"] != "abc" {
		t.Fatalf("keep: %v %v", keep, err)
	}
	long := strings.Repeat("x", brandFooterMax+1)
	bad := map[string]*store.StatusBranding{
		"accent":       {Accent: "red"},
		"accent short": {Accent: "#fff"},
		"theme":        {Theme: "neon"},
		"footer":       {Footer: long},
		"links":        {Links: make([]store.BrandLink, 6)},
		"label":        {Links: []store.BrandLink{{Label: strings.Repeat("l", 41), URL: "https://a.example"}}},
		"http link":    {Links: []store.BrandLink{{Label: "a", URL: "http://a.example"}}},
		"js link":      {Links: []store.BrandLink{{Label: "a", URL: "javascript:alert(1)"}}},
		"logo http":    {Logo: &store.BrandImage{URL: "http://a.example/l.png"}},
		"both":         {Logo: &store.BrandImage{URL: "https://a.example/l.png", Data: dataURL("image/png", pngBytes)}},
		"gif":          {Logo: &store.BrandImage{Data: dataURL("image/gif", []byte("GIF89a"))}},
		"type lies":    {Logo: &store.BrandImage{Data: dataURL("image/png", []byte("\xff\xd8\xff\xe0"))}},
		"html as svg":  {Logo: &store.BrandImage{Data: dataURL("image/svg+xml", []byte("<html><body>hi</body></html>"))}},
		"too big":      {Logo: &store.BrandImage{Data: dataURL("image/png", append(pngBytes, make([]byte, brandImageMax)...))}},
		"not data url": {Logo: &store.BrandImage{Data: base64.StdEncoding.EncodeToString(pngBytes)}},
	}
	for _, s := range []string{
		`<svg><script>alert(1)</script></svg>`,
		`<svg onload="alert(1)"></svg>`,
		`<svg><a href="javascript:alert(1)"><rect/></a></svg>`,
		`<svg><image href="https://evil.example/x.png"/></svg>`,
		`<svg><style>@import url(https://evil.example/x.css)</style></svg>`,
		`<svg><rect style="fill:url(https://evil.example/x)"/></svg>`,
		`<svg><foreignObject><div/></foreignObject></svg>`,
	} {
		bad[s] = &store.StatusBranding{Logo: &store.BrandImage{Data: dataURL("image/svg+xml", []byte(s))}}
	}
	for name, b := range bad {
		if _, _, err := validBranding(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBrandedStatusPage(t *testing.T) {
	b := &store.StatusBranding{Accent: "#ff0066", Theme: "dark", Footer: "Acme <Inc>",
		Logo:    &store.BrandImage{Type: "image/png", Hash: "0123abcd"},
		Favicon: &store.BrandImage{URL: "https://cdn.example/fav.png"},
		Links:   []store.BrandLink{{Label: "Support <24/7>", URL: "mailto:help@acme.example"}}}
	v := &publicStatus{Title: "Acme", Status: "operational", Updated: time.Now(), Branding: b, Subscribe: true}
	for _, base := range []string{"/status/acme", ""} {
		bv := brandingFor(b, base)
		var out strings.Builder
		if err := statusTmpl.Execute(&out, statusPageData{publicStatus: v, Action: base + "/subscribe", Branding: bv, Base: base}); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`data-theme="dark"`, `--accent:#ff0066`, `<img class="logo" src="` + base + `/logo?v=0123abcd" alt="Acme">`,
			`<link rel="icon" href="https://cdn.example/fav.png">`, `href="mailto:help@acme.example"`, "Support &lt;24/7&gt;", "<p>Acme &lt;Inc&gt;</p>"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%q: page lacks %q", base, want)
			}
		}
		csp := statusCSP(bv)
		if !strings.Contains(csp, "img-src 'self' data: https://cdn.example;") || strings.Contains(csp, "script-src") || !strings.HasPrefix(csp, "default-src 'none'") {
			t.Errorf("csp: %s", csp)
		}
	}
	// Without branding: the default look and the plain policy.
	bv := brandingFor(nil, "")
	if bv.Theme != "auto" || bv.Accent != "#0969da" || bv.Logo != "" || statusCSP(bv) != "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'" {
		t.Fatalf("default: %+v %s", bv, statusCSP(bv))
	}
}
