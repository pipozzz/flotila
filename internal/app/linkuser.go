package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// Link roles: a link with a role connects as a user of its own instead
// of the database's shared one (server/dbusers.go). owner may change the
// schema (one owner per database: it owns the tables), readwrite reads
// and writes rows, readonly only reads.
var LinkRoles = []string{"owner", "readwrite", "readonly"}

// LinkRoleKinds are the engines with users per link.
var LinkRoleKinds = []string{"postgres", "mysql", "mariadb"}

// LinkUser is the database user of an app's links with a role: the app's
// name (shortened) and a hash of its ID, at most 24 characters (MySQL
// allows 32), the same in every database the app links to.
func LinkUser(appID string) string {
	name := appID
	if i := strings.LastIndex(name, "--"); i >= 0 {
		name = name[i+2:]
	}
	name = strings.ReplaceAll(name, "-", "_")
	if len(name) > 14 {
		name = strings.TrimRight(name[:14], "_")
	}
	h := sha256.Sum256([]byte(appID))
	return "u_" + name + "_" + hex.EncodeToString(h[:3])
}

// LinkUserKey is the item of a link variable holding the password of the
// app's own user in database db (the shared password is under db).
func LinkUserKey(db string) string { return "user--" + db }

func (l DBLink) ValidateRole() error {
	if err := l.validateDatabase(); err != nil {
		return err
	}
	if l.Role == "" {
		return nil
	}
	if !slices.Contains(LinkRoles, l.Role) {
		return fmt.Errorf("database %q: role must be one of %s", l.DB, strings.Join(LinkRoles, ", "))
	}
	if l.Pooled {
		return fmt.Errorf("database %q: a link with a role cannot be pooled (the pooler signs in as the shared user)", l.DB)
	}
	if l.Kind != "" && !slices.Contains(LinkRoleKinds, l.Kind) {
		return fmt.Errorf("database %q: roles are for %s links", l.DB, strings.Join(LinkRoleKinds, ", "))
	}
	return nil
}
