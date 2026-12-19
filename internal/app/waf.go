package app

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// WAF is a web service's web application firewall at the edge
// (deploy/jobs/edge.nomad.hcl, coraza-caddy with the OWASP Core Rule
// Set): Mode "detect" only logs what the rules match, "block" answers
// 403 to requests whose anomaly score reaches the CRS threshold.
// Paranoia 1-4 is the CRS paranoia level (higher catches more and
// misfires more); Exclude removes rules by ID (false positives).
type WAF struct {
	Mode     string `json:"mode"`               // detect | block
	Paranoia int    `json:"paranoia,omitempty"` // 1-4, default 1
	Exclude  []int  `json:"exclude,omitempty"`  // CRS rule IDs
}

// WAFModes are the modes a WAF can run in.
var WAFModes = []string{"detect", "block"}

const maxWAFExclude = 100

// Level is Paranoia with the default.
func (w *WAF) Level() int {
	if w.Paranoia == 0 {
		return 1
	}
	return w.Paranoia
}

// ExcludeList is Exclude as the edge's meta value ("942100 920350").
func (w *WAF) ExcludeList() string {
	s := make([]string, len(w.Exclude))
	for i, id := range w.Exclude {
		s[i] = strconv.Itoa(id)
	}
	return strings.Join(s, " ")
}

func (sv *Service) validateWAF(pre string) []error {
	w := sv.WAF
	if w == nil {
		return nil
	}
	pre += "waf: "
	var errs []error
	w.Mode = strings.ToLower(strings.TrimSpace(w.Mode))
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	if !slices.Contains(WAFModes, w.Mode) {
		errs = append(errs, errors.New(pre+"mode: detect or block"))
	}
	if w.Paranoia < 0 || w.Paranoia > 4 {
		errs = append(errs, errors.New(pre+"paranoia: 1-4"))
	}
	if len(w.Exclude) > maxWAFExclude {
		errs = append(errs, fmt.Errorf(pre+"exclude: at most %d rules", maxWAFExclude))
	}
	for _, id := range w.Exclude {
		if id < 1 || id > 9999999 {
			errs = append(errs, fmt.Errorf(pre+"exclude: %d is not a rule ID", id))
		}
	}
	slices.Sort(w.Exclude)
	w.Exclude = slices.Compact(w.Exclude)
	return errs
}
