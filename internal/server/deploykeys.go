package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/gitssh"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Git over SSH with per-app deploy keys (#832). The private key lives
// only in the build task group's variable (render.BuildSecretsPath, item
// render.SSHKeyItem), next to the build secrets and the pinned
// known_hosts; the API answers its public half and the host keys'
// fingerprints, never the private key.

// More items of the build group's variable: where the pinned known_hosts
// came from ("given": source.known_hosts, "first_fetch": the key the
// control plane saw first) and the host they are for.
const (
	sshPinnedItem     = "ssh-pinned"
	sshPinnedHostItem = "ssh-pinned-host"
	pinnedGiven       = "given"
	pinnedFirstFetch  = "first_fetch"
)

// sshItems are the items syncBuildSecrets keeps.
var sshItems = []string{render.SSHKeyItem, render.SSHKnownHostsItem, render.SSHKeyCreatedItem, sshPinnedItem, sshPinnedHostItem}

// gitSSHDial is the dialer of connections to git hosts: an opt-in class
// (private networks only when a cluster admin allows "gitops").
var gitSSHDial gitssh.Dial = optIn(outGitOps).Dialer(10 * time.Second)

func deployKeyComment(appID string) string { return "flotila-" + appID }

// syncDeployKey runs on every save of an app: an SSH source gets its
// deploy key once (kept across saves) and its given known_hosts pinned;
// pinned keys of another host or given ones taken away are dropped (the
// next fetch pins again); another source drops every SSH item.
func (s *Server) syncDeployKey(a *app.App) error {
	path := render.BuildSecretsPath(a.ID)
	if !a.Source.SSH() {
		return s.store.PatchVarItems(render.SystemNamespace, path, nil, sshItems, false)
	}
	r, err := app.ParseSSHRepo(a.Source.Repo)
	if err != nil {
		return err
	}
	cur, err := s.store.GetVar(render.SystemNamespace, path)
	if err != nil {
		return err
	}
	if cur[render.SSHKeyItem] == "" {
		if err := s.createDeployKey(path, deployKeyComment(a.ID)); err != nil {
			return err
		}
	}
	set := map[string]string{}
	var drop []string
	switch {
	case a.Source.KnownHosts != "":
		set[render.SSHKnownHostsItem], set[sshPinnedItem], set[sshPinnedHostItem] = a.Source.KnownHosts, pinnedGiven, r.KnownHostsName()
	case cur[sshPinnedItem] == pinnedGiven || cur[sshPinnedHostItem] != r.KnownHostsName():
		drop = []string{render.SSHKnownHostsItem, sshPinnedItem, sshPinnedHostItem}
	}
	return s.store.PatchVarItems(render.SystemNamespace, path, set, drop, false)
}

// createDeployKey stores a new deploy key only while the variable has
// none (check-and-set): two replicas saving or building the app at once
// keep one key, the one the user adds to the git host.
func (s *Server) createDeployKey(path, comment string) error {
	q := &api.QueryOptions{Namespace: render.SystemNamespace}
	w := &api.WriteOptions{Namespace: render.SystemNamespace}
	for range 5 {
		v, _, err := s.nomad.Variables().Peek(path, q)
		if err != nil {
			return err
		}
		if v != nil && v.Items[render.SSHKeyItem] != "" {
			return nil
		}
		priv, _, err := gitssh.GenerateKey(comment)
		if err != nil {
			return err
		}
		if v == nil {
			v = &api.Variable{Namespace: render.SystemNamespace, Path: path, Items: api.VariableItems{}}
		}
		v.Items[render.SSHKeyItem], v.Items[render.SSHKeyCreatedItem] = priv, time.Now().UTC().Format(time.RFC3339)
		if v.ModifyIndex == 0 {
			_, _, err = s.nomad.Variables().CheckedCreate(v, w)
		} else {
			_, _, err = s.nomad.Variables().CheckedUpdate(v, w)
		}
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return fmt.Errorf("the variable %s keeps changing; try again", path)
}

// pinError: the host key could not be pinned at the first fetch.
type pinError struct{ error }

func (e pinError) Unwrap() error { return e.error }

// pinHostKey pins the repository host's key when nothing is pinned yet
// (trust on first use): the control plane connects, takes the key the
// host presents and stores it as known_hosts; builds then check it
// strictly. force pins again (after the host's key changed on purpose).
func (s *Server) pinHostKey(ctx context.Context, a *app.App, force bool) (string, error) {
	if err := s.syncDeployKey(a); err != nil {
		return "", err
	}
	r, err := app.ParseSSHRepo(a.Source.Repo)
	if err != nil {
		return "", err
	}
	path := render.BuildSecretsPath(a.ID)
	cur, err := s.store.GetVar(render.SystemNamespace, path)
	if err != nil {
		return "", err
	}
	if cur[sshPinnedItem] == pinnedGiven {
		if force {
			return "", errors.New("the host keys come from source.known_hosts: change them there")
		}
		return cur[render.SSHKnownHostsItem], nil
	}
	if !force && cur[render.SSHKnownHostsItem] != "" {
		return cur[render.SSHKnownHostsItem], nil
	}
	line, err := gitssh.ScanHostKey(ctx, gitSSHDial, r)
	if err != nil {
		return "", pinError{fmt.Errorf("pinning the host key of %s: %w (set source.known_hosts from `ssh-keyscan %s`; a host on a private network needs a cluster admin to allow gitops under Hardening → Outbound requests)", r.KnownHostsName(), err, r.Host)}
	}
	if err := s.store.SetVarItems(render.SystemNamespace, path, map[string]string{
		render.SSHKnownHostsItem: line + "\n", sshPinnedItem: pinnedFirstFetch, sshPinnedHostItem: r.KnownHostsName(),
	}, false); err != nil {
		return "", err
	}
	return line + "\n", nil
}

// deployKeyView is GET /api/apps/{name}/deploy-key.
type deployKeyView struct {
	App  string `json:"app"`
	Repo string `json:"repo"`
	// SSH: the repository is an SSH address (else nothing below).
	SSH         bool   `json:"ssh"`
	User        string `json:"user,omitempty"`
	Host        string `json:"host,omitempty"` // as in known_hosts: host or [host]:port
	PublicKey   string `json:"public_key,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Created     string `json:"created,omitempty"`
	// Pinned: "given" (source.known_hosts), "first_fetch" or "" (the
	// next fetch pins the host's key).
	Pinned   string        `json:"pinned,omitempty"`
	HostKeys []app.HostKey `json:"host_keys,omitempty"`
}

func (s *Server) deployKeyOf(a *app.App) (deployKeyView, error) {
	v := deployKeyView{App: a.ID}
	if a.Source != nil {
		v.Repo = a.Source.Repo
	}
	if !a.Source.SSH() {
		return v, nil
	}
	v.SSH = true
	r, err := app.ParseSSHRepo(a.Source.Repo)
	if err != nil {
		return v, err
	}
	v.User, v.Host = r.User, r.KnownHostsName()
	cur, err := s.store.GetVar(render.SystemNamespace, render.BuildSecretsPath(a.ID))
	if err != nil {
		return v, err
	}
	if k := cur[render.SSHKeyItem]; k != "" {
		if v.PublicKey, v.Fingerprint, err = gitssh.PublicOf(k, deployKeyComment(a.ID)); err != nil {
			return v, err
		}
		v.Created = cur[render.SSHKeyCreatedItem]
	}
	if kh := cur[render.SSHKnownHostsItem]; kh != "" && cur[sshPinnedHostItem] == v.Host {
		v.Pinned = cur[sshPinnedItem]
		v.HostKeys, _ = app.ParseKnownHosts(kh)
	}
	return v, nil
}

func (s *Server) sshApp(w http.ResponseWriter, r *http.Request) (*app.App, bool) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return a, true
}

// getDeployKey: the app's deploy key (public half) and pinned host keys.
func (s *Server) getDeployKey(w http.ResponseWriter, r *http.Request) {
	a, ok := s.sshApp(w, r)
	if !ok {
		return
	}
	v, err := s.deployKeyOf(a)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// postDeployKey: {"action": "rotate"} (default) replaces the deploy key
// (the old one stops working once removed from the git host; add the new
// one first), "pin" pins the host's key again (after it changed on
// purpose; answers the new fingerprint for confirmation).
func (s *Server) postDeployKey(w http.ResponseWriter, r *http.Request) {
	a, ok := s.sshApp(w, r)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	if !a.Source.SSH() {
		httpErr(w, 409, errors.New("the app's repository is not an SSH address (git@host:org/repo.git)"))
		return
	}
	switch body.Action {
	case "", "rotate":
		priv, _, err := gitssh.GenerateKey(deployKeyComment(a.ID))
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := s.store.SetVarItems(render.SystemNamespace, render.BuildSecretsPath(a.ID), map[string]string{
			render.SSHKeyItem: priv, render.SSHKeyCreatedItem: time.Now().UTC().Format(time.RFC3339),
		}, false); err != nil {
			httpErr(w, 500, err)
			return
		}
	case "pin":
		if _, err := s.pinHostKey(r.Context(), a, true); err != nil {
			if _, ok := errors.AsType[pinError](err); ok {
				httpErr(w, 502, err)
			} else {
				httpErr(w, 409, err)
			}
			return
		}
	default:
		httpErr(w, 422, errors.New(`action: "rotate" or "pin"`))
		return
	}
	v, err := s.deployKeyOf(a)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// deployKeyBranches lists the SSH repository's branches with the deploy
// key (the branch picker of the source form), checking the pinned host
// key strictly; nothing pinned yet: 409.
func (s *Server) deployKeyBranches(w http.ResponseWriter, r *http.Request) {
	a, ok := s.sshApp(w, r)
	if !ok {
		return
	}
	if !a.Source.SSH() {
		httpErr(w, 409, errors.New("the app's repository is not an SSH address"))
		return
	}
	repo, err := app.ParseSSHRepo(a.Source.Repo)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	cur, err := s.store.GetVar(render.SystemNamespace, render.BuildSecretsPath(a.ID))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if cur[render.SSHKeyItem] == "" {
		httpErr(w, 409, errors.New("the app has no deploy key yet: save it"))
		return
	}
	if cur[render.SSHKnownHostsItem] == "" || cur[sshPinnedHostItem] != repo.KnownHostsName() {
		httpErr(w, 409, errors.New("the host key is not pinned yet: pin it (POST .../deploy-key {\"action\":\"pin\"}) or start a build"))
		return
	}
	refs, err := gitssh.ListRefs(r.Context(), gitSSHDial, repo, cur[render.SSHKeyItem], cur[render.SSHKnownHostsItem])
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	bs := gitssh.Branches(refs)
	slices.Sort(bs)
	if bs == nil {
		bs = []string{}
	}
	writeJSON(w, bs)
}
