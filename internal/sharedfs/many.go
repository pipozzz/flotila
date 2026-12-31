package sharedfs

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// Volumes several nodes hold at once: an app that runs as several instances on
// the same files. What a single holder is promised stays: a mount that is lost
// is cut off before another one starts. Only a neighbour that is up is left
// alone. Whether there may be neighbours is asked at each grant, never stored:
// while a volume is restored or moved the answer is no, and the job that writes
// it waits until every instance has let go.
//
// The locks of a neighbour that died are JuiceFS' to clean up: every mount
// removes the sessions that stopped reporting.

// Holder is a node with a mount of the volume, or a record of one.
type Holder struct {
	Node  string `json:"node"`
	State string `json:"state"` // held, idle, dirty, fencing
}

type holder struct{ node, state, role, req string }

type want struct {
	node, req string
	fresh     bool
}

func (s *Store) several(ctx context.Context, label string) (bool, error) {
	if s.Several == nil || label == "" {
		return false, nil
	}
	return s.Several(ctx, label)
}

func (s *Store) holders(ctx context.Context, q queryer, volume string) ([]holder, error) {
	rows, err := q.Query(ctx, "select node, state, role, req from flotila.holders where volume = $1 order by node", volume)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (h holder, err error) {
		err = r.Scan(&h.node, &h.state, &h.role, &h.req)
		return
	})
}

// addHolders completes the list of volumes with those of many holders.
func (s *Store) addHolders(ctx context.Context, l []Volume) error {
	at := map[string]*Volume{}
	for i := range l {
		at[l[i].Name] = &l[i]
	}
	rows, err := s.DB.Query(ctx, "select volume, node, state from flotila.holders order by volume, node")
	if err != nil {
		return err
	}
	var name, node, state string
	rank := map[string]int{"held": 3, "fencing": 2, "dirty": 1}
	if _, err := pgx.ForEachRow(rows, []any{&name, &node, &state}, func() error {
		v := at[name]
		if v == nil {
			return nil
		}
		if v.Holders = append(v.Holders, Holder{node, state}); v.State != "deleting" && (len(v.Holders) == 1 || rank[state] > rank[v.State]) {
			v.State, v.Node = state, node
		}
		return nil
	}); err != nil {
		return err
	}
	rows, err = s.DB.Query(ctx, `select w.volume, w.node, w.at from flotila.wants w join flotila.volumes v on v.name = w.volume
		where v.many and v.deleted_at is null and w.at > now() - make_interval(secs => $1) order by w.at desc`, wantTTL.Seconds())
	if err != nil {
		return err
	}
	var since time.Time
	_, err = pgx.ForEachRow(rows, []any{&name, &node, &since}, func() error {
		if v := at[name]; v != nil { // the one that waits longest
			v.WaitingNode, v.WaitingSince = node, since.UTC()
		}
		return nil
	})
	return err
}

// makeMany moves the record of the volume's holder to flotila.holders. Its
// mount goes on with the role it has.
func (s *Store) makeMany(ctx context.Context, volume string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var many bool
		err := tx.QueryRow(ctx, "select many from flotila.volumes where name = $1 and deleted_at is null for update", volume).Scan(&many)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && many {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "insert into flotila.holders (volume, node, state, role, pass, req) select name, node, state, role, pass, req from flotila.volumes where name = $1 and state <> 'free'", volume); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "update flotila.volumes set many = true, state = 'free', node = '', role = '', pass = '', req = '', want_node = '', rev = rev + 1 where name = $1", volume)
		return err
	})
}

// wanted lists the volumes of many holders that a node waits for.
func (s *Store) wanted(ctx context.Context) ([]record, error) {
	rows, err := s.DB.Query(ctx, `select name, label from flotila.volumes v where many and deleted_at is null
		and exists (select from flotila.wants w where w.volume = v.name and w.at > now() - make_interval(secs => $1))`, wantTTL.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (v record, err error) {
		err = r.Scan(&v.name, &v.label)
		return
	})
}

func (s *Store) grantMany(ctx context.Context, v record) error {
	several, serr := s.several(ctx, v.label)
	rows, err := s.DB.Query(ctx, "select node, req, fresh from flotila.wants where volume = $1 and at > now() - make_interval(secs => $2) order by at", v.name, wantTTL.Seconds())
	if err != nil {
		return err
	}
	wants, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (w want, err error) {
		err = r.Scan(&w.node, &w.req, &w.fresh)
		return
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range wants {
		errs = append(errs, s.grantOne(ctx, v.name, w, several, serr))
	}
	return errors.Join(errs...)
}

func (s *Store) grantOne(ctx context.Context, volume string, w want, several bool, unknown error) error {
	l, err := s.holders(ctx, s.DB, volume)
	if err != nil {
		return err
	}
	for _, h := range l {
		same := h.node == w.node
		switch {
		case h.state == "held" && !(same && w.fresh):
			down, err := s.Down(ctx, h.node)
			if err != nil {
				return err
			}
			if !down {
				if !same && several {
					continue
				}
				return unknown // in use there: the new instance waits
			}
		case h.state == "idle" && !same && several:
			continue
		}
		if err := s.fence(ctx, volume, h); err != nil {
			return err
		}
	}
	role, pass := volume+"."+random()[:12], random()
	granted := false
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// One grant of a volume at a time, and none beside flotila.take.
		var one int
		err := tx.QueryRow(ctx, "select 1 from flotila.volumes where name = $1 and many and deleted_at is null for update", volume).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return errChanged
		}
		if err != nil {
			return err
		}
		others, err := s.holders(ctx, tx, volume)
		if err != nil {
			return err
		}
		mounted := false
		for _, h := range others {
			if h.node == w.node || !several {
				return errChanged
			}
			mounted = mounted || h.state != "idle"
		}
		if mounted {
			// The first mount formats the volume; two at once would do it twice.
			if ok, err := formatted(ctx, tx, volume); err != nil || !ok {
				return err
			}
		} else if err := dropLocks(ctx, tx, volume); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "delete from flotila.wants where volume = $1 and node = $2 and req = $3", volume, w.node, w.req)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errChanged
		}
		for _, h := range others { // what it formatted belongs to its role
			if err := shareTables(ctx, tx, volume, h.role); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "create role "+ident(role)+" login password '"+pass+"' in role "+ident(volume)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "insert into flotila.holders (volume, node, state, role, pass, req) values ($1, $2, 'held', $3, $4, $5)", volume, w.node, role, pass, w.req)
		granted = err == nil
		s.step("grant")
		return err
	})
	if err == nil && granted {
		slog.Info("shared volume granted", "volume", volume, "node", w.node, "beside", len(l), "several", several)
	}
	return err
}

func formatted(ctx context.Context, tx pgx.Tx, volume string) (ok bool, err error) {
	if ok, err = tableExists(ctx, tx, volume, "jfs_setting"); err != nil || !ok {
		return false, err
	}
	err = tx.QueryRow(ctx, "select exists(select from "+ident(volume)+".jfs_setting where name = 'format')").Scan(&ok)
	return
}

// shareTables gives the tables a mount made to the volume's role, whose
// members all mounts are, itself too.
func shareTables(ctx context.Context, tx pgx.Tx, volume, role string) error {
	var owns bool
	if err := tx.QueryRow(ctx, "select exists(select from pg_tables where schemaname = $1 and tableowner = $2)", volume, role).Scan(&owns); err != nil || !owns {
		return err
	}
	// It waits for the mount's transactions; not for long, or they queue up.
	_, err := tx.Exec(ctx, "set local lock_timeout = '2s'; reassign owned by "+ident(role)+" to "+ident(volume))
	return err
}

// fence ends one holder's access for good and forgets it. It may be repeated.
func (s *Store) fence(ctx context.Context, volume string, h holder) error {
	// Of the state seen: a node may have taken it back meanwhile.
	tag, err := s.DB.Exec(ctx, "update flotila.holders set state = 'fencing' where volume = $1 and role = $2 and state = $3", volume, h.role, h.state)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errChanged
	}
	s.step("mark")
	if err := s.cutOff(ctx, record{name: volume, role: h.role}); err != nil {
		return err
	}
	s.step("cut")
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "select from flotila.volumes where name = $1 for update", volume); err != nil {
			return err
		}
		if err := dropRole(ctx, tx, volume, h.role); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "delete from flotila.holders where volume = $1 and role = $2", volume, h.role)
		return err
	})
	if err == nil {
		slog.Info("shared volume: a holder was cut off", "volume", volume, "node", h.node, "state", h.state)
	}
	return err
}

// detachMany: Detach of a volume of many holders.
func (s *Store) detachMany(ctx context.Context, volume, node string) error {
	l, err := s.holders(ctx, s.DB, volume)
	for _, h := range l {
		if node == "" || node == h.node {
			err = cmp.Or(err, s.fence(ctx, volume, h))
		}
	}
	return err
}

// FenceLost cuts off holders of shared-by-many volumes whose node is down,
// though nobody waits for them: the others go on without them.
func (s *Store) FenceLost(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, "select h.volume, h.node, h.state, h.role from flotila.holders h join flotila.volumes v on v.name = h.volume where v.deleted_at is null and h.state in ('held', 'fencing')")
	if err != nil {
		return err
	}
	type lost struct {
		volume string
		holder
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (h lost, err error) {
		err = r.Scan(&h.volume, &h.node, &h.state, &h.role)
		return
	})
	if err != nil {
		return err
	}
	down := map[string]bool{}
	var errs []error
	for _, h := range l {
		if h.state == "held" {
			d, asked := down[h.node]
			if !asked {
				if d, err = s.Down(ctx, h.node); err != nil {
					errs = append(errs, err)
				}
				down[h.node] = d && err == nil
			}
			if !down[h.node] {
				continue
			}
		}
		if err := s.fence(ctx, h.volume, h.holder); err != nil && !errors.Is(err, errChanged) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
