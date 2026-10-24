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

	"crypto/sha256"
	"encoding/hex"
)

// trojan carries datagrams over the same stream as its TCP traffic: one frame per
// packet, shaped as address, a two-byte length, CRLF, then the payload. There is
// no separate relay address to negotiate, so a UDP association is just a request
// whose command byte says UDP.
func (d *trojanDialer) DialUDP(ctx context.Context) (UDPConn, error) {
	transport, err := dialNodeTransport(ctx, d.entry, d.tlsClient)
	if err != nil {
		return nil, err
	}
	_ = transport.SetDeadline(handshakeDeadline(ctx))

	if _, err := transport.Write(trojanUDPRequestHeader(d.password)); err != nil {
		transport.Close()
		return nil, fmt.Errorf("trojan udp request: %w", err)
	}
	_ = transport.SetDeadline(time.Time{})

	return &trojanUDPConn{conn: transport}, nil
}

// trojanUDPRequestHeader is the password, CRLF, command 0x03 for UDP associate,
// an ignored address of 0.0.0.0:0, and CRLF. Command 0x03 is the only thing
// telling the server that what follows is a datagram stream.
func trojanUDPRequestHeader(password string) []byte {
	digest := sha256.Sum224([]byte(password))
	var header []byte
	header = append(header, []byte(hex.EncodeToString(digest[:]))...)
	header = append(header, '\r', '\n', 0x03, 0x01, 0, 0, 0, 0, 0, 0)
	header = append(header, '\r', '\n')
	return header
}

// trojanUDPConn frames datagrams on a trojan stream. Reads and writes take
// separate locks because a stream is full duplex but a frame is not: two writers
// interleaving bytes would produce a length field that describes someone else's
// payload.
type trojanUDPConn struct {
	conn net.Conn
	rmu  sync.Mutex
	wmu  sync.Mutex
}

func (c *trojanUDPConn) WriteTo(payload []byte, address string) error {
	header, err := socksAddr(address)
	if err != nil {
		return err
	}

	frame := make([]byte, 0, len(header)+2+2+len(payload))
	frame = append(frame, header...)
	frame = binary.BigEndian.AppendUint16(frame, uint16(len(payload)))
	frame = append(frame, '\r', '\n')
	frame = append(frame, payload...)

	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.conn.Write(frame)
	return err
}

func (c *trojanUDPConn) ReadFrom(buf []byte) (int, string, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()

	address, err := readSocks5AddressPort(c.conn)
	if err != nil {
		return 0, "", err
	}

	lengthBuf := make([]byte, 2)
	if _, err := io.ReadFull(c.conn, lengthBuf); err != nil {
		return 0, "", err
	}
	length := int(binary.BigEndian.Uint16(lengthBuf))

	crlf := make([]byte, 2)
	if _, err := io.ReadFull(c.conn, crlf); err != nil {
		return 0, "", err
	}
	if crlf[0] != '\r' || crlf[1] != '\n' {
		return 0, "", fmt.Errorf("trojan udp: frame length is not followed by CRLF")
	}

	payload := make([]byte, length)
	if _, err := io.ReadFull(c.conn, payload); err != nil {
		return 0, "", err
	}
	return copy(buf, payload), address, nil
}

func (c *trojanUDPConn) Close() error { return c.conn.Close() }

// readSocks5AddressPort reads the address shape trojan frames use: a SOCKS5 type
// byte, the host it announces, and a port.
func readSocks5AddressPort(r io.Reader) (string, error) {
	addressType := make([]byte, 1)
	if _, err := io.ReadFull(r, addressType); err != nil {
		return "", err
	}
	host, err := readSocks5Address(r, addressType[0])
	if err != nil {
		return "", err
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(r, port); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), nil
}
