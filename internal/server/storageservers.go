package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

// The database servers of shared storage that flotila installs itself:
// machines outside Nomad, joined to the cluster's Consul only. flotila keeps
// a document per server; deploy/storage-server.sh on it brings Postgres,
// Patroni and the backups in line with it and reports. Nothing here reaches
// into the machine, and Consul's secrets come from a bundle flotila cannot
// read (bootstrap.sh, storage_join).

const (
	storageHostsMax    = 3
	storageCAFor       = 20 * 365 * 24 * time.Hour
	storageCertFor     = 5 * 365 * 24 * time.Hour
	storageCertRenew   = 365 * 24 * time.Hour
	storageReportStale = 5 * time.Minute
	storageJoinFor     = 24 * time.Hour
	storageJoinSubject = "shared-storage:" // the binding rule's selector
)

type storageBackupBody struct {
	// Repository: into the cluster's backup repository's bucket, with its keys;
	// endpoint, region, bucket and keys are not given then.
	Repository bool   `json:"repository"`
	Endpoint   string `json:"endpoint"`
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	Path       string `json:"path"`
	AccessKey  string `json:"access_key"`
	SecretKey  string `json:"secret_key"`
	// Files: copy the volumes' files there too (default true).
	Files *bool `json:"files"`
}

var (
	releaseRe     = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	storagePathRe = regexp.MustCompile(`^[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+){0,5}$`)
	// What deploy/storage-server.sh accepts in its configuration files.
	storageTextRe = regexp.MustCompile(`^[A-Za-z0-9+/=._:-]{0,256}$`)
)

// releaseVersion is this control plane's x.y.z, "" for any other build.
func releaseVersion() string {
	if v := strings.TrimPrefix(Version, "v"); releaseRe.MatchString(v) {
		return v
	}
	return ""
}

// manageStorage fills in what flotila decides for servers of its own.
func manageStorage(next, old *store.SharedStorage, b *sharedStorageBody, now time.Time) error {
	if old != nil && old.Managed != b.Managed {
		return errors.New("managed: remove shared storage first to change who runs its database servers")
	}
	if !b.Managed {
		if next.Setup = store.NewPassword()[:8]; old != nil && old.Setup != "" {
			next.Setup = old.Setup
		}
		return storageBackup(next, old, b)
	}
	if len(b.Servers) > 0 || b.User != "" || b.Password != "" || strings.TrimSpace(b.CA) != "" {
		return errors.New("servers, user, password and ca are flotila's own with managed: add servers with POST /api/shared-storage/servers")
	}
	next.Managed, next.User = true, "postgres"
	if old != nil {
		next.CA, next.CAKey, next.ReplPassword, next.Setup = old.CA, old.CAKey, old.ReplPassword, old.Setup
		next.Hosts, next.Servers, next.FilesSetup, next.Restore, next.Used = old.Hosts, old.Servers, old.FilesSetup, old.Restore, old.Used
		next.Replace, next.Replaced, next.Update = old.Replace, old.Replaced, old.Update
	} else {
		next.Password, next.ReplPassword, next.Setup = store.NewPassword(), store.NewPassword(), store.NewPassword()[:8]
		var err error
		if next.CA, next.CAKey, err = newStorageCA(now); err != nil {
			return err
		}
	}
	if b.Replace != nil {
		next.Replace = *b.Replace
	}
	return storageBackup(next, old, b)
}

// storageBackup fills in the second bucket: for the metadata of servers flotila
// installs, and for the files.
func storageBackup(next, old *store.SharedStorage, b *sharedStorageBody) error {
	if b.Backup == nil {
		return nil // none, or no longer
	}
	x := &store.StorageBackup{Repository: b.Backup.Repository, Endpoint: strings.TrimSuffix(strings.TrimSpace(b.Backup.Endpoint), "/"), Region: cmpOrStr(strings.TrimSpace(b.Backup.Region), "us-east-1"),
		Bucket: strings.TrimSpace(b.Backup.Bucket), Path: strings.Trim(cmpOrStr(strings.TrimSpace(b.Backup.Path), "flotila-shared-storage"), "/"), Files: true}
	next.Backup, next.BackupAccessKey, next.BackupSecretKey = x, b.Backup.AccessKey, b.Backup.SecretKey
	if old != nil {
		if old.Backup != nil {
			x.Asked, x.Files = old.Backup.Asked, old.Backup.Files
		}
		if old.Backup == nil || !old.Backup.Repository || x.Repository { // the repository's keys are not carried to another bucket
			next.BackupAccessKey = cmpOrStr(next.BackupAccessKey, old.BackupAccessKey)
			next.BackupSecretKey = cmpOrStr(next.BackupSecretKey, old.BackupSecretKey)
		}
		next.BackupCipher = old.BackupCipher
	}
	if b.Backup.Files != nil {
		x.Files = *b.Backup.Files
	}
	if !next.Managed && !x.Files {
		return errors.New("backup: files: your own database servers are backed up by you, so there is nothing else to put there")
	}
	if next.Managed && next.BackupCipher == "" {
		next.BackupCipher = store.NewPassword()
	}
	if err := checkStorageBucket(x.Endpoint, x.Region, x.Bucket, next.BackupAccessKey, next.BackupSecretKey); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if next.Managed && strings.HasPrefix(x.Endpoint, "http://") {
		return errors.New("backup: the endpoint must be https (pgBackRest speaks nothing else)")
	}
	if !storagePathRe.MatchString(x.Path) {
		return errors.New("backup: path: letters, digits, - and _, with / between")
	}
	if x.Bucket == next.Bucket && x.Endpoint == next.Endpoint {
		return errors.New("backup: use another bucket than the volumes', best at another provider: losing one must not take both")
	}
	for _, v := range []string{x.Endpoint, next.BackupAccessKey, next.BackupSecretKey} {
		if !storageTextRe.MatchString(v) {
			return errors.New("backup: the endpoint and keys may have letters, digits and + / = . _ : - only")
		}
	}
	return nil
}

// ---------- certificates ----------

func pemText(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

func storageKey() (*ecdsa.PrivateKey, string, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	return k, pemText("PRIVATE KEY", der), err
}

func storageSerial() *big.Int {
	b := make([]byte, 16)
	rand.Read(b)
	b[0] &= 0x7f
	return new(big.Int).SetBytes(b)
}

// newStorageCA makes the CA only shared storage's servers have certificates of.
func newStorageCA(now time.Time) (cert, key string, err error) {
	k, key, err := storageKey()
	if err != nil {
		return "", "", err
	}
	t := &x509.Certificate{SerialNumber: storageSerial(), Subject: pkix.Name{CommonName: "flotila shared storage"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(storageCAFor), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rand.Reader, t, t, k.Public(), k)
	return pemText("CERTIFICATE", der), key, err
}

func newStorageCert(ca, caKey, name, address string, now time.Time) (cert, key string, err error) {
	l, err := caCerts(ca)
	if err != nil {
		return "", "", err
	}
	b, _ := pem.Decode([]byte(caKey))
	if b == nil {
		return "", "", errors.New("the CA's key is missing")
	}
	signer, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return "", "", err
	}
	k, key, err := storageKey()
	if err != nil {
		return "", "", err
	}
	end := now.Add(storageCertFor)
	if end.After(l[0].NotAfter) {
		end = l[0].NotAfter
	}
	t := &x509.Certificate{SerialNumber: storageSerial(), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		IPAddresses: []net.IP{net.ParseIP(address)}, NotBefore: now.Add(-time.Hour), NotAfter: end, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, t, l[0], k.Public(), signer)
	return pemText("CERTIFICATE", der), key, err
}

// storageCertGood: the certificate is this CA's, for this address, and has a
// while to go.
func storageCertGood(ca, cert, address string, now time.Time) bool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(ca))
	b, _ := pem.Decode([]byte(cert))
	if b == nil {
		return false
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || c.VerifyHostname(address) != nil {
		return false
	}
	_, err = c.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now.Add(storageCertRenew)})
	return err == nil
}

// ---------- the servers' documents ----------

// storageServerDoc is what a server is given: strings only, checked again by
// the script before they reach a configuration file.
func storageServerDoc(rec *store.SharedStorage, h store.StorageHost, cluster []string, old map[string]string, now time.Time) (map[string]string, error) {
	d := map[string]string{"name": h.Name, "address": h.Address, "cluster_servers": strings.Join(cluster, " "), "setup": rec.Setup,
		"password": rec.Password, "repl_password": rec.ReplPassword, "ca": rec.CA, "cert": old["cert"], "key": old["key"], "version": releaseVersion()}
	if h.UpdateID != "" {
		d["update_id"] = h.UpdateID
	}
	if !storageCertGood(rec.CA, d["cert"], h.Address, now) {
		var err error
		if d["cert"], d["key"], err = newStorageCert(rec.CA, rec.CAKey, h.Name, h.Address, now); err != nil {
			return nil, fmt.Errorf("certificate: %w", err)
		}
	}
	if b := rec.Backup; b != nil {
		maps.Copy(d, map[string]string{"backup_endpoint": cmpOrStr(b.Endpoint, "https://s3."+b.Region+".amazonaws.com"), "backup_region": b.Region,
			"backup_bucket": b.Bucket, "backup_path": b.Path, "backup_access_key": rec.BackupAccessKey, "backup_secret_key": rec.BackupSecretKey,
			"backup_cipher": rec.BackupCipher, "backup_id": b.Asked})
		if r := rec.Restore; rec.Restoring() { // only then: a server made new later must not take the old state
			d["restore_from"] = r.From
			if !r.To.IsZero() {
				d["restore_time"] = r.To.UTC().Format("2006-01-02 15:04:05+00")
			}
		}
	}
	return d, nil
}

// clusterServers are the addresses of the Nomad servers, which run Consul's
// servers as well (bootstrap.sh).
func (s *Server) clusterServers() ([]string, error) {
	peers, err := s.nomad.Status().Peers()
	if err != nil {
		return nil, fmt.Errorf("the cluster's servers: %w", err)
	}
	var out []string
	for _, p := range peers {
		if a, err := netip.ParseAddr(hostOf(p)); err == nil && a.Is4() {
			out = append(out, a.String())
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the cluster's servers: no IPv4 address")
	}
	slices.Sort(out)
	return out, nil
}

func (s *Server) syncStorageServers(rec *store.SharedStorage, now time.Time) error {
	if len(rec.Hosts) == 0 {
		return nil
	}
	cluster, err := s.clusterServers()
	if err != nil {
		return err
	}
	var errs []error
	for _, h := range rec.Hosts {
		old, index, err := s.store.GetStorageServer(h.Name)
		if err == nil {
			var d map[string]string
			if d, err = storageServerDoc(rec, h, cluster, old, now); err == nil && !maps.Equal(d, old) {
				err = s.store.PutStorageServer(h.Name, d, index)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("database server %s: %w", h.Name, err))
		}
	}
	return errors.Join(errs...)
}

// retireStorageServer tells a server to stop its database. The mark stays, so
// a server that was off meanwhile sees it, too, and the name is not reused.
func (s *Server) retireStorageServer(name string) error {
	_, index, err := s.store.GetStorageServer(name)
	if err != nil {
		return err
	}
	return errors.Join(s.store.PutStorageServer(name, map[string]string{"name": name, "removed": "true"}, index), s.store.DeleteStorageReport(name))
}

// storageLoad is what a database server says of itself every minute.
type storageLoad struct {
	CPUPercent int64 `json:"cpu_percent"`
	MemoryFree int64 `json:"memory_free"`
	MemorySize int64 `json:"memory_size"`
}

// ---------- what they say ----------

type storageHostView struct {
	store.StorageHost
	// State: waiting (for the install command), running, streaming, error, ...
	State       string    `json:"state"`
	Role        string    `json:"role,omitempty"` // primary, sync_standby, replica
	Message     string    `json:"message,omitempty"`
	Postgres    string    `json:"postgres,omitempty"`
	Patroni     string    `json:"patroni,omitempty"`
	Seen        time.Time `json:"seen,omitzero"`
	LastBackup  time.Time `json:"last_backup,omitzero"`
	BackupError string    `json:"backup_error,omitempty"`
	DiskFree    int64     `json:"disk_free,omitempty"`
	DiskSize    int64     `json:"disk_size,omitempty"`
	// Load is missing from an older release's script.
	Load *storageLoad `json:"load,omitempty"`
	// Updates of packages there are (nil: not known), and whether the machine
	// waits for a restart.
	Updates         *int64 `json:"updates,omitempty"`
	UpdatesSecurity int64  `json:"updates_security,omitempty"`
	Reboot          bool   `json:"reboot,omitempty"`
}

func storageHosts(rec *store.SharedStorage, reports map[string]map[string]string, now time.Time, fail, warn problemFunc) []storageHostView {
	out := []storageHostView{}
	var last time.Time
	running := 0
	for _, h := range rec.Hosts {
		r := reports[h.Name]
		v := storageHostView{StorageHost: h, State: "waiting"}
		if r == nil {
			switch m := h.Machine; {
			case m == nil:
				warn("", "database server %s (%s) is not installed yet: run its command there", h.Name, h.Address)
			case now.Sub(h.AddedAt) < storageInstallFor:
				v.State = "installing"
				warn("", "database server %s is being installed", h.Name)
			default:
				warn("", "database server %s has not reported since it was made: its log is /var/log/flotila-storage.log on %s; run its command there, or remove it and add another", h.Name, m.Name)
			}
			out = append(out, v)
			continue
		}
		num := func(k string) int64 { n, _ := strconv.ParseInt(r[k], 10, 64); return n }
		v.State, v.Role, v.Message, v.Postgres, v.Patroni, v.BackupError = cmpOrStr(r["state"], "stopped"), r["role"], r["message"], r["postgres"], r["patroni"], r["backup_error"]
		v.Seen, _ = time.Parse(time.RFC3339, r["time"])
		v.DiskFree, v.DiskSize = num("disk_free"), num("disk_size")
		if n := num("backup"); n > 0 {
			if v.LastBackup = time.Unix(n, 0).UTC(); v.LastBackup.After(last) {
				last = v.LastBackup
			}
		}
		switch {
		case now.Sub(v.Seen) > storageReportStale:
			warn("server/"+h.Name, "database server %s has not reported since %s", h.Name, v.Seen.Format(time.RFC3339))
		case v.State == "error":
			warn("server/"+h.Name, "database server %s: %s", h.Name, v.Message)
		case v.State != "running" && v.State != "streaming":
			warn("server/"+h.Name, "database server %s: its database is %s", h.Name, v.State)
		default:
			running++
		}
		if v.DiskSize > 0 && v.DiskFree*100 < v.DiskSize*15 {
			report := warn
			if v.DiskFree*100 < v.DiskSize*5 { // full: the database stops writing
				report = fail
			}
			report("disk/"+h.Name, "database server %s has %d%% of its disk free", h.Name, v.DiskFree*100/v.DiskSize)
		}
		if r["memory_size"] != "" {
			v.Load = &storageLoad{CPUPercent: num("cpu"), MemoryFree: num("memory_free"), MemorySize: num("memory_size")}
		}
		if r["updates"] != "" {
			n := num("updates")
			v.Updates, v.UpdatesSecurity = &n, num("updates_security")
		}
		v.Reboot = r["reboot"] == "true"
		if v.BackupError != "" && rec.Backup != nil {
			warn("backup", "backup of the metadata on %s: %s", h.Name, v.BackupError)
		}
		out = append(out, v)
	}
	switch {
	case len(rec.Hosts) == 0:
		fail("", "no database server yet: add two")
	case len(rec.Hosts) == 1:
		warn("", "one database server: losing it stops every shared volume; add a second")
	}
	switch {
	case rec.Backup == nil:
		warn("", "the metadata is not backed up: losing the database servers loses every shared volume")
	case running > 0 && last.IsZero():
		warn("", "the metadata has no backup yet")
	case !last.IsZero() && now.Sub(last) > 26*time.Hour:
		warn("backup", "the last backup of the metadata is from %s", last.Format(time.RFC3339))
	}
	return out
}

// ---------- API ----------

func (s *Server) managedStorage(w http.ResponseWriter) (*store.SharedStorage, *sharedConn) {
	rec, c, err := s.shared(true)
	switch {
	case rec == nil && err != nil:
		httpErr(w, 502, err)
	case rec == nil:
		httpErr(w, 404, errors.New("shared storage is not set up"))
	case !rec.Managed:
		httpErr(w, 409, errors.New("flotila does not run these database servers (managed is off)"))
	default:
		return rec, c
	}
	return nil, nil
}

func (s *Server) saveStorageHosts(w http.ResponseWriter, rec *store.SharedStorage, hosts []store.StorageHost, by string) bool {
	next := *rec
	next.Hosts, next.Servers = hosts, nil
	for _, h := range hosts {
		next.Servers = append(next.Servers, h.Address)
	}
	next.ChangedBy, next.ChangedAt = by, time.Now().UTC()
	if err := s.store.PutSharedStorage(&next); err != nil {
		httpErr(w, 409, fmt.Errorf("the shared storage setting changed meanwhile; try again: %w", err))
		return false
	}
	s.shared(true)
	return true
}

// POST /api/shared-storage/servers (admin) {address} or {cloud, location,
// type} (storagecloud.go): takes a machine in as a
// database server and answers the command to run on it. The same address
// again: a new command for that server.
func (s *Server) addStorageServer(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Address string `json:"address"`
		storageCloudChoice
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	rec, _ := s.managedStorage(w)
	if rec == nil {
		return
	}
	if b.Cloud != "" {
		if b.Address != "" {
			httpErr(w, 422, errors.New("address: the cloud gives the server its address; send either address or cloud"))
			return
		}
		s.createStorageServer(w, r, rec, b.storageCloudChoice)
		return
	}
	a, err := netip.ParseAddr(strings.TrimSpace(b.Address))
	if err != nil || !a.Is4() || !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a) {
		httpErr(w, 422, errors.New("address: the server's IPv4 address in the cluster's private network"))
		return
	}
	js, cluster, ok := s.storageJoin(w)
	if !ok {
		return
	}
	nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	for _, n := range nodes {
		if n.Address == a.String() {
			httpErr(w, 422, fmt.Errorf("address: %s is the node %s; the database needs a machine outside the cluster", a, n.Name))
			return
		}
	}
	i := slices.IndexFunc(rec.Hosts, func(h store.StorageHost) bool { return h.Address == a.String() })
	var h store.StorageHost
	if i >= 0 {
		h = rec.Hosts[i]
	} else {
		name, ok := s.newStorageName(w, rec)
		if !ok {
			return
		}
		h = store.StorageHost{Name: name, Address: a.String(), AddedBy: who(r).Name, AddedAt: time.Now().UTC()}
		if !s.saveStorageHosts(w, rec, append(slices.Clone(rec.Hosts), h), who(r).Name) {
			return
		}
		if rec, _ = s.managedStorage(w); rec == nil {
			return
		}
	}
	if err := s.syncStorageServers(rec, time.Now()); err != nil {
		httpErr(w, 502, err)
		return
	}
	token, _, err := joinCredential(js, storageJoinSubject+h.Name, storageJoinFor, time.Now())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("shared storage: database server added", "name", h.Name, "address", h.Address, "by", who(r).Name)
	writeJSON(w, map[string]any{"name": h.Name, "address": h.Address, "expires": time.Now().Add(storageJoinFor).UTC(),
		"command": "curl -fsSL " + shQuote(js.StorageScript) + " | sudo sh -s -- \\\n  --join " + cluster[0] + " --join-token " + shQuote(token) + " \\\n  --pin " + shQuote(js.Pin) + " --name " + h.Name})
}

func shQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }

// storageJoin is what a new database server needs to join, or answers why
// there is none.
func (s *Server) storageJoin(w http.ResponseWriter) (js store.JoinSettings, cluster []string, ok bool) {
	js, err := s.store.ClusterJoin()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 502, err)
		return js, nil, false
	}
	if js.StorageScript == "" || js.Key == "" {
		httpErr(w, 409, errors.New("this cluster is not prepared for database servers of shared storage: run this release's bootstrap.sh again on the first node"))
		return js, nil, false
	}
	if cluster, err = s.clusterServers(); err != nil {
		httpErr(w, 502, err)
		return js, nil, false
	}
	return js, cluster, true
}

func (s *Server) newStorageName(w http.ResponseWriter, rec *store.SharedStorage) (string, bool) {
	if len(rec.Hosts) >= storageHostsMax {
		httpErr(w, 409, fmt.Errorf("there are %d database servers already: remove one first", len(rec.Hosts)))
		return "", false
	}
	names, err := s.store.ListStorageServers()
	if err != nil {
		httpErr(w, 502, err)
		return "", false
	}
	return nextStorageName(names), true
}

func nextStorageName(names []string) string {
	last := 0
	for _, n := range names {
		if i, err := strconv.Atoi(strings.TrimPrefix(n, "storage-")); err == nil && i > last {
			last = i
		}
	}
	return "storage-" + strconv.Itoa(last+1)
}

// DELETE /api/shared-storage/servers/{name} (admin): the server stops its
// database (a primary hands over first); its data stays on it. Refused while
// no other server has all the data, unless ?force=true.
func (s *Server) removeStorageServer(w http.ResponseWriter, r *http.Request) {
	rec, c := s.managedStorage(w)
	if rec == nil {
		return
	}
	name := r.PathValue("name")
	i := slices.IndexFunc(rec.Hosts, func(h store.StorageHost) bool { return h.Name == name })
	if i < 0 {
		httpErr(w, 404, fmt.Errorf("no database server %s", name))
		return
	}
	gone := rec.Hosts[i]
	reports, err := s.store.StorageReports()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if r.URL.Query().Get("force") != "true" {
		if reports[name] != nil { // else it was never installed
			var ok bool
			if c != nil {
				if l, err := c.primary.Members(r.Context()); err == nil {
					ok = slices.ContainsFunc(l, func(m sharedfs.Member) bool {
						return m.Name != name && (m.Role == "leader" || m.Role == "sync_standby" && m.State == "streaming")
					})
				}
			}
			if !ok {
				httpErr(w, 409, fmt.Errorf("no other database server is known to have all the data: removing %s would stop shared storage (?force=true removes it anyway)", name))
				return
			}
		}
	}
	if !s.saveStorageHosts(w, rec, slices.Delete(slices.Clone(rec.Hosts), i, i+1), who(r).Name) {
		return
	}
	if err := s.retireStorageServer(name); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("shared storage: database server removed", "name", name, "by", who(r).Name)
	if gone.Machine != nil && reports[name] == nil {
		if err := s.removeStorageMachine(r.Context(), gone.Machine); err != nil {
			httpErr(w, 502, fmt.Errorf("%s is removed, but its machine %s in the cloud account %s could not be deleted: delete it there (%w)", name, gone.Machine.Name, gone.Machine.Cloud, err))
			return
		}
	}
	w.WriteHeader(204)
}

// POST /api/shared-storage/servers/{name}/primary (admin): the standby takes
// over from the primary in a few seconds and nothing committed is lost, e.g.
// before the primary's machine is restarted.
func (s *Server) makeStoragePrimary(w http.ResponseWriter, r *http.Request) {
	rec, c := s.managedStorage(w)
	if rec == nil {
		return
	}
	name := r.PathValue("name")
	if !slices.ContainsFunc(rec.Hosts, func(h store.StorageHost) bool { return h.Name == name }) {
		httpErr(w, 404, fmt.Errorf("no database server %s", name))
		return
	}
	if rec.Restoring() {
		httpErr(w, 409, errors.New("the metadata is being restored from its backup"))
		return
	}
	if c == nil {
		httpErr(w, 409, errors.New("no primary database server"))
		return
	}
	if rec.Updating() {
		httpErr(w, 409, errors.New("the database servers are being updated, which changes the primary itself"))
		return
	}
	now := time.Now()
	// It goes on when the browser does not wait for it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	if err := switchStorage(ctx, rec, c, name); errors.Is(err, sharedfs.ErrNotStandby) {
		httpErr(w, 409, err)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("shared storage: primary changed", "to", name, "by", who(r).Name, "took", time.Since(now).Round(time.Millisecond))
	w.WriteHeader(204)
}

func switchStorage(ctx context.Context, rec *store.SharedStorage, c *sharedConn, name string) error {
	// A certificate for this one request.
	crt, key, err := newStorageCert(rec.CA, rec.CAKey, "flotila", "127.0.0.1", time.Now())
	if err != nil {
		return err
	}
	pair, err := tls.X509KeyPair([]byte(crt), []byte(key))
	if err != nil {
		return err
	}
	return c.primary.SwitchTo(ctx, name, pair)
}

// POST /api/shared-storage/backup (admin): the primary backs the metadata up
// now rather than once a day.
func (s *Server) backupSharedStorage(w http.ResponseWriter, r *http.Request) {
	rec, _ := s.managedStorage(w)
	if rec == nil {
		return
	}
	if rec.Backup == nil {
		httpErr(w, 409, errors.New("no backup is set up (backup in PUT /api/shared-storage)"))
		return
	}
	next, b := *rec, *rec.Backup
	b.Asked = time.Now().UTC().Format("20060102T150405Z")
	next.Backup = &b
	if err := s.store.PutSharedStorage(&next); err != nil {
		httpErr(w, 409, fmt.Errorf("the shared storage setting changed meanwhile; try again: %w", err))
		return
	}
	if err := s.syncStorageServers(&next, time.Now()); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(202)
}
