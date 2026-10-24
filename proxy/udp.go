//go:build full

package proxy

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// socks5 UDP carries datagrams by wrapping each one in a SOCKS5 datagram header
// and sending it to the relay address the control connection negotiated. The
// control connection must outlive the datagrams: it is the only thing telling the
// server the association is still wanted.
func (d *socks5Dialer) DialUDP(ctx context.Context) (UDPConn, error) {
	control, err := dialTCP(ctx, d.address)
	if err != nil {
		return nil, err
	}
	_ = control.SetDeadline(handshakeDeadline(ctx))

	relay, err := d.udpAssociate(control)
	if err != nil {
		control.Close()
		return nil, err
	}

	// A server answering 0.0.0.0 means "the address you reached me on", which from
	// this side is the node's own address.
	host, portText, err := net.SplitHostPort(relay)
	if err != nil {
		control.Close()
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		nodeHost, _, splitErr := net.SplitHostPort(d.address)
		if splitErr != nil {
			control.Close()
			return nil, splitErr
		}
		relay = net.JoinHostPort(nodeHost, portText)
	}

	relayAddr, err := net.ResolveUDPAddr("udp", relay)
	if err != nil {
		control.Close()
		return nil, err
	}
	socket, err := net.DialUDP("udp", nil, relayAddr)
	if err != nil {
		control.Close()
		return nil, err
	}
	_ = control.SetDeadline(time.Time{})

	return &socks5UDPConn{control: control, socket: socket}, nil
}

func (d *socks5Dialer) udpAssociate(control net.Conn) (string, error) {
	method := byte(0x00)
	if d.username != "" || d.password != "" {
		method = 0x02
	}
	if _, err := control.Write([]byte{0x05, 0x01, method}); err != nil {
		return "", err
	}

	greeting := make([]byte, 2)
	if _, err := io.ReadFull(control, greeting); err != nil {
		return "", err
	}
	if greeting[0] != 0x05 {
		return "", fmt.Errorf("socks5 upstream answered version %d", greeting[0])
	}
	switch greeting[1] {
	case 0x00:
	case 0x02:
		if err := d.authenticate(control); err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("socks5 upstream chose unsupported auth method %d", greeting[1])
	}

	// 0.0.0.0:0 asks the server to choose the relay address, which avoids guessing
	// which interface it should bind.
	request := []byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
	if _, err := control.Write(request); err != nil {
		return "", err
	}

	header := make([]byte, 4)
	if _, err := io.ReadFull(control, header); err != nil {
		return "", err
	}
	if header[0] != 0x05 {
		return "", fmt.Errorf("socks5 upstream answered version %d", header[0])
	}
	if header[1] != 0x00 {
		return "", fmt.Errorf("socks5 upstream refused UDP ASSOCIATE: reply %d", header[1])
	}

	host, err := readSocks5Address(control, header[3])
	if err != nil {
		return "", err
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(control, port); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), nil
}

func readSocks5Address(r io.Reader, addressType byte) (string, error) {
	switch addressType {
	case 0x01:
		buf := make([]byte, 4)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		return net.IP(buf).String(), nil
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(r, length); err != nil {
			return "", err
		}
		buf := make([]byte, int(length[0]))
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		return string(buf), nil
	case 0x04:
		buf := make([]byte, 16)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		return net.IP(buf).String(), nil
	default:
		return "", fmt.Errorf("socks5: unknown address type %#x", addressType)
	}
}

type socks5UDPConn struct {
	control net.Conn
	socket  *net.UDPConn

	// One datagram in flight at a time: the socket is shared by the writer and the
	// reply reader, and interleaving a half-written packet with a read corrupts
	// both.
	mu sync.Mutex
}

func (c *socks5UDPConn) WriteTo(payload []byte, address string) error {
	header, err := socksAddr(address)
	if err != nil {
		return err
	}

	packet := make([]byte, 3+len(header)+len(payload))
	copy(packet[3:], header)
	copy(packet[3+len(header):], payload)

	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.socket.Write(packet)
	return err
}

func (c *socks5UDPConn) ReadFrom(buf []byte) (int, string, error) {
	packet := make([]byte, len(buf)+UDPPacketOverhead)

	c.mu.Lock()
	n, err := c.socket.Read(packet)
	c.mu.Unlock()
	if err != nil {
		return 0, "", err
	}
	if n < 4 {
		return 0, "", fmt.Errorf("socks5 udp: %d-byte packet has no header", n)
	}

	offset := 4
	var host string
	switch packet[3] {
	case 0x01:
		if n < offset+4+2 {
			return 0, "", fmt.Errorf("socks5 udp: truncated ipv4 header")
		}
		host = net.IP(packet[offset : offset+4]).String()
		offset += 4
	case 0x03:
		if n < offset+1 {
			return 0, "", fmt.Errorf("socks5 udp: truncated domain header")
		}
		length := int(packet[offset])
		offset++
		if n < offset+length+2 {
			return 0, "", fmt.Errorf("socks5 udp: truncated domain")
		}
		host = string(packet[offset : offset+length])
		offset += length
	case 0x04:
		if n < offset+16+2 {
			return 0, "", fmt.Errorf("socks5 udp: truncated ipv6 header")
		}
		host = net.IP(packet[offset : offset+16]).String()
		offset += 16
	default:
		return 0, "", fmt.Errorf("socks5 udp: unknown address type %#x", packet[3])
	}

	port := binary.BigEndian.Uint16(packet[offset : offset+2])
	offset += 2

	copied := copy(buf, packet[offset:n])
	return copied, net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

func (c *socks5UDPConn) Close() error {
	c.control.Close()
	return c.socket.Close()
}
