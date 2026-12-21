package registry_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
)

func manifest(layer int64) []byte {
	return fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"size":100},"layers":[{"size":%d},{"size":5}]}`, layer)
}

func TestDescribeDeleteCatalog(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	ctx := context.Background()
	c := &registry.Client{}
	repo := reg.Host() + "/shop--prod--web"
	d1 := reg.PutImage("shop--prod--web", "a", manifest(1000))
	reg.Tag("shop--prod--web", "b", d1)
	reg.PutImage("shop--prod--web", "c", manifest(2000))
	reg.PutImage("other", "x", manifest(1))

	got, err := c.Describe(ctx, repo, "a")
	if err != nil || got.Digest != d1 || got.Size != 1105 {
		t.Fatalf("describe: %+v %v", got, err)
	}
	cat, err := c.Catalog(ctx, reg.Host())
	if err != nil || !slices.Equal(cat, []string{"other", "shop--prod--web"}) {
		t.Fatalf("catalog: %v %v", cat, err)
	}
	if tags, err := c.RepoTags(ctx, reg.Host()+"/nothing"); err != nil || len(tags) != 0 {
		t.Fatalf("unknown repo: %v %v", tags, err)
	}
	// Deleting the digest removes both tags pointing to it.
	if err := c.DeleteManifest(ctx, repo, d1); err != nil {
		t.Fatal(err)
	}
	tags, _ := c.RepoTags(ctx, repo)
	if !slices.Equal(tags, []string{"c"}) {
		t.Fatalf("tags after delete: %v", tags)
	}
	if err := c.DeleteManifest(ctx, repo, d1); err != nil {
		t.Fatalf("already gone: %v", err)
	}
	if err := c.DeleteManifest(ctx, repo, "a"); err == nil {
		t.Fatal("a tag is not a digest")
	}
	if _, err := c.Describe(ctx, repo, "a"); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("deleted tag: %v", err)
	}
}
