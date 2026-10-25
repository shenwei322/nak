// Package socks implements the inbound SOCKS5 listener.
//
// Only CONNECT is supported: AI API traffic is plain TCP, and the kernel
// deliberately omits UDP relay to keep per-region state small.
package socks

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/region"
)

// Server forwards one region's traffic.
type Server struct {
	endpoint region.Endpoint
	manager  *region.Manager
	logger   interface {
		Debug(msg string, args ...any)
		Warn(msg string, args ...any)
	}
	// idleTimeout closes a forwarded connection that carries no traffic. Without
	// it, a peer that vanishes while the other stays silent leaks a goroutine and
	// two sockets.
	idleTimeout time.Duration
	// rateLimit is nil unless the listener declares a rate-limit, so the default
	// path costs one nil check per connection rather than a timer per read.
	rateLimit *Limiter
	// quota is nil unless the listener declares one. It counts bytes, never slows
	// them, and refuses new connections once spent.
	quota *Quota
	// router is nil in the lite build and in every test that does not install one,
	// so the relay's default path stays a single nil check.
	router Router

	mu        sync.Mutex
	listeners []net.Listener
	closed    bool
}

// SetRouter installs the rule router. It must be called before Serve: the relay
// reads the field without a lock, on the assumption that routing is fixed for the
// life of the listener, which is what a profile reload does not change today.
func (s *Server) SetRouter(router Router) { s.router = router }

// NewServer returns a server bound to one endpoint.
func NewServer(endpoint region.Endpoint, manager *region.Manager, logger interface {
	Debug(msg string, args ...any)
	Warn(msg string, args ...any)
}, idleTimeout time.Duration) *Server {
	return &Server{
		endpoint:    endpoint,
		manager:     manager,
		logger:      logger,
		idleTimeout: idleTimeout,
	}
}

// Inbound protocol names. The values live in config because the region builder needs the
// same set, and these are aliases so callers keep reading socks.ModeHTTP.
const (
	ModeSocks = config.ListenerSocks
	ModeHTTP  = config.ListenerHTTP
	ModeMixed = config.ListenerMixed
)

// KnownListenerType reports whether a listener type is one this kernel defines. It forwards
// to config so there is one list rather than three that can drift apart.
func KnownListenerType(mode string) bool { return config.KnownListenerType(mode) }

// Serve accepts SOCKS5 connections until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	return s.ServeAs(ctx, listener, ModeSocks)
}

// acceptLoop owns the listener lifecycle so the protocol dispatcher stays a pure choice of
// handler. Every inbound protocol shares it: shutdown, transient accept failures, and the
// context watch are not things a second inbound should reimplement.
func (s *Server) acceptLoop(ctx context.Context, listener net.Listener, handle func(net.Conn)) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return net.ErrClosed
	}
	s.listeners = append(s.listeners, listener)
	s.mu.Unlock()

	go func() {
		<-ctx.Done()
		s.Close()
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// A transient accept failure must not kill the listener.
			s.logger.Warn("accept failed", "region", s.endpoint.Region, "error", err)
			continue
		}
		go handle(conn)
	}
}

// Close stops the listener and its in-flight connections.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for _, listener := range s.listeners {
		_ = listener.Close()
	}
}

// connectTimeout bounds the whole upstream connection attempt, including trying
// every node in the region. Without it a region whose nodes all hang would keep
// the client waiting through one full attempt budget per node.
const connectTimeout = 30 * time.Second

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()

	// The handshake is bounded; a client that stalls must not pin a goroutine.
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	command, address, err := s.handshake(conn)
	if err != nil {
		s.logger.Debug("socks handshake failed", "region", s.endpoint.Region, "error", err)
		return
	}
	_ = conn.SetDeadline(time.Time{})

	// Checked after the handshake but before any dial, so a client learns the reason
	// instead of seeing a dropped socket, and the kernel does not pay for an upstream
	// connection it will not use.
	if s.quota.Exceeded() {
		s.logger.Warn("listener quota exhausted, refusing connection",
			"region", s.endpoint.Region, "used_bytes", s.quota.Used())
		_ = writeReply(conn, replyNotAllowed)
		return
	}

	if command == commandUDPAssociate {
		s.serveUDPAssociate(conn, address)
		return
	}

	s.forwardRouted(conn, address, socksReply{conn})
}

// routeFor resolves the region for a destination. It sits outside handle so the
// decision is testable without a manager and a live listener, which is the only
// part of rule routing that is not already covered in proxy.
func (s *Server) routeFor(address string) (string, bool) {
	if s.router == nil {
		return s.endpoint.Region, false
	}
	switch routed, direct := s.router.Route(address); {
	case direct:
		return s.endpoint.Region, true
	case routed != "":
		return routed, false
	default:
		return s.endpoint.Region, false
	}
}

// directNode names the DIRECT target in connection listings, matching the rule
// spelling so an operator reading /connections sees the rule that fired.
const directNode = "DIRECT"

// forwardDirect dials the destination from this host. Only the full build can
// reach it, and only through a rule whose target is DIRECT: the lite build has no
// router, so a listener can never forward without a region.
func (s *Server) forwardDirect(conn net.Conn, address string, reply replyWriter) {
	connectCtx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	upstream, err := (&net.Dialer{}).DialContext(connectCtx, "tcp", address)
	if err != nil {
		s.logger.Warn("direct dial failed", "destination", address, "error", err)
		_ = reply.failed()
		return
	}
	defer upstream.Close()

	if err := reply.connected(); err != nil {
		return
	}

	slot := s.manager.BeginConnection(s.endpoint.Region, directNode, address)
	defer s.manager.FinishConnection(slot)

	s.logger.Debug("forwarding direct", "destination", address)
	relayWithIdleTimeout(s.limit(conn), upstream, s.idleTimeout, s.manager.Traffic())
}

// replyWriter answers the client once the outcome is known. The two inbound protocols say
// the same three things in different vocabularies — a status byte or a status line — so the
// forward path takes this instead of branching on which inbound it is serving.
type replyWriter interface {
	connected() error
	failed() error
	notAllowed() error
}

// socksReply answers in SOCKS5 reply codes.
type socksReply struct{ conn net.Conn }

func (r socksReply) connected() error  { return writeReply(r.conn, replySucceeded) }
func (r socksReply) failed() error     { return writeReply(r.conn, replyHostUnreachable) }
func (r socksReply) notAllowed() error { return writeReply(r.conn, replyNotAllowed) }

// forwardRouted resolves the destination, dials it through the region the rules chose, and
// relays. Both inbound protocols reach the same upstream through here: what differs is only
// how the client is told the outcome.
func (s *Server) forwardRouted(conn net.Conn, address string, reply replyWriter) {
	label, direct := s.routeFor(address)
	if direct {
		s.forwardDirect(conn, address, reply)
		return
	}

	region, ok := s.manager.RegionByTarget(label)
	if !ok {
		s.logger.Warn("rule routed to an unknown region", "target", label, "destination", address)
		_ = reply.failed()
		return
	}

	connectCtx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	upstream, node, err := s.manager.Acquire(connectCtx, region, address)
	cancel()
	if err != nil {
		s.logger.Warn("region could not reach destination", "region", region.Name, "destination", address, "error", err)
		_ = reply.failed()
		return
	}
	defer s.manager.Release(region)
	defer upstream.Close()

	if err := reply.connected(); err != nil {
		return
	}

	slot := s.manager.BeginConnection(region.Name, node, address)
	defer s.manager.FinishConnection(slot)

	s.logger.Debug("forwarding", "region", region.Name, "node", node, "destination", address)
	relayWithIdleTimeout(s.limit(conn), upstream, s.idleTimeout, s.manager.Traffic())
}

const (
	replySucceeded       = 0x00
	replyGeneralFailure  = 0x01
	replyHostUnreachable = 0x04
	// replyNotAllowed is what an exhausted quota answers. Refusing the connection is
	// the point: a spent budget that still accepted traffic would be a budget with no
	// effect.
	replyNotAllowed = 0x02
	// replyCommandNotSupported is what a build answers for a command it does not
	// carry, which tells the client more than a dropped connection does.
	replyCommandNotSupported = 0x07
)

// SOCKS5 commands. BIND is refused in every build: a proxy kernel has no inbound
// listener for a peer to call back to.
const (
	commandConnect      = 0x01
	commandUDPAssociate = 0x03
)

func (s *Server) handshake(conn net.Conn) (byte, string, error) {
	header := make([]byte, 2)
	if _, err := io.ReadFull(conn, header); err != nil {
		return 0, "", err
	}
	if header[0] != 0x05 {
		return 0, "", fmt.Errorf("unsupported socks version %d", header[0])
	}

	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return 0, "", err
	}
	// No authentication: the listener binds to loopback or a private interface,
	// and the gateway is the only client. A client that did not offer NO AUTH
	// must be refused rather than told it succeeded.
	noAuthOffered := false
	for _, method := range methods {
		if method == 0x00 {
			noAuthOffered = true
			break
		}
	}
	if !noAuthOffered {
		_, _ = conn.Write([]byte{0x05, 0xFF})
		return 0, "", fmt.Errorf("socks client offered no supported auth method")
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return 0, "", err
	}

	request := make([]byte, 4)
	if _, err := io.ReadFull(conn, request); err != nil {
		return 0, "", err
	}
	if request[0] != 0x05 {
		return 0, "", fmt.Errorf("unsupported request version %d", request[0])
	}
	switch request[1] {
	case commandConnect, commandUDPAssociate:
	default:
		// BIND and anything else is refused here; whether UDP ASSOCIATE is
		// actually served is the build's business, and it answers 0x07 itself.
		_ = writeReply(conn, replyCommandNotSupported)
		return 0, "", fmt.Errorf("unsupported command %d", request[1])
	}

	host, err := readAddress(conn, request[3])
	if err != nil {
		return 0, "", err
	}

	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBytes); err != nil {
		return 0, "", err
	}
	port := binary.BigEndian.Uint16(portBytes)
	return request[1], net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

func readAddress(conn net.Conn, addressType byte) (string, error) {
	switch addressType {
	case 0x01:
		buffer := make([]byte, 4)
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return "", err
		}
		return net.IP(buffer).String(), nil
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return "", err
		}
		buffer := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return "", err
		}
		return string(buffer), nil
	case 0x04:
		buffer := make([]byte, 16)
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return "", err
		}
		return net.IP(buffer).String(), nil
	default:
		return "", fmt.Errorf("unsupported address type %d", addressType)
	}
}

func writeReply(conn net.Conn, code byte) error {
	// The bound address is reported as 0.0.0.0:0; the client only needs the code.
	_, err := conn.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// relay copies in both directions until either side closes.
func relay(client net.Conn, upstream net.Conn) {
	relayWithIdleTimeout(client, upstream, 0, nil)
}

// relayWithIdleTimeout copies in both directions and closes the pair once it has
// carried no traffic for idle. A zero idle means no timeout.
//
// The timeout matters because a proxy routinely sees one peer vanish while the
// other stays silent. Without a bound, the read on the silent side never returns,
// so io.Copy blocks forever and every such connection leaks a goroutine plus two
// sockets until the process is restarted.
// SetRateLimit budgets this listener's throughput in bytes per second. Zero
// leaves it unlimited, which is what a profile without rate-limit gets.
func (s *Server) SetRateLimit(bytesPerSecond float64) {
	if bytesPerSecond > 0 {
		s.rateLimit = NewLimiter(bytesPerSecond)
	}
}

// SetQuota caps how many bytes this listener may relay in total. Zero leaves it
// unlimited.
func (s *Server) SetQuota(bytes int64) {
	if bytes > 0 {
		s.quota = NewQuota(bytes)
	}
}

// QuotaUsage reports how much of this listener's budget has been spent. Both values
// are zero when no quota is configured, which is also the default, so a caller can
// report "no limit" without knowing the config.
func (s *Server) QuotaUsage() (used int64, limit int64) {
	if s.quota == nil {
		return 0, 0
	}
	return s.quota.Used(), s.quota.limit
}

// limit wraps the client side when pacing or accounting is in play. Only the client
// connection is wrapped, and both settings are shared by both directions, so one
// bucket covers the whole relay rather than each copy independently.
func (s *Server) limit(conn net.Conn) net.Conn {
	if s.rateLimit == nil && s.quota == nil {
		return conn
	}
	return newLimitedConn(conn, s.rateLimit, s.quota)
}

func relayWithIdleTimeout(client net.Conn, upstream net.Conn, idle time.Duration, traffic *region.Traffic) {
	var waitGroup sync.WaitGroup
	waitGroup.Go(func() {
		copyWithIdleTimeout(upstream, client, idle, trafficCounter(traffic, true))
		// Half-close so the upstream sees EOF instead of waiting for a timeout.
		if closer, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = closer.CloseWrite()
		} else {
			_ = upstream.Close()
		}
	})
	waitGroup.Go(func() {
		copyWithIdleTimeout(client, upstream, idle, trafficCounter(traffic, false))
		if closer, ok := client.(interface{ CloseWrite() error }); ok {
			_ = closer.CloseWrite()
		} else {
			_ = client.Close()
		}
	})
	waitGroup.Wait()
}

func trafficCounter(traffic *region.Traffic, up bool) *atomic.Int64 {
	if traffic == nil {
		return nil
	}
	if up {
		return &traffic.Up
	}
	return &traffic.Down
}

// copyWithIdleTimeout forwards bytes until EOF or until idle passes with no
// traffic in either direction.
func copyWithIdleTimeout(destination net.Conn, source net.Conn, idle time.Duration, counter *atomic.Int64) {
	if idle <= 0 {
		if counter == nil {
			_, _ = io.Copy(destination, source)
			return
		}
		_, _ = io.Copy(&countingWriter{writer: destination, counter: counter}, source)
		return
	}

	buffer := make([]byte, 32*1024)
	for {
		// The deadline applies to this read only, so an active connection keeps
		// extending it and a stalled one expires.
		if err := source.SetReadDeadline(time.Now().Add(idle)); err != nil {
			return
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := destination.Write(buffer[:read]); writeErr != nil {
				return
			}
			if counter != nil {
				counter.Add(int64(read))
			}
		}
		if readErr != nil {
			return
		}
	}
}

type countingWriter struct {
	writer  io.Writer
	counter *atomic.Int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	written, err := c.writer.Write(p)
	if written > 0 {
		c.counter.Add(int64(written))
	}
	return written, err
}
