package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Build image retention: git builds push <registry>/<app>:<build id> for
// every build. Every hour one replica (lease) keeps per app the newest
// keep_images build tags plus every image still in use (an app record's
// image, a deploy record of the rollback window, a running allocation,
// a build not deployed yet) and deletes the other tags' manifests by
// digest; zot's garbage collection frees the blobs. Only build tags are
// touched: the BuildKit cache (<app>:buildcache) and other tags stay, and
// a digest another kept tag points to is never deleted. Repositories of
// deleted apps lose their build tags (images other apps use excepted).

const (
	imageRetentionEvery = time.Hour
	imageRetentionLease = 15 * time.Minute
)

// buildTagRe: the tags builds push (newBuildID), sortable by time.
var buildTagRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$`)

// sigTagRe: cosign's tag-based signatures, attestations and SBOMs of a
// digest; they go with the image they belong to.
var sigTagRe = regexp.MustCompile(`^sha256-([0-9a-f]{64})\.(sig|att|sbom)$`)

// buildTagTime is when the build that pushed the tag started.
func buildTagTime(tag string) time.Time {
	if len(tag) < 15 {
		return time.Time{}
	}
	t, _ := time.Parse("20060102-150405", tag[:15])
	return t
}

// buildRepo is the build registry's repository of an app ("" without a
// build registry).
func (s *Server) buildRepo(appID string) string {
	reg := strings.TrimSuffix(s.buildOpts().Registry, "/")
	if reg == "" {
		return ""
	}
	return reg + "/" + appID
}

// keepImages is how many of the newest build images an app keeps.
func keepImages(a *app.App, set *store.ImageRetention) int {
	if a != nil && a.Source != nil && a.Source.KeepImages > 0 {
		return a.Source.KeepImages
	}
	if set != nil && set.KeepImages > 0 {
		return set.KeepImages
	}
	return app.DefaultKeepImages
}

// imageUses maps image references (repo:tag, repo@digest) to why they are
// in use.
type imageUses map[string][]string

func (u imageUses) add(ref, why string) {
	if ref == "" || slices.Contains(u[ref], why) {
		return
	}
	u[ref] = append(u[ref], why)
}

// forRepo picks the uses of one repository: by tag and by digest.
func (u imageUses) forRepo(repo string) (tags, digests map[string][]string) {
	tags, digests = map[string][]string{}, map[string][]string{}
	want := registry.Parse(repo)
	for ref, why := range u {
		name, digest, _ := strings.Cut(ref, "@")
		r := registry.Parse(name)
		if r.Host != want.Host || r.Repo != want.Repo {
			continue
		}
		if r.Tag != "" {
			tags[r.Tag] = append(tags[r.Tag], why...)
		}
		if digest != "" {
			digests[digest] = append(digests[digest], why...)
		}
	}
	return tags, digests
}

// recordUses: the images of every app record (an environment copy or a
// preview can run another app's image).
func (s *Server) recordUses() (imageUses, map[string]*app.App, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, nil, err
	}
	u, apps := imageUses{}, map[string]*app.App{}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return nil, nil, err // unsure what is in use: delete nothing
		}
		apps[n] = a
		u.add(a.Image, "the image of app "+n)
		u.add(a.ImageRef(), "the image of app "+n)
	}
	// Apps in the trash come back with the image they had (trash.go).
	trashed, err := s.store.ListTrash("")
	if err != nil {
		return nil, nil, err
	}
	for _, e := range trashed {
		if a, err := e.App(); err == nil {
			u.add(s.currentImage(a.Image), "the image of app "+e.ID+" (in the trash)")
			u.add(s.currentImage(a.ImageRef()), "the image of app "+e.ID+" (in the trash)")
		}
	}
	return u, apps, nil
}

// ownUses adds what an app itself still needs: its deploy records (the
// rollback dialog offers them), the images its running allocations run
// and builds newer than the one it deployed.
func (s *Server) ownUses(a *app.App, u imageUses) error {
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		return err
	}
	for _, r := range rs {
		u.add(r.Image, fmt.Sprintf("deploy #%d (rollback)", r.Seq))
	}
	allocs, _, err := s.nomad.Jobs().Allocations(a.ID, false, nil)
	if err != nil && !isNotFound(err) {
		return err
	}
	running := map[uint64]bool{}
	for _, al := range allocs {
		if al.ClientStatus == "running" || al.ClientStatus == "pending" {
			running[al.JobVersion] = true
		}
	}
	if len(running) > 0 {
		versions, _, _, err := s.nomad.Jobs().Versions(a.ID, false, nil)
		if err != nil && !isNotFound(err) {
			return err
		}
		for _, v := range versions {
			if v.Version == nil || !running[*v.Version] {
				continue
			}
			for _, tg := range v.TaskGroups {
				for _, t := range tg.Tasks {
					if img, ok := t.Config["image"].(string); ok {
						u.add(s.currentImage(img), "running")
					}
				}
			}
		}
	}
	return nil
}

// sharedUses adds what the other apps running images of repository repo
// (app owner's) still need: followers of owner (source.from_app) and apps
// whose image is from it (a detached follower, a promotion) keep their
// deploy records' and running images too.
func (s *Server) sharedUses(repo, owner string, apps map[string]*app.App, u imageUses) error {
	for _, id := range slices.Sorted(maps.Keys(apps)) {
		o := apps[id]
		if id == owner || (o.FollowsApp() != owner && imageRepo(o.Image) != repo) {
			continue
		}
		if err := s.ownUses(o, u); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
	}
	return nil
}

// repoImage is one build image of an app.
type repoImage struct {
	Tag     string    `json:"tag"`
	Digest  string    `json:"digest,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Created time.Time `json:"created,omitzero"`
	// Kept: why the retention keeps it ("newest", "in use", "shared": a
	// kept tag points to the same image); empty: the next run deletes it.
	Kept  string   `json:"kept,omitempty"`
	InUse []string `json:"in_use,omitempty"` // why it is in use
	// Platforms of a multi-platform build (an image index).
	Platforms []string `json:"platforms,omitempty"`
}

// repoPlan is a repository's build images, newest first, and the
// manifests (digests) retention deletes.
type repoPlan struct {
	Images []repoImage
	Cache  *repoImage // the BuildKit cache tag
	Delete []string   // digests
	freed  int64
	tags   int // build tags the deletes remove
	// unsigned: digests whose tag signatures go (the deleted images and
	// their platforms' images).
	unsigned map[string]bool
}

// describeTags reads the digest (and size) of each tag, a few at a time.
func describeTags(ctx context.Context, rc *registry.Client, repo string, tags []string) (map[string]registry.Described, error) {
	out := map[string]registry.Described{}
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, tag := range tags {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			d, err := rc.Describe(ctx, repo, tag)
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, registry.ErrNotFound) {
				return // deleted meanwhile
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			out[tag] = d
		}()
	}
	wg.Wait()
	return out, firstErr
}

// planRepo decides which build images of a repository stay. keep < 0:
// the app is gone, no build tag is kept for being new.
func planRepo(tags []string, desc map[string]registry.Described, keep int, useTags, useDigests map[string][]string) repoPlan {
	var p repoPlan
	var builds []string
	protected := map[string]bool{} // digests a kept tag points to
	for _, t := range tags {
		switch {
		case buildTagRe.MatchString(t):
			builds = append(builds, t)
		case sigTagRe.MatchString(t):
			// decided below, with the image it belongs to
		default:
			if d, ok := desc[t]; ok {
				protected[d.Digest] = true
			}
			if t == render.CacheTag {
				d := desc[t]
				p.Cache = &repoImage{Tag: t, Digest: d.Digest, Size: d.Size, Kept: "build cache"}
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(builds)))
	for i, t := range builds {
		d := desc[t]
		img := repoImage{Tag: t, Digest: d.Digest, Size: d.Size, Created: buildTagTime(t), Platforms: d.Platforms}
		img.InUse = append(img.InUse, useTags[t]...)
		if d.Digest != "" {
			img.InUse = append(img.InUse, useDigests[d.Digest]...)
		}
		slices.Sort(img.InUse)
		img.InUse = slices.Compact(img.InUse)
		switch {
		case len(img.InUse) > 0:
			img.Kept = "in use"
		case i < keep:
			img.Kept = "newest"
		case d.Digest == "":
			img.Kept = "unreadable" // no digest: never guess
		}
		if img.Kept != "" && d.Digest != "" {
			protected[d.Digest] = true
		}
		p.Images = append(p.Images, img)
	}
	seen := map[string]bool{}
	for i, img := range p.Images {
		if img.Kept == "" && protected[img.Digest] {
			p.Images[i].Kept = "shared" // a kept tag points to the same image
		}
		if p.Images[i].Kept != "" {
			continue
		}
		p.tags++
		if !seen[img.Digest] {
			seen[img.Digest] = true
			p.Delete = append(p.Delete, img.Digest)
			p.freed += img.Size
		}
	}
	// Tag-based signatures of a deleted image go with it, and those of
	// its platforms' images when it is an index (a multi-platform build;
	// the registry's garbage collection removes the images themselves).
	keptChild := map[string]bool{}
	for _, img := range p.Images {
		if img.Kept != "" {
			for _, c := range desc[img.Tag].Children {
				keptChild[c] = true
			}
		}
	}
	sigOf := maps.Clone(seen)
	p.unsigned = sigOf
	for _, img := range p.Images {
		if img.Kept == "" {
			for _, c := range desc[img.Tag].Children {
				if !keptChild[c] && !protected[c] {
					sigOf[c] = true
				}
			}
		}
	}
	for _, t := range tags {
		m := sigTagRe.FindStringSubmatch(t)
		if m == nil || !sigOf["sha256:"+m[1]] {
			continue
		}
		if d, ok := desc[t]; ok && !protected[d.Digest] && !seen[d.Digest] {
			seen[d.Digest] = true
			p.Delete = append(p.Delete, d.Digest)
		}
	}
	return p
}

// readRepo lists a repository's tags and plans it.
func readRepo(ctx context.Context, rc *registry.Client, repo string, keep int, uses imageUses) (repoPlan, error) {
	tags, err := rc.RepoTags(ctx, repo)
	if err != nil {
		return repoPlan{}, err
	}
	var look []string
	for _, t := range tags {
		if m := sigTagRe.FindStringSubmatch(t); m != nil {
			continue // read only if its image goes (below)
		}
		look = append(look, t)
	}
	desc, err := describeTags(ctx, rc, repo, look)
	if err != nil {
		return repoPlan{}, err
	}
	useTags, useDigests := uses.forRepo(repo)
	p := planRepo(tags, desc, keep, useTags, useDigests)
	var sigs []string
	for _, t := range tags {
		if m := sigTagRe.FindStringSubmatch(t); m != nil && p.unsigned["sha256:"+m[1]] {
			sigs = append(sigs, t)
		}
	}
	if len(sigs) > 0 {
		sd, _ := describeTags(ctx, rc, repo, sigs)
		for k, v := range sd {
			desc[k] = v
		}
		p = planRepo(tags, desc, keep, useTags, useDigests)
	}
	return p, nil
}

// pruneRepo deletes the planned manifests.
func pruneRepo(ctx context.Context, rc *registry.Client, repo string, p repoPlan) (int, error) {
	n := 0
	for _, d := range p.Delete {
		if err := rc.DeleteManifest(ctx, repo, d); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ImageRetention runs on every replica; the one holding the lease prunes.
func (s *Server) ImageRetention(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.imageRetentionOnce(ctx, time.Now().UTC(), false)
		}
	}
}

var errRetentionBusy = errors.New("another replica is pruning the registry")

// imageRetentionOnce prunes every app's repository when an hour has
// passed since the last run (or now, when forced).
func (s *Server) imageRetentionOnce(ctx context.Context, now time.Time, force bool) (*store.ImageRetentionRun, error) {
	if err := s.writable(); err != nil {
		return nil, err
	}
	reg := strings.TrimSuffix(s.buildOpts().Registry, "/")
	if reg == "" {
		return nil, nil
	}
	set, err := s.store.ImageRetention()
	if err != nil {
		return nil, err
	}
	last, err := s.store.ImageRetentionRun()
	if err != nil {
		return nil, err
	}
	if !force && (set.Off || now.Sub(last.Last) < imageRetentionEvery) {
		return last, nil
	}
	if held, err := s.store.TakeImageRetentionLease(replicaID, now, now.Add(imageRetentionLease)); err != nil {
		return last, err
	} else if !held {
		return last, errRetentionBusy
	}
	ctx, cancel := context.WithTimeout(ctx, imageRetentionLease-time.Minute)
	defer cancel()
	run := &store.ImageRetentionRun{Last: now, Total: last.Total, Registry: reg}
	err = s.pruneAll(ctx, reg, set, run)
	if err != nil {
		run.Error = err.Error()
		slog.Warn("image retention", "err", err)
	}
	run.Total += run.Deleted
	if run.Deleted > 0 {
		slog.Info("image retention", "registry", reg, "deleted", run.Deleted, "freed", run.Freed)
	}
	if perr := s.store.PutImageRetentionRun(run); perr != nil && err == nil {
		err = perr
	}
	return run, err
}

// pruneAll goes over the apps' repositories: those of apps with a git
// source, plus every repository under the registry the catalog lists
// (an image app that once built, a deleted app).
func (s *Server) pruneAll(ctx context.Context, reg string, set *store.ImageRetention, run *store.ImageRetentionRun) error {
	uses, apps, err := s.recordUses()
	if err != nil {
		return err
	}
	rc := s.registryClient()
	host, prefix, _ := strings.Cut(reg, "/")
	repos := map[string]string{} // repository → app ID
	for id, a := range apps {
		if a.Builds() { // a follower pushes nothing
			repos[reg+"/"+id] = id
		}
	}
	if cat, err := rc.Catalog(ctx, host); err == nil {
		for _, r := range cat {
			id := r
			if prefix != "" {
				var ok bool
				if id, ok = strings.CutPrefix(r, prefix+"/"); !ok {
					continue
				}
			}
			if !strings.Contains(id, "/") {
				repos[host+"/"+r] = id
			}
		}
	}
	var errs []error
	for _, repo := range slices.Sorted(func(yield func(string) bool) {
		for r := range repos {
			if !yield(r) {
				return
			}
		}
	}) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id := repos[repo]
		a := apps[id]
		keep := keepImages(a, set)
		u := imageUses{}
		for k, v := range uses {
			u[k] = v
		}
		if err := s.sharedUses(repo, id, apps, u); err != nil {
			errs = append(errs, err)
			continue
		}
		if a != nil {
			if err := s.ownUses(a, u); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", id, err))
				continue
			}
		} else {
			// No record: an app deleted (its job too), or a repository
			// that is not an app's. An app in the trash keeps them all.
			if _, err := s.store.GetTrash(id); err == nil {
				continue
			}
			if _, _, err := s.nomad.Jobs().Info(id, nil); err == nil || !isNotFound(err) {
				continue
			}
			keep = -1
		}
		run.Apps++
		p, err := readRepo(ctx, rc, repo, keep, u)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
			continue
		}
		n, err := pruneRepo(ctx, rc, repo, p)
		if n > 0 {
			run.Deleted += p.tags
			run.Freed += p.freed
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
			if errors.Is(err, registry.ErrDeleteUnsupported) {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// GET /api/apps/{name}/images: the app's build images with digest, size,
// age and why each is kept.
func (s *Server) listAppImages(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	set, _ := s.store.ImageRetention()
	keep := keepImages(a, set)
	out := map[string]any{"registry": "", "repository": "", "keep": keep, "images": []repoImage{}, "retention": set == nil || !set.Off}
	repo := s.buildRepo(a.ID)
	if repo == "" {
		writeJSON(w, out)
		return
	}
	out["registry"], out["repository"] = strings.TrimSuffix(s.buildOpts().Registry, "/"), repo
	p, err := s.appPlan(r.Context(), a, keep)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if p.Images != nil {
		out["images"] = p.Images
	}
	if p.Cache != nil {
		out["cache"] = p.Cache
	}
	writeJSON(w, out)
}

func (s *Server) appPlan(ctx context.Context, a *app.App, keep int) (repoPlan, error) {
	uses, apps, err := s.recordUses()
	if err != nil {
		return repoPlan{}, err
	}
	if err := s.ownUses(a, uses); err != nil {
		return repoPlan{}, err
	}
	if err := s.sharedUses(s.buildRepo(a.ID), a.ID, apps, uses); err != nil {
		return repoPlan{}, err
	}
	return readRepo(ctx, s.registryClient(), s.buildRepo(a.ID), keep, uses)
}

// DELETE /api/apps/{name}/images/{tag}: delete one build image now
// (refused while it is in use; other tags of the same image go with it,
// so one that a kept tag shares is refused too).
func (s *Server) deleteAppImage(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	tag := r.PathValue("tag")
	if !buildTagRe.MatchString(tag) {
		httpErr(w, 400, errors.New("only build images (tags like 20261221-101500-a1b2c3) can be deleted; the build cache stays"))
		return
	}
	repo := s.buildRepo(a.ID)
	if repo == "" {
		httpErr(w, 409, errors.New("no build registry"))
		return
	}
	p, err := s.appPlan(r.Context(), a, 0)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	var img *repoImage
	for i := range p.Images {
		if p.Images[i].Tag == tag {
			img = &p.Images[i]
		}
	}
	if img == nil {
		httpErr(w, 404, fmt.Errorf("no image %s:%s", repo, tag))
		return
	}
	if len(img.InUse) > 0 {
		httpErr(w, 409, fmt.Errorf("in use: %s", strings.Join(img.InUse, ", ")))
		return
	}
	if !slices.Contains(p.Delete, img.Digest) {
		httpErr(w, 409, errors.New("another tag that is kept points to the same image"))
		return
	}
	if err := s.registryClient().DeleteManifest(r.Context(), repo, img.Digest); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("build image deleted", "app", a.ID, "tag", tag, "digest", img.Digest, "user", who(r).Name)
	writeJSON(w, map[string]any{"deleted": tag, "digest": img.Digest, "size": img.Size})
}

// GET /api/registry/retention: the cluster setting and the last run.
func (s *Server) getImageRetention(w http.ResponseWriter, r *http.Request) {
	set, err := s.store.ImageRetention()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	run, err := s.store.ImageRetentionRun()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"keep_images": set.KeepImages, "default_keep_images": app.DefaultKeepImages, "off": set.Off,
		"registry": strings.TrimSuffix(s.buildOpts().Registry, "/"), "last_run": run})
}

// PUT /api/registry/retention: {keep_images, off}.
func (s *Server) putImageRetention(w http.ResponseWriter, r *http.Request) {
	var b store.ImageRetention
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.KeepImages < 0 || b.KeepImages > app.MaxKeepImages {
		httpErr(w, 422, fmt.Errorf("keep_images: 1 to %d (0: the default, %d)", app.MaxKeepImages, app.DefaultKeepImages))
		return
	}
	if err := s.store.PutImageRetention(&b); err != nil {
		httpErr(w, 502, err)
		return
	}
	s.getImageRetention(w, r)
}

// POST /api/registry/retention/run: prune now (answers what the run did).
func (s *Server) runImageRetention(w http.ResponseWriter, r *http.Request) {
	run, err := s.imageRetentionOnce(r.Context(), time.Now().UTC(), true)
	if errors.Is(err, errRetentionBusy) {
		httpErr(w, 409, err)
		return
	}
	if run == nil && err == nil {
		httpErr(w, 409, errors.New("no build registry"))
		return
	}
	if err != nil && (run == nil || run.Error == "") {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, run)
}
