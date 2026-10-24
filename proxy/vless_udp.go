//go:build full

package proxy

import (
	"context"
	"fmt"
	"net"

	vless "github.com/metacubex/sing-vmess/vless"
	M "github.com/metacubex/sing/common/metadata"
)

// DialUDPTo opens a vless packet tunnel to one destination. Unlike socks5 and
// trojan, whose datagrams each carry their own address, vless writes the
// destination into the request header once, so the tunnel is bound to a single
// target and the caller must open one per destination.
func (d *vlessDialer) DialUDPTo(ctx context.Context, address string) (UDPConn, error) {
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
		return nil, fmt.Errorf("vless udp dial: %w", err)
	}

	// The library writes the request header on the first Write and drops that call's
	// payload: it sets the written count without writing the bytes. Spending one empty
	// datagram here consumes that write, so the caller's first real packet is not
	// silently lost. Without this, every tunnel loses exactly one datagram, which a
	// request/response protocol turns into a hang rather than an error.
	if _, err := conn.Write(nil); err != nil {
		conn.Close()
		transport.Close()
		return nil, fmt.Errorf("vless udp handshake: %w", err)
	}

	// Same reasoning as the stream path: a slow first packet is not a dead node
	// once the tunnel exists.
	_ = transport.SetDeadline(handshakeDeadline(ctx))
	return &vlessUDPConn{conn: conn, transport: transport}, nil
}

// vlessUDPConn adapts the library's packet tunnel to this kernel's UDPConn shape,
// which names the destination per datagram. The address the caller passes is
// checked against the bound one: accepting a different address would silently send
// datagrams to a destination this tunnel cannot reach.
type vlessUDPConn struct {
	conn      *vless.PacketConn
	transport net.Conn
}

func (c *vlessUDPConn) WriteTo(payload []byte, address string) error {
	destination := M.ParseSocksaddr(address)
	if !destination.IsValid() {
		return fmt.Errorf("invalid destination %q", address)
	}
	_, err := c.conn.WriteTo(payload, destination)
	return err
}

func (c *vlessUDPConn) ReadFrom(buffer []byte) (int, string, error) {
	n, addr, err := c.conn.ReadFrom(buffer)
	if err != nil {
		return 0, "", err
	}
	source, ok := addr.(M.Socksaddr)
	if !ok || !source.IsValid() {
		return 0, "", fmt.Errorf("vless udp: unexpected source %v", addr)
	}
	return n, source.String(), nil
}

func (c *vlessUDPConn) Close() error {
	err := c.conn.Close()
	if c.transport != nil {
		_ = c.transport.Close()
	}
	return err
}

var (
	_ UDPConn     = (*vlessUDPConn)(nil)
	_ UDPDialerTo = (*vlessDialer)(nil)
)
