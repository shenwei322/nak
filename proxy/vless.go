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

	"github.com/shenwei322/nak/config"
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
	tlsClient *nodeTLS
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

	tlsClient, err := newNodeTLS(entry)
	if err != nil {
		return nil, fmt.Errorf("vless tls: %w", err)
	}

	return &vlessDialer{
		name:      entry.Name,
		address:   net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		entry:     entry,
		client:    client,
		tlsClient: tlsClient,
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

	transport, err := dialNodeTransport(ctx, d.entry, d.tlsClient)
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

// verifyPinnedCertificate installs a check that accepts only the certificate whose
// SHA-256 fingerprint the profile declares. The pin replaces CA validation because
// a CDN-fronted node presents a certificate for a different name than it is dialed
// by, and the profile's SNI names that host.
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
