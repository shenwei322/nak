//go:build full

package proxy

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"anytls/proxy/padding"
	"anytls/proxy/session"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// The server here is NewServerSession from the anytls project, not a server written in
// this repository, so a successful round trip is evidence of interoperability rather than
// of self-consistency.
//
// What the test does not cover: padding behaviour beyond the default factory, session
// reuse across streams, and UDP (which the dialer does not offer).

const anytlsPassword = "anytls-test-password"

// anytlsServerOnce accepts one TLS connection, reads the authentication block, then hands
// the connection to the library's server session. Echoing happens per stream.
func anytlsServerOnce(t *testing.T, listener net.Listener, password string, received chan<- string) {
	t.Helper()

	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()

	tlsConn, ok := conn.(*tls.Conn)
	if ok {
		if err := tlsConn.Handshake(); err != nil {
			t.Errorf("server handshake: %v", err)
			return
		}
	}

	// Authentication: sha256(password) then a big-endian uint16 padding length and that
	// many padding bytes.
	digest := sha256.Sum256([]byte(password))
	got := make([]byte, 32)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Errorf("read auth digest: %v", err)
		return
	}
	if string(got) != string(digest[:]) {
		t.Errorf("auth digest does not match the configured password")
		return
	}
	paddingLen := make([]byte, 2)
	if _, err := io.ReadFull(conn, paddingLen); err != nil {
		t.Errorf("read padding length: %v", err)
		return
	}
	if n := int(paddingLen[0])<<8 | int(paddingLen[1]); n > 0 {
		if _, err := io.ReadFull(conn, make([]byte, n)); err != nil {
			t.Errorf("read padding: %v", err)
			return
		}
	}

	serverSession := session.NewServerSession(conn, func(stream *session.Stream) {
		destination, readErr := M.SocksaddrSerializer.ReadAddrPort(stream)
		if readErr != nil {
			t.Errorf("read destination: %v", readErr)
			stream.Close()
			return
		}
		received <- destination.String()

		// Echo whatever the client writes.
		buffer := make([]byte, 1<<14)
		for {
			n, readErr := stream.Read(buffer)
			if n > 0 {
				if _, writeErr := stream.Write(buffer[:n]); writeErr != nil {
					break
				}
			}
			if readErr != nil {
				break
			}
		}
		stream.Close()
	}, &padding.DefaultPaddingFactory)
	serverSession.Run()
}

func startAnyTLSServer(t *testing.T, password string) (string, func(), chan string) {
	t.Helper()

	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{selfSignedTLS(t)},
	})
	require.NoError(t, err)

	received := make(chan string, 4)
	go func() {
		for {
			anytlsServerOnce(t, listener, password, received)
			if listener == nil {
				return
			}
		}
	}()

	return listener.Addr().String(), func() { _ = listener.Close() }, received
}

func TestAnyTLSRequiresServerPortPassword(t *testing.T) {
	cases := map[string]config.ProxyEntry{
		"no server":   {Name: "a", Type: "anytls", Port: 443, Password: "p"},
		"no port":     {Name: "a", Type: "anytls", Server: "1.2.3.4", Password: "p"},
		"no password": {Name: "a", Type: "anytls", Server: "1.2.3.4", Port: 443},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newAnyTLSDialer(entry)
			require.Error(t, err)
		})
	}
}

func TestAnyTLSCarriesBytes(t *testing.T) {
	addr, cleanup, received := startAnyTLSServer(t, anytlsPassword)
	defer cleanup()

	host, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newAnyTLSDialer(config.ProxyEntry{
		Name: "anytls-a", Type: "anytls",
		Server: host, Port: port,
		Password:       anytlsPassword,
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:8080")
	require.NoError(t, err, "the handshake with the anytls server session has to succeed")
	defer conn.Close()

	select {
	case destination := <-received:
		assert.Contains(t, destination, "example.com",
			"the server resolved a different destination than the caller asked for")
	case <-time.After(10 * time.Second):
		require.Fail(t, "the server never saw a stream open")
	}

	payload := []byte("through anytls")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reply := make([]byte, len(payload))
	_, err = io.ReadFull(conn, reply)
	require.NoError(t, err, "the stream never carried the echo back")
	assert.Equal(t, string(payload), string(reply))
}
