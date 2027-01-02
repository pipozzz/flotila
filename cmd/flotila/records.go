package main

// Creating, editing and deleting one app, add-on or project (#904):
// flotila apps|addon|projects create|edit|delete. The record is the
// project's export entry (values never included); a save is the plan and
// apply of a file that names only this record, never with prune, so it
// goes through the same validation, roles, approvals, freezes and policies
// as flotila apply.

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
	"golang.org/x/term"
)

// record is one app, add-on or project on the server.
type record struct {
	c                  *client
	kind               string // app | addon | project, as in a plan's changes
	project, env, name string
	id                 string
	// base is the entry the edited file started from (null env values).
	base map[string]any
}

// recordCmds: the command of each kind.
var recordCmds = map[string]string{"app": "apps", "addon": "addon", "project": "projects"}

// recordCmd runs create, edit or delete; false: not one of them.
func recordCmd(kind string, args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "create":
		return true, map[string]func([]string) error{"app": appsCreate, "addon": addonCreate, "project": projectsCreate}[kind](args[1:])
	case "edit":
		return true, recordEdit(kind, args[1:])
	case "delete":
		return true, recordDelete(kind, args[1:])
	}
	return false, nil
}

func newRecord(c *client, kind, target string) (*record, error) {
	r := &record{c: c, kind: kind, project: target, id: target}
	if kind == "project" {
		if target == "" || strings.Contains(target, "/") {
			return nil, usagef("%q: give a project's name", target)
		}
		return r, nil
	}
	p, id, err := trashID(target)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(id, app.Sep)
	r.project, r.env, r.name, r.id = p, parts[1], parts[2], id
	return r, nil
}

func (r *record) label() string { return strings.ReplaceAll(r.id, app.Sep, "/") }

func (r *record) noun() string {
	if r.kind == "addon" {
		return "add-on"
	}
	return r.kind
}

func (r *record) apiPath() string {
	return "/api/" + map[string]string{"app": "apps", "addon": "addons", "project": "projects"}[r.kind] + "/" + url.PathEscape(r.id)
}

// section is the record's map in an environment of the file.
func (r *record) section() string {
	if r.kind == "addon" {
		return "addons"
	}
	return "apps"
}

// retryErr: the server refused the file; correcting it may help, so edit
// opens it again.
type retryErr struct{ msg string }

func (e retryErr) Error() string { return e.msg }

// conflictErr: someone else changed the record while the file was open.
type conflictErr struct{ diff []string }

func (e conflictErr) Error() string {
	return "it was changed on the server while you edited; your file does not have:\n  " + strings.Join(e.diff, "\n  ") +
		"\nput these changes in, or save as it is to undo them"
}

// asRetry marks an error whose status says the request itself was refused.
func asRetry(err error, code int) error {
	switch code {
	case http.StatusBadRequest, http.StatusConflict, http.StatusPreconditionFailed, http.StatusUnprocessableEntity:
		return retryErr{err.Error()}
	}
	return err
}

// fetch reads the project's export and the record's entry in it. doc is
// nil when the project does not exist, entry when the record does not.
func (r *record) fetch() (doc, entry map[string]any, err error) {
	b, code, err := r.c.do("GET", "/api/projects/"+url.PathEscape(r.project)+"/export?format=json", nil)
	if code == http.StatusNotFound {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, nil, err
	}
	if r.kind == "project" {
		entry = settingsOf(doc)
		envs := map[string]any{}
		for e := range subMap(doc, "environments") {
			envs[e] = map[string]any{}
		}
		entry["environments"] = envs
		delete(entry, "project")
		return doc, entry, nil
	}
	entry, _ = subMap(doc, "environments", r.env, r.section())[r.name].(map[string]any)
	return doc, entry, nil
}

// settingsOf is the project's own settings of an exported file: without
// them in the file, a plan would clear the description and previews.
func settingsOf(doc map[string]any) map[string]any {
	m := maps.Clone(doc)
	delete(m, "environments")
	delete(m, "env_groups")
	delete(m, "dashboards")
	delete(m, "checks")
	delete(m, "alerts")
	delete(m, "status_pages")
	delete(m, "webhooks")
	return m
}

func subMap(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		m, _ = m[k].(map[string]any)
	}
	return m
}

// wrap is a project file that names only the record.
func (r *record) wrap(doc, entry map[string]any) map[string]any {
	if r.kind == "project" {
		out := maps.Clone(entry)
		out["project"] = r.project
		return out
	}
	out := settingsOf(doc)
	out["environments"] = map[string]any{r.env: map[string]any{r.section(): map[string]any{r.name: entry}}}
	return out
}

// clearedValues: what stands for a field taken out of the file where the
// server reads a missing one as "keep".
var clearedValues = map[string]map[string]any{
	"app":   {"notes": ""},
	"addon": {"notes": "", "extensions": []any{}, "pg_extensions": []any{}},
	"project": {"protected": []any{}, "freezes": []any{}, "policies": []any{}, "budget": map[string]any{}, "terminal": map[string]any{},
		"quota": map[string]any{}, "logs": map[string]any{"mask_secrets": true}, "backups": map[string]any{}, "secrets": map[string]any{},
		"trash_days": app.DefaultTrashDays, "idle_days": app.DefaultIdleDays, "builds": map[string]any{}},
}

// clearRemoved returns entry with the fields of base it lacks set to
// their cleared value.
func (r *record) clearRemoved(entry map[string]any) map[string]any {
	out := maps.Clone(entry)
	for k, v := range clearedValues[r.kind] {
		_, had := r.base[k]
		if _, has := out[k]; had && !has {
			out[k] = v
		}
	}
	// logs.mask_secrets is kept on its own when missing (true: the default).
	if _, had := subMap(r.base, "logs")["mask_secrets"]; had && r.kind == "project" {
		if l, ok := out["logs"].(map[string]any); ok {
			l = maps.Clone(l)
			if _, has := l["mask_secrets"]; !has {
				l["mask_secrets"] = true
			}
			out["logs"] = l
		}
	}
	return out
}

// plan asks what applying doc would change and refuses anything but this
// record (and the ids in also).
func (r *record) plan(doc map[string]any, also ...string) (raw []byte, pl cliPlan, err error) {
	if raw, err = json.Marshal(doc); err != nil {
		return nil, pl, err
	}
	b, code, err := r.c.do("POST", "/api/plan", raw)
	if err != nil {
		return nil, pl, asRetry(err, code)
	}
	if err := json.Unmarshal(b, &pl); err != nil {
		return nil, pl, err
	}
	for _, ch := range pl.Changes {
		if ch.Action == "delete" && ch.Kind != "notes" || ch.ID != r.id && !slices.Contains(also, ch.ID) || (ch.Kind == "project") != (r.kind == "project") {
			return nil, pl, retryErr{fmt.Sprintf("this would also %s %s %s; only %s is changed here (if someone else just changed the project, try again)", ch.Action, ch.Kind, ch.ID, r.label())}
		}
	}
	// The rest of the project is left out on purpose.
	pl.Notes = slices.DeleteFunc(pl.Notes, func(n string) bool { return strings.Contains(n, "is not in the file") })
	return raw, pl, nil
}

// apply applies exactly the plan pl. done: something was changed.
func (r *record) apply(raw []byte, pl cliPlan) (done bool, err error) {
	b, code, err := r.c.doHeader("POST", "/api/apply?plan="+url.QueryEscape(pl.ID), raw, map[string]string{"If-Match": pl.ETag})
	if err != nil && code != http.StatusUnprocessableEntity {
		return false, asRetry(err, code)
	}
	var res cliPlan
	if jerr := json.Unmarshal(b, &res); jerr != nil {
		return false, jerr
	}
	var failed []string
	held := false
	for _, ch := range res.Changes {
		what := ch.Kind + " " + strings.ReplaceAll(ch.ID, app.Sep, "/")
		switch {
		case ch.Error != "":
			failed = append(failed, what+": "+ch.Error)
		case ch.Approval != "":
			held = true
			sayf("%s waits for approval %s (flotila approvals)\n", what, ch.Approval)
		case ch.Done:
			done = true
			sayf("%s: %sd\n", what, ch.Action)
		}
	}
	switch {
	case len(failed) > 0:
		return done, retryErr{strings.Join(failed, "\n")}
	case err != nil:
		return done, retryErr{err.Error()}
	}
	if jsonOut {
		if err := printBody(b); err != nil {
			return done, err
		}
	}
	if held {
		return done, exitCode(exitApproval)
	}
	return done, nil
}

// ---- edit

// stdinTTY: whether someone is there to correct a refused file (a
// variable for the tests).
var stdinTTY = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// recordEdit: flotila apps|addon|projects edit [TARGET] [-yes].
func recordEdit(kind string, args []string) error {
	cmd := recordCmds[kind] + " edit"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	yes := fs.Bool("yes", false, "save without asking")
	jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 && kind == "app" { // FLOTILA_APP, the link, flotila.yaml
		a := os.Getenv("FLOTILA_APP")
		id, err := appArgs{app: &a}.appID()
		if err != nil {
			return err
		}
		pos = []string{id}
	}
	if len(pos) != 1 {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	r, err := newRecord(c, kind, pos[0])
	if err != nil {
		return err
	}
	return r.edit(*yes)
}

func targetHint(kind string) string {
	if kind == "project" {
		return "PROJECT"
	}
	return "PROJECT/ENV/NAME"
}

func (r *record) edit(yes bool) error {
	_, base, err := r.fetch()
	if err != nil {
		return err
	}
	if base == nil {
		return fmt.Errorf("no %s %s (one of a preview environment cannot be edited here)", r.noun(), r.label())
	}
	r.base = base
	text, err := r.render(base)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "flotila-*.yaml") // mode 0600
	if err != nil {
		return err
	}
	path := f.Name()
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	kept := func(err error) error { return fmt.Errorf("%w\nnot saved; your file is %s", err, path) }
	last := text
	var refused error // why the file is open again
	for {
		if err := runEditor(path); err != nil {
			return kept(fmt.Errorf("editor: %w", err))
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return kept(err)
		}
		body := stripProblem(string(b))
		var conflict conflictErr
		if refused != nil && body == last && (yes || !errors.As(refused, &conflict)) {
			return kept(refused) // closed as it was: give up
		}
		last = body
		entry, err := parseEntry([]byte(body))
		if err == nil {
			if reflect.DeepEqual(entry, r.base) {
				os.Remove(path)
				say("No changes.")
				if jsonOut {
					return printJSON(map[string]any{"changes": []any{}})
				}
				return nil
			}
			err = r.update(entry, yes, path)
		}
		if err == nil || isHeld(err) {
			os.Remove(path)
			return err
		}
		var retry retryErr
		if !errors.As(err, &retry) && !errors.As(err, &conflict) || !stdinTTY() {
			return kept(err)
		}
		refused = err
		if err := os.WriteFile(path, []byte(problem(err)+body), 0o600); err != nil {
			return kept(err)
		}
	}
}

// render is the file edit opens.
func (r *record) render(entry map[string]any) (string, error) {
	js, err := json.Marshal(entry)
	if err != nil {
		return "", err
	}
	y, err := yamlx.FromJSON(js)
	if err != nil {
		return "", err
	}
	// The file must read back as the record, or a save would change it.
	if back, err := parseEntry(y); err != nil || !reflect.DeepEqual(back, entry) {
		return "", fmt.Errorf("%s %s does not survive as YAML; change it in the UI", r.noun(), r.label())
	}
	head := fmt.Sprintf("# %s %s. Save and close to see what changes; an unchanged file does nothing.\n", r.noun(), r.label())
	if r.kind == "app" {
		head += "# Env values are not shown: null keeps the stored one, a removed line removes the variable.\n" +
			"# The same goes for a backup's source; a secret file without content keeps its own.\n"
	}
	return head + string(y), nil
}

func parseEntry(b []byte) (map[string]any, error) {
	js, err := yamlx.ToJSON(b)
	if err != nil {
		return nil, retryErr{err.Error()}
	}
	var m map[string]any
	if err := json.Unmarshal(js, &m); err != nil || m == nil {
		return nil, retryErr{"the file must be a map of fields (to change nothing, close it as it was)"}
	}
	return m, nil
}

const problemMark = "#! "

// problem is an error as comment lines for the top of the file.
func problem(err error) string {
	return problemMark + "Not saved: " + strings.ReplaceAll(strings.TrimSpace(err.Error()), "\n", "\n"+problemMark) + "\n"
}

func stripProblem(s string) string {
	for strings.HasPrefix(s, problemMark) {
		_, s, _ = strings.Cut(s, "\n")
	}
	return s
}

// runEditor opens path in $VISUAL, $EDITOR or vi and waits.
func runEditor(path string) error {
	ed := "vi"
	for _, k := range []string{"EDITOR", "VISUAL"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			ed = v
		}
	}
	cmd := exec.Command("sh", "-c", ed+` "$@"`, "sh", path) // like git: the variable may hold arguments
	if runtime.GOOS == "windows" {
		f := strings.Fields(ed)
		cmd = exec.Command(f[0], append(f[1:], path)...)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, textOut(), os.Stderr
	return cmd.Run()
}

// update plans the edited entry, shows the plan, asks and saves.
func (r *record) update(edited map[string]any, yes bool, path string) error {
	entry := r.clearRemoved(edited)
	if r.kind == "project" {
		for e := range subMap(r.base, "environments") {
			if _, ok := subMap(entry, "environments")[e]; !ok {
				return retryErr{fmt.Sprintf("environment %s: an environment is not removed here (flotila env delete %s %s)", e, r.project, e)}
			}
		}
	}
	doc, cur, err := r.fetch()
	if err != nil {
		return err
	}
	if cur == nil {
		return fmt.Errorf("%s %s was deleted meanwhile", r.noun(), r.label())
	}
	raw, pl, planErr := r.plan(r.wrap(doc, entry))
	// Read again after the plan: the same record as the file started from
	// means that the plan, which apply insists on, undoes nobody's change.
	if _, cur, err = r.fetch(); err != nil {
		return err
	}
	if !reflect.DeepEqual(cur, r.base) {
		d := changedPaths("", r.base, cur)
		r.base = cur
		return conflictErr{d}
	}
	if planErr != nil {
		return planErr
	}
	if len(pl.Changes) == 0 {
		return retryErr{"the server sees nothing to change: is a field misspelled, or equal to its default?"}
	}
	printPlan(pl)
	ask := "\nSave these changes?"
	if path != "" {
		ask = "\nSave these changes (your file: " + path + ")?"
	}
	if !yes && !confirmPrompt(ask) {
		return errors.New("answered no")
	}
	if r.kind == "project" {
		return r.putProject(entry, pl.Changes[0].ETag)
	}
	done, err := r.apply(raw, pl)
	if err != nil && done { // a part is saved: the rest starts from there
		if _, cur, ferr := r.fetch(); ferr == nil && cur != nil {
			r.base = cur
		}
	}
	return err
}

// putProject saves a project's settings with its own PUT: apply's body
// leaves out an emptied list, which the PUT then keeps.
func (r *record) putProject(entry map[string]any, etag string) error {
	var cur struct {
		Environments []string `json:"environments"`
		ETag         string   `json:"etag"`
	}
	if err := r.c.getJSON(r.apiPath(), &cur); err != nil {
		return err
	}
	if etag == "" || cur.ETag != etag {
		return retryErr{"the project changed since the plan; save again to plan again"}
	}
	// All of them, previews too: a PUT removes the ones it leaves out.
	envs := cur.Environments
	for e := range subMap(entry, "environments") {
		if !slices.Contains(envs, e) {
			envs = append(envs, e)
		}
	}
	body := maps.Clone(entry)
	body["environments"] = envs
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	b, code, err := r.c.doHeader("PUT", r.apiPath(), raw, map[string]string{"If-Match": etag})
	if err != nil {
		return asRetry(err, code)
	}
	if jsonOut {
		return printBody(b)
	}
	fmt.Printf("project %s: updated\n", r.project)
	return nil
}

// changedPaths lists what differs between two entries: "path: old → new".
func changedPaths(path string, a, b any) []string {
	if reflect.DeepEqual(a, b) {
		return nil
	}
	join := func(k string) string { return strings.TrimPrefix(path+"."+k, ".") }
	if am, ok := a.(map[string]any); ok {
		if bm, ok := b.(map[string]any); ok {
			keys := maps.Clone(am)
			maps.Copy(keys, bm)
			var out []string
			for _, k := range slices.Sorted(maps.Keys(keys)) {
				_, was := am[k]
				_, is := bm[k]
				switch {
				case !was:
					out = append(out, join(k)+": added ("+shortJSON(bm[k])+")")
				case !is:
					out = append(out, join(k)+": removed")
				default:
					out = append(out, changedPaths(join(k), am[k], bm[k])...)
				}
			}
			return out
		}
	}
	al, ok1 := a.([]any)
	bl, ok2 := b.([]any)
	if ok1 && ok2 && len(al) == len(bl) {
		var out []string
		for i := range al {
			out = append(out, changedPaths(fmt.Sprintf("%s[%d]", path, i), al[i], bl[i])...)
		}
		return out
	}
	return []string{path + ": " + shortJSON(a) + " → " + shortJSON(b)}
}

func shortJSON(v any) string {
	b, _ := json.Marshal(v)
	if s := []rune(string(b)); len(s) > 100 {
		return string(s[:100]) + "…"
	}
	return string(b)
}

// ---- create

// readEntry reads -f FILE (- is stdin); ${NAME} comes from the
// environment, as in flotila apply.
func readEntry(file string) (map[string]any, error) {
	var b []byte
	var err error
	if file == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(file)
	}
	if err != nil {
		return nil, err
	}
	js, err := interpolate(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return parseEntry(js)
}

// onlyFile refuses other settings next to -f.
func onlyFile(fs *flag.FlagSet, allowed ...string) error {
	var bad []string
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "f" && !slices.Contains(allowed, f.Name) {
			bad = append(bad, "-"+f.Name)
		}
	})
	if len(bad) > 0 {
		return usagef("-f describes everything: put %s in the file", strings.Join(bad, ", "))
	}
	return nil
}

// setSize puts a size preset's numbers into m (an app's service or an
// add-on, which takes no memory limit).
func setSize(c *client, project, size string, m map[string]any, limit bool) error {
	var l sizePresetList
	if err := c.getJSON("/api/size-presets?project="+url.QueryEscape(project), &l); err != nil {
		return err
	}
	var names []string
	for _, p := range l.Presets {
		if p.Name == size {
			m["cpu"], m["memory_mb"] = p.CPU, p.MemoryMB
			if limit && p.MemoryMaxMB > 0 && l.MemoryOversubscription != nil && *l.MemoryOversubscription {
				m["memory_max_mb"] = p.MemoryMaxMB
			}
			return nil
		}
		names = append(names, p.Name)
	}
	return fmt.Errorf("no size preset %q (sizes: %s)", size, strings.Join(names, ", "))
}

// appsCreate: flotila apps create P/E/NAME -image I | -repo URL [-port N] [-domain D]
// [-size S] | -f FILE.
func appsCreate(args []string) error {
	fs := flag.NewFlagSet("apps create", flag.ContinueOnError)
	image := fs.String("image", "", "container image")
	repo := fs.String("repo", "", "build it from this git repository (https URL or SSH address)")
	ref := fs.String("ref", "", "with -repo: branch, tag or commit (default main)")
	path := fs.String("path", "", "with -repo: the app's directory in the repository")
	port := fs.Int("port", 0, "the port the app listens on (none: a worker)")
	domain := fs.String("domain", "", "domain (auto: a name under the cluster's apps domain)")
	size := fs.String("size", "", "size preset (default: the platform's defaults)")
	file := fs.String("f", "", "the app as YAML, the shape apps edit shows (- for stdin)")
	jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	given := 0
	for _, v := range []string{*image, *repo, *file} {
		if v != "" {
			given++
		}
	}
	if len(pos) != 1 || given != 1 {
		return errArgs
	}
	if *file == "" && *repo == "" && (*ref != "" || *path != "") {
		return usagef("-ref and -path go with -repo")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	r, err := newRecord(c, "app", pos[0])
	if err != nil {
		return err
	}
	if *file != "" {
		if err := onlyFile(fs); err != nil {
			return err
		}
		entry, err := readEntry(*file)
		if err != nil {
			return err
		}
		return r.create(entry, "")
	}
	svc := map[string]any{"name": "web"}
	if *port > 0 {
		svc["port"] = *port
	}
	if *domain != "" {
		svc["domains"] = []any{*domain}
	}
	if *size != "" {
		if err := setSize(c, r.project, *size, svc, true); err != nil {
			return err
		}
	}
	if *repo == "" {
		return r.create(map[string]any{"image": *image, "services": []any{svc}}, "")
	}
	src := map[string]any{"repo": *repo}
	if *ref != "" {
		src["ref"] = *ref
	}
	if *path != "" {
		src["context"] = *path
	}
	return r.create(map[string]any{"source": src, "services": []any{svc}}, "")
}

// addonCreate: flotila addon create P/E/NAME -kind K [-version V] [-size S]
// [-backup CRON|off] [-link APP] | -f FILE [-link APP].
func addonCreate(args []string) error {
	fs := flag.NewFlagSet("addon create", flag.ContinueOnError)
	kind := fs.String("kind", "", "postgres, mysql, redis, s3…")
	version := fs.String("version", "", "version (default: the kind's)")
	size := fs.String("size", "", "size preset (default: the kind's defaults)")
	backup := fs.String("backup", app.DefaultBackupSchedule, "when to back it up, cron in UTC; off: never")
	link := fs.String("link", "", "link it to this app of the environment")
	file := fs.String("f", "", "the add-on as YAML, the shape addon edit shows (- for stdin)")
	jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || (*kind == "") == (*file == "") {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	r, err := newRecord(c, "addon", pos[0])
	if err != nil {
		return err
	}
	if *file != "" {
		if err := onlyFile(fs, "link"); err != nil {
			return err
		}
		entry, err := readEntry(*file)
		if err != nil {
			return err
		}
		return r.create(entry, *link)
	}
	entry := map[string]any{"kind": *kind, "updates": map[string]any{"minor": app.UpdatesNotify}}
	if *version != "" {
		entry["version"] = *version
	}
	if *size != "" {
		if err := setSize(c, r.project, *size, entry, false); err != nil {
			return err
		}
	}
	b, err := backupEntry(*kind, *backup, flagSet(fs, "backup"))
	if err != nil {
		return err
	}
	if b != nil {
		entry["backup"] = b
	}
	if err := r.create(entry, *link); err != nil {
		return err
	}
	if b != nil {
		c.noteBackupRepo()
	}
	return nil
}

// backupEntry is a new add-on's backup setting as the UI's form makes it;
// nil for off and for kinds without backups. asked: -backup was given.
func backupEntry(kind, schedule string, asked bool) (map[string]any, error) {
	if schedule == "off" {
		return nil, nil
	}
	if k, ok := app.Kinds[kind]; ok && k.NoBackup {
		if asked {
			return nil, usagef("-backup: %s has no backups", kind)
		}
		return nil, nil
	}
	return map[string]any{"schedule": schedule, "keep_daily": app.DefaultKeepDaily}, nil
}

// noteBackupRepo says when scheduled backups have nowhere to go.
func (c *client) noteBackupRepo() {
	var sys struct {
		Repository *bool `json:"backup_repository"`
	}
	if c.getJSON("/api/system", &sys) == nil && sys.Repository != nil && !*sys.Repository {
		fmt.Fprintln(os.Stderr, "warning: no backup repository is configured, so its backups fail until an admin sets one (System page)")
	}
}

// projectsCreate: flotila projects create NAME [-e production,staging]
// [-description D] | -f FILE.
func projectsCreate(args []string) error {
	fs := flag.NewFlagSet("projects create", flag.ContinueOnError)
	envs := fs.String("e", "production", "environments, comma-separated")
	desc := fs.String("description", "", "description")
	file := fs.String("f", "", "the project as YAML, the shape projects edit shows (- for stdin)")
	jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	r, err := newRecord(c, "project", pos[0])
	if err != nil {
		return err
	}
	if *file != "" {
		if err := onlyFile(fs); err != nil {
			return err
		}
		entry, err := readEntry(*file)
		if err != nil {
			return err
		}
		return r.create(entry, "")
	}
	m := map[string]any{}
	for _, e := range strings.Split(*envs, ",") {
		m[strings.TrimSpace(e)] = map[string]any{}
	}
	entry := map[string]any{"environments": m}
	if *desc != "" {
		entry["description"] = *desc
	}
	return r.create(entry, "")
}

// create makes the record; it never changes one that exists. link: an app
// of the environment that gets the new add-on.
func (r *record) create(entry map[string]any, link string) error {
	doc, cur, err := r.fetch()
	if err != nil {
		return err
	}
	if cur != nil {
		return fmt.Errorf("%s %s exists already: flotila %s edit %s", r.noun(), r.label(), recordCmds[r.kind], r.label())
	}
	if r.kind != "project" {
		if doc == nil {
			return fmt.Errorf("no project %s: flotila projects create %s", r.project, r.project)
		}
		if _, ok := subMap(doc, "environments")[r.env]; !ok {
			return fmt.Errorf("project %s has no environment %s (add it with flotila projects edit %s)", r.project, r.env, r.project)
		}
	}
	file := r.wrap(doc, entry)
	var also []string
	if link != "" {
		id, err := r.linkIn(doc, file, fmt.Sprint(entry["kind"]), link)
		if err != nil {
			return err
		}
		also = append(also, id)
	}
	raw, pl, err := r.plan(file, also...)
	if err != nil {
		return err
	}
	fresh := false
	for _, ch := range pl.Changes {
		fresh = fresh || ch.ID == r.id && ch.Kind == r.kind && ch.Action == "create"
		if slices.Contains(also, ch.ID) && !slices.Equal(ch.Fields, []string{"addons"}) {
			return fmt.Errorf("linking would also change %s of app %s; create the add-on without -link and link it with flotila apps edit", strings.Join(ch.Fields, ", "), link)
		}
	}
	if !fresh {
		return fmt.Errorf("%s %s exists already", r.noun(), r.label())
	}
	printPlan(pl)
	_, err = r.apply(raw, pl)
	return err
}

// linkIn adds the app to the file with a link to the new add-on, its
// variable the kind's, or <NAME>_<variable> when another link has that one.
func (r *record) linkIn(doc, file map[string]any, kind, link string) (id string, err error) {
	name := link
	if strings.Contains(link, "/") || strings.Contains(link, app.Sep) {
		l, err := newRecord(r.c, "app", link)
		if err != nil {
			return "", err
		}
		if l.project != r.project || l.env != r.env {
			return "", fmt.Errorf("-link %s: the app must be in %s/%s", link, r.project, r.env)
		}
		name = l.name
	}
	env := subMap(doc, "environments", r.env)
	a, ok := subMap(env, "apps")[name].(map[string]any)
	if !ok {
		return "", fmt.Errorf("-link: no app %s in %s/%s", name, r.project, r.env)
	}
	links, _ := a["addons"].([]any)
	var taken []string
	for _, l := range links {
		m, _ := l.(map[string]any)
		if v, _ := m["env"].(string); v != "" {
			taken = append(taken, v)
			continue
		}
		n, _ := m["addon"].(string)
		k, _ := subMap(env, "addons", n)["kind"].(string)
		taken = append(taken, app.Kinds[k].EnvVar)
	}
	l := map[string]any{"addon": r.name}
	if v := app.Kinds[kind].EnvVar; slices.Contains(taken, v) {
		l["env"] = strings.ToUpper(strings.ReplaceAll(r.name, "-", "_")) + "_" + v
	}
	a = maps.Clone(a)
	a["addons"] = append(slices.Clone(links), l)
	subMap(file, "environments", r.env)["apps"] = map[string]any{name: a}
	return app.MakeID(r.project, r.env, name), nil
}

// ---- delete

// recordDelete: flotila apps|addon|projects delete TARGET [-yes]; apps
// also -addons: the add-ons no other app uses go to the trash with it.
func recordDelete(kind string, args []string) error {
	cmd := recordCmds[kind] + " delete"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	yes := fs.Bool("yes", false, "do not ask for the name")
	var addons bool
	if recordCmds[kind] == "apps" {
		fs.BoolVar(&addons, "addons", false, "also delete the add-ons only this app uses")
	}
	jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 { // never the implicit app
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	r, err := newRecord(c, kind, pos[0])
	if err != nil {
		return err
	}
	var sys struct {
		DeleteImpact bool `json:"delete_impact"`
	}
	if err := c.getJSON("/api/system", &sys); err != nil {
		return err
	}
	var d deleteImpact
	if sys.DeleteImpact { // an older server would delete on the dry run
		if err := c.doJSON("DELETE", r.apiPath()+"?dry_run=true", nil, &d); err != nil {
			return err
		}
		if d.Refused != "" {
			return errors.New(d.Refused)
		}
	}
	d.withAddons = addons
	if !*yes {
		if sys.DeleteImpact {
			printImpact(&d)
		}
		sayf("Type %s to delete it: ", r.label())
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != r.label() {
			return errors.New("not deleted")
		}
	}
	b, code, err := c.do("DELETE", r.apiPath(), nil)
	if err != nil {
		return err
	}
	if addons && code == 202 {
		sayf("The add-ons stay: the app is not deleted yet.\n")
		d.Addons = nil
	}
	if addons {
		for _, id := range d.Addons {
			name := strings.ReplaceAll(id, app.Sep, "/")
			if _, _, err := c.do("DELETE", "/api/addons/"+url.PathEscape(id), nil); err != nil {
				return fmt.Errorf("the app is deleted, the add-on %s is not: %w", name, err)
			}
			sayf("deleted add-on %s\n", name)
		}
	}
	if jsonOut {
		return printBody(b)
	}
	printWarnings(b)
	fmt.Printf("deleted %s %s\n", r.noun(), r.label())
	if d.Trash != nil {
		fmt.Printf("in the trash until %s: flotila trash restore %s (an admin of the project)\n", d.Trash.Until.Local().Format("2006-01-02 15:04"), r.label())
	}
	return nil
}

// ---- list

// printProjectJSON prints a list answer, only the project's records when
// one is given.
func printProjectJSON(b []byte, project string) error { return printListJSON(b, "project", project) }

// printListJSON prints an answer's list, only the entries whose field has
// the value want ("": all).
func printListJSON(b []byte, field, want string) error {
	var all []json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	out := []json.RawMessage{}
	for _, x := range all {
		var m map[string]json.RawMessage
		var v string
		json.Unmarshal(x, &m)
		json.Unmarshal(m[field], &v)
		if want == "" || v == want {
			out = append(out, x)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

// addonState is the state of an add-on or an app: the job's status, or down/degraded when its servers do not
// run (as the UI and flotila ui say it).
func addonState(status string, running, want int) string {
	switch {
	case status != "running" || running >= want:
		return status
	case running == 0:
		return "down"
	}
	return "degraded"
}

// addonList: flotila addon list [-p PROJECT] [-json].
func addonList(args []string) error {
	fs := flag.NewFlagSet("addon list", flag.ContinueOnError)
	project := fs.String("p", "", "only this project")
	asJSON := jsonFlag(fs)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	b, _, err := c.do("GET", "/api/addons", nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return printProjectJSON(b, *project)
	}
	var addons []struct {
		ID, Project, Kind, Version, Status string
		Backup                             bool
		Running, Replicas                  int
	}
	if err := json.Unmarshal(b, &addons); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ADD-ON\tKIND\tVERSION\tSTATE\tBACKUPS")
	for _, a := range addons {
		if *project != "" && a.Project != *project {
			continue
		}
		backups := "no"
		if a.Backup {
			backups = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", strings.ReplaceAll(a.ID, app.Sep, "/"), a.Kind, a.Version, addonState(a.Status, a.Running, 1+a.Replicas), backups)
	}
	return tw.Flush()
}
