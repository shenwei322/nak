//go:build full

package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hysserver "github.com/apernet/hysteria/core/v2/server"

	"github.com/shenwei322/nak/config"
)

// The server here comes from github.com/apernet/hysteria/core/v2/server — the other half
// of the same library, written by the hysteria project rather than by this repository.
// That is what makes this a 真对端 test rather than two stubs agreeing with each other.
//
// Not covered: salamander obfuscation, bandwidth negotiation outcomes, fast-open. The
// dialer does not implement the first, and the other two have nothing asserted here.

const hysteria2Password = "hysteria-test-password"

type staticAuthenticator struct{ password string }

func (a staticAuthenticator) Authenticate(_ net.Addr, auth string, _ uint64) (bool, string) {
	if auth == a.password {
		return true, "nak-test"
	}
	return false, ""
}

// echoOutbound sends every request to one TCP address regardless of what the client asked
// for. Honouring the destination would need a second listener and would exercise nothing
// the tunnel does not already exercise.
type echoOutbound struct{ target string }

func (o echoOutbound) TCP(string) (net.Conn, error) {
	return net.Dial("tcp", o.target)
}

func (o echoOutbound) UDP(string) (hysserver.UDPConn, error) {
	return nil, errors.New("udp is out of scope for this test")
}

func (o echoOutbound) CheckUDP(string) error {
	return errors.New("udp is out of scope for this test")
}

func startHysteria2Server(t *testing.T, password string) (string, func()) {
	t.Helper()

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			incoming, acceptErr := echo.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(incoming)
		}
	}()

	server, err := hysserver.NewServer(&hysserver.Config{
		TLSConfig: hysserver.TLSConfig{
			Certificates: []tls.Certificate{selfSignedTLS(t)},
		},
		Conn:          conn,
		Authenticator: staticAuthenticator{password: password},
		Outbound:      echoOutbound{target: echo.Addr().String()},
	})
	require.NoError(t, err)

	served := make(chan error, 1)
	go func() { served <- server.Serve() }()

	cleanup := func() {
		_ = server.Close()
		_ = conn.Close()
		_ = echo.Close()
	}
	return conn.LocalAddr().String(), cleanup
}

func TestHysteria2RequiresServerPortPassword(t *testing.T) {
	cases := map[string]config.ProxyEntry{
		"no server":   {Name: "h", Type: "hysteria2", Port: 443, Password: "p"},
		"no port":     {Name: "h", Type: "hysteria2", Server: "1.2.3.4", Password: "p"},
		"no password": {Name: "h", Type: "hysteria2", Server: "1.2.3.4", Port: 443},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newHysteria2Dialer(entry)
			require.Error(t, err)
		})
	}
}

func TestHysteria2CarriesBytes(t *testing.T) {
	addr, cleanup := startHysteria2Server(t, hysteria2Password)
	defer cleanup()

	host, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newHysteria2Dialer(config.ProxyEntry{
		Name: "hy-a", Type: "hysteria2",
		Server: host, Port: port,
		Password:       hysteria2Password,
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "the handshake with a real hysteria2 server has to succeed")
	defer conn.Close()

	payload := []byte("through hysteria2")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reply := make([]byte, len(payload))
	_, err = io.ReadFull(conn, reply)
	require.NoError(t, err, "the relay never carried the echo back")
	assert.Equal(t, string(payload), string(reply))
}

func TestHysteria2RejectsWrongPassword(t *testing.T) {
	addr, cleanup := startHysteria2Server(t, hysteria2Password)
	defer cleanup()

	host, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newHysteria2Dialer(config.ProxyEntry{
		Name: "hy-bad", Type: "hysteria2",
		Server: host, Port: port,
		Password:       "not-the-password",
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err = dialer.DialContext(ctx, "example.com:443")
	assert.Error(t, err, "a rejected password has to surface as an error, not as a live tunnel")
}
