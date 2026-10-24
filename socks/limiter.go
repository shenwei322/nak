package socks

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Limiter paces a listener's throughput with a token bucket. Both directions of a
// connection share one bucket, because an operator writing "10M" means ten megabytes
// through that port, not ten in each direction.
type Limiter struct {
	rate   float64
	burst  float64
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

// NewLimiter builds a bucket whose burst is a tenth of a second of traffic, with a
// floor so a very small budget still admits one packet at a time.
func NewLimiter(rateBytes float64) *Limiter {
	burst := rateBytes / 10
	if burst < 4096 {
		burst = 4096
	}
	return &Limiter{rate: rateBytes, burst: burst, tokens: burst, last: time.Now()}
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

// Quota caps the total bytes a listener may relay. It does not slow anything down:
// once the budget is spent new connections are refused, which is what a metered
// plan asks for. Silently throttling instead would keep spending an allowance the
// operator wanted stopped.
type Quota struct {
	limit int64
	used  atomic.Int64
}

func NewQuota(limit int64) *Quota { return &Quota{limit: limit} }

func (q *Quota) add(n int) {
	if q == nil || n <= 0 {
		return
	}
	q.used.Add(int64(n))
}

// Exceeded reports whether the budget is spent. A nil quota and a zero limit both
// mean unlimited, which is the default for a listener that never mentions one.
func (q *Quota) Exceeded() bool {
	return q != nil && q.limit > 0 && q.used.Load() >= q.limit
}

func (q *Quota) Used() int64 {
	if q == nil {
		return 0
	}
	return q.used.Load()
}

// limitedConn applies pacing and accounting to both directions of a connection.
type limitedConn struct {
	net.Conn
	limiter *Limiter
	quota   *Quota
}

func newLimitedConn(conn net.Conn, limiter *Limiter, quota *Quota) *limitedConn {
	return &limitedConn{Conn: conn, limiter: limiter, quota: quota}
}

func (c *limitedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.quota.add(n)
	return n, err
}

func (c *limitedConn) Write(p []byte) (int, error) {
	if c.limiter != nil {
		if err := c.limiter.wait(context.Background(), len(p)); err != nil {
			return 0, err
		}
	}
	n, err := c.Conn.Write(p)
	c.quota.add(n)
	return n, err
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

// ParseBytes reads a byte count with an optional binary suffix, shared by the
// rate-limit and quota keys so a profile cannot accept one spelling and reject the
// other.
func ParseBytes(spec string) (float64, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return 0, nil
	}

	multiplier := 1.0
	switch trimmed[len(trimmed)-1] {
	case 'k', 'K':
		multiplier = 1024
	case 'm', 'M':
		multiplier = 1024 * 1024
	case 'g', 'G':
		multiplier = 1024 * 1024 * 1024
	}
	if multiplier != 1.0 {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if trimmed == "" {
		return 0, fmt.Errorf("missing number in %q", spec)
	}

	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q: %w", spec, err)
	}
	if value <= 0 {
		return 0, fmt.Errorf("size %q must be positive", spec)
	}
	return value * multiplier, nil
}

// ParseRateLimit is the name the listener's rate-limit key uses.
func ParseRateLimit(spec string) (float64, error) { return ParseBytes(spec) }

var _ io.Reader = (*limitedConn)(nil)
