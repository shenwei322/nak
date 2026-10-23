package control

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
)

// testLogger discards log output so test runs stay readable. It implements the
// full logger surface region.Manager expects.
type testLogger struct{}

func (testLogger) Debug(string, ...any) {}
func (testLogger) Info(string, ...any)  {}
func (testLogger) Warn(string, ...any)  {}

// stubDialer satisfies proxy.Dialer without opening a socket.
type stubDialer struct {
	name string
}

func (d *stubDialer) Name() string { return d.name }

func (d *stubDialer) DialContext(_ context.Context, _ string) (net.Conn, error) {
	return nil, net.ErrClosed
}

// forwardingDialer returns a real connection to a local server, so a health check
// can complete a genuine request through it.
type forwardingDialer struct {
	addr string
}

func (d *forwardingDialer) Name() string { return "node-a" }

func (d *forwardingDialer) DialContext(ctx context.Context, _ string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", d.addr)
}

// decodeBody reads a JSON response body into target.
func decodeResponse(recorder *httptest.ResponseRecorder, target any) error {
	return json.Unmarshal(recorder.Body.Bytes(), target)
}
