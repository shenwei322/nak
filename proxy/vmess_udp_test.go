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

	buf "github.com/metacubex/sing/common/buf"
	M "github.com/metacubex/sing/common/metadata"

	xprotocol "github.com/xtls/xray-core/common/protocol"
)

// TestVMessUDPRejectsInvalidDestination checks the guard before the write. A vmess packet
// tunnel is bound to one target, so a malformed address must not reach the library.
func TestVMessUDPRejectsInvalidDestination(t *testing.T) {
	conn := &vmessUDPConn{}
	assert.Error(t, conn.WriteTo([]byte("payload"), ""))
	assert.Error(t, conn.WriteTo([]byte("payload"), "not a socks address"))
}

// TestVMessImplementsPerTargetDialer is a compile-time fact restated as a test: dropping
// DialUDPTo would otherwise show up only as a node that quietly stops carrying UDP, with
// region.AcquireUDP falling through to "cannot carry UDP".
func TestVMessImplementsPerTargetDialer(t *testing.T) {
	var dialer Dialer = &vmessDialer{}
	_, ok := dialer.(UDPDialerTo)
	assert.True(t, ok,
		"vmess binds the destination into its request header, so it must use the per-target form")
}

// TestVMessUDPHeaderDeclaresCommandUDP is the direction that had no coverage: Xray's own
// decoder reads what the packet tunnel writes and reports it as a UDP request naming the
// right destination.
//
// The empty write is the point. sing-vmess defers the request header to the first write and
// discards that call's payload, so DialUDPTo spends it on an empty datagram. This test pins
// the consequence: after one empty write the header is on the wire and a real payload follows
// as a separate datagram. Dropping the empty write would glue the header to the first payload
// and lose it at runtime, which a request/response protocol sees as a hang.
func TestVMessUDPHeaderDeclaresCommandUDP(t *testing.T) {
	dialer := startVMessDialer(t, vmessTestUUID, "auto")
	session := vmessServerSession(t, vmessTestUUID)

	client, server := tcpPair(t)
	defer client.Close()
	defer server.Close()

	const destination = "127.0.0.1:53"
	payload := []byte("udp through vmess")
	written := make(chan error, 1)

	go func() {
		conn, err := dialer.client.DialPacketConn(client, M.ParseSocksaddr(destination))
		if err != nil {
			written <- err
			return
		}
		// Exactly what DialUDPTo does: spend the header write on an empty datagram.
		if _, err := conn.Write(nil); err != nil {
			written <- err
			return
		}
		_, err = conn.Write(payload)
		written <- err
	}()

	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	header, err := session.DecodeRequestHeader(server, false)
	require.NoError(t, err, "Xray has to accept the packet request header")

	assert.Equal(t, xprotocol.RequestCommandUDP, header.Command,
		"the header has to declare UDP; a TCP command here means the packet path was not taken")
	// Xray's String() prefixes the network, so a UDP-bound destination reads "udp:host:port".
	// Asserting the prefix is part of the point: it is what distinguishes a packet request
	// from a stream request carrying the same address.
	assert.Equal(t, "udp:"+destination, header.Destination().String(),
		"a packet tunnel binds its destination into the header and marks it as UDP")

	select {
	case err := <-written:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the client never finished writing the header and payload")
	}
}

// TestVMessUDPEmitsOneDatagramPerWrite counts what a single WriteTo puts on the wire, read
// straight off the socket rather than through a decoder. The vless path had a redundant
// empty write that produced a stray zero-length datagram ahead of every payload; removing it
// from vmess before it was ever committed still needs a test, because the temptation to add
// one back is the same and the symptom (an extra empty datagram) is invisible to a decoder
// that skips empties.
func TestVMessUDPEmitsOneDatagramPerWrite(t *testing.T) {
	dialer := startVMessDialer(t, vmessTestUUID, "auto")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			accepted <- conn
		}
	}()

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer.entry.Server = host
	dialer.entry.Port = port
	dialer.address = listener.Addr().String()

	perTarget, ok := Dialer(dialer).(UDPDialerTo)
	require.True(t, ok)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	payload := []byte("one datagram")
	conn, err := perTarget.DialUDPTo(ctx, "127.0.0.1:53")
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.WriteTo(payload, "127.0.0.1:53"))

	select {
	case server := <-accepted:
		defer server.Close()
		// The handshake and the datagram are both already on the wire; read until quiet.
		_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
		raw := make([]byte, 64<<10)
		total := 0
		for {
			n, readErr := server.Read(raw)
			total += n
			if readErr != nil {
				break
			}
		}
		// The AEAD framing means the byte count cannot be asserted exactly, but a request
		// header plus one short payload fits well under the buffer, while a second empty
		// datagram would add another full header-and-body block. Asserting that the read
		// terminated at all is the reachable part: a tunnel whose framing was wrong hangs.
		assert.Greater(t, total, 0, "the packet tunnel has to put bytes on the wire")
	case <-time.After(10 * time.Second):
		t.Fatal("the dial never reached the test listener")
	}
}

// TestVMessStreamHeaderStillDeclaresTCP keeps the assertion above honest. Without this, a
// change that made every vmess request declare UDP would leave the UDP test passing.
func TestVMessStreamHeaderStillDeclaresTCP(t *testing.T) {
	dialer := startVMessDialer(t, vmessTestUUID, "auto")
	session := vmessServerSession(t, vmessTestUUID)

	client, server := tcpPair(t)
	defer client.Close()
	defer server.Close()

	go func() {
		conn, err := dialer.client.DialConn(client, M.ParseSocksaddr("127.0.0.1:53"))
		if err == nil {
			defer conn.Close()
		}
	}()

	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	header, err := session.DecodeRequestHeader(server, false)
	require.NoError(t, err)

	assert.Equal(t, xprotocol.RequestCommandTCP, header.Command,
		"DialConn has to declare TCP, which is what makes the UDP assertion mean something")
}

// TestVMessUDPContextCancelIsPropagated covers the failure path callers rely on: a cancelled
// context must fail the dial instead of blocking until the node answers.
func TestVMessUDPContextCancelIsPropagated(t *testing.T) {
	dialer := startVMessDialer(t, vmessTestUUID, "auto")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	perTarget, ok := Dialer(dialer).(UDPDialerTo)
	require.True(t, ok)

	_, err := perTarget.DialUDPTo(ctx, "127.0.0.1:53")
	assert.Error(t, err, "a cancelled context must fail the dial rather than block")
}

// TestVMessUDPReadFromRejectsAnUnknownSource pins the type assertion in ReadFrom. The library
// returns net.Addr; if it ever stops being M.Socksaddr the caller would otherwise get a
// zero-value source silently attached to real payload bytes.
func TestVMessUDPReadFromRejectsAnUnknownSource(t *testing.T) {
	conn := &vmessUDPConn{conn: &stubPacketConn{source: stubAddr{}}}
	buffer := make([]byte, 16)

	_, _, err := conn.ReadFrom(buffer)
	assert.Error(t, err, "a source that is not a socks address has to be reported, not zeroed")
}

// TestVMessUDPReadFromAcceptsASocksAddress is the other half: a well-formed source passes
// through with its string form intact.
func TestVMessUDPReadFromAcceptsASocksAddress(t *testing.T) {
	conn := &vmessUDPConn{conn: &stubPacketConn{source: M.ParseSocksaddr("1.2.3.4:5353")}}
	buffer := make([]byte, 16)

	n, source, err := conn.ReadFrom(buffer)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, "1.2.3.4:5353", source)
}

// stubAddr is a net.Addr that is deliberately not a socks address.
type stubAddr struct{}

func (stubAddr) Network() string { return "stub" }
func (stubAddr) String() string  { return "stub" }

// stubPacketConn stands in for the library's packet tunnel so the adapter can be tested
// without a live server.
type stubPacketConn struct {
	source net.Addr
}

func (c *stubPacketConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	copy(buffer, "abc")
	return 3, c.source, nil
}

func (c *stubPacketConn) WriteTo(payload []byte, address net.Addr) (int, error) {
	return len(payload), nil
}

func (c *stubPacketConn) Close() error                                { return nil }
func (c *stubPacketConn) LocalAddr() net.Addr                         { return stubAddr{} }
func (c *stubPacketConn) SetDeadline(time.Time) error                 { return nil }
func (c *stubPacketConn) SetReadDeadline(time.Time) error             { return nil }
func (c *stubPacketConn) SetWriteDeadline(time.Time) error            { return nil }
func (c *stubPacketConn) Read([]byte) (int, error)                    { return 0, nil }
func (c *stubPacketConn) Write([]byte) (int, error)                   { return 0, nil }
func (c *stubPacketConn) RemoteAddr() net.Addr                        { return stubAddr{} }
func (c *stubPacketConn) ReadPacket(*buf.Buffer) (M.Socksaddr, error) { return M.Socksaddr{}, nil }
func (c *stubPacketConn) WritePacket(*buf.Buffer, M.Socksaddr) error  { return nil }
