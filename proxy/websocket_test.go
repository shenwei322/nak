package proxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// echoUpgrader accepts a WebSocket connection and echoes binary frames back. It
// records the request so tests can assert the path and Host the profile declared.
func newEchoWebSocketServer(t *testing.T, seen *http.Request) *httptest.Server {
	t.Helper()

	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r.Clone(context.Background())
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			messageType, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(messageType, payload); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// TestWebSocketTransportRoundTrips proves the adapter turns a WebSocket into a
// usable byte stream: what is written must come back unchanged.
func TestWebSocketTransportRoundTrips(t *testing.T) {
	server := newEchoWebSocketServer(t, nil)

	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	entry := config.ProxyEntry{
		Name:    "ws-node",
		Type:    "vless",
		Server:  host,
		Port:    port,
		Network: "ws",
		WSOpts:  &config.WSOptions{Path: "/newlogin/login.do"},
	}

	conn, err := dialWebSocket(context.Background(), entry, nil)
	require.NoError(t, err)
	defer conn.Close()

	payload := []byte("hello through websocket")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	received := make([]byte, len(payload))
	_, err = io.ReadFull(conn, received)
	require.NoError(t, err)
	assert.Equal(t, payload, received)
}

// TestWebSocketTransportSendsDeclaredPathAndHost proves the profile's path and Host
// header reach the server. A CDN-fronted node routes on both, so using the dial
// address instead makes the node fail.
func TestWebSocketTransportSendsDeclaredPathAndHost(t *testing.T) {
	var seen http.Request
	server := newEchoWebSocketServer(t, &seen)

	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	entry := config.ProxyEntry{
		Name:    "ws-node",
		Type:    "vless",
		Server:  host,
		Port:    port,
		Network: "ws",
		WSOpts: &config.WSOptions{
			Path:    "/newlogin/login.do",
			Headers: map[string]string{"Host": "mms-static-edio-e.oppocdn.sbs"},
		},
	}

	conn, err := dialWebSocket(context.Background(), entry, nil)
	require.NoError(t, err)
	_ = conn.Close()

	assert.Equal(t, "/newlogin/login.do", seen.URL.Path)
	assert.Equal(t, "mms-static-edio-e.oppocdn.sbs", seen.Host)
}

// TestWebSocketTransportRejectsBadStatus proves a non-upgrade response is reported
// with its status, because that is how a CDN rejection shows up.
func TestWebSocketTransportRejectsBadStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	entry := config.ProxyEntry{Name: "ws-node", Type: "vless", Server: host, Port: port, Network: "ws"}

	_, err = dialWebSocket(context.Background(), entry, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")
}

// TestVLESSDialerUsesWebSocketWhenDeclared proves the node's transport setting is
// honoured instead of always dialing plain TLS.
func TestVLESSDialerUsesWebSocketWhenDeclared(t *testing.T) {
	server := newEchoWebSocketServer(t, nil)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newVLESSDialer(config.ProxyEntry{
		Name:    "ws-node",
		Type:    "vless",
		Server:  host,
		Port:    port,
		UUID:    "11111111-2222-3333-4444-555555555555",
		Network: "ws",
		WSOpts:  &config.WSOptions{Path: "/ws"},
	})
	require.NoError(t, err)

	// The transport must be a WebSocket-backed stream, not a bare socket.
	vless := dialer.(*vlessDialer)
	transport, err := dialNodeTransport(context.Background(), vless.entry, vless.tlsClient)
	require.NoError(t, err)
	defer transport.Close()
	assert.IsType(t, &wsConn{}, transport)
}

// TestTLSServerNamePrefersServernameThenSNI covers the two spellings providers use.
// Falling back to the dial address would break every CDN-fronted node.
func TestTLSServerNamePrefersServernameThenSNI(t *testing.T) {
	cases := []struct {
		entry config.ProxyEntry
		want  string
	}{
		{entry: config.ProxyEntry{Server: "1.2.3.4", ServerName: "a.example", SNI: "b.example"}, want: "a.example"},
		{entry: config.ProxyEntry{Server: "1.2.3.4", SNI: "b.example"}, want: "b.example"},
		{entry: config.ProxyEntry{Server: "1.2.3.4"}, want: "1.2.3.4"},
	}
	for _, testCase := range cases {
		assert.Equal(t, testCase.want, testCase.entry.TLSServerName())
	}
}

// TestWebSocketPathDefaultsToRoot covers a node that declares ws without a path.
func TestWebSocketPathDefaultsToRoot(t *testing.T) {
	assert.Equal(t, "/", config.ProxyEntry{}.WebSocketPath())
	assert.Equal(t, "/x", config.ProxyEntry{WSOpts: &config.WSOptions{Path: "x"}}.WebSocketPath())
	assert.Equal(t, "/x", config.ProxyEntry{WSOpts: &config.WSOptions{Path: "/x"}}.WebSocketPath())
}
