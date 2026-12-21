package store

// Uploaded TLS certificates (server/certs.go) live in one variable the
// edge's caddy group reads (workload identity: nomad/jobs/<job>/<group>),
// so no other job and not even the edge's probe group sees the keys:
//
//	nomad/jobs/flotila-edge/caddy (namespace default)
//	  cert_<slot>  the PEM chain and key, rendered to secrets/certs/<slot>.pem
//	  meta_<slot>  the certificate's facts (app.Certificate, JSON)
//	  sites        "<domain>=<slot> ..." the names the edge serves them for
//
// The edge job has a fixed number of file templates (EdgeCertSlots), so a
// certificate takes a free slot. Every change is one check-and-set write
// of the whole variable, sites recomputed from the metas in it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// EdgeCertsPath is the caddy group's variable of the edge job.
const EdgeCertsPath = "nomad/jobs/flotila-edge/caddy"

// EdgeCertSlots is how many certificate files the edge job renders (its
// dynamic "template" block's range in deploy/jobs/edge.nomad.hcl).
const EdgeCertSlots = 16

var errCertsCAS = errors.New("certificates changed meanwhile")

// Certificates lists the uploaded certificates (project "" = all), by slot.
func (s *Store) Certificates(project string) ([]*app.Certificate, error) {
	v, _, err := s.c.Variables().Peek(EdgeCertsPath, &api.QueryOptions{Namespace: "default", AllowStale: true})
	if err != nil || v == nil {
		return []*app.Certificate{}, err
	}
	out := []*app.Certificate{}
	for _, c := range certMetas(v.Items) {
		if project == "" || c.Project == project {
			out = append(out, c)
		}
	}
	return out, nil
}

func certMetas(items map[string]string) []*app.Certificate {
	var out []*app.Certificate
	for k, j := range items {
		n, ok := strings.CutPrefix(k, "meta_")
		if !ok {
			continue
		}
		var c app.Certificate
		if json.Unmarshal([]byte(j), &c) != nil {
			continue
		}
		c.Slot, _ = strconv.Atoi(n)
		out = append(out, &c)
	}
	slices.SortFunc(out, func(a, b *app.Certificate) int { return a.Slot - b.Slot })
	return out
}

// EdgeCertSites is the variable's sites item for these certificates.
func EdgeCertSites(certs []*app.Certificate) string {
	sites := app.CertSites(certs)
	var out []string
	for d, c := range sites {
		out = append(out, fmt.Sprintf("%s=%d", d, c.Slot))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// UpdateCertificates changes the certificates in one check-and-set write:
// fn gets the current ones and the bundles by slot, and returns them as
// they should be (nil bundle: unchanged). Retried when the variable
// changed meanwhile.
func (s *Store) UpdateCertificates(fn func(certs []*app.Certificate, size int) ([]*app.Certificate, map[int][]byte, error)) error {
	w := &api.WriteOptions{Namespace: "default"}
	for range 5 {
		v, _, err := s.c.Variables().Peek(EdgeCertsPath, &api.QueryOptions{Namespace: "default"})
		if err != nil {
			return err
		}
		items := map[string]string{}
		if v != nil {
			items = v.Items
		}
		size := 0
		for k, x := range items {
			if strings.HasPrefix(k, "cert_") {
				size += len(x)
			}
		}
		certs, bundles, err := fn(certMetas(items), size)
		if err != nil {
			return err
		}
		next := api.VariableItems{}
		for _, c := range certs {
			key := "cert_" + strconv.Itoa(c.Slot)
			if b, ok := bundles[c.Slot]; ok {
				next[key] = string(b)
			} else if old, ok := items[key]; ok {
				next[key] = old
			} else {
				return fmt.Errorf("certificate %s: no chain and key for slot %d", c.ID, c.Slot)
			}
			j, _ := json.Marshal(c)
			next["meta_"+strconv.Itoa(c.Slot)] = string(j)
		}
		if len(certs) > 0 {
			next["sites"] = EdgeCertSites(certs)
		}
		switch {
		case v == nil && len(next) == 0, v != nil && maps.Equal(map[string]string(next), items):
			return nil
		case v == nil:
			_, _, err = s.c.Variables().CheckedCreate(&api.Variable{Namespace: "default", Path: EdgeCertsPath, Items: next}, w)
		case len(next) == 0:
			_, err = s.c.Variables().CheckedDelete(EdgeCertsPath, v.ModifyIndex, w)
		default:
			v.Items = next
			_, _, err = s.c.Variables().CheckedUpdate(v, w)
		}
		var cas api.ErrCASConflict
		if errors.As(err, &cas) {
			continue
		}
		return err
	}
	return errCertsCAS
}
