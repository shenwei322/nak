package proxy

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	vmess "github.com/metacubex/sing-vmess"
	M "github.com/metacubex/sing/common/metadata"

	uuidlib "github.com/gofrs/uuid/v5"

	"github.com/shenwei322/nak/config"
)

// vmessDialer carries traffic through a VMess node.
//
// The AEAD and legacy handshakes both live in sing-vmess, which is already a
// dependency for VLESS, so this dialer adds no library and no new crypto.
type vmessDialer struct {
	name      string
	address   string
	entry     config.ProxyEntry
	client    *vmess.Client
	tlsClient *nodeTLS
}

func newVMessDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("vmess node needs server and port")
	}
	if entry.UUID == "" {
		return nil, fmt.Errorf("vmess node needs a uuid")
	}
	// sing-vmess accepts a malformed uuid and fails at handshake time, so the
	// format is checked here where the error still names the node.
	if _, err := uuidlib.FromString(strings.TrimSpace(entry.UUID)); err != nil {
		return nil, fmt.Errorf("vmess uuid: %w", err)
	}

	security := strings.TrimSpace(entry.Security)
	if security == "" {
		security = strings.TrimSpace(entry.Cipher)
	}
	if security == "" {
		security = "auto"
	}

	client, err := vmess.NewClient(entry.UUID, security, entry.AlterID)
	if err != nil {
		return nil, fmt.Errorf("vmess client: %w", err)
	}

	tlsClient, err := newNodeTLS(entry)
	if err != nil {
		return nil, fmt.Errorf("vmess tls: %w", err)
	}

	return &vmessDialer{
		name:      entry.Name,
		address:   net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		entry:     entry,
		client:    client,
		tlsClient: tlsClient,
	}, nil
}

func (d *vmessDialer) Name() string { return d.name }

func (d *vmessDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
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
		return nil, fmt.Errorf("vmess dial: %w", err)
	}

	_ = transport.SetDeadline(handshakeDeadline(ctx))
	return conn, nil
}
