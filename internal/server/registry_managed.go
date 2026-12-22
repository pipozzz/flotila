package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/store"
	"golang.org/x/crypto/bcrypt"
)

// The managed build registry (zot, deploy/jobs/registry.nomad.hcl): flotila
// writes its storage settings and two generated logins into the job's
// variable: "flotila" pushes (builds, the control plane's retention and
// signatures) and "flotila-pull" only reads (the registry credentials
// nodes, watches and scans pull with, copied into every app task). Builds
// push to the registry's private address (bootstrap.sh: the first node's
// private IP, port 5000, plain HTTP inside the cluster's network) or else
// to its domain (HTTPS through the edge), unless FLOTILA_REGISTRY says
// otherwise.

const (
	managedRegistryPath = "flotila/registry/managed"
	registryVarPath     = "nomad/jobs/flotila-registry"
	registryUser        = "flotila"
	registryPullUser    = "flotila-pull"
)

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{1,5})?$`)

// registryAddrRe: a private IPv4 address and port (validPrivateAddr checks
// the range).
var registryAddrRe = regexp.MustCompile(`^([0-9]{1,3}\.){3}[0-9]{1,3}:[0-9]{1,5}$`)

// errNoRegistry answers builds while there is nowhere to push.
var errNoRegistry = errors.New("builds are off: no build registry. An admin installs it on the Components page (Build registry), or re-runs bootstrap.sh without --no-registry; or set FLOTILA_REGISTRY")

type managedRegistry struct {
	Domain   string `json:"domain"`
	Username string `json:"username"`
	Password string `json:"password"`
	// Address: the private IP:port builds push to and nodes pull from over
	// plain HTTP (written by install.sh); it wins over Domain.
	Address string `json:"address,omitempty"`
	// The read-only login nodes and app tasks pull with.
	PullUsername string `json:"pull_username,omitempty"`
	PullPassword string `json:"pull_password,omitempty"`
	// Install: install.sh asked for the job; the setup loop registers it
	// once and clears this (a removal on the Components page sticks).
	Install bool `json:"install,omitempty"`
}

// Host is where builds push and nodes pull ("" = nowhere yet).
func (m *managedRegistry) Host() string {
	if m == nil {
		return ""
	}
	if m.Address != "" {
		return m.Address
	}
	return m.Domain
}

// validPrivateAddr: an IPv4 address in a private range (RFC 1918 or
// CGNAT, which VPNs like Tailscale use) with a port; plain HTTP is only
// for the cluster's own network.
func validPrivateAddr(a string) error {
	if !registryAddrRe.MatchString(a) {
		return errors.New("address: a private IPv4 address and port, e.g. 10.0.0.2:5000")
	}
	h, p, _ := strings.Cut(a, ":")
	ip, err := netip.ParseAddr(h)
	port, _ := strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("address: a private IPv4 address and port, e.g. 10.0.0.2:5000")
	}
	if !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return errors.New("address: must be a private address (10/8, 172.16/12, 192.168/16, 100.64/10): the registry speaks plain HTTP there")
	}
	return nil
}

// checkRegistryVars: the registry job needs a domain or the private
// address, and that address is the one builds push to (the record
// install.sh writes), so the Components form cannot move it or bind plain
// HTTP anywhere else (a public address on an --allow-public cluster).
func (s *Server) checkRegistryVars(domain, a string) error {
	if domain == "" && a == "" {
		if m, err := s.managedRegistry(); err != nil || m == nil || m.Address == "" {
			return errors.New("domain: required (the registry has no private address)")
		}
	}
	m, err := s.managedRegistry()
	if err != nil {
		return err
	}
	want := ""
	if m != nil {
		want = m.Address
	}
	if a == want {
		return nil
	}
	if a != "" {
		if err := validPrivateAddr(a); err != nil {
			return err
		}
	}
	if want == "" {
		return errors.New("address: set by bootstrap.sh (--registry-address) or install.sh (REGISTRY_ADDRESS), not here; leave it empty")
	}
	return fmt.Errorf("address: builds push to %s (set by bootstrap.sh or install.sh); the registry stays there", want)
}

func (s *Server) managedRegistry() (*managedRegistry, error) {
	v, _, err := s.nomad.Variables().Peek(managedRegistryPath, nil)
	if err != nil || v == nil {
		return nil, err
	}
	var m managedRegistry
	if err := json.Unmarshal([]byte(v.Items["registry"]), &m); err != nil {
		return nil, err
	}
	if m.Address != "" && validPrivateAddr(m.Address) != nil {
		m.Address = "" // written by hand: never plain HTTP elsewhere
	}
	return &m, nil
}

// buildOpts is where builds push: FLOTILA_REGISTRY, else the managed
// registry's private address (plain HTTP) or domain (HTTPS through the
// edge).
func (s *Server) buildOpts() render.BuildOpts {
	if s.build.Registry != "" {
		return s.build
	}
	o := s.build
	if m, err := s.managedRegistry(); err == nil && m.Host() != "" {
		o.Registry, o.Insecure = m.Host(), m.Address != ""
	}
	return o
}

// syncBuildPushAuth gives the app's build job the managed registry's
// login (its task's own variable), or removes it when builds push
// elsewhere.
func (s *Server) syncBuildPushAuth(appID string) error {
	path := render.BuildPushAuthPath(appID)
	m, err := s.managedRegistry()
	if err != nil {
		return err
	}
	o := s.buildOpts()
	if m.Host() == "" || m.Password == "" || strings.SplitN(o.Registry, "/", 2)[0] != m.Host() {
		if cur, err := s.store.GetVar(render.SystemNamespace, path); err != nil || cur == nil {
			return err
		}
		return s.store.PutVar(render.SystemNamespace, path, nil)
	}
	auth := base64.StdEncoding.EncodeToString([]byte(m.Username + ":" + m.Password))
	return s.store.PutVar(render.SystemNamespace, path, map[string]string{"REGISTRY_AUTH": auth})
}

type managedRegistryView struct {
	Domain    string `json:"domain"`
	Address   string `json:"address,omitempty"` // private IP:port (plain HTTP)
	Username  string `json:"username,omitempty"`
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	AccessKey bool   `json:"access_key_set"`
	SecretKey bool   `json:"secret_key_set"`
	// EnvRegistry: FLOTILA_REGISTRY, which builds use instead.
	EnvRegistry string        `json:"env_registry,omitempty"`
	Active      string        `json:"active"` // where builds push now ("" = builds off)
	Component   componentView `json:"component"`
}

func (s *Server) registryItems() (map[string]string, error) {
	v, _, err := s.nomad.Variables().Peek(registryVarPath, nil)
	if err != nil || v == nil {
		return map[string]string{}, err
	}
	return v.Items, nil
}

func (s *Server) managedRegistryState() (managedRegistryView, error) {
	items, err := s.registryItems()
	if err != nil {
		return managedRegistryView{}, err
	}
	v := managedRegistryView{Endpoint: items["REGISTRY_STORAGE_S3_REGIONENDPOINT"], Region: items["REGISTRY_STORAGE_S3_REGION"],
		Bucket: items["REGISTRY_STORAGE_S3_BUCKET"], AccessKey: items["REGISTRY_STORAGE_S3_ACCESSKEY"] != "",
		SecretKey: items["REGISTRY_STORAGE_S3_SECRETKEY"] != "", EnvRegistry: s.build.Registry, Active: s.buildOpts().Registry}
	if m, err := s.managedRegistry(); err == nil && m != nil {
		v.Domain, v.Address, v.Username = m.Domain, m.Address, m.Username
	}
	c, _ := componentByKey("registry")
	v.Component = s.componentState(c)
	return v, nil
}

// GET /api/registry
func (s *Server) getManagedRegistry(w http.ResponseWriter, r *http.Request) {
	v, err := s.managedRegistryState()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

type registryBody struct {
	Domain    string  `json:"domain"`
	Endpoint  string  `json:"endpoint"`
	Region    string  `json:"region"`
	Bucket    string  `json:"bucket"`
	AccessKey *string `json:"access_key"` // omitted = keep
	SecretKey *string `json:"secret_key"`
}

// storage is the S3 settings the body asks for, stored keys filling in
// the omitted ones.
func (b registryBody) storage(items map[string]string) s3check.Config {
	c := s3check.Config{Endpoint: strings.TrimSpace(b.Endpoint), Region: strings.TrimSpace(b.Region), Bucket: strings.TrimSpace(b.Bucket),
		AccessKey: items["REGISTRY_STORAGE_S3_ACCESSKEY"], SecretKey: items["REGISTRY_STORAGE_S3_SECRETKEY"]}
	if b.AccessKey != nil {
		c.AccessKey = strings.TrimSpace(*b.AccessKey)
	}
	if b.SecretKey != nil {
		c.SecretKey = strings.TrimSpace(*b.SecretKey)
	}
	return c
}

func validStorage(c s3check.Config) error {
	if c.Bucket == "" {
		if c.Endpoint != "" || c.AccessKey != "" {
			return errors.New("bucket: required with an endpoint or keys (or clear them all for the node's disk)")
		}
		return nil
	}
	if c.AccessKey == "" || c.SecretKey == "" {
		return errors.New("access_key and secret_key: required with a bucket")
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("endpoint: an https:// URL, e.g. https://<account>.r2.cloudflarestorage.com")
		}
	}
	if strings.ContainsAny(c.Bucket+c.Region+c.AccessKey+c.SecretKey, " \t\n\"") {
		return errors.New("storage settings: no spaces or quotes")
	}
	return nil
}

func decodeRegistryBody(w http.ResponseWriter, r *http.Request) (registryBody, bool) {
	var b registryBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return b, false
	}
	return b, true
}

// POST /api/registry/test: write and delete an object with these settings.
func (s *Server) testRegistryStorage(w http.ResponseWriter, r *http.Request) {
	b, ok := decodeRegistryBody(w, r)
	if !ok {
		return
	}
	items, err := s.registryItems()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	c := b.storage(items)
	if c.Bucket == "" {
		httpErr(w, 422, errors.New("no bucket: the registry keeps images on its node's disk"))
		return
	}
	if err := validStorage(c); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s3check.Check(r.Context(), c, "zot/", nil); err != nil {
		httpErr(w, 422, fmt.Errorf("storage check failed: %w", err))
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// PUT /api/registry: storage settings and the domain; generates the
// logins once. Installing or updating the job is the component's Install.
// The domain may be empty while the registry has a private address.
func (s *Server) putManagedRegistry(w http.ResponseWriter, r *http.Request) {
	b, ok := decodeRegistryBody(w, r)
	if !ok {
		return
	}
	m, err := s.managedRegistry()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if m == nil {
		m = &managedRegistry{}
	}
	b.Domain = strings.ToLower(strings.TrimSpace(b.Domain))
	if !hostRe.MatchString(b.Domain) && (b.Domain != "" || m.Address == "") {
		httpErr(w, 422, errors.New("domain: a host name such as registry.example.com"))
		return
	}
	items, err := s.registryItems()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	c := b.storage(items)
	if err := validStorage(c); err != nil {
		httpErr(w, 422, err)
		return
	}
	set := map[string]string{
		"REGISTRY_STORAGE_S3_BUCKET": c.Bucket, "REGISTRY_STORAGE_S3_REGION": c.Region,
		"REGISTRY_STORAGE_S3_REGIONENDPOINT": c.Endpoint, "REGISTRY_STORAGE_S3_ACCESSKEY": c.AccessKey,
		"REGISTRY_STORAGE_S3_SECRETKEY": c.SecretKey,
	}
	for k, v := range set {
		if v == "" {
			delete(items, k)
		} else {
			items[k] = v
		}
	}
	oldHost := m.Host()
	m.Domain = b.Domain
	if err := s.applyManagedRegistry(m, oldHost, items); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("managed registry settings", "domain", m.Domain, "address", m.Address, "s3", c.Bucket != "", "user", who(r).Name)
	v, err := s.managedRegistryState()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// htpasswdHas: the htpasswd lines hold a working hash of user's password.
func htpasswdHas(lines, user, pass string) bool {
	for _, l := range strings.Split(lines, "\n") {
		if h, ok := strings.CutPrefix(strings.TrimSpace(l), user+":"); ok && bcrypt.CompareHashAndPassword([]byte(h), []byte(pass)) == nil {
			return true
		}
	}
	return false
}

func newRegistryPassword() string {
	p := make([]byte, 24)
	rand.Read(p)
	return hex.EncodeToString(p)
}

// applyManagedRegistry generates the missing logins, writes the job's
// variable (items: its other settings), the record, and the pull login
// as the registry credentials of its host (copied to the apps' tasks);
// the credentials of oldHost go when the host moved.
func (s *Server) applyManagedRegistry(m *managedRegistry, oldHost string, items map[string]string) error {
	if m.Password == "" {
		m.Username, m.Password = registryUser, newRegistryPassword()
	}
	if m.PullPassword == "" {
		m.PullUsername, m.PullPassword = registryPullUser, newRegistryPassword()
	}
	// Keep working hashes: bcrypt is salted, a new one restarts zot.
	if h := items["HTPASSWD"]; !htpasswdHas(h, m.Username, m.Password) || !htpasswdHas(h, m.PullUsername, m.PullPassword) {
		var lines []string
		for _, u := range [][2]string{{m.Username, m.Password}, {m.PullUsername, m.PullPassword}} {
			hash, err := bcrypt.GenerateFromPassword([]byte(u[1]), bcrypt.DefaultCost)
			if err != nil {
				return err
			}
			lines = append(lines, u[0]+":"+string(hash))
		}
		items["HTPASSWD"] = strings.Join(lines, "\n")
	}
	if err := s.store.PutVar("default", registryVarPath, items); err != nil {
		return err
	}
	if err := s.putManagedRecord(m); err != nil {
		return err
	}
	host := m.Host()
	if host == "" {
		return nil
	}
	// Nodes, watches and scans pull with the read-only login.
	if g, err := s.store.GetRegistry(host); err != nil || g.Username != m.PullUsername || g.Password != m.PullPassword {
		if err := s.store.PutRegistry(&store.Registry{Host: host, Username: m.PullUsername, Password: m.PullPassword}); err != nil {
			return err
		}
		if _, err := s.resyncPullAuth(host); err != nil {
			slog.Warn("managed registry: pull credentials of apps (retried on their next deploy)", "err", err)
		}
	}
	if oldHost != "" && oldHost != host {
		if g, err := s.store.GetRegistry(oldHost); err == nil && (g.Username == m.Username || g.Username == m.PullUsername) {
			s.store.DeleteRegistry(oldHost)
			s.resyncPullAuth(oldHost)
		}
	}
	return nil
}

func (s *Server) putManagedRecord(m *managedRegistry) error {
	mb, _ := json.Marshal(m)
	_, _, err := s.nomad.Variables().Create(&api.Variable{Path: managedRegistryPath, Items: api.VariableItems{"registry": string(mb)}}, nil)
	return err
}

// registryPushAuth: the control plane deletes and signs images in the
// managed registry with its push login; other hosts use their stored
// credentials.
func (s *Server) registryPushAuth(host string) (string, string, bool) {
	m, err := s.managedRegistry()
	if err != nil || m == nil || m.Password == "" || (host != m.Address && host != m.Domain) || host == "" {
		return "", "", false
	}
	return m.Username, m.Password, true
}

// ManagedRegistry sets up the registry install.sh asked for (and gives
// registries from before pull logins one): the logins, the credentials,
// then the job, once.
func (s *Server) ManagedRegistry(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.loopRun("managed-registry", s.managedRegistryOnce)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) managedRegistryOnce() {
	if s.writable() != nil {
		return
	}
	m, err := s.managedRegistry()
	if err != nil || m == nil || m.Host() == "" || (m.Password != "" && m.PullPassword != "" && !m.Install) {
		return
	}
	now := time.Now()
	if held, err := s.store.TakeRegistrySetupLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	if err := s.setupManagedRegistry(); err != nil {
		slog.Warn("managed registry: setup", "err", err)
	}
}

// setupManagedRegistry: logins and credentials, then the job when asked.
func (s *Server) setupManagedRegistry() error {
	m, err := s.managedRegistry() // again, under the lease
	if err != nil || m == nil || m.Host() == "" {
		return err
	}
	items, err := s.registryItems()
	if err != nil {
		return err
	}
	if err := s.applyManagedRegistry(m, "", items); err != nil {
		return err
	}
	if !m.Install {
		return nil
	}
	c, _ := componentByKey("registry")
	values := map[string]string{"domain": m.Domain, "address": m.Address}
	if _, err := s.installComponent(c, values, "install.sh"); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	m.Install = false
	if err := s.putManagedRecord(m); err != nil {
		return err
	}
	slog.Info("managed registry installed", "address", m.Address, "domain", m.Domain)
	return nil
}
