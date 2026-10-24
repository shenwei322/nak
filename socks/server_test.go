package socks

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPipePair returns a connected TCP pair. A real socket is used instead of
// net.Pipe because the SOCKS handshake is a strict request/response exchange and
// an unbuffered pipe deadlocks whenever both sides write before reading.
func newPipePair(t *testing.T) (client net.Conn, server net.Conn) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			close(accepted)
			return
		}
		accepted <- conn
	}()

	client, err = net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)

	server, ok := <-accepted
	require.True(t, ok, "server side did not accept")

	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return client, server
}

// TestHandshakeReadsIPv4Destination pins the wire format: a standard SOCKS5
// CONNECT must be understood exactly.
func TestHandshakeReadsIPv4Destination(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	serverConn := &Server{}

	go func() {
		// Greeting: version 5, one method, no-auth.
		_, _ = client.Write([]byte{0x05, 0x01, 0x00})

		// The method reply must be consumed before the request is sent, matching
		// how a real client behaves.
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			return
		}
		assert.Equal(t, []byte{0x05, 0x00}, reply)

		// CONNECT to 93.184.216.34:443.
		_, _ = client.Write([]byte{0x05, 0x01, 0x00, 0x01, 93, 184, 216, 34, 0x01, 0xBB})
	}()

	_, address, err := serverConn.handshake(server)
	require.NoError(t, err)
	assert.Equal(t, "93.184.216.34:443", address)
}

// TestHandshakeReadsDomainDestination covers the case that matters for region
// selection: a hostname must reach the upstream so it resolves there.
func TestHandshakeReadsDomainDestination(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	serverConn := &Server{}
	host := "api.openai.com"

	go func() {
		_, _ = client.Write([]byte{0x05, 0x01, 0x00})
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			return
		}

		request := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
		request = append(request, host...)
		request = append(request, 0x01, 0xBB)
		_, _ = client.Write(request)
	}()

	_, address, err := serverConn.handshake(server)
	require.NoError(t, err)
	assert.Equal(t, "api.openai.com:443", address)
}

// TestHandshakeRejectsUnsupportedCommand proves BIND is refused with the correct
// reply code instead of hanging. UDP ASSOCIATE is not tested here because the
// answer now depends on the build, and each build pins its own behaviour in
// udp_test.go and udp_lite_test.go.
func TestHandshakeRejectsUnsupportedCommand(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	serverConn := &Server{}
	done := make(chan []byte, 1)

	go func() {
		_, _ = client.Write([]byte{0x05, 0x01, 0x00})
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			return
		}
		// BIND: a proxy kernel has no inbound listener for a peer to call back to.
		_, _ = client.Write([]byte{0x05, 0x02, 0x00, 0x01, 1, 2, 3, 4, 0x00, 0x50})

		frame := make([]byte, 10)
		if _, err := io.ReadFull(client, frame); err == nil {
			done <- frame
		}
	}()

	_, _, err := serverConn.handshake(server)
	require.Error(t, err)

	select {
	case frame := <-done:
		// Command not supported.
		assert.Equal(t, byte(0x07), frame[1])
	case <-time.After(3 * time.Second):
		t.Fatal("server did not answer an unsupported command")
	}
}

// TestWriteReplyEmitsValidFrame checks the reply the client parses.
func TestWriteReplyEmitsValidFrame(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	go func() {
		_ = writeReply(server, replySucceeded)
	}()

	frame := make([]byte, 10)
	_, err := io.ReadFull(client, frame)
	require.NoError(t, err)
	assert.Equal(t, []byte{0x05, replySucceeded, 0x00, 0x01, 0, 0, 0, 0, 0, 0}, frame)
}

// TestRelayCopiesBothDirections proves bytes travel both ways.
func TestRelayCopiesBothDirections(t *testing.T) {
	clientSide, clientPeer := newPipePair(t)
	upstreamSide, upstreamPeer := newPipePair(t)

	go relay(clientSide, upstreamSide)

	_, err := clientPeer.Write([]byte("request"))
	require.NoError(t, err)
	received := make([]byte, 7)
	_, err = io.ReadFull(upstreamPeer, received)
	require.NoError(t, err)
	assert.Equal(t, "request", string(received))

	_, err = upstreamPeer.Write([]byte("response"))
	require.NoError(t, err)
	echo := make([]byte, 8)
	_, err = io.ReadFull(clientPeer, echo)
	require.NoError(t, err)
	assert.Equal(t, "response", string(echo))
}

// TestServerServeStopsOnContextCancel proves shutdown is clean rather than
// leaving the port bound.
func TestServerServeStopsOnContextCancel(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	ctx, cancel := context.WithCancel(context.Background())

	served := make(chan error, 1)
	go func() {
		served <- server.Serve(ctx, listener)
	}()

	cancel()

	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancellation")
	}
}

// TestHandshakeRefusesWhenNoAuthIsNotOffered proves the server does not claim a
// method the client never offered. Replying 0x00 there made a client believe an
// authentication step had been satisfied.
func TestHandshakeRefusesWhenNoAuthIsNotOffered(t *testing.T) {
	client, server := newPipePair(t)
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	serverConn := &Server{}

	result := make(chan error, 1)
	go func() {
		_, _, err := serverConn.handshake(server)
		result <- err
	}()

	// Version 5, one method, username/password only.
	_, err := client.Write([]byte{0x05, 0x01, 0x02})
	require.NoError(t, err)

	reply := make([]byte, 2)
	_, err = io.ReadFull(client, reply)
	require.NoError(t, err)
	assert.Equal(t, []byte{0x05, 0xFF}, reply)
	assert.Error(t, <-result)
}
