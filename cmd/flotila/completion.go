package main

// Shell completion: flotila completion bash|zsh|fish prints a script that
// asks flotila __complete WORDS... for the candidates of the last word.
// Commands, subcommands and flags come from the completions table below
// (completion_test.go checks it against the flag definitions in the source,
// so a new command or flag without an entry fails the tests); app,
// database and project IDs come from the API, cached for a minute.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// compSpec describes one command (or subcommand) for completion.
type compSpec struct {
	// flags: space-separated names; "name=" takes a value, "name=KIND" a
	// value completed as KIND (see compValues).
	flags string
	// args: the KIND of each positional argument in order; a KIND ending
	// in "..." repeats.
	args []string
	// subs: subcommands with flag sets of their own (db dump, env diff).
	// Subcommands that share the parent's flags are a choice in args[0].
	subs map[string]*compSpec
}

// completions: every CLI command (the server itself takes no command).
var completions = map[string]*compSpec{
	"login":    {flags: "token no-browser", args: []string{""}},
	"link":     {flags: "p=project e=env n= dir=dir", args: []string{"app"}},
	"unlink":   {},
	"logout":   {},
	"whoami":   {flags: "json"},
	"ci-token": {},
	"help":     {},
	"doctor":   {flags: "a=app json q refresh"},
	"version":  {flags: "check json"},
	"apps": {flags: "p=project json", args: []string{"list"}, subs: map[string]*compSpec{
		"create":          {flags: "image= port= domain=auto size= f=file json"},
		"edit":            {flags: "yes json", args: []string{"app"}},
		"delete":          {flags: "yes json", args: []string{"app"}},
		"clone":           {flags: "a=app domain= values no-values suspend-cron json", args: []string{"app", ""}},
		"pause":           {flags: "a=app suspend-cron json", args: []string{"app"}},
		"resume":          {flags: "a=app json", args: []string{"app"}},
		"scale":           {flags: "a=app s= size= count= list json", args: []string{"app"}},
		"bulk":            {flags: "action=redeploy|restart|pause|resume|scale|env-set|env-unset env= count= set= unset= suspend-cron json", args: []string{"app..."}},
		"template-update": {flags: "a=app apply change= all backup json override-freeze", args: []string{"app"}},
		"deploy-key":      {flags: "a=app rotate pin json", args: []string{"app"}},
	}},
	"status": {flags: "a=app s= json"},
	"logs": {flags: "a=app s= f n= run= task= json", subs: map[string]*compSpec{
		"search": {flags: "saved= save= shared list scope=apps|platform|all p=project e=env app= s= level=error|warn|info q= trace= range=15m|1h|6h|24h|7d n= json"},
	}},
	"exec":  {flags: "a=app s= i= task= reason= minutes= no-wait"},
	"proxy": {flags: "p= bind= i= pool member= management grpc native reason= minutes= no-wait", args: []string{"target"}},
	"dev":   {flags: "a=app role=readonly|readwrite ttl= env-file=file reason= minutes= no-wait", args: []string{""}},
	"cp":    {flags: "max= q task= reason= minutes= no-wait", args: []string{"file", "file"}},
	"env": {flags: "a=app s= g= dry-run format= schedule p=project json", args: []string{"set|unset|list|history|rollback|rotate"}, subs: map[string]*compSpec{
		"diff":   {flags: "p=project json", args: []string{"env", "env"}},
		"import": {flags: "a=app s= g= replace dry-run json", args: []string{"file"}},
		"matrix": {flags: "p=project json", args: []string{"app"}, subs: map[string]*compSpec{
			"copy": {flags: "p=project from=env to= dry-run json", args: []string{"app", ""}},
		}},
		"stale":    {flags: "p=project a=app all json", args: []string{"project"}},
		"create":   {flags: "from=env ttl= data=previews json", args: []string{"project"}},
		"extend":   {flags: "ttl= json", args: []string{"project", "env"}},
		"keep":     {flags: "json", args: []string{"project", "env"}},
		"delete":   {flags: "purge yes json", args: []string{"project", "env"}},
		"schedule": {flags: "pause= resume= tz= exclude= suspend-cron now=pause|resume delete json", args: []string{"project", "env"}},
	}},
	"deploy":   {flags: "a=app image= ref= dir=dir wait no-cache at= note= scheduled cancel= watch debounce= once-healthy json"},
	"promote":  {flags: "p=project resources env=keys|values no-image dry-run json", args: []string{"env", "env", "app..."}},
	"rollback": {flags: "a=app json"},
	"builds": {flags: "a=app n= json", args: []string{""}, subs: map[string]*compSpec{
		"findings": {flags: "a=app all json", args: []string{""}},
	}},
	"undo":        {flags: "a=app dry-run json"},
	"release":     {flags: "a=app json", args: []string{"retry"}},
	"run":         {flags: "a=app i timeout= d json"},
	"canary":      {flags: "a=app s= json", args: []string{"promote|abort|weight"}},
	"maintenance": {flags: "a=app s= m= allow= json", args: []string{"on|off"}},
	"approvals":   {flags: "all m= force json", args: []string{"approve|reject"}},
	"access": {flags: "all p=project role=deployer|admin for= reason= break-glass m= json", args: []string{"request|review|approve|reject|revoke|cancel"}, subs: map[string]*compSpec{
		"review": {flags: "p=project csv flag=admin|unused_90d|never_expires|no_2fa|broad|disabled|sso_managed|expired attest m= json"},
	}},
	"addon": {subs: map[string]*compSpec{
		"list":    {flags: "p=project json"},
		"create":  {flags: "kind=dbkind version= size= link=app f=file json"},
		"edit":    {flags: "yes json", args: []string{"addon"}},
		"delete":  {flags: "yes json", args: []string{"addon"}},
		"upgrade": {flags: "name= switch nowait json", args: []string{"addon"}},
		"dump":    {flags: "o=file backup=latest masked unmasked json", args: []string{"addon"}},
		"connect": {flags: "rw ttl= m= print keep", args: []string{"addon"}},
		"schema":  {flags: "schema= q= limit= json", args: []string{"addon"}},
		"query":   {flags: "write explain=plan|analyze json csv saved= p= list reason= minutes= no-wait", args: []string{"addon"}},
		"backup":  {flags: "pin note= json", args: []string{"addon"}},
		"pin":     {flags: "note= copy json", args: []string{"addon"}},
		"unpin":   {flags: "note= copy json", args: []string{"addon"}},
		"users":   {flags: "role=readonly|readwrite|owner schema= rotate-with-db json", args: []string{"list|create|rotate|delete", "addon"}},
		"restore": {flags: "table= list original replace from= copy nowait json", args: []string{"addon"}},
		"refresh": {flags: "status nowait json", args: []string{"addon"}},
		"import":  {flags: "skip-backup nowait status cancel json", args: []string{"addon"}},
	}},
	"init":    {flags: "dir=dir p=project e=env n= domain= port= db=dbkind upload o=file no-create y"},
	"gitops":  {flags: "apply runs= json", args: []string{"project", "sync"}},
	"hooks":   {flags: "a=app tags= secret json", args: []string{"create|delete"}},
	"cron":    {flags: "a=app n= status=running|succeeded|failed|lost json log", args: []string{"runs|run", ""}},
	"invites": {flags: "email= expires= projects= bind= teams= 2fa json", args: []string{"list|create|revoke"}},
	"nodes": {subs: map[string]*compSpec{
		"maintenance": {flags: "node= start= duration= reason= deadline= force json", args: []string{"list|add|end|cancel"}},
		"meta":        {flags: "yes json", args: []string{""}},
	}},
	"tokens": {flags: "u= expires= projects= role=viewer|deployer|admin allow-ip= scope=read|deploy|env|logs|exec|db|admin days= json", args: []string{"list|create|allow|revoke|unused|usage|narrow"}},
	"export": {flags: "o=file json", args: []string{"project"}},
	"plan":   {flags: "f=file prune json"},
	"apply":  {flags: "f=file prune yes json"},
	"import": {subs: map[string]*compSpec{
		"compose":    {flags: "f=file project=project env=env o=file size-presets"},
		"docker-run": {flags: "project=project env=env o=file"},
		"heroku":     {flags: "project=project env=env repo= branch= o=file", args: []string{"dir"}},
		"render":     {flags: "f=file project=project env=env repo= branch= o=file", args: []string{"file"}},
		"kubernetes": {flags: "f=file project=project env=env o=file", args: []string{"file"}},
	}},
	"templates": {subs: map[string]*compSpec{
		"index":  {flags: "dir=dir key=file"},
		"keygen": {flags: "o=file"},
		"save":   {flags: "a=app name= values replace o=file json", args: []string{"app"}},
	}},
	"completion": {args: []string{"bash|zsh|fish"}},
	"open":       {flags: "a=app logs metrics deploys activity site print", args: []string{"app"}},
	"events":     {flags: "p=project type= name= field= n= before= diff json"},
	"activity":   {flags: "a=app kinds=deploy|build|env|scale|restart|alert|incident|approval|cron|notes|other n= before= json", args: []string{"app"}},
	"comment":    {flags: "a=app deploy= build= approval= incident= edit= delete= json"},
	"errors":     {flags: "a=app status=open|resolved|ignored|all json", args: []string{"show|resolve|ignore|reopen"}},
	"share":      {flags: "a=app p=project e=env service= level=error|warn|info q= trace= range=15m|1h|6h|24h|7d limit= start= from= to= expires= public title= json", args: []string{"logs|trace|deploy|error|list|revoke"}},
	"image": {subs: map[string]*compSpec{
		"inspect": {flags: "p=project json"},
	}},
	"deploys":   {flags: "a=app json"},
	"domains":   {flags: "p=project json"},
	"alerts":    {flags: "json"},
	"incidents": {flags: "p=project json", args: []string{"ack|resolve", ""}},
	"costs":     {flags: "p=project json"},
	"metrics":   {flags: "a=app range=1h|6h|24h|7d|15d json"},
	"security":  {flags: "a=app p=project e=env fix json", args: []string{"app"}},
	"top":       {flags: "p=project e=env sort=cpu|mem|restarts|name n= once json"},
	"ui":        {flags: "p=project e=env"},
	"trash":     {flags: "json data", args: []string{"list|restore|purge", "project"}},
	"projects": {flags: "archived active reason= keep-backups yes json", args: []string{"list|archive|unarchive|status", "project"}, subs: map[string]*compSpec{
		"create": {flags: "e= description= f=file json"},
		"edit":   {flags: "yes json", args: []string{"project"}},
		"delete": {flags: "yes json", args: []string{"project"}},
	}},
	"pipeline":      {flags: "p=project json", args: []string{"status", "project"}},
	"announcements": {flags: "all json"},
	"api":           {flags: "d= H= i list", args: []string{"GET|POST|PUT|PATCH|DELETE"}},
	"upgrade":       {flags: "check version= latest force base-url="},
	"self-update":   {flags: "check version= latest force base-url="},
	"lockdown":      {flags: "reason= scope= allow= revoke-sessions revoke-tokens json", args: []string{"on|off|status"}},
	"seal":          {flags: "p=project key= print-key json"},
	"snapshot": {subs: map[string]*compSpec{
		"keygen":      {flags: "o=file"},
		"encrypt":     {flags: "r= o=file", args: []string{"file"}},
		"decrypt":     {flags: "i=file o=file", args: []string{"file"}},
		"check":       {args: []string{"file"}},
		"copy-binary": {args: []string{"file"}},
	}},
}

type compFlag struct {
	value bool   // takes a value
	kind  string // how to complete the value
}

func (c *compSpec) flagMap() map[string]compFlag {
	m := map[string]compFlag{}
	for _, f := range strings.Fields(c.flags) {
		name, kind, value := strings.Cut(f, "=")
		m[name] = compFlag{value: value, kind: kind}
	}
	return m
}

// complete returns the candidates for the last of words (the words after
// "flotila"; the last one is the word being typed, maybe empty). fetch
// lists app, db, project and env names; it is called only when needed.
// ":files" and ":dirs" ask the shell for its own path completion.
func complete(words []string, fetch func(kind string) []string) []string {
	if len(words) == 0 {
		words = []string{""}
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	if len(prev) == 0 {
		var names []string
		for n := range completions {
			names = append(names, n)
		}
		return prefixed(names, cur)
	}
	spec := completions[prev[0]]
	if spec == nil {
		return nil
	}
	flags := spec.flagMap()
	pos := 0
	for i := 1; i < len(prev); i++ {
		w := prev[i]
		if w == "--" {
			return nil // the rest is a command (flotila run -- …)
		}
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			name := strings.TrimLeft(w, "-")
			if strings.Contains(name, "=") {
				continue
			}
			if f, ok := flags[name]; ok && f.value {
				if i == len(prev)-1 {
					return compValues(f.kind, cur, fetch)
				}
				i++
			}
			continue
		}
		if pos == 0 && spec.subs[w] != nil {
			spec = spec.subs[w]
			flags = spec.flagMap()
			continue
		}
		pos++
	}
	if strings.HasPrefix(cur, "-") {
		if strings.Contains(cur, "=") {
			return nil
		}
		var names []string
		for n := range flags {
			names = append(names, "-"+n)
		}
		return prefixed(names, cur)
	}
	var out []string
	if pos == 0 {
		for n := range spec.subs {
			out = append(out, n)
		}
		out = prefixed(out, cur)
	}
	kind := ""
	if pos < len(spec.args) {
		kind = spec.args[pos]
	} else if n := len(spec.args); n > 0 && strings.HasSuffix(spec.args[n-1], "...") {
		kind = spec.args[n-1]
	}
	vals := compValues(strings.TrimSuffix(kind, "..."), cur, fetch)
	if len(vals) == 1 && strings.HasPrefix(vals[0], ":") {
		if len(out) > 0 {
			return out // subcommands win over path completion
		}
		return vals
	}
	return prefixed(append(out, vals...), "")
}

// compValues: the candidates for a value of kind (a|b|c lists choices).
func compValues(kind, cur string, fetch func(string) []string) []string {
	switch kind {
	case "":
		return nil
	case "file":
		return []string{":files"}
	case "dir":
		return []string{":dirs"}
	case "dbkind":
		var ks []string
		for k := range app.Kinds {
			ks = append(ks, k)
		}
		return prefixed(append(ks, "none"), cur)
	case "app", "addon", "project", "env":
		return prefixed(fetch(kind), cur)
	case "target":
		return prefixed(append(fetch("app"), fetch("addon")...), cur)
	}
	return prefixed(strings.Split(kind, "|"), cur)
}

// prefixed: the names starting with p, sorted and without duplicates.
func prefixed(names []string, p string) []string {
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, p) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// cmdComplete: flotila __complete WORDS... prints one candidate a line.
// It never prints an error: a shell would show it as a candidate.
func cmdComplete(args []string) error {
	defer func() { recover() }()
	for _, c := range complete(args, newCompFetcher().fetch) {
		fmt.Println(c)
	}
	return nil
}

// compFetcher lists names from the API with the logged-in server, each
// answer cached for compCacheTTL in the user's cache directory.
type compFetcher struct {
	c   *client
	dir string // cache directory; empty: no cache
	key string // per server and token
	mem map[string][]string
}

const compCacheTTL = time.Minute

func newCompFetcher() *compFetcher {
	f := &compFetcher{mem: map[string][]string{}}
	cfg := loadConfig()
	base, token := os.Getenv("FLOTILA_URL"), os.Getenv("FLOTILA_TOKEN")
	if base == "" {
		base, token = cfg.URL, cfg.Token
		if t := os.Getenv("FLOTILA_TOKEN"); t != "" {
			token = t
		}
	}
	if base == "" {
		return f // not logged in: no names (and no OIDC exchange here)
	}
	f.c = newClientFrom(base, token)
	f.c.http.Timeout = 5 * time.Second
	sum := sha256.Sum256([]byte(base + "\n" + token))
	f.key = hex.EncodeToString(sum[:8])
	if d, err := os.UserCacheDir(); err == nil {
		f.dir = filepath.Join(d, "flotila")
	}
	return f
}

func (f *compFetcher) fetch(kind string) []string {
	if f.c == nil {
		return nil
	}
	res := map[string]string{"app": "apps", "addon": "addons", "project": "projects", "env": "projects"}[kind]
	if res == "" {
		return nil
	}
	b, ok := f.cached(res)
	if !ok {
		var err error
		if b, _, err = f.c.do("GET", "/api/"+res, nil); err != nil {
			return nil
		}
		f.store(res, b)
	}
	return compNames(kind, b)
}

func (f *compFetcher) cachePath(res string) string {
	return filepath.Join(f.dir, "complete-"+f.key+"-"+res+".json")
}

func (f *compFetcher) cached(res string) ([]byte, bool) {
	if f.dir == "" {
		return nil, false
	}
	p := f.cachePath(res)
	st, err := os.Stat(p)
	if err != nil || time.Since(st.ModTime()) > compCacheTTL {
		return nil, false
	}
	b, err := os.ReadFile(p)
	return b, err == nil
}

func (f *compFetcher) store(res string, b []byte) {
	if f.dir == "" || !json.Valid(b) {
		return
	}
	if os.MkdirAll(f.dir, 0o700) != nil {
		return
	}
	tmp := f.cachePath(res) + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, f.cachePath(res))
	}
}

// compNames turns a list answer of the API into names: apps and
// databases as project/environment/name, projects by name, environments
// of every project.
func compNames(kind string, b []byte) []string {
	var items []struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Project      string   `json:"project"`
		Environment  string   `json:"environment"`
		Environments []string `json:"environments"`
	}
	if json.Unmarshal(b, &items) != nil {
		return nil
	}
	var out []string
	for _, it := range items {
		switch {
		case kind == "env":
			out = append(out, it.Environments...)
		case kind == "project":
			out = append(out, it.Name)
		case it.Project != "" && it.Environment != "":
			out = append(out, it.Project+"/"+it.Environment+"/"+it.Name)
		case it.ID != "":
			out = append(out, it.ID)
		}
	}
	return out
}

// cmdCompletion: flotila completion bash|zsh|fish prints the script.
func cmdCompletion(args []string) error {
	if len(args) != 1 {
		return usagef("completion: want bash, zsh or fish")
	}
	s, ok := completionScripts[args[0]]
	if !ok {
		return usagef("completion: no script for %q (bash, zsh or fish)", args[0])
	}
	fmt.Print(s)
	return nil
}

var completionScripts = map[string]string{
	"bash": `# flotila completion for bash: source <(flotila completion bash)
_flotila() {
  local cur="${COMP_WORDS[COMP_CWORD]}" out
  out=$("${COMP_WORDS[0]}" __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null)
  case "$out" in
    :files) compopt -o filenames 2>/dev/null; COMPREPLY=($(compgen -f -- "$cur")) ;;
    :dirs) compopt -o filenames 2>/dev/null; COMPREPLY=($(compgen -d -- "$cur")) ;;
    *) local IFS=$'\n'; COMPREPLY=($(compgen -W "$out" -- "$cur")) ;;
  esac
}
complete -F _flotila flotila
`,
	"zsh": `#compdef flotila
# flotila completion for zsh: source <(flotila completion zsh) after compinit,
# or save it as _flotila in a directory of $fpath.
_flotila() {
  local out
  local -a cands
  out=$("${words[1]}" __complete "${(@)words[2,CURRENT]}" 2>/dev/null)
  case "$out" in
    :files) _files ;;
    :dirs) _files -/ ;;
    *) cands=(${(f)out}); compadd -- "${cands[@]}" ;;
  esac
}
if [ "$funcstack[1]" = "_flotila" ]; then
  _flotila "$@"
else
  compdef _flotila flotila
fi
`,
	"fish": `# flotila completion for fish: flotila completion fish | source
function __flotila_complete
    set -l cur (commandline -ct)
    set -l words (commandline -opc) "$cur"
    set -l out ($words[1] __complete $words[2..-1] 2>/dev/null)
    switch "$out"
        case ':files'
            __fish_complete_path "$cur"
        case ':dirs'
            __fish_complete_directories "$cur"
        case '*'
            printf '%s\n' $out
    end
end
complete -c flotila -f -a '(__flotila_complete)'
`,
}
