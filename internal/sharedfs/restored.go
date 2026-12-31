package sharedfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A database restored from a backup knows holders, sign-ins and counters of
// back then, while nodes may still have mounts from after it. storage-init
// (deploy/storage-server.sh) lets nobody in and leaves a comment on the
// database; Restored ends all of it, once.

// chunkGap: block names given out since the backup must not come again: the
// nodes' caches and the bucket still have those blocks.
const chunkGap = 100_000_000

// ErrNotRestored: the servers still run the database from before.
var ErrNotRestored = errors.New("the database servers have not restored the backup yet")

// ErrEmpty: the servers were made new, with nothing on them.
var ErrEmpty = errors.New("the metadata database is empty: its servers were made new. Restore the metadata from its backup")

// There says whether this database was ever set up (ErrEmpty when not).
func (s *Store) There(ctx context.Context) error {
	there, err := tableExists(ctx, s.DB, "flotila", "volumes")
	if err == nil && !there {
		err = ErrEmpty
	}
	return err
}

// Restored makes a database restored for setup usable: no node holds a volume
// or can sign in. It may be repeated.
func (s *Store) Restored(ctx context.Context, setup string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(7261001)"); err != nil {
			return err
		}
		var mark, db string
		if err := tx.QueryRow(ctx, "select datname, coalesce(shobj_description(oid, 'pg_database'), '') from pg_database where datname = current_database()").Scan(&db, &mark); err != nil {
			return err
		}
		switch mark {
		case "ready " + setup:
			return nil
		case "restored " + setup:
		default:
			return ErrNotRestored
		}
		there, err := tableExists(ctx, tx, "flotila", "volumes")
		if err != nil {
			return err
		}
		if there { // else a backup from before the first use
			if err := forgetHolders(ctx, tx); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "comment on database "+ident(db)+" is 'ready "+setup+"'"); err == nil {
			slog.Info("shared storage: the restored metadata is ready", "setup", setup)
		}
		return err
	})
}

func forgetHolders(ctx context.Context, tx pgx.Tx) error {
	names := func(q string) ([]string, error) {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[string])
	}
	vols, err := names("select name from flotila.volumes")
	if err != nil {
		return err
	}
	// Mounts sign in as <volume>.<something>.
	roles, err := names("select r.rolname from pg_roles r join flotila.volumes v on r.rolname like replace(v.name, '_', '\\_') || '.%'")
	if err != nil {
		return err
	}
	for _, r := range roles {
		v, _, _ := strings.Cut(r, ".")
		if err := dropRole(ctx, tx, v, r); err != nil {
			return fmt.Errorf("role %s: %w", r, err)
		}
	}
	nodes, err := names("select role from flotila.nodes")
	if err != nil {
		return err
	}
	for _, r := range nodes {
		if _, err := tx.Exec(ctx, "drop role if exists "+ident(r)); err != nil {
			return err
		}
	}
	// Tables of a later version are not in an old backup; Init adds them.
	for _, t := range []string{"nodes", "holders", "wants"} {
		if there, err := tableExists(ctx, tx, "flotila", t); err != nil {
			return err
		} else if there {
			if _, err := tx.Exec(ctx, "delete from flotila."+t); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `update flotila.volumes set state = 'free', node = '', role = '', pass = '', req = '', ro_pass = '', rev = rev + 1,
		want_node = '', want_req = '', want_fresh = false`); err != nil {
		return err
	}
	for _, v := range vols {
		if err := dropLocks(ctx, tx, v); err != nil {
			return err
		}
		if there, err := tableExists(ctx, tx, v, "jfs_counter"); err != nil {
			return err
		} else if there {
			if _, err := tx.Exec(ctx, "update "+ident(v)+".jfs_counter set value = value + $1 where name = 'nextChunk'", int64(chunkGap)); err != nil {
				return err
			}
		}
	}
	return nil
}
