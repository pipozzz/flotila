package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/pipozzz/flotila/internal/app"
)

// sizePresetList is GET /api/size-presets.
type sizePresetList struct {
	Presets []struct {
		app.SizePreset
		Monthly *float64 `json:"monthly"`
		Fits    *int     `json:"fits"`
	} `json:"presets"`
	Currency               string `json:"currency"`
	MemoryOversubscription *bool  `json:"memory_oversubscription"`
}

// appsScale: flotila apps scale [-a] APP [-s SVC] -size NAME | -list
// [-count N]. A size preset's numbers are sent as one PATCH (the record
// keeps numbers, not the preset's name).
func appsScale(args []string) error {
	a := newAppFlags("apps scale", true)
	size := a.fs.String("size", "", "size preset (flotila apps scale -list shows them)")
	count := a.fs.Int("count", -1, "instances per service")
	list := a.fs.Bool("list", false, "list the size presets the app's project is offered")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	} else if len(pos) > 1 {
		return errArgs
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	project, _, ok := strings.Cut(id, app.Sep)
	if !ok {
		project = "" // an app from before projects: the cluster's presets
	}
	var presets sizePresetList
	if err := c.getJSON("/api/size-presets?project="+url.QueryEscape(project), &presets); err != nil {
		return err
	}
	if *list {
		if *asJSON {
			return c.printAnswer()
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SIZE\tCPU\tMEMORY\tMEMORY MAX\tMONTHLY\tFITS QUOTA")
		for _, p := range presets.Presets {
			mx, cost, fits := "-", "-", "-"
			if p.MemoryMaxMB > 0 {
				mx = fmt.Sprintf("%d MB", p.MemoryMaxMB)
			}
			if p.Monthly != nil {
				cost = fmt.Sprintf("%.2f %s", *p.Monthly, presets.Currency)
			}
			if p.Fits != nil {
				fits = fmt.Sprint(*p.Fits)
				if *p.Fits < 0 {
					fits = "no limit"
				}
			}
			fmt.Fprintf(tw, "%s\t%d MHz\t%d MB\t%s\t%s\t%s\n", p.Name, p.CPU, p.MemoryMB, mx, cost, fits)
		}
		return tw.Flush()
	}
	if *size == "" && *count < 0 {
		return usagef("give -size NAME and/or -count N (-list shows the sizes)")
	}
	var spec struct {
		App struct {
			Services []struct {
				Name string `json:"name"`
			} `json:"services"`
		} `json:"app"`
	}
	if err := c.getJSON(appPath(id), &spec); err != nil {
		return err
	}
	var svcs []string
	for _, sv := range spec.App.Services {
		if *a.service == "" || sv.Name == *a.service {
			svcs = append(svcs, sv.Name)
		}
	}
	if len(svcs) == 0 {
		return fmt.Errorf("no service %q", *a.service)
	}
	change := map[string]any{}
	if *count >= 0 {
		change["count"] = *count
	}
	if *size != "" {
		all := make([]app.SizePreset, len(presets.Presets))
		var names []string
		for i, p := range presets.Presets {
			all[i] = p.SizePreset
			names = append(names, p.Name)
		}
		p, ok := app.FindPreset(all, *size)
		if !ok {
			return fmt.Errorf("no size preset %q (sizes: %s)", *size, strings.Join(names, ", "))
		}
		change["cpu"], change["memory_mb"], change["memory_max_mb"] = p.CPU, p.MemoryMB, nil
		if p.MemoryMaxMB > 0 && presets.MemoryOversubscription != nil && *presets.MemoryOversubscription {
			change["memory_max_mb"] = p.MemoryMaxMB
		}
	}
	patch := map[string]any{}
	for _, s := range svcs {
		patch[s] = change
	}
	b, _ := json.Marshal(map[string]any{"services": patch})
	out, _, err := c.do("PATCH", appPath(id), b)
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	msg := deployedMsg(out)
	fmt.Println(strings.ToUpper(msg[:1]) + msg[1:])
	return nil
}

// addonScale: flotila addon scale DB [-size S] [-memory MB] [-cpu MHZ]
// [-max-memory 200mb|auto] [-policy P] [-yes]; without a setting it prints
// the size. Redis and Valkey hold their data in memory: -max-memory is how
// much of it, -policy what happens then.
func addonScale(args []string) error {
	fs := flag.NewFlagSet("addon scale", flag.ContinueOnError)
	size := fs.String("size", "", "size preset")
	memory := fs.Int("memory", 0, "memory in MB")
	cpu := fs.Int("cpu", 0, "CPU in MHz")
	maxMem := fs.String("max-memory", "", "redis, valkey: the data limit (200mb); auto: 60 % of the memory, 50 % when it evicts")
	policy := fs.String("policy", "", "redis, valkey: what happens at the limit ("+strings.Join(app.RedisPolicies, ", ")+")")
	yes := fs.Bool("yes", false, "save without asking")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errArgs
	}
	if *memory < 0 || *cpu < 0 {
		return usagef("-memory and -cpu: a positive number")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	r, err := newRecord(c, "addon", pos[0])
	if err != nil {
		return err
	}
	_, entry, err := r.fetch()
	if err != nil {
		return err
	}
	if entry == nil {
		return fmt.Errorf("no add-on %s", r.label())
	}
	r.base = entry
	kind, _ := entry["kind"].(string)
	redis := maps.Clone(subMap(entry, "redis"))
	if *size == "" && *memory == 0 && *cpu == 0 && *maxMem == "" && *policy == "" {
		if *asJSON {
			return printJSON(map[string]any{"id": r.id, "kind": kind, "cpu": entry["cpu"], "memory_mb": entry["memory_mb"], "redis": entry["redis"]})
		}
		show := func(v any, unit, none string) string {
			if v == nil {
				return none
			}
			return fmt.Sprint(v) + unit
		}
		fmt.Printf("CPU         %s\nMemory      %s\n", show(entry["cpu"], " MHz", "default"), show(entry["memory_mb"], " MB", "default"))
		if app.RedisLike(kind) {
			limit := "automatic (60 % of the memory, 50 % when it evicts)"
			var run struct {
				Limit *string `json:"redis_limit"`
			}
			if err := c.getJSON(r.apiPath(), &run); err == nil && run.Limit != nil && *run.Limit == "" {
				limit = "none until its settings are saved once in the UI"
			}
			fmt.Printf("Data limit  %s, then %s\n", show(redis["maxmemory"], "", limit), show(redis["maxmemory_policy"], "", "noeviction"))
		}
		return nil
	}
	if (*maxMem != "" || *policy != "") && !app.RedisLike(kind) {
		return usagef("-max-memory and -policy are for redis and valkey; %s is %s", r.label(), kind)
	}
	entry = maps.Clone(entry)
	if *size != "" {
		if err := setSize(c, r.project, *size, entry, false); err != nil {
			return err
		}
	}
	if *memory > 0 {
		entry["memory_mb"] = *memory
	}
	if *cpu > 0 {
		entry["cpu"] = *cpu
	}
	if redis == nil {
		redis = map[string]any{}
	}
	switch *maxMem {
	case "":
	case "auto", "off":
		delete(redis, "maxmemory")
	default:
		redis["maxmemory"] = *maxMem
	}
	if *policy != "" {
		redis["maxmemory_policy"] = *policy
	}
	if delete(entry, "redis"); len(redis) > 0 {
		entry["redis"] = redis
	}
	return r.update(entry, *yes, "")
}
