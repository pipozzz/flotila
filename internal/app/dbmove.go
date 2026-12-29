package app

import "time"

// MoveKinds are the kinds flotila can move to another node: a replica
// copies the data over the network and takes over.
var MoveKinds = ReplicaKinds

// Moves' states (DBMove.Status).
const (
	MoveWaiting   = "waiting"    // for the database to be healthy
	MoveBackingUp = "backing_up" // the backup before the move
	MoveMoving    = "moving"     // copying, switching and re-creating servers
	MoveFinishing = "finishing"  // the job as it was, at the new place (or, after an early failure, at the old one)
	MoveStopped   = "stopped"    // it failed halfway: the database runs, the move can go on
)

// MaxDBMoves is how many finished moves a database remembers.
const MaxDBMoves = 10

// DBMoveTarget is where a move goes: a node pool (every server), a node
// (a database with one server), or a node for one member.
type DBMoveTarget struct {
	Pool   string `json:"pool,omitempty"`
	Node   string `json:"node,omitempty"` // the node's name
	Member *int   `json:"member,omitempty"`
}

// DBMove is a move of the database's servers in progress (set by the
// platform, never by a PUT; server/dbmove.go). While one is set, the
// database's other changes are refused.
type DBMove struct {
	ID     string       `json:"id"`
	To     DBMoveTarget `json:"to"`
	By     string       `json:"by"`
	Status string       `json:"status"`
	// Reason: what it waits for, or why it stopped.
	Reason string `json:"reason,omitempty"`
	// Nodes: the node (ID) each member's volume belongs on.
	Nodes map[int]string `json:"nodes"`
	// Temp: replicas added for the move, the last ones; they are removed
	// at the end.
	Temp int `json:"temp,omitempty"`
	// Held: this member's server is stopped while its volume is made anew
	// on the other node.
	Held *int `json:"held,omitempty"`
	// Moved: a volume was removed from its old node: no way back but
	// another move.
	Moved bool `json:"moved,omitempty"`
	// Placement of the database once it is done (nil: as it is).
	Placement *Placement `json:"placement,omitempty"`
	// Failed: why the move is being undone (finishing).
	Failed string `json:"failed,omitempty"`
	Backup string `json:"backup,omitempty"` // the backup job forced
	// JobVersion of the last step's registration; 0: to be registered.
	JobVersion  uint64    `json:"job_version,omitempty"`
	Started     time.Time `json:"started"`
	StepStarted time.Time `json:"step_started,omitzero"`
	// Blocked: since when Nomad has had no place for one of the servers.
	Blocked time.Time `json:"blocked,omitzero"`
}

// DBMoveRecord is a finished move.
type DBMoveRecord struct {
	ID       string       `json:"id"`
	To       DBMoveTarget `json:"to"`
	By       string       `json:"by"`
	Status   string       `json:"status"` // succeeded, failed (undone) or stopped
	Reason   string       `json:"reason,omitempty"`
	Started  time.Time    `json:"started"`
	Finished time.Time    `json:"finished"`
}

// String names the target in messages.
func (t DBMoveTarget) String() string {
	switch {
	case t.Member != nil:
		return MemberGroup(*t.Member) + " to node " + t.Node
	case t.Node != "":
		return "node " + t.Node
	}
	return "pool " + t.Pool
}

// Running: the platform works on the move (not stopped halfway).
func (m *DBMove) Running() bool { return m != nil && m.Status != MoveStopped }

// Between: the members may be on nodes of different pools, so their
// volumes say where they run, not the database's placement.
func (m *DBMove) Between() bool {
	return m != nil && (m.Status == MoveMoving || m.Status == MoveStopped)
}

// Holds: member i's server is stopped by the move.
func (m *DBMove) Holds(i int) bool { return m.Between() && m.Held != nil && *m.Held == i }

// RecordMove remembers how the move ended.
func (d *Database) RecordMove(status, reason string, now time.Time) {
	m := d.Move
	d.Moves = append(d.Moves, DBMoveRecord{ID: m.ID, To: m.To, By: m.By, Status: status, Reason: reason, Started: m.Started, Finished: now})
	if n := len(d.Moves); n > MaxDBMoves {
		d.Moves = d.Moves[n-MaxDBMoves:]
	}
}
