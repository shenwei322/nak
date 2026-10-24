package proxy

import "context"

// UDPConn carries datagrams to arbitrary destinations through one node.
//
// net.Conn models a stream, so a datagram node needs its own narrow interface:
// WriteTo names the destination per packet, and ReadFrom reports who answered.
// Forcing datagrams through net.Conn would have meant inventing framing that the
// node protocol already defines.
//
// The interface lives outside the build tag so region can name it in both builds.
// Only the implementations are tagged: the lite build has no datagram path, and a
// type that does not exist there would have forced region to duplicate its node
// selection logic behind another tag.
type UDPConn interface {
	WriteTo(payload []byte, address string) error
	ReadFrom(buf []byte) (n int, from string, err error)
	Close() error
}

// UDPDialer is implemented by nodes that can carry datagrams. A node without it
// makes a UDP association fail with a named reason instead of accepting the
// association and dropping every packet.
type UDPDialer interface {
	DialUDP(ctx context.Context) (UDPConn, error)
}

// UDPDialerTo is the per-target form. vless carries the destination in its request
// header rather than in each datagram, so a packet tunnel is bound to one target
// and cannot be reused for another. socks5 and trojan implement the plain
// UDPDialer instead, where every datagram names its own destination.
type UDPDialerTo interface {
	DialUDPTo(ctx context.Context, address string) (UDPConn, error)
}

// UDPPacketOverhead is the room a SOCKS5 datagram header can need: three reserved
// and fragment bytes, one address type, one length byte plus a full domain, and two
// port bytes. Callers size reply buffers by this so nothing is truncated silently.
const UDPPacketOverhead = 3 + 1 + 1 + 255 + 2
