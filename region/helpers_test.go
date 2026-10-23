package region

import (
	"context"
	"net"
	"testing"

	"github.com/QuantumNous/nak/proxy"
)

// testLogger discards log output so test runs stay readable.
type testLogger struct{}

func (testLogger) Debug(string, ...any) {}
func (testLogger) Info(string, ...any)  {}
func (testLogger) Warn(string, ...any)  {}

// stubDialer satisfies proxy.Dialer without opening a socket, so region tests can
// assert selection and membership logic without a live upstream.
type stubDialer struct {
	name string
}

func (d *stubDialer) Name() string { return d.name }

func (d *stubDialer) DialContext(_ context.Context, _ string) (net.Conn, error) {
	return nil, net.ErrClosed
}

// newTestRegistry builds a registry holding the named nodes.
func newTestRegistry(t *testing.T, names ...string) *proxy.Registry {
	t.Helper()

	registry := proxy.NewRegistry()
	dialers := make([]proxy.Dialer, 0, len(names))
	for _, name := range names {
		dialers = append(dialers, &stubDialer{name: name})
	}
	registry.Add(dialers)
	return registry
}
