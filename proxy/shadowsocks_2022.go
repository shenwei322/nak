//go:build full

package proxy

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/metacubex/sing-shadowsocks"
	shadowsocks2022 "github.com/metacubex/sing-shadowsocks/shadowaead_2022"
	M "github.com/metacubex/sing/common/metadata"

	"github.com/shenwei322/nak/config"
)

// isShadowsocks2022 reports whether a cipher belongs to the 2022 spec. The two specs
// share a profile key but nothing else: 2022 replaces the HKDF-SHA1 key schedule with
// BLAKE3, adds a plaintext session id, and authenticates a timestamp against replay.
// Treating one as the other produces a connection that fails with a MAC error rather
// than a message anyone can act on.
func isShadowsocks2022(method string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(method)), "2022-")
}

// shadowsocks2022Dialer wraps the library's Method. The 2022 handshake is not something
// to reimplement here: the replay window and the timestamp check are the parts a
// from-scratch version gets subtly wrong, and a wrong version still works against
// itself.
type shadowsocks2022Dialer struct {
	name     string
	address  string
	method   shadowsocks.Method
	dialNode func(ctx context.Context) (net.Conn, error)
}

func newShadowsocks2022Dialer(entry config.ProxyEntry) (Dialer, error) {
	method, err := shadowsocks2022.NewWithPassword(
		strings.ToLower(strings.TrimSpace(entry.Cipher)),
		entry.Password,
		time.Now,
	)
	if err != nil {
		return nil, fmt.Errorf("shadowsocks 2022 node %q: %w", entry.Name, err)
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	address := net.JoinHostPort(entry.Server, fmt.Sprint(entry.Port))
	return &shadowsocks2022Dialer{
		name:    entry.Name,
		address: address,
		method:  method,
		dialNode: func(ctx context.Context) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", address)
		},
	}, nil
}

func (d *shadowsocks2022Dialer) Name() string { return d.name }

func (d *shadowsocks2022Dialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	destination := M.ParseSocksaddr(address)
	if !destination.IsValid() {
		return nil, fmt.Errorf("invalid destination %q", address)
	}

	transport, err := d.dialNode(ctx)
	if err != nil {
		return nil, fmt.Errorf("shadowsocks 2022 dial %s: %w", d.address, err)
	}

	// DialConn writes the header and hands back a connection that speaks plaintext.
	// A failure here means the handshake could not be constructed, so the socket must
	// be closed rather than left for the caller to discover it is unusable.
	conn, err := d.method.DialConn(transport, destination)
	if err != nil {
		transport.Close()
		return nil, fmt.Errorf("shadowsocks 2022 handshake: %w", err)
	}
	return conn, nil
}

var _ Dialer = (*shadowsocks2022Dialer)(nil)
