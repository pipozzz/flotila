//go:build network

package templates

// TestTemplateImages reaches the real registries (Docker Hub, GHCR, Quay,
// Codeberg…), so it runs only with the network build tag:
//
//	go test -tags network -run TestTemplateImages ./internal/templates/ -v

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
)

// templateImage is one image a built-in template deploys.
type templateImage struct {
	Template, Where, Image string
}

// templateImages lists every image the built-in templates deploy with
// their defaults: each "image" in the expanded apps (services, sidecars,
// cron entries…) and each database's image from the app package's
// defaults for its kind and version.
func templateImages(t *testing.T) []templateImage {
	var out []templateImage
	seen := map[string]bool{}
	for _, tp := range Builtin() {
		// The defaults and every option of a param with options.
		variants := []map[string]string{{"domain": "x.example.com"}}
		for _, p := range tp.Params {
			for _, o := range p.Options {
				if o != p.Default {
					variants = append(variants, map[string]string{"domain": "x.example.com", p.Name: o})
				}
			}
		}
		for _, values := range variants {
			dbs, apps, _, err := tp.Expand("x", values)
			if err != nil {
				t.Fatalf("%s: %v", tp.Name, err)
			}
			for n, raw := range apps {
				walkImages(raw, "app "+n, func(where, image string) {
					out = append(out, templateImage{tp.Name, where, image})
				})
			}
			for n, raw := range dbs {
				b, _ := json.Marshal(raw)
				var d app.Database
				if err := json.Unmarshal(b, &d); err != nil {
					t.Fatalf("%s: database %s: %v", tp.Name, n, err)
				}
				d.Normalize()
				d.Defaults()
				out = append(out, templateImage{tp.Name, "database " + n + " (" + d.Kind + ")", d.Image()})
			}
		}
	}
	// A variant repeats the default's images: each once per template.
	uniq := out[:0]
	for _, im := range out {
		if k := im.Template + "\x00" + im.Where + "\x00" + im.Image; !seen[k] {
			seen[k] = true
			uniq = append(uniq, im)
		}
	}
	out = uniq
	sort.Slice(out, func(i, j int) bool {
		if out[i].Template != out[j].Template {
			return out[i].Template < out[j].Template
		}
		return out[i].Where < out[j].Where
	})
	return out
}

// walkImages calls f for every string under a key "image", naming where
// it is by the path of names (services[web], sidecars[proxy]…).
func walkImages(v any, where string, f func(where, image string)) {
	switch v := v.(type) {
	case map[string]any:
		if s, ok := v["image"].(string); ok && s != "" {
			f(where, s)
		}
		for k, c := range v {
			if k == "image" {
				continue
			}
			walkImages(c, where+" "+k, f)
		}
	case []any:
		for i, c := range v {
			name := fmt.Sprint(i)
			if m, ok := c.(map[string]any); ok {
				if n, ok := m["name"].(string); ok && n != "" {
					name = n
				}
			}
			walkImages(c, fmt.Sprintf("%s[%s]", where, name), f)
		}
	}
}

func TestTemplateImages(t *testing.T) {
	imgs := templateImages(t)
	if len(imgs) == 0 {
		t.Fatal("no images found")
	}
	c := &registry.Client{}
	// One lookup per image: databases repeat across templates.
	type result struct {
		err    error
		newest string
	}
	seen := map[string]*result{}
	for _, im := range imgs {
		r, ok := seen[im.Image]
		if !ok {
			r = &result{}
			seen[im.Image] = r
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			_, r.err = c.Digest(ctx, im.Image)
			if r.err == nil {
				r.newest = majorsBehind(ctx, c, im.Image)
			}
			cancel()
		}
		switch {
		case errors.Is(r.err, registry.ErrNotFound):
			t.Errorf("%s: %s: image %s does not exist in its registry", im.Template, im.Where, im.Image)
		case r.err != nil && strings.Contains(r.err.Error(), "HTTP 401"):
			// Docker Hub hands out a token for any name, then refuses it.
			t.Errorf("%s: %s: image %s: the repository does not exist or is private: %v", im.Template, im.Where, im.Image, r.err)
		case r.err != nil:
			t.Errorf("%s: %s: image %s: %v", im.Template, im.Where, im.Image, r.err)
		case r.newest != "":
			t.Logf("info: %s: %s: %s is more than one major behind %s", im.Template, im.Where, im.Image, r.newest)
		default:
			t.Logf("ok: %s: %s: %s", im.Template, im.Where, im.Image)
		}
	}
}

// majorsBehind returns the newest tag of the same shape when it is more
// than one major ahead of the image's tag ("" otherwise, or when the tag
// is not a version or the tags cannot be listed).
func majorsBehind(ctx context.Context, c *registry.Client, image string) string {
	tag := registry.Parse(image).Tag
	cur, ok := registry.ParseVersion(tag)
	if !ok {
		return ""
	}
	tags, err := c.Tags(ctx, image)
	if err != nil {
		return ""
	}
	// Only tags of the same shape count, so 5-alpine is compared with
	// 6-alpine, never with 6.0-rc1.
	n := registry.Newest(tag, tags, registry.Major)
	if n == "" {
		return ""
	}
	v, _ := registry.ParseVersion(n)
	if v.Nums[0]-cur.Nums[0] > 1 {
		return registry.Parse(image).Name + ":" + n
	}
	return ""
}
