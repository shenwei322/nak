package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/websocket"

	"github.com/QuantumNous/nak/config"
)

// wsConn adapts a WebSocket connection to net.Conn so a protocol that expects a
// byte stream can run over it.
//
// A WebSocket carries discrete messages, but VLESS treats its transport as a
// stream. Reading therefore has to stitch messages back into one continuous
// stream, and writing has to emit ongoing writes as binary messages.
type wsConn struct {
	conn *websocket.Conn

	// reader serves the current message; a message can span several Read calls.
	reader io.Reader
	// remainder buffers bytes when a message is longer than the caller's buffer.
	remainder []byte
}

func (c *wsConn) Read(p []byte) (int, error) {
	if len(c.remainder) > 0 {
		n := copy(p, c.remainder)
		c.remainder = c.remainder[n:]
		return n, nil
	}

	for {
		if c.reader == nil {
			messageType, reader, err := c.conn.NextReader()
			if err != nil {
				return 0, err
			}
			// Only binary messages carry payload; the peer may also send control
			// frames, which gorilla already consumes.
			if messageType != websocket.BinaryMessage {
				continue
			}
			c.reader = reader
		}

		n, err := c.reader.Read(p)
		if n > 0 {
			return n, nil
		}
		if err == io.EOF {
			// This message is exhausted; move to the next one.
			c.reader = nil
			continue
		}
		if err != nil {
			return 0, err
		}
	}
}

func (c *wsConn) Write(p []byte) (int, error) {
	if err := c.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *wsConn) Close() error { return c.conn.Close() }

func (c *wsConn) LocalAddr() net.Addr { return c.conn.LocalAddr() }

func (c *wsConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

// SetDeadline applies to the underlying socket. WebSocket has no per-message
// deadline, so both directions share the socket deadline.
func (c *wsConn) SetDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }

func (c *wsConn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }

func (c *wsConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

// dialWebSocket opens a WebSocket tunnel to the node and returns it as a stream.
//
// The Host header and path are supplied by the profile, because a CDN-fronted node
// routes on them and refuses a request that uses the dial address instead.
func dialWebSocket(ctx context.Context, entry config.ProxyEntry, tlsConfig *tls.Config) (net.Conn, error) {
	address := net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port))

	headers := http.Header{}
	if entry.WSOpts != nil {
		for name, value := range entry.WSOpts.Headers {
			headers.Set(name, value)
		}
	}

	dialer := &websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		// The network argument is dropped because dialTCP resolves and prefers
		// IPv4, which a CDN-fronted node needs when the host has no IPv6 route.
		NetDialContext: func(dialCtx context.Context, _ string, addr string) (net.Conn, error) {
			return dialTCP(dialCtx, addr)
		},
	}

	// ws means a plaintext WebSocket; wss adds TLS. A node declaring tls:true but
	// network:ws expects TLS first, which is the common CDN-fronted setup.
	scheme := "ws"
	if tlsConfig != nil {
		scheme = "wss"
		dialer.TLSClientConfig = tlsConfig
	}

	url := fmt.Sprintf("%s://%s%s", scheme, address, entry.WebSocketPath())

	conn, response, err := dialer.DialContext(ctx, url, headers)
	if err != nil {
		if response != nil {
			// The status explains most CDN rejections, so surface it.
			return nil, fmt.Errorf("websocket handshake: %w (status %d)", err, response.StatusCode)
		}
		return nil, fmt.Errorf("websocket handshake: %w", err)
	}
	return &wsConn{conn: conn}, nil
}
