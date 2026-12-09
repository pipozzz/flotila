package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var tagRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var envRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

// Kind describes a database template.
type Kind struct {
	Image    string // repository, tag comes from Database.Version
	Version  string // default tag
	Port     int
	DataDir  string
	Scheme   string // URL scheme for DATABASE_URL-style links
	EnvVar   string // default env name for a link
	MemoryMB int
}

var Kinds = map[string]Kind{
	"postgres": {Image: "postgres", Version: "17-alpine", Port: 5432, DataDir: "/var/lib/postgresql/data", Scheme: "postgres", EnvVar: "DATABASE_URL", MemoryMB: 512},
	"mysql":    {Image: "mysql", Version: "8.4", Port: 3306, DataDir: "/var/lib/mysql", Scheme: "mysql", EnvVar: "DATABASE_URL", MemoryMB: 768},
	"redis":    {Image: "redis", Version: "7.4-alpine", Port: 6379, DataDir: "/data", Scheme: "redis", EnvVar: "REDIS_URL", MemoryMB: 256},
}

// DBUser is the application user created in SQL databases.
const DBUser = "app"

// Database is a single-instance database on a Nomad dynamic host volume.
// Its password lives in nomad/jobs/<name> (readable only by its own job).
type Database struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`              // postgres | mysql | redis
	Version  string    `json:"version,omitempty"` // image tag
	CPU      int       `json:"cpu,omitempty"`
	MemoryMB int       `json:"memory_mb,omitempty"`
	Backup   *DBBackup `json:"backup,omitempty"`
	Project  string    `json:"project,omitempty"`
}

// DBBackup schedules a dump of the database to the restic repository.
type DBBackup struct {
	Schedule  string `json:"schedule"` // cron
	KeepDaily int    `json:"keep_daily,omitempty"`
}

// DBLink injects a database's connection URL into an app as Env.
type DBLink struct {
	DB   string `json:"db"`
	Env  string `json:"env,omitempty"`  // default by kind: DATABASE_URL / REDIS_URL
	Kind string `json:"kind,omitempty"` // filled in by the platform
}

func (d *Database) Image() string {
	k := Kinds[d.Kind]
	return k.Image + ":" + d.Version
}

// VolumeName is the dynamic host volume holding the data.
func (d *Database) VolumeName() string { return d.Name + "-data" }

func (d *Database) Defaults() {
	k, ok := Kinds[d.Kind]
	if !ok {
		return
	}
	if d.Version == "" {
		d.Version = k.Version
	}
	if d.CPU == 0 {
		d.CPU = 500
	}
	if d.MemoryMB == 0 {
		d.MemoryMB = k.MemoryMB
	}
	if d.Backup != nil && d.Backup.KeepDaily == 0 {
		d.Backup.KeepDaily = 14
	}
}

func (d *Database) Validate() error {
	var errs []error
	if err := ValidName(d.Name); err != nil {
		errs = append(errs, err)
	}
	if _, ok := Kinds[d.Kind]; !ok {
		errs = append(errs, fmt.Errorf("kind %q: one of postgres, mysql, redis", d.Kind))
	}
	if !tagRe.MatchString(d.Version) {
		errs = append(errs, fmt.Errorf("invalid version %q", d.Version))
	}
	if d.MemoryMB < 64 {
		errs = append(errs, errors.New("memory_mb must be >= 64"))
	}
	if b := d.Backup; b != nil && strings.TrimSpace(b.Schedule) == "" {
		errs = append(errs, errors.New("backup needs a schedule"))
	}
	return errors.Join(errs...)
}

// ValidName checks a name usable as an app or database (both are Nomad job
// IDs in the same namespace, next to the platform's own jobs).
func ValidName(n string) error {
	if !nameRe.MatchString(n) {
		return fmt.Errorf("name %q: lowercase letters, digits, dashes", n)
	}
	if n == "flotila" || strings.HasPrefix(n, "flotila-") {
		return fmt.Errorf("name %q is reserved", n)
	}
	return nil
}

// ValidEnvName checks a link's env variable name.
func ValidEnvName(s string) bool { return envRe.MatchString(s) }

var projectRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// ValidProject checks a project label ("" = none). Projects are only labels
// on apps and databases; they exist while something carries them.
func ValidProject(p string) error {
	if p != "" && !projectRe.MatchString(p) {
		return fmt.Errorf("project %q: lowercase letters, digits and dashes, at most 31 characters", p)
	}
	return nil
}
