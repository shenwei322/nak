package socks

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limiter is a token bucket measured in bytes per second, shared by both
// directions of one relay.
//
// A shared bucket is the honest model for a per-region budget: an operator who
// sets 10M means ten megabytes through that port, not ten in each direction. Two
// independent buckets would quietly double the ceiling.
type Limiter struct {
	rate   float64
	burst  float64
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

// NewLimiter builds a limiter that allows rateBytes per second with a burst of one
// tenth of a second, which is enough to absorb normal scheduling jitter without
// letting a stalled reader bank a large allowance.
func NewLimiter(rateBytes float64) *Limiter {
	burst := rateBytes / 10
	if burst < 4096 {
		burst = 4096
	}
	return &Limiter{
		rate:   rateBytes,
		burst:  burst,
		tokens: burst,
		last:   time.Now(),
	}
}

// wait blocks until n bytes may pass. It is called by both directions, so the
// lock covers only the arithmetic and never a write.
//
// The claim is split into burst-sized chunks because the bucket is capped at
// burst: a single 256 KB claim against a 25 KB bucket can never be satisfied, and
// asking for it in one piece would wait forever instead of pacing.
func (l *Limiter) wait(ctx context.Context, n int) error {
	for n > 0 {
		chunk := n
		if float64(chunk) > l.burst {
			chunk = int(l.burst)
		}
		if err := l.take(ctx, chunk); err != nil {
			return err
		}
		n -= chunk
	}
	return nil
}

func (l *Limiter) take(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	for {
		l.mu.Lock()
		now := time.Now()
		l.tokens += now.Sub(l.last).Seconds() * l.rate
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.last = now
		if l.tokens >= float64(n) {
			l.tokens -= float64(n)
			l.mu.Unlock()
			return nil
		}
		deficit := (float64(n) - l.tokens) / l.rate
		l.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(deficit * float64(time.Second))):
		}
	}
}

// limitedConn applies one bucket to both directions of a connection.
type limitedConn struct {
	net.Conn
	limiter *Limiter
}

func newLimitedConn(conn net.Conn, limiter *Limiter) net.Conn {
	return &limitedConn{Conn: conn, limiter: limiter}
}

func (c *limitedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		if waitErr := c.limiter.wait(context.Background(), n); waitErr != nil {
			return n, err
		}
	}
	return n, err
}

func (c *limitedConn) Write(p []byte) (int, error) {
	if err := c.limiter.wait(context.Background(), len(p)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

// CloseWrite is forwarded rather than hidden, because the relay half-closes an
// upstream to signal EOF. Wrapping the connection without this method would turn
// every graceful half-close into a full close.
func (c *limitedConn) CloseWrite() error {
	if closer, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return c.Conn.Close()
}

// parseRateLimit reads a listener's rate-limit value: a number with an optional K,
// M or G suffix, meaning bytes per second. Empty means no limit, because a profile
// that does not mention bandwidth must not get one invented for it.
func ParseRateLimit(spec string) (float64, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return 0, nil
	}

	multiplier := 1.0
	switch trimmed[len(trimmed)-1] {
	case 'K', 'k':
		multiplier = 1024
		trimmed = trimmed[:len(trimmed)-1]
	case 'M', 'm':
		multiplier = 1024 * 1024
		trimmed = trimmed[:len(trimmed)-1]
	case 'G', 'g':
		multiplier = 1024 * 1024 * 1024
		trimmed = trimmed[:len(trimmed)-1]
	}

	value, err := strconv.ParseFloat(strings.TrimSpace(trimmed), 64)
	if err != nil {
		return 0, fmt.Errorf("rate-limit %q: %w", spec, err)
	}
	if value <= 0 {
		return 0, fmt.Errorf("rate-limit %q must be greater than zero", spec)
	}
	return value * multiplier, nil
}

var _ io.Reader = (*limitedConn)(nil)
