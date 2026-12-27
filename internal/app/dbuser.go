package app

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ManualDBUser is a database user the project's admin made by hand (not
// a link's, server/dbusers.go): its password sits next to the link
// users' in flotila/db-users/<db> under its name, this record under
// ManualDBUserKey(name).
type ManualDBUser struct {
	Role string `json:"role"`
	// Schema limits a postgres user to one schema (default public; made
	// when missing, owned by the shared user).
	Schema string `json:"schema,omitempty"`
	// RotateWithDB: the database's password rotation gives this user a
	// new password too (shown only by rotating the user itself).
	RotateWithDB bool      `json:"rotate_with_addon,omitempty"`
	By           string    `json:"by,omitempty"`
	Created      time.Time `json:"created"`
	Rotated      time.Time `json:"rotated,omitzero"`
}

// DecodeManualDBUser reads a stored record; an old one says
// "rotate_with_db". (Not an UnmarshalJSON: the API's body embeds the type.)
func DecodeManualDBUser(rec string) (u ManualDBUser, err error) {
	err = json.Unmarshal(RenameOldKey([]byte(rec), "rotate_with_db", "rotate_with_addon"), &u)
	return u, err
}

// ManualDBUserKey is the item of flotila/db-users/<db> with a manual
// user's record (user names start with a letter, so never clash).
func ManualDBUserKey(user string) string { return "_manual_" + user }

// ManualDBUserOf reads the user's name back from an item key ("" when it
// is not a manual user's record).
func ManualDBUserOf(key string) string {
	u, ok := strings.CutPrefix(key, "_manual_")
	if !ok {
		return ""
	}
	return u
}

var (
	manualUserRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	linkUserRe     = regexp.MustCompile(`^u_[a-z0-9_]*_[0-9a-f]{6}$`)
	pgSchemaRe     = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	reservedUsers  = []string{DBUser, "root", "postgres", "mysql", "mariadb", "pgbouncer", "public", "none", "all", "user", "current_user", "session_user", "current_role", "replicator", "admin"}
	reservedPrefix = []string{"flotila_", "tmp_", "pg_", "mysql_", "mariadb_"}
)

// ValidateManualDBUser checks a hand-made user's name and settings for a
// database of kind.
func ValidateManualDBUser(kind, name string, u ManualDBUser) error {
	if !slices.Contains(LinkRoleKinds, kind) {
		return fmt.Errorf("database users are for %s, not %s", strings.Join(LinkRoleKinds, ", "), kind)
	}
	if !manualUserRe.MatchString(name) {
		return fmt.Errorf("user: a lowercase letter, then lowercase letters, digits or _ (at most 31)")
	}
	if slices.Contains(reservedUsers, name) {
		return fmt.Errorf("user: %s is reserved", name)
	}
	for _, p := range reservedPrefix {
		if strings.HasPrefix(name, p) {
			return fmt.Errorf("user: names starting with %s are reserved", p)
		}
	}
	if linkUserRe.MatchString(name) {
		return fmt.Errorf("user: %s looks like a link's user (u_<app>_<hash>); pick another name", name)
	}
	if !slices.Contains(LinkRoles, u.Role) {
		return fmt.Errorf("role must be one of %s", strings.Join(LinkRoles, ", "))
	}
	if u.Schema != "" {
		switch {
		case kind != "postgres":
			return fmt.Errorf("schema: only for postgres (a %s user gets the database)", kind)
		case !pgSchemaRe.MatchString(u.Schema) || strings.HasPrefix(u.Schema, "pg_") || u.Schema == "information_schema":
			return fmt.Errorf("schema: lowercase letters, digits and _, not pg_* or information_schema")
		case u.Role == "owner" && u.Schema != "public":
			return fmt.Errorf("schema: an owner owns the public schema's tables; leave schema empty")
		}
	}
	return nil
}
