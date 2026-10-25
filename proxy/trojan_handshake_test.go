package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// The trojan tests used to stop at the constructor, so DialContext had never actually
// run. This drives it against a server that parses the request from the wire format in
// the specification rather than from this repository's writer: the two halves were
// written separately, and a mismatch in the hash, the delimiter, or the address encoding
// shows up as a failed assertion instead of as two stubs agreeing with each other.
//
// It is still a server in this repository, so the matrix calls it 自建制 rather than a
// real counterpart. What it does prove is that every branch of DialContext executes:
// dial, TLS, hash, header, relay.

const trojanPassword = "correct horse battery staple"

// trojanPasswordHex is what the server expects to read: SHA-224 of the password, hex.
func trojanPasswordHex(password string) string {
	digest := sha256.Sum224([]byte(password))
	return hex.EncodeToString(digest[:])
}

// selfSignedTLS builds a throwaway certificate. The client skips verification in these
// tests, so the contents matter only in that they parse.
func selfSignedTLS(t *testing.T) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "trojan-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// trojanServerOnce accepts one connection, validates the request exactly as the spec
// describes it, answers CRLF as a real server does, then echoes.
func trojanServerOnce(t *testing.T, listener net.Listener, password string, received chan<- string) {
	t.Helper()

	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()

	// 56 hex characters, then CRLF.
	digest := make([]byte, 56)
	if _, err := io.ReadFull(conn, digest); err != nil {
		t.Errorf("read password hash: %v", err)
		return
	}
	crlf := make([]byte, 2)
	if _, err := io.ReadFull(conn, crlf); err != nil {
		t.Errorf("read hash terminator: %v", err)
		return
	}
	if string(crlf) != "\r\n" {
		t.Errorf("hash terminator is %q, want CRLF", crlf)
		return
	}
	want := trojanPasswordHex(password)
	if string(digest) != want {
		t.Errorf("password hash %q, want %q", digest, want)
		return
	}

	// Command, address type, length, host, port, CRLF.
	prefix := make([]byte, 3)
	if _, err := io.ReadFull(conn, prefix); err != nil {
		t.Errorf("read request prefix: %v", err)
		return
	}
	if prefix[0] != 0x01 {
		t.Errorf("command is %#x, want CONNECT", prefix[0])
		return
	}
	if prefix[1] != 0x03 {
		t.Errorf("address type is %#x, want domain", prefix[1])
		return
	}

	host := make([]byte, int(prefix[2]))
	if _, err := io.ReadFull(conn, host); err != nil {
		t.Errorf("read host: %v", err)
		return
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(conn, port); err != nil {
		t.Errorf("read port: %v", err)
		return
	}
	if _, err := io.ReadFull(conn, crlf); err != nil {
		t.Errorf("read request terminator: %v", err)
		return
	}

	received <- fmt.Sprintf("%s:%d", host, int(port[0])<<8|int(port[1]))

	// A real trojan server does not answer a successful CONNECT; the stream simply
	// becomes the relay. Anything written after this point is echoed.
	_, _ = io.Copy(conn, conn)
}

func TestTrojanDialerCompletesHandshake(t *testing.T) {
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{selfSignedTLS(t)},
	})
	require.NoError(t, err)
	defer listener.Close()

	received := make(chan string, 1)
	go trojanServerOnce(t, listener, trojanPassword, received)

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newTrojanDialer(config.ProxyEntry{
		Name:           "trojan-a",
		Type:           "trojan",
		Server:         host,
		Port:           port,
		Password:       trojanPassword,
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:8443")
	require.NoError(t, err)
	defer conn.Close()

	select {
	case destination := <-received:
		assert.Equal(t, "example.com:8443", destination,
			"the server parsed a different destination than the caller asked for")
	case <-time.After(5 * time.Second):
		require.Fail(t, "the server never received a complete request")
	}

	payload := []byte("through trojan")
	_, err = conn.Write(payload)
	require.NoError(t, err)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply := make([]byte, len(payload))
	_, err = io.ReadFull(conn, reply)
	require.NoError(t, err, "the relay path never carried the echo back")
	assert.Equal(t, string(payload), string(reply))
}

// TestTrojanDialerFailsOnWrongPassword is the shape a provider rotation produces: the
// client builds a request the server refuses, and the connection yields an error rather
// than silently carrying nothing.
func TestTrojanDialerFailsOnWrongPassword(t *testing.T) {
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{selfSignedTLS(t)},
	})
	require.NoError(t, err)
	defer listener.Close()

	// A separate server that drops the connection instead of reporting a mismatch: the
	// mismatch is what this test provokes, so t.Errorf would fail the test it is meant
	// to pass.
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		digest := make([]byte, 56)
		if _, readErr := io.ReadFull(conn, digest); readErr != nil {
			return
		}
		_, _ = io.ReadFull(conn, make([]byte, 2))
		if string(digest) != trojanPasswordHex("the-real-password") {
			return // drop, exactly as a real server does
		}
		_, _ = io.Copy(conn, conn)
	}()

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newTrojanDialer(config.ProxyEntry{
		Name:           "trojan-bad",
		Type:           "trojan",
		Server:         host,
		Port:           port,
		Password:       "a-different-password",
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, "example.com:8443")
	require.NoError(t, err, "the client cannot know the password is wrong before writing")
	defer conn.Close()

	// The server drops the connection; the echo never arrives.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _ = conn.Write([]byte("hello"))
	reply := make([]byte, 16)
	_, err = conn.Read(reply)
	require.Error(t, err)
}

// selfSignedPEM returns the same key pair as PEM text. sing-box takes certificates as
// strings rather than as a tls.Certificate, and generating a second pair would mean the two
// servers could drift apart.
func selfSignedPEM(t *testing.T) (certPEM string, keyPEM string) {
	t.Helper()

	certificate := selfSignedTLS(t)

	certBlock := &pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]}
	keyDER, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	require.NoError(t, err)
	keyBlock := &pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}

	return string(pem.EncodeToMemory(certBlock)), string(pem.EncodeToMemory(keyBlock))
}
