//go:build full

package socks

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/region"
)

// TestUDPAssociateForwardsDirect drives one association end to end: handshake,
// UDP ASSOCIATE, a datagram to a local echo server, and the reply back on the same
// association. A DIRECT route is used because it needs no upstream node, which
// keeps the test about the association itself.
func TestUDPAssociateForwardsDirect(t *testing.T) {
	echo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = echo.Close() })

	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, readErr := echo.ReadFromUDP(buf)
			if readErr != nil {
				return
			}
			_, _ = echo.WriteToUDP(buf[:n], from)
		}
	}()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	tcpPort := listener.Addr().(*net.TCPAddr).Port
	endpoint := region.Endpoint{Region: "test", Port: tcpPort, Address: listener.Addr().String()}
	server := NewServer(endpoint, nil, testLogger{}, 0)
	server.SetRouter(&stubRouter{direct: true})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = server.Serve(ctx, listener) }()

	control, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer control.Close()
	_ = control.SetDeadline(time.Now().Add(5 * time.Second))

	_, err = control.Write([]byte{0x05, 0x01, 0x00})
	require.NoError(t, err)
	greeting := make([]byte, 2)
	_, err = io.ReadFull(control, greeting)
	require.NoError(t, err)
	require.Equal(t, []byte{0x05, 0x00}, greeting)

	_, err = control.Write([]byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	require.NoError(t, err)

	header := make([]byte, 4)
	_, err = io.ReadFull(control, header)
	require.NoError(t, err)
	require.Equal(t, byte(0x05), header[0])
	require.Equal(t, byte(0x00), header[1], "UDP ASSOCIATE must be accepted")

	host, err := readAddress(control, header[3])
	require.NoError(t, err)
	portBytes := make([]byte, 2)
	_, err = io.ReadFull(control, portBytes)
	require.NoError(t, err)
	port := strconv.Itoa(int(binary.BigEndian.Uint16(portBytes)))
	relay := net.JoinHostPort(host, port)
	if host == "0.0.0.0" {
		relay = net.JoinHostPort("127.0.0.1", port)
	}

	client, err := net.Dial("udp", relay)
	require.NoError(t, err)
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))

	packet, err := buildUDPResponse(echo.LocalAddr().String(), []byte("ping"))
	require.NoError(t, err)
	_, err = client.Write(packet)
	require.NoError(t, err)

	reply := make([]byte, 2048)
	n, err := client.Read(reply)
	require.NoError(t, err)

	_, payload, err := parseUDPRequest(reply[:n])
	require.NoError(t, err)
	assert.Equal(t, "ping", string(payload))
}
