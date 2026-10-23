package proxy

import (
	"context"
	"net"
)

// testLogger discards log output so test runs stay readable.
type testLogger struct{}

func (testLogger) Debug(string, ...any) {}
func (testLogger) Warn(string, ...any)  {}

// stubDialer satisfies Dialer without opening a socket.
type stubDialer struct {
	name string
}

func (d *stubDialer) Name() string { return d.name }

func (d *stubDialer) DialContext(_ context.Context, _ string) (net.Conn, error) {
	return nil, net.ErrClosed
}
