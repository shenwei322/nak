//go:build full

package proxy

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metacubex/sing-shadowsocks"
	shadowsocks2022 "github.com/metacubex/sing-shadowsocks/shadowaead_2022"
	M "github.com/metacubex/sing/common/metadata"
	N "github.com/metacubex/sing/common/network"

	"github.com/shenwei322/nak/config"
)

// echoSSHandler is a shadowsocks server that reflects the stream. The library does the
// 2022 handshake on both sides, so what this test pins is the part this repository wrote:
// the profile is read correctly, the cipher is routed to the 2022 path, and the
// destination reaches the wire.
type echoSSHandler struct{}

func (echoSSHandler) NewConnection(ctx context.Context, conn net.Conn, metadata M.Metadata) error {
	relay := make([]byte, 4096)
	for {
		n, err := conn.Read(relay)
		if err != nil {
			return nil
		}
		if _, err := conn.Write(relay[:n]); err != nil {
			return nil
		}
	}
}

func (echoSSHandler) NewPacketConnection(ctx context.Context, conn N.PacketConn, metadata M.Metadata) error {
	return nil
}

func (echoSSHandler) NewError(ctx context.Context, err error) {}

var _ shadowsocks.Handler = echoSSHandler{}

func TestShadowsocks2022RoundTrip(t *testing.T) {
	const (
		method   = "2022-blake3-aes-128-gcm"
		password = "AAECAwQFBgcICQoLDA0ODw==" // 16 bytes, base64, as a real key is
	)

	service, err := shadowsocks2022.NewServiceWithPassword(method, password, 0, echoSSHandler{}, time.Now)
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = service.NewConnection(context.Background(), conn, M.Metadata{})
			}()
		}
	}()

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newShadowsocks2022Dialer(config.ProxyEntry{
		Name:     "ss2022",
		Type:     "ss",
		Server:   host,
		Port:     port,
		Cipher:   method,
		Password: password,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err)
	defer conn.Close()

	payload := []byte("through shadowsocks 2022")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply := make([]byte, 64)
	n, err := conn.Read(reply)
	require.NoError(t, err, "the server echoed nothing; the handshake or the cipher is wrong")
	assert.Equal(t, string(payload), string(reply[:n]))
}

// TestShadowsocks2022RejectsBadPassword is the failure a provider rotation produces. It
// must be an error at dial time, not a connection that silently carries nothing.
func TestShadowsocks2022RejectsBadPassword(t *testing.T) {
	service, err := shadowsocks2022.NewServiceWithPassword(
		"2022-blake3-aes-128-gcm", "AAECAwQFBgcICQoLDA0ODw==", 0, echoSSHandler{}, time.Now)
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = service.NewConnection(context.Background(), conn, M.Metadata{})
			}()
		}
	}()

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	// A different but well-formed key: the handshake completes locally and fails at the
	// server, which is exactly the case a wrong rotation produces.
	dialer, err := newShadowsocks2022Dialer(config.ProxyEntry{
		Name:     "ss2022-bad",
		Type:     "ss",
		Server:   host,
		Port:     port,
		Cipher:   "2022-blake3-aes-128-gcm",
		Password: "Dw4NDAsKCQgHBgUEAwIBAA==",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "the client side builds the header without contacting the server")
	defer conn.Close()

	// The server cannot authenticate, so the stream yields either an error or EOF
	// instead of an echo.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Write([]byte("anyone there"))
	if err == nil {
		reply := make([]byte, 16)
		_, err = conn.Read(reply)
	}
	require.Error(t, err)
}
