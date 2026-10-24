//go:build full

package proxy

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/shenwei322/nak/config"
)

// transportSupported reports transports this build cannot open. This build has
// every transport.
func transportSupported(config.ProxyEntry) error { return nil }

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

// gunMaxFrame bounds a single gRPC message. A proxy stream carries arbitrary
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
