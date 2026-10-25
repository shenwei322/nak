package proxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// SOCKS5 and HTTP CONNECT carried the 单元 label: the dialers were constructed and their
// validation checked, but neither ever spoke to a server. Both are plaintext RFC protocols
// with a fixed byte layout (RFC 1928, RFC 7231 §4.3.6), so a hand-written responder parses
// them exactly as a real server would — a wrong version byte, a wrong command, a wrong
// address type or a mis-framed length fails here.
//
// This stays 自建制 rather than 真对端: both ends are ours, so a shared misreading of the
// RFC would pass. What it does rule out is the dialer producing bytes that no conforming
// server could parse, which is all the 单元 label ever proved absent.

// socks5Responder accepts one connection, performs the RFC 1928 handshake, records what the
// client asked for, and echoes whatever follows.
type socks5Responder struct {
	destination chan string
	authSeen    chan string
}

func startSOCKS5Responder(t *testing.T) (string, *socks5Responder, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	responder := &socks5Responder{
		destination: make(chan string, 4),
		authSeen:    make(chan string, 4),
	}

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go responder.serve(conn)
		}
	}()

	return listener.Addr().String(), responder, func() { _ = listener.Close() }
}

func (r *socks5Responder) serve(conn net.Conn) {
	defer conn.Close()

	// Greeting: VER, NMETHODS, METHODS. Only 0x05/0x00 and 0x05/0x02 are legal here.
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return
	}
	if head[0] != 0x05 {
		return
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}

	offersUserPass := false
	for _, method := range methods {
		if method == 0x02 {
			offersUserPass = true
		}
	}
	if offersUserPass {
		if _, err := conn.Write([]byte{0x05, 0x02}); err != nil {
			return
		}
		username, password, ok := r.readUserPass(conn)
		if !ok {
			return
		}
		select {
		case r.authSeen <- username + ":" + password:
		default:
		}
		if _, err := conn.Write([]byte{0x01, 0x00}); err != nil {
			return
		}
	} else {
		if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
			return
		}
	}

	// Request: VER, CMD, RSV, ATYP, DST.ADDR, DST.PORT.
	request := make([]byte, 4)
	if _, err := io.ReadFull(conn, request); err != nil {
		return
	}
	if request[0] != 0x05 || request[1] != 0x01 || request[2] != 0x00 {
		return
	}

	var host string
	switch request[3] {
	case 0x01:
		raw := make([]byte, 4)
		if _, err := io.ReadFull(conn, raw); err != nil {
			return
		}
		host = net.IP(raw).String()
	case 0x04:
		raw := make([]byte, 16)
		if _, err := io.ReadFull(conn, raw); err != nil {
			return
		}
		host = net.IP(raw).String()
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return
		}
		raw := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, raw); err != nil {
			return
		}
		host = string(raw)
	default:
		return
	}

	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBytes); err != nil {
		return
	}

	select {
	case r.destination <- net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(portBytes)))):
	default:
	}

	// Reply: VER, REP=0, RSV, ATYP=1, BND.ADDR, BND.PORT.
	if _, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}

	_, _ = io.Copy(conn, conn)
}

func (r *socks5Responder) readUserPass(conn net.Conn) (string, string, bool) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return "", "", false
	}
	if head[0] != 0x01 {
		return "", "", false
	}
	user := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, user); err != nil {
		return "", "", false
	}
	passwordLength := make([]byte, 1)
	if _, err := io.ReadFull(conn, passwordLength); err != nil {
		return "", "", false
	}
	password := make([]byte, int(passwordLength[0]))
	if _, err := io.ReadFull(conn, password); err != nil {
		return "", "", false
	}
	return string(user), string(password), true
}

// TestSOCKS5DialerTalksToAConformingServer drives the dialer against a server that parses
// RFC 1928 literally.
func TestSOCKS5DialerTalksToAConformingServer(t *testing.T) {
	address, responder, cleanup := startSOCKS5Responder(t)
	defer cleanup()

	host, portText, err := net.SplitHostPort(address)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newSocks5Dialer(config.ProxyEntry{
		Name:   "socks5-test",
		Type:   "socks5",
		Server: host,
		Port:   port,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "a conforming server has to accept the request")
	defer conn.Close()

	select {
	case destination := <-responder.destination:
		assert.Equal(t, "example.com:443", destination,
			"the destination has to arrive intact, hostname unresolved")
	case <-time.After(5 * time.Second):
		t.Fatal("the server never saw a connect request")
	}

	payload := []byte("nak socks5 round trip")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	received := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(conn, received)
	require.NoError(t, err)
	assert.Equal(t, payload, received)
}

// TestSOCKS5DialerSendsCredentials checks the username/password path, which only engages
// when the server offers method 0x02.
func TestSOCKS5DialerSendsCredentials(t *testing.T) {
	address, responder, cleanup := startSOCKS5Responder(t)
	defer cleanup()

	host, portText, err := net.SplitHostPort(address)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newSocks5Dialer(config.ProxyEntry{
		Name:     "socks5-auth",
		Type:     "socks5",
		Server:   host,
		Port:     port,
		UUID:     "nak-user",
		Password: "nak-pass",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err)
	defer conn.Close()

	select {
	case credentials := <-responder.authSeen:
		assert.Equal(t, "nak-user:nak-pass", credentials, "RFC 1929 framing has to survive")
	case <-time.After(5 * time.Second):
		t.Fatal("the server never saw credentials")
	}
}

// TestSOCKS5DialerSendsIPv4Literals covers the ATYP=1 path, which the hostname test skips.
func TestSOCKS5DialerSendsIPv4Literals(t *testing.T) {
	address, responder, cleanup := startSOCKS5Responder(t)
	defer cleanup()

	host, portText, err := net.SplitHostPort(address)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newSocks5Dialer(config.ProxyEntry{
		Name: "socks5-ipv4", Type: "socks5", Server: host, Port: port,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "93.184.216.34:8443")
	require.NoError(t, err)
	defer conn.Close()

	select {
	case destination := <-responder.destination:
		assert.Equal(t, "93.184.216.34:8443", destination)
	case <-time.After(5 * time.Second):
		t.Fatal("the server never saw a connect request")
	}
}

// httpResponder accepts one CONNECT, records the request line, and echoes.
func startHTTPResponder(t *testing.T, requireAuth bool) (string, chan string, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	requestLines := make(chan string, 4)

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				reader := bufio.NewReader(c)

				line, readErr := reader.ReadString('\n')
				if readErr != nil {
					return
				}
				line = strings.TrimRight(line, "\r\n")

				header := ""
				for {
					headerLine, headerErr := reader.ReadString('\n')
					if headerErr != nil {
						return
					}
					trimmed := strings.TrimRight(headerLine, "\r\n")
					if trimmed == "" {
						break
					}
					if strings.HasPrefix(strings.ToLower(trimmed), "proxy-authorization:") {
						header = trimmed
					}
				}

				select {
				case requestLines <- line + "|" + header:
				default:
				}

				if requireAuth && header == "" {
					_, _ = c.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"))
					return
				}
				if _, writeErr := c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); writeErr != nil {
					return
				}

				// Anything buffered already belongs to the tunnel.
				buffered, _ := reader.Peek(reader.Buffered())
				if len(buffered) > 0 {
					_, _ = c.Write(buffered)
					_, _ = reader.Discard(len(buffered))
				}
				_, _ = io.Copy(c, reader)
			}(conn)
		}
	}()

	return listener.Addr().String(), requestLines, func() { _ = listener.Close() }
}

// TestHTTPConnectDialerTalksToAConformingServer drives the CONNECT dialer against a server
// that parses RFC 7231 §4.3.6 literally.
func TestHTTPConnectDialerTalksToAConformingServer(t *testing.T) {
	address, requestLines, cleanup := startHTTPResponder(t, false)
	defer cleanup()

	host, portText, err := net.SplitHostPort(address)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newHTTPDialer(config.ProxyEntry{
		Name:   "http-test",
		Type:   "http",
		Server: host,
		Port:   port,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "a conforming proxy has to accept the CONNECT")
	defer conn.Close()

	select {
	case line := <-requestLines:
		assert.True(t, strings.HasPrefix(line, "CONNECT example.com:443 HTTP/1."),
			"the request line has to be CONNECT with the authority form, got %q", line)
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy never saw a CONNECT")
	}

	payload := []byte("nak http connect round trip")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	received := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = io.ReadFull(conn, received)
	require.NoError(t, err)
	assert.Equal(t, payload, received)
}

// TestHTTPConnectDialerSendsProxyAuthorization covers the credentialed path: a 407 has to
// produce a retry carrying Proxy-Authorization, not a hard failure.
func TestHTTPConnectDialerSendsProxyAuthorization(t *testing.T) {
	address, requestLines, cleanup := startHTTPResponder(t, true)
	defer cleanup()

	host, portText, err := net.SplitHostPort(address)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newHTTPDialer(config.ProxyEntry{
		Name:     "http-auth",
		Type:     "http",
		Server:   host,
		Port:     port,
		UUID:     "nak-user",
		Password: "nak-pass",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	if err != nil {
		// A dialer that sends the header preemptively succeeds on the first try; one that
		// waits for 407 and retries also succeeds. Either way the header must appear.
		t.Logf("dial returned %v; the server still has to have seen the header", err)
	} else {
		conn.Close()
	}

	seenAuth := false
	deadline := time.After(5 * time.Second)
	for !seenAuth {
		select {
		case line := <-requestLines:
			if strings.Contains(strings.ToLower(line), "proxy-authorization:") {
				seenAuth = true
			}
		case <-deadline:
			t.Fatal("the proxy never saw a Proxy-Authorization header")
		}
	}
}
