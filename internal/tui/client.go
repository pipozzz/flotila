// Package tui is the terminal UI of `flotila ui`: the projects and
// environments, the apps and add-ons with their live state, an app's
// details, logs, a shell, deploys and rollbacks. It knows the server only
// through Client, so tests drive the model with a fake one.
package tui

import (
	"context"
	"fmt"
	"time"
)

// Client is what the UI needs of a flotila server. Every call but Shell
// may run at the same time as others and ends with its context.
type Client interface {
	Me(ctx context.Context) (User, error)
	Projects(ctx context.Context) ([]Project, error)
	// Usage lists the services and add-ons of a project ("": all) and
	// environment ("": all).
	Usage(ctx context.Context, project, env string) (Usage, error)
	// Alerts are the firing ones; an Error with code 403 when the user may
	// not see them.
	Alerts(ctx context.Context) ([]Alert, error)
	App(ctx context.Context, id string) (App, error)
	// Detail is what the details page shows besides the usage.
	Detail(ctx context.Context, t Target) (Detail, error)
	// Logs follows the output of one instance ("": all running ones) until
	// it ends or ctx does; each is called for one line at a time.
	Logs(ctx context.Context, t Target, instance string, each func(line string)) error
	// Deploy builds a git app or redeploys any other, and Rollback deploys
	// what RollbackTarget found; both follow it to the end, saying where it is, and
	// return the result.
	Deploy(ctx context.Context, id string, build bool, reason string, say func(string)) (string, error)
	RollbackTarget(ctx context.Context, id string) (RollbackTo, error)
	Rollback(ctx context.Context, id string, to RollbackTo, reason string, say func(string)) (string, error)
	// ShellNeedsReason: whether a shell there needs a reason first.
	ShellNeedsReason(ctx context.Context, t Target) (bool, error)
	// Shell has the terminal to itself until the session ends.
	Shell(ctx context.Context, t Target, instance, reason string) error
	// Open shows the record in the browser and returns its URL.
	Open(t Target) (string, error)
}

// RollbackTo is what a rollback deploys: a build of a git app, or the image
// of an earlier deploy (its number).
type RollbackTo struct {
	Build, Image string
	Deploy       int
}

func (r RollbackTo) String() string {
	switch {
	case r.Build == "":
		return fmt.Sprintf("%s (deploy #%d)", r.Image, r.Deploy)
	case r.Image != "":
		return "build " + r.Build + " (" + r.Image + ")"
	}
	return "build " + r.Build
}

// Error is an answer of the server that is not a success; 202 is a change
// that waits for an approval.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

const (
	KindApp   = "app"
	KindAddon = "addon"
)

// Target is the record an action is for, taken when its key was pressed.
type Target struct {
	Kind string // KindApp or KindAddon
	ID   string
	Name string // project/environment/name
}

type User struct{ Name, Role string }

type Project struct {
	Name         string
	Environments []string
	Count        map[string]int // apps and add-ons per environment
}

type Usage struct {
	Rows []UsageRow
	// MetricsError: why there is no CPU and memory use.
	MetricsError string
}

// UsageRow is an app's service or an add-on.
type UsageRow struct {
	Kind, ID, Project, Environment, Name string
	Service, AddonKind, Status           string
	Running, Desired, Unhealthy          int  // Unhealthy of the running
	CPU, MemoryMB                        *int // used now; nil: unknown
	CPUReserved, MemoryReservedMB        int
	Restarts                             int
}

type Alert struct {
	Key, Rule, Name, Detail string
	Since                   time.Time
	Silenced                bool
}

type App struct {
	Image  string
	Repo   string
	Ref    string
	Build  bool // a deploy builds (a git app with builds of its own)
	Paused bool
	Domain string
}

type Detail struct {
	App       App // apps only
	Instances []Instance
	Deploys   []Deploy // newest first
}

type Instance struct {
	ID, Service, Status, Health, Node string
	Version                           uint64
}

type Deploy struct {
	Seq                      int
	Time                     time.Time
	By, Image, Commit, Build string
	Current                  bool
}
