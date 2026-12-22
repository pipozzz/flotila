package edgedns

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Managed records of app domains (server/manageddns.go): unlike the edge
// names, whose A records flotila owns outright, an app domain's name may
// hold records someone else made. flotila only ever changes the records it
// created itself (the caller keeps their list), and changes nothing on a
// name that has any other A record.

// AppNote is the comment of the records flotila makes for app domains.
const AppNote = "managed by flotila (app domain)"

// ForeignError: name has A records flotila did not create.
type ForeignError struct {
	Name      string
	Addresses []string
}

func (e *ForeignError) Error() string {
	return fmt.Sprintf("%s already has A records flotila did not create (%s): flotila does not touch them; remove them at the DNS provider to let flotila manage the name",
		e.Name, strings.Join(e.Addresses, ", "))
}

// same: r is one of owned (the same record ID and address).
func same(owned []Record, r Record) bool {
	return slices.ContainsFunc(owned, func(o Record) bool { return o.ID == r.ID && o.Content == r.Content })
}

// Split sorts records into flotila's (in owned) and the others.
func Split(records, owned []Record) (mine, foreign []Record) {
	for _, r := range records {
		if same(owned, r) {
			mine = append(mine, r)
		} else {
			foreign = append(foreign, r)
		}
	}
	return mine, foreign
}

// ManagedResult is what Reconcile did.
type ManagedResult struct {
	Owned   []Record // flotila's records of the name in DNS now
	Added   []string
	Removed []string
}

// Reconcile moves the A records of name that flotila created (owned) to
// the addresses want, adding before removing. With any other A record on
// the name it changes nothing and answers a *ForeignError (Owned: those of
// flotila's still there). An empty want changes nothing. On an error the
// result still lists what was done and what is owned now (as far as
// known).
func Reconcile(ctx context.Context, p Provider, z Zone, name string, owned []Record, want []string, ttl int) (ManagedResult, error) {
	recs, err := p.Records(ctx, z, name)
	if err != nil {
		return ManagedResult{Owned: owned}, err
	}
	mine, foreign := Split(recs, owned)
	res := ManagedResult{Owned: mine}
	if len(foreign) > 0 {
		return res, &ForeignError{Name: name, Addresses: Addresses(foreign)}
	}
	if len(want) == 0 {
		return res, nil
	}
	add, remove := Diff(mine, want)
	if len(add) == 0 && len(remove) == 0 {
		return res, nil
	}
	var errs []error
	for _, ip := range add {
		if err := p.Create(ctx, z, name, ip, ttl); err != nil {
			errs = append(errs, fmt.Errorf("add %s: %w", ip, err))
			if RateLimited(err) || Unauthorized(err) {
				break
			}
			continue
		}
		res.Added = append(res.Added, ip)
	}
	// Add before removing (the name is never left empty), and remove only
	// when every address was added.
	if len(errs) == 0 {
		for _, r := range remove {
			if err := p.Delete(ctx, z, name, r); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", r.Content, err))
				if RateLimited(err) || Unauthorized(err) {
					break
				}
				continue
			}
			res.Removed = append(res.Removed, r.Content)
		}
	}
	// The new records' IDs: those listed now that were not before, with an
	// address just added.
	after, err := p.Records(ctx, z, name)
	if err != nil {
		// Unknown IDs: keep the old ones still meant to be there; the
		// next pass sees new ones as foreign, so say so.
		res.Owned = slices.DeleteFunc(slices.Clone(mine), func(r Record) bool { return slices.Contains(res.Removed, r.Content) })
		return res, errors.Join(append(errs, fmt.Errorf("listing the records after the change: %w", err))...)
	}
	res.Owned = nil
	for _, r := range after {
		if same(mine, r) || (!slices.ContainsFunc(recs, func(o Record) bool { return o.ID == r.ID }) && slices.Contains(res.Added, r.Content)) {
			res.Owned = append(res.Owned, r)
		}
	}
	return res, errors.Join(errs...)
}

// RemoveOwned deletes the records of name that flotila created (owned)
// and are still there, never another one. It answers those it could not
// delete (nil: none left).
func RemoveOwned(ctx context.Context, p Provider, z Zone, name string, owned []Record) ([]Record, error) {
	recs, err := p.Records(ctx, z, name)
	if err != nil {
		return owned, err
	}
	mine, _ := Split(recs, owned)
	var left []Record
	var errs []error
	for i, r := range mine {
		if err := p.Delete(ctx, z, name, r); err != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", r.Content, err))
			if RateLimited(err) || Unauthorized(err) {
				left = append(left, mine[i:]...)
				break
			}
			left = append(left, r)
		}
	}
	return left, errors.Join(errs...)
}
