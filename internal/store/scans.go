package store

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Image scanning: Trivy runs in batch jobs in the system namespace; the
// results are kept per image (apps with the same image share them).
const (
	scanSettingsPath = "flotila/scans/settings"
	scanStatePath    = "flotila/scans/state"
	scanResultPrefix = "flotila/scans/images/"
	scanSBOMPrefix   = "flotila/scans/sbom/"
	scansLeasePath   = "flotila/scans/lease"

	// ScanVulnsMax vulnerabilities are kept per image (the most severe; the
	// counts cover all of them).
	ScanVulnsMax = 150
)

// Severities, most severe first.
var Severities = []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN"}

// SeverityRank: 0 for CRITICAL ... 4 for UNKNOWN (and anything else).
func SeverityRank(s string) int {
	for i, v := range Severities {
		if v == s {
			return i
		}
	}
	return len(Severities) - 1
}

// ScanSettings turn scanning on and set the deploy policy.
type ScanSettings struct {
	Enabled bool `json:"enabled"`
	// Image is the Trivy image ("" = the default).
	Image string `json:"image,omitempty"`
	// RescanHours: scanned images are scanned again after this (new
	// vulnerabilities are found in old images); default 24.
	RescanHours int `json:"rescan_hours,omitempty"`
	// BlockSeverity: deploying an image with a known vulnerability of this
	// severity or worse is refused ("" = never).
	BlockSeverity string `json:"block_severity,omitempty"`
	// IgnoreUnfixed: count only vulnerabilities with a fixed version.
	IgnoreUnfixed bool `json:"ignore_unfixed,omitempty"`
}

// Vuln is one vulnerability of a package in an image.
type Vuln struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"`
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Fixed     string `json:"fixed,omitempty"`
	Target    string `json:"target,omitempty"`
	Title     string `json:"title,omitempty"`
}

// ScanResult is the last scan of an image.
type ScanResult struct {
	Image   string         `json:"image"`
	Scanned time.Time      `json:"scanned"`
	Counts  map[string]int `json:"counts"`
	Vulns   []Vuln         `json:"vulns"`
	Error   string         `json:"error,omitempty"`
	// NewCritical: critical vulnerabilities this scan found that the one
	// before did not (notified once).
	NewCritical []string `json:"new_critical,omitempty"`
	// PackageCount: the packages the scan found (the SBOM); Packages
	// themselves are stored apart (ScanPackages), being larger.
	PackageCount int       `json:"packages,omitempty"`
	Packages     []Package `json:"-"`
}

// Package is one component of an image (its SBOM).
type Package struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	PURL     string   `json:"purl,omitempty"`
	Target   string   `json:"target,omitempty"`
	Licenses []string `json:"licenses,omitempty"`
}

// SBOM is an image's stored package list.
type SBOM struct {
	Image    string    `json:"image"`
	Scanned  time.Time `json:"scanned"`
	Packages []Package `json:"packages"`
	// Truncated: more packages than fit in a variable; the list is cut.
	Truncated bool `json:"truncated,omitempty"`
}

// sbomMax is the compressed size an SBOM may take in its variable.
const sbomMax = 48 << 10

// Worst is the most severe severity with a count ("" = none).
func (r *ScanResult) Worst() string {
	for _, s := range Severities[:4] {
		if r.Counts[s] > 0 {
			return s
		}
	}
	return ""
}

// ScanState is the scan job in flight and the images asked for now.
type ScanState struct {
	Job       string    `json:"job,omitempty"`
	Images    []string  `json:"images,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Requested []string  `json:"requested,omitempty"` // scan these next, whatever their age
}

func scanKey(image string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(image)))
	return hex.EncodeToString(h[:16])
}

func (s *Store) ScanSettings() (*ScanSettings, error) {
	v, _, err := s.c.Variables().Peek(scanSettingsPath, Stale)
	st := &ScanSettings{}
	if err != nil || v == nil {
		return st, err
	}
	return st, json.Unmarshal([]byte(v.Items["settings"]), st)
}

func (s *Store) PutScanSettings(st *ScanSettings) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: scanSettingsPath, Items: api.VariableItems{"settings": string(b)}}, nil)
	return err
}

func (s *Store) ScanResult(image string) (*ScanResult, error) {
	v, _, err := s.c.Variables().Peek(scanResultPrefix+scanKey(image), Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var r ScanResult
	return &r, json.Unmarshal([]byte(v.Items["result"]), &r)
}

// PutScanResult stores a result, and its packages when it has them (a
// result without keeps the stored ones).
func (s *Store) PutScanResult(r *ScanResult) error {
	if r.Packages != nil {
		r.PackageCount = max(r.PackageCount, len(r.Packages))
		if err := s.putSBOM(&SBOM{Image: r.Image, Scanned: r.Scanned, Packages: r.Packages}); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(r)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: scanResultPrefix + scanKey(r.Image), Items: api.VariableItems{"result": string(b)}}, nil)
	return err
}

func (s *Store) putSBOM(sb *SBOM) error {
	for {
		enc, err := packSBOM(sb)
		if err != nil {
			return err
		}
		if len(enc) <= sbomMax || len(sb.Packages) < 2 {
			_, _, err = s.c.Variables().Create(&api.Variable{Path: scanSBOMPrefix + scanKey(sb.Image), Items: api.VariableItems{"sbom": enc}}, nil)
			return err
		}
		sb.Packages, sb.Truncated = sb.Packages[:len(sb.Packages)*3/4], true
	}
}

// packSBOM is the SBOM as base64 of gzipped JSON.
func packSBOM(sb *SBOM) (string, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(sb); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func unpackSBOM(enc string) (*SBOM, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var sb SBOM
	return &sb, json.NewDecoder(io.LimitReader(zr, 64<<20)).Decode(&sb)
}

// ScanPackages returns the stored SBOM of an image.
func (s *Store) ScanPackages(image string) (*SBOM, error) {
	v, _, err := s.c.Variables().Peek(scanSBOMPrefix+scanKey(image), Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return unpackSBOM(v.Items["sbom"])
}

// ListScanResults returns every stored result.
func (s *Store) ListScanResults() ([]*ScanResult, error) {
	metas, _, err := s.c.Variables().PrefixList(scanResultPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*ScanResult{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var r ScanResult
		if json.Unmarshal([]byte(v.Items["result"]), &r) == nil {
			out = append(out, &r)
		}
	}
	return out, nil
}

func (s *Store) DeleteScanResult(image string) error {
	s.c.Variables().Delete(scanSBOMPrefix+scanKey(image), nil)
	_, err := s.c.Variables().Delete(scanResultPrefix+scanKey(image), nil)
	return err
}

// ScanState returns the state and its modify index.
func (s *Store) ScanState() (*ScanState, uint64, error) {
	v, _, err := s.c.Variables().Peek(scanStatePath, nil)
	st := &ScanState{}
	if err != nil || v == nil {
		return st, 0, err
	}
	return st, v.ModifyIndex, json.Unmarshal([]byte(v.Items["state"]), st)
}

// PutScanState writes the state if nobody wrote since idx.
func (s *Store) PutScanState(st *ScanState, idx uint64) error {
	b, _ := json.Marshal(st)
	return s.checkedPut(&api.Variable{Path: scanStatePath, ModifyIndex: idx, Items: api.VariableItems{"state": string(b)}})
}

// TakeScansLease makes owner the replica that runs the scans.
func (s *Store) TakeScansLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(scansLeasePath, owner, now, until)
}
