//go:build full

package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/shenwei322/nak/config"
)

// The QUIC transport carries a proxy connection as one QUIC stream over a shared QUIC
// connection. There is no framing beyond what QUIC already provides: the stream *is* the
// tunnel, which is why this file is short and why a client that got the ALPN wrong fails at
// the handshake instead of halfway through a transfer.
//
// sing-box calls this v2rayquic and its default ALPN is h3. The tests drive sing-box's own
// NewServer, so the wire format is checked against an implementation this repository did
// not write.

const (
	// A QUIC connection is expensive to establish and multiplexes many streams, so it is
	// kept until it dies rather than per proxy connection.
	quicTransportIdleTimeout = 30 * time.Second
	quicTransportHandshake   = 10 * time.Second
)

type quicDialer struct {
	name    string
	address string
	entry   config.ProxyEntry
	alpn    []string

	mu   sync.Mutex
	conn *quic.Conn
}

func newQUICDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("quic node needs server and port")
	}
	// QUIC runs over TLS by definition; there is no plaintext variant to fall back to.
	entry.TLS = true

	alpn := entry.QUICALPN()
	if len(alpn) == 0 {
		// h3 is what sing-box and mihomo offer when a profile names no ALPN, and it is what
		// their servers answer on. Sending anything else means the handshake fails.
		alpn = []string{"h3"}
	}

	return &quicDialer{
		name:    entry.Name,
		address: net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		entry:   entry,
		alpn:    alpn,
	}, nil
}

func (d *quicDialer) Name() string { return d.name }

// tlsConfig is built per dial rather than cached: newNodeTLS reads the entry, and a cached
// config would keep serving a certificate setting that the profile has moved past.
func (d *quicDialer) tlsConfig() (*tls.Config, error) {
	nodeTLSConfig, err := newNodeTLS(d.entry)
	if err != nil {
		return nil, err
	}
	if nodeTLSConfig == nil {
		return nil, fmt.Errorf("quic node needs TLS settings")
	}

	config := nodeTLSConfig.config.Clone()
	config.NextProtos = d.alpn
	return config, nil
}

func (d *quicDialer) connection(ctx context.Context) (*quic.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.conn != nil {
		// A closed connection is not reusable, and quic-go reports that through the
		// context rather than through a flag.
		select {
		case <-d.conn.Context().Done():
			d.conn = nil
		default:
			return d.conn, nil
		}
	}

	tlsConfig, err := d.tlsConfig()
	if err != nil {
		return nil, err
	}

	handshakeCtx, cancel := context.WithTimeout(ctx, quicTransportHandshake)
	defer cancel()

	conn, err := quic.DialAddr(handshakeCtx, d.address, tlsConfig, &quic.Config{
		MaxIdleTimeout:  quicTransportIdleTimeout,
		KeepAlivePeriod: quicTransportIdleTimeout / 3,
	})
	if err != nil {
		return nil, fmt.Errorf("quic handshake with %s: %w", d.address, err)
	}

	d.conn = conn
	return conn, nil
}

func (d *quicDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	conn, err := d.connection(ctx)
	if err != nil {
		return nil, err
	}

	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		// The connection may have died between the check and this call; drop it so the next
		// dial starts a fresh handshake instead of retrying a dead connection forever.
		d.mu.Lock()
		if d.conn == conn {
			d.conn = nil
		}
		d.mu.Unlock()
		return nil, fmt.Errorf("quic open stream: %w", err)
	}

	// The destination goes inside the stream, the same way it does over TCP.
	if _, err := stream.Write([]byte(address)); err != nil {
		stream.Close()
		return nil, fmt.Errorf("quic write destination: %w", err)
	}
	return &quicStreamConn{Stream: stream, conn: conn}, nil
}

// quicStreamConn adds the two net.Conn methods a QUIC stream does not carry. The addresses
// belong to the underlying connection, not to the stream: every stream on one connection
// shares them.
type quicStreamConn struct {
	*quic.Stream
	conn *quic.Conn
}

func (c *quicStreamConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *quicStreamConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

func (c *quicStreamConn) SetDeadline(t time.Time) error {
	return c.Stream.SetDeadline(t)
}

var _ net.Conn = (*quicStreamConn)(nil)
