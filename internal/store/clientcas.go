package store

// Client certificate authorities (app.ClientAuth, server/clientauth.go)
// for the edge: the caddy task's own variable, which only that task reads
// (workload identity: nomad/jobs/<job>/<group>/<task>), apart from the
// uploaded certificates' (EdgeCertsPath) so the two never share a size
// limit:
//
//	nomad/jobs/flotila-edge/caddy/caddy (namespace default)
//	  ca_<hash>    the CA set: base64 DER certificates separated by spaces
//	  refs_<hash>  the apps using it, separated by spaces
//
// A set used by several apps is kept once and goes with its last user.
// Every change is one check-and-set write of the whole variable.

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// EdgeClientCAsPath is the caddy task's variable of the edge job.
const EdgeClientCAsPath = "nomad/jobs/flotila-edge/caddy/caddy"

// ErrClientCAsFull: the cluster's CA sets would not fit the variable.
var ErrClientCAsFull = errors.New("no room for client certificate CAs")

// ClientCASets maps each CA set's hash to the apps that use it.
func (s *Store) ClientCASets() (map[string][]string, error) {
	v, _, err := s.c.Variables().Peek(EdgeClientCAsPath, &api.QueryOptions{Namespace: "default", AllowStale: true})
	if err != nil || v == nil {
		return map[string][]string{}, err
	}
	out := map[string][]string{}
	for k, x := range v.Items {
		if h, ok := strings.CutPrefix(k, "refs_"); ok {
			out[h] = strings.Fields(x)
		}
	}
	return out, nil
}

// SetClientCAs records the CA sets an app uses now (hash → base64 DER;
// empty: none) and drops the sets nobody uses any more, in one
// check-and-set write (retried when the variable changed meanwhile).
func (s *Store) SetClientCAs(appID string, sets map[string]string) error {
	return s.updateClientCAs(appID, sets, false)
}

// AddClientCAs adds CA sets for an app and keeps the ones it has (a save
// on its way: the running job still names those).
func (s *Store) AddClientCAs(appID string, sets map[string]string) error {
	if len(sets) == 0 {
		return nil
	}
	return s.updateClientCAs(appID, sets, true)
}

func (s *Store) updateClientCAs(appID string, sets map[string]string, keep bool) error {
	w := &api.WriteOptions{Namespace: "default"}
	for range 5 {
		v, _, err := s.c.Variables().Peek(EdgeClientCAsPath, &api.QueryOptions{Namespace: "default"})
		if err != nil {
			return err
		}
		items := map[string]string{}
		if v != nil {
			items = v.Items
		}
		next, err := nextClientCAs(items, appID, sets, keep)
		if err != nil {
			return err
		}
		switch {
		case v == nil && len(next) == 0, v != nil && maps.Equal(next, items):
			return nil
		case v == nil:
			_, _, err = s.c.Variables().CheckedCreate(&api.Variable{Namespace: "default", Path: EdgeClientCAsPath, Items: next}, w)
		case len(next) == 0:
			_, err = s.c.Variables().CheckedDelete(EdgeClientCAsPath, v.ModifyIndex, w)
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
	return errors.New("client certificate CAs changed meanwhile")
}

// nextClientCAs is the variable's items after appID's sets became sets
// (keep: sets were added to the ones appID has).
func nextClientCAs(items map[string]string, appID string, sets map[string]string, keep bool) (map[string]string, error) {
	next := map[string]string{}
	for k, x := range items {
		h, ok := strings.CutPrefix(k, "refs_")
		if !ok {
			continue
		}
		refs := strings.Fields(x)
		had := slices.Contains(refs, appID)
		refs = slices.DeleteFunc(refs, func(r string) bool { return r == appID })
		if _, ok := sets[h]; ok || keep && had {
			refs = append(refs, appID)
		}
		if len(refs) > 0 && items["ca_"+h] != "" {
			slices.Sort(refs)
			next["refs_"+h] = strings.Join(refs, " ")
			next["ca_"+h] = items["ca_"+h]
		}
	}
	size := 0
	for k, x := range next {
		if strings.HasPrefix(k, "ca_") {
			size += len(x)
		}
	}
	for h, der := range sets {
		if _, ok := next["ca_"+h]; ok {
			continue
		}
		if size += len(der); size > app.ClientCAsMaxBytes {
			return nil, fmt.Errorf("%w: the cluster's client certificate CAs take %d KiB of %d KiB (one Nomad variable); use fewer or shared CAs",
				ErrClientCAsFull, (size-len(der))>>10, app.ClientCAsMaxBytes>>10)
		}
		next["ca_"+h] = der
		next["refs_"+h] = appID
	}
	return next, nil
}
