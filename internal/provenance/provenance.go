// Package provenance writes and reads SLSA v1 provenance of the images
// flotila builds: an in-toto Statement v1 whose subject is the image's
// manifest digest and whose predicate (https://slsa.dev/provenance/v1)
// names the source (repository, ref, commit), the builder (Dockerfile,
// Railpack or a static site) with the digest of its input (the Dockerfile
// or Railpack's plan), the names of the build arguments and secrets
// (never their values), the platforms and the build's times. The
// statement is stored as a cosign attestation (package cosign).
package provenance

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// PredicateType is SLSA provenance v1.
	PredicateType = "https://slsa.dev/provenance/v1"
	// BuildType describes how flotila builds (the external parameters).
	BuildType = "https://flotila.dev/provenance/build/v1"
	// BuilderID names flotila's build service.
	BuilderID = "https://flotila.dev/builder"
	// StatementType is the in-toto Statement v1 _type.
	StatementType = "https://in-toto.io/Statement/v1"
)

// Input is what is known of a build.
type Input struct {
	// Image is the image's repository (host/name, no tag); Digest its
	// manifest (or index) digest.
	Image  string
	Digest string
	// Tag: the build's tag of the image.
	Tag string
	// App, Project, Environment, Build: the app the build is for and the
	// build's ID.
	App, Project, Environment, Build string
	// Repository (https URL), Ref (the ref asked for) and Commit (the
	// SHA built); an uploaded source has Upload set and no repository.
	Repository, Ref, Commit string
	Upload                  bool
	// Builder: dockerfile, railpack or static; Dockerfile and Context its
	// paths in the repository.
	Builder, Dockerfile, Context string
	// InputDigest: sha256 (hex) of the Dockerfile or Railpack plan the
	// build used, as the build printed it.
	InputDigest string
	// BuildArgs and BuildSecrets: names only.
	BuildArgs, BuildSecrets []string
	Platforms               []string
	// Cache: registry, fresh or off.
	Cache string
	// BuildKit: the digests of BuildKit's own attestation manifests
	// (its provenance) in the image index, when it made them.
	BuildKit []string
	// Version: flotila's.
	Version           string
	Started, Finished time.Time
}

// Statement is an in-toto Statement v1 with a SLSA v1 predicate.
type Statement struct {
	Type          string    `json:"_type"`
	Subject       []Subject `json:"subject"`
	PredicateType string    `json:"predicateType"`
	Predicate     Predicate `json:"predicate"`
}

// Subject is an artifact the statement is about.
type Subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// Predicate is SLSA provenance v1.
type Predicate struct {
	BuildDefinition BuildDefinition `json:"buildDefinition"`
	RunDetails      RunDetails      `json:"runDetails"`
}

// BuildDefinition: what was built and how.
type BuildDefinition struct {
	BuildType            string               `json:"buildType"`
	ExternalParameters   ExternalParameters   `json:"externalParameters"`
	InternalParameters   map[string]string    `json:"internalParameters,omitempty"`
	ResolvedDependencies []ResourceDescriptor `json:"resolvedDependencies,omitempty"`
}

// ExternalParameters are the build's inputs a user controls.
type ExternalParameters struct {
	Source       Source   `json:"source"`
	Builder      string   `json:"builder"`
	Dockerfile   string   `json:"dockerfile,omitempty"`
	Context      string   `json:"context,omitempty"`
	BuildArgs    []string `json:"buildArgs,omitempty"`
	BuildSecrets []string `json:"buildSecrets,omitempty"`
	Platforms    []string `json:"platforms,omitempty"`
	Cache        string   `json:"cache,omitempty"`
}

// Source is the repository and ref built (or an upload).
type Source struct {
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
	Upload     bool   `json:"upload,omitempty"`
}

// ResourceDescriptor is an artifact a build used or made.
type ResourceDescriptor struct {
	URI       string            `json:"uri,omitempty"`
	Name      string            `json:"name,omitempty"`
	Digest    map[string]string `json:"digest,omitempty"`
	MediaType string            `json:"mediaType,omitempty"`
}

// RunDetails: who ran the build and when.
type RunDetails struct {
	Builder    Builder              `json:"builder"`
	Metadata   Metadata             `json:"metadata"`
	Byproducts []ResourceDescriptor `json:"byproducts,omitempty"`
}

// Builder is the build platform.
type Builder struct {
	ID      string            `json:"id"`
	Version map[string]string `json:"version,omitempty"`
}

// Metadata of a run.
type Metadata struct {
	InvocationID string     `json:"invocationId,omitempty"`
	StartedOn    *time.Time `json:"startedOn,omitempty"`
	FinishedOn   *time.Time `json:"finishedOn,omitempty"`
}

// BuildKitVersion is the BuildKit image builds run in (render.BuildJob).
var BuildKitVersion = "v0.18.2"

// Make builds the statement for a build.
func Make(in Input) (*Statement, error) {
	hexd, ok := strings.CutPrefix(in.Digest, "sha256:")
	if !ok || len(hexd) != 64 {
		return nil, fmt.Errorf("provenance: digest %q", in.Digest)
	}
	if in.Image == "" || in.Build == "" {
		return nil, errors.New("provenance: image and build")
	}
	repo := cleanRepo(in.Repository)
	ext := ExternalParameters{
		Source:       Source{Repository: repo, Ref: in.Ref, Upload: in.Upload},
		Builder:      in.Builder,
		Context:      in.Context,
		BuildArgs:    sorted(in.BuildArgs),
		BuildSecrets: sorted(in.BuildSecrets),
		Platforms:    in.Platforms,
		Cache:        in.Cache,
	}
	if in.Builder == "dockerfile" {
		ext.Dockerfile = in.Dockerfile
	}
	st := &Statement{
		Type:          StatementType,
		Subject:       []Subject{{Name: in.Image, Digest: map[string]string{"sha256": hexd}}},
		PredicateType: PredicateType,
	}
	p := &st.Predicate
	p.BuildDefinition = BuildDefinition{
		BuildType:          BuildType,
		ExternalParameters: ext,
		InternalParameters: map[string]string{"app": in.App, "project": in.Project, "environment": in.Environment, "tag": in.Tag},
	}
	if repo != "" && in.Commit != "" {
		uri := "git+" + repo
		if in.Ref != "" && in.Ref != in.Commit {
			uri += "@" + in.Ref
		}
		p.BuildDefinition.ResolvedDependencies = append(p.BuildDefinition.ResolvedDependencies,
			ResourceDescriptor{URI: uri, Digest: map[string]string{"gitCommit": in.Commit}})
	}
	if in.InputDigest != "" {
		name := "Dockerfile"
		switch in.Builder {
		case "railpack":
			name = "railpack-plan.json"
		case "static":
			name = "Dockerfile (static site)"
		}
		p.BuildDefinition.ResolvedDependencies = append(p.BuildDefinition.ResolvedDependencies,
			ResourceDescriptor{Name: name, Digest: map[string]string{"sha256": in.InputDigest}})
	}
	p.RunDetails.Builder = Builder{ID: BuilderID, Version: map[string]string{"flotila": in.Version, "buildkit": BuildKitVersion}}
	p.RunDetails.Metadata.InvocationID = in.Build
	if !in.Started.IsZero() {
		t := in.Started.UTC().Truncate(time.Second)
		p.RunDetails.Metadata.StartedOn = &t
	}
	if !in.Finished.IsZero() {
		t := in.Finished.UTC().Truncate(time.Second)
		p.RunDetails.Metadata.FinishedOn = &t
	}
	for _, bk := range in.BuildKit {
		if d, ok := strings.CutPrefix(bk, "sha256:"); ok {
			p.RunDetails.Byproducts = append(p.RunDetails.Byproducts, ResourceDescriptor{Name: "buildkit-attestation",
				Digest: map[string]string{"sha256": d}, MediaType: "application/vnd.oci.image.manifest.v1+json"})
		}
	}
	return st, nil
}

// cleanRepo drops credentials, query and fragment from a repository URL.
func cleanRepo(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return strings.TrimSuffix(u.String(), "/")
}

func sorted(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	out := slices.Clone(s)
	slices.Sort(out)
	return slices.Compact(out)
}

// Parse reads a statement, checking its types.
func Parse(b []byte) (*Statement, error) {
	var st Statement
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("provenance: %w", err)
	}
	if st.Type != StatementType || st.PredicateType != PredicateType {
		return nil, fmt.Errorf("provenance: not a SLSA v1 statement (%s)", st.PredicateType)
	}
	return &st, nil
}

// Summary is what the UI and API show of a statement.
type Summary struct {
	Subject      string     `json:"subject"`
	Digest       string     `json:"digest"`
	BuilderID    string     `json:"builder_id"`
	BuildType    string     `json:"build_type"`
	Build        string     `json:"build,omitempty"`
	Repository   string     `json:"repository,omitempty"`
	Ref          string     `json:"ref,omitempty"`
	Commit       string     `json:"commit,omitempty"`
	Upload       bool       `json:"upload,omitempty"`
	Builder      string     `json:"builder,omitempty"`
	Dockerfile   string     `json:"dockerfile,omitempty"`
	InputName    string     `json:"input_name,omitempty"`
	InputDigest  string     `json:"input_digest,omitempty"`
	BuildArgs    []string   `json:"build_args,omitempty"`
	BuildSecrets []string   `json:"build_secrets,omitempty"`
	Platforms    []string   `json:"platforms,omitempty"`
	BuildKit     []string   `json:"buildkit_attestations,omitempty"`
	Version      string     `json:"flotila_version,omitempty"`
	Started      *time.Time `json:"started,omitempty"`
	Finished     *time.Time `json:"finished,omitempty"`
}

// Summarize reads the statement's main facts.
func (st *Statement) Summarize() Summary {
	s := Summary{BuilderID: st.Predicate.RunDetails.Builder.ID, BuildType: st.Predicate.BuildDefinition.BuildType}
	if len(st.Subject) > 0 {
		s.Subject = st.Subject[0].Name
		if d := st.Subject[0].Digest["sha256"]; d != "" {
			s.Digest = "sha256:" + d
		}
	}
	e := st.Predicate.BuildDefinition.ExternalParameters
	s.Repository, s.Ref, s.Upload = e.Source.Repository, e.Source.Ref, e.Source.Upload
	s.Builder, s.Dockerfile, s.BuildArgs, s.BuildSecrets, s.Platforms = e.Builder, e.Dockerfile, e.BuildArgs, e.BuildSecrets, e.Platforms
	for _, d := range st.Predicate.BuildDefinition.ResolvedDependencies {
		if c := d.Digest["gitCommit"]; c != "" && s.Commit == "" {
			s.Commit = c
		} else if h := d.Digest["sha256"]; h != "" && s.InputDigest == "" {
			s.InputName, s.InputDigest = d.Name, "sha256:"+h
		}
	}
	r := st.Predicate.RunDetails
	s.Build, s.Started, s.Finished = r.Metadata.InvocationID, r.Metadata.StartedOn, r.Metadata.FinishedOn
	s.Version = r.Builder.Version["flotila"]
	for _, b := range r.Byproducts {
		if b.Name == "buildkit-attestation" && b.Digest["sha256"] != "" {
			s.BuildKit = append(s.BuildKit, "sha256:"+b.Digest["sha256"])
		}
	}
	return s
}
