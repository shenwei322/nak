package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/nak/config"
)

// socks5Dialer forwards through a SOCKS5 upstream, which is how this kernel
// reaches a node the provider exposes over that protocol.
type socks5Dialer struct {
	name     string
	address  string
	username string
	password string
}

func newSocks5Dialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("socks5 node needs server and port")
	}
	return &socks5Dialer{
		name:     entry.Name,
		address:  net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		username: entry.UUID,
		password: entry.Password,
	}, nil
}

func (d *socks5Dialer) Name() string { return d.name }

func (d *socks5Dialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("split destination: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("destination port: %w", err)
	}

	conn, err := dialTCP(ctx, d.address)
	if err != nil {
		return nil, err
	}

	// The handshake is bounded so a hung upstream cannot hold the caller open.
	_ = conn.SetDeadline(handshakeDeadline(ctx))

	if err := d.handshake(conn, host, port); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (d *socks5Dialer) handshake(conn net.Conn, host string, port int) error {
	methods := []byte{0x00}
	if d.username != "" || d.password != "" {
		methods = append(methods, 0x02)
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("socks5 greeting: %w", err)
	}

	response := make([]byte, 2)
	if _, err := io.ReadFull(conn, response); err != nil {
		return fmt.Errorf("socks5 greeting reply: %w", err)
	}
	if response[0] != 0x05 {
		return fmt.Errorf("socks5 upstream speaks version %d", response[0])
	}

	switch response[1] {
	case 0x00:
	case 0x02:
		if err := d.authenticate(conn); err != nil {
			return err
		}
	case 0xFF:
		return errors.New("socks5 upstream rejected all auth methods")
	default:
		return fmt.Errorf("socks5 upstream chose unsupported auth method %d", response[1])
	}

	return d.request(conn, host, port)
}

func (d *socks5Dialer) authenticate(conn net.Conn) error {
	if len(d.username) > 255 || len(d.password) > 255 {
		return errors.New("socks5 credentials too long")
	}
	request := []byte{0x01, byte(len(d.username))}
	request = append(request, d.username...)
	request = append(request, byte(len(d.password)))
	request = append(request, d.password...)
	if _, err := conn.Write(request); err != nil {
		return fmt.Errorf("socks5 auth: %w", err)
	}

	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("socks5 auth reply: %w", err)
	}
	if reply[1] != 0x00 {
		return errors.New("socks5 authentication rejected")
	}
	return nil
}

func (d *socks5Dialer) request(conn net.Conn, host string, port int) error {
	request := []byte{0x05, 0x01, 0x00}

	if ip := net.ParseIP(host); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			request = append(request, 0x01)
			request = append(request, ipv4...)
		} else {
			request = append(request, 0x04)
			request = append(request, ip.To16()...)
		}
	} else {
		// A hostname is sent as-is so the upstream resolves it, which is what
		// lets a region reach a geo-blocked endpoint by its real name.
		if len(host) > 255 {
			return errors.New("socks5 destination hostname too long")
		}
		request = append(request, 0x03, byte(len(host)))
		request = append(request, host...)
	}
	request = binary.BigEndian.AppendUint16(request, uint16(port))

	if _, err := conn.Write(request); err != nil {
		return fmt.Errorf("socks5 connect request: %w", err)
	}

	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return fmt.Errorf("socks5 connect reply: %w", err)
	}
	if header[0] != 0x05 {
		return fmt.Errorf("socks5 reply version %d", header[0])
	}
	if header[1] != 0x00 {
		return fmt.Errorf("socks5 connect failed with code %d", header[1])
	}

	// Drain the bound address so the stream starts at the payload.
	var addressLength int
	switch header[3] {
	case 0x01:
		addressLength = 4
	case 0x04:
		addressLength = 16
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return fmt.Errorf("socks5 bound address: %w", err)
		}
		addressLength = int(length[0])
	default:
		return fmt.Errorf("socks5 bound address type %d", header[3])
	}
	if _, err := io.ReadFull(conn, make([]byte, addressLength+2)); err != nil {
		return fmt.Errorf("socks5 bound address: %w", err)
	}
	return nil
}

// httpDialer forwards through an HTTP CONNECT proxy.
type httpDialer struct {
	name     string
	address  string
	username string
	password string
}

func newHTTPDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("http node needs server and port")
	}
	return &httpDialer{
		name:     entry.Name,
		address:  net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		username: entry.UUID,
		password: entry.Password,
	}, nil
}

func (d *httpDialer) Name() string { return d.name }

func (d *httpDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	conn, err := dialTCP(ctx, d.address)
	if err != nil {
		return nil, err
	}

	_ = conn.SetDeadline(handshakeDeadline(ctx))

	// A hand-written CONNECT keeps the raw socket, which http.Client would hide
	// behind a response body that cannot be used as a stream.
	var request strings.Builder
	fmt.Fprintf(&request, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", address, address)
	if d.username != "" || d.password != "" {
		credentials := base64.StdEncoding.EncodeToString([]byte(d.username + ":" + d.password))
		fmt.Fprintf(&request, "Proxy-Authorization: Basic %s\r\n", credentials)
	}
	request.WriteString("Proxy-Connection: Keep-Alive\r\n\r\n")

	if _, err := io.WriteString(conn, request.String()); err != nil {
		conn.Close()
		return nil, fmt.Errorf("http proxy connect: %w", err)
	}

	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("http proxy response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("http proxy refused CONNECT with status %d", response.StatusCode)
	}

	_ = conn.SetDeadline(time.Time{})
	// Anything the proxy already buffered past the response headers is payload.
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

// bufferedConn replays bytes the response reader consumed beyond the headers.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}
