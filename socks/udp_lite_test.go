//go:build !full

package socks

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/region"
)

// TestUDPAssociateIsRefusedInLite pins the ADR-010 split from the client's side:
// the command is parsed and answered with 0x07, so a client learns the build does
// not carry datagrams instead of waiting for packets that never arrive.
func TestUDPAssociateIsRefusedInLite(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	tcpPort := listener.Addr().(*net.TCPAddr).Port
	endpoint := region.Endpoint{Region: "test", Port: tcpPort, Address: listener.Addr().String()}
	server := NewServer(endpoint, nil, testLogger{}, 0)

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

	_, err = control.Write([]byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	require.NoError(t, err)

	header := make([]byte, 4)
	_, err = io.ReadFull(control, header)
	require.NoError(t, err)
	assert.Equal(t, byte(0x05), header[0])
	assert.Equal(t, byte(0x07), header[1], "lite must answer UDP ASSOCIATE with command-not-supported")
}
