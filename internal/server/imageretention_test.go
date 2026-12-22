package server

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
	"github.com/pipozzz/flotila/internal/store"
)

func TestKeepImages(t *testing.T) {
	a := &app.App{Source: &app.GitSource{}}
	if n := keepImages(a, nil); n != app.DefaultKeepImages {
		t.Fatal(n)
	}
	if n := keepImages(a, &store.ImageRetention{KeepImages: 5}); n != 5 {
		t.Fatal(n)
	}
	a.Source.KeepImages = 3
	if n := keepImages(a, &store.ImageRetention{KeepImages: 5}); n != 3 {
		t.Fatal(n)
	}
}

func TestBuildTag(t *testing.T) {
	if !buildTagRe.MatchString("20261221-101500-a1b2c3") || buildTagRe.MatchString("buildcache") || buildTagRe.MatchString("latest") {
		t.Fatal("buildTagRe")
	}
	if tm := buildTagTime("20261221-101500-a1b2c3"); tm.Hour() != 10 || tm.Day() != 21 {
		t.Fatal(tm)
	}
}

// The retention keeps the newest N, what is in use (by tag or by digest),
// the build cache and other tags, never deletes a digest a kept tag
// shares, and takes tag-based signatures of deleted images along.
func TestImageRetentionPrune(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	ctx := context.Background()
	rc := &registry.Client{}
	const name = "shop--prod--web"
	repo := reg.Host() + "/" + name
	tag := func(i int) string { return fmt.Sprintf("202612%02d-101500-abcdef", i) }
	digest := map[int]string{}
	for i := 1; i <= 8; i++ {
		digest[i] = reg.PutImage(name, tag(i), fmt.Appendf(nil, `{"schemaVersion":2,"config":{"size":10},"layers":[{"size":%d}]}`, i*100))
	}
	cache := reg.PutImage(name, "buildcache", []byte(`{"schemaVersion":2,"layers":[{"size":1}]}`))
	reg.Tag(name, "stable", digest[2])                 // a hand-made tag on build 2
	reg.Tag(name, "20261101-000000-ffffff", digest[1]) // an older build tag sharing build 1's image
	sig := reg.PutImage(name, "sha256-"+digest[3][7:]+".sig", []byte(`{"schemaVersion":2,"layers":[]}`))

	uses := imageUses{}
	uses.add(repo+":"+tag(4), "the image of app "+name)
	uses.add(reg.Host()+"/other:"+tag(5), "elsewhere") // another repository: no effect
	uses.add(repo+"@"+digest[1], "running")

	p, err := readRepo(ctx, rc, repo, 2, uses)
	if err != nil {
		t.Fatal(err)
	}
	if p.Cache == nil || p.Cache.Digest != cache {
		t.Fatalf("cache: %+v", p.Cache)
	}
	kept := map[string]string{}
	for _, img := range p.Images {
		kept[img.Tag] = img.Kept
	}
	want := map[string]string{tag(8): "newest", tag(7): "newest", tag(6): "", tag(5): "", tag(4): "in use", tag(3): "",
		tag(2): "shared", tag(1): "in use", "20261101-000000-ffffff": "in use"}
	for k, v := range want {
		if kept[k] != v {
			t.Errorf("%s: kept %q, want %q", k, kept[k], v)
		}
	}
	if p.Images[0].Tag != tag(8) || p.Images[0].Size != 810 {
		t.Fatalf("newest first with size: %+v", p.Images[0])
	}
	wantDel := []string{digest[6], digest[5], digest[3], sig}
	if !slices.Equal(p.Delete, wantDel) {
		t.Fatalf("delete %v, want %v", p.Delete, wantDel)
	}
	if n, err := pruneRepo(ctx, rc, repo, p); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	tags, _ := rc.RepoTags(ctx, repo)
	for _, gone := range []string{tag(6), tag(5), tag(3), "sha256-" + digest[3][7:] + ".sig"} {
		if slices.Contains(tags, gone) {
			t.Errorf("%s still there", gone)
		}
	}
	for _, stays := range []string{tag(8), tag(7), tag(4), tag(2), tag(1), "stable", "buildcache"} {
		if !slices.Contains(tags, stays) {
			t.Errorf("%s deleted", stays)
		}
	}

	// A deleted app (keep -1): every build tag not in use goes, the
	// cache and other tags stay.
	p, err = readRepo(ctx, rc, repo, -1, imageUses{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Delete, []string{digest[8], digest[7], digest[4], digest[1]}) {
		t.Fatalf("orphan delete %v", p.Delete)
	}
}

// Multi-platform builds push an image index: retention deletes the index
// and the tag signatures of it and of its platforms' images.
func TestImageRetentionIndex(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	ctx := context.Background()
	rc := &registry.Client{}
	const name = "shop--prod--web"
	repo := reg.Host() + "/" + name
	img := func(n int) []byte {
		return fmt.Appendf(nil, `{"schemaVersion":2,"config":{"size":10},"layers":[{"size":%d}]}`, n)
	}
	oldIdx, oldKids := reg.PutIndex(name, "20261201-101500-abcdef", map[string][]byte{"linux/amd64": img(100), "linux/arm64": img(200)})
	newIdx, _ := reg.PutIndex(name, "20261202-101500-abcdef", map[string][]byte{"linux/amd64": img(300), "linux/arm64": img(400)})
	sig := func(d string) string {
		return reg.PutImage(name, "sha256-"+d[7:]+".sig", fmt.Appendf(nil, `{"schemaVersion":2,"layers":[],"x":%q}`, d))
	}
	sigIdx, sigKid := sig(oldIdx), sig(oldKids["linux/arm64"])

	p, err := readRepo(ctx, rc, repo, 1, imageUses{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Images[0].Digest != newIdx || !slices.Equal(p.Images[0].Platforms, []string{"linux/amd64", "linux/arm64"}) || p.Images[0].Size != 720 {
		t.Fatalf("newest: %+v", p.Images[0])
	}
	if !slices.Equal(p.Delete, []string{oldIdx, sigIdx, sigKid}) {
		t.Fatalf("delete %v, want %v", p.Delete, []string{oldIdx, sigIdx, sigKid})
	}
}
