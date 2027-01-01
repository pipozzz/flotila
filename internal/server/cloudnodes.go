package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

// Client nodes flotila makes by hand in a cloud account (the Cluster page's
// Add node): the machine is created in the cluster's private network and runs
// bootstrap.sh's join at its first boot, as an autoscaling group's do. A
// record keeps which machine it is, so removing the node deletes it.

// Label and name prefix of these machines in the account; no autoscaling
// group may have the name, so the autoscaler never touches them.
const nodeCloudGroup = "flotila-node"

var (
	forNodes      = cloudUse{nodeCloudGroup, 2, 2}
	machineNameRe = regexp.MustCompile(`^` + nodeCloudGroup + `-[0-9a-f]{6}$`)
)

// machineView is a machine whose node has not joined.
type machineView struct {
	store.NodeMachine
	// Late: it should have joined by now.
	Late bool `json:"late"`
}

// GET /api/cluster/clouds/{name} (admin): where and of what size the cloud
// account can make a node for this cluster.
func (s *Server) nodeCloudOffer(w http.ResponseWriter, r *http.Request) { s.cloudOffer(w, r, forNodes) }

// createNode: POST /api/cluster/nodes {cloud, location, type, pool, edge}
// makes a machine that joins the cluster as a client node.
func (s *Server) createNode(w http.ResponseWriter, r *http.Request) {
	var b struct {
		storageCloudChoice
		Pool string `json:"pool"`
		Edge bool   `json:"edge"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Pool == "" {
		b.Pool = "default"
	}
	if !poolNameRe.MatchString(b.Pool) || b.Pool == "all" {
		httpErr(w, 422, errors.New("pool: letters, digits, - and _ (not all)"))
		return
	}
	a, err := s.store.GetCloud(b.Cloud)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 422, fmt.Errorf("cloud: no cloud account %q", b.Cloud))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	js, err := s.store.ClusterJoin()
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 409, errNoJoin)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	cluster, err := s.clusterServers()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	// Not cut off by a closed browser: a machine must not be left unrecorded.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	cl := storageCloudOf(a, forNodes)
	o, err := cl.offer(ctx, cluster)
	if err == nil {
		err = o.check(b.storageCloudChoice)
	}
	if err != nil {
		storageCloudErr(w, a, err)
		return
	}
	rnd := make([]byte, 3)
	rand.Read(rnd)
	name := nodeCloudGroup + "-" + hex.EncodeToString(rnd)
	now := time.Now()
	// Both credentials are for this name only and live as long as it may take.
	ttl := joinTimeout + 10*time.Minute
	token, _, err := joinCredential(js, name, ttl, now)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	intro, _, err := s.nomad.ACLIdentity().CreateClientIntroductionToken(&api.ACLIdentityClientIntroductionTokenRequest{TTL: ttl, NodeName: name, NodePool: b.Pool}, nil)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("introduction token: %w", err))
		return
	}
	ud := nodeUserData(js, cluster[0], token, intro.JWT, b.Pool, b.Edge)
	m, err := cl.create(ctx, name, ud, o, b.storageCloudChoice)
	if err != nil {
		storageCloudErr(w, a, redactSecretsAPI(err, ud, token, intro.JWT, a.Token))
		return
	}
	rec := store.NodeMachine{Name: name, Cloud: a.Name, Provider: a.Provider, ID: m.ID, Type: b.Type, Location: b.Location,
		Pool: b.Pool, Edge: b.Edge, By: who(r).Name, At: now.UTC()}
	if err := s.store.PutMachine(&rec); err != nil {
		note := "the server was deleted again"
		if derr := s.deleteMachine(ctx, &rec); derr != nil {
			slog.Error("cluster: deleting an unused machine", "machine", name, "id", m.ID, "err", redactSecrets(derr, a.Token))
			note = fmt.Sprintf("delete the server %s in %s yourself: that failed, too", name, a.Name)
		}
		httpErr(w, 502, fmt.Errorf("%w; %s", err, note))
		return
	}
	slog.Info("cluster: node's machine made", "node", name, "cloud", a.Name, "type", b.Type, "location", b.Location, "by", rec.By)
	writeJSON(w, rec)
}

// nodeUserData is what the machine runs at its first boot. Its private
// network may be there later than the machine, and apt may be busy:
// bootstrap.sh is safe to repeat.
func nodeUserData(js store.JoinSettings, joinIP, token, intro, pool string, edge bool) string {
	args := "--join " + shQuote(joinIP) + " --join-token " + shQuote(token) + " --pin " + shQuote(js.Pin) +
		" --intro-token " + shQuote(intro) + " --client --node-pool " + shQuote(pool)
	if !edge {
		args += " --no-edge"
	}
	return "#!/bin/sh\n# flotila: join this server to the cluster.\nexec >>/var/log/flotila-join.log 2>&1\n" +
		"f=/root/flotila-bootstrap.sh\ni=0\nwhile [ $i -lt 20 ]; do\n\ti=$((i + 1))\n" +
		"\tcurl -fsSL --retry 5 " + shQuote(js.Script) + " -o $f && sh $f " + args + " && rm -f $f && exit 0\n\tsleep 15\ndone\nexit 1\n"
}

// deleteMachine deletes the cloud server; one already gone is not an error.
func (s *Server) deleteMachine(ctx context.Context, m *store.NodeMachine) error {
	a, err := s.store.GetCloud(m.Cloud)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("the cloud account %s is gone", m.Cloud)
	} else if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := storageCloudOf(a, forNodes).remove(ctx, m.ID); err != nil {
		return fmt.Errorf("deleting the server %s in %s: %w", m.Name, m.Cloud, redactSecrets(err, a.Token))
	}
	return nil
}

// removeMachine: DELETE /api/cluster/machines/{name} gives up on a machine
// whose node never joined.
func (s *Server) removeMachine(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !machineNameRe.MatchString(name) {
		httpErr(w, 404, errors.New("no such machine"))
		return
	}
	m, err := s.store.GetMachine(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such machine"))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	nodes, _, err := s.nomad.Nodes().List(nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for _, n := range nodes {
		if n.Name == name {
			httpErr(w, 409, fmt.Errorf("%s has joined: remove the node", name))
			return
		}
	}
	if err := s.deleteMachine(r.Context(), m); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.store.DeleteMachine(name); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// nodeMachine is the machine flotila made for a node, nil: none.
func (s *Server) nodeMachine(n *api.Node) (*store.NodeMachine, error) {
	if !machineNameRe.MatchString(n.Name) {
		return nil, nil
	}
	m, err := s.store.GetMachine(n.Name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	return m, err
}

// machineInUse answers why a node's machine must not be deleted now; volumes
// alone may be given up with force.
func (s *Server) machineInUse(ctx context.Context, n *api.Node, force bool) (int, error) {
	if !nodeDown(n.Status) {
		if n.SchedulingEligibility == api.NodeSchedulingEligible {
			return 409, fmt.Errorf("node %s takes instances: drain it first", n.Name)
		}
		allocs, _, err := s.nomad.Nodes().Allocations(n.ID, (&api.QueryOptions{}).WithContext(ctx))
		if err != nil {
			return 502, err
		}
		left := 0
		for _, a := range allocs {
			if a.DesiredStatus != "run" || a.ClientStatus != "running" && a.ClientStatus != "pending" {
				continue
			}
			// The edge and the collectors run on every node and stay in a drain.
			if a.Job == nil || a.Job.Type == nil || *a.Job.Type != api.JobTypeSystem && *a.Job.Type != api.JobTypeSysbatch {
				left++
			}
		}
		if left > 0 {
			return 409, fmt.Errorf("node %s still runs %d instances: wait for its drain to finish", n.Name, left)
		}
	}
	if force {
		return 0, nil
	}
	vols, err := s.nodeVolumes(ctx)
	if err != nil {
		return 502, err
	}
	if v := vols[n.ID]; v > 0 {
		return 409, fmt.Errorf("node %s holds %d volumes, and its machine would be deleted with their data: move the add-ons and apps away first, or repeat with ?force=true to lose the data", n.Name, v)
	}
	return 0, nil
}
