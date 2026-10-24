package proxy

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	uuidlib "github.com/gofrs/uuid/v5"
	"github.com/quic-go/quic-go"

	"github.com/shenwei322/nak/config"
)

// TUIC v5 wire constants. The command head is a version byte followed by a type,
// and the address uses the same type codes as a SOCKS request.
const (
	tuicVersion = byte(0x05)

	tuicCommandAuthenticate = byte(0x00)
	tuicCommandConnect      = byte(0x01)

	tuicAddressDomain = byte(0x00)
	tuicAddressIPv4   = byte(0x01)
	tuicAddressIPv6   = byte(0x02)
)

// tuicDialer carries traffic through a TUIC v5 node.
//
// TUIC is QUIC-based: one QUIC connection is authenticated once, then every TCP
// stream to the node becomes a QUIC bidirectional stream. Keeping the connection
// alive across destinations is what makes it cheap, since a QUIC handshake costs
// far more than opening a stream.
type tuicDialer struct {
	name    string
	address string
	uuid    [16]byte
	// password is the keying material for the auth token, not a login secret sent
	// over the wire.
	password  string
	tlsConfig *tls.Config
	quicConf  *quic.Config

	// mu guards conn, which holds the single shared QUIC connection.
	mu   sync.Mutex
	conn *quic.Conn
	// closed signals that the shared connection was torn down.
	closed bool
}

func newTUICDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("tuic node needs server and port")
	}
	if entry.UUID == "" {
		return nil, fmt.Errorf("tuic node needs a uuid")
	}

	uuid, err := parseUUID(entry.UUID)
	if err != nil {
		return nil, fmt.Errorf("tuic uuid: %w", err)
	}

	// The profile's password is required by TUIC v5; a node without one cannot
	// produce a valid token.
	if entry.Password == "" {
		return nil, fmt.Errorf("tuic node needs a password")
	}

	alpn := entry.ALPN
	if len(alpn) == 0 {
		// TUIC v5 is carried over HTTP/3, so h3 is the expected protocol.
		alpn = []string{"h3"}
	}

	tlsConfig := &tls.Config{
		ServerName:         entry.TLSServerName(),
		InsecureSkipVerify: entry.SkipCertVerify,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         alpn,
	}
	if pinned := strings.TrimSpace(entry.Fingerprint); pinned != "" {
		verifyPinnedCertificate(tlsConfig, pinned)
	}

	quicConf := &quic.Config{
		// Streams are opened per destination, so a generous stream limit avoids
		// stalling under concurrent requests.
		MaxIncomingStreams:   1024,
		KeepAlivePeriod:      20 * time.Second,
		HandshakeIdleTimeout: 10 * time.Second,
		// reduce-rtt asks to resume with 0-RTT, which quic-go exposes as Allow0RTT.
		// It is a hint: a server that did not issue a session ticket still gets a
		// full handshake.
		Allow0RTT: entry.ReduceRTT,
	}

	return &tuicDialer{
		name:      entry.Name,
		address:   net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		uuid:      uuid,
		password:  entry.Password,
		tlsConfig: tlsConfig,
		quicConf:  quicConf,
	}, nil
}

func (d *tuicDialer) Name() string { return d.name }

func (d *tuicDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	conn, err := d.ensureConnection(ctx)
	if err != nil {
		return nil, err
	}

	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		// A stale connection cannot be repaired from here, so drop it and let the
		// next attempt reconnect.
		d.dropConnection()
		return nil, fmt.Errorf("tuic open stream: %w", err)
	}

	if err := writeTUICConnect(stream, address); err != nil {
		_ = stream.Close()
		d.dropConnection()
		return nil, err
	}

	return &tuicStreamConn{
		stream: stream,
		conn:   conn,
	}, nil
}

// ensureConnection returns the shared QUIC connection, authenticating a new one
// when there is none.
func (d *tuicDialer) ensureConnection(ctx context.Context) (*quic.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.closed {
		return nil, net.ErrClosed
	}
	if d.conn != nil {
		// A connection closed by the peer or an idle timeout must be replaced
		// rather than retried.
		select {
		case <-d.conn.Context().Done():
			d.conn = nil
		default:
			return d.conn, nil
		}
	}

	conn, err := quic.DialAddr(ctx, d.address, d.tlsConfig, d.quicConf)
	if err != nil {
		return nil, fmt.Errorf("tuic quic dial: %w", err)
	}

	if err := d.authenticate(ctx, conn); err != nil {
		_ = conn.CloseWithError(0, "")
		return nil, err
	}

	d.conn = conn
	return conn, nil
}

// authenticate writes the TUIC v5 auth command on a unidirectional stream.
//
// The token is derived from the TLS exporter rather than transmitted as a secret:
// both sides compute it from the same handshake, so it proves possession of the
// password without sending it.
func (d *tuicDialer) authenticate(ctx context.Context, conn *quic.Conn) error {
	stream, err := conn.OpenUniStreamSync(ctx)
	if err != nil {
		return fmt.Errorf("tuic auth stream: %w", err)
	}

	token, err := tuicToken(conn.ConnectionState(), d.uuid, d.password)
	if err != nil {
		return err
	}

	buffer := make([]byte, 0, 2+16+32)
	buffer = append(buffer, tuicVersion, tuicCommandAuthenticate)
	buffer = append(buffer, d.uuid[:]...)
	buffer = append(buffer, token[:]...)

	if _, err := stream.Write(buffer); err != nil {
		return fmt.Errorf("tuic auth write: %w", err)
	}
	if err := stream.Close(); err != nil {
		return fmt.Errorf("tuic auth close: %w", err)
	}
	return nil
}

// dropConnection tears down the shared connection so the next dial starts clean.
func (d *tuicDialer) dropConnection() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		_ = d.conn.CloseWithError(0, "")
		d.conn = nil
	}
}

// tuicToken derives the 32-byte auth token from the TLS exporter, matching what
// the server computes from the same handshake.
func tuicToken(state quic.ConnectionState, uuid [16]byte, password string) ([32]byte, error) {
	var token [32]byte

	// ExportKeyingMaterial takes a label and context as strings; TUIC uses the
	// raw uuid bytes as the label and the password as the context.
	keying, err := state.TLS.ExportKeyingMaterial(string(uuid[:]), []byte(password), 32)
	if err != nil {
		return token, fmt.Errorf("tuic token export: %w", err)
	}
	if len(keying) != 32 {
		return token, fmt.Errorf("tuic token export returned %d bytes", len(keying))
	}
	copy(token[:], keying)
	return token, nil
}

// writeTUICConnect emits the connect command for one destination.
func writeTUICConnect(writer io.Writer, address string) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("split destination: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return fmt.Errorf("destination port: %w", err)
	}

	buffer := []byte{tuicVersion, tuicCommandConnect}

	if ip := net.ParseIP(host); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			buffer = append(buffer, tuicAddressIPv4)
			buffer = append(buffer, ipv4...)
		} else {
			buffer = append(buffer, tuicAddressIPv6)
			buffer = append(buffer, ip.To16()...)
		}
	} else {
		// A hostname is sent as-is so the node resolves it, which is what makes a
		// region reach a geo-targeted endpoint by name.
		if len(host) > 255 {
			return fmt.Errorf("destination hostname too long")
		}
		buffer = append(buffer, tuicAddressDomain, byte(len(host)))
		buffer = append(buffer, host...)
	}
	buffer = binary.BigEndian.AppendUint16(buffer, uint16(port))

	_, err = writer.Write(buffer)
	return err
}

// tuicStreamConn adapts a QUIC stream to net.Conn.
type tuicStreamConn struct {
	stream *quic.Stream
	conn   *quic.Conn
}

func (c *tuicStreamConn) Read(p []byte) (int, error) { return c.stream.Read(p) }

func (c *tuicStreamConn) Write(p []byte) (int, error) { return c.stream.Write(p) }

func (c *tuicStreamConn) Close() error { return c.stream.Close() }

// CloseWrite half-closes the stream so the peer observes EOF, which matters for
// request bodies that end before the response.
func (c *tuicStreamConn) CloseWrite() error { return c.stream.Close() }

func (c *tuicStreamConn) LocalAddr() net.Addr { return c.conn.LocalAddr() }

func (c *tuicStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

func (c *tuicStreamConn) SetDeadline(t time.Time) error {
	if err := c.stream.SetReadDeadline(t); err != nil {
		return err
	}
	return c.stream.SetWriteDeadline(t)
}

func (c *tuicStreamConn) SetReadDeadline(t time.Time) error {
	return c.stream.SetReadDeadline(t)
}

func (c *tuicStreamConn) SetWriteDeadline(t time.Time) error {
	return c.stream.SetWriteDeadline(t)
}

// parseUUID accepts the canonical 8-4-4-4-12 form. A node whose uuid is malformed
// is reported at build time rather than failing on first use.
func parseUUID(raw string) ([16]byte, error) {
	var uuid [16]byte

	parsed, err := uuidlib.FromString(strings.TrimSpace(raw))
	if err != nil {
		return uuid, err
	}
	copy(uuid[:], parsed.Bytes())
	return uuid, nil
}
