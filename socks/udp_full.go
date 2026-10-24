//go:build full

package socks

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/shenwei322/nak/proxy"
)

// udpSupported tells the relay whether this build accepts UDP ASSOCIATE.
func udpSupported() bool { return true }

const (
	udpPacketSize = 64 * 1024
	// udpAssociationIdle ends an association whose control connection has gone
	// quiet. The spec ties the association to the TCP connection; a client that
	// never closes it must not pin a socket for the life of the process.
	udpAssociationIdle = 5 * time.Minute
)

// serveUDPAssociate runs one SOCKS5 UDP association. The TCP connection is the
// association's lifetime: closing it is how the relay learns to stop, and the
// client is required to keep it open for as long as it wants datagrams.
func (s *Server) serveUDPAssociate(control net.Conn, _ string) {
	host, _, err := net.SplitHostPort(s.endpoint.Address)
	if err != nil {
		host = ""
	}
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(host)})
	if err != nil {
		s.logger.Warn("udp associate: bind failed", "region", s.endpoint.Region, "error", err)
		_ = writeReply(control, replyGeneralFailure)
		return
	}
	defer socket.Close()

	// Answering with the socket's own address is what tells the client where to
	// send. A wrong address here produces a client that transmits into a void and
	// times out with nothing to go on.
	if err := writeUDPReply(control, socket.LocalAddr()); err != nil {
		return
	}

	session := &udpSession{server: s, socket: socket, conns: map[string]proxy.UDPConn{}}
	defer session.close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		_ = control.SetReadDeadline(time.Now().Add(udpAssociationIdle))
		_, _ = io.Copy(io.Discard, control)
		_ = socket.Close()
	}()

	session.run()
}

func writeUDPReply(control net.Conn, addr net.Addr) error {
	udpAddr, ok := addr.(*net.UDPAddr)
	if !ok {
		return fmt.Errorf("udp associate: unexpected local address %v", addr)
	}

	buf := []byte{0x05, 0x00, 0x00}
	if v4 := udpAddr.IP.To4(); v4 != nil {
		buf = append(buf, 0x01)
		buf = append(buf, v4...)
	} else {
		buf = append(buf, 0x04)
		buf = append(buf, udpAddr.IP.To16()...)
	}
	buf = binary.BigEndian.AppendUint16(buf, uint16(udpAddr.Port))

	_, err := control.Write(buf)
	return err
}

// udpSession holds one association's state: the client's UDP address once it is
// known, and one datagram path per destination.
type udpSession struct {
	server *Server
	socket *net.UDPConn

	mu     sync.Mutex
	client *net.UDPAddr
	conns  map[string]proxy.UDPConn
}

func (u *udpSession) run() {
	buf := make([]byte, udpPacketSize)
	for {
		n, from, err := u.socket.ReadFromUDP(buf)
		if err != nil {
			return
		}

		// The first datagram fixes the client address. Anything from a different
		// source afterwards is dropped: an open relay would let any host on the
		// same network use this association.
		u.mu.Lock()
		if u.client == nil {
			u.client = from
		}
		client := u.client
		u.mu.Unlock()
		if client.IP.Equal(from.IP) && client.Port == from.Port {
			// proceed
		} else {
			continue
		}

		target, payload, err := parseUDPRequest(buf[:n])
		if err != nil {
			u.server.logger.Debug("udp associate: bad datagram", "error", err)
			continue
		}

		conn := u.connFor(target)
		if conn == nil {
			continue
		}
		if err := conn.WriteTo(payload, target); err != nil {
			u.server.logger.Debug("udp associate: send failed", "target", target, "error", err)
		}
	}
}

func (u *udpSession) connFor(target string) proxy.UDPConn {
	u.mu.Lock()
	defer u.mu.Unlock()

	if conn, ok := u.conns[target]; ok {
		return conn
	}

	label, direct := u.server.routeFor(target)

	var (
		conn proxy.UDPConn
		err  error
	)
	if direct {
		conn, err = newDirectUDPConn(target)
	} else {
		if u.server.manager == nil {
			return nil
		}
		bound, ok := u.server.manager.RegionByTarget(label)
		if !ok {
			u.server.logger.Warn("udp associate: unknown region", "target", label)
			return nil
		}
		conn, _, err = u.server.manager.AcquireUDP(context.Background(), bound, target)
	}
	if err != nil {
		u.server.logger.Warn("udp associate: no datagram path", "target", target, "error", err)
		return nil
	}

	u.conns[target] = conn
	go u.readReplies(conn)
	return conn
}

func (u *udpSession) readReplies(conn proxy.UDPConn) {
	buf := make([]byte, udpPacketSize)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}

		packet, err := buildUDPResponse(from, buf[:n])
		if err != nil {
			continue
		}

		u.mu.Lock()
		client := u.client
		u.mu.Unlock()
		if client == nil {
			continue
		}
		if _, err := u.socket.WriteToUDP(packet, client); err != nil {
			return
		}
	}
}

func (u *udpSession) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, conn := range u.conns {
		_ = conn.Close()
	}
	u.conns = map[string]proxy.UDPConn{}
}

// parseUDPRequest splits a SOCKS5 datagram into its destination and payload.
// Fragmented datagrams are refused: reassembly is optional in the spec and no
// client this kernel serves sends them.
func parseUDPRequest(packet []byte) (string, []byte, error) {
	if len(packet) < 4 {
		return "", nil, fmt.Errorf("datagram is %d bytes, too short for a header", len(packet))
	}
	if packet[2] != 0x00 {
		return "", nil, fmt.Errorf("fragmented datagrams are not supported")
	}

	offset := 4
	var host string
	switch packet[3] {
	case 0x01:
		if len(packet) < offset+4+2 {
			return "", nil, fmt.Errorf("truncated ipv4 destination")
		}
		host = net.IP(packet[offset : offset+4]).String()
		offset += 4
	case 0x03:
		if len(packet) < offset+1 {
			return "", nil, fmt.Errorf("truncated domain length")
		}
		length := int(packet[offset])
		offset++
		if len(packet) < offset+length+2 {
			return "", nil, fmt.Errorf("truncated domain destination")
		}
		host = string(packet[offset : offset+length])
		offset += length
	case 0x04:
		if len(packet) < offset+16+2 {
			return "", nil, fmt.Errorf("truncated ipv6 destination")
		}
		host = net.IP(packet[offset : offset+16]).String()
		offset += 16
	default:
		return "", nil, fmt.Errorf("unknown address type %#x", packet[3])
	}

	port := binary.BigEndian.Uint16(packet[offset : offset+2])
	offset += 2
	return net.JoinHostPort(host, strconv.Itoa(int(port))), packet[offset:], nil
}

func buildUDPResponse(from string, payload []byte) ([]byte, error) {
	host, portText, err := net.SplitHostPort(from)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("udp associate: bad reply port %q", portText)
	}

	buf := []byte{0x00, 0x00, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			buf = append(buf, 0x01)
			buf = append(buf, v4...)
		} else {
			buf = append(buf, 0x04)
			buf = append(buf, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, fmt.Errorf("udp associate: reply host too long")
		}
		buf = append(buf, 0x03, byte(len(host)))
		buf = append(buf, host...)
	}
	buf = binary.BigEndian.AppendUint16(buf, uint16(port))
	return append(buf, payload...), nil
}

// directUDPConn is the DIRECT path for datagrams: one connected socket per
// destination, which is all a single target needs.
type directUDPConn struct {
	socket *net.UDPConn
}

func newDirectUDPConn(target string) (proxy.UDPConn, error) {
	addr, err := net.ResolveUDPAddr("udp", target)
	if err != nil {
		return nil, err
	}
	socket, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		return nil, err
	}
	return &directUDPConn{socket: socket}, nil
}

func (c *directUDPConn) WriteTo(payload []byte, _ string) error {
	_, err := c.socket.Write(payload)
	return err
}

func (c *directUDPConn) ReadFrom(buf []byte) (int, string, error) {
	n, addr, err := c.socket.ReadFromUDP(buf)
	if err != nil {
		return 0, "", err
	}
	return n, addr.String(), nil
}

func (c *directUDPConn) Close() error { return c.socket.Close() }
