package store

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Shared storage (server/sharedstorage.go, internal/sharedfs):
//
//	flotila/shared-storage               the database servers and the bucket
//	flotila/shared-storage-copy          the runs of the copy of its files (storagecopy.go)
//	flotila/cluster/storage/nodes/<id>   what the daemon on a node signs in with
//	flotila/cluster/storage/servers/<n>  a database server flotila installed (deploy/storage-server.sh)
//	flotila/cluster/storage/reports/<x>  what a node's agent or such a server says
//	flotila/cluster/storage/lease        the loop that keeps the nodes in line
const (
	sharedStoragePath     = "flotila/shared-storage"
	sharedStorageNodes    = "flotila/cluster/storage/nodes/"
	sharedStorageServers  = "flotila/cluster/storage/servers/"
	sharedStorageReports  = "flotila/cluster/storage/reports/"
	sharedStorageSecrets  = "secrets"
	sharedStorageSettings = "settings"
)

// SharedStorage is the component's record.
type SharedStorage struct {
	Servers  []string `json:"servers"` // IP addresses of the Postgres servers
	User     string   `json:"user"`    // owner of the holder records
	CA       string   `json:"ca"`      // PEM; the servers' certificates are checked against it
	Endpoint string   `json:"endpoint,omitempty"`
	Region   string   `json:"region,omitempty"`
	Bucket   string   `json:"bucket"`

	// Managed: flotila installs the servers (Hosts) and made the CA and the
	// passwords; Servers are the Hosts' addresses.
	Managed bool `json:"managed"`
	// Setup names this setup of managed servers: a later one on the same
	// machines and bucket must not meet its data, passwords and backups.
	Setup string `json:"setup,omitempty"`
	// FilesSetup names the copy of the files when it is not Setup: a restored
	// database is a setup of its own, its files are the same.
	FilesSetup string `json:"files_setup,omitempty"`
	// Restore: the database was last made from the backups of another setup.
	Restore *StorageRestore `json:"restore,omitempty"`
	// Used: Setup's database has been made. An empty one after that means its
	// servers were lost, not that everything is new.
	Used  string        `json:"used,omitempty"`
	Hosts []StorageHost `json:"hosts,omitempty"`
	// Replace: a lost server that flotila made in a cloud account is replaced by
	// a new one there; Replaced is the last time.
	Replace  bool             `json:"replace,omitempty"`
	Replaced *StorageReplaced `json:"replaced,omitempty"`
	// Update: the last update of the servers' packages.
	Update *StorageUpdate `json:"update,omitempty"`
	Backup *StorageBackup `json:"backup,omitempty"`

	ChangedBy string    `json:"changed_by,omitempty"`
	ChangedAt time.Time `json:"changed_at,omitzero"`

	SharedStorageSecrets `json:"-"`
	Index                uint64 `json:"-"`
}

// StorageHost is a database server flotila installed.
type StorageHost struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	AddedBy string    `json:"added_by,omitempty"`
	AddedAt time.Time `json:"added_at,omitzero"`
	// Machine: flotila made the machine in a cloud account.
	Machine *StorageMachine `json:"machine,omitempty"`
	// UpdateID is the last update the server was asked for.
	UpdateID string `json:"update_id,omitempty"`
}

// StorageUpdate updates the packages of the database servers, one at a time
// (server/storageupdate.go).
type StorageUpdate struct {
	ID       string    `json:"id"`
	By       string    `json:"by,omitempty"`
	At       time.Time `json:"at"`
	Status   string    `json:"status"`        // running, succeeded, failed
	Now      string    `json:"now,omitempty"` // the server at it
	Since    time.Time `json:"since,omitzero"`
	Done     []string  `json:"done,omitempty"`
	Error    string    `json:"error,omitempty"`
	Finished time.Time `json:"finished,omitzero"`
}

// Updating: an update of the servers is running.
func (r *SharedStorage) Updating() bool { return r.Update != nil && r.Update.Status == "running" }

type StorageMachine struct {
	Cloud    string `json:"cloud"` // the account's name
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Location string `json:"location"`
}

// StorageBackup is another bucket, best at another provider, where the metadata
// database is backed up (when flotila runs it) and the files are copied.
type StorageBackup struct {
	// Repository: the bucket and keys are the cluster's backup repository's and
	// follow it.
	Repository bool   `json:"repository,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	Region     string `json:"region,omitempty"`
	Bucket     string `json:"bucket"`
	Path       string `json:"path"`
	// Files: the volumes' files are copied there too (server/storagecopy.go).
	Files bool `json:"files"`
	// Asked changes when somebody wants a backup now.
	Asked string `json:"asked,omitempty"`
}

// StorageReplaced says how a lost server was replaced.
type StorageReplaced struct {
	Name    string    `json:"name"`              // the lost server
	Machine string    `json:"machine,omitempty"` // still in the cloud account
	Cloud   string    `json:"cloud,omitempty"`
	New     string    `json:"new,omitempty"`
	At      time.Time `json:"at"`
	Status  string    `json:"status"` // running, succeeded, failed
	Error   string    `json:"error,omitempty"`
}

// StorageRestore is a restore of the metadata database.
type StorageRestore struct {
	From     string    `json:"from"`        // the setup whose backups
	To       time.Time `json:"to,omitzero"` // the state at this time (zero: the latest)
	Status   string    `json:"status"`      // running, succeeded
	By       string    `json:"by,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
}

// Restoring: the servers are at it, or the apps are not back yet.
func (r *SharedStorage) Restoring() bool { return r.Restore != nil && r.Restore.Status == "running" }

// SharedStorageSecrets are never answered by the API.
type SharedStorageSecrets struct {
	Password  string `json:"password"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`

	// Managed servers only.
	CAKey           string `json:"ca_key,omitempty"`
	ReplPassword    string `json:"repl_password,omitempty"`
	BackupAccessKey string `json:"backup_access_key,omitempty"`
	BackupSecretKey string `json:"backup_secret_key,omitempty"`
	BackupCipher    string `json:"backup_cipher,omitempty"`
}

// GetSharedStorage reads the record (nil when it is not set up). q: Stale
// where an old answer does no harm, nil for the leader's.
func (s *Store) GetSharedStorage(q *api.QueryOptions) (*SharedStorage, error) {
	v, _, err := s.c.Variables().Peek(sharedStoragePath, q)
	if err != nil || v == nil {
		return nil, err
	}
	r := &SharedStorage{Index: v.ModifyIndex}
	if err := json.Unmarshal([]byte(v.Items[sharedStorageSettings]), r); err != nil {
		return nil, err
	}
	return r, json.Unmarshal([]byte(v.Items[sharedStorageSecrets]), &r.SharedStorageSecrets)
}

// PutSharedStorage writes the record check-and-set on the index it was read
// at (0: it must not exist).
func (s *Store) PutSharedStorage(r *SharedStorage) error {
	set, err := json.Marshal(r)
	if err != nil {
		return err
	}
	sec, err := json.Marshal(r.SharedStorageSecrets)
	if err != nil {
		return err
	}
	return s.checkedPut(&api.Variable{Path: sharedStoragePath, ModifyIndex: r.Index,
		Items: api.VariableItems{sharedStorageSettings: string(set), sharedStorageSecrets: string(sec)}})
}

// DeleteSharedStorage forgets the record, unless it changed since index.
func (s *Store) DeleteSharedStorage(index uint64) error {
	_, err := s.c.Variables().CheckedDelete(sharedStoragePath, index, nil)
	return err
}

// StorageNode is what the node agent gives the daemon on a node.
type StorageNode struct {
	NodeID   string   `json:"node_id"`
	Servers  []string `json:"servers"`
	Role     string   `json:"role"`
	Password string   `json:"password"`
	CA       string   `json:"-"`
	Version  string   `json:"-"` // the release whose daemon the agent installs
	// Ready: the database knows the role and password.
	Ready bool   `json:"-"`
	Index uint64 `json:"-"`
}

// GetStorageNode reads a node's sign-in (nil when it has none).
func (s *Store) GetStorageNode(id string) (*StorageNode, error) {
	v, _, err := s.c.Variables().Peek(sharedStorageNodes+id, nil)
	if err != nil || v == nil {
		return nil, err
	}
	n := &StorageNode{CA: v.Items["ca"], Version: v.Items["version"], Ready: v.Items["ready"] == "true", Index: v.ModifyIndex}
	return n, json.Unmarshal([]byte(v.Items["config"]), n)
}

// PutStorageNode writes it check-and-set.
func (s *Store) PutStorageNode(n *StorageNode) error {
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	items := api.VariableItems{"config": string(b), "ca": n.CA, "version": n.Version}
	if n.Ready {
		items["ready"] = "true"
	}
	return s.checkedPut(&api.Variable{Path: sharedStorageNodes + n.NodeID, ModifyIndex: n.Index, Items: items})
}

// ListStorageNodes returns the IDs of the nodes that have a sign-in.
func (s *Store) ListStorageNodes() ([]string, error) {
	return s.namesUnder(sharedStorageNodes)
}

func (s *Store) namesUnder(prefix string) ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, prefix))
	}
	return out, nil
}

// GetStorageServer reads what an installed database server is given (nil
// when there is no such server).
func (s *Store) GetStorageServer(name string) (map[string]string, uint64, error) {
	v, _, err := s.c.Variables().Peek(sharedStorageServers+name, nil)
	if err != nil || v == nil {
		return nil, 0, err
	}
	return v.Items, v.ModifyIndex, nil
}

// PutStorageServer writes it check-and-set.
func (s *Store) PutStorageServer(name string, items map[string]string, index uint64) error {
	return s.checkedPut(&api.Variable{Path: sharedStorageServers + name, ModifyIndex: index, Items: items})
}

// ListStorageServers returns the names, those of removed servers too: a name
// is never used again.
func (s *Store) ListStorageServers() ([]string, error) { return s.namesUnder(sharedStorageServers) }

// StorageReports: what each node's agent (by node ID) and each installed
// database server (by name) said last.
func (s *Store) StorageReports() (map[string]map[string]string, error) {
	names, err := s.namesUnder(sharedStorageReports)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	for _, n := range names {
		v, _, err := s.c.Variables().Peek(sharedStorageReports+n, Stale)
		if err != nil {
			return nil, err
		}
		if v != nil {
			out[n] = v.Items
		}
	}
	return out, nil
}

// DeleteStorageReport forgets one.
func (s *Store) DeleteStorageReport(name string) error {
	_, err := s.c.Variables().Delete(sharedStorageReports+name, nil)
	return err
}

// DeleteStorageNode forgets a node's sign-in.
func (s *Store) DeleteStorageNode(id string) error {
	_, err := s.c.Variables().Delete(sharedStorageNodes+id, nil)
	return err
}

// TakeSharedStorageLease: one replica at a time looks after the nodes.
func (s *Store) TakeSharedStorageLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/cluster/storage/lease", owner, now, until)
}
