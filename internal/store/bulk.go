package store

import (
	"sync"

	"github.com/pipozzz/flotila/internal/app"
)

// bulkReads is how many variable reads a list sends at once: a fleet of
// hundreds of apps answers in a few round trips instead of one each, without
// flooding the Nomad servers.
const bulkReads = 8

// each runs f(i) for i in [0, n) on up to bulkReads goroutines.
func each(n int, f func(i int)) {
	if n <= 1 {
		for i := range n {
			f(i)
		}
		return
	}
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(n, bulkReads) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				f(i)
			}
		}()
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

// GetSpecs reads the specs of the apps ids like GetSpec (no env, no file
// contents), in the order of ids; an app that cannot be read is nil.
func (s *Store) GetSpecs(ids []string) []*app.App {
	out := make([]*app.App, len(ids))
	each(len(ids), func(i int) {
		if a, err := s.GetSpec(ids[i]); err == nil {
			out[i] = a
		}
	})
	return out
}

// GetDBs reads the database records ids like GetDB, in the order of ids; a
// database that cannot be read is nil.
func (s *Store) GetDBs(ids []string) []*app.Database {
	out := make([]*app.Database, len(ids))
	each(len(ids), func(i int) {
		if d, err := s.GetDB(ids[i]); err == nil {
			out[i] = d
		}
	})
	return out
}
