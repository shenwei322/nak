//go:build full && with_quic

package proxy

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sbadapter "github.com/sagernet/sing-box/adapter"
	sbtls "github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/transport/v2rayquic"
	"github.com/sagernet/sing/common/json/badoption"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"

	"github.com/shenwei322/nak/config"
)

// The server here is sing-box's own v2rayquic server, so the ALPN, the stream-per-connection
// mapping and the absence of extra framing are checked against the implementation that
// defines them. A client that got any of that wrong fails the handshake or the first read
// rather than appearing to work against a stub.
//
// Not covered: connection reuse across streams (the dialer keeps one connection and opens a
// stream per proxy connection, but nothing here asserts the count), 0-RTT, and datagrams.

const quicTestALPN = "h3"

// quicEchoHandler is the sing-box side: it is handed one connection per QUIC stream.
type quicEchoHandler struct {
	accepted chan struct{}
}

func (h *quicEchoHandler) NewConnectionEx(ctx context.Context, conn net.Conn, source M.Socksaddr, destination M.Socksaddr, onClose N.CloseHandlerFunc) {
	go func() {
		defer conn.Close()
		if onClose != nil {
			defer onClose(nil)
		}
		select {
		case h.accepted <- struct{}{}:
		default:
		}
		_, _ = io.Copy(conn, conn)
	}()
}

func startSingBoxQUIC(t *testing.T) (int, *quicEchoHandler, func()) {
	t.Helper()

	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	port := packetConn.LocalAddr().(*net.UDPAddr).Port

	// sing-box resolves its services out of the context; without a registry it panics on the
	// first lookup rather than returning an error, so the same context feeds both the TLS
	// server and the transport.
	serverCtx := service.ContextWithDefaultRegistry(context.Background())

	// sing-box takes the key pair as PEM text, so the certificate this repository already
	// generates for its own servers is re-encoded rather than a second one being made.
	certPEM, keyPEM := selfSignedPEM(t)

	serverTLS, err := sbtls.NewServerWithOptions(sbtls.ServerOptions{
		Context: serverCtx,
		Logger:  logger.NOP(),
		Options: option.InboundTLSOptions{
			Enabled:     true,
			ServerName:  "localhost",
			ALPN:        []string{quicTestALPN},
			Certificate: badoption.Listable[string]{certPEM},
			Key:         badoption.Listable[string]{keyPEM},
		},
	})
	require.NoError(t, err)
	require.NoError(t, serverTLS.Start())

	handler := &quicEchoHandler{accepted: make(chan struct{}, 8)}

	server, err := v2rayquic.NewServer(serverCtx, logger.NOP(),
		option.V2RayQUICOptions{}, serverTLS, handler)
	require.NoError(t, err)

	require.NoError(t, server.(sbadapter.V2RayServerTransport).ServePacket(packetConn))

	return port, handler, func() {
		_ = server.Close()
		_ = packetConn.Close()
	}
}

func TestQUICRequiresServerAndPort(t *testing.T) {
	cases := map[string]config.ProxyEntry{
		"no server": {Name: "q", Type: "vless", Port: 443},
		"no port":   {Name: "q", Type: "vless", Server: "1.2.3.4"},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newQUICDialer(entry)
			require.Error(t, err)
		})
	}
}

// TestQUICDefaultsToH3 pins the ALPN default. A profile that names no ALPN has to offer what
// sing-box and mihomo answer on; offering something else fails the handshake with a message
// that does not mention ALPN at all.
func TestQUICDefaultsToH3(t *testing.T) {
	dialer, err := newQUICDialer(config.ProxyEntry{
		Name: "q", Type: "vless", Server: "1.2.3.4", Port: 443,
		Network: "quic",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"h3"}, dialer.(*quicDialer).alpn)

	explicit, err := newQUICDialer(config.ProxyEntry{
		Name: "q", Type: "vless", Server: "1.2.3.4", Port: 443,
		Network: "quic", ALPN: []string{"h3", "sm"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"h3", "sm"}, explicit.(*quicDialer).alpn,
		"an explicit ALPN list has to survive")
}

func TestQUICCarriesBytesThroughSingBox(t *testing.T) {
	port, handler, cleanup := startSingBoxQUIC(t)
	defer cleanup()

	// No ALPN in the profile: the dialer has to offer h3 by itself, which is the whole point
	// of the default.
	dialer, err := newQUICDialer(config.ProxyEntry{
		Name: "quic-a", Type: "vless", Server: "127.0.0.1", Port: port,
		Network:        "quic",
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "the QUIC handshake against sing-box has to succeed")
	defer conn.Close()

	select {
	case <-handler.accepted:
	case <-time.After(10 * time.Second):
		require.Fail(t, "sing-box never accepted a stream")
	}

	// The server echoes whatever arrives, so the destination this dialer wrote comes back
	// first. Read it before asserting on the payload.
	destination := make([]byte, len("example.com:443"))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = io.ReadFull(conn, destination)
	require.NoError(t, err, "the stream never carried the destination back")
	assert.Equal(t, "example.com:443", string(destination))

	payload := []byte("through quic")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	reply := make([]byte, len(payload))
	_, err = io.ReadFull(conn, reply)
	require.NoError(t, err, "the stream never carried the echo back")
	assert.Equal(t, string(payload), string(reply))
}

// TestQUICReusesOneConnectionForManyStreams is the reason this transport keeps a connection
// instead of dialing per proxy connection: opening a QUIC connection costs a handshake, and
// a profile with many short requests would pay it every time.
func TestQUICReusesOneConnectionForManyStreams(t *testing.T) {
	port, _, cleanup := startSingBoxQUIC(t)
	defer cleanup()

	dialer, err := newQUICDialer(config.ProxyEntry{
		Name: "quic-b", Type: "vless", Server: "127.0.0.1", Port: port,
		Network:        "quic",
		ALPN:           []string{quicTestALPN},
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	underlying := dialer.(*quicDialer)

	first, err := dialer.DialContext(ctx, "a.example:80")
	require.NoError(t, err)
	defer first.Close()

	underlying.mu.Lock()
	afterFirst := underlying.conn
	underlying.mu.Unlock()
	require.NotNil(t, afterFirst)

	second, err := dialer.DialContext(ctx, "b.example:80")
	require.NoError(t, err)
	defer second.Close()

	underlying.mu.Lock()
	afterSecond := underlying.conn
	underlying.mu.Unlock()

	assert.Same(t, afterFirst, afterSecond,
		"the second dial replaced the connection instead of opening another stream on it")
}
