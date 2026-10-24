//go:build full

package proxy

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTrojanUDPFrameShape pins the exact bytes trojan puts on the wire. A frame
// whose length field or CRLF is off by one still arrives, so only a byte-exact
// assertion catches it before a real server rejects the association.
func TestTrojanUDPFrameShape(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	conn := &trojanUDPConn{conn: client}

	done := make(chan error, 1)
	go func() {
		done <- conn.WriteTo([]byte("hello"), "example.com:443")
	}()

	// Address type 0x03 (domain), length, the host, the port, the payload length,
	// CRLF, then the payload.
	expected := []byte{0x03, 0x0b}
	expected = append(expected, []byte("example.com")...)
	expected = binary.BigEndian.AppendUint16(expected, 443)
	expected = binary.BigEndian.AppendUint16(expected, 5)
	expected = append(expected, '\r', '\n')
	expected = append(expected, []byte("hello")...)

	got := make([]byte, len(expected))
	_, err := io.ReadFull(server, got)
	require.NoError(t, err)
	assert.Equal(t, expected, got)
	require.NoError(t, <-done)
}

func TestTrojanUDPReadDecodesFrame(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	conn := &trojanUDPConn{conn: client}

	go func() {
		frame := []byte{0x01, 127, 0, 0, 1}
		frame = binary.BigEndian.AppendUint16(frame, 53)
		frame = binary.BigEndian.AppendUint16(frame, 4)
		frame = append(frame, '\r', '\n')
		frame = append(frame, []byte("ping")...)
		_, _ = server.Write(frame)
	}()

	buf := make([]byte, 64)
	n, from, err := conn.ReadFrom(buf)
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Equal(t, "ping", string(buf[:n]))
	assert.Equal(t, "127.0.0.1:53", from)
}

func TestTrojanUDPRejectsFrameWithoutCRLF(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	conn := &trojanUDPConn{conn: client}

	go func() {
		frame := []byte{0x01, 127, 0, 0, 1}
		frame = binary.BigEndian.AppendUint16(frame, 53)
		frame = binary.BigEndian.AppendUint16(frame, 4)
		frame = append(frame, 'X', 'X')
		frame = append(frame, []byte("ping")...)
		_, _ = server.Write(frame)
	}()

	buf := make([]byte, 64)
	_, _, err := conn.ReadFrom(buf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CRLF")
}

// TestTrojanUDPRequestHeader pins the association request: password hash, CRLF,
// command 0x03, an ignored 0.0.0.0:0 address, CRLF. A server reads command 0x01
// here as "connect to 0.0.0.0:0" and the association dies with no explanation.
func TestTrojanUDPRequestHeader(t *testing.T) {
	header := trojanUDPRequestHeader("secret")

	digest := sha256.Sum224([]byte("secret"))
	expectedHash := hex.EncodeToString(digest[:])
	require.Len(t, expectedHash, 56, "sha224 renders as 56 hex characters")

	assert.Equal(t, expectedHash, string(header[:56]))
	assert.Equal(t, []byte{'\r', '\n', 0x03, 0x01, 0, 0, 0, 0, 0, 0, '\r', '\n'}, header[56:])
}
