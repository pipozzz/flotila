package store

import "time"

// TakeScaleQueuesLease is the lease of the loop that reads the queue
// depths services autoscale on (server/scalequeues.go).
func (s *Store) TakeScaleQueuesLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/autoscale-queues-lease", owner, now, until)
}
