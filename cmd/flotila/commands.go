package main

// The commands: what flotila help says about each and what shell completion
// offers come from this one table (help.go, completion.go). help_test.go and
// completion_test.go check it against the commands and their flags in the
// source, so a new command or flag without an entry fails the tests. What a
// flag does is said once, where the command defines it.

// compSpec describes one command (or subcommand).
type compSpec struct {
	// line: what it does, in the list of commands.
	line string
	// usage: what follows the command's name, one form a line; the first
	// one (or the one starting with the action typed) goes with a mistake.
	usage string
	// about: more about it, printed as it is.
	about string
	// examples: command lines, checked against the flags by a test.
	examples string

	// flags: space-separated names; "name=" takes a value, "name=KIND" a
	// value completed as KIND (see compValues).
	flags string
	// args: the KIND of each positional argument in order; a KIND ending
	// in "..." repeats.
	args []string
	// subs: subcommands with flag sets of their own (addon dump, env diff).
	// Subcommands that share the parent's flags are a choice in args[0].
	subs map[string]*compSpec
}

// helpGroups: the commands as flotila help lists them, the most used first.
var helpGroups = []struct {
	name  string
	names []string
}{
	{"Start", []string{"login", "init", "link", "unlink", "whoami", "logout", "ui", "open"}},
	{"Apps", []string{"apps", "deploy", "status", "logs", "env", "exec", "run", "rollback", "undo", "builds", "deploys",
		"release", "cron", "promote", "canary", "rollouts", "watches", "maintenance", "dev", "proxy", "cp", "domains", "hooks", "image"}},
	{"Add-ons", []string{"addon"}},
	{"Observe", []string{"top", "metrics", "checks", "alerts", "incidents", "errors", "activity", "events", "costs", "security", "comment", "share"}},
	{"Projects as code", []string{"projects", "export", "plan", "apply", "import", "gitops", "pipeline", "seal", "templates"}},
	{"Cluster and access", []string{"cluster", "doctor", "nodes", "storage", "backups", "approvals", "access", "tokens", "users", "teams", "invites", "trash", "lockdown", "announcements", "snapshot"}},
	{"Scripts and this CLI", []string{"api", "ci-token", "completion", "version", "upgrade", "help"}},
}

var upgradeCommand = &compSpec{
	line:  "update this CLI to the control plane's release",
	usage: "[-check] [-version V | -latest] [-force]",
	about: `Installs the control plane's release of the CLI, checked against SHA256SUMS,
in place of this binary. flotila self-update is the same command.`,
	examples: `flotila upgrade -check
flotila upgrade`,
	flags: "check version= latest force base-url=",
}

// commands: every CLI command (the server itself takes no command).
var commands = map[string]*compSpec{
	"login": {
		line:  "sign in and store the server and a token",
		usage: "[URL] [-no-browser] [-token]",
		about: `Prints a code to approve in the browser (signed in to the UI), then stores the
server and a new API token (cli@<host>, 90 days) in
~/.config/flotila/config.json. -token pastes a token instead.`,
		examples: `flotila login https://admin.example.com
flotila login -no-browser https://admin.example.com`,
		flags: "token no-browser", args: []string{""},
	},
	"link": {
		line:  "make an app the default of this directory",
		usage: "[APP] [-p PROJECT] [-e ENV] [-n NAME] [-dir DIR]",
		about: `Writes .flotila/link: the app of commands run here without -a. Picked from a
list when several match.`,
		examples: `flotila link shop/production/web
flotila link -p shop -e staging`,
		flags: "p=project e=env n= dir=dir", args: []string{"app"},
	},
	"unlink": {line: "remove this directory's link"},
	"logout": {
		line:  "forget the stored server and token",
		about: "The token itself stays valid until you revoke it (flotila tokens revoke).",
	},
	"whoami": {line: "who you are signed in as, and where", usage: "[-json]", flags: "json"},
	"ci-token": {
		line: "print a short-lived token for this CI job",
		about: `Exchanges the job's OIDC ID token (a CI trust rule of the project must match
it). Other commands do it themselves with FLOTILA_OIDC=true.`,
	},
	"help": {
		line:  "help for a command, or: flotila help environment",
		usage: "[COMMAND [SUBCOMMAND]]\nenvironment",
		about: `flotila COMMAND -h prints the same. flotila help environment lists the
environment variables, how apps are named and the exit codes.`,
		examples: `flotila help deploy
flotila help addon users`,
	},
	"doctor": {
		line:  "health checks of the platform, or of one app (-a)",
		usage: "[-q] [-json]\n-a APP [-q] [-json]",
		about: `The platform (admin): Raft, nodes, edge, certificates, backups, components,
2FA and more; exit 0 ok, 1 warnings, 2 failures.
An app: instances, last deploy, health, memory, CPU, edge, traffic, databases,
env, volumes, alerts and more; exit 1 on any failure.`,
		examples: `flotila doctor -q
flotila doctor -a shop/production/web`,
		flags: "a=app json q refresh",
	},
	"version": {
		line:     "the release of this CLI and of the control plane",
		usage:    "[-check] [-json]",
		about:    "-check prints a newer release with its Breaking / action needed, and exits 1\nwhen there is one.",
		examples: "flotila version -check",
		flags:    "check json",
	},
	"apps": {
		line:  "list, create, edit, pause, scale, clone, delete apps",
		usage: "[list] [-p PROJECT] [-json]",
		about: "Without a subcommand: the apps you can see, with their state.",
		examples: `flotila apps -p shop
flotila apps create shop/production/api -image ghcr.io/acme/api:1.0 -port 8080`,
		flags: "p=project json", args: []string{"list"}, subs: map[string]*compSpec{
			"create": {
				line:  "a new app from an image, a git repository or a file",
				usage: "APP -image IMAGE [-port N] [-domain D] [-size S]\nAPP -repo URL [-ref REF] [-path DIR] [-port N] [-domain D] [-size S]\nAPP -f FILE",
				about: `With -repo the first build starts at once; it deploys when it succeeds. DIR is
the app's directory in the repository. FILE is YAML as apps edit shows it.`,
				examples: `flotila apps create shop/production/api -image ghcr.io/acme/api:1.0 -port 8080 -domain auto
flotila apps create shop/production/web -repo https://github.com/acme/shop -path web -port 3000`,
				flags: "image= repo= ref= path= port= domain=auto size= f=file json",
			},
			"edit": {
				line:  "the app as YAML in your editor",
				usage: "[APP] [-yes] [-json]",
				about: `Opens $VISUAL or $EDITOR, shows the plan, asks and saves. Env values stay on
the server: null keeps them.`,
				examples: "flotila apps edit shop/production/web",
				flags:    "yes json", args: []string{"app"},
			},
			"delete": {
				line:     "delete an app (into the trash)",
				usage:    "APP [-addons] [-yes] [-json]",
				about:    "Shows the impact, asks for the name and moves the app to the trash\n(flotila trash). Its add-ons stay; -addons moves the ones only it uses there too.",
				examples: "flotila apps delete shop/staging/web -addons",
				flags:    "addons yes json", args: []string{"app"},
			},
			"clone": {
				line:  "a copy in another environment or project",
				usage: "[-a] APP PROJECT/ENV[/NAME] [-domain SVC=DOMAIN]... [-values | -no-values] [-suspend-cron]",
				about: `A new app from APP's spec. Links follow databases of the same name; env values
come along only for the project's admin.`,
				examples: "flotila apps clone shop/production/web shop/staging -domain web=staging.example.com",
				flags:    "a=app domain= values no-values suspend-cron json", args: []string{"app", ""},
			},
			"pause": {
				line:  "scale every service to 0",
				usage: "[-a] APP [-suspend-cron]",
				about: `The edge shows a maintenance page; the job, volumes and backups stay. flotila
apps resume brings the app back.`,
				examples: "flotila apps pause shop/staging/web -suspend-cron",
				flags:    "a=app suspend-cron json", args: []string{"app"},
			},
			"resume": {
				line:     "start a paused app with the counts it had",
				usage:    "[-a] APP",
				examples: "flotila apps resume shop/staging/web",
				flags:    "a=app json", args: []string{"app"},
			},
			"move-volumes": {
				line:  "move a service's volumes to shared storage or back",
				usage: "[-a] APP [-s SVC] -to shared|node [-empty] [-replace] [-wait]",
				about: `The service stops while its files are copied and compared, then starts on the
new volumes; the old ones are deleted. A failed copy leaves everything where it
was. -empty starts on new, empty volumes without a copy (the node with the data
is lost); -replace overwrites volumes left on the target. Both take the
project's admin.`,
				examples: "flotila apps move-volumes shop/production/blog -to shared -wait",
				flags:    "a=app s= to=shared|node empty replace wait json", args: []string{"app"},
			},
			"scale": {
				line:  "change a service's size or count",
				usage: "[-a] APP [-s SVC] [-size NAME] [-count N]\n[-a] APP -list",
				about: `-size sets a size preset's CPU and memory; -list shows the sizes with their
cost and whether there is room.`,
				examples: `flotila apps scale shop/production/web -list
flotila apps scale shop/production/web -s web -size m -count 3`,
				flags: "a=app s= size= count= list json", args: []string{"app"},
			},
			"bulk": {
				line:  "one action on up to 50 apps",
				usage: "-action ACTION [-env PROJECT/ENV] [APP...] [-count SVC=N]... [-set K=V]... [-unset K]... [-suspend-cron]",
				about: `ACTION: redeploy, restart (in place), pause, resume, scale, env-set, env-unset.
Each app is its own request, so approvals and freezes apply per app.`,
				examples: `flotila apps bulk -action restart -env shop/staging
flotila apps bulk -action env-set -set LOG_LEVEL=debug shop/staging/web shop/staging/api`,
				flags: "action=redeploy|restart|pause|resume|scale|env-set|env-unset env= count= set= unset= suspend-cron json", args: []string{"app..."},
			},
			"template-update": {
				line:  "what a newer version of the app's template changes",
				usage: "[-a] APP [-apply [-change PATH]... [-all] [-backup]] [-json]",
				about: "-apply applies the changes to what you did not change yourself.",
				examples: `flotila apps template-update shop/production/blog
flotila apps template-update shop/production/blog -apply -backup`,
				flags: "a=app apply change= all backup json override-freeze", args: []string{"app"},
			},
			"deploy-key": {
				line:     "git over SSH: the public key and the host key",
				usage:    "[-a] APP [-rotate | -pin] [-json]",
				about:    "Prints the public key to add to the git host and the pinned host key.",
				examples: "flotila apps deploy-key shop/production/web",
				flags:    "a=app rotate pin json", args: []string{"app"},
			},
		}},
	"status": {
		line:     "an app's instances: service, node, health",
		usage:    "[-a APP] [-s SERVICE] [-json]",
		examples: "flotila status -a shop/production/web",
		flags:    "a=app s= json",
	},
	"logs": {
		line:  "an app's logs; logs search: central logs of many apps",
		usage: "[-a APP] [-s SERVICE | -run RUN] [-task T] [-n BYTES] [-f]",
		examples: `flotila logs -a shop/production/web -f
flotila logs search -p shop -level error -range 1h`,
		flags: "a=app s= f n= run= task= json", subs: map[string]*compSpec{
			"search": {
				line: "search the central logs; saved searches",
				usage: `[-saved NAME] [-p PROJECT] [-e ENV] [-app NAME] [-s SERVICE] [-level L] [-q TEXT] [-trace ID] [-scope S] [-range R] [-n LINES] [-json]
-save NAME [-shared] [filters]
-list [-p PROJECT]`,
				examples: `flotila logs search -p shop -e production -level error -q timeout
flotila logs search -saved checkout-errors`,
				flags: "saved= save= shared list scope=apps|platform|all p=project e=env app= s= level=error|warn|info q= trace= range=15m|1h|6h|24h|7d n= json",
			},
		}},
	"exec": {
		line:  "a shell or a command in a running instance",
		usage: "[-a APP] [-s SERVICE] [-i INSTANCE] [-task T] [-reason R] [-- CMD ARGS...]",
		about: `Without CMD a shell. CMD's exit status is passed on; in a pipe or a script it
gets no terminal, stdin is passed to it and stderr stays apart. One argument
with spaces is a shell line. flotila run starts a new container instead.`,
		examples: `flotila exec -a shop/production/web -s worker
flotila exec -a shop/production/web -- node -v
flotila exec -a shop/production/web -- "ls -la | head"`,
		flags: "a=app s= i= task= reason= minutes= no-wait",
	},
	"proxy": {
		line:  "a local port tunnelled to a database or a service",
		usage: "TARGET [-p PORT] [-i INSTANCE] [-pool] [-member N] [-management] [-grpc] [-native]",
		about: `TARGET is project/environment/db, or project/environment/app[/service]. The
tunnel goes through the control plane: for psql, a GUI client or a debugger.`,
		examples: `flotila proxy shop/production/main
flotila proxy shop/production/web/web -p 8080`,
		flags: "p= bind= i= pool member= management grpc native reason= minutes= no-wait", args: []string{"target"},
	},
	"dev": {
		line:  "run a local command against the app's databases",
		usage: "[-a APP] [-role readonly|readwrite] [-ttl 1h] [-env-file FILE] [-reason R] -- CMD ARGS...",
		about: `Makes temporary credentials for the linked databases (postgres, mysql,
mariadb), opens local tunnels and sets the links' variables (DATABASE_URL...).
The credentials are revoked when CMD exits; its exit status is passed on.`,
		examples: "flotila dev -a shop/staging/web -env-file .env -- npm run dev",
		flags:    "a=app role=readonly|readwrite ttl= env-file=file reason= minutes= no-wait", args: []string{""},
	},
	"cp": {
		line:  "copy files to or from a running instance",
		usage: "SRC DST [-max 1G] [-q] [-task T] [-reason R]",
		about: `One side is [db:]project/environment/name[/service][:instance]:/path, the other
a local file or directory (- is a tar stream on stdin or stdout). Directories,
modes and links are kept; progress goes to stderr.`,
		examples: `flotila cp shop/production/web:/app/report.csv .
flotila cp ./seed db:shop/staging/main:/tmp/seed`,
		flags: "max= q task= reason= minutes= no-wait", args: []string{"file", "file"},
	},
	"env": {
		line: "variables: show, set, unset, import, rotate, history",
		usage: `[-a APP [-s SERVICE] | -g GROUP]
set [-a APP [-s SERVICE] | -g GROUP] [-dry-run] KEY=VALUE...
unset [-a APP [-s SERVICE] | -g GROUP] [-dry-run] KEY...
history [-a APP]
rollback [-a APP] VERSION
rotate [-a APP [-s SERVICE] | -g GROUP] [-format F] [-dry-run] KEY...
rotate -schedule [-p PROJECT | -a APP]`,
		about: `Without a subcommand: the variables' names (values are write-only).
  set, unset   change variables and deploy
  history      who changed which variables, by version
  rollback     put a version's variables back and deploy
  rotate       new generated values of the same shape, never shown (secrets the
               apps make up); -schedule: when the project's scheduled rotation
               rotates each key, or why not

-s is a service's own env (over the app's). -g is an env group, <project>/<name>
(project-wide) or <project>/<environment>/<name>: set creates it, and apps
taking it are redeployed.`,
		examples: `flotila env set -a shop/production/web LOG_LEVEL=debug
flotila env set -g shop/mail SMTP_HOST=smtp.example.com
flotila env rollback -a shop/production/web 2`,
		flags: "a=app s= g= dry-run format= schedule p=project json", args: []string{"set|unset|list|history|rollback|rotate"}, subs: map[string]*compSpec{
			"diff": {
				line:  "two environments side by side",
				usage: "[-p PROJECT] FROM TO [-json]",
				about: `Apps and databases by name: images, settings and env keys (values only as equal
or different).`,
				examples: "flotila env diff -p shop staging production",
				flags:    "p=project json", args: []string{"env", "env"},
			},
			"import": {
				line:     "set what a .env file says, as one change",
				usage:    "[-a APP [-s SERVICE] | -g GROUP] FILE|- [-replace] [-dry-run]",
				examples: "flotila env import -a shop/production/web .env -dry-run",
				flags:    "a=app s= g= replace dry-run json", args: []string{"file"},
			},
			"matrix": {
				line:  "one app's keys across the environments",
				usage: "[-p PROJECT] [APP] [-json]",
				about: "Which keys are set, missing or equal (#n), and the env groups; never values.",
				examples: `flotila env matrix -p shop web
flotila env matrix copy -p shop -from staging -to production web API_URL`,
				flags: "p=project json", args: []string{"app"}, subs: map[string]*compSpec{
					"copy": {
						line:     "copy a key's value to other environments",
						usage:    "[-p PROJECT] -from ENV [-to ENV,...] [-dry-run] [APP] KEY",
						about:    "The value is copied on the server and never shown. KEY or service:KEY.",
						examples: "flotila env matrix copy -p shop -from staging -to production web API_URL",
						flags:    "p=project from=env to= dry-run json", args: []string{"app", ""},
					},
				}},
			"stale": {
				line:  "secret keys that are due for a change",
				usage: "[-p PROJECT] [-all] [-json]\n-a APP [-json]",
				about: `Keys older than the project's secrets policy, per app and env group; with -a
when each of an app's keys last changed.`,
				examples: "flotila env stale -p shop",
				flags:    "p=project a=app all json", args: []string{"project"},
			},
			"create": {
				line:     "a copy of an environment",
				usage:    "PROJECT NAME -from ENV [-ttl 8h] [-data previews]",
				about:    "With -ttl it is removed when that runs out.",
				examples: "flotila env create shop review-7 -from staging -ttl 8h",
				flags:    "from=env ttl= data=previews json", args: []string{"project"},
			},
			"extend": {
				line:     "move an environment's expiry",
				usage:    "PROJECT NAME -ttl 4h",
				about:    "It expires that long from now.",
				examples: "flotila env extend shop review-7 -ttl 4h",
				flags:    "ttl= json", args: []string{"project", "env"},
			},
			"keep": {
				line:     "an environment no longer expires",
				usage:    "PROJECT NAME",
				examples: "flotila env keep shop review-7",
				flags:    "json", args: []string{"project", "env"},
			},
			"delete": {
				line:     "remove an environment now",
				usage:    "PROJECT NAME [-purge] [-yes]",
				examples: "flotila env delete shop review-7",
				flags:    "purge yes json", args: []string{"project", "env"},
			},
			"schedule": {
				line: "pause and resume an environment by the clock",
				usage: `PROJECT [ENV]
PROJECT ENV -pause CRON -resume CRON [-tz ZONE] [-exclude APPS] [-suspend-cron]
PROJECT ENV -now pause|resume
PROJECT ENV -delete`,
				about:    "Shows the schedules, or sets one. -now holds until the next entry.",
				examples: `flotila env schedule shop staging -pause "0 19 * * 1-5" -resume "0 7 * * 1-5" -tz Europe/Bratislava`,
				flags:    "pause= resume= tz= exclude= suspend-cron now=pause|resume delete json", args: []string{"project", "env"},
			},
		}},
	"deploy": {
		line: "deploy an image, or build a git app",
		usage: `[-a APP] [-image IMAGE | -ref REF | -dir DIR] [-wait]
[-a APP] -dir DIR -watch [-debounce 2s] [-once-healthy]
[-a APP] -at TIME [-image IMAGE] [-note TEXT]
[-a APP] -scheduled | -cancel ID`,
		about: `An image app deploys -image, without it the same image again. A git app builds its branch, -ref, or the local
directory -dir as it is; -watch deploys the directory again on every change.
-at schedules it (without -image a redeploy).`,
		examples: `flotila deploy -a shop/production/web -image ghcr.io/acme/web:1.5.0 -wait
flotila deploy -a shop/production/api -ref v1.5.0 -wait
flotila deploy -a shop/production/web -at 2h -note "after the sale"`,
		flags: "a=app image= ref= dir=dir wait no-cache at= note= scheduled cancel= watch debounce= once-healthy json",
	},
	"promote": {
		line:  "bring an environment's images to another one",
		usage: "[-p PROJECT] FROM TO [APP...] [-resources] [-env keys|values] [-no-image] [-dry-run]",
		about: `The same apps of TO get the source's images (and optionally CPU and memory, and
missing env keys) as ordinary changes: approvals and freezes apply.`,
		examples: `flotila promote -p shop staging production -dry-run
flotila promote -p shop staging production web`,
		flags: "p=project resources env=keys|values no-image dry-run json", args: []string{"env", "env", "app..."},
	},
	"rollback": {
		line:  "go back to the previous build or image",
		usage: "[-a APP] [BUILD] [-json]",
		about: `A git app deploys its newest successful build before the running one, or BUILD
(flotila builds lists them). An app that runs an image goes back to the image
of its newest earlier deploy with another one; other settings stay.`,
		examples: `flotila rollback -a shop/production/web
flotila rollback -a shop/production/api 20261210-141501-ab12`,
		flags: "a=app json", args: []string{""},
	},
	"builds": {
		line:  "the app's builds, and why one failed",
		usage: "[-a APP] [BUILD] [-n N] [-json]",
		about: `Lists the builds, failed ones with why. With BUILD: why it failed, a hint and
the matching log lines.`,
		examples: `flotila builds -a shop/production/web
flotila builds -a shop/production/web 20261210-141501-ab12`,
		flags: "a=app n= json", args: []string{""}, subs: map[string]*compSpec{
			"findings": {
				line:     "the secret scan of a build",
				usage:    "[-a APP] [BUILD] [-all] [-json]",
				about:    "Of the newest build, or that one: file, line, rule and hash.",
				examples: "flotila builds findings -a shop/production/web",
				flags:    "a=app all json", args: []string{""},
			},
		}},
	"undo": {
		line:     "undo the app's last change",
		usage:    "[-a APP] [-dry-run] [-json]",
		about:    "Settings, env, scale, image or pause, unless the app changed since.",
		examples: "flotila undo -a shop/production/web -dry-run",
		flags:    "a=app dry-run json",
	},
	"release": {
		line:     "the release command's last run, or run it again",
		usage:    "[-a APP] [retry] [-json]",
		examples: "flotila release -a shop/production/web retry",
		flags:    "a=app json", args: []string{"retry"},
	},
	"run": {
		line:  "a one-off command with the app's image and env",
		usage: "[-a APP] [-i] [-timeout D] [-d] -- COMMAND [ARGS...]",
		about: `The command gets the app's databases too. -i is a terminal (the default when
stdin is one), -d starts it and prints its ID (flotila logs -run ID). The
command's exit status is passed on.`,
		examples: `flotila run -a shop/production/web -- bin/rails console
flotila run -a shop/production/web -d -- bin/rake reindex`,
		flags: "a=app i timeout= d json",
	},
	"canary": {
		line:  "a new version waiting for promotion",
		usage: "[-a APP] [-s SERVICE]\npromote [-a APP] [-s SERVICE]\nabort [-a APP] [-s SERVICE]\nweight N [-a APP] [-s SERVICE]",
		about: `Shows a canary or blue-green version, promotes it, aborts it, or sets the
percentage of the traffic it gets.`,
		examples: `flotila canary -a shop/production/web weight 25
flotila canary -a shop/production/web promote`,
		flags: "a=app s= json", args: []string{"promote|abort|weight"},
	},
	"maintenance": {
		line:  "a maintenance page in place of the app",
		usage: "[-a APP] [on|off] [-s SERVICE] [-m MESSAGE] [-allow IPS]",
		about: `The edge answers for all services with a domain, or -s. Addresses in -allow
still get through.`,
		examples: `flotila maintenance -a shop/production/web on -m "Back at 14:00" -allow 203.0.113.7
flotila maintenance -a shop/production/web off`,
		flags: "a=app s= m= allow= json", args: []string{"on|off"},
	},
	"approvals": {
		line:  "changes waiting in protected environments",
		usage: "[-all]\nshow ID\napprove ID [-m COMMENT] [-force]\nreject ID [-m COMMENT]",
		about: "show lists what the change would change, old and new; approve applies the change; reject also withdraws your own.",
		examples: `flotila approvals
flotila approvals show ap-3f9c21a0b7d4
flotila approvals approve ap-3f9c21a0b7d4 -m "checked on staging"`,
		flags: "all m= force json", args: []string{"show|approve|reject"},
	},
	"access": {
		line: "ask for a higher role for a while, decide requests",
		usage: `[-all]
request -p PROJECT [-role admin] -for 2h -reason TEXT [-break-glass]
approve ID [-m NOTE]
reject ID [-m NOTE]
revoke ID
cancel ID`,
		about: "Without a subcommand: just-in-time access requests, yours and those you decide.",
		examples: `flotila access request -p shop -role admin -for 2h -reason "rotate the database password"
flotila access approve ac-4f1e9a7c20b1`,
		flags: "all p=project role=deployer|admin for= reason= break-glass m= json", args: []string{"request|review|approve|reject|revoke|cancel"}, subs: map[string]*compSpec{
			"review": {
				line:  "who has access to a project, and how",
				usage: "[-p PROJECT] [-flag FLAG] [-csv | -json]\n[-p PROJECT] -attest [-m NOTE]",
				examples: `flotila access review -p shop -flag no_2fa
flotila access review -p shop -attest -m "Q4 review"`,
				flags: "p=project csv flag=admin|unused_90d|never_expires|no_2fa|broad|disabled|sso_managed|expired attest m= json",
			},
		}},
	"addon": {
		line:  "databases and services: create, connect, back up, restore",
		usage: "SUBCOMMAND [DB] ...",
		about: "DB is project/environment/name.",
		examples: `flotila addon list -p shop
flotila addon create shop/production/main -kind postgres -link web`,
		subs: map[string]*compSpec{
			"list": {
				line:     "databases and services you can see",
				usage:    "[-p PROJECT] [-json]",
				examples: "flotila addon list -p shop",
				flags:    "p=project json",
			},
			"create": {
				line:  "a new add-on, linked to an app",
				usage: "DB -kind KIND [-version V] [-size S] [-backup CRON|off] [-link APP]\nDB -f FILE [-link APP]",
				about: `APP is an app of the same environment. FILE is YAML as addon edit shows it.
Backed up every day at 03:00 UTC and kept 14 days unless -backup says otherwise.`,
				examples: `flotila addon create shop/production/main -kind postgres -version 17 -link web
flotila addon create shop/production/cache -kind redis`,
				flags: "kind=dbkind version= size= backup= link=app f=file json",
			},
			"edit": {
				line:     "the add-on as YAML in your editor",
				usage:    "DB [-yes] [-json]",
				about:    "Like flotila apps edit.",
				examples: "flotila addon edit shop/production/main",
				flags:    "yes json", args: []string{"addon"},
			},
			"scale": {
				line:  "an add-on's size: CPU, memory, a Redis data limit",
				usage: "DB [-size S] [-memory MB] [-cpu MHZ] [-yes] [-json]\nDB [-max-memory 200mb|auto] [-policy P]   (redis, valkey)",
				about: `Without a setting it prints the size. Shows the plan and asks; saving restarts
the add-on. Redis and Valkey keep all data in memory: -max-memory is how much,
-policy what happens then (allkeys-lru evicts old keys). A volume has no size to
set: it grows up to the free disk of its machine.`,
				examples: `flotila addon scale shop/production/cache
flotila addon scale shop/production/cache -memory 512 -max-memory 400mb -policy allkeys-lru`,
				flags: "size= memory= cpu= max-memory= policy= yes json", args: []string{"addon"},
			},
			"delete": {
				line:     "delete an add-on (into the trash)",
				usage:    "DB [-yes] [-json]",
				about:    "Like flotila apps delete.",
				examples: "flotila addon delete shop/staging/main",
				flags:    "yes json", args: []string{"addon"},
			},
			"upgrade": {
				line:  "a major version upgrade into a new database",
				usage: "DB VERSION [-name NEW] [-switch] [-nowait]",
				about: `Backs up, copies and checks the row counts; the new database is <db>-<major>
unless -name says otherwise. -switch moves the apps over when the check passed
(else POST /api/addons/NEW/upgrade/switch or the UI).`,
				examples: "flotila addon upgrade shop/production/main 18 -switch",
				flags:    "name= switch nowait json", args: []string{"addon"},
			},
			"dump": {
				line:  "download a dump, live or of a backup",
				usage: "DB [-o FILE] [-backup latest|ID] [-masked | -unmasked] [-database NAME]",
				about: `pg_dump, gzipped mysqldump, mongodump, a redis RDB or a libSQL file, to FILE
(default: the name the server gives; - for stdout). A database with masking
rules is masked by them unless -unmasked (the project's admins).`,
				examples: "flotila addon dump shop/production/main -o main.dump -backup latest",
				flags:    "o=file backup=latest masked unmasked database= json", args: []string{"addon"},
			},
			"connect": {
				line:  "psql or mysql with a temporary user of your own",
				usage: "DB [-database NAME] [-rw] [-ttl MIN] [-m REASON] [-print] [-keep]",
				about: "The user is readonly (-rw for admins), reached through a tunnel and revoked when\nthe client exits. -database: one inside the add-on that an app has for itself.",
				examples: `flotila addon connect shop/production/main
flotila addon connect shop/production/main -print`,
				flags: "database= rw ttl= m= print keep", args: []string{"addon"},
			},
			"exec": {
				line:  "a shell or a command in its container (admins)",
				usage: "DB [-i INSTANCE] [-reason R] [-- CMD ARGS...]",
				about: "In the primary. Like flotila exec: CMD's exit status is passed on, in a pipe\nstdin and the output are passed as they are.",
				examples: `flotila addon exec shop/production/main
flotila addon exec shop/production/main -- df -h`,
				flags: "i= reason= minutes= no-wait", args: []string{"addon"},
			},
			"schema": {
				line:  "tables, or one table's columns and keys",
				usage: "DB [TABLE] [-database NAME] [-schema S] [-q TEXT] [-limit N] [-json]",
				about: `Tables and views with row estimates and sizes (postgres, mysql, mariadb), or the
columns, indexes and foreign keys of TABLE or schema.table.`,
				examples: `flotila addon schema shop/production/main -q order
flotila addon schema shop/production/main orders`,
				flags: "database= schema= q= limit= json", args: []string{"addon"},
			},
			"query": {
				line:  "run SQL, a saved query, or show a plan",
				usage: "DB SQL|- [-database NAME] [-write] [-explain plan|analyze] [-json | -csv]\nDB -saved NAME [-p name=value]... [-json | -csv]\nDB -list",
				about: `Read-only unless -write (admins). -explain prints the plan as a tree with hints;
analyze runs the statement and rolls it back. -saved runs a saved or built-in
query (largest tables, blocking locks, slow queries...); -list lists them.
-database NAME: one inside the add-on that an app has for itself.`,
				examples: `flotila addon query shop/production/main "select count(*) from orders"
flotila addon query shop/production/main -list`,
				flags: "database= write explain=plan|analyze json csv saved= p= list reason= minutes= no-wait", args: []string{"addon"},
			},
			"backup": {
				line:     "run the backup now",
				usage:    "DB [-wait] [-pin] [-note TEXT]",
				about:    "-wait: until it ended, status 1 when it failed. -pin: retention keeps its\nsnapshots (in both repositories).",
				examples: `flotila addon backup shop/production/main -wait -pin -note "before 2.0"`,
				flags:    "wait pin note= json", args: []string{"addon"},
			},
			"backups": {
				line:     "the backups' snapshots, newest first",
				usage:    "DB [-copy] [-json]",
				about:    "The IDs that restore, dump -backup and pin take.",
				examples: "flotila addon backups shop/production/main",
				flags:    "copy json", args: []string{"addon"},
			},
			"pin": {
				line:     "keep a snapshot, with a note",
				usage:    "DB SNAPSHOT [-note TEXT] [-copy]",
				examples: `flotila addon pin shop/production/main 1a2b3c4d -note "before 2.0"`,
				flags:    "note= copy json", args: []string{"addon"},
			},
			"unpin": {
				line:     "let retention remove a snapshot again (admins)",
				usage:    "DB SNAPSHOT [-copy]",
				examples: "flotila addon unpin shop/production/main 1a2b3c4d",
				flags:    "note= copy json", args: []string{"addon"},
			},
			"users": {
				line:  "the database's users: list, create, rotate, delete",
				usage: "[list] DB\ncreate DB NAME [-role R] [-schema S] [-rotate-with-db]\nrotate DB NAME\ndelete DB NAME",
				about: `Users per link and made by hand. create and rotate print the password once;
creating, rotating and deleting is for the project's admins.`,
				examples: `flotila addon users shop/production/main
flotila addon users create shop/production/main metabase -role readonly -schema reporting`,
				flags: "role=readonly|readwrite|owner schema= rotate-with-db json", args: []string{"list|create|rotate|delete", "addon"},
			},
			"restore": {
				line:  "restore a backup, whole or chosen tables (admins)",
				usage: "DB SNAPSHOT|latest -table T[,T] [-original [-replace]] [-database NAME] [-from DB] [-copy] [-nowait]\nDB SNAPSHOT|latest -all [-yes] [-skip-backup] [-from DB] [-copy] [-nowait]\nDB SNAPSHOT|latest -list [-database NAME]",
				about: `The tables arrive as <table>_restored_<time> next to the others, or under their
own names with -original (-replace: their rows, backed up first). -list prints
the snapshot's tables. -all replaces the whole database with the backup, after
backing up the current data. -database: one inside the add-on that an app has
for itself.`,
				examples: `flotila addon restore shop/production/main latest -list
flotila addon restore shop/production/main latest -table orders
flotila addon restore shop/staging/main latest -all`,
				flags: "table= all skip-backup yes list original replace database= from= copy nowait json", args: []string{"addon"},
			},
			"refresh": {
				line:     "fill DB from its refresh source's backup (admins)",
				usage:    "DB [-nowait]\nDB -status",
				about:    "Restores the source's latest backup now and follows it.",
				examples: "flotila addon refresh shop/staging/main",
				flags:    "status nowait json", args: []string{"addon"},
			},
			"move": {
				line:  "move DB to another node or node pool (admins)",
				usage: "DB -pool POOL [-nowait]\nDB -node NODE [-member N] [-nowait]\nDB -continue\nDB -status",
				about: `Copies the data there while the database keeps working (postgres, mysql,
mariadb, mongodb) and follows the move.`,
				examples: `flotila addon move shop/production/main -pool db
flotila addon move shop/production/main -node db-2`,
				flags: "pool= node= member= continue status nowait json", args: []string{"addon"},
			},
			"import": {
				line:     "fill DB from an external database (admins)",
				usage:    "DB [URL|-] [-database NAME] [-skip-backup] [-nowait]\nDB -status\nDB -cancel",
				about:    "The URL comes from the argument, stdin (-) or FLOTILA_IMPORT_URL.\n-database: one inside the add-on that an app has for itself.",
				examples: "flotila addon import shop/production/main -",
				flags:    "database= skip-backup nowait status cancel json", args: []string{"addon"},
			},
		}},
	"init": {
		line:  "set up an app from this directory",
		usage: "[-dir DIR] [-p PROJECT] [-e ENV] [-n NAME] [-domain D] [-port N] [-db KIND|none] [-upload] [-o FILE] [-no-create] [-y]",
		about: `Detects the stack and a database, writes flotila.yaml and creates the project,
the database and the app (from the git remote, or built from uploads).`,
		examples: `flotila init
flotila init -p shop -e staging -n web -y`,
		flags: "dir=dir p=project e=env n= domain= port= db=dbkind upload o=file no-create y",
	},
	"gitops": {
		line:  "a project's sync from flotila.yaml in git",
		usage: "PROJECT [-runs N] [-json]\nPROJECT sync [-apply]",
		about: "Source, status, drift and recent runs. sync checks now; -apply also applies\ndrift (admin).",
		examples: `flotila gitops shop
flotila gitops shop sync`,
		flags: "apply runs= json", args: []string{"project", "sync"},
	},
	"hooks": {
		line:  "deploy hooks: secret URLs that deploy the app",
		usage: "[-a APP]\ncreate NAME [-a APP] [-tags v*,1.*] [-secret]\ndelete NAME [-a APP]",
		about: "POST to the URL; ?tag= names an image tag, ?ref= what a git app builds.",
		examples: `flotila hooks -a shop/production/web
flotila hooks -a shop/production/web create ci -tags "v*" -secret`,
		flags: "a=app tags= secret json", args: []string{"create|delete"},
	},
	"cron": {
		line:  "cron entries and their runs; run one now",
		usage: "[-a APP]\nruns NAME [-a APP] [-n 20] [-status failed] [-log] [-json]\nrun NAME [-a APP]",
		about: `Without a subcommand: schedule, next and last run of each entry.
  runs   an entry's runs of the last 30 days: exit code, duration, last lines
  run    start one now (deployer)`,
		examples: `flotila cron -a shop/production/web
flotila cron -a shop/production/web runs cleanup -status failed -log`,
		flags: "a=app n= status=running|succeeded|failed|lost json log", args: []string{"runs|run", ""},
	},
	"cluster": {
		line:  "a new cluster on your servers, over SSH",
		usage: "create [USER@]HOST[=PRIVATE-IP]... [-domain HOST] [-apps-domain DOMAIN] [-email ADDR] [-version V] [-- BOOTSTRAP FLAGS]",
		about: `Runs bootstrap.sh on each fresh Debian or Ubuntu server: the first one starts
the cluster, the others join it. Several servers need a private network; give
HOST=PRIVATE-IP when a server has more than one private address. Ports, keys and
jump hosts come from your ~/.ssh/config. Safe to run again, also with more
servers.`,
		examples: `flotila cluster create root@203.0.113.7
flotila cluster create root@203.0.113.7 root@203.0.113.8 root@203.0.113.9 -domain admin.example.com -email ops@example.com`,
		flags: "domain= apps-domain= email= version=", args: []string{"create", ""},
	},
	"users": {
		line:  "accounts: roles, disable, delete (admin)",
		usage: "[list]\nrole USER admin|deployer|viewer\ndisable|enable USER\ndelete USER [-yes]",
		about: "New people get an invite: flotila invites create ROLE.",
		examples: `flotila users
flotila users role ann deployer`,
		flags: "yes json", args: []string{"list|role|disable|enable|delete", "", "admin|deployer|viewer"},
	},
	"teams": {
		line:  "teams, their members and project roles (admin)",
		usage: "[list]\nadd|remove TEAM USER...\nrole TEAM PROJECT admin|deployer|viewer|none\ndelete TEAM [-yes]",
		about: "add makes a team that does not exist.",
		examples: `flotila teams add shop-devs ann bob
flotila teams role shop-devs shop deployer`,
		flags: "yes json", args: []string{"list|add|remove|role|delete", "", "project", "admin|deployer|viewer|none"},
	},
	"invites": {
		line:  "invite people to make an account (admin)",
		usage: "[list]\ncreate ROLE [-email ADDRESS] [-expires 7d] [-projects P,Q] [-bind P=ROLE,...] [-teams T,...] [-2fa]\nrevoke ID",
		about: `create makes a single-use link, printed once, and mails it with -email when an
email channel exists.`,
		examples: `flotila invites create deployer -email ann@example.com -projects shop
flotila invites revoke 5f0e2a91`,
		flags: "email= expires= projects= bind= teams= 2fa json", args: []string{"list|create|revoke"},
	},
	"backups": {
		line: "the cluster's backup repository: show, set, test (admin)",
		usage: `[list]
set [REPOSITORY] [-access-key ID] [-secret-key-file FILE] [-region R] [-password-file FILE | -generate-password] [-init]
set -copy [REPOSITORY] ...
test [-init]`,
		about: `Where every backup goes (an add-on's own: flotila addon backups).
  set    only what is given changes; the repository is tested after it
         -copy is the second repository, at another provider
  test   open the repository with the stored settings

The password and the secret key are read from a file or from
FLOTILA_BACKUP_PASSWORD and FLOTILA_BACKUP_SECRET_KEY.`,
		examples: `flotila backups
flotila backups set s3:https://s3.example.com/acme-backups -access-key AKIA1 -secret-key-file key.txt -generate-password -init
flotila backups test`,
		flags: "copy generate-password password-file=file access-key= secret-key-file=file region= init json", args: []string{"list|set|test"},
	},
	"storage": {
		line: "shared storage: servers, volumes, primary, backups (admin)",
		usage: `[status] [-json]
primary SERVER
add ADDRESS
remove SERVER [-force] [-yes]
update [-yes]
backup
copy`,
		about: `Without a subcommand: its state, problems, database servers and volumes.
  primary  the standby takes over, e.g. before the primary's machine restarts
  add      prints the command that makes a machine a database server
  remove   its database stops, its data stays on the machine
  update   install the servers' updates, one server at a time
  backup   back the metadata up now
  copy     copy the files to the backup bucket now`,
		examples: `flotila storage
flotila storage primary storage-2
flotila storage add 10.0.0.32`,
		flags: "force yes json", args: []string{"status|primary|add|remove|update|backup|copy"},
	},
	"nodes": {
		line:  "the cluster's nodes: add, drain, remove, maintenance (admin)",
		usage: "[list] [-json]",
		about: `Without a subcommand: the nodes with their state, roles and the share of CPU
and memory that is reserved.`,
		examples: `flotila nodes
flotila nodes maintenance
flotila nodes meta node-1 disk=ssd`,
		flags: "json", args: []string{"list"}, subs: map[string]*compSpec{
			"add": {
				line:  "make a node in a cloud account, or print the join command",
				usage: "[-pool P] [-edge]\n-cloud ACCOUNT [-type T] [-location L] [-pool P] [-edge]",
				about: `Without -cloud it prints the command that joins a machine of your own. With it
flotila makes the server, which joins by itself; without -type the sizes and
prices are listed. The node runs apps, it is not a Nomad server.`,
				examples: `flotila nodes add
flotila nodes add -cloud hetzner
flotila nodes add -cloud hetzner -type cpx22`,
				flags: "cloud= type= location= pool= edge json",
			},
			"drain": {
				line:  "move a node's instances to other nodes",
				usage: "NODE [-deadline 10m]",
				about: `The node takes no new instances until flotila nodes resume. What has not moved by
the deadline is stopped; add-ons with their data on the node stop, too.`,
				examples: "flotila nodes drain node-4",
				flags:    "deadline= json", args: []string{""},
			},
			"resume": {
				line:     "let a drained node take instances again",
				usage:    "NODE",
				examples: "flotila nodes resume node-4",
				flags:    "json", args: []string{""},
			},
			"remove": {
				line:  "remove a node, with the server flotila made for it",
				usage: "NODE [-force] [-yes]",
				about: `A node that is down is forgotten. One whose server flotila or an autoscaling
group made (also a group that is off) is removed once it is drained, and the
server is deleted (-force: although volumes are on it).`,
				examples: `flotila nodes drain workers-3fa91c
flotila nodes remove workers-3fa91c`,
				flags: "force yes json", args: []string{""},
			},
			"maintenance": {
				line:  "drain a node for a window",
				usage: "[list] [-node NODE]\nadd NODE -duration 2h [-start TIME|+30m] [-reason R] [-deadline 10m] [-force]\nend ID\ncancel ID",
				about: `The node is drained for the window and takes work again after it (-force: even
when no other node can take its work). end ends an active window now, cancel
cancels a scheduled one.`,
				examples: `flotila nodes maintenance add node-1 -start +30m -duration 2h -reason "disk swap"
flotila nodes maintenance end nm-1a2b3c`,
				flags: "node= start= duration= reason= deadline= force json", args: []string{"list|add|end|cancel"},
			},
			"meta": {
				line:  "show, set or remove a node's meta keys",
				usage: "NODE [-json]\nNODE key=value|key-... [-yes]",
				about: "key=value sets a key, key- removes it.",
				examples: `flotila nodes meta node-1
flotila nodes meta node-1 disk=ssd zone-`,
				flags: "yes json", args: []string{""},
			},
		}},
	"tokens": {
		line: "API tokens: list, create, limit, revoke",
		usage: `[list] [-u USER]
create NAME [-expires 90d] [-projects P,Q] [-role R] [-scope deploy,logs] [-allow-ip CIDR,...]
allow ID [-allow-ip CIDR,...]
revoke ID [-u USER]
unused [-days 30]
usage [ID]
narrow ID [-scope S,...] [-projects P,...]`,
		about: `The list shows id, name, last used and expiry.
  create   a new token, printed once; -expires is required when the cluster
           sets a maximum lifetime, -scope limits it to that work
  allow    the addresses a token works from
  revoke   -u: a user's token (admin)
  unused   every user's tokens idle that long (admin)
  usage    which scopes and projects a token used
  narrow   limit a token to what it used, or to the given scopes and projects`,
		examples: `flotila tokens create ci -expires 90d -projects shop -scope deploy,logs
flotila tokens unused -days 60`,
		flags: "u= expires= projects= role=viewer|deployer|admin allow-ip= scope=read|deploy|env|logs|exec|addons|admin days= json", args: []string{"list|create|allow|revoke|unused|usage|narrow"},
	},
	"export": {
		line:     "write a project as a file (flotila.yaml)",
		usage:    "PROJECT [-o FILE] [-json]",
		examples: "flotila export shop -o flotila.yaml",
		flags:    "o=file json", args: []string{"project"},
	},
	"plan": {
		line:  "what apply would change",
		usage: "[-f flotila.yaml] [-prune] [-json]",
		about: `In the file, ${NAME} is replaced by the environment variable NAME (a missing one
is an error); write $${ for a literal ${.`,
		examples: "flotila plan -f flotila.yaml",
		flags:    "f=file prune json",
	},
	"apply": {
		line:  "make the project match the file",
		usage: "[-f flotila.yaml] [-prune] [-yes] [-json]",
		about: `Shows the plan and asks. In the file, ${NAME} is replaced by the environment
variable NAME (a missing one is an error); write $${ for a literal ${.`,
		examples: "flotila apply -f flotila.yaml -yes",
		flags:    "f=file prune yes json",
	},
	"import": {
		line:  "convert compose, Heroku, Render, Kubernetes files",
		usage: "SUBCOMMAND ...",
		about: `Writes a flotila.yaml for flotila plan and apply. Works offline; warnings go to
stderr.`,
		examples: "flotila import compose -f docker-compose.yml -project shop -o flotila.yaml",
		subs: map[string]*compSpec{
			"compose": {
				line:     "a docker compose file",
				usage:    "[docker-compose.yml] [-p PROJECT] [-e production] [-size-presets] [-o flotila.yaml]",
				about:    "Also reads its env_file and config and secret files next to it.",
				examples: "flotila import compose -f docker-compose.yml -project shop -o flotila.yaml",
				flags:    "f=file project=project p=project env=env e=env o=file size-presets",
			},
			"docker-run": {
				line:     "a docker run command",
				usage:    "[-p PROJECT] [-e production] [-o flotila.yaml] 'docker run ...'|-",
				about:    "- or nothing reads the command from stdin.",
				examples: "flotila import docker-run -project shop 'docker run -p 80:80 nginx:1.27'",
				flags:    "project=project p=project env=env e=env o=file",
			},
			"heroku": {
				line:     "a Procfile and app.json",
				usage:    "[DIR] [-p PROJECT] [-e ENV] [-repo URL] [-branch B] [-o flotila.yaml]",
				examples: "flotila import heroku . -project shop -o flotila.yaml",
				flags:    "project=project p=project env=env e=env repo= branch= o=file", args: []string{"dir"},
			},
			"render": {
				line:     "a Render Blueprint",
				usage:    "[render.yaml] [-p PROJECT] [-e ENV] [-repo URL] [-branch B] [-o flotila.yaml]",
				examples: "flotila import render render.yaml -project shop -o flotila.yaml",
				flags:    "f=file project=project p=project env=env e=env repo= branch= o=file", args: []string{"file"},
			},
			"kubernetes": {
				line:     "Kubernetes manifests",
				usage:    "[-f FILE|DIR|-]... [-p PROJECT] [-e ENV] [-o flotila.yaml]",
				about:    "Also the output of helm template; - is stdin.",
				examples: "flotila import kubernetes -f k8s/ -project shop -o flotila.yaml",
				flags:    "f=file project=project p=project env=env e=env o=file", args: []string{"file"},
			},
		}},
	"templates": {
		line:     "save an app as a template; template registries",
		usage:    "SUBCOMMAND ...",
		examples: "flotila templates save shop/production/web -name web-stack",
		subs: map[string]*compSpec{
			"index": {
				line:     "write a template registry's index.json",
				usage:    "[-dir .] [-key FILE]",
				about:    "With -key also index.json.sig, the signature.",
				examples: "flotila templates index -dir . -key flotila-templates.key",
				flags:    "dir=dir key=file",
			},
			"keygen": {
				line:     "a new signing key for a registry",
				usage:    "[-o FILE]",
				about:    "Writes the private key to FILE and prints the public key.",
				examples: "flotila templates keygen -o flotila-templates.key",
				flags:    "o=file",
			},
			"save": {
				line:     "save an app as a custom template",
				usage:    "[-a] APP [-name N] [-values] [-replace] [-o FILE] [-json]",
				about:    "-o writes the file instead of saving it on the server.",
				examples: "flotila templates save shop/production/web -name web-stack",
				flags:    "a=app name= values replace o=file json", args: []string{"app"},
			},
		}},
	"completion": {
		line:     "the shell completion script",
		usage:    "bash|zsh|fish",
		about:    "Completes commands, flags and the names of apps, databases and projects.",
		examples: "source <(flotila completion bash)",
		args:     []string{"bash|zsh|fish"},
	},
	"open": {
		line:  "open an app's page, or its site, in the browser",
		usage: "[APP|TERM] [-logs | -metrics | -deploys | -activity | -site] [-print]",
		about: `Without APP: the linked app, or the overview. -site opens the app's first domain,
-print only prints the address. A TERM is searched for (any name).`,
		examples: `flotila open shop/production/web -logs
flotila open -site`,
		flags: "a=app logs metrics deploys activity site print", args: []string{"app"},
	},
	"events": {
		line:     "the event log, newest first",
		usage:    "[-p PROJECT] [-type T,...] [-name ID] [-field PATH] [-n 50] [-before SEQ] [-diff] [-json]",
		about:    "-diff prints what each write changed (secrets only as changed).",
		examples: "flotila events -p shop -type audit -diff",
		flags:    "p=project type= name= field= n= before= diff json",
	},
	"activity": {
		line:     "an app's timeline: deploys, env, scaling, alerts",
		usage:    "[APP] [-kinds K,...] [-n 50] [-before CURSOR] [-json]",
		about:    "Deploys with what changed, builds, env keys, scaling, alerts and incidents.",
		examples: "flotila activity shop/production/web -kinds deploy,env",
		flags:    "a=app kinds=deploy|build|env|scale|restart|alert|incident|approval|cron|notes|other n= before= json", args: []string{"app"},
	},
	"comment": {
		line: "comments on a deploy, build, approval or incident",
		usage: `[-a APP] -deploy SEQ|-build ID [-edit N | -delete N] [-json] [TEXT|-]
-approval ID|-incident ID [-edit N | -delete N] [-json] [TEXT|-]`,
		about: `Prints the thread; with TEXT (Markdown, @user and @team mentions, - for stdin) it
adds a comment.`,
		examples: `flotila comment -a shop/production/web -deploy 12
flotila comment -a shop/production/web -deploy 12 "fixes the login"`,
		flags: "a=app deploy= build= approval= incident= edit= delete= json",
	},
	"errors": {
		line:  "an app's error groups from its logs",
		usage: "[APP] [-status open|resolved|ignored|all] [-json]\nshow ID [-a APP]\nresolve ID [-a APP]\nignore ID [-a APP]\nreopen ID [-a APP]",
		about: `The list has the count, the last 24 hours, new groups and regressions. show prints
a group's latest occurrence; the others change its status.`,
		examples: `flotila errors shop/production/web
flotila errors resolve 0123456789abcdef -a shop/production/web`,
		flags: "a=app status=open|resolved|ignored|all json", args: []string{"show|resolve|ignore|reopen"},
	},
	"share": {
		line: "a link to a frozen, masked log search, trace or diff",
		usage: `logs [-a APP | -p PROJECT [-e ENV]] [-service S] [-level L] [-q TEXT] [-trace ID] [-range 1h] [-limit 500] [options]
trace TRACE_ID -p PROJECT [-start TIME] [options]
deploy [-a APP] [-from N] [-to N] [options]
error GROUP [-a APP] [options]
list [-p PROJECT] [-json]
revoke ID`,
		about: `options: [-expires 24h] (1h to 7d) [-public] [-title T] [-json]
The link opens for signed-in members of the project, or for anyone with -public
where that is allowed.`,
		examples: `flotila share logs -a shop/production/web -level error -range 1h
flotila share deploy -a shop/production/web -expires 3h -title "slow checkout"`,
		flags: "a=app p=project e=env service= level=error|warn|info q= trace= range=15m|1h|6h|24h|7d limit= start= from= to= expires= public title= json", args: []string{"logs|trace|deploy|error|list|revoke"},
	},
	"image": {
		line:     "what an image's config says",
		usage:    "SUBCOMMAND ...",
		examples: "flotila image inspect ghcr.io/acme/web:1.5.0",
		subs: map[string]*compSpec{
			"inspect": {
				line:     "ports, volumes, user and health check of an image",
				usage:    "IMAGE [-p PROJECT] [-json]",
				about:    "Read by the cluster with its registry credentials.",
				examples: "flotila image inspect ghcr.io/acme/web:1.5.0",
				flags:    "p=project json",
			},
		}},
	"deploys": {
		line:     "the app's last deploys: when, who, what changed",
		usage:    "[-a APP] [-json]",
		examples: "flotila deploys -a shop/production/web",
		flags:    "a=app json",
	},
	"domains": {
		line:     "domains with their app and certificate",
		usage:    "[-p PROJECT] [-json]",
		about:    "The state of the certificate the edge serves is for admins.",
		examples: "flotila domains -p shop",
		flags:    "p=project json",
	},
	"rollouts": {
		line:  "changes over many apps in batches: state, pause, abort",
		usage: "[list]\nID\npause|resume|abort ID",
		about: "Started on the Rollouts page or by an image watch.",
		examples: `flotila rollouts
flotila rollouts pause 20270101-081921`,
		flags: "json", args: []string{"list|pause|resume|abort", ""},
	},
	"watches": {
		line:  "image watches: new tags of apps' images",
		usage: "[list]\ncheck NAME [-dry-run]\ndelete NAME [-yes]",
		about: "check looks for new tags now and does what the watch says: notify or roll out.",
		examples: `flotila watches
flotila watches check nightly -dry-run`,
		flags: "dry-run yes json", args: []string{"list|check|delete", ""},
	},
	"checks": {
		line:  "uptime checks and their state",
		usage: "[-p PROJECT] [-json]\nrun|pause|resume PROJECT/CHECK\ndelete PROJECT/CHECK [-yes]",
		about: "New checks: checks in flotila.yaml, or the Uptime page.",
		examples: `flotila checks -p shop
flotila checks pause shop/homepage`,
		flags: "p=project yes json", args: []string{"list|run|pause|resume|delete", ""},
	},
	"alerts": {
		line:  "firing alerts, rules and silences (admin)",
		usage: "[-json]\nrules\nsilence RULE|ALERT [-for 1h] [-reason TEXT]\nunsilence ID",
		about: "ALERT: what a firing alert is on, as the list shows it, or its key.",
		examples: `flotila alerts
flotila alerts silence memory_high -for 2h -reason "load test"`,
		flags: "for= reason= json", args: []string{"rules|silence|unsilence", ""},
	},
	"incidents": {
		line:  "open on-call incidents; acknowledge or resolve one",
		usage: "[-p PROJECT] [-json]\nack ID\nresolve ID",
		examples: `flotila incidents -p shop
flotila incidents ack 5f0e2a91`,
		flags: "p=project json", args: []string{"ack|resolve", ""},
	},
	"costs": {
		line:     "CPU, memory and monthly cost per app and add-on",
		usage:    "[-p PROJECT] [-json]",
		about:    "Reserved and used.",
		examples: "flotila costs -p shop",
		flags:    "p=project json",
	},
	"metrics": {
		line:     "an app's CPU, memory, requests, errors, latency",
		usage:    "[-a APP] [-range 1h|6h|24h|7d|15d] [-json]",
		about:    "Now, average, maximum and a sparkline.",
		examples: "flotila metrics -a shop/production/web -range 24h",
		flags:    "a=app range=1h|6h|24h|7d|15d json",
	},
	"security": {
		line:  "an app's security checklist, or a project's scores",
		usage: "[APP] [-fix] [-json]\n-p PROJECT [-e ENV] [-json]",
		about: `Non-root, read-only, capabilities, secrets in files, headers and image. -fix
applies the safe fixes as one change. -p lists the apps, lowest score first.`,
		examples: `flotila security shop/production/web
flotila security -p shop -e production`,
		flags: "a=app p=project e=env fix json", args: []string{"app"},
	},
	"top": {
		line:  "live CPU, memory and restarts of services",
		usage: "[-p PROJECT] [-e ENV] [-sort cpu|mem|restarts|name] [-n 2s] [-once] [-json]",
		about: `Services and databases with their instances against what they reserve, redrawn
every -n.`,
		examples: `flotila top -p shop -e production
flotila top -once -sort mem`,
		flags: "p=project e=env sort=cpu|mem|restarts|name n= once json",
	},
	"ui": {
		line:     "the terminal UI: apps live, logs, shell, deploy by key",
		usage:    "[-p PROJECT] [-e ENV]",
		about:    "Projects, apps and add-ons live; logs, shell, deploy and rollback by key (? lists\nthe keys).",
		examples: "flotila ui -p shop -e production",
		flags:    "p=project e=env",
	},
	"trash": {
		line:  "deleted apps and add-ons: restore or purge",
		usage: "[list] PROJECT|-p PROJECT [-json]\nrestore PROJECT/ENV/NAME\npurge PROJECT/ENV/NAME [-data]",
		about: `Kept for the project's trash_days. restore checks domains and edge ports again;
purge removes one for good now (-data: its volumes too).`,
		examples: `flotila trash shop
flotila trash restore shop/production/web`,
		flags: "p=project json data", args: []string{"list|restore|purge", "project"},
	},
	"projects": {
		line:  "list, create, edit, archive, delete projects",
		usage: "[list] [-archived | -active] [-json]\narchive PROJECT [-reason R] [-keep-backups] [-yes]\nunarchive PROJECT\nstatus PROJECT",
		about: `Without a subcommand: the projects you can see, archived ones marked.
  archive     pause every app and stop the databases after a final backup
              (volumes and backups stay); the project is read-only then
  unarchive   the databases first, then the apps the archive paused
  status      the archive and each database's state`,
		examples: `flotila projects
flotila projects archive shop -reason "season over"`,
		flags: "archived active reason= keep-backups yes json", args: []string{"list|archive|unarchive|status", "project"}, subs: map[string]*compSpec{
			"create": {
				line:     "a new project",
				usage:    "PROJECT [-e ENV,ENV] [-description TEXT]\nPROJECT -f FILE",
				about:    "FILE is YAML as projects edit shows it.",
				examples: "flotila projects create shop -e production,staging",
				flags:    "e= description= f=file json",
			},
			"edit": {
				line:     "its settings as YAML in your editor",
				usage:    "PROJECT [-yes] [-json]",
				about:    "Like flotila apps edit.",
				examples: "flotila projects edit shop",
				flags:    "yes json", args: []string{"project"},
			},
			"delete": {
				line:     "delete an empty project",
				usage:    "PROJECT [-yes] [-json]",
				about:    "Asks for the name.",
				examples: "flotila projects delete shop",
				flags:    "yes json", args: []string{"project"},
			},
		}},
	"pipeline": {
		line:     "a release pipeline's apps per stage",
		usage:    "status [-p PROJECT] [-json]",
		about:    "Soaking, held and why, or waiting for an approval.",
		examples: "flotila pipeline status -p shop",
		flags:    "p=project json", args: []string{"status", "project"},
	},
	"announcements": {
		line:     "the announcements shown to you now",
		usage:    "[-all] [-json]",
		about:    "Commands print new ones on stderr, checked hourly.",
		examples: "flotila announcements -all",
		flags:    "all json",
	},
	"api": {
		line:  "call any route of the API",
		usage: "[METHOD] /api/PATH [-d JSON|@FILE|-] [-H \"Name: value\"]... [-i]\n-list [TEXT]",
		about: `Uses the CLI's server and token. GET, or POST with -d. -list prints the API's
routes.`,
		examples: `flotila api /api/apps
flotila api PATCH /api/apps/shop--staging--web -d '{"image":"ghcr.io/acme/web:1.5.0"}'
flotila api -list backups`,
		flags: "d= H= i list", args: []string{"GET|POST|PUT|PATCH|DELETE"},
	},
	"upgrade":     upgradeCommand,
	"self-update": upgradeCommand,
	"lockdown": {
		line:  "stop changes while you investigate (admin)",
		usage: "on -reason R [-scope cluster|PROJECT] [-allow USER/ID|ci:PROJECT/RULE]... [-revoke-sessions] [-revoke-tokens]\noff\nstatus [-json]",
		examples: `flotila lockdown on -reason "leaked token" -revoke-tokens
flotila lockdown off`,
		flags: "reason= scope= allow= revoke-sessions revoke-tokens json", args: []string{"on|off|status"},
	},
	"seal": {
		line:  "encrypt env values for flotila.yaml",
		usage: "[-p PROJECT] [-key PUBKEY] KEY=VALUE... | KEY=-\n-print-key",
		about: `With the cluster's public key (sealed:v1:...); only the server opens them, on plan
and apply. KEY=- reads the value from stdin, -p binds them to a project. -key
seals offline with the key -print-key printed.`,
		examples: `flotila seal -p shop DB_PASSWORD=-
flotila seal -print-key`,
		flags: "p=project key= print-key json",
	},
	"snapshot": {
		line:  "keys and encryption of the Raft snapshots",
		usage: "SUBCOMMAND ...",
		about: "The files are in the age format (age -d -i key.txt decrypts them too).",
		examples: `flotila snapshot keygen -o snapshot.key
flotila snapshot decrypt -i snapshot.key -o raft.snap raft.snap.age`,
		subs: map[string]*compSpec{
			"keygen": {
				line:     "a new key (age identity)",
				usage:    "[-o FILE]",
				examples: "flotila snapshot keygen -o snapshot.key",
				flags:    "o=file",
			},
			"encrypt": {
				line:     "encrypt a file or stdin to a public key",
				usage:    "-r RECIPIENT [-o OUT] [IN]",
				examples: "flotila snapshot encrypt -r age1... -o raft.snap.age raft.snap",
				flags:    "r= o=file", args: []string{"file"},
			},
			"decrypt": {
				line:     "decrypt a file or stdin",
				usage:    "-i IDENTITY [-o OUT] [IN]",
				examples: "flotila snapshot decrypt -i snapshot.key -o raft.snap raft.snap.age",
				flags:    "i=file o=file", args: []string{"file"},
			},
			"check": {
				line:     "whether a file is encrypted or plain",
				usage:    "[IN]",
				examples: "flotila snapshot check raft.snap",
				args:     []string{"file"},
			},
			"copy-binary": {
				line:  "copy this binary to a path",
				usage: "PATH",
				args:  []string{"file"},
			},
		}},
}
