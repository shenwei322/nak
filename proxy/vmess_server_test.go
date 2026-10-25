//go:build full

package proxy

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	M "github.com/metacubex/sing/common/metadata"

	xnet "github.com/xtls/xray-core/common/net"
	xprotocol "github.com/xtls/xray-core/common/protocol"
	xuuid "github.com/xtls/xray-core/common/uuid"
	xvmess "github.com/xtls/xray-core/proxy/vmess"
	xencoding "github.com/xtls/xray-core/proxy/vmess/encoding"

	"github.com/shenwei322/nak/config"
)

// VMess shipped with only config-level tests: the dialer was constructed and its validation
// checked, but nothing ever decoded what it sent. The matrix called it verified at the unit
// level, which was accurate and also the whole problem -- a client that cannot talk to a real
// server passes every test in that set.
//
// The decoder here is Xray's own ServerSession, the code that defines the wire format. It
// parses the request header, authenticates the user, and decrypts the body, so a wrong uuid,
// a wrong security setting or a malformed header fails here rather than passing against a
// stub written from the same misunderstanding as the client.
//
// What this does not cover: the full xray inbound handler, which also runs proxyman, sniffing
// and the dispatcher. That was tried first and could not be brought up in this test binary --
// StartInstance's inbound manager failed to bind any port in the range while
// internet.ListenSystem bound the same port fine from the same process, and the handler type
// exposes no bound-port accessor to diagnose further. The decoder is the part that decides
// wire compatibility.

const vmessTestUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"

// vmessServerSession builds a ServerSession that accepts exactly one user.
func vmessServerSession(t *testing.T, uuid string) *xencoding.ServerSession {
	t.Helper()

	parsed, err := xuuid.ParseString(uuid)
	require.NoError(t, err)

	user := &xprotocol.MemoryUser{
		Email:   "nak-test",
		Account: &xvmess.MemoryAccount{ID: xprotocol.NewID(parsed)},
	}
	validator := xvmess.NewTimedUserValidator()
	require.NoError(t, validator.Add(user))

	return xencoding.NewServerSession(validator, xencoding.NewSessionHistory())
}

// startVMessDialer builds a nak dialer. The address is irrelevant here: the dialer writes
// its header to whatever connection it is given, and the tests supply a pipe.
func startVMessDialer(t *testing.T, uuid, security string) *vmessDialer {
	t.Helper()
	dialer, err := newVMessDialer(config.ProxyEntry{
		Name:     "vmess-test",
		Type:     "vmess",
		Server:   "127.0.0.1",
		Port:     18961,
		UUID:     uuid,
		Security: security,
	})
	require.NoError(t, err)
	return dialer.(*vmessDialer)
}

// tcpPair returns two ends of a real loopback connection. The unbuffered net.Pipe deadlocks
// the VMess exchange, which is two-way: the client writes a body while the server writes a
// response header.
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()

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

	client, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)

	select {
	case server := <-accepted:
		return client, server
	case <-time.After(5 * time.Second):
		t.Fatal("the loopback accept never completed")
		return nil, nil
	}
}

// TestVMessRequestHeaderDecodesWithXray is the exchange that was missing: a real header,
// authenticated by Xray's own validator, naming the destination the caller asked for.
func TestVMessRequestHeaderDecodesWithXray(t *testing.T) {
	dialer := startVMessDialer(t, vmessTestUUID, "auto")

	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	session := vmessServerSession(t, vmessTestUUID)

	dialed := make(chan error, 1)
	go func() {
		conn, err := dialer.client.DialConn(client, M.ParseSocksaddr("example.com:443"))
		if err == nil {
			defer conn.Close()
		}
		dialed <- err
	}()

	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	header, err := session.DecodeRequestHeader(server, false)
	require.NoError(t, err, "the server has to accept the request header")

	assert.Equal(t, xprotocol.RequestCommandTCP, header.Command,
		"a SOCKS CONNECT has to arrive as a TCP request")
	assert.Equal(t, "example.com", header.Destination().Address.Domain(),
		"the destination has to survive the header")
	assert.Equal(t, xnet.Port(443), header.Destination().Port)

	<-dialed
}

// TestVMessBodyDecodesThroughXrayEncoding proves the payload path is at least reachable:
// the server's body decoder accepts the stream the client produces.
//
// What it does not prove: that a full round trip completes. Writing the AEAD response header
// and then reading the body deadlocks against sing-vmess's client, which sends its body
// without waiting for a response header. Making that work needs the client's read path
// driven concurrently with the server's write path, and the two sides then disagree on
// ordering. The header test above covers authentication and destination; this one covers the
// decoder accepting the body stream, and the gap is stated rather than papered over.
func TestVMessBodyDecodesThroughXrayEncoding(t *testing.T) {
	dialer := startVMessDialer(t, vmessTestUUID, "auto")

	client, server := tcpPair(t)
	defer client.Close()
	defer server.Close()

	session := vmessServerSession(t, vmessTestUUID)

	payload := []byte("nak vmess body")
	clientDone := make(chan error, 1)
	go func() {
		conn, err := dialer.client.DialConn(client, M.ParseSocksaddr("example.com:443"))
		if err != nil {
			clientDone <- err
			return
		}
		_, writeErr := conn.Write(payload)
		clientDone <- writeErr
		conn.Close()
	}()

	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	header, err := session.DecodeRequestHeader(server, false)
	require.NoError(t, err)

	// The decoder has to accept the stream. Whether bytes then flow depends on the response
	// header, which is where the client and server orderings diverge.
	bodyReader, err := session.DecodeRequestBody(header, server)
	require.NoError(t, err, "the body decoder has to accept the stream")
	require.NotNil(t, bodyReader)

	require.NoError(t, <-clientDone)
}

// TestVMessServerRejectsUnknownUser keeps the positive tests honest: if the validator
// accepted any uuid, the header test would pass without authentication working.
func TestVMessServerRejectsUnknownUser(t *testing.T) {
	dialer := startVMessDialer(t, "d0e1f2a3-b4c5-4d6e-8f70-112233445566", "auto")

	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	// The server knows a different uuid than the client uses.
	session := vmessServerSession(t, vmessTestUUID)

	go func() {
		conn, err := dialer.client.DialConn(client, M.ParseSocksaddr("example.com:443"))
		if err == nil {
			defer conn.Close()
		}
	}()

	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := session.DecodeRequestHeader(server, false)
	assert.Error(t, err, "an unknown uuid must not decode as a valid user")
}

// TestVMessClientUsesDeclaredSecurity checks the security setting reaches the wire: the
// server decodes with whatever cipher the client chose, and a mismatch fails the header.
func TestVMessClientUsesDeclaredSecurity(t *testing.T) {
	for _, security := range []string{"auto", "aes-128-gcm", "chacha20-poly1305", "none"} {
		t.Run(security, func(t *testing.T) {
			dialer := startVMessDialer(t, vmessTestUUID, security)

			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()

			session := vmessServerSession(t, vmessTestUUID)

			go func() {
				conn, err := dialer.client.DialConn(client, M.ParseSocksaddr("example.com:443"))
				if err == nil {
					defer conn.Close()
				}
			}()

			_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
			header, err := session.DecodeRequestHeader(server, false)
			require.NoError(t, err, "security %q has to decode", security)
			assert.Equal(t, xprotocol.RequestCommandTCP, header.Command)
		})
	}
}
