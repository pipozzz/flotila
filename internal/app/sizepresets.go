package app

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Size presets: named sizes (CPU MHz, memory MB, optional memory_max_mb)
// the forms and the CLI offer instead of raw numbers. They are a choice
// helper only: an app's service and a database store the numbers, never a
// preset's name, so changing a preset later changes nothing that runs.
// The cluster's list (admin, flotila/size-presets; DefaultSizePresets
// while none is stored) can be overridden per project (presets of the
// same name replaced or added, an allow list); a guardrail policy's
// `sizes` refuses or warns about resources that match none of the named
// presets (policy.go).

// SizePreset is one named size.
type SizePreset struct {
	Name     string `json:"name"`
	CPU      int    `json:"cpu"`       // MHz
	MemoryMB int    `json:"memory_mb"` // the reservation
	// MemoryMaxMB: what an instance may use (memory oversubscription,
	// memory.go); 0 = the reservation is the limit. Databases and clusters
	// without oversubscription take the preset without it.
	MemoryMaxMB int `json:"memory_max_mb,omitempty"`
}

// ProjectSizes are a project's changes to the cluster's presets.
type ProjectSizes struct {
	// Allow: only these presets (by name) are offered; empty: all.
	Allow []string `json:"allow,omitempty"`
	// Presets replace the cluster's of the same name or add new ones.
	Presets []SizePreset `json:"presets,omitempty"`
}

// SizePresets is the stored record.
type SizePresets struct {
	Presets   []SizePreset            `json:"presets"`
	Projects  map[string]ProjectSizes `json:"projects,omitempty"`
	UpdatedBy string                  `json:"updated_by,omitempty"`
	// Version: the stored variable's index, sent back by a PUT so a write
	// made since is not overwritten (0: none stored).
	Version uint64 `json:"version,omitempty"`
}

// DefaultSizePresets are offered while no list is stored: each size
// doubles the one before; S is a service's default (DefaultCPU,
// DefaultMemoryMB).
func DefaultSizePresets() []SizePreset {
	return []SizePreset{
		{Name: "xs", CPU: 100, MemoryMB: 128, MemoryMaxMB: 256},
		{Name: "s", CPU: 200, MemoryMB: 256, MemoryMaxMB: 512},
		{Name: "m", CPU: 500, MemoryMB: 512, MemoryMaxMB: 1024},
		{Name: "l", CPU: 1000, MemoryMB: 1024, MemoryMaxMB: 2048},
		{Name: "xl", CPU: 2000, MemoryMB: 2048, MemoryMaxMB: 4096},
	}
}

// MaxSizePresets bounds a list.
const MaxSizePresets = 20

var presetNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,14}[a-z0-9])?$`)

// ValidPresetName: lowercase letters, digits and dashes, at most 16.
func ValidPresetName(n string) bool { return presetNameRe.MatchString(n) }

// Normalize lower-cases names and trims them.
func (p *SizePreset) Normalize() {
	p.Name = strings.ToLower(strings.TrimSpace(p.Name))
	if p.MemoryMaxMB != 0 && p.MemoryMaxMB <= p.MemoryMB {
		p.MemoryMaxMB = 0
	}
}

func (p *SizePreset) validate() error {
	if !ValidPresetName(p.Name) {
		return fmt.Errorf("preset %q: a name of lowercase letters, digits and dashes, at most 16", p.Name)
	}
	if p.CPU < 10 || p.CPU > 256000 {
		return fmt.Errorf("preset %s: cpu 10-256000 MHz", p.Name)
	}
	if p.MemoryMB < 16 || p.MemoryMB > 1<<20 {
		return fmt.Errorf("preset %s: memory_mb 16-1048576", p.Name)
	}
	if p.MemoryMaxMB < 0 || p.MemoryMaxMB > MemoryMaxLimitMB {
		return fmt.Errorf("preset %s: memory_max_mb 0 (none) or up to %d", p.Name, MemoryMaxLimitMB)
	}
	return nil
}

func validPresetList(ps []SizePreset, what string) error {
	if len(ps) > MaxSizePresets {
		return fmt.Errorf("%s: at most %d presets", what, MaxSizePresets)
	}
	var errs []error
	seen := map[string]bool{}
	for i := range ps {
		if err := ps[i].validate(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
		if seen[ps[i].Name] {
			errs = append(errs, fmt.Errorf("%s: preset %s twice", what, ps[i].Name))
		}
		seen[ps[i].Name] = true
	}
	return errors.Join(errs...)
}

// Normalize normalizes every preset and sorts the lists by size.
func (s *SizePresets) Normalize() {
	for i := range s.Presets {
		s.Presets[i].Normalize()
	}
	SortPresets(s.Presets)
	for name, p := range s.Projects {
		for i := range p.Presets {
			p.Presets[i].Normalize()
		}
		SortPresets(p.Presets)
		for i, a := range p.Allow {
			p.Allow[i] = strings.ToLower(strings.TrimSpace(a))
		}
		slices.Sort(p.Allow)
		p.Allow = slices.Compact(p.Allow)
		if len(p.Allow) == 0 && len(p.Presets) == 0 {
			delete(s.Projects, name)
			continue
		}
		s.Projects[name] = p
	}
}

// Validate checks the record: names, bounds, an allow list naming
// presets the project has.
func (s *SizePresets) Validate() error {
	var errs []error
	if len(s.Presets) == 0 {
		errs = append(errs, errors.New("presets: at least one"))
	}
	errs = append(errs, validPresetList(s.Presets, "presets"))
	if len(s.Projects) > 500 {
		errs = append(errs, errors.New("projects: at most 500"))
	}
	for _, name := range slices.Sorted(maps.Keys(s.Projects)) {
		p := s.Projects[name]
		what := "project " + name
		if err := ValidSegment("project", name); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
			continue
		}
		errs = append(errs, validPresetList(p.Presets, what))
		have := s.forProject(name, false)
		for _, a := range p.Allow {
			if !slices.ContainsFunc(have, func(x SizePreset) bool { return x.Name == a }) {
				errs = append(errs, fmt.Errorf("%s: allow names %q, which is no preset", what, a))
			}
		}
		if len(p.Allow) > 0 && len(s.forProject(name, true)) == 0 {
			errs = append(errs, fmt.Errorf("%s: the allow list leaves no preset", what))
		}
	}
	return errors.Join(errs...)
}

// ForProject are the presets a project is offered, smallest first: the
// cluster's (or the defaults), its own replacing those of the same name,
// filtered by its allow list. s may be nil (no record stored).
func (s *SizePresets) ForProject(project string) []SizePreset {
	if s == nil {
		return DefaultSizePresets()
	}
	return s.forProject(project, true)
}

func (s *SizePresets) forProject(project string, allow bool) []SizePreset {
	byName := map[string]SizePreset{}
	base := s.Presets
	if len(base) == 0 {
		base = DefaultSizePresets()
	}
	for _, p := range base {
		byName[p.Name] = p
	}
	ps, ok := s.Projects[project]
	if ok {
		for _, p := range ps.Presets {
			byName[p.Name] = p
		}
	}
	out := make([]SizePreset, 0, len(byName))
	for n, p := range byName {
		if allow && ok && len(ps.Allow) > 0 && !slices.Contains(ps.Allow, n) {
			continue
		}
		out = append(out, p)
	}
	SortPresets(out)
	return out
}

// SortPresets orders presets by memory, then CPU, then name.
func SortPresets(ps []SizePreset) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		return cmp.Or(cmp.Compare(a.MemoryMB, b.MemoryMB), cmp.Compare(a.CPU, b.CPU), strings.Compare(a.Name, b.Name)) < 0
	})
}

// Matches: an instance of cpu, memory and memoryMax (0: none) is this
// preset: the same reservation, and a limit no higher than the preset's
// (the preset taken without its memory_max_mb matches too).
func (p SizePreset) Matches(cpu, memMB, memMaxMB int) bool {
	if cpu != p.CPU || memMB != p.MemoryMB {
		return false
	}
	return max(memMaxMB, memMB) <= max(p.MemoryMaxMB, p.MemoryMB)
}

// MatchPreset is the preset cpu/memory/memory max match ("" when none).
func MatchPreset(ps []SizePreset, cpu, memMB, memMaxMB int) string {
	for _, p := range ps {
		if p.Matches(cpu, memMB, memMaxMB) {
			return p.Name
		}
	}
	return ""
}

// NearestPreset is the smallest preset with at least cpu MHz and memMB
// (ps sorted by SortPresets), or the largest when none is that big. ok is
// false for an empty list.
func NearestPreset(ps []SizePreset, cpu, memMB int) (SizePreset, bool) {
	if len(ps) == 0 {
		return SizePreset{}, false
	}
	best := -1
	for i, p := range ps {
		if p.CPU >= cpu && p.MemoryMB >= memMB && (best < 0 || p.CPU+p.MemoryMB < ps[best].CPU+ps[best].MemoryMB) {
			best = i
		}
	}
	if best < 0 {
		return ps[len(ps)-1], true
	}
	return ps[best], true
}

// FindPreset is the preset named name (case-insensitive).
func FindPreset(ps []SizePreset, name string) (SizePreset, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, p := range ps {
		if p.Name == name {
			return p, true
		}
	}
	return SizePreset{}, false
}

// PresetsFit is how many instances of each preset fit what is left of a
// quota's CPU and memory (nil when the quota limits neither). -1: no
// limit on what the preset needs.
func PresetsFit(ps []SizePreset, q *Quota, used Usage) map[string]int {
	if q == nil || q.CPU == 0 && q.MemoryMB == 0 {
		return nil
	}
	out := map[string]int{}
	for _, p := range ps {
		if p.CPU <= 0 || p.MemoryMB <= 0 {
			continue
		}
		n := -1
		if q.CPU > 0 {
			n = max(0, q.CPU-used.CPU) / p.CPU
		}
		if q.MemoryMB > 0 {
			m := max(0, q.MemoryMB-used.MemoryMB) / p.MemoryMB
			if n < 0 || m < n {
				n = m
			}
		}
		out[p.Name] = n
	}
	return out
}

// checkSizes: a policy's `sizes` rule for one instance's resources.
func (p *Policy) checkSizes(pre string, cpu, memMB, memMaxMB int) []string {
	if len(p.Sizes) == 0 {
		return nil
	}
	defs := p.SizeDefs
	if defs == nil {
		defs = DefaultSizePresets()
	}
	var unknown []string
	for _, n := range p.Sizes {
		if !slices.ContainsFunc(defs, func(d SizePreset) bool { return d.Name == n }) {
			unknown = append(unknown, n)
		}
	}
	for _, d := range defs {
		if slices.Contains(p.Sizes, d.Name) && d.Matches(cpu, memMB, memMaxMB) {
			return nil
		}
	}
	msg := fmt.Sprintf(pre+"%d MHz / %d MB matches none of the sizes %s", cpu, memMB, strings.Join(p.Sizes, ", "))
	if len(unknown) > 0 {
		msg += fmt.Sprintf(" (%s: no size preset this project has)", strings.Join(unknown, ", "))
	}
	return []string{msg}
}

// SnapToPresets rounds the resources of a project file's apps' services
// and its databases up to the nearest preset (only those that set cpu or
// memory_mb; imports with size presets asked for). It returns a note per
// change.
func SnapToPresets(doc *ProjectFile, ps []SizePreset) []string {
	var notes []string
	snap := func(where string, m map[string]any, withMax bool) {
		cpu, okc := numField(m["cpu"])
		mem, okm := numField(m["memory_mb"])
		if !okc && !okm {
			return
		}
		memMax, _ := numField(m["memory_max_mb"])
		p, ok := NearestPreset(ps, cpu, mem)
		if !ok {
			return
		}
		if p.CPU < cpu || p.MemoryMB < mem {
			// Larger than every preset: kept rather than shrunk.
			notes = append(notes, fmt.Sprintf("%s: %d MHz / %d MB is larger than every size preset; kept", where, cpu, mem))
			return
		}
		m["cpu"], m["memory_mb"] = p.CPU, p.MemoryMB
		delete(m, "memory_max_mb")
		if withMax && p.MemoryMaxMB > 0 && memMax > mem {
			m["memory_max_mb"] = p.MemoryMaxMB
		}
		notes = append(notes, fmt.Sprintf("%s: size %s (%d MHz, %d MB)", where, p.Name, p.CPU, p.MemoryMB))
	}
	for _, env := range slices.Sorted(maps.Keys(doc.Environments)) {
		e := doc.Environments[env]
		for _, name := range slices.Sorted(maps.Keys(e.Apps)) {
			svcs, _ := e.Apps[name]["services"].([]any)
			for _, sv := range svcs {
				if m, ok := sv.(map[string]any); ok {
					snap(fmt.Sprintf("%s: app %s service %v", env, name, m["name"]), m, true)
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(e.Databases)) {
			snap(env+": database "+name, e.Databases[name], false)
		}
	}
	return notes
}

func numField(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n > 0
	case int64:
		return int(n), n > 0
	case float64:
		return int(n), n > 0
	}
	return 0, false
}
