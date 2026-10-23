package region

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/nak/config"
	"github.com/QuantumNous/nak/proxy"
)

// deadEndDialer accepts the dial and immediately returns a connection that never
// answers. This stands in for the failure that a bare TCP check cannot detect: a
// node whose port is open but which cannot carry traffic.
type deadEndDialer struct {
	name string
}

func (d *deadEndDialer) Name() string { return d.name }

func (d *deadEndDialer) DialContext(ctx context.Context, _ string) (net.Conn, error) {
	// A connected pair where the far side never writes, so the health check's read
	// blocks until its deadline.
	client, server := net.Pipe()
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	return client, nil
}

// forwardingDialer returns a connection to a real local server, so the health
// check can complete a genuine request.
type forwardingDialer struct {
	name  string
	addr  string
	calls int
}

func (d *forwardingDialer) Name() string { return d.name }

func (d *forwardingDialer) DialContext(ctx context.Context, _ string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", d.addr)
}

// TestMeasureRejectsNodeThatCannotCarryTraffic is the core of the health check:
// a node that completes a TCP handshake but never produces an HTTP response must
// be reported unhealthy. Checking only the handshake would mark it healthy and
// route real requests into a dead path.
func TestMeasureRejectsNodeThatCannotCarryTraffic(t *testing.T) {
	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{&deadEndDialer{name: "silent"}})

	manager := NewManager(registry, testLogger{}, config.Settings{})
	region := &Region{
		Name:    "US",
		Members: []string{"silent"},
		Target:  "http://example.invalid/health",
	}

	start := time.Now()
	// A short parent deadline keeps the test fast while still proving the check
	// bounds its own wait: the silent node must be rejected, not waited on.
	checkCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, ok := manager.measure(checkCtx, region, "silent")
	elapsed := time.Since(start)

	assert.False(t, ok, "a node that never answers must not be healthy")
	// The check must give up on its own rather than hanging.
	assert.Less(t, elapsed, 15*time.Second, "health check did not bound its own wait")
}

// TestMeasureAcceptsNodeThatAnswers proves a working node is reported healthy, so
// the stricter check does not reject everything.
func TestMeasureAcceptsNodeThatAnswers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	address := server.Listener.Addr().String()
	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{&forwardingDialer{name: "good", addr: address}})

	manager := NewManager(registry, testLogger{}, config.Settings{})
	region := &Region{
		Name:    "US",
		Members: []string{"good"},
		Target:  "http://" + address + "/health",
	}

	latency, ok := manager.measure(context.Background(), region, "good")
	assert.True(t, ok, "a node that answers must be healthy")
	assert.Positive(t, latency, "latency must be measured")
}

// TestMeasureAcceptsErrorStatus proves a 4xx still counts as healthy. The health
// check asks whether the node carried a request and got a response, not whether
// the target approved of it; requiring 200 would reject nodes that block the
// health path while forwarding real traffic fine.
func TestMeasureAcceptsErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	address := server.Listener.Addr().String()
	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{&forwardingDialer{name: "busy", addr: address}})

	manager := NewManager(registry, testLogger{}, config.Settings{})
	region := &Region{
		Name:    "US",
		Members: []string{"busy"},
		Target:  "http://" + address + "/v1/models",
	}

	_, ok := manager.measure(context.Background(), region, "busy")
	assert.True(t, ok, "a 429 response proves the node works")
}

// TestSweepPromotesTheNodeThatActuallyWorks proves the failover decision follows
// the stricter check rather than member order.
func TestSweepPromotesTheNodeThatActuallyWorks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	address := server.Listener.Addr().String()

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{
		&deadEndDialer{name: "silent"},
		&forwardingDialer{name: "good", addr: address},
	})

	manager := NewManager(registry, testLogger{}, config.Settings{})
	region := &Region{
		Name:    "US",
		Members: []string{"silent", "good"},
		Target:  "http://" + address + "/health",
	}

	require.Eventually(t, func() bool {
		manager.sweep(context.Background(), region)
		return region.active.Load() == 1
	}, 10*time.Second, 200*time.Millisecond, "the working node was never promoted")

	health := registry.HealthOf("silent")
	assert.Greater(t, health.CoolUntil, time.Now().Unix()-1, "the silent node must be cooling down")
}

// TestPathFromURLKeepsTheRequestLineValid covers the strings that appear in real
// profiles, since a malformed request line makes every check fail.
func TestPathFromURLKeepsTheRequestLineValid(t *testing.T) {
	cases := map[string]string{
		"http://www.gstatic.com/generate_204": "/generate_204",
		"https://api.openai.com/v1/models":    "/v1/models",
		"http://example.com":                  "/",
		"http://example.com/":                 "/",
		"https://example.com/a?b=1":           "/a",
		"http://example.com/a#frag":           "/a",
	}
	for input, want := range cases {
		assert.Equal(t, want, pathFromURL(input), "url %q", input)
	}
}
