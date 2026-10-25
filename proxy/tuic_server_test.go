//go:build full

package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sbtls "github.com/sagernet/sing-box/common/tls"
	sblog "github.com/sagernet/sing-box/log"
	sboption "github.com/sagernet/sing-box/option"
	singtuic "github.com/sagernet/sing-quic/tuic"
	sbjson "github.com/sagernet/sing/common/json"
	"github.com/sagernet/sing/common/json/badoption"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"github.com/shenwei322/nak/config"
)

// TUIC had four tests and all of them were config-level: the dialer was built, its defaults
// checked, a bad uuid rejected. Nothing ever completed an authentication with a real server,
// which is the same gap VMess had before the decoder tests were added.
//
// The server here is sing-quic's own tuic.Service, the implementation sing-box runs. It
// authenticates with the uuid and password the client sends, so a wrong token, a wrong ALPN
// or a broken command head fails here rather than against a stub.

const (
	tuicTestUUID     = "b831381d-6324-4d53-ad4f-8cda48b30811"
	tuicTestPassword = "nak-tuic-test-password"
)

// pemPair turns the shared throwaway certificate into the PEM pair sing-box wants.
func pemPair(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "tuic-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

// tuicEchoHandler accepts whatever the client asks for and echoes it back. It is what the
// service calls once authentication succeeded.
type tuicEchoHandler struct {
	connected chan M.Socksaddr
}

func (h *tuicEchoHandler) NewConnectionEx(ctx context.Context, conn net.Conn, source M.Socksaddr, destination M.Socksaddr, onClose N.CloseHandlerFunc) {
	select {
	case h.connected <- destination:
	default:
	}
	go func() {
		defer conn.Close()
		if onClose != nil {
			defer onClose(nil)
		}
		_, _ = io.Copy(conn, conn)
	}()
}

func (h *tuicEchoHandler) NewPacketConnectionEx(ctx context.Context, conn N.PacketConn, source M.Socksaddr, destination M.Socksaddr, onClose N.CloseHandlerFunc) {
	if onClose != nil {
		defer onClose(nil)
	}
	_ = conn.Close()
}

// startTUICServer brings up sing-quic's tuic service on a loopback UDP socket.
func startTUICServer(t *testing.T, uuid, password string) (string, *tuicEchoHandler, func()) {
	t.Helper()

	certPEM, keyPEM := pemPair(t)
	serverTLS, err := sbtls.NewServer(context.Background(), sblog.StdLogger(), sboption.InboundTLSOptions{
		Enabled:     true,
		ServerName:  "tuic-test",
		ALPN:        badoption.Listable[string]{"h3"},
		Certificate: badoption.Listable[string]{certPEM},
		Key:         badoption.Listable[string]{keyPEM},
	})
	require.NoError(t, err)
	require.NoError(t, serverTLS.Start())

	packetConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)

	handler := &tuicEchoHandler{connected: make(chan M.Socksaddr, 4)}

	service, err := singtuic.NewService[int](singtuic.ServiceOptions{
		Context:           context.Background(),
		Logger:            sblog.StdLogger(),
		TLSConfig:         serverTLS,
		CongestionControl: "cubic",
		Handler:           handler,
	})
	require.NoError(t, err)

	parsedUUID, err := parseUUID(uuid)
	require.NoError(t, err)
	service.UpdateUsers([]int{0}, [][16]byte{parsedUUID}, []string{password})

	require.NoError(t, service.Start(packetConn))

	return packetConn.LocalAddr().String(), handler, func() {
		_ = service.Close()
		_ = packetConn.Close()
		_ = serverTLS.Close()
	}
}

// startTUICDialer builds a nak TUIC dialer pointed at the given address.
func startTUICDialer(t *testing.T, address, uuid, password string) *tuicDialer {
	t.Helper()

	host, portText, err := net.SplitHostPort(address)
	require.NoError(t, err)
	port := 0
	for _, digit := range portText {
		port = port*10 + int(digit-'0')
	}

	dialer, err := newTUICDialer(config.ProxyEntry{
		Name:           "tuic-test",
		Type:           "tuic",
		Server:         host,
		Port:           port,
		UUID:           uuid,
		Password:       password,
		SkipCertVerify: true,
	})
	require.NoError(t, err)
	return dialer.(*tuicDialer)
}

// TestTUICAuthenticatesAgainstRealServer is the exchange that was missing: a QUIC handshake,
// a TUIC auth command, and a stream that carries bytes back.
func TestTUICAuthenticatesAgainstRealServer(t *testing.T) {
	address, handler, cleanup := startTUICServer(t, tuicTestUUID, tuicTestPassword)
	defer cleanup()

	dialer := startTUICDialer(t, address, tuicTestUUID, tuicTestPassword)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	require.NoError(t, err, "authentication has to complete against a real server")
	defer conn.Close()

	// The destination the client asked for has to reach the handler.
	select {
	case destination := <-handler.connected:
		assert.Equal(t, "example.com", destination.Fqdn, "the destination has to survive auth")
		assert.Equal(t, uint16(443), destination.Port)
	case <-time.After(10 * time.Second):
		t.Fatal("the server never reported a connection")
	}

	payload := []byte("nak tuic round trip")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	received := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = io.ReadFull(conn, received)
	require.NoError(t, err, "the echo has to come back through the same stream")
	assert.Equal(t, payload, received)
}

// TestTUICServerRejectsWrongPassword keeps the positive test honest: if the service accepted
// any token, the exchange above would pass without authentication working.
func TestTUICServerRejectsWrongPassword(t *testing.T) {
	address, _, cleanup := startTUICServer(t, tuicTestUUID, tuicTestPassword)
	defer cleanup()

	dialer := startTUICDialer(t, address, tuicTestUUID, "not-the-password")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:443")
	if err != nil {
		return
	}
	defer conn.Close()

	// A rejected auth surfaces as a closed stream: the write or the read has to fail.
	_, _ = conn.Write([]byte("should not arrive"))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, readErr := conn.Read(make([]byte, 16))
	assert.Error(t, readErr, "a wrong password must not produce a working stream")
}

var _ = sbjson.Unmarshal
