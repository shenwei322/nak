//go:build full

package proxy

import (
	"context"
	"fmt"
	"net"

	vmess "github.com/metacubex/sing-vmess"
	M "github.com/metacubex/sing/common/metadata"
)

// DialUDPTo opens a vmess packet tunnel to one destination. Like vless, the destination is
// written into the request header once, so the tunnel is bound to a single target and the
// caller opens one per destination. socks5 and trojan instead carry the address per
// datagram; the difference is visible in the UDPDialerTo interface.
func (d *vmessDialer) DialUDPTo(ctx context.Context, address string) (UDPConn, error) {
	destination := M.ParseSocksaddr(address)
	if !destination.IsValid() {
		return nil, fmt.Errorf("invalid destination %q", address)
	}

	transport, err := dialNodeTransport(ctx, d.entry, d.tlsClient)
	if err != nil {
		return nil, err
	}

	conn, err := d.client.DialPacketConn(transport, destination)
	if err != nil {
		transport.Close()
		return nil, fmt.Errorf("vmess udp dial: %w", err)
	}

	_ = transport.SetDeadline(handshakeDeadline(ctx))
	return &vmessUDPConn{conn: conn, transport: transport}, nil
}

// vmessUDPConn adapts the library's packet tunnel to this kernel's UDPConn shape.
type vmessUDPConn struct {
	conn      vmess.PacketConn
	transport net.Conn
}

func (c *vmessUDPConn) WriteTo(payload []byte, address string) error {
	destination := M.ParseSocksaddr(address)
	if !destination.IsValid() {
		return fmt.Errorf("invalid destination %q", address)
	}
	_, err := c.conn.WriteTo(payload, destination)
	return err
}

func (c *vmessUDPConn) ReadFrom(buffer []byte) (int, string, error) {
	n, addr, err := c.conn.ReadFrom(buffer)
	if err != nil {
		return 0, "", err
	}
	source, ok := addr.(M.Socksaddr)
	if !ok || !source.IsValid() {
		return 0, "", fmt.Errorf("vmess udp: unexpected source %v", addr)
	}
	return n, source.String(), nil
}

func (c *vmessUDPConn) Close() error {
	err := c.conn.Close()
	if c.transport != nil {
		_ = c.transport.Close()
	}
	return err
}

var (
	_ UDPConn     = (*vmessUDPConn)(nil)
	_ UDPDialerTo = (*vmessDialer)(nil)
)
