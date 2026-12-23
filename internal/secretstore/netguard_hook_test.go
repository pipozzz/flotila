package secretstore_test

import "github.com/pipozzz/flotila/internal/netguard"

// The tests' fakes listen on 127.0.0.1: let loopback through the
// outbound guard (never outside tests).
func init() { netguard.AllowLoopbackForTests(true) }
