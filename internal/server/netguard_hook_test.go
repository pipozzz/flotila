package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/netguard"
)

// The tests' fakes (httptest, fake SMTP, the integration test's
// receivers) listen on 127.0.0.1: let loopback through the outbound guard
// in this package's tests. Tests of the refusals turn it off (strictNet).
func init() { netguard.AllowLoopbackForTests(true) }

// strictNet refuses loopback again for one test (the default outside tests).
func strictNet(t *testing.T) {
	prev := netguard.AllowLoopbackForTests(false)
	t.Cleanup(func() { netguard.AllowLoopbackForTests(prev) })
}
