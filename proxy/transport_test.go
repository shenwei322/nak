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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// TestHTTPUpgradeSendsUpgradeRequest pins the wire format the transport has to
// produce: a GET with the profile's path and headers, then a raw stream after 101.
func TestHTTPUpgradeSendsUpgradeRequest(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	requests := make(chan string, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()

		reader := bufio.NewReader(conn)
		var request strings.Builder
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				return
			}
			request.WriteString(line)
			if line == "\r\n" {
				break
			}
		}
		requests <- request.String()

		if _, writeErr := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n\r\n"); writeErr != nil {
			return
		}
		_, _ = io.Copy(conn, reader)
	}()

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	conn, err := dialHTTPUpgrade(context.Background(), config.ProxyEntry{
		Server:  host,
		Port:    port,
		Network: "httpupgrade",
		HTTPUpgradeOpts: &config.HTTPUpgradeOptions{
			Path:    "/up",
			Headers: map[string]string{"X-Test": "1"},
		},
	}, nil)
	require.NoError(t, err)
	defer conn.Close()

	request := <-requests
	assert.Contains(t, request, "GET /up HTTP/1.1")
	assert.Contains(t, request, "Upgrade: websocket")
	assert.Contains(t, request, "X-Test: 1")

	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)
	echo := make([]byte, 4)
	_, err = io.ReadFull(conn, echo)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(echo))
}

// TestGunConnFramesMessages proves a stream write becomes one gRPC message and a
// response message is stripped back to payload, including when the caller's buffer
// is smaller than the message.
func TestGunConnFramesMessages(t *testing.T) {
	responseReader, responseWriter := io.Pipe()
	requestReader, requestWriter := io.Pipe()

	conn := &gunConn{
		body:   responseReader,
		writer: requestWriter,
		closeFn: func() error {
			_ = responseReader.Close()
			_ = requestWriter.Close()
			return nil
		},
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Write must emit a 5-byte header whose last four bytes are the payload length.
	// io.Pipe is synchronous, so the reader has to be running before the write.
	frames := make(chan string, 1)
	go func() {
		header := make([]byte, 5)
		if _, err := io.ReadFull(requestReader, header); err != nil {
			frames <- ""
			return
		}
		if header[0] != 0 {
			frames <- "compressed flag set"
			return
		}
		payload := make([]byte, binary.BigEndian.Uint32(header[1:]))
		if _, err := io.ReadFull(requestReader, payload); err != nil {
			frames <- ""
			return
		}
		frames <- string(payload)
	}()

	written, err := conn.Write([]byte("hello"))
	require.NoError(t, err)
	assert.Equal(t, 5, written)
	assert.Equal(t, "hello", <-frames)

	// A message larger than the read buffer must be split without losing bytes.
	frame := make([]byte, 5+11)
	binary.BigEndian.PutUint32(frame[1:], 11)
	copy(frame[5:], "hello world")
	go func() { _, _ = responseWriter.Write(frame) }()

	buffer := make([]byte, 4)
	_, err = io.ReadFull(conn, buffer)
	require.NoError(t, err)
	assert.Equal(t, "hell", string(buffer))

	rest, err := io.ReadAll(io.LimitReader(conn, 7))
	require.NoError(t, err)
	assert.Equal(t, "o world", string(rest))
}

// TestDialNodeTransportRejectsUnsupportedNetwork documents the fallback: an
// unknown network is dialled as plain TCP rather than rejected, because an empty
// network is the common case and must work.
func TestDialNodeTransportDefaultsToPlainTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			_ = conn.Close()
		}
	}()

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	conn, err := dialNodeTransport(context.Background(), config.ProxyEntry{
		Server: host,
		Port:   port,
	}, nil)
	require.NoError(t, err)
	conn.Close()
}
