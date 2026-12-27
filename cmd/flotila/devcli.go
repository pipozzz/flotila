package main

// Developer commands: login, apps, status, logs, exec, env, deploy,
// rollback and release, all through the API with an API token.

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/gorilla/websocket"
	"github.com/muesli/cancelreader"
	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/term"
)

var devCommands = map[string]func(args []string) error{
	"login": cmdLogin, "logout": cmdLogout, "whoami": cmdWhoami, "link": cmdLink, "unlink": cmdUnlink,
	"apps": cmdApps, "status": cmdStatus, "logs": cmdLogs, "exec": cmdExec,
	"env": cmdEnv, "deploy": cmdDeploy, "rollback": cmdRollback, "builds": cmdBuilds, "undo": cmdUndo, "release": cmdRelease,
	"run": cmdRun, "maintenance": cmdMaintenance, "canary": cmdCanary,
	"approvals": cmdApprovals, "access": cmdAccess, "ci-token": cmdCIToken, "proxy": cmdProxy, "dev": cmdDevRun,
	"addon": cmdDB, "init": cmdInit, "gitops": cmdGitOps, "hooks": cmdHooks, "cron": cmdCron, "tokens": cmdTokens, "invites": cmdInvites, "nodes": cmdNodes, "doctor": cmdDoctor, "version": cmdVersion,
	"promote": cmdPromote, "open": cmdOpen, "top": cmdTop, "ui": cmdUI, "image": cmdImage, "security": cmdSecurity, "activity": cmdActivity, "comment": cmdComment, "errors": cmdErrors, "share": cmdShare, "events": cmdEvents, "cp": cmdCp, "trash": cmdTrash, "projects": cmdProjects, "pipeline": cmdPipeline, "lockdown": cmdLockdown, "announcements": cmdAnnouncements, "seal": cmdSeal, "snapshot": cmdSnapshot, "completion": cmdCompletion, "__complete": cmdComplete,
	"upgrade": cmdUpgrade, "self-update": cmdUpgrade,
	"api":     cmdAPI,
	"deploys": cmdDeploys, "domains": cmdDomains, "alerts": cmdAlerts, "incidents": cmdIncidents, "costs": cmdCosts, "metrics": cmdMetrics,
}

// cmdCIToken: flotila ci-token prints a short-lived token for this CI job
// (its OIDC ID token exchanged, see ciToken), for curl and other tools.
func cmdCIToken([]string) error {
	base := os.Getenv("FLOTILA_URL")
	if base == "" {
		base = loadConfig().URL
	}
	if base == "" {
		return errors.New("ci-token: set FLOTILA_URL")
	}
	t, err := ciToken(base)
	if err != nil {
		return err
	}
	fmt.Println(t)
	return nil
}

const devUsage = `
  flotila login [URL] [-no-browser] [-token]   sign in: approve the code it shows in the
                                               browser (signed in to the UI) and it stores
                                               the server and a new API token (cli@<host>,
                                               90 days); -token pastes a token instead
  flotila link [APP] [-p P] [-e E] [-n NAME] [-dir D]
                                               link this directory to an app (picked from
                                               a list when several match): .flotila/link,
                                               the default app of commands run here
  flotila unlink                               remove the link
  flotila init [-dir D] [-p P] [-e E] [-n NAME] [-domain D] [-port N] [-db KIND|none]
               [-upload] [-o FILE] [-no-create] [-y]
                                               set up an app from this directory:
                                               detect the stack and a database,
                                               write flotila.yaml, create the
                                               project, database and app (git
                                               remote, or built from uploads)
  flotila logout | whoami
  flotila version [-check] [-json]             this CLI's and the control plane's release;
                                               -check: a newer release and its Breaking /
                                               action needed (exit 1 when one is out)
  flotila upgrade [-check] [-version V | -latest] [-force]   (alias self-update)
                                               install the control plane's release of the
                                               CLI (checked against SHA256SUMS) in place of
                                               this binary; -check only reports
  flotila doctor [-q] [-json]                  platform health checks (admin): Raft,
                                               nodes, edge, certificates, backups,
                                               components, 2FA...; exit 0 ok, 1 warn,
                                               2 fail
  flotila doctor -a APP [-q] [-json]           diagnose one app: instances, last deploy,
                                               health, memory, CPU, edge, traffic,
                                               databases, env, volumes, alerts...;
                                               exit 1 on any failure
  flotila ci-token                             a short-lived token for this CI job from its OIDC
                                               ID token (or set FLOTILA_OIDC=true for any command)
  flotila projects [-archived|-active]         projects you can see, archived ones marked
  flotila projects archive PROJECT [-reason R] [-keep-backups] [-yes]
                                               pause every app, stop the databases after a final
                                               backup (volumes, backups stay), read-only
  flotila projects unarchive PROJECT           databases first, then the apps the archive paused
  flotila projects status PROJECT              the archive and each database's state
  flotila projects create PROJECT [-e ENV,ENV] [-description TEXT] | -f FILE
  flotila projects edit PROJECT                its settings as YAML in $EDITOR (see apps edit)
  flotila projects delete PROJECT [-yes]       an empty project; asks for the name
  flotila apps [list] [-p project] [-json]     apps you can see, with their state
  flotila apps create APP -image IMAGE [-port N] [-domain D] [-size S] | -f FILE
                                               a new app (-f: YAML as apps edit shows it)
  flotila apps edit [APP] [-yes]               the app as YAML in $VISUAL or $EDITOR; shows
                                               the plan, asks and saves (env values stay on
                                               the server: null keeps them)
  flotila apps delete APP [-yes]               shows the impact, asks for the name, moves it
                                               to the trash (flotila trash)
  flotila apps pause [-a] APP [-suspend-cron]  scale every service to 0, the edge shows a
                                               maintenance page (job, volumes, backups stay)
  flotila apps resume [-a] APP                 the counts it had when paused
  flotila apps scale [-a] APP [-s SVC] [-size NAME] [-count N] | -list
                                               set a size preset's CPU and memory (and/or the
                                               count); -list shows the sizes with cost and room
  flotila apps template-update [-a] APP [-apply [-change PATH]... [-all] [-backup]] [-json]
                                               what the newer version of the app's template
                                               changes; -apply applies those you did not change
  flotila apps deploy-key [-a] APP [-rotate|-pin] [-json]
                                               git over SSH: the public key to add to the git
                                               host and the pinned host key
  flotila apps bulk -action A [-env PROJECT/ENV] [APP...] [-count SVC=N]... [-set K=V]...
             [-unset K]... [-suspend-cron] [-json]
                                               one action on up to 50 apps, each as its own
                                               request (approvals, freezes per app): redeploy,
                                               restart (in place), pause, resume, scale,
                                               env-set, env-unset
  flotila apps clone [-a] APP PROJECT/ENV[/NAME] [-domain SVC=DOMAIN]... [-values | -no-values]
             [-suspend-cron]                   a new app from APP's spec in another environment
                                               or project; links follow databases of the same
                                               name, env values only for the project's admin
  flotila trash [list] PROJECT [-json]         deleted apps and databases kept for the
                                               project's trash_days
  flotila trash restore PROJECT/ENV/NAME       bring one back (domains and edge ports
                                               re-checked)
  flotila trash purge PROJECT/ENV/NAME [-data] remove it for good now (-data: volumes)
  flotila pipeline status [-p PROJECT] [-json] each app of the release pipeline per stage:
                                               soaking, held and why, waiting for approval
  flotila lockdown on -reason R [-scope P] [-allow USER/ID]... [-revoke-sessions] [-revoke-tokens]
                                               stop changes while you investigate (admin)
  flotila lockdown off | status [-json]        lift it, or show it
  flotila announcements [-all] [-json]         the announcements shown to you now (commands
                                               print new ones on stderr, checked hourly)
  flotila status  -a APP                       instances (service, node, health)
  flotila logs    -a APP [-s service | -run RUN] [-task T] [-n bytes] [-f]
  flotila logs search [-saved NAME] [-p project] [-e env] [-app NAME] [-s service]
             [-level L] [-q TEXT] [-trace ID] [-scope S] [-range R] [-n lines] [-json]
             [-save NAME [-shared]] | -list   central logs of many apps; saved searches
  flotila exec    -a APP [-s service] [-i instance] [-task T]   a shell in a running instance
  flotila proxy   TARGET [-p port] [-i instance] [-pool] [-member N] [-management] [-grpc] [-native]
                                               a local port tunnelled to a database
                                               (TARGET project/environment/db) or an
                                               app's service (…/app[/service]) through
                                               the control plane, for psql, a GUI
                                               client or a debugger
  flotila dev [-a APP] [-role readonly|readwrite] [-ttl 1h] [-env-file FILE] [-reason R] -- CMD ARGS...
                                               run a local command against the app's linked
                                               databases: temporary credentials (postgres,
                                               mysql, mariadb) through local tunnels, the
                                               link's variables (DATABASE_URL...) set; the
                                               credentials are revoked when CMD exits
  flotila cp SRC DST [-max 1G] [-q] [-task T] copy files to or from a running instance:
                                               one side [db:]project/environment/name
                                               [/service][:instance]:/path, the other a
                                               local file or directory (- : a tar stream
                                               on stdin/stdout); directories, modes and
                                               links kept, progress on stderr
  flotila env     -a APP                       variable names (values are write-only)
  flotila env set   -a APP KEY=VALUE...        set variables and deploy
  flotila env unset -a APP KEY...              remove variables and deploy
  flotila env history -a APP                   who changed which variables, by version
  flotila env rollback -a APP VERSION          put a version's variables back and deploy
  flotila env rotate [-a APP|-g GROUP] [-s SVC] [-format F] KEY...
                                               new generated values of the same shape
                                               (secrets the apps make up; never shown)
  flotila env rotate -schedule [-p PROJECT|-a APP]
                                               the project's scheduled rotation: each
                                               key, when it rotates next, or why not
  flotila env stale [-p PROJECT] [-all]       secret keys older than the project's
                                               secrets policy, per app and env group
  flotila env stale -a APP                     when each of an app's keys last changed
  flotila env [set|unset] -g GROUP ...         the same for an env group (set creates
                                               it); apps taking it are redeployed
  flotila env [set|unset] -a APP -s SERVICE ...
                                               a service's own env (over the app's)
  flotila env import -a APP [-s SERVICE]|-g GROUP FILE|- [-replace] [-dry-run]
                                               set what a .env file says (one change;
                                               -replace also removes keys it lacks)
  flotila env create PROJECT NAME -from ENV [-ttl 8h] [-data previews]
                                               a copy of an environment; with -ttl it
                                               is removed when that runs out
  flotila env matrix [-p PROJECT] [APP] [-json]
                                               one app's env keys across the
                                               environments: set, missing, equal
                                               values (#n), env groups; no values
  flotila env matrix copy -from ENV [-to ENV,...] [-dry-run] [APP] KEY
                                               copy a key's value (KEY or service:KEY)
                                               to other environments on the server
  flotila env diff [-p PROJECT] FROM TO [-json]
                                               two environments side by side: apps
                                               and databases by name, images, settings,
                                               env keys (values only equal/different)
  flotila env extend PROJECT NAME -ttl 4h      expire 4h from now
  flotila env keep|delete PROJECT NAME         no expiry; remove now (-purge: volumes)
  flotila env schedule PROJECT [ENV]           environment schedules: show; set with
                                               -pause CRON -resume CRON [-tz ZONE]
                                               [-exclude APPS] [-suspend-cron]; -now
                                               pause|resume until the next entry; -delete
  flotila deploy  -a APP [-image IMAGE] [-ref REF] [-dir DIR] [-wait]
                                               new image, or build a git app (ref, or
                                               the local directory DIR as it is)
  flotila deploy  -a APP -at TIME [-image IMAGE] [-note TEXT]
                                               schedule it (RFC 3339 or 2h from now;
                                               without -image a redeploy)
  flotila deploy  -a APP -scheduled|-cancel ID list or cancel scheduled deploys
  flotila promote [-p PROJECT] FROM TO [APP...] [-resources] [-env keys|values]
                  [-no-image] [-dry-run]       the source's images (and optionally cpu/
                                               memory, missing env keys) to the same
                                               apps of TO, as PATCHes: approvals and
                                               freezes apply
  flotila rollback -a APP [BUILD]              deploy the previous (or that) build
  flotila builds  -a APP [BUILD] [-n N] [-json] the app's builds, failed ones with why;
                                               with BUILD: why it failed, a hint, the
                                               matching log lines
  flotila builds findings -a APP [BUILD] [-all] [-json]
                                               the secret scan of the newest (or that)
                                               build: file, line, rule, hash
  flotila undo [-a APP] [-dry-run] [-json]     undo the app's last change (settings, env,
                                               scale, image, pause) unless it changed since
  flotila release -a APP [retry]               the release command's last run
  flotila run     -a APP [-i] [-timeout D] [-d] -- COMMAND [ARGS...]
                                               a one-off command with the app's image,
                                               env and databases (-i: a terminal,
                                               default when stdin is one; -d: start
                                               and print its ID)
  flotila cron    -a APP                       cron entries: schedule, next and last run
  flotila cron    -a APP runs NAME [-n 20] [-status failed] [-log] [-json]
                                               an entry's runs of the last 30 days: exit
                                               code, duration, the last lines of output
  flotila cron    -a APP run NAME              start a run now (deployer)
  flotila canary -a APP [promote|abort|weight N] [-s service]
                                               a canary or blue-green version waiting
                                               for promotion: show, promote, abort, or
                                               the % of traffic it gets
  flotila maintenance -a APP [on|off] [-s service] [-m MESSAGE] [-allow IPS]
                                               the edge answers with a maintenance
                                               page (all services with a domain;
                                               -allow: comma-separated IPs/CIDRs
                                               that still get through)
  flotila addon list [-p PROJECT] [-json]      databases and services you can see
  flotila addon create DB -kind KIND [-version V] [-size S] [-link APP] | -f FILE [-link APP]
                                               a new add-on, linked to an app of its environment
  flotila addon edit DB | delete DB [-yes]     like apps edit and apps delete
  flotila addon upgrade DB VERSION [-name NEW] [-switch] [-nowait]
                                               a major version upgrade into a new
                                               database (default name <db>-<major>):
                                               backup, copy, row counts checked;
                                               -switch moves the apps over when the
                                               check passed (else POST …/switch)
  flotila addon dump DB [-o FILE] [-backup latest|ID] [-masked|-unmasked]
                                               a dump (pg_dump, gzipped mysqldump,
                                               mongodump, redis RDB, libSQL file) of
                                               the live database or a backup, to FILE
                                               (default: the name the server gives;
                                               - for stdout); masked by the database's
                                               masking rules when it has any
                                               (-unmasked: the project's admins)
  flotila addon connect DB [-rw] [-ttl MIN] [-m REASON] [-print] [-keep]
                                               your own temporary user (readonly;
                                               -rw for admins) through a tunnel, in
                                               psql or mysql; revoked when it exits
  flotila addon schema DB [TABLE] [-schema S] [-q TEXT] [-limit N] [-json]
                                               tables and views with row estimates
                                               and sizes (postgres, mysql, mariadb),
                                               or one table's columns, indexes and
                                               foreign keys (TABLE or schema.table)
  flotila addon query DB SQL|- [-write] [-explain plan|analyze] [-json]
                                               a statement in the SQL console (read-
                                               only; -write for admins), or its plan
                                               as a tree with hints (-explain; analyze
                                               runs it and rolls back)
  flotila addon query DB -saved NAME [-p name=value]... [-csv]
                                               a saved or built-in query (largest
                                               tables, blocking locks, slow queries…)
                                               with typed parameters; -list lists them
  flotila addon backup DB [-pin] [-note TEXT]
                                               run the backup now; -pin: retention
                                               keeps its snapshots (both repositories)
  flotila addon pin|unpin DB SNAPSHOT [-note TEXT] [-copy]
                                               pin a snapshot with a note, or unpin it
                                               (-copy: in the second repository;
                                               unpin: the project's admins)
  flotila addon users DB | users create DB NAME [-role R] [-schema S] [-rotate-with-db]
  flotila addon users rotate|delete DB NAME [-json]
                                               the database's users (per link and made
                                               by hand); create, rotate (password shown
                                               once) or drop one (the project's admins)
  flotila addon restore DB SNAPSHOT|latest -table T[,T] [-original [-replace]]
                    [-from DB] [-copy] [-nowait] | -list
                                               restore chosen tables of a backup
                                               (admins): <table>_restored_<time>
                                               next to them, or -original names
                                               (-replace: their rows, backed up
                                               first); -list prints the tables
  flotila addon refresh DB [-status] [-nowait]
                                               restore the refresh source's latest
                                               backup into DB now (admins) and follow
                                               it; -status: the setting and last runs
  flotila addon import DB [URL|-] [-skip-backup] [-nowait] | -status | -cancel
                                               fill DB from an external database
                                               (admins): the URL from the argument,
                                               stdin (-) or FLOTILA_IMPORT_URL
  flotila approvals [-all] [approve|reject ID [-m COMMENT] [-force]]
                                               changes waiting in protected
                                               environments: list, approve (applies
                                               it) or reject (or withdraw your own)
  flotila hooks -a APP [create NAME [-tags v*,1.*] [-secret]|delete NAME]
                                               deploy hooks: secret URLs that deploy
                                               the app (POST; ?tag= for an image
                                               tag, ?ref= for a git app's build)
  flotila tokens [-u USER]                     API tokens: id, name, last used, expiry
  flotila tokens create NAME [-expires 90d] [-projects P,Q] [-role R] [-scope deploy,logs]
                                               a new token (printed once; -expires is
                                               required when the cluster sets a
                                               maximum lifetime; -scope: only that work)
  flotila tokens revoke ID [-u USER]           revoke a token (-u: a user's, admin)
  flotila tokens unused [-days 30]             every user's tokens idle that long (admin)
  flotila invites                              pending user invitations (admin)
  flotila invites create ROLE [-email ADDRESS] [-expires 7d] [-projects P,Q]
                [-bind P=ROLE,...] [-teams T,...] [-2fa]
                                               a single-use link to make an account
                                               (printed once; mailed with -email when
                                               an email channel exists)
  flotila invites revoke ID                    revoke a pending invite
  flotila nodes maintenance [list] [-node NODE]
                                               node maintenance windows (admin)
  flotila nodes maintenance add NODE -duration 2h [-start TIME|+30m] [-reason R]
                [-deadline 10m] [-force]       drain the node for the window, eligible
                                               again after it (-force: even when no
                                               other node can take its work)
  flotila nodes maintenance end|cancel ID      end an active window now; cancel a
                                               scheduled one
  flotila access [-all]                        just-in-time access requests (yours
                                               and those you decide)
  flotila access request -p PROJECT [-role admin] -for 2h -reason TEXT [-break-glass]
                                               ask for a higher role in a project
  flotila access approve|reject|revoke|cancel ID [-m NOTE]
  flotila open [APP|TERM] [-logs|-metrics|-deploys|-activity|-site] [-print]
                                               the app's page in the UI (no APP: the
                                               overview), or its first domain (-site),
                                               in the browser; -print only prints it;
                                               a TERM is searched for (any name)
  flotila image inspect IMAGE [-p P] [-json]   what the image's config says: ports, volumes,
                                               user, health check (read by the cluster with
                                               its registry credentials)
  flotila security [APP] [-fix] [-json]        the app's security checklist (non-root, read-only,
                                               capabilities, secrets in files, headers, image);
                                               -fix applies the safe fixes as one PATCH
  flotila security -p P [-e E] [-json]         a project's apps by security score, lowest first
  flotila activity [APP] [-kinds K,..] [-n 50] [-before C] [-json]
                                               the app's timeline: deploys with what changed,
                                               builds, env keys, scaling, alerts, incidents
  flotila comment [-a APP] -deploy SEQ|-build ID|-approval ID|-incident ID [TEXT|-]
                                               the comment thread on a deploy, build, approval
                                               or incident; with TEXT adds a comment (Markdown,
                                               @user/@team mentions); -edit N, -delete N
  flotila errors [APP] [-status open|resolved|ignored|all] [-json]
                                               the app's error groups from central logs:
                                               count, last 24 hours, new and regressions
  flotila errors show|resolve|ignore|reopen ID [-a APP]
                                               one group's latest occurrence; change its status
  flotila share logs|trace|deploy|error ... [-expires 24h] [-public] [-title T]
                                               a link to a frozen, masked snapshot of a log
                                               search, a trace, a deploy diff or an error group
                                               (signed-in project members, or anyone when
                                               allowed); list [-p P], revoke ID
  flotila events [-p P] [-type T] [-name ID] [-field PATH] [-n 50] [-before SEQ] [-diff] [-json]
                                               the event log, newest first; -diff prints
                                               what each write changed (secrets only as
                                               changed)
  flotila deploys [-a APP] [-json]             the app's last deploys: when, who, image, commit,
                                               what changed
  flotila domains [-p P] [-json]               domains with their app and (admins) the state of
                                               the certificate the edge serves
  flotila alerts [-json]                       firing alerts (admin)
  flotila incidents [-p P] [-json] | ack|resolve ID
                                               open on-call incidents; acknowledge or resolve one
  flotila costs [-p P] [-json]                 reserved and used CPU, memory and monthly cost per
                                               app and add-on
  flotila metrics [-a APP] [-range 1h|6h|24h|7d|15d] [-json]
                                               CPU, memory, requests, errors and latency: now,
                                               average, maximum and a sparkline
  flotila ui [-p P] [-e E]                     the terminal UI: projects, apps and add-ons
                                               live, logs, shell, deploy and rollback by key
  flotila top [-p P] [-e E] [-sort cpu|mem|restarts|name] [-n 2s] [-once] [-json]
                                               live CPU, memory, instances and restarts
                                               of services and databases against what
                                               they reserve, redrawn every -n
  flotila api [METHOD] /api/PATH [-d JSON|@FILE|-] [-H "Name: value"] [-i]
                                               call any API route with the CLI's token (GET, or
                                               POST with -d); -i prints status and headers
  flotila api -list [TEXT]                     the API's routes
  flotila completion bash|zsh|fish             the shell completion script (commands,
                                               flags, app/database/project names)
  flotila gitops PROJECT [sync [-apply]]      the project's sync from flotila.yaml in
                                               git: source, status, drift, recent runs;
                                               sync checks now (-apply: also apply
                                               drift, admin)
  flotila seal [-p PROJECT] [-key PUBKEY] KEY=VALUE... | KEY=-
                                               encrypt env values for flotila.yaml with
                                               the cluster's public key (sealed:v1:...);
                                               only the server opens them on plan/apply;
                                               KEY=- reads the value from stdin; -p binds
                                               them to a project; -key seals offline
  flotila seal -print-key                      the cluster's public key (for -key)

APP and DB are <project>/<environment>/<name> or <project>--<environment>--<name>;
without -a: FLOTILA_APP, else the directory's link (flotila link), else the
single app of ./flotila.yaml. GROUP is <project>/<name> (project-wide) or
<project>/<environment>/<name>. login stores URL and token in
~/.config/flotila/config.json; FLOTILA_URL and FLOTILA_TOKEN override it.
`

// cliConfig is what login stores.
type cliConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func configPath() (string, error) {
	if p := os.Getenv("FLOTILA_CONFIG"); p != "" {
		return p, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "flotila", "config.json"), nil
}

func loadConfig() cliConfig {
	var c cliConfig
	if p, err := configPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			json.Unmarshal(b, &c)
		}
	}
	return c
}

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	paste := fs.Bool("token", false, "paste an API token made in the UI instead of approving in the browser")
	noBrowser := fs.Bool("no-browser", false, "print the approval link instead of opening a browser")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	c := loadConfig()
	in := bufio.NewReader(os.Stdin)
	if len(pos) > 0 {
		c.URL = pos[0]
	}
	if c.URL == "" {
		fmt.Fprint(os.Stderr, "Server URL (https://admin.example.com): ")
		line, _ := in.ReadString('\n')
		c.URL = strings.TrimSpace(line)
	}
	if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return usagef("server URL %q: want https://host", c.URL)
	}
	c.URL = strings.TrimRight(c.URL, "/")
	var tok []byte
	switch {
	case !*paste && term.IsTerminal(int(os.Stdin.Fd())):
		// The browser login: approve in the UI, no token to copy.
		t, err := browserLogin(c.URL, !*noBrowser)
		if err != nil {
			return err
		}
		tok = []byte(t)
	case term.IsTerminal(int(os.Stdin.Fd())):
		fmt.Fprint(os.Stderr, "API token (Account → API tokens in the UI): ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		tok = b
	default: // a token piped in (scripts)
		line, _ := in.ReadString('\n')
		tok = []byte(line)
	}
	c.Token = strings.TrimSpace(string(tok))
	if c.Token == "" {
		return errors.New("no token")
	}
	cl := newClientFrom(c.URL, c.Token)
	var me struct{ Name, Role string }
	if err := cl.getJSON("/api/me", &me); err != nil {
		return err
	}
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	fmt.Printf("Signed in to %s as %s (%s).\n", c.URL, me.Name, me.Role)
	return nil
}

func cmdLogout([]string) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Println("Signed out (the token itself stays valid until you revoke it in the UI).")
	return nil
}

func cmdWhoami(args []string) error {
	fs := flag.NewFlagSet("whoami", flag.ContinueOnError)
	asJSON := jsonFlag(fs)
	if pos, err := parseInterleaved(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return usagef("usage: flotila whoami [-json]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var me struct {
		Name, Role, Via string
		Projects        []string
	}
	if err := c.getJSON("/api/me", &me); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("%s (%s via %s) at %s", me.Name, me.Role, me.Via, c.base)
	if len(me.Projects) > 0 {
		fmt.Printf(", projects %s", strings.Join(me.Projects, ", "))
	}
	fmt.Println()
	return nil
}

// appFlags parses -a (and -s) plus the command's own flags.
type appArgs struct {
	fs      *flag.FlagSet
	app     *string
	service *string
	quiet   bool // the command names the implicit app itself (status)
}

func newAppFlags(name string, withService bool) appArgs {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	a := appArgs{fs: fs, app: fs.String("a", os.Getenv("FLOTILA_APP"), "app: project/environment/name")}
	if withService {
		a.service = fs.String("s", "", "service (default: all, or the first for exec)")
	}
	return a
}

// appID turns project/environment/name into the API's ID.
func (a appArgs) appID() (string, error) {
	id := strings.TrimSpace(*a.app)
	if id == "" {
		var from string
		if id, from = implicitApp(); id != "" && !a.quiet {
			// Say which app a command without -a works on.
			fmt.Fprintf(os.Stderr, "%s (from %s)\n", strings.ReplaceAll(id, app.Sep, "/"), from)
		}
	}
	if id == "" {
		return "", usagef("which app? -a project/environment/name, FLOTILA_APP, or flotila link in this directory")
	}
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	return id, nil
}

func appPath(id string, rest ...string) string { return recordPath("apps", id, rest...) }

// recordPath: kind is "apps" or "addons".
func recordPath(kind, id string, rest ...string) string {
	return "/api/" + kind + "/" + url.PathEscape(id) + strings.Join(rest, "")
}

func cmdApps(args []string) error {
	if ok, err := recordCmd("app", args); ok {
		return err
	}
	if len(args) > 0 && args[0] == "clone" {
		return appsClone(args[1:])
	}
	if len(args) > 0 && (args[0] == "pause" || args[0] == "resume") {
		return appsPause(args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "bulk" {
		return appsBulk(args[1:])
	}
	if len(args) > 0 && args[0] == "scale" {
		return appsScale(args[1:])
	}
	if len(args) > 0 && args[0] == "template-update" {
		return appsTemplateUpdate(args[1:])
	}
	if len(args) > 0 && args[0] == "deploy-key" {
		return appsDeployKey(args[1:])
	}
	if len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("apps", flag.ContinueOnError)
	project := fs.String("p", "", "only this project")
	asJSON := jsonFlag(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var apps []struct {
		ID, Project, Environment, Name, Image, Status string
		Running, Count                                int
		Domains                                       []string
		Paused                                        *time.Time
	}
	b, _, err := c.do("GET", "/api/apps", nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return printProjectJSON(b, *project)
	}
	if err := json.Unmarshal(b, &apps); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP\tSTATE\tINSTANCES\tIMAGE\tDOMAINS")
	for _, a := range apps {
		if *project != "" && a.Project != *project {
			continue
		}
		if a.Paused != nil {
			a.Status = "paused"
		}
		fmt.Fprintf(tw, "%s/%s/%s\t%s\t%d/%d\t%s\t%s\n", a.Project, a.Environment, a.Name, a.Status, a.Running, a.Count, a.Image, strings.Join(a.Domains, " "))
	}
	return tw.Flush()
}

// appsPause: flotila apps pause|resume [-a] APP [-suspend-cron].
func appsPause(verb string, args []string) error {
	a := newAppFlags("apps "+verb, false)
	var suspend *bool
	if verb == "pause" {
		suspend = a.fs.Bool("suspend-cron", false, "also suspend the app's cron entries until the resume")
	}
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	} else if len(pos) > 1 {
		return usagef("usage: flotila apps %s [-a] APP", verb)
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	body := map[string]any{}
	if suspend != nil && *suspend {
		body["suspend_cron"] = true
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var res struct {
		PausedCounts map[string]int `json:"paused_counts"`
		Counts       map[string]int `json:"counts"`
		Paused       *struct {
			Cron []string `json:"cron"`
		} `json:"paused"`
	}
	if err := c.doJSON("POST", appPath(id, "/"+verb), body, &res); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	shown := strings.ReplaceAll(id, "--", "/")
	counts := res.Counts
	if verb == "pause" {
		counts = res.PausedCounts
	}
	var parts []string
	for svc, n := range counts {
		parts = append(parts, fmt.Sprintf("%s=%d", svc, n))
	}
	slices.Sort(parts)
	if verb == "pause" {
		fmt.Printf("paused %s (counts kept: %s)\n", shown, strings.Join(parts, " "))
		if res.Paused != nil && len(res.Paused.Cron) > 0 {
			fmt.Printf("  cron suspended: %s\n", strings.Join(res.Paused.Cron, " "))
		}
	} else {
		fmt.Printf("resumed %s (%s)\n", shown, strings.Join(parts, " "))
	}
	return nil
}

// appsBulk: flotila apps bulk -action ACTION [-env P/E] [APP...].
func appsBulk(args []string) error {
	fs := flag.NewFlagSet("apps bulk", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	action := fs.String("action", "", "redeploy, restart, pause, resume, scale, env-set or env-unset")
	env := fs.String("env", "", "every app of this environment (PROJECT/ENV), with or instead of APPs")
	counts := map[string]int{}
	fs.Func("count", "scale: SERVICE=N (repeat)", func(v string) error {
		svc, n, ok := strings.Cut(v, "=")
		c, err := strconv.Atoi(n)
		if !ok || svc == "" || err != nil {
			return usagef("-count SERVICE=N")
		}
		counts[svc] = c
		return nil
	})
	set := map[string]string{}
	fs.Func("set", "env-set: KEY=VALUE (repeat)", func(v string) error {
		k, val, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return usagef("-set KEY=VALUE")
		}
		set[k] = val
		return nil
	})
	var unset []string
	fs.Func("unset", "env-unset: KEY (repeat)", func(v string) error { unset = append(unset, v); return nil })
	suspend := fs.Bool("suspend-cron", false, "pause: also suspend the apps' cron entries")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	act := strings.ReplaceAll(*action, "-", "_")
	if act == "" {
		return usagef("usage: flotila apps bulk -action redeploy|restart|pause|resume|scale|env-set|env-unset [-env PROJECT/ENV] [APP...]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var ids []string
	for _, p := range pos {
		if strings.Count(p, "/") == 2 {
			p = strings.ReplaceAll(p, "/", "--")
		}
		ids = append(ids, p)
	}
	if *env != "" {
		proj, e, ok := strings.Cut(*env, "/")
		if !ok || proj == "" || e == "" {
			return usagef("-env PROJECT/ENV")
		}
		var apps []struct{ ID, Project, Environment string }
		if err := c.getJSON("/api/apps", &apps); err != nil {
			return err
		}
		for _, a := range apps {
			if a.Project == proj && a.Environment == e {
				ids = append(ids, a.ID)
			}
		}
	}
	if len(ids) == 0 {
		return usagef("which apps? APP... (project/environment/name) or -env PROJECT/ENV")
	}
	body := map[string]any{"ids": ids, "action": act}
	switch {
	case len(counts) > 0:
		body["counts"] = counts
	case len(set) > 0:
		body["env"] = set
	case len(unset) > 0:
		body["keys"] = unset
	}
	if *suspend {
		body["suspend_cron"] = true
	}
	path := "/api/apps/bulk" // FLOTILA_OVERRIDE_FREEZE=true: through a freeze (admins)
	var res struct {
		Results []struct {
			ID, Status, Error, Approval string
			Code                        int
		} `json:"results"`
		Summary map[string]int `json:"summary"`
	}
	in, _ := json.Marshal(body)
	out, _, err := c.do("POST", path, in)
	if err != nil {
		return err
	}
	if *asJSON {
		if err := printBody(out); err != nil {
			return err
		}
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(textOut(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP\tRESULT\tDETAIL")
	for _, r := range res.Results {
		detail := r.Error
		if r.Approval != "" {
			detail = "approval " + r.Approval
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", strings.ReplaceAll(r.ID, "--", "/"), r.Status, detail)
	}
	tw.Flush()
	sayf("%d done, %d pending approval, %d skipped, %d failed\n", res.Summary["done"], res.Summary["pending approval"], res.Summary["skipped"], res.Summary["failed"])
	if res.Summary["failed"] > 0 {
		return fmt.Errorf("%d of %d apps failed", res.Summary["failed"], len(res.Results))
	}
	if res.Summary["pending approval"] > 0 {
		return exitCode(exitApproval)
	}
	return nil
}

// appsClone: flotila apps clone [-a] APP PROJECT/ENV[/NAME].
func appsClone(args []string) error {
	a := newAppFlags("apps clone", false)
	domains := map[string][]string{}
	a.fs.Func("domain", "SERVICE=DOMAIN for the clone (repeat; default: no domains)", func(v string) error {
		svc, d, ok := strings.Cut(v, "=")
		if !ok || svc == "" || d == "" {
			return usagef("-domain SERVICE=DOMAIN")
		}
		domains[svc] = append(domains[svc], d)
		return nil
	})
	values := a.fs.Bool("values", false, "copy env values and secret files (the source project's admin; the default for them)")
	noValues := a.fs.Bool("no-values", false, "only env keys, with empty values, and no secret files")
	suspend := a.fs.Bool("suspend-cron", false, "the clone's cron entries start suspended")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 2 {
		*a.app = pos[0]
		pos = pos[1:]
	}
	if len(pos) != 1 {
		return usagef("usage: flotila apps clone [-a] APP PROJECT/ENV[/NAME]")
	}
	if *values && *noValues {
		return usagef("-values or -no-values, not both")
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	parts := strings.Split(pos[0], "/")
	if len(parts) < 2 || len(parts) > 3 {
		return usagef("target %q: PROJECT/ENV or PROJECT/ENV/NAME", pos[0])
	}
	body := map[string]any{"project": parts[0], "environment": parts[1], "suspend_cron": *suspend}
	if len(parts) == 3 {
		body["name"] = parts[2]
	}
	if len(domains) > 0 {
		body["domains"] = domains
	}
	if *values || *noValues {
		body["env_values"] = *values
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var res struct {
		App       string   `json:"app"`
		Status    string   `json:"status"`
		Approval  string   `json:"approval"`
		BuildID   string   `json:"build_id"`
		EnvKeys   []string `json:"env_keys"`
		EnvValues bool     `json:"env_values"`
		Links     []struct {
			From, To, Env, Status string
		} `json:"links"`
		Dropped  []string `json:"dropped"`
		Warnings []string `json:"warnings"`
	}
	if err := c.doJSON("POST", appPath(id, "/clone"), body, &res); err != nil {
		return err
	}
	if *asJSON {
		if err := c.printAnswer(); err != nil {
			return err
		}
	}
	shown := strings.ReplaceAll(res.App, "--", "/")
	switch {
	case res.Status == "pending approval":
		sayf("%s waits for an approval (%s)\n", shown, res.Approval)
	case res.BuildID != "":
		sayf("created %s; building (%s)\n", shown, res.BuildID)
	default:
		sayf("created %s\n", shown)
	}
	for _, l := range res.Links {
		if l.Status == "linked" {
			sayf("  link %s -> %s\n", strings.ReplaceAll(l.From, "--", "/"), strings.ReplaceAll(l.To, "--", "/"))
		} else {
			sayf("  link %s dropped: no database of that name in the target environment\n", strings.ReplaceAll(l.From, "--", "/"))
		}
	}
	if len(res.EnvKeys) > 0 && !res.EnvValues {
		sayf("  env keys without values (set them with flotila env set -a %s): %s\n", shown, strings.Join(res.EnvKeys, " "))
	}
	for _, d := range res.Dropped {
		say("  not copied:", d)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if res.Status == "pending approval" {
		return exitCode(exitApproval)
	}
	return nil
}

type instance struct {
	ID, Node, Status, Service string
	Version                   uint64
	Healthy                   *bool
	Tasks                     map[string]string // sidecar, init and post_stop tasks
}

// hasTask: the instance's service has the task (the app's own, or one of
// its sidecars).
func (in instance) hasTask(task string) bool {
	_, ok := in.Tasks[task]
	return task == "" || task == "app" || ok
}

func (c *client) instances(id, service string) ([]instance, error) {
	return c.instancesOf("apps", id, service)
}

// instancesOf: kind is "apps" or "addons".
func (c *client) instancesOf(kind, id, service string) ([]instance, error) {
	var all []instance
	if err := c.getJSON(recordPath(kind, id, "/status"), &all); err != nil {
		return nil, err
	}
	var out []instance
	for _, in := range all {
		if service == "" || in.Service == service {
			out = append(out, in)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].Version > out[j].Version
	})
	return out, nil
}

// firstRunning: the ID of the first running instance with the task.
func firstRunning(ins []instance, task string) string {
	for _, in := range ins {
		if in.Status == "running" && in.hasTask(task) {
			return in.ID
		}
	}
	return ""
}

func cmdStatus(args []string) error {
	a := newAppFlags("status", true)
	asJSON := jsonFlag(a.fs)
	if err := parseFlags(a.fs, args); err != nil {
		return err
	}
	if strings.TrimSpace(*a.app) == "" {
		if id, from := implicitApp(); id != "" {
			sayf("App %s (from %s)\n", strings.ReplaceAll(id, app.Sep, "/"), from)
			a.quiet = true
		}
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	ins, err := c.instances(id, *a.service)
	if err != nil {
		return err
	}
	if *asJSON {
		return printListJSON(c.last, "service", *a.service)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tINSTANCE\tSTATE\tHEALTH\tVERSION\tNODE")
	for _, in := range ins {
		h := "-"
		if in.Healthy != nil {
			h = map[bool]string{true: "healthy", false: "unhealthy"}[*in.Healthy]
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", in.Service, in.ID, in.Status, h, in.Version, in.Node)
	}
	if len(ins) == 0 {
		fmt.Fprintln(tw, "(no instances)")
	}
	return tw.Flush()
}

func cmdLogs(args []string) error {
	if len(args) > 0 && args[0] == "search" {
		return cmdLogSearch(args[1:])
	}
	a := newAppFlags("logs", true)
	follow := a.fs.Bool("f", false, "follow new output")
	tail := a.fs.Int("n", 16<<10, "bytes of earlier output per instance")
	run := a.fs.String("run", "", "a one-off run (its ID from flotila run -d)")
	task := a.fs.String("task", "", "a sidecar, init or post_stop task (default: the app's own)")
	asJSON := jsonFlag(a.fs)
	if err := parseFlags(a.fs, args); err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *run != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		q := url.Values{"run": {id + "--run-" + *run}, "tail": {fmt.Sprint(*tail)}, "follow": {fmt.Sprint(*follow)}}
		body, err := c.stream(ctx, appPath(id, "/logs?"+q.Encode()))
		if err != nil {
			return err
		}
		defer body.Close()
		if *asJSON {
			return logLines(body, func(line string) error { return printLogLine(logLine{Run: *run, Line: line}) })
		}
		io.Copy(os.Stdout, body)
		return nil
	}
	ins, err := c.instances(id, *a.service)
	if err != nil {
		return err
	}
	var running []instance
	for _, in := range ins {
		if in.Status == "running" && in.hasTask(*task) {
			running = append(running, in)
		}
	}
	if len(running) == 0 {
		if *task != "" {
			return fmt.Errorf("no running instance with a task %s", *task)
		}
		return errors.New("no running instance")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return c.instanceLogs(ctx, "apps", id, running, *task, *tail, *follow, func(in instance, line string) {
		if *asJSON {
			printLogLine(logLine{Service: in.Service, Instance: in.ID, Task: *task, Line: line})
			return
		}
		fmt.Println(logPrefix(in, len(running)) + line)
	}, nil)
}

// logPrefix names a line's instance when there are several.
func logPrefix(in instance, n int) string {
	if n < 2 {
		return ""
	}
	return in.Service + "/" + in.ID + " | "
}

// instanceLogs streams the logs of several instances at once, calling each
// for one line at a time and failed (or nil) for one that cannot be read,
// until all of them end or ctx does (no error).
func (c *client) instanceLogs(ctx context.Context, kind, id string, ins []instance, task string, tail int, follow bool, each func(in instance, line string), failed func(instance, error)) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	errs := make(chan error, len(ins))
	for _, in := range ins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := url.Values{"alloc": {in.ID}, "tail": {fmt.Sprint(tail)}, "follow": {fmt.Sprint(follow)}}
			if task != "" {
				q.Set("task", task)
			}
			body, err := c.stream(ctx, recordPath(kind, id, "/logs?"+q.Encode()))
			if err != nil {
				errs <- err
				if failed != nil {
					mu.Lock()
					defer mu.Unlock()
					failed(in, err)
				}
				return
			}
			defer body.Close()
			logLines(body, func(line string) error {
				mu.Lock()
				defer mu.Unlock()
				each(in, line)
				return nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	if ctx.Err() != nil {
		return nil
	}
	return <-errs
}

// logLine is what logs -json prints for each line of output.
type logLine struct {
	Service  string `json:"service,omitempty"`
	Instance string `json:"instance,omitempty"`
	Task     string `json:"task,omitempty"`
	Run      string `json:"run,omitempty"`
	Line     string `json:"line"`
}

func printLogLine(l logLine) error { return json.NewEncoder(os.Stdout).Encode(l) }

// logLines calls each for every line of a log stream until it ends.
func logLines(r io.Reader, each func(string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if err := each(sc.Text()); err != nil {
			return err
		}
	}
	return nil
}

func cmdExec(args []string) error {
	a := newAppFlags("exec", true)
	inst := a.fs.String("i", "", "instance (from status; default the first running)")
	task := a.fs.String("task", "", "a sidecar of the service (default: the app's own task)")
	sf := addSessionFlags(a.fs)
	if err := parseFlags(a.fs, args); err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if err := c.sessionReady("apps", id, sf); err != nil {
		return err
	}
	alloc := *inst
	if alloc == "" {
		ins, err := c.instances(id, *a.service)
		if err != nil {
			return err
		}
		if alloc = firstRunning(ins, *task); alloc == "" {
			return errors.New("no running instance")
		}
	}
	q := url.Values{"alloc": {alloc}}
	if *task != "" {
		q.Set("task", *task)
	}
	return c.terminal(appPath(id, "/exec?"+q.Encode()))
}

// dialError is a session the server refused: its status and message.
type dialError struct {
	code     int
	msg, err string
}

func (e dialError) Error() string { return e.err }

// terminal connects the local terminal to an exec websocket; the remote
// command's exit status becomes an exitCode.
func (c *client) terminal(path string) error {
	u, _ := url.Parse(c.base + path)
	u.Scheme = map[string]string{"https": "wss", "http": "ws"}[u.Scheme]
	d := websocket.Dialer{Subprotocols: []string{"flotila"}, HandshakeTimeout: 30 * time.Second, TLSClientConfig: c.tls}
	h := http.Header{}
	c.authorize(h)
	conn, res, err := d.DialContext(c.context(), u.String(), h)
	if err != nil {
		if res != nil {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
			return dialError{res.StatusCode, apiError(b), fmt.Sprintf("exec: %s: %s", res.Status, apiError(b))}
		}
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(c.context(), func() { conn.Close() })()

	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		old, err := term.MakeRaw(fd)
		if err != nil {
			return err
		}
		defer term.Restore(fd, old)
	}
	var wmu sync.Mutex
	send := func(typ int, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return conn.WriteMessage(typ, b)
	}
	resize := func() {
		if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			b, _ := json.Marshal(map[string]any{"resize": map[string]int{"cols": w, "rows": h}})
			send(websocket.TextMessage, b)
		}
	}
	resize()
	winch, done := make(chan os.Signal, 1), make(chan struct{})
	defer close(done)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	go func() {
		for {
			select {
			case <-winch:
				resize()
			case <-done:
				return
			}
		}
	}()
	// The reader ends with the session: left behind it would take the
	// first key typed into what runs next (flotila ui).
	var stdin io.Reader = os.Stdin
	read := make(chan struct{})
	if cr, err := cancelreader.NewReader(os.Stdin); err == nil {
		stdin = cr
		defer func() {
			conn.Close() // a write that hangs ends too
			if cr.Cancel() {
				<-read
			}
			cr.Close()
		}()
	}
	go func() {
		defer close(read)
		buf := make([]byte, 4096)
		for {
			n, err := stdin.Read(buf)
			if n > 0 && send(websocket.BinaryMessage, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		typ, b, err := conn.ReadMessage()
		if err != nil {
			return nil // closed
		}
		if typ == websocket.BinaryMessage {
			os.Stdout.Write(b)
			continue
		}
		var msg struct {
			Exit      *int   `json:"exit"`
			Error     string `json:"error"`
			Recording string `json:"recording"`
		}
		if json.Unmarshal(b, &msg) == nil {
			if msg.Recording != "" {
				fmt.Fprintf(os.Stderr, "flotila: this session is recorded (%s)\r\n", plain(msg.Recording))
				continue
			}
			if msg.Error != "" {
				return errors.New(msg.Error)
			}
			if msg.Exit != nil {
				if *msg.Exit != 0 {
					return exitCode(*msg.Exit)
				}
				return nil
			}
		}
	}
}

func cmdEnv(args []string) error {
	if len(args) > 0 && args[0] == "diff" {
		return cmdEnvDiff(args[1:])
	}
	if len(args) > 0 && args[0] == "matrix" {
		return cmdEnvMatrix(args[1:])
	}
	if len(args) > 0 && args[0] == "import" {
		return cmdEnvImport(args[1:])
	}
	if len(args) > 0 && args[0] == "stale" {
		return cmdEnvStale(args[1:])
	}
	if len(args) > 0 && args[0] == "schedule" {
		return cmdEnvSchedule(args[1:])
	}
	if len(args) > 0 && (args[0] == "create" || args[0] == "extend" || args[0] == "keep" || args[0] == "delete") {
		return cmdEnvironment(args[0], args[1:])
	}
	sub := ""
	if len(args) > 0 && (args[0] == "set" || args[0] == "unset" || args[0] == "list" || args[0] == "history" || args[0] == "rollback" || args[0] == "rotate") {
		sub, args = args[0], args[1:]
	}
	a := newAppFlags("env", true)
	*a.service = ""
	a.fs.Lookup("s").Usage = "service: its own env (over the app's)"
	group := a.fs.String("g", "", "env group: project/name or project/environment/name")
	dry := a.fs.Bool("dry-run", false, "env set|unset|rotate: show what the change would do (diff, restarts, approvals) and change nothing")
	format := a.fs.String("format", "", "env rotate: the new values' format, <alphabet>[:<length>] (hex, HEX, digits, alnum, base64, base64url, uuid); default: each current value's")
	schedule := a.fs.Bool("schedule", false, "env rotate: list what the project's scheduled rotation rotates and when (-p PROJECT, or -a APP for one app)")
	project := projectFlag(a.fs)
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if *schedule {
		if sub != "rotate" || len(pos) > 0 {
			return usagef("env rotate -schedule: want [-p PROJECT] or -a APP, no keys")
		}
		return envRotateSchedule(*project, *a.app, *asJSON)
	}
	svc := strings.TrimSpace(*a.service)
	path, isGroup := "", *group != ""
	if isGroup && svc != "" {
		return usagef("env: -s names a service of an app (-a), not of an env group")
	}
	if svc != "" && (sub == "history" || sub == "rollback") {
		return usagef("env %s: the app's history covers its services' env too (keys as service:KEY); leave out -s", sub)
	}
	if isGroup {
		if path, err = groupPath(*group); err != nil {
			return err
		}
	} else {
		id, err := a.appID()
		if err != nil {
			return err
		}
		path = appPath(id)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if isGroup && (sub == "history" || sub == "rollback") {
		return usagef("env %s: for apps (-a), not env groups", sub)
	}
	if sub == "history" {
		var vs []struct {
			Version  int       `json:"version"`
			Time     time.Time `json:"time"`
			By       string    `json:"by"`
			Added    []string  `json:"added"`
			Changed  []string  `json:"changed"`
			Removed  []string  `json:"removed"`
			Restored int       `json:"restored"`
			Rotated  []string  `json:"rotated"`
		}
		if err := c.getJSON(path+"/env/history", &vs); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(vs) == 0 {
			fmt.Println("no env changes recorded yet")
		}
		for _, v := range vs {
			var parts []string
			for _, k := range v.Added {
				parts = append(parts, "+"+k)
			}
			for _, k := range v.Changed {
				parts = append(parts, "~"+k)
			}
			for _, k := range v.Removed {
				parts = append(parts, "-"+k)
			}
			note := ""
			if v.Restored > 0 {
				note = fmt.Sprintf(" (restored v%d)", v.Restored)
			}
			if len(v.Rotated) > 0 {
				note = " (rotated)"
			}
			fmt.Printf("v%-3d %s  %-20s %s%s\n", v.Version, v.Time.Local().Format("2006-01-02 15:04"), v.By, strings.Join(parts, " "), note)
		}
		return nil
	}
	if sub == "rollback" {
		if len(pos) != 1 {
			return usagef("env rollback: one version number (flotila env history)")
		}
		n, err := strconv.Atoi(strings.TrimPrefix(pos[0], "v"))
		if err != nil {
			return usagef("env rollback: %q is not a version number", pos[0])
		}
		b, _ := json.Marshal(map[string]any{"env_restore": n})
		out, _, err := c.do("PATCH", path, b)
		if err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("Restored the env of v%d; %s\n", n, deployedMsg(out))
		return nil
	}
	if sub == "rotate" {
		return envRotate(c, path, isGroup, svc, *format, *dry, *asJSON, pos)
	}
	if sub == "" || sub == "list" {
		var res struct {
			EnvKeys        []string            `json:"env_keys"`
			ServiceEnvKeys map[string][]string `json:"service_env_keys"`
		}
		if err := c.getJSON(path, &res); err != nil {
			return err
		}
		keys := res.EnvKeys
		if svc != "" {
			if err := c.serviceExists(path, svc); err != nil {
				return err
			}
			keys = res.ServiceEnvKeys[svc]
		}
		if *asJSON {
			return printEnvKeys(c.last, svc, isGroup)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Println(k)
		}
		if svc == "" && !isGroup {
			// The services' own keys, marked by service.
			names := make([]string, 0, len(res.ServiceEnvKeys))
			for n := range res.ServiceEnvKeys {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				for _, k := range res.ServiceEnvKeys[n] {
					fmt.Printf("%s (service %s)\n", k, n)
				}
			}
		}
		return nil
	}
	if len(pos) == 0 {
		return usagef("env %s: name the variables", sub)
	}
	if *dry && isGroup {
		return usagef("env -dry-run: for apps (-a), not env groups")
	}
	env := map[string]any{}
	for _, p := range pos {
		if sub == "unset" {
			env[p] = nil
			continue
		}
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return usagef("%q: want KEY=VALUE", p)
		}
		env[k] = v
	}
	body := map[string]any{"env": env}
	if svc != "" { // the service's own env: a merge patch of that service
		body = map[string]any{"services": map[string]any{svc: map[string]any{"env": env}}}
		if err := c.serviceExists(path, svc); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(body)
	// If-Match: the app as just read (412 when it changed in between;
	// an env group has no ETag).
	var hdr map[string]string
	if !isGroup {
		var cur struct {
			ETag string `json:"etag"`
		}
		if err := c.getJSON(path, &cur); err != nil {
			return err
		}
		if cur.ETag != "" {
			hdr = map[string]string{"If-Match": cur.ETag}
		}
	}
	if *dry {
		out, _, err := c.doHeader("PATCH", path+"?dry_run=true", b, hdr)
		if err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		return printReview(os.Stdout, out)
	}
	out, _, err := c.doHeader("PATCH", path, b, hdr)
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	msg := deployedMsg(out)
	if isGroup {
		msg = groupMsg(out)
	}
	fmt.Printf("%s %d variable(s); %s\n", map[string]string{"set": "Set", "unset": "Removed"}[sub], len(env), msg)
	printWarnings(out)
	return nil
}

// printEnvKeys prints the env_keys part of an app's (or group's) record:
// the keys, a service's own, or with svc "" both.
func printEnvKeys(b []byte, svc string, group bool) error {
	var r struct {
		EnvKeys        []string            `json:"env_keys"`
		ServiceEnvKeys map[string][]string `json:"service_env_keys"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	out := map[string]any{}
	if svc == "" {
		out["env_keys"] = append([]string{}, r.EnvKeys...)
	}
	switch {
	case svc != "":
		out["service_env_keys"] = map[string][]string{svc: append([]string{}, r.ServiceEnvKeys[svc]...)}
	case !group:
		if r.ServiceEnvKeys == nil {
			r.ServiceEnvKeys = map[string][]string{}
		}
		out["service_env_keys"] = r.ServiceEnvKeys
	}
	return printJSON(out)
}

// envRotate: flotila env rotate KEY... gives the keys new generated
// values (POST .../env/rotate or .../env-groups/{g}/rotate); the values
// are never shown.
func envRotate(c *client, path string, isGroup bool, svc, format string, dry, asJSON bool, keys []string) error {
	if len(keys) == 0 {
		return usagef("env rotate: name the keys")
	}
	if dry && isGroup {
		return usagef("env rotate -dry-run: for apps (-a), not env groups")
	}
	for _, k := range keys {
		if strings.Contains(k, "=") {
			return usagef("env rotate: %q: name the key only, the value is generated", k)
		}
	}
	if svc != "" {
		if err := c.serviceExists(path, svc); err != nil {
			return err
		}
	}
	body := map[string]any{"keys": keys}
	if svc != "" {
		body["service"] = svc
	}
	if format != "" {
		body["format"] = format
	}
	b, _ := json.Marshal(body)
	target, query, _ := strings.Cut(path, "?")
	if isGroup {
		target += "/rotate"
	} else {
		target += "/env/rotate"
	}
	if query != "" {
		target += "?" + query
	}
	if dry {
		out, _, err := c.do("POST", target+"?dry_run=true", b)
		if err != nil {
			return err
		}
		if asJSON {
			return c.printAnswer()
		}
		return printReview(os.Stdout, out)
	}
	out, _, err := c.do("POST", target, b)
	if err != nil {
		return err
	}
	if asJSON {
		return c.printAnswer()
	}
	msg := deployedMsg(out)
	if isGroup {
		msg = groupMsg(out)
	}
	fmt.Printf("Rotated %s; %s\n", strings.Join(keys, ", "), msg)
	printWarnings(out)
	return nil
}

// printWarnings prints a write's "warnings" (policies, credentials in
// env values: keys and kinds only) on stderr.
func printWarnings(b []byte) {
	var r struct {
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(b, &r)
	for _, w := range r.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
}

// serviceExists checks that the app at path has service svc (a PATCH of
// an unknown service would add one).
func (c *client) serviceExists(path, svc string) error {
	var res struct {
		App struct {
			Services []struct {
				Name string `json:"name"`
			} `json:"services"`
		} `json:"app"`
	}
	if err := c.getJSON(path, &res); err != nil {
		return err
	}
	for _, s := range res.App.Services {
		if s.Name == svc {
			return nil
		}
	}
	return fmt.Errorf("the app has no service %q", svc)
}

// groupPath turns project/name or project/environment/name into the API
// path of an env group.
func groupPath(g string) (string, error) {
	parts := strings.Split(strings.TrimSpace(g), "/")
	for _, p := range parts {
		if p == "" {
			parts = nil
		}
	}
	var path string
	switch len(parts) {
	case 2:
		path = "/api/projects/" + url.PathEscape(parts[0]) + "/env-groups/" + url.PathEscape(parts[1])
	case 3:
		path = "/api/projects/" + url.PathEscape(parts[0]) + "/env-groups/" + url.PathEscape(parts[2]) + "?environment=" + url.QueryEscape(parts[1])
	default:
		return "", usagef("env group %q: want project/name or project/environment/name", g)
	}
	return path, nil
}

// groupMsg describes what a change of an env group started.
func groupMsg(b []byte) string {
	var res struct {
		Group struct {
			Apps []string `json:"apps"`
		} `json:"group"`
		Rollout string `json:"rollout"`
	}
	json.Unmarshal(b, &res)
	switch {
	case res.Rollout != "":
		return "redeploying the apps whose env changed (rollout " + res.Rollout + ")"
	case len(res.Group.Apps) == 0:
		return "no app takes the group yet"
	}
	return "no app needed a redeploy"
}

// deployedMsg describes what a PUT/PATCH/deploy answer started.
func deployedMsg(b []byte) string {
	var r struct {
		EvalID  string `json:"eval_id"`
		BuildID string `json:"build_id"`
		Release string `json:"release"`
	}
	json.Unmarshal(b, &r)
	switch {
	case r.Release != "":
		return "the release command runs first (flotila release -a …)"
	case r.BuildID != "" && r.EvalID == "":
		return "build " + r.BuildID + " started"
	default:
		return "deploying"
	}
}

func cmdDeploy(args []string) error {
	a := newAppFlags("deploy", false)
	image := a.fs.String("image", "", "deploy this image (image apps)")
	ref := a.fs.String("ref", "", "build this branch, tag or commit (git apps; default the app's ref)")
	dir := a.fs.String("dir", "", "build this local directory instead of the repository (git apps)")
	wait := a.fs.Bool("wait", false, "wait until the build (if any) and the deployment finish")
	noCache := a.fs.Bool("no-cache", false, "build every layer again instead of reusing the build cache (git apps)")
	at := a.fs.String("at", "", "schedule it: an RFC 3339 time or a duration from now (2h, 30m); -image or a redeploy")
	note := a.fs.String("note", "", "a note for a scheduled deploy (-at)")
	scheduled := a.fs.Bool("scheduled", false, "list the app's scheduled deploys")
	cancel := a.fs.String("cancel", "", "cancel a scheduled deploy by its ID")
	watch := a.fs.Bool("watch", false, "with -dir: upload, build and deploy again whenever a file in the directory changes")
	debounce := a.fs.Duration("debounce", 2*time.Second, "with -watch: start a round once the files have not changed for this long")
	onceHealthy := a.fs.Bool("once-healthy", false, "with -watch: exit after the first healthy deploy")
	asJSON := jsonFlag(a.fs)
	if err := parseFlags(a.fs, args); err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch {
	case *scheduled:
		return listScheduledDeploys(c, id, *asJSON)
	case *cancel != "":
		out, code, err := c.do("DELETE", appPath(id, "/scheduled/"+url.PathEscape(*cancel)), nil)
		if err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if code == 204 {
			fmt.Println("Removed scheduled deploy", *cancel)
		} else {
			var d cliScheduledDeploy
			json.Unmarshal(out, &d)
			fmt.Printf("Cancelled scheduled deploy %s (%s at %s)\n", d.ID, d.Summary, d.At.Local().Format("2006-01-02 15:04 MST"))
		}
		return nil
	case *at != "":
		if *ref != "" || *dir != "" || *wait || *noCache {
			return usagef("-at schedules -image or a redeploy; -ref, -dir, -wait and -no-cache are for deploys now")
		}
		when, err := parseAt(*at, time.Now())
		if err != nil {
			return err
		}
		body := map[string]any{"at": when.UTC().Format(time.RFC3339), "note": *note}
		if *image != "" {
			body["patch"] = map[string]string{"image": *image}
		} else {
			body["redeploy"] = true
		}
		b, _ := json.Marshal(body)
		out, _, err := c.do("POST", appPath(id, "/scheduled"), b)
		if err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		var d cliScheduledDeploy
		json.Unmarshal(out, &d)
		fmt.Printf("Scheduled %s for %s (ID %s; cancel: flotila deploy -a %s -cancel %s)\n", d.Summary, d.At.Local().Format("2006-01-02 15:04 MST"), d.ID, id, d.ID)
		return nil
	case *note != "":
		return usagef("-note goes with -at")
	case !*watch && (*onceHealthy || flagSet(a.fs, "debounce")):
		return usagef("-once-healthy and -debounce go with -watch")
	case *watch:
		switch {
		case *asJSON:
			return usagef("-watch runs until stopped: not with -json")
		case *dir == "":
			return usagef("-watch goes with -dir DIR")
		case *image != "" || *ref != "" || *noCache:
			return usagef("-watch builds a local directory (-dir): not with -image, -ref or -no-cache")
		case *debounce < 0:
			return usagef("-debounce: a duration of 0 or more (2s)")
		}
		return c.watchDeploy(id, *dir, watchOpts{debounce: *debounce, onceHealthy: *onceHealthy})
	}
	var cur struct {
		App struct {
			Image  string          `json:"image"`
			Source json.RawMessage `json:"source"`
		} `json:"app"`
	}
	if err := c.getJSON(appPath(id), &cur); err != nil {
		return err
	}
	isGit := len(cur.App.Source) > 0 && string(cur.App.Source) != "null"
	before := c.jobVersion(id)
	var out []byte
	switch {
	case *image != "" && isGit:
		return errors.New("a git app's image comes from its builds: deploy -ref, -dir, or rollback")
	case *dir != "" && !isGit:
		return errors.New("-dir builds with a git app's builder; an image app deploys -image IMAGE")
	case *noCache && (!isGit || *dir != ""):
		return errors.New("-no-cache rebuilds a git app from its repository (-ref)")
	case *dir != "" && *ref != "":
		return usagef("-dir or -ref, not both")
	case *dir != "":
		data, n, err := packDir(*dir)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Uploading %d files (%.1f MiB)…\n", n, float64(len(data))/(1<<20))
		if out, _, err = c.do("POST", appPath(id, "/source"), data); err != nil {
			return err
		}
	case *image != "":
		b, _ := json.Marshal(map[string]string{"image": *image})
		if out, _, err = c.do("PATCH", appPath(id), b); err != nil {
			return err
		}
	case isGit:
		body := map[string]any{"ref": *ref}
		if *noCache {
			body["no_cache"] = true
		}
		b, _ := json.Marshal(body)
		if out, _, err = c.do("POST", appPath(id, "/build"), b); err != nil {
			return err
		}
	default:
		return errors.New("an image app: deploy -image IMAGE")
	}
	sayf("%s\n", strings.ToUpper(deployedMsg(out)[:1])+deployedMsg(out)[1:])
	if !*wait {
		if *asJSON {
			return printBody(out)
		}
		return nil
	}
	var r struct {
		BuildID string `json:"build_id"`
	}
	json.Unmarshal(out, &r)
	if r.BuildID != "" {
		if err := c.waitBuild(id, r.BuildID); err != nil {
			return err
		}
	}
	if err := c.waitDeployment(id, before); err != nil {
		return err
	}
	if *asJSON {
		return printBody(out)
	}
	return nil
}

// cliScheduledDeploy is a scheduled deploy as /api/apps/{id}/scheduled
// returns it.
type cliScheduledDeploy struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Summary  string    `json:"summary"`
	Note     string    `json:"note"`
	By       string    `json:"by"`
	Status   string    `json:"status"`
	Waiting  string    `json:"waiting"`
	Error    string    `json:"error"`
	Approval string    `json:"approval"`
}

func listScheduledDeploys(c *client, id string, asJSON bool) error {
	var list []cliScheduledDeploy
	if err := c.getJSON(appPath(id, "/scheduled"), &list); err != nil {
		return err
	}
	if asJSON {
		return c.printAnswer()
	}
	if len(list) == 0 {
		fmt.Println("No scheduled deploys.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAT\tSTATUS\tCHANGE\tBY\tNOTE")
	for _, d := range list {
		st := d.Status
		switch {
		case d.Waiting != "":
			st += ": " + d.Waiting
		case d.Error != "":
			st += ": " + d.Error
		case d.Approval != "":
			st += " (approval " + d.Approval + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.At.Local().Format("2006-01-02 15:04 MST"), st, d.Summary, d.By, d.Note)
	}
	return tw.Flush()
}

// parseAt reads -at: an RFC 3339 time, a local "2006-01-02 15:04", or a
// duration from now ("2h", "+90m").
func parseAt(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(strings.TrimPrefix(s, "+")); err == nil && d > 0 {
		return now.Add(d).Truncate(time.Second), nil
	}
	return time.Time{}, usagef("-at %q: an RFC 3339 time (2026-12-24T02:00:00Z), a local \"2026-12-24 02:00\" or a duration from now (2h)", s)
}

func (c *client) jobVersion(id string) int64 {
	var d struct {
		Version *int64 `json:"version"`
	}
	if c.getJSON(appPath(id, "/deployment"), &d) != nil || d.Version == nil {
		return -1
	}
	return *d.Version
}

func (c *client) waitBuild(id, build string) error {
	fmt.Fprintf(os.Stderr, "Build %s: waiting", build)
	defer fmt.Fprintln(os.Stderr)
	err := c.pollBuild(id, build, func() { fmt.Fprint(os.Stderr, ".") })
	if err == nil {
		fmt.Fprint(os.Stderr, ": succeeded")
	}
	return err
}

// pollBuild waits for a build to finish, calling tick after each look at
// it: nil when it succeeded, the failure with its explanation otherwise.
func (c *client) pollBuild(id, build string, tick func()) error {
	for deadline := time.Now().Add(time.Hour); time.Now().Before(deadline); {
		var bs []struct{ ID, Status string }
		if err := c.getJSON(appPath(id, "/builds"), &bs); err != nil {
			return err
		}
		for _, b := range bs {
			if b.ID != build {
				continue
			}
			switch b.Status {
			case "succeeded":
				return nil
			case "failed":
				err := fmt.Errorf("build %s failed (its log: the Builds tab in the UI, or flotila builds -a %s %s)", build, id, build)
				if why := c.explainBuild(id, build); why != "" {
					err = fmt.Errorf("%w\n%s", err, why)
				}
				return err
			}
		}
		tick()
		if err := c.sleep(3 * time.Second); err != nil {
			return err
		}
	}
	return errors.New("build did not finish in an hour")
}

// waitDeployment waits for a job version newer than before and its
// deployment, through a release command if the app has one.
func (c *client) waitDeployment(id string, before int64) error {
	fmt.Fprint(os.Stderr, "Rollout: waiting") // the step names of the UI's progress panel
	defer fmt.Fprintln(os.Stderr)
	msg, err := c.pollDeployment(id, before, func() { fmt.Fprint(os.Stderr, ".") })
	if err == nil {
		fmt.Fprint(os.Stderr, ": "+msg)
		if v := c.verifyNote(id); v != "" {
			fmt.Fprint(os.Stderr, "\nVerify: "+v)
		}
	}
	return err
}

// verifyNote: what the app's running deploy verification watches, e.g.
// "watching alerts for 10m (... shows the result)"; "" when
// none runs.
func (c *client) verifyNote(id string) string {
	var v struct {
		Status   string `json:"status"`
		Services []struct {
			Alerts   string `json:"alerts"`
			Requests bool   `json:"requests"`
		} `json:"services"`
	}
	if c.getJSON(appPath(id, "/verification"), &v) != nil || (v.Status != "waiting" && v.Status != "verifying") {
		return ""
	}
	var parts []string
	requests, watch, longest := false, "", time.Duration(0)
	for _, s := range v.Services {
		requests = requests || s.Requests || s.Alerts == ""
		if d, err := time.ParseDuration(s.Alerts); err == nil && d > longest {
			watch, longest = s.Alerts, d
		}
	}
	if requests {
		parts = append(parts, "checking the new instances")
	}
	if watch != "" {
		parts = append(parts, "watching alerts for "+watch)
	}
	return strings.Join(parts, "; ") + " (flotila activity or the app page shows the result)"
}

// pollDeployment is waitDeployment without its output but for tick after
// each look: what is live when it is done.
func (c *client) pollDeployment(id string, before int64, tick func()) (string, error) {
	for deadline := time.Now().Add(30 * time.Minute); time.Now().Before(deadline); {
		var rel struct {
			Status, Image, Error string
			Pending              bool
		}
		if c.getJSON(appPath(id, "/release"), &rel) == nil && rel.Pending && rel.Status == "failed" {
			return "", fmt.Errorf("release command failed for %s: %s (flotila release -a %s)", rel.Image, rel.Error, id)
		}
		var d struct {
			Version    *int64 `json:"version"`
			Deployment *struct {
				Version     int64  `json:"version"`
				Status      string `json:"status"`
				Description string `json:"description"`
			} `json:"deployment"`
		}
		// No job yet (a first deploy waiting for its release) reads as an error.
		if c.getJSON(appPath(id, "/deployment"), &d) == nil && d.Version != nil && *d.Version > before &&
			d.Deployment != nil && d.Deployment.Version == *d.Version {
			switch d.Deployment.Status {
			case "successful":
				return fmt.Sprintf("version %d is live", *d.Version), nil
			case "failed", "cancelled":
				err := fmt.Errorf("deployment %s: %s", d.Deployment.Status, d.Deployment.Description)
				if why := c.explain(id, *d.Version); why != "" {
					err = fmt.Errorf("%w\n%s", err, why)
				}
				return "", err
			case "running":
				// A canary or blue-green version waiting for promotion: done
				// waiting once every new instance is healthy.
				var cv canaryState
				if c.getJSON(appPath(id, "/canary"), &cv) == nil && cv.Active && cv.Ready && cv.Version == *d.Version {
					return fmt.Sprintf("version %d is healthy and waits for promotion (%s)", *d.Version, cv.next(id)), nil
				}
			}
		}
		tick()
		if err := c.sleep(3 * time.Second); err != nil {
			return "", err
		}
	}
	return "", errors.New("the deployment did not finish in 30 minutes")
}

// explain: why version v of an app failed, as indented lines ("" when
// flotila knows nothing more specific).
func (c *client) explain(id string, v int64) string {
	var e struct {
		Kind, Reason, Hint string
		Logs               []string
	}
	if c.getJSON(appPath(id, fmt.Sprintf("/explain?version=%d", v)), &e) != nil || e.Reason == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  why: %s\n", e.Reason)
	if e.Hint != "" {
		fmt.Fprintf(&b, "  hint: %s\n", e.Hint)
	}
	if len(e.Logs) > 0 {
		b.WriteString("  last log lines:\n")
		for _, l := range e.Logs {
			fmt.Fprintf(&b, "    %s\n", l)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

type canaryState struct {
	Active   bool  `json:"active"`
	Ready    bool  `json:"ready"`
	Version  int64 `json:"version"`
	Services []struct {
		Service     string `json:"service"`
		Strategy    string `json:"strategy"`
		Weight      int    `json:"weight"`
		Desired     int    `json:"desired"`
		Healthy     int    `json:"healthy"`
		Unhealthy   int    `json:"unhealthy"`
		PromoteAt   string `json:"auto_promote_at"`
		AutoPromote int    `json:"auto_promote_seconds"`
	} `json:"services"`
}

func (cv canaryState) next(id string) string {
	for _, s := range cv.Services {
		if s.AutoPromote > 0 {
			return "promoted automatically at " + s.PromoteAt + " unless an alert fires"
		}
	}
	return fmt.Sprintf("flotila canary -a %s promote | abort", id)
}

// cmdCanary shows, promotes or aborts a canary / blue-green deployment, or
// sets the share of traffic its new instances get.
func cmdCanary(args []string) error {
	a := newAppFlags("canary", true)
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var cv canaryState
	switch {
	case len(pos) == 0:
		err = c.getJSON(appPath(id, "/canary"), &cv)
	case len(pos) == 1 && (pos[0] == "promote" || pos[0] == "abort"):
		err = c.doJSON("POST", appPath(id, "/canary/"+pos[0]), nil, &cv)
	case len(pos) == 2 && pos[0] == "weight":
		n, perr := strconv.Atoi(strings.TrimSuffix(pos[1], "%"))
		if perr != nil {
			return usagef("canary weight: a percentage, 0-100")
		}
		svc := *a.service
		if svc == "" {
			svc = "web"
		}
		err = c.doJSON("PUT", appPath(id, "/canary/weight"), map[string]any{"service": svc, "weight": n}, &cv)
	default:
		return usagef("canary: want nothing (show), promote, abort or weight N")
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	if !cv.Active {
		fmt.Println("no new version waits for promotion")
		return nil
	}
	fmt.Printf("version %d waits for promotion", cv.Version)
	if !cv.Ready {
		fmt.Print(" (not all new instances are healthy yet)")
	}
	fmt.Println()
	for _, s := range cv.Services {
		fmt.Printf("  %s: %s, %d/%d new healthy", s.Service, s.Strategy, s.Healthy, s.Desired)
		if s.Unhealthy > 0 {
			fmt.Printf(", %d unhealthy", s.Unhealthy)
		}
		fmt.Printf(", %d%% of the traffic", s.Weight)
		if s.PromoteAt != "" {
			fmt.Printf(", auto promote at %s", s.PromoteAt)
		}
		fmt.Println()
	}
	return nil
}

// previousBuild: the newest successful build older than the one running.
func (c *client) previousBuild(id string) (string, error) {
	var app struct {
		App struct {
			Image string `json:"image"`
		} `json:"app"`
	}
	if err := c.getJSON(appPath(id), &app); err != nil {
		return "", err
	}
	var bs []struct {
		ID, Status, Image string
	}
	if err := c.getJSON(appPath(id, "/builds"), &bs); err != nil {
		return "", err
	}
	seen := false
	for _, b := range bs { // newest first
		if b.Image == app.App.Image {
			seen = true
			continue
		}
		if seen && b.Status == "succeeded" {
			return b.ID, nil
		}
	}
	return "", errors.New("no earlier successful build (rollback works for git apps; image apps: deploy -image)")
}

func cmdRollback(args []string) error {
	a := newAppFlags("rollback", false)
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	target := ""
	if len(pos) > 0 {
		target = pos[0]
	} else if target, err = c.previousBuild(id); err != nil {
		return err
	}
	out, _, err := c.do("POST", appPath(id, "/builds/"+url.PathEscape(target)+"/deploy"), nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("Rolling back to build %s: %s\n", target, deployedMsg(out))
	return nil
}

func cmdRelease(args []string) error {
	a := newAppFlags("release", false)
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(pos) > 0 && pos[0] == "retry" {
		if _, _, err := c.do("POST", appPath(id, "/release"), nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Println("Release started again.")
		return nil
	}
	var r struct {
		Command                        []string
		Image, Released, Status, Error string
		Pending                        bool
		Attempt                        int
		Started, Finished              string
		Waiting                        []string
	}
	if err := c.getJSON(appPath(id, "/release"), &r); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	if len(r.Command) == 0 {
		fmt.Println("No release command.")
		return nil
	}
	fmt.Printf("command:  %s\nstatus:   %s", strings.Join(r.Command, " "), r.Status)
	if r.Attempt > 1 {
		fmt.Printf(" (attempt %d)", r.Attempt)
	}
	fmt.Printf("\nimage:    %s\nreleased: %s\n", r.Image, r.Released)
	if len(r.Waiting) > 0 {
		fmt.Println("waiting for databases:", strings.Join(r.Waiting, ", "))
	}
	if r.Error != "" {
		fmt.Println("error:   ", r.Error)
	}
	if r.Pending && r.Status == "failed" {
		fmt.Printf("The new image is not deployed. Fix the cause, then: flotila release -a %s retry\n", id)
	}
	return nil
}

// runState is what GET /api/apps/{id}/runs/{run} answers.
type runState struct {
	ID          string   `json:"id"`
	Job         string   `json:"job"`
	Command     []string `json:"command"`
	Interactive bool     `json:"interactive"`
	Status      string   `json:"status"`
	ExitCode    *int     `json:"exit_code"`
	Error       string   `json:"error"`
	Alloc       string   `json:"alloc"`
}

func (r runState) done() bool {
	return r.Status == "succeeded" || r.Status == "failed" || r.Status == "stopped"
}

// runCommand is the command of flotila run: one argument with spaces is a
// shell line.
func runCommand(args []string) []string {
	if len(args) == 1 && strings.ContainsAny(args[0], " \t|&;<>$") {
		return []string{"/bin/sh", "-c", args[0]}
	}
	return args
}

func cmdRun(args []string) error {
	a := newAppFlags("run", false)
	interactive := a.fs.Bool("i", term.IsTerminal(int(os.Stdin.Fd())), "a terminal (the command runs through exec)")
	timeout := a.fs.Duration("timeout", time.Hour, "stopped after this long (1m to 24h)")
	detach := a.fs.Bool("d", false, "start it and print its ID (not with -i)")
	asJSON := jsonFlag(a.fs)
	if err := parseFlags(a.fs, args); err != nil {
		return err
	}
	cmd := runCommand(a.fs.Args())
	if len(cmd) == 0 {
		return usagef("run: which command? flotila run -a APP -- COMMAND [ARGS...]")
	}
	if *detach || *asJSON { // -json: a document, no terminal
		*interactive = false
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(map[string]any{"command": cmd, "interactive": *interactive, "timeout_seconds": int(timeout.Seconds())})
	out, _, err := c.do("POST", appPath(id, "/runs"), b)
	if err != nil {
		return err
	}
	var rs runState
	if err := json.Unmarshal(out, &rs); err != nil {
		return err
	}
	if *detach {
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("Started run %s; its output: flotila logs -a %s -run %s\n", rs.ID, *a.app, rs.ID)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runPath := appPath(id, "/runs/"+rs.ID)
	// Interrupted: stop the run too.
	cleanup := func() {
		c.do("DELETE", runPath, nil)
	}
	wait := func(until func(runState) bool) error {
		for !until(rs) {
			select {
			case <-ctx.Done():
				cleanup()
				return fmt.Errorf("interrupted: run %s stopped", rs.ID)
			case <-time.After(time.Second):
			}
			if err := c.getJSON(runPath, &rs); err != nil {
				return err
			}
		}
		return nil
	}
	fmt.Fprintf(os.Stderr, "Run %s: starting…\n", rs.ID)
	if err := wait(func(r runState) bool { return r.Status != "pending" }); err != nil {
		return err
	}
	if rs.Status == "failed" && rs.ExitCode == nil {
		return fmt.Errorf("run %s failed: %s", rs.ID, rs.Error) // did not start
	}
	if *interactive {
		if rs.done() {
			return fmt.Errorf("run %s ended before the terminal opened (%s): an interactive run needs sleep in the image", rs.ID, rs.Status)
		}
		return c.terminal(appPath(id, "/exec?run="+url.QueryEscape(rs.Job)))
	}
	// Follow the output until the run ends, then give the stream a moment
	// to deliver the rest.
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	streamed := make(chan struct{})
	go func() {
		defer close(streamed)
		q := url.Values{"run": {rs.Job}, "tail": {fmt.Sprint(1 << 20)}, "follow": {"true"}}
		body, err := c.stream(sctx, appPath(id, "/logs?"+q.Encode()))
		if err != nil {
			return
		}
		defer body.Close()
		io.Copy(textOut(), body)
	}()
	if err := wait(runState.done); err != nil {
		return err
	}
	select {
	case <-streamed:
	case <-time.After(3 * time.Second):
		cancel()
		<-streamed
	}
	if *asJSON {
		if err := c.printAnswer(); err != nil {
			return err
		}
	}
	switch {
	case rs.Status == "stopped":
		return fmt.Errorf("run %s was stopped (its timeout, or someone stopped it)", rs.ID)
	case rs.ExitCode != nil && *rs.ExitCode != 0:
		return exitCode(*rs.ExitCode)
	case rs.Status == "failed":
		return fmt.Errorf("run %s failed: %s", rs.ID, rs.Error)
	}
	return nil
}

// cmdMaintenance shows or switches the maintenance page of an app's
// services (those with a domain, or -s).
func cmdMaintenance(args []string) error {
	a := newAppFlags("maintenance", true)
	msg := a.fs.String("m", "", "the message on the page (on; default: the one set before)")
	allow := a.fs.String("allow", "", "comma-separated IPs or CIDR ranges that still reach the app (on)")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	sub := ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	if sub != "" && sub != "on" && sub != "off" || len(pos) > 1 {
		return usagef("maintenance: want on, off or nothing (show)")
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var res struct {
		App struct {
			Services []struct {
				Name        string           `json:"name"`
				Domains     []string         `json:"domains"`
				Maintenance *app.Maintenance `json:"maintenance"`
			} `json:"services"`
		} `json:"app"`
	}
	if err := c.getJSON(appPath(id), &res); err != nil {
		return err
	}
	if sub == "" && *asJSON {
		out := map[string]*app.Maintenance{} // by service; null: never set
		for _, sv := range res.App.Services {
			if len(sv.Domains) > 0 && (*a.service == "" || *a.service == sv.Name) {
				out[sv.Name] = sv.Maintenance
			}
		}
		return printJSON(out)
	}
	var names []string
	for _, sv := range res.App.Services {
		if *a.service == "" && len(sv.Domains) > 0 || *a.service == sv.Name {
			names = append(names, sv.Name)
		}
		if sub != "" {
			continue
		}
		m := sv.Maintenance
		switch {
		case len(sv.Domains) == 0:
		case m == nil || !m.Enabled:
			fmt.Printf("%s: off\n", sv.Name)
		default:
			fmt.Printf("%s: on", sv.Name)
			if len(m.AllowIPs) > 0 {
				fmt.Printf(" (open to %s)", strings.Join(m.AllowIPs, " "))
			}
			fmt.Println()
		}
	}
	if sub == "" {
		return nil
	}
	if len(names) == 0 {
		if *a.service != "" {
			return fmt.Errorf("no service %s", *a.service)
		}
		return errors.New("no service with a domain: the maintenance page is the edge's")
	}
	m := map[string]any{"enabled": sub == "on"}
	if *msg != "" {
		m["message"] = *msg
	}
	if *allow != "" {
		var ips []string
		for _, ip := range strings.Split(*allow, ",") {
			if ip = strings.TrimSpace(ip); ip != "" {
				ips = append(ips, ip)
			}
		}
		m["allow_ips"] = ips
	}
	svcs := map[string]any{}
	for _, n := range names {
		svcs[n] = map[string]any{"maintenance": m}
	}
	b, _ := json.Marshal(map[string]any{"services": svcs})
	if _, _, err := c.do("PATCH", appPath(id), b); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("Maintenance %s for %s.\n", sub, strings.Join(names, ", "))
	return nil
}

type cliApproval struct {
	ID          string    `json:"id"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Summary     string    `json:"summary"`
	Fields      []string  `json:"fields"`
	RequestedBy string    `json:"requested_by"`
	Requested   time.Time `json:"requested"`
	Status      string    `json:"status"`
	DecidedBy   string    `json:"decided_by"`
	Comment     string    `json:"comment"`
	Error       string    `json:"error"`
	Stale       bool      `json:"stale"`
	Required    int       `json:"required"`
	Missing     int       `json:"missing"`
	Approvals   []struct {
		User string    `json:"user"`
		At   time.Time `json:"at"`
	} `json:"approvals"`
}

// approvedBy: "alice, bob".
func (a cliApproval) approvedBy() string {
	var names []string
	for _, v := range a.Approvals {
		names = append(names, v.User)
	}
	return strings.Join(names, ", ")
}

// cmdApprovals: flotila approvals [-all] | approve ID [-force] | reject ID [-m comment].
func cmdApprovals(args []string) error {
	fs := flag.NewFlagSet("approvals", flag.ContinueOnError)
	all := fs.Bool("all", false, "also decided ones (30 days)")
	msg := fs.String("m", "", "a comment for approve or reject")
	force := fs.Bool("force", false, "approve a change whose target changed since it was asked for")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0:
		path := "/api/approvals?status=pending"
		if *all {
			path = "/api/approvals"
		}
		var list []cliApproval
		if err := c.getJSON(path, &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no changes wait for an approval")
		}
		for _, a := range list {
			fmt.Printf("%s  %-9s %s/%s  %s  (by %s, %s)\n", a.ID, a.Status, a.Project, a.Environment, a.Summary,
				a.RequestedBy, a.Requested.Local().Format("2006-01-02 15:04"))
			if len(a.Fields) > 0 {
				fmt.Printf("    fields: %s\n", strings.Join(a.Fields, ", "))
			}
			if a.Status == "pending" && a.Required > 1 {
				fmt.Printf("    approvals: %d of %d", len(a.Approvals), a.Required)
				if len(a.Approvals) > 0 {
					fmt.Printf(" (%s)", a.approvedBy())
				}
				fmt.Println()
			}
			if a.Stale {
				fmt.Println("    changed since it was asked for: approve with -force after checking it")
			}
			if a.Error != "" {
				fmt.Printf("    error: %s\n", a.Error)
			} else if a.Comment != "" {
				fmt.Printf("    %s: %s\n", a.DecidedBy, a.Comment)
			}
		}
		return nil
	case len(pos) == 2 && (pos[0] == "approve" || pos[0] == "reject"):
		var out struct {
			cliApproval
			Approval *cliApproval `json:"approval"`
		}
		err := c.doJSON("POST", "/api/approvals/"+url.PathEscape(pos[1])+"/"+pos[0], map[string]any{"comment": *msg, "force": *force}, &out)
		if err != nil {
			return err
		}
		if *asJSON {
			if err := c.printAnswer(); err != nil {
				return err
			}
		}
		a := out.cliApproval
		if out.Approval != nil {
			a = *out.Approval
		}
		if pos[0] == "approve" && a.Status == "pending" {
			// Required approvals: this one is recorded, more are missing.
			sayf("%s: approved %d of %d (%s); waiting for %d more from other approvers\n", a.Summary, len(a.Approvals), a.Required, a.approvedBy(), a.Missing)
			return nil
		}
		if a.Status == "approved" && len(a.Approvals) > 1 {
			sayf("%s: approved by %s and applied\n", a.Summary, a.approvedBy())
			return nil
		}
		sayf("%s: %s\n", a.Summary, a.Status)
		return nil
	}
	return usagef("approvals: want nothing (list), approve ID or reject ID")
}

// cmdDB: flotila addon upgrade DB VERSION, a major version upgrade into a new
// database, followed until it is ready (or failed); flotila addon dump DB, a
// logical dump downloaded to a file.
func cmdDB(args []string) error {
	if ok, err := recordCmd("addon", args); ok {
		return err
	}
	if len(args) > 0 && args[0] == "list" {
		return addonList(args[1:])
	}
	if len(args) > 0 && args[0] == "dump" {
		return cmdDBDump(args[1:])
	}
	if len(args) > 0 && args[0] == "connect" {
		return cmdDBConnect(args[1:])
	}
	if len(args) > 0 && args[0] == "schema" {
		return cmdDBSchema(args[1:])
	}
	if len(args) > 0 && args[0] == "query" {
		return cmdDBQuery(args[1:])
	}
	if len(args) > 0 && args[0] == "users" {
		return cmdDBUsers(args[1:])
	}
	if len(args) > 0 && args[0] == "restore" {
		return cmdDBRestore(args[1:])
	}
	if len(args) > 0 && args[0] == "refresh" {
		return cmdDBRefresh(args[1:])
	}
	if len(args) > 0 && args[0] == "import" {
		return cmdDBImport(args[1:])
	}
	if len(args) > 0 && (args[0] == "backup" || args[0] == "pin" || args[0] == "unpin") {
		return cmdDBBackup(args[0], args[1:])
	}
	if len(args) == 0 || args[0] != "upgrade" {
		return usagef("addon: want list [-p PROJECT], create|edit|delete DB, upgrade DB VERSION [-name NEW] [-switch] [-nowait], dump DB [-o FILE] [-backup latest|ID] [-masked|-unmasked], connect DB [-rw] [-ttl MIN] [-m REASON] [-print], schema DB [TABLE] [-schema S] [-q TEXT] [-limit N] [-json], query DB SQL [-write] [-explain plan|analyze] [-json], backup DB [-pin] [-note TEXT], pin|unpin DB SNAPSHOT [-note TEXT] [-copy], users [create|rotate|delete] DB [NAME] or restore DB SNAPSHOT|latest -table T [-original [-replace]] [-from DB] [-copy] [-nowait] [-list], refresh DB [-status] [-nowait], or import DB [URL|-] [-skip-backup] [-nowait] [-status] [-cancel]")
	}
	fs := flag.NewFlagSet("addon upgrade", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	name := fs.String("name", "", "the new database (default: <db>-<major>)")
	sw := fs.Bool("switch", false, "move the environment's apps over once the check passed")
	nowait := fs.Bool("nowait", false, "start it and return")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usagef("addon upgrade: want DB VERSION")
	}
	id, version := pos[0], pos[1]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	parts := strings.Split(id, "--")
	if *name == "" {
		major := version
		if i := strings.IndexFunc(major, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }); i >= 0 {
			major = major[:i]
		}
		*name = parts[len(parts)-1] + "-" + strings.ReplaceAll(strings.Trim(major, "."), ".", "-")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var res struct {
		DB string `json:"addon"`
	}
	if err := c.doJSON("POST", "/api/addons/"+url.PathEscape(id)+"/upgrade", map[string]any{"name": *name, "version": version, "switch": *sw}, &res); err != nil {
		return err
	}
	sayf("upgrading into %s (%s)\n", res.DB, version)
	if *nowait {
		if *asJSON {
			return c.printAnswer()
		}
		return nil
	}
	last := ""
	for {
		var st struct {
			Upgrade struct {
				Status   string   `json:"status"`
				Error    string   `json:"error"`
				Switched []string `json:"switched"`
				Tables   []struct {
					Name           string
					Source, Target int64
				} `json:"tables"`
			} `json:"upgrade"`
		}
		if err := c.getJSON("/api/addons/"+url.PathEscape(res.DB)+"/upgrade", &st); err != nil {
			return err
		}
		u := st.Upgrade
		if u.Status != last {
			say(u.Status)
			last = u.Status
		}
		switch u.Status {
		case "failed":
			return fmt.Errorf("upgrade failed: %s", u.Error)
		case "ready", "switched":
			for _, t := range u.Tables {
				sayf("  %-40s %d rows\n", t.Name, t.Target)
			}
			if u.Status == "switched" {
				sayf("apps moved over: %s\n", strings.Join(u.Switched, ", "))
				if u.Error != "" {
					return errors.New(u.Error)
				}
			} else {
				sayf("check passed; move the apps with: curl -X POST …/api/addons/%s/switch -d '{\"from\":\"%s\"}'\n", res.DB, id)
			}
			if *asJSON {
				return c.printAnswer()
			}
			return nil
		}
		time.Sleep(3 * time.Second)
	}
}

// dumpPoll is how often db dump asks whether the file is ready.
var dumpPoll = 3 * time.Second

// cmdDBDump: flotila addon dump DB [-o FILE] [-backup latest|ID]
// [-masked|-unmasked] starts a dump, waits until its file is ready and
// downloads it through a short-lived link.
func cmdDBDump(args []string) error {
	fs := flag.NewFlagSet("addon dump", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	out := fs.String("o", "", "the file (default: the server's name; - for stdout)")
	backup := fs.String("backup", "", "from a backup instead of the live database: latest or a snapshot ID")
	masked := fs.Bool("masked", false, "apply the database's masking rules (the default when it has any)")
	unmasked := fs.Bool("unmasked", false, "without the masking rules (the project's admins)")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("addon dump: want DB")
	}
	if *asJSON && *out == "-" {
		return usagef("addon dump: -json describes the dump on stdout; give a file with -o")
	}
	if *masked && *unmasked {
		return usagef("addon dump: -masked or -unmasked, not both")
	}
	req := map[string]any{"snapshot": *backup}
	if *masked || *unmasked {
		req["masked"] = *masked
	}
	id := pos[0]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(id) + "/dumps"
	type dump struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  string `json:"error"`
		Size   int64  `json:"size"`
		Masked bool   `json:"masked"`
	}
	var d dump
	if err := c.doJSON("POST", base, req, &d); err != nil {
		return err
	}
	what := "dump"
	if d.Masked {
		what = "masked dump"
	}
	fmt.Fprintf(os.Stderr, "%s %s started\n", what, d.ID)
	for d.Status == "running" {
		time.Sleep(dumpPoll)
		var l struct {
			Dumps []dump `json:"dumps"`
		}
		if err := c.getJSON(base, &l); err != nil {
			return err
		}
		i := slices.IndexFunc(l.Dumps, func(x dump) bool { return x.ID == d.ID })
		if i < 0 {
			return fmt.Errorf("dump %s is gone", d.ID)
		}
		d = l.Dumps[i]
	}
	if d.Status != "ready" {
		return fmt.Errorf("dump %s: %s", d.Status, d.Error)
	}
	var link struct {
		URL  string `json:"url"`
		File string `json:"file"`
	}
	if err := c.doJSON("POST", base+"/"+url.PathEscape(d.ID)+"/link", nil, &link); err != nil {
		return err
	}
	body, err := c.stream(context.Background(), link.URL)
	if err != nil {
		return err
	}
	defer body.Close()
	name := *out
	if name == "" {
		name = filepath.Base(link.File)
	}
	var w io.Writer = os.Stdout
	if name != "-" {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	n, err := io.Copy(w, body)
	if err != nil {
		return err
	}
	if name != "-" {
		fmt.Fprintf(os.Stderr, "%s: %d bytes\n", name, n)
	}
	if *asJSON {
		return printJSON(struct {
			dump
			File string `json:"file"`
		}{d, name})
	}
	return nil
}

// cmdHooks: flotila hooks -a APP [create NAME | delete NAME]: deploy
// hooks, secret URLs that deploy the app (a tag, a build or a redeploy).
func cmdHooks(args []string) error {
	a := newAppFlags("hooks", false)
	tags := a.fs.String("tags", "", "create: comma-separated tag globs the hook deploys (default any)")
	secret := a.fs.Bool("secret", false, "create: generate a signing secret (calls must be signed)")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0:
		var list []struct {
			Name       string    `json:"name"`
			Created    time.Time `json:"created"`
			By         string    `json:"by"`
			LastUsed   time.Time `json:"last_used"`
			LastAction string    `json:"last_action"`
			LastStatus int       `json:"last_status"`
			LastError  string    `json:"last_error"`
			LastSource string    `json:"last_source"`
			Tags       []string  `json:"tags"`
			Signed     bool      `json:"signed"`
		}
		if err := c.getJSON(appPath(id, "/hooks"), &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no deploy hooks: flotila hooks -a APP create NAME")
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tCREATED\tTAGS\tSIGNED\tLAST USED\tRESULT")
		for _, h := range list {
			last, result := "never", ""
			if !h.LastUsed.IsZero() {
				last = h.LastUsed.Local().Format("2006-01-02 15:04")
				result = fmt.Sprintf("%s %d %s", h.LastAction, h.LastStatus, h.LastError)
				if h.LastSource != "" && h.LastSource != "api" {
					result = h.LastSource + ": " + result
				}
			}
			tg, sg := strings.Join(h.Tags, ","), "no"
			if tg == "" {
				tg = "any"
			}
			if h.Signed {
				sg = "yes"
			}
			fmt.Fprintf(tw, "%s\t%s %s\t%s\t%s\t%s\t%s\n", h.Name, h.Created.Local().Format("2006-01-02"), h.By, tg, sg, last, strings.TrimSpace(result))
		}
		return tw.Flush()
	case len(pos) == 2 && pos[0] == "create":
		var out struct {
			Token string `json:"token"`
			URL   string `json:"url"`
		}
		body := map[string]any{"name": pos[1]}
		if *tags != "" {
			body["tags"] = strings.Split(*tags, ",")
		}
		sec := ""
		if *secret {
			b := make([]byte, 20)
			rand.Read(b)
			sec = hex.EncodeToString(b)
			body["secret"] = sec
		}
		if err := c.doJSON("POST", appPath(id, "/hooks"), body, &out); err != nil {
			return err
		}
		u := out.URL
		if strings.HasPrefix(u, "/") {
			u = strings.TrimRight(c.base, "/") + u
		}
		if *asJSON {
			doc := map[string]any{}
			json.Unmarshal(c.last, &doc)
			doc["url"] = u
			if sec != "" {
				doc["secret"] = sec // made here; shown only now, like the URL
			}
			return printJSON(doc)
		}
		if sec != "" {
			fmt.Printf("%s\nsecret: %s\n\nShown only now. Calls must be signed (X-Hub-Signature-256, GitHub's webhook secret)\nor carry the secret as Authorization (Harbor's auth header).\n", u, sec)
			return nil
		}
		fmt.Printf("%s\n\nShown only now. Deploy with:\n  curl -fsS -X POST %s            # redeploy (or build a git app)\n  curl -fsS -X POST '%s?tag=v1.2.3'  # an image tag\nor paste it as a registry's push webhook (Docker Hub, GHCR, Harbor, Quay).\n", u, u, u)
		return nil
	case len(pos) == 2 && pos[0] == "delete":
		if _, _, err := c.do("DELETE", appPath(id, "/hooks/"+url.PathEscape(pos[1])), nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("deleted deploy hook %s\n", pos[1])
		return nil
	}
	return usagef("hooks: want nothing (list), create NAME or delete NAME")
}
