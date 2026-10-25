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

	"github.com/shenwei322/nak/config"
)

// TestVLESSExchangeSendsTheHeaderDatagramThenThePayload pins the datagram sequence a vless
// packet tunnel puts on the wire.
//
// The code in vless_udp.go used to claim the library discards the first write's payload and
// that a Write(nil) was needed to absorb it. Both halves were wrong. PacketConn.Write writes
// the request header and then writes the payload regardless, and DialPacketConn already
// spends a Write(nil) of its own — so the extra write here produced a second zero-length
// datagram in front of every tunnel instead of protecting anything.
//
// The sequence is the assertion: exactly one zero-length datagram (the library's, carrying
// the request header) followed by exactly the caller's payload, intact. A stray empty packet
// shows up as two empty entries, and a lost payload shows up as the empty entry last.
func TestVLESSExchangeSendsTheHeaderDatagramThenThePayload(t *testing.T) {
	const userUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"
	serverAddress, handler := startVLESServer(t, userUUID)

	host, portText, err := net.SplitHostPort(serverAddress)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newVLESSDialer(config.ProxyEntry{
		Name:   "vless-sequence",
		Type:   "vless",
		Server: host,
		Port:   port,
		UUID:   userUUID,
	})
	require.NoError(t, err)

	perTarget, ok := dialer.(UDPDialerTo)
	require.True(t, ok)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	const destination = "127.0.0.1:53"
	conn, err := perTarget.DialUDPTo(ctx, destination)
	require.NoError(t, err)
	defer conn.Close()

	payload := []byte("one datagram")
	require.NoError(t, conn.WriteTo(payload, destination))

	// Collect until the stream goes quiet: the point is to see everything that arrives, not
	// to stop at the first packet.
	var received [][]byte
	deadline := time.After(3 * time.Second)
collect:
	for {
		select {
		case message := <-handler.messages:
			<-handler.targets
			received = append(received, message)
		case <-deadline:
			break collect
		}
	}

	require.Len(t, received, 2,
		"expected one header datagram plus one payload datagram, got %d: %v", len(received), received)
	assert.Empty(t, received[0],
		"the first datagram carries the request header and is empty by construction")
	assert.Equal(t, string(payload), string(received[1]),
		"the second datagram has to be the caller's payload, unmodified")
}
