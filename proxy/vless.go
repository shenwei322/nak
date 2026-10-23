package proxy

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/metacubex/sing-vmess/vless"
	M "github.com/metacubex/sing/common/metadata"

	"github.com/QuantumNous/nak/config"
)

// vlessDialer carries traffic through a VLESS node.
//
// Most subscription nodes are CDN-fronted and use the WebSocket transport, so the
// dialer has to distinguish a plain TLS stream from a WebSocket tunnel. Dialing a
// WebSocket node as plain TLS produces a connection the server rejects, which is
// why the transport is read from the profile rather than assumed.
type vlessDialer struct {
	name      string
	address   string
	entry     config.ProxyEntry
	client    *vless.Client
	tlsConfig *tls.Config
}

func newVLESSDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("vless node needs server and port")
	}
	if entry.UUID == "" {
		return nil, fmt.Errorf("vless node needs a uuid")
	}

	client, err := vless.NewClient(entry.UUID, entry.Flow, nil)
	if err != nil {
		return nil, fmt.Errorf("vless client: %w", err)
	}

	// A node may reach the CDN over plain TCP and only wrap the WebSocket in TLS,
	// so the TLS decision follows the "tls" flag, not the transport.
	var tlsConfig *tls.Config
	if entry.TLS {
		tlsConfig = &tls.Config{
			ServerName:         entry.TLSServerName(),
			InsecureSkipVerify: entry.SkipCertVerify,
			MinVersion:         tls.VersionTLS12,
			// HTTP/2 must not be offered for a WebSocket handshake, and VLESS over
			// plain TLS carries its own framing.
			NextProtos: []string{"http/1.1"},
		}
		if pinned := strings.TrimSpace(entry.Fingerprint); pinned != "" {
			verifyPinnedCertificate(tlsConfig, pinned)
		}
	}

	return &vlessDialer{
		name:      entry.Name,
		address:   net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		entry:     entry,
		client:    client,
		tlsConfig: tlsConfig,
	}, nil
}

func (d *vlessDialer) Name() string { return d.name }

func (d *vlessDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	// SocksaddrFrom parses an IP literal or keeps the hostname for the remote
	// side to resolve, which is required for geo-targeted endpoints.
	destination := M.ParseSocksaddr(address)
	if !destination.IsValid() {
		return nil, fmt.Errorf("invalid destination %q", address)
	}

	transport, err := d.dialTransport(ctx)
	if err != nil {
		return nil, err
	}

	conn, err := d.client.DialConn(transport, destination)
	if err != nil {
		transport.Close()
		return nil, fmt.Errorf("vless dial: %w", err)
	}

	// Clear the handshake deadline so a slow first answer is not treated as a dead
	// node once the tunnel is established.
	_ = transport.SetDeadline(handshakeDeadline(ctx))
	return conn, nil
}

// dialTransport opens the byte stream VLESS runs over: either a WebSocket tunnel
// or a plain (optionally TLS) TCP connection.
func (d *vlessDialer) dialTransport(ctx context.Context) (net.Conn, error) {
	if d.entry.UsesWebSocket() {
		return dialWebSocket(ctx, d.entry, d.tlsConfig)
	}

	rawConn, err := dialTCP(ctx, d.address)
	if err != nil {
		return nil, err
	}

	if d.tlsConfig == nil {
		return rawConn, nil
	}

	_ = rawConn.SetDeadline(handshakeDeadline(ctx))
	tlsConn := tls.Client(rawConn, d.tlsConfig)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		rawConn.Close()
		return nil, fmt.Errorf("vless tls handshake: %w", err)
	}
	return tlsConn, nil
}

// verifyPinnedCertificate installs a check that accepts only the certificate whose
// SHA-256 fingerprint the profile declares. The pin replaces CA validation because
// a CDN-fronted node presents a certificate for a different name than it is dialed
// by, and the profile's SI names that host.
func verifyPinnedCertificate(tlsConfig *tls.Config, expectedHex string) {
	want := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expectedHex), ":", ""))

	tlsConfig.InsecureSkipVerify = true
	tlsConfig.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return fmt.Errorf("pinned certificate: server presented none")
		}
		got := sha256.Sum256(rawCerts[0])
		if hex.EncodeToString(got[:]) != want {
			return fmt.Errorf("pinned certificate mismatch: got %s", hex.EncodeToString(got[:]))
		}
		return nil
	}
}
