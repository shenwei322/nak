package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/shenwei322/nak/config"
)

// trojanDialer carries traffic through a Trojan node, which is TLS with a
// password-authenticated request header.
type trojanDialer struct {
	name      string
	address   string
	password  string
	entry     config.ProxyEntry
	tlsClient *nodeTLS
}

func newTrojanDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("trojan node needs server and port")
	}
	if entry.Password == "" {
		return nil, fmt.Errorf("trojan node needs a password")
	}

	// Trojan is TLS by definition. A profile that omits the flag still gets TLS
	// rather than a plaintext connection the server would reject.
	entry.TLS = true
	tlsClient, err := newNodeTLS(entry)
	if err != nil {
		return nil, fmt.Errorf("trojan tls: %w", err)
	}

	return &trojanDialer{
		name:      entry.Name,
		address:   net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		password:  entry.Password,
		entry:     entry,
		tlsClient: tlsClient,
	}, nil
}

func (d *trojanDialer) Name() string { return d.name }

func (d *trojanDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("split destination: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("destination port: %w", err)
	}

	transport, err := dialNodeTransport(ctx, d.entry, d.tlsClient)
	if err != nil {
		return nil, err
	}

	_ = transport.SetDeadline(handshakeDeadline(ctx))

	if len(host) > 255 {
		transport.Close()
		return nil, fmt.Errorf("trojan destination hostname too long")
	}

	// The request is the password hash, CRLF, the SOCKS-style address, CRLF.
	digest := sha256.Sum224([]byte(d.password))
	var header []byte
	header = append(header, []byte(hex.EncodeToString(digest[:]))...)
	header = append(header, '\r', '\n', 0x01, 0x03, byte(len(host)))
	header = append(header, host...)
	header = append(header, byte(port>>8), byte(port))
	header = append(header, '\r', '\n')

	if _, err := transport.Write(header); err != nil {
		transport.Close()
		return nil, fmt.Errorf("trojan request: %w", err)
	}

	_ = transport.SetDeadline(time.Time{})
	return transport, nil
}
