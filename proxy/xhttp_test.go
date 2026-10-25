//go:build full

package proxy

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/splithttp"
	"github.com/xtls/xray-core/transport/internet/stat"

	"github.com/shenwei322/nak/config"
)

// The server here is Xray's own ListenXH, so the wire format this client produces is
// checked against the implementation that defines it. Getting packet-up wrong — a sequence
// that starts at the wrong number, a session id the server cannot key on, a POST the server
// treats as a download — shows up as a failed assertion rather than as two stubs agreeing.
//
// Not covered: stream-one and stream-up modes, the header and cookie placements for
// payload or session, and padding. The client refuses those by name; the tests below check
// that it refuses rather than silently connecting.

const xhttpTestPath = "/sh"

// startXrayXHTTP brings up ListenXH and echoes whatever arrives on each connection.
func startXrayXHTTP(t *testing.T) (int, func()) {
	t.Helper()

	// PickPort would collide with a parallel test on this host; binding :0 and reading the
	// address back is the same thing without the race.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := probe.Addr().(*net.TCPAddr).Port
	require.NoError(t, probe.Close())

	listener, err := splithttp.ListenXH(context.Background(), xnet.LocalHostIP,
		xnet.Port(port), &internet.MemoryStreamConfig{
			ProtocolName:     "splithttp",
			ProtocolSettings: &splithttp.Config{Path: xhttpTestPath},
		}, func(conn stat.Connection) {
			go func(c stat.Connection) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		})
	require.NoError(t, err)

	return port, func() { _ = listener.Close() }
}

// TestXHTTPReferenceClientWorks establishes that the server itself is usable: if Xray's
// own dialer cannot connect to Xray's own listener, the failure is in the fixture and not
// in this client.
func TestXHTTPReferenceClientWorks(t *testing.T) {
	port, cleanup := startXrayXHTTP(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := splithttp.Dial(ctx, xnet.TCPDestination(xnet.DomainAddress("127.0.0.1"), xnet.Port(port)),
		&internet.MemoryStreamConfig{
			ProtocolName:     "splithttp",
			ProtocolSettings: &splithttp.Config{Path: xhttpTestPath},
		})
	require.NoError(t, err, "the reference dialer has to reach the reference listener")
	defer conn.Close()

	_, err = conn.Write([]byte("reference"))
	require.NoError(t, err)
}

func TestXHTTPRoundTripThroughXray(t *testing.T) {
	port, cleanup := startXrayXHTTP(t)
	defer cleanup()

	dialer, err := newXHTTPDialer(config.ProxyEntry{
		Name: "xhttp-a", Type: "vless", Server: "127.0.0.1", Port: port,
		Network:   "xhttp",
		XHTTPOpts: &config.XHTTPOptions{Path: xhttpTestPath},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "the download stream has to be accepted by Xray's handler")
	defer conn.Close()

	// ListenXH hands back a bare stream: it does not read a destination, so the address this
	// dialer wrote is simply the first thing the echo sends back. Read it before asserting on
	// the payload.
	destination := make([]byte, len("example.com:443"))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = io.ReadFull(conn, destination)
	require.NoError(t, err, "the download stream never carried the destination back")
	assert.Equal(t, "example.com:443", string(destination))

	payload := []byte("through xhttp")
	_, err = conn.Write(payload)
	require.NoError(t, err, "the upload POST has to be accepted")

	reply := make([]byte, len(payload))
	_, err = io.ReadFull(conn, reply)
	require.NoError(t, err, "the download stream never carried the echo back")
	assert.Equal(t, string(payload), string(reply))
}

// TestXHTTPRefusesUnimplementedShapes is the check that keeps a profile from being
// mistranslated. Xray has six modes and three placements; this client has one of each. A
// client that ignored the setting would connect to some servers and then behave differently
// from what the operator wrote, which is worse than not connecting.
func TestXHTTPRefusesUnimplementedShapes(t *testing.T) {
	cases := map[string]config.XHTTPOptions{
		"stream-one":  {Path: "/sh", Mode: "stream-one"},
		"stream-up":   {Path: "/sh", Mode: "stream-up"},
		"header data": {Path: "/sh", UplinkDataPlacement: "header"},
		"cookie data": {Path: "/sh", UplinkDataPlacement: "cookie"},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newXHTTPDialer(config.ProxyEntry{
				Name: "xhttp-b", Type: "vless", Server: "127.0.0.1", Port: 443,
				Network: "xhttp", XHTTPOpts: &opts,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "xhttp")
		})
	}
}

// TestXHTTPAcceptsAutoAndPacketUp keeps the two spellings that mean the implemented shape
// from being refused.
func TestXHTTPAcceptsAutoAndPacketUp(t *testing.T) {
	for _, mode := range []string{"", "auto", "packet-up", "PACKET-UP"} {
		t.Run(mode, func(t *testing.T) {
			_, err := newXHTTPDialer(config.ProxyEntry{
				Name: "xhttp-c", Type: "vless", Server: "127.0.0.1", Port: 443,
				Network:   "xhttp",
				XHTTPOpts: &config.XHTTPOptions{Path: "/sh", Mode: mode},
			})
			require.NoError(t, err)
		})
	}
}
