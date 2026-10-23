package proxy

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/QuantumNous/nak/config"
)

// trojanDialer carries traffic through a Trojan node, which is TLS with a
// password-authenticated request header.
type trojanDialer struct {
	name       string
	address    string
	password   string
	serverName string
	tlsConfig  *tls.Config
}

func newTrojanDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("trojan node needs server and port")
	}
	if entry.Password == "" {
		return nil, fmt.Errorf("trojan node needs a password")
	}

	serverName := entry.ServerName
	if serverName == "" {
		serverName = entry.Server
	}
	return &trojanDialer{
		name:       entry.Name,
		address:    net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		password:   entry.Password,
		serverName: serverName,
		tlsConfig: &tls.Config{
			ServerName:         serverName,
			InsecureSkipVerify: entry.SkipCertVerify,
			MinVersion:         tls.VersionTLS12,
			NextProtos:         []string{"http/1.1"},
		},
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

	rawConn, err := dialTCP(ctx, d.address)
	if err != nil {
		return nil, err
	}

	_ = rawConn.SetDeadline(handshakeDeadline(ctx))

	tlsConn := tls.Client(rawConn, d.tlsConfig)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		rawConn.Close()
		return nil, fmt.Errorf("trojan tls handshake: %w", err)
	}

	// The request is the password hash, CRLF, the SOCKS-style address, CRLF.
	digest := sha256.Sum224([]byte(d.password))
	var header []byte
	header = append(header, []byte(hex.EncodeToString(digest[:]))...)
	header = append(header, '\r', '\n', 0x01, 0x03, byte(len(host)))
	header = append(header, host...)
	header = append(header, byte(port>>8), byte(port))
	header = append(header, '\r', '\n')

	if _, err := tlsConn.Write(header); err != nil {
		rawConn.Close()
		return nil, fmt.Errorf("trojan request: %w", err)
	}

	_ = rawConn.SetDeadline(time.Time{})
	return tlsConn, nil
}
