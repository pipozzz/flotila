package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/store"
	"golang.org/x/crypto/bcrypt"
)

// The managed build registry (zot, deploy/jobs/registry.nomad.hcl): flotila
// writes its storage settings and a generated login into the job's
// variable, adds the login to the registry credentials (so nodes, watches
// and scans pull with it), gives each build the login to push, and uses
// the registry's domain for builds unless FLOTILA_REGISTRY says otherwise.

const (
	managedRegistryPath = "flotila/registry/managed"
	registryVarPath     = "nomad/jobs/flotila-registry"
	registryUser        = "flotila"
)

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{1,5})?$`)

type managedRegistry struct {
	Domain   string `json:"domain"`
	Username string `json:"username"`
	Password string `json:"password"`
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
	return &m, nil
}

// buildOpts is where builds push: FLOTILA_REGISTRY, else the managed
// registry's domain (over HTTPS through the edge).
func (s *Server) buildOpts() render.BuildOpts {
	if s.build.Registry != "" {
		return s.build
	}
	o := s.build
	if m, err := s.managedRegistry(); err == nil && m != nil && m.Domain != "" {
		o.Registry = m.Domain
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
	if m == nil || m.Domain == "" || strings.SplitN(o.Registry, "/", 2)[0] != m.Domain {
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
		v.Domain, v.Username = m.Domain, m.Username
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

// PUT /api/registry: storage settings and the domain; generates the login
// once. Installing or updating the job is the component's Install.
func (s *Server) putManagedRegistry(w http.ResponseWriter, r *http.Request) {
	b, ok := decodeRegistryBody(w, r)
	if !ok {
		return
	}
	b.Domain = strings.ToLower(strings.TrimSpace(b.Domain))
	if !hostRe.MatchString(b.Domain) {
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
	m, err := s.managedRegistry()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if m == nil {
		m = &managedRegistry{}
	}
	if m.Password == "" {
		p := make([]byte, 24)
		rand.Read(p)
		m.Username, m.Password = registryUser, hex.EncodeToString(p)
	}
	oldDomain := m.Domain
	m.Domain = b.Domain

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
	// Keep a working hash: bcrypt is salted, a new one restarts zot.
	if h := items["HTPASSWD"]; !strings.HasPrefix(h, m.Username+":") || bcrypt.CompareHashAndPassword([]byte(strings.TrimPrefix(strings.TrimSpace(h), m.Username+":")), []byte(m.Password)) != nil {
		hash, err := bcrypt.GenerateFromPassword([]byte(m.Password), bcrypt.DefaultCost)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		items["HTPASSWD"] = m.Username + ":" + string(hash)
	}
	if err := s.store.PutVar("default", registryVarPath, items); err != nil {
		httpErr(w, 502, err)
		return
	}
	mb, _ := json.Marshal(m)
	if _, _, err := s.nomad.Variables().Create(&api.Variable{Path: managedRegistryPath, Items: api.VariableItems{"registry": string(mb)}}, nil); err != nil {
		httpErr(w, 502, err)
		return
	}
	// Nodes, watches and scans pull with the login.
	if err := s.store.PutRegistry(&store.Registry{Host: m.Domain, Username: m.Username, Password: m.Password}); err != nil {
		httpErr(w, 502, err)
		return
	}
	if oldDomain != "" && oldDomain != m.Domain {
		if g, err := s.store.GetRegistry(oldDomain); err == nil && g.Username == m.Username && g.Password == m.Password {
			s.store.DeleteRegistry(oldDomain)
		}
	}
	slog.Info("managed registry settings", "domain", m.Domain, "s3", c.Bucket != "", "user", who(r).Name)
	v, err := s.managedRegistryState()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}
