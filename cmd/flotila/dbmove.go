package main

import (
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// movePoll is how often addon move asks how the move goes; for moveSeen a
// server that has not read the new record yet is asked again.
var movePoll, moveSeen = 3 * time.Second, 15 * time.Second

// cmdDBMove: flotila addon move DB -pool POOL | -node NODE [-member N] |
// -continue | -status moves a database to other nodes and follows it.
func cmdDBMove(args []string) error {
	fs := flag.NewFlagSet("addon move", flag.ContinueOnError)
	pool := fs.String("pool", "", "the node pool to move all its servers to")
	node := fs.String("node", "", "the node to move it to")
	member := fs.Int("member", -1, "with replicas: the server that goes to -node (0: db, 1: db-1)")
	cont := fs.Bool("continue", false, "go on with a move that stopped halfway")
	status := fs.Bool("status", false, "print the move in progress and the last ones")
	nowait := fs.Bool("nowait", false, "start it and return")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	n := 0
	for _, on := range []bool{*pool != "", *node != "", *cont, *status} {
		if on {
			n++
		}
	}
	if len(pos) != 1 || n != 1 || *member >= 0 && *node == "" {
		return usagef("addon move: want DB -pool POOL, DB -node NODE [-member N], DB -continue or DB -status")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(dashID(pos[0]))
	type target struct {
		Pool   string `json:"pool,omitempty"`
		Node   string `json:"node,omitempty"`
		Member *int   `json:"member,omitempty"`
	}
	type record struct {
		ID       string    `json:"id"`
		To       target    `json:"to"`
		By       string    `json:"by"`
		Status   string    `json:"status"`
		Reason   string    `json:"reason,omitempty"`
		Started  time.Time `json:"started"`
		Finished time.Time `json:"finished,omitzero"`
	}
	var v struct {
		Addon struct {
			Move  *record  `json:"move"`
			Moves []record `json:"moves"`
		} `json:"addon"`
	}
	line := func(r record) string {
		to := "pool " + r.To.Pool
		if r.To.Node != "" {
			to = "node " + r.To.Node
		}
		s := fmt.Sprintf("%s  %-10s to %s by %s", r.Started.Local().Format(time.DateTime), r.Status, to, r.By)
		if r.Reason != "" {
			s += ": " + r.Reason
		}
		return s
	}
	if *status {
		if err := c.getJSON(base, &v); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{"move": v.Addon.Move, "moves": v.Addon.Moves})
		}
		if v.Addon.Move != nil {
			say("now:", line(*v.Addon.Move))
		}
		for i := len(v.Addon.Moves) - 1; i >= 0; i-- {
			say(line(v.Addon.Moves[i]))
		}
		if v.Addon.Move == nil && len(v.Addon.Moves) == 0 {
			say("not moved yet")
		}
		return nil
	}
	to := target{Pool: *pool, Node: *node}
	if *member >= 0 {
		to.Member = member
	}
	var started struct {
		Move record `json:"move"`
	}
	if err := c.doJSON("POST", base+"/move", to, &started); err != nil {
		return err
	}
	if *nowait {
		if *asJSON {
			return c.printAnswer()
		}
		say(line(started.Move))
		return nil
	}
	last, begun := "", time.Now()
	for deadline := time.Now().Add(24 * time.Hour); time.Now().Before(deadline); time.Sleep(movePoll) {
		v.Addon.Move, v.Addon.Moves = nil, nil
		if err := c.getJSON(base, &v); err != nil {
			return err
		}
		if m := v.Addon.Move; m != nil && m.ID == started.Move.ID && m.Status != "stopped" {
			s := strings.TrimSuffix(strings.ReplaceAll(m.Status, "_", " ")+": "+m.Reason, ": ")
			if s != last && !*asJSON {
				say(s)
				last = s
			}
			continue
		}
		for _, r := range v.Addon.Moves {
			if r.ID != started.Move.ID {
				continue
			}
			if *asJSON {
				if err := printJSON(r); err != nil {
					return err
				}
			} else {
				say(line(r))
			}
			if r.Status != "succeeded" {
				return fmt.Errorf("the move %s", map[string]string{"failed": "failed", "stopped": "stopped halfway (-continue goes on)"}[r.Status])
			}
			return nil
		}
		if time.Since(begun) < moveSeen {
			continue
		}
		return fmt.Errorf("the move is not in the database's record any more")
	}
	return fmt.Errorf("the move is still running; see flotila addon move %s -status", pos[0])
}
