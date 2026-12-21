package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Plans of every engine normalized into one tree (planNode) for the
// console's EXPLAIN: a node's type, relation and index, the planner's
// estimates, what ANALYZE measured, and the rest of the engine's fields
// as details. Each node's self (its own share of the time, or of the cost
// without ANALYZE) marks the most expensive ones hot; hints point at
// sequential scans of large tables, estimates far from the actual rows,
// sorts and temporary tables.

const (
	planSeqScanRows = 10000 // a full scan of at least this many rows gets a hint
	planMissFactor  = 10    // actual rows this many times off the estimate
	planMissMinRows = 100   // ... with at least this many rows on one side
	planHotShare    = 20.0  // percent of the total a hot node has at least
	planHotMax      = 3     // hot nodes at most
)

type planNode struct {
	ID         int            `json:"id"` // pre-order, 0 = root
	Type       string         `json:"type"`
	Relation   string         `json:"relation,omitempty"`
	Index      string         `json:"index,omitempty"`
	Rows       *float64       `json:"rows,omitempty"`        // estimated rows (per loop)
	Cost       *float64       `json:"cost,omitempty"`        // estimated cost, children included
	ActualRows *float64       `json:"actual_rows,omitempty"` // per loop
	ActualMS   *float64       `json:"actual_ms,omitempty"`   // time of all loops, children included
	Loops      *float64       `json:"loops,omitempty"`
	Self       float64        `json:"self"`  // own time (ms) or cost, children taken away
	Share      float64        `json:"share"` // self as a percent of the whole plan
	Hot        bool           `json:"hot,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
	Children   []*planNode    `json:"children,omitempty"`
}

type planHint struct {
	Kind    string `json:"kind"` // seq_scan, estimate, filesort, temporary, disk_sort
	Node    int    `json:"node"`
	Message string `json:"message"`
}

type explainPlan struct {
	Root        *planNode
	Hints       []planHint
	Unit        string // ms or cost
	PlanningMS  *float64
	ExecutionMS *float64
}

func fptr(f float64) *float64 { return &f }

// planNum reads a JSON number or a number in a string (MySQL's costs).
func planNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func planNumPtr(v any) *float64 {
	if f, ok := planNum(v); ok {
		return &f
	}
	return nil
}

// normalizePostgresPlan reads EXPLAIN (FORMAT JSON [, ANALYZE]): an array
// of one object with "Plan" and, analyzed, the planning and execution
// times.
func normalizePostgresPlan(raw []byte) (*explainPlan, error) {
	var top []map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if len(top) == 0 {
		return nil, errors.New("an empty plan")
	}
	root, ok := top[0]["Plan"].(map[string]any)
	if !ok {
		return nil, errors.New("no Plan in the output")
	}
	p := &explainPlan{Root: pgNode(root), PlanningMS: planNumPtr(top[0]["Planning Time"]), ExecutionMS: planNumPtr(top[0]["Execution Time"])}
	finishPlan(p)
	return p, nil
}

var pgMapped = map[string]bool{"Node Type": true, "Relation Name": true, "Schema": true, "Index Name": true, "Plan Rows": true,
	"Total Cost": true, "Actual Rows": true, "Actual Total Time": true, "Actual Loops": true, "Plans": true}

func pgNode(m map[string]any) *planNode {
	n := &planNode{Details: map[string]any{}}
	n.Type, _ = m["Node Type"].(string)
	if rel, _ := m["Relation Name"].(string); rel != "" {
		n.Relation = rel
		if sch, _ := m["Schema"].(string); sch != "" {
			n.Relation = sch + "." + rel
		}
	} else if cte, _ := m["CTE Name"].(string); cte != "" {
		n.Relation = cte
	} else if fn, _ := m["Function Name"].(string); fn != "" {
		n.Relation = fn + "()"
	}
	n.Index, _ = m["Index Name"].(string)
	n.Rows, n.Cost = planNumPtr(m["Plan Rows"]), planNumPtr(m["Total Cost"])
	n.ActualRows, n.Loops = planNumPtr(m["Actual Rows"]), planNumPtr(m["Actual Loops"])
	if t := planNumPtr(m["Actual Total Time"]); t != nil {
		loops := 1.0
		if n.Loops != nil {
			loops = *n.Loops
		}
		n.ActualMS = fptr(*t * loops)
	}
	for k, v := range m {
		if !pgMapped[k] {
			n.Details[k] = v
		}
	}
	if kids, ok := m["Plans"].([]any); ok {
		for _, k := range kids {
			if km, ok := k.(map[string]any); ok {
				n.Children = append(n.Children, pgNode(km))
			}
		}
	}
	return n
}

// normalizeMySQLPlan reads MySQL's and MariaDB's EXPLAIN FORMAT=JSON and
// MariaDB's ANALYZE FORMAT=JSON: nested objects whose keys say what they
// are (query_block, table, nested_loop, ordering_operation, filesort...).
func normalizeMySQLPlan(raw []byte) (*explainPlan, error) {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	nodes := myWalk(top)
	if len(nodes) == 0 {
		return nil, errors.New("no query_block in the output")
	}
	p := &explainPlan{Root: nodes[0]}
	if len(nodes) > 1 {
		p.Root = &planNode{Type: "Query", Children: nodes}
	}
	if qo, ok := top["query_optimization"].(map[string]any); ok {
		p.PlanningMS = planNumPtr(qo["r_total_time_ms"])
	}
	if strings.HasPrefix(p.Root.Type, "Query block") && p.Root.ActualMS != nil {
		p.ExecutionMS = p.Root.ActualMS
	}
	finishPlan(p)
	return p, nil
}

// myKinds: the keys that are plan nodes, and their type.
var myKinds = map[string]string{
	"query_block":                "Query block",
	"table":                      "Table",
	"nested_loop":                "Nested loop",
	"block-nl-join":              "Block nested loop join",
	"ordering_operation":         "Sort",
	"grouping_operation":         "Group",
	"duplicates_removal":         "Distinct",
	"union_result":               "Union",
	"windowing":                  "Window",
	"filesort":                   "Filesort",
	"temporary_table":            "Temporary table",
	"read_sorted_file":           "Read sorted file",
	"materialized_from_subquery": "Materialize",
	"materialized":               "Materialize",
}

// myAccess names MySQL's access types.
var myAccess = map[string]string{
	"ALL": "Full table scan", "index": "Full index scan", "range": "Index range scan", "ref": "Index lookup",
	"eq_ref": "Unique index lookup", "const": "Constant row", "system": "Constant row", "fulltext": "Fulltext index",
	"index_merge": "Index merge", "ref_or_null": "Index lookup", "unique_subquery": "Subquery index lookup",
	"index_subquery": "Subquery index lookup", "hash": "Hash join",
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// myWalk returns the plan nodes in v: known keys become nodes, other
// objects and arrays are looked into (attached_subqueries,
// query_specifications...).
func myWalk(v any) []*planNode {
	var out []*planNode
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			out = append(out, myWalk(e)...)
		}
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if typ, ok := myKinds[k]; ok {
				if n := myNode(k, typ, x[k]); n != nil {
					out = append(out, n)
				}
				continue
			}
			switch x[k].(type) {
			case map[string]any, []any:
				out = append(out, myWalk(x[k])...)
			}
		}
	}
	return out
}

func myNode(key, typ string, v any) *planNode {
	if arr, ok := v.([]any); ok { // nested_loop: the tables of a join
		kids := myWalk(arr)
		if len(kids) == 1 {
			return kids[0]
		}
		return &planNode{Type: typ, Children: kids}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	n := &planNode{Type: typ, Details: map[string]any{}}
	for _, k := range sortedKeys(m) {
		val := m[k]
		switch k {
		case "table_name":
			n.Relation, _ = val.(string)
		case "key":
			n.Index, _ = val.(string)
		case "rows_examined_per_scan", "rows":
			n.Rows = planNumPtr(val)
		case "r_rows":
			n.ActualRows = planNumPtr(val)
		case "r_loops":
			n.Loops = planNumPtr(val)
		case "r_total_time_ms":
			n.ActualMS = planNumPtr(val)
		case "cost":
			n.Cost = planNumPtr(val) // MariaDB 11
		case "cost_info":
			ci, _ := val.(map[string]any)
			for ck, cv := range ci {
				n.Details[ck] = cv
			}
			if q := planNumPtr(ci["query_cost"]); q != nil {
				n.Cost = q
			} else if rc, ok := planNum(ci["read_cost"]); ok {
				ec, _ := planNum(ci["eval_cost"])
				n.Cost = fptr(rc + ec)
			} else if sc := planNumPtr(ci["sort_cost"]); sc != nil {
				n.Cost = sc
			}
		default:
			switch tv := val.(type) {
			case map[string]any:
				n.Children = append(n.Children, myWalk(map[string]any{k: tv})...)
			case []any:
				if kids := myWalk(map[string]any{k: tv}); len(kids) > 0 {
					n.Children = append(n.Children, kids...)
				} else {
					n.Details[k] = tv // used_columns, possible_keys...
				}
			default:
				n.Details[k] = val
			}
		}
	}
	if key == "table" {
		at, _ := m["access_type"].(string)
		if name, ok := myAccess[at]; ok {
			n.Type = name
		} else if at != "" {
			n.Type = "Table (" + at + ")"
		}
	}
	if key == "query_block" {
		if id, ok := planNum(m["select_id"]); ok {
			n.Type = fmt.Sprintf("Query block #%d", int(id))
		}
	}
	return n
}

// finishPlan numbers the nodes, works out each one's self and share, marks
// the hot ones and collects the hints.
func finishPlan(p *explainPlan) {
	analyzed := false
	walkPlan(p.Root, func(n *planNode) {
		if n.ActualMS != nil {
			analyzed = true
		}
	})
	p.Unit = "cost"
	if analyzed {
		p.Unit = "ms"
	}
	id := 0
	var total float64
	var all []*planNode
	walkPlan(p.Root, func(n *planNode) {
		n.ID = id
		id++
		all = append(all, n)
		if len(n.Details) == 0 {
			n.Details = nil
		}
	})
	incl := func(n *planNode) (float64, bool) {
		if analyzed && n.ActualMS != nil {
			return *n.ActualMS, true
		}
		if !analyzed && n.Cost != nil {
			return *n.Cost, true
		}
		return 0, false
	}
	var inclusive func(n *planNode) float64
	inclusive = func(n *planNode) float64 {
		var kids float64
		for _, c := range n.Children {
			kids += inclusive(c)
		}
		v, ok := incl(n)
		if !ok {
			return kids
		}
		n.Self = max(0, v-kids)
		return max(v, kids)
	}
	inclusive(p.Root)
	for _, n := range all {
		total += n.Self
	}
	if total > 0 {
		for _, n := range all {
			n.Share = round1(100 * n.Self / total)
		}
		byShare := append([]*planNode(nil), all...)
		sort.SliceStable(byShare, func(i, j int) bool { return byShare[i].Self > byShare[j].Self })
		for i, n := range byShare {
			if i == planHotMax || n.Share < planHotShare {
				break
			}
			n.Hot = true
		}
	}
	for _, n := range all {
		n.Self = round3(n.Self)
	}
	p.Hints = []planHint{}
	for _, n := range all {
		p.Hints = append(p.Hints, nodeHints(n)...)
	}
}

func walkPlan(n *planNode, f func(*planNode)) {
	f(n)
	for _, c := range n.Children {
		walkPlan(c, f)
	}
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

func planRows(f float64) string {
	switch {
	case f >= 1e6:
		return strconv.FormatFloat(f/1e6, 'f', 1, 64) + "M"
	case f >= 1e4:
		return strconv.FormatFloat(f/1e3, 'f', 0, 64) + "k"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func nodeHints(n *planNode) []planHint {
	var hs []planHint
	add := func(kind, msg string) { hs = append(hs, planHint{Kind: kind, Node: n.ID, Message: msg}) }
	str := func(k string) string { s, _ := n.Details[k].(string); return s }
	on := n.Relation
	if on == "" {
		on = "a table"
	}
	// Full scans of large tables that filter: an index may help.
	if n.Type == "Seq Scan" || n.Type == "Full table scan" {
		filter := str("Filter")
		if filter == "" {
			filter = str("attached_condition")
		}
		read := 0.0
		if n.Rows != nil {
			read = *n.Rows
		}
		if n.ActualRows != nil {
			removed, _ := planNum(n.Details["Rows Removed by Filter"])
			read = max(read, *n.ActualRows+removed)
		}
		if filter != "" && read >= planSeqScanRows {
			add("seq_scan", fmt.Sprintf("%s on %s reads about %s rows to filter them (%s): an index on the filtered columns may help.",
				n.Type, on, planRows(read), truncate(filter, 200)))
		}
	}
	// Estimates far off what ANALYZE found: statistics may be stale
	// (ANALYZE the table) or the columns correlated.
	if n.Rows != nil && n.ActualRows != nil && (n.Loops == nil || *n.Loops > 0) {
		est, act := *n.Rows, *n.ActualRows
		if max(est, act) >= planMissMinRows && (act >= planMissFactor*max(est, 1) || est >= planMissFactor*max(act, 1)) {
			what := n.Type
			if n.Relation != "" {
				what += " on " + n.Relation
			}
			add("estimate", fmt.Sprintf("%s: estimated %s rows, got %s: the statistics may be stale (ANALYZE the table) or the conditions correlated.",
				what, planRows(est), planRows(act)))
		}
	}
	if b, _ := n.Details["using_filesort"].(bool); b || n.Type == "Filesort" {
		add("filesort", "Sorts with a filesort: an index in the ORDER BY / GROUP BY order would avoid it.")
	}
	if b, _ := n.Details["using_temporary_table"].(bool); b || n.Type == "Temporary table" {
		add("temporary", "Uses a temporary table (GROUP BY, DISTINCT or UNION on columns without a fitting index).")
	}
	if strings.HasPrefix(str("Sort Method"), "external") {
		add("disk_sort", "The sort spilled to disk ("+str("Sort Method")+"): more work_mem or fewer rows to sort would keep it in memory.")
	}
	return hs
}
