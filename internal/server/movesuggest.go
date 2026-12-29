package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Suggested moves (the to-do list): a node whose disk fills up, or that was
// taken out of service, still holds databases; one of them is offered to
// move to a node with room, checked by the same rules as the move itself
// (planTargets). One item per node: the next one comes once the first is
// done.

// moveNode is a node databases should leave.
type moveNode struct {
	id, name string
	used     float64 // percent of its disk
	off      bool    // takes no new work, outside a maintenance window
}

// moveCand is a database server on some node.
type moveCand struct {
	db     *app.Database
	member int
	vols   map[int]string
	size   int64
}

// todoMoves reads the nodes, volumes and databases for suggestMoves.
func (s *Server) todoMoves(ctx context.Context) ([]todoItem, error) {
	nodes, _, err := s.nomad.Nodes().List((&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if err != nil {
		return nil, err
	}
	st, _, err := s.store.VolumeUsageState()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	windows, err := s.store.ListNodeMaint()
	if err != nil {
		return nil, err
	}
	var from []moveNode
	for _, n := range nodes {
		if n.Status != api.NodeStatusReady || n.Drain {
			continue // its data cannot be copied from there, or it is leaving now
		}
		inWindow := slices.ContainsFunc(windows, func(m *store.NodeMaint) bool { return m.Node == n.ID && m.Status == "active" })
		mn := moveNode{id: n.ID, name: n.Name, off: n.SchedulingEligibility == api.NodeSchedulingIneligible && !inWindow}
		if st != nil {
			if d := st.Nodes[n.ID]; d != nil && d.Error == "" && d.TotalBytes > 0 {
				mn.used = 100 * float64(d.TotalBytes-d.FreeBytes) / float64(d.TotalBytes)
			}
		}
		if mn.off || mn.used >= healthDiskWarn {
			from = append(from, mn)
		}
	}
	if len(from) == 0 {
		return nil, nil
	}
	vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, (&api.QueryOptions{AllowStale: true}).WithContext(ctx))
	if err != nil {
		return nil, err
	}
	at := map[string]string{}
	for _, v := range vols {
		if v.Namespace == "" || v.Namespace == defaultNS {
			at[v.Name] = v.NodeID
		}
	}
	ids, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	var disks map[string]int64
	var cands []moveCand
	for _, d := range s.store.GetDBs(ids) {
		if d == nil || d.Move != nil || !slices.Contains(app.MoveKinds, d.Kind) || s.dbBusy(d) != "" {
			continue
		}
		held := map[int]string{}
		for i := range d.Members() {
			if n := at[d.MemberVolume(i)]; n != "" {
				held[i] = n
			}
		}
		if !slices.ContainsFunc(from, func(n moveNode) bool { return slices.Contains(slices.Collect(maps.Values(held)), n.id) }) {
			continue
		}
		var size int64
		size, disks = s.moveSizes(d)
		for i := range held {
			cands = append(cands, moveCand{db: d, member: i, vols: held, size: size})
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	snap, err := s.capacitySnapshot(ctx, false)
	if err != nil {
		return nil, err
	}
	return suggestMoves(from, cands, snap, disks), nil
}

// suggestMoves picks for each node one database server and where it goes.
func suggestMoves(from []moveNode, cands []moveCand, snap *capSnapshot, disks map[string]int64) []todoItem {
	var out []todoItem
	leaving := func(id string) bool { return slices.ContainsFunc(from, func(n moveNode) bool { return n.id == id }) }
	for _, n := range from {
		var here []moveCand
		for _, c := range cands {
			if c.vols[c.member] == n.id {
				here = append(here, c)
			}
		}
		// The largest first: it frees most.
		slices.SortFunc(here, func(a, b moveCand) int {
			return cmp.Or(cmp.Compare(b.size, a.size), strings.Compare(a.db.ID, b.db.ID), a.member-b.member)
		})
		for _, c := range here {
			to := moveTarget(c, snap, disks, leaving)
			if to == "" {
				continue
			}
			out = append(out, moveTodo(n, c, to, len(here)))
			break
		}
	}
	return out
}

// moveTarget is the node with the most free memory, in the database's
// pools, that the move accepts ("": none).
func moveTarget(c moveCand, snap *capSnapshot, disks map[string]int64, leaving func(string) bool) string {
	nodes := slices.Clone(snap.Nodes)
	slices.SortStableFunc(nodes, func(a, b capNode) int { return cmp.Compare(b.MemoryMB, a.MemoryMB) })
	pools := c.db.Placement.PoolNames()
	for _, n := range nodes {
		if leaving(n.ID) || !slices.Contains(pools, n.Pool) {
			continue
		}
		to := app.DBMoveTarget{Node: n.Name}
		if c.db.Members() > 1 {
			to.Member = &c.member
		}
		if _, _, err := planTargets(c.db, to, c.vols, snap, c.size, maps.Clone(disks)); err == nil {
			return n.Name
		}
	}
	return ""
}

func moveTodo(n moveNode, c moveCand, to string, held int) todoItem {
	d := c.db
	q := url.Values{"move": {to}}
	what := d.Name
	if d.Members() > 1 {
		q.Set("member", fmt.Sprint(c.member))
		what = "a server of " + d.Name
	}
	it := todoItem{ID: "move/" + n.id, Kind: "move", Level: "warn", Project: d.Project,
		Title: fmt.Sprintf("Move %s from %s to %s", what, n.name, to),
		Link:  "#/addons/" + d.ID + "?" + q.Encode(), Button: "Move…"}
	size := ""
	if c.size > 0 {
		size = fmt.Sprintf(" (%s)", app.FmtMB(c.size>>20))
	}
	if n.used >= healthDiskWarn {
		if n.used >= healthDiskFail {
			it.Level = "fail"
		}
		it.Detail = fmt.Sprintf("The disk of %s is %.0f%% full; %s%s has room on %s.", n.name, n.used, d.Name, size, to)
	} else {
		it.Detail = fmt.Sprintf("%s takes no new work and still holds %d %s; if it goes away, so does what is only there.", n.name, held, plural(held, "database server"))
	}
	return it
}
