package server

import (
	"crypto/sha256"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/registry"
)

// Updates of components: a release of flotila carries new job files (new
// images in their defaults, the edge's VERSION, changes in the files). A
// component is behind when the images its job runs differ from what this
// release's file would run with its current values, where image variables
// that followed the release's default move to the new one. Updating is
// installing again with those values (the same plan preview).

// imageUpdate is one image variable this release moves.
type imageUpdate struct {
	Variable string `json:"variable"`
	From     string `json:"from"`
	To       string `json:"to"`
}

// componentUpdate is what an update would change, nil when nothing.
type componentUpdate struct {
	Variables []imageUpdate `json:"variables,omitempty"`
	// Images: "running → release" of the job's tasks (also images fixed
	// in the file, such as the snapshot job's).
	Images []string `json:"images"`
}

func isImageVar(name string) bool { return name == "image" || strings.HasSuffix(name, "_image") }

var hclVarLineRe = regexp.MustCompile(`(?m)^\s*([a-z_][a-z0-9_]*)\s*=\s*(.+?)\s*$`)

// submittedValues are the variables a job was last submitted with
// (nomad job run -var …, or a var file), nil if Nomad has none.
func (s *Server) submittedValues(c componentDef, version uint64) map[string]string {
	sub, _, err := s.nomad.Jobs().Submission(c.Job, int(version), &api.QueryOptions{Namespace: c.Namespace, AllowStale: true})
	if err != nil || sub == nil {
		return nil
	}
	out := map[string]string{}
	for _, m := range hclVarLineRe.FindAllStringSubmatch(sub.Variables, -1) {
		v := m[2]
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		}
		out[m[1]] = v
	}
	for k, v := range sub.VariableFlags {
		out[k] = v
	}
	return out
}

// currentValues are the component's values now: what flotila stored when
// it installed it, else what the job was submitted with; plus the
// defaults of the release that installed it (nil when unknown).
func (s *Server) currentValues(c componentDef, job *api.Job) (values, defaults map[string]string) {
	if st := s.storedComponent(c.Key); st != nil && st.Values != nil {
		return st.Values, st.Defaults
	}
	if job != nil {
		return s.submittedValues(c, deref(job.Version)), nil
	}
	return nil, nil
}

// followsRelease: an image value that tracks the release's default (and
// so moves with it), not one set on purpose.
func followsRelease(cur, installDefault, newDefault string, haveDefaults bool) bool {
	if haveDefaults {
		return cur == installDefault
	}
	// Installed by hand: the same repository with another tag.
	a, b := registry.Parse(cur), registry.Parse(newDefault)
	return a.Host == b.Host && a.Repo == b.Repo
}

// releaseValues fills the form's values: current ones, with the image
// variables that follow the release moved to this release's defaults.
func releaseValues(vars []componentVar, current, defaults map[string]string) (map[string]string, []imageUpdate) {
	out := map[string]string{}
	var ups []imageUpdate
	for _, v := range vars {
		cur, ok := current[v.Name]
		if !ok {
			out[v.Name] = v.Default
			continue
		}
		out[v.Name] = cur
		if isImageVar(v.Name) && v.Default != "" && cur != v.Default && followsRelease(cur, defaults[v.Name], v.Default, defaults != nil) {
			out[v.Name] = v.Default
			ups = append(ups, imageUpdate{Variable: v.Name, From: cur, To: v.Default})
		}
	}
	return out, ups
}

// jobImages are the images of a job's tasks, in order, without repeats.
func jobImages(job *api.Job) []string {
	var out []string
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if img, ok := t.Config["image"].(string); ok && !slices.Contains(out, img) {
				out = append(out, img)
			}
		}
	}
	return out
}

// parsedImages caches the images of a parsed job file per file and
// values: parsing is a Nomad API call, the Components page polls.
var parsedImages sync.Map // sha256(src, varFile) -> []string

func (s *Server) releaseImages(src, varFile string) ([]string, error) {
	k := sha256.Sum256([]byte(src + "\x00" + varFile))
	if v, ok := parsedImages.Load(k); ok {
		return v.([]string), nil
	}
	job, err := s.nomad.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: src, Variables: varFile})
	if err != nil {
		return nil, err
	}
	imgs := jobImages(job)
	parsedImages.Store(k, imgs)
	return imgs, nil
}

// componentUpdate compares the running job with this release's file.
func (s *Server) componentUpdate(c componentDef, job *api.Job) *componentUpdate {
	src := componentFile(c)
	if src == "" {
		return nil
	}
	form := s.componentForm(c, src, job)
	vals := map[string]string{}
	for _, v := range form.Variables {
		vals[v.Name] = v.Value
	}
	varFile, _, err := hclVarFile(form.Variables, vals)
	if err != nil {
		return nil // a required value is unknown (installed by hand, no submission)
	}
	want, err := s.releaseImages(src, varFile)
	if err != nil {
		return nil
	}
	have := jobImages(job)
	u := &componentUpdate{Variables: form.Updates}
	for i := 0; i < max(len(have), len(want)); i++ {
		var h, w string
		if i < len(have) {
			h = have[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if h != w {
			u.Images = append(u.Images, orDash(h)+" → "+orDash(w))
		}
	}
	if len(u.Images) == 0 {
		return nil
	}
	return u
}
