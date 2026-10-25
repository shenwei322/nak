//go:build full

package socks

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newBufferedReader(conn net.Conn) *bufio.Reader {
	return bufio.NewReaderSize(conn, maxRequestLine)
}

// TestParseConnectLineAcceptsTheStandardForm pins the exact syntax a proxy client sends.
func TestParseConnectLineAcceptsTheStandardForm(t *testing.T) {
	method, authority, ok := parseConnectLine("CONNECT example.com:443 HTTP/1.1")
	require.True(t, ok)
	assert.Equal(t, "CONNECT", method)
	assert.Equal(t, "example.com:443", authority)
}

func TestParseConnectLineAcceptsIPAndHTTP10(t *testing.T) {
	_, authority, ok := parseConnectLine("CONNECT 127.0.0.1:8080 HTTP/1.0")
	require.True(t, ok)
	assert.Equal(t, "127.0.0.1:8080", authority)
}

// TestParseConnectLineRejectsOtherMethods covers the absolute-URI form ADR-012 leaves out:
// it must be recognized as not-CONNECT rather than mis-parsed as a host.
func TestParseConnectLineRejectsOtherMethods(t *testing.T) {
	for _, line := range []string{
		"GET http://example.com/ HTTP/1.1",
		"POST http://example.com/ HTTP/1.1",
		"",
		"CONNECT",
		"CONNECT example.com:443",
		"CONNECT example.com:443 HTTP/1.1 extra",
	} {
		_, _, ok := parseConnectLine(line)
		assert.False(t, ok, "line %q must not parse as CONNECT", line)
	}
}

// TestParseConnectLineRequiresAPort keeps a portless target from becoming a dial error later.
func TestParseConnectLineRequiresAPort(t *testing.T) {
	_, _, ok := parseConnectLine("CONNECT example.com HTTP/1.1")
	assert.False(t, ok)
}

// TestHTTPInboundRefusesNonConnect is the observable half of that decision: a client asking
// for the absolute-URI form gets a status it can read, not a dropped socket.
func TestHTTPInboundRefusesNonConnect(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	s := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	go s.handleHTTP(server)

	_, err := io.WriteString(client, "GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n")
	require.NoError(t, err)

	response, err := io.ReadAll(client)
	require.NoError(t, err)
	assert.Contains(t, string(response), "405")
	assert.Contains(t, string(response), "CONNECT", "the answer has to name the method it does accept")
}

// TestHTTPInboundConsumesHeadersAndKeepsPayload is the property the tunnel depends on. The
// dial itself needs a region manager and is covered end to end; what is decidable here is
// that the parser stops exactly after the blank line.
func TestHTTPInboundConsumesHeadersAndKeepsPayload(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_, _ = io.WriteString(client,
			"CONNECT 127.0.0.1:1 HTTP/1.1\r\nHost: 127.0.0.1:1\r\nProxy-Connection: keep-alive\r\n\r\nBODY")
	}()

	reader := newBufferedReader(server)
	line, err := readLine(reader, maxRequestLine)
	require.NoError(t, err)

	_, authority, ok := parseConnectLine(line)
	require.True(t, ok)
	assert.Equal(t, "127.0.0.1:1", authority)

	require.NoError(t, discardHeaders(reader, maxRequestLine))

	payload := make([]byte, len("BODY"))
	_, err = io.ReadFull(reader, payload)
	require.NoError(t, err)
	assert.Equal(t, "BODY", string(payload), "the two headers must not reach the destination")
}

// TestParseHTTPConnectConsumesHeadersAndKeepsPayload is the property the tunnel depends on:
// the parser stops exactly after the blank line, so headers never reach the destination and
// payload the client already sent is not lost.
func TestParseHTTPConnectConsumesHeadersAndKeepsPayload(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_, _ = io.WriteString(client,
			"CONNECT 127.0.0.1:1 HTTP/1.1\r\nHost: 127.0.0.1:1\r\nProxy-Connection: keep-alive\r\n\r\nBODY")
	}()

	authority, payload, err := parseHTTPConnect(newBufferedReader(server))
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:1", authority)
	assert.Equal(t, "BODY", string(payload),
		"the two headers must be consumed and the body preserved")
}

// TestParseHTTPConnectReportsNonConnectSeparately keeps 405 and "unreadable" from collapsing
// into one answer: only the first tells the operator what to do.
func TestParseHTTPConnectReportsNonConnectSeparately(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_, _ = io.WriteString(client, "GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n")
	}()

	_, _, err := parseHTTPConnect(newBufferedReader(server))
	assert.ErrorIs(t, err, errNotConnect)
}

// TestParseHTTPConnectRejectsMalformedConnect separates a broken CONNECT from a different
// method: the first is a client bug worth reporting, the second is a wrong listener type.
func TestParseHTTPConnectRejectsMalformedConnect(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_, _ = io.WriteString(client, "CONNECT noport HTTP/1.1\r\n\r\n")
	}()

	_, _, err := parseHTTPConnect(newBufferedReader(server))
	require.Error(t, err)
	assert.NotErrorIs(t, err, errNotConnect, "a malformed CONNECT is not a wrong method")
}

// TestReadLineRejectsAnOverlongLine covers the unbounded-header risk: a client that never
// sends CRLF must not grow the buffer.
func TestReadLineRejectsAnOverlongLine(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_, _ = io.WriteString(client, strings.Repeat("A", maxRequestLine+16))
	}()

	reader := newBufferedReader(server)
	_, err := readLine(reader, 64)
	assert.Error(t, err, "a line past the limit has to be an error, not a larger buffer")
}

// TestMixedClassifiesSOCKS5AndHTTP is the dispatch guarantee: the first byte decides, and
// both protocols still parse through their own path.
func TestMixedClassifiesSOCKS5AndHTTP(t *testing.T) {
	t.Run("socks5", func(t *testing.T) {
		client, server := newPipePair(t)
		_ = client.SetDeadline(time.Now().Add(5 * time.Second))

		s := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.handleMixed(server)
		}()

		_, err := client.Write([]byte{0x05, 0x01, 0x00})
		require.NoError(t, err)

		reply := make([]byte, 2)
		_, err = io.ReadFull(client, reply)
		require.NoError(t, err)
		assert.Equal(t, []byte{0x05, 0x00}, reply, "a 0x05 first byte has to reach the SOCKS handshake")
	})

	t.Run("http", func(t *testing.T) {
		client, server := newPipePair(t)
		_ = client.SetDeadline(time.Now().Add(5 * time.Second))

		s := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
		go s.handleMixed(server)

		_, err := io.WriteString(client, "GET http://example.com/ HTTP/1.1\r\n\r\n")
		require.NoError(t, err)

		response, err := io.ReadAll(client)
		require.NoError(t, err)
		assert.Contains(t, string(response), "405", "a method byte has to reach the HTTP handler")
	})
}

// TestMixedClosesOnAnUnclassifiableByte keeps a configuration error from being read as a
// protocol error: a byte that is neither 0x05 nor a method start ends the connection.
func TestMixedClosesOnAnUnclassifiableByte(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	s := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	go s.handleMixed(server)

	_, err := client.Write([]byte{0x16}) // TLS handshake byte, not a proxy protocol
	require.NoError(t, err)

	_, err = io.ReadAll(client)
	assert.NoError(t, err, "the connection closes without an answer")
}

// TestPrefixedConnReplaysAndForwards covers the wrapper both the mixed classifier and the
// HTTP payload path rely on.
func TestPrefixedConnReplaysAndForwards(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_, _ = io.WriteString(client, "tail")
	}()

	wrapped := &prefixedConn{Conn: server, prefix: []byte("head")}

	buffer := make([]byte, 8)
	n, err := wrapped.Read(buffer)
	require.NoError(t, err)
	assert.Equal(t, "head", string(buffer[:n]), "the prefix comes first")

	n, err = wrapped.Read(buffer)
	require.NoError(t, err)
	assert.Equal(t, "tail", string(buffer[:n]), "then the socket")
}
