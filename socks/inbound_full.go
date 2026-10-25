//go:build full

package socks

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// maxRequestLine bounds what an HTTP inbound will read before giving up. A client that
// never sends CRLF would otherwise grow the buffer for as long as it stays connected.
const maxRequestLine = 8 << 10

// ServeAs serves one listener in the requested inbound protocol.
func (s *Server) ServeAs(ctx context.Context, listener net.Listener, mode string) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", ModeSocks:
		return s.acceptLoop(ctx, listener, s.handle)
	case ModeHTTP:
		return s.acceptLoop(ctx, listener, s.handleHTTP)
	case ModeMixed:
		return s.acceptLoop(ctx, listener, s.handleMixed)
	default:
		return fmt.Errorf("unknown listener type %q", mode)
	}
}

// httpReply answers in HTTP status lines.
type httpReply struct{ conn net.Conn }

func (r httpReply) connected() error {
	_, err := io.WriteString(r.conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
	return err
}

func (r httpReply) failed() error {
	_, err := io.WriteString(r.conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	return err
}

// notAllowed answers 429 rather than 403: an exhausted quota is a temporary condition, and a
// client that retries later is doing the right thing.
func (r httpReply) notAllowed() error {
	_, err := io.WriteString(r.conn, "HTTP/1.1 429 Too Many Requests\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	return err
}

// handleHTTP serves one HTTP proxy connection. Only CONNECT is accepted (ADR-012): the
// absolute-URI form would need a full HTTP message parser to know where to forward, and TLS
// clients only ever use CONNECT.
func (s *Server) handleHTTP(conn net.Conn) {
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	reader := bufio.NewReaderSize(conn, maxRequestLine)
	authority, buffered, err := parseHTTPConnect(reader)
	switch {
	case errors.Is(err, errNotConnect):
		// Answering instead of closing lets an operator with the wrong listener.type see
		// what arrived.
		_, _ = io.WriteString(conn, "HTTP/1.1 405 Method Not Allowed\r\nAllow: CONNECT\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		s.logger.Debug("http inbound refused a non-CONNECT method", "region", s.endpoint.Region)
		return
	case err != nil:
		s.logger.Debug("http request unreadable", "region", s.endpoint.Region, "error", err)
		return
	}

	_ = conn.SetDeadline(time.Time{})

	if s.quota.Exceeded() {
		s.logger.Warn("listener quota exhausted, refusing connection",
			"region", s.endpoint.Region, "used_bytes", s.quota.Used())
		_ = httpReply{conn}.notAllowed()
		return
	}

	client := conn
	if len(buffered) > 0 {
		client = &prefixedConn{Conn: conn, prefix: buffered}
	}
	s.forwardRouted(client, authority, httpReply{conn})
}

// errNotConnect distinguishes a request this inbound does not serve from one it could not
// read. The two call for different answers: 405 names the method that works, a read error
// does not.
var errNotConnect = errors.New("not a CONNECT request")

// parseHTTPConnect reads the request line and headers, and returns the authority to dial
// plus any payload the client sent in the same segment. Splitting this out of handleHTTP
// keeps the protocol parse testable without a region manager.
func parseHTTPConnect(reader *bufio.Reader) (string, []byte, error) {
	line, err := readLine(reader, maxRequestLine)
	if err != nil {
		return "", nil, err
	}

	if _, authority, ok := parseConnectLine(line); ok {
		// Headers must be consumed before the tunnel takes over, or their bytes would be
		// forwarded to the destination as payload.
		if err := discardHeaders(reader, maxRequestLine); err != nil {
			return "", nil, err
		}

		var buffered []byte
		if n := reader.Buffered(); n > 0 {
			buffered = make([]byte, n)
			if _, err := io.ReadFull(reader, buffered); err != nil {
				return "", nil, err
			}
		}
		return authority, buffered, nil
	}

	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "CONNECT") {
		return "", nil, errNotConnect
	}
	return "", nil, fmt.Errorf("malformed CONNECT request: %q", line)
}

// handleMixed classifies the connection by its first byte. SOCKS5 starts with 0x05 and an
// HTTP request starts with an ASCII method name, so the two cannot collide.
func (s *Server) handleMixed(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	first := make([]byte, 1)
	if _, err := io.ReadFull(conn, first); err != nil {
		_ = conn.Close()
		return
	}

	rewound := &prefixedConn{Conn: conn, prefix: first}
	switch first[0] {
	case 0x05:
		s.handle(rewound)
	default:
		// A byte that is neither 0x05 nor the start of a method an HTTP client would send
		// is a configuration error, not a protocol one. Guessing would hide it.
		if first[0] < 'A' || first[0] > 'Z' {
			s.logger.Debug("mixed listener could not classify the first byte",
				"region", s.endpoint.Region, "byte", first[0])
			_ = conn.Close()
			return
		}
		s.handleHTTP(rewound)
	}
}

// prefixedConn replays bytes already read for classification, then reads from the socket.
type prefixedConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixedConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// CloseWrite is forwarded so the relay can half-close a connection it wrapped. Without it
// every graceful half-close on a mixed listener would become a full close.
func (c *prefixedConn) CloseWrite() error {
	if closer, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return c.Conn.Close()
}

// readLine reads one CRLF-terminated line without reading past it, so the bytes following
// the line stay available to whatever reads next.
func readLine(reader *bufio.Reader, limit int) (string, error) {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return "", fmt.Errorf("line longer than %d bytes", limit)
		}
		return "", err
	}
	return strings.TrimRight(string(line), "\r\n"), nil
}

// parseConnectLine extracts the authority from "CONNECT host:port HTTP/1.1".
func parseConnectLine(line string) (method string, authority string, ok bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return "", "", false
	}
	if !strings.EqualFold(fields[0], "CONNECT") {
		return fields[0], "", false
	}
	if !strings.HasPrefix(strings.ToUpper(fields[2]), "HTTP/") {
		return "", "", false
	}
	// A CONNECT target without a port would make the dial ambiguous; net.SplitHostPort in
	// the dialer would fail later with a less useful message.
	if _, _, err := net.SplitHostPort(fields[1]); err != nil {
		return "", "", false
	}
	return fields[0], fields[1], true
}

// discardHeaders consumes headers up to and including the blank line.
func discardHeaders(reader *bufio.Reader, limit int) error {
	total := 0
	for {
		line, err := readLine(reader, limit)
		if err != nil {
			return err
		}
		total += len(line) + 2
		if total > limit {
			return fmt.Errorf("headers longer than %d bytes", limit)
		}
		if line == "" {
			return nil
		}
	}
}
