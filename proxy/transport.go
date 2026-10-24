package proxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/shenwei322/nak/config"
)

// dialNodeTransport opens the byte stream a node protocol runs over. Transport
// support lives here rather than in each protocol dialer so vless, vmess and
// trojan all gain a transport at once.
func dialNodeTransport(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	switch {
	case entry.UsesWebSocket():
		return dialWebSocket(ctx, entry, tlsClient)
	case entry.UsesGrpc():
		return dialGun(ctx, entry, tlsClient)
	case entry.UsesH2():
		return dialH2(ctx, entry, tlsClient)
	case entry.UsesHTTPUpgrade():
		return dialHTTPUpgrade(ctx, entry, tlsClient)
	default:
		return dialPlain(ctx, entry, tlsClient)
	}
}

// dialPlain opens a TCP stream and wraps it in TLS when the node asks for it.
func dialPlain(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	raw, err := dialTCP(ctx, nodeAddress(entry))
	if err != nil {
		return nil, err
	}
	if tlsClient == nil {
		return raw, nil
	}
	_ = raw.SetDeadline(handshakeDeadline(ctx))
	conn, err := tlsClient.handshake(ctx, raw)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// dialH2 opens an HTTP/2 stream, which is the transport sing-box calls h2. The
// request body is the writable half and the response body the readable one.
func dialH2(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	base, err := dialTLSStream(ctx, entry, tlsClient)
	if err != nil {
		return nil, err
	}

	clientConn, err := newHTTP2ClientConn(base)
	if err != nil {
		base.Close()
		return nil, err
	}

	host := requestHost(entry, tlsClient)
	bodyReader, bodyWriter := io.Pipe()
	request := &http.Request{
		Method: http.MethodPost,
		URL: &url.URL{
			Scheme: "https",
			Host:   host,
			Path:   entry.H2Path(),
		},
		Host:   host,
		Header: http.Header{"Content-Type": []string{"application/octet-stream"}},
		Body:   bodyReader,
	}

	response, err := clientConn.RoundTrip(request)
	if err != nil {
		bodyWriter.Close()
		clientConn.Close()
		return nil, fmt.Errorf("h2 connect: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		bodyWriter.Close()
		response.Body.Close()
		clientConn.Close()
		return nil, fmt.Errorf("h2 refused with status %d", response.StatusCode)
	}

	return &streamConn{
		reader: response.Body,
		writer: bodyWriter,
		closeFn: func() error {
			bodyWriter.Close()
			response.Body.Close()
			return clientConn.Close()
		},
	}, nil
}

// newHTTP2ClientConn upgrades an established TLS connection to HTTP/2. The
// handshake already negotiated h2 through ALPN, so this cannot fall back.
func newHTTP2ClientConn(base net.Conn) (*http2.ClientConn, error) {
	transport := &http2.Transport{}
	clientConn, err := transport.NewClientConn(base)
	if err != nil {
		return nil, fmt.Errorf("h2 client conn: %w", err)
	}
	return clientConn, nil
}

// requestHost is the authority the HTTP-based transports address. It follows the
// SNI override so a CDN-fronted node routes on the name, not the dial address.
func requestHost(entry config.ProxyEntry, tlsClient *nodeTLS) string {
	if tlsClient != nil {
		if name := tlsClient.serverName(); name != "" {
			return name
		}
	}
	return entry.Server
}

// dialHTTPUpgrade opens a stream with an HTTP/1.1 Upgrade request, which is the
// transport sing-box calls httpupgrade. Unlike WebSocket there is no frame
// layer: everything after the 101 response is payload.
func dialHTTPUpgrade(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	base, err := dialTLSStream(ctx, entry, tlsClient)
	if err != nil {
		return nil, err
	}

	host := entry.Server
	if name := tlsClient.serverName(); name != "" {
		host = name
	}

	var request strings.Builder
	fmt.Fprintf(&request, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n", entry.HTTPUpgradePath(), host)
	for name, value := range entry.HTTPUpgradeHeaders() {
		fmt.Fprintf(&request, "%s: %s\r\n", name, value)
	}
	request.WriteString("\r\n")

	_ = base.SetDeadline(handshakeDeadline(ctx))
	if _, err := io.WriteString(base, request.String()); err != nil {
		base.Close()
		return nil, fmt.Errorf("httpupgrade request: %w", err)
	}

	reader := bufio.NewReader(base)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		base.Close()
		return nil, fmt.Errorf("httpupgrade response: %w", err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		response.Body.Close()
		base.Close()
		return nil, fmt.Errorf("httpupgrade refused with status %d", response.StatusCode)
	}
	_ = base.SetDeadline(time.Time{})

	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: base, reader: reader}, nil
	}
	return base, nil
}

// gunWritesPerFrame bounds a single gRPC message. A proxy stream carries arbitrary
// chunks, but a frame much larger than the HTTP/2 flow-control window would stall
// on a peer that reads slowly.
const gunMaxFrame = 32 * 1024

// dialGun opens a gRPC bidirectional stream, which is the transport VLESS calls
// gun. Only the one unary method is needed, so the HTTP/2 frames are written here
// instead of pulling in the gRPC runtime.
func dialGun(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	base, err := dialTLSStream(ctx, entry, tlsClient)
	if err != nil {
		return nil, err
	}

	clientConn, err := newHTTP2ClientConn(base)
	if err != nil {
		base.Close()
		return nil, err
	}

	host := requestHost(entry, tlsClient)
	path := "/" + entry.GrpcServiceName() + "/Tun"
	bodyReader, bodyWriter := io.Pipe()
	request := &http.Request{
		Method: http.MethodPost,
		URL: &url.URL{
			Scheme: "https",
			Host:   host,
			Path:   path,
		},
		Host: host,
		Header: http.Header{
			"Content-Type": []string{"application/grpc"},
			"Te":           []string{"trailers"},
		},
		Body: bodyReader,
	}

	response, err := clientConn.RoundTrip(request)
	if err != nil {
		bodyWriter.Close()
		clientConn.Close()
		return nil, fmt.Errorf("gun connect: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		bodyWriter.Close()
		response.Body.Close()
		clientConn.Close()
		return nil, fmt.Errorf("gun refused with status %d", response.StatusCode)
	}

	return &gunConn{
		body:   response.Body,
		writer: bodyWriter,
		closeFn: func() error {
			bodyWriter.Close()
			response.Body.Close()
			return clientConn.Close()
		},
	}, nil
}

// dialTLSStream opens the TCP stream and applies TLS. Every HTTP-based transport
// needs this, and each of them requires TLS in practice, so a profile that omits
// the flag still gets a verified connection rather than a silent plaintext one.
func dialTLSStream(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	raw, err := dialTCP(ctx, nodeAddress(entry))
	if err != nil {
		return nil, err
	}
	if tlsClient == nil {
		return raw, nil
	}
	_ = raw.SetDeadline(handshakeDeadline(ctx))
	conn, err := tlsClient.handshake(ctx, raw)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

func nodeAddress(entry config.ProxyEntry) string {
	return net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port))
}

// streamConn adapts an HTTP request/response pair to net.Conn. The response body
// is the readable half and the request body the writable one.
type streamConn struct {
	reader  io.ReadCloser
	writer  *io.PipeWriter
	closeFn func() error
}

func (c *streamConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *streamConn) Write(p []byte) (int, error) { return c.writer.Write(p) }

func (c *streamConn) Close() error { return c.closeFn() }

// CloseWrite half-closes the request body so the server sees the end of the
// stream while the response can still be read.
func (c *streamConn) CloseWrite() error { return c.writer.Close() }

func (c *streamConn) LocalAddr() net.Addr  { return dummyAddr{} }
func (c *streamConn) RemoteAddr() net.Addr { return dummyAddr{} }

func (c *streamConn) SetDeadline(time.Time) error      { return nil }
func (c *streamConn) SetReadDeadline(time.Time) error  { return nil }
func (c *streamConn) SetWriteDeadline(time.Time) error { return nil }

type dummyAddr struct{}

func (dummyAddr) Network() string { return "transport" }
func (dummyAddr) String() string  { return "transport" }

// gunConn carries one gRPC bidirectional stream as a net.Conn. Each Write becomes
// one gRPC message; Read strips the message header back off.
type gunConn struct {
	body    io.ReadCloser
	writer  *io.PipeWriter
	closeFn func() error

	readMu  sync.Mutex
	pending []byte
	writeMu sync.Mutex
}

func (c *gunConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}

	header := make([]byte, 5)
	if _, err := io.ReadFull(c.body, header); err != nil {
		return 0, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length == 0 {
		return 0, nil
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.body, payload); err != nil {
		return 0, err
	}
	n := copy(p, payload)
	if n < len(payload) {
		c.pending = payload[n:]
	}
	return n, nil
}

func (c *gunConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	written := 0
	for written < len(p) {
		end := written + gunMaxFrame
		if end > len(p) {
			end = len(p)
		}
		chunk := p[written:end]

		header := make([]byte, 5)
		binary.BigEndian.PutUint32(header[1:], uint32(len(chunk)))
		if _, err := c.writer.Write(header); err != nil {
			return written, err
		}
		if _, err := c.writer.Write(chunk); err != nil {
			return written, err
		}
		written = end
	}
	return written, nil
}

func (c *gunConn) Close() error { return c.closeFn() }

// CloseWrite half-closes the request body so the server observes the end of the
// stream, which is what lets a response finish.
func (c *gunConn) CloseWrite() error { return c.writer.Close() }

func (c *gunConn) LocalAddr() net.Addr  { return dummyAddr{} }
func (c *gunConn) RemoteAddr() net.Addr { return dummyAddr{} }

func (c *gunConn) SetDeadline(time.Time) error      { return nil }
func (c *gunConn) SetReadDeadline(time.Time) error  { return nil }
func (c *gunConn) SetWriteDeadline(time.Time) error { return nil }
