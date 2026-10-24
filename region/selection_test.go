package region

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
)

// refusingDialer fails immediately, which is how a dead node behaves once its
// port is closed. It keeps the selection tests fast: measure returns without
// waiting for a deadline.
type refusingDialer struct{ name string }

func (d *refusingDialer) Name() string { return d.name }

func (d *refusingDialer) DialContext(context.Context, string) (net.Conn, error) {
	return nil, net.ErrClosed
}

func latencyServer(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(delay)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	return server
}

func serverAddr(server *httptest.Server) string {
	return strings.TrimPrefix(server.URL, "http://")
}

// TestSweepKeepsNodeWithinTolerance covers the point of tolerance: a node that is
// only marginally slower than the fastest one must not be replaced, because
// replacing it on every sweep makes the exit flap.
func TestSweepKeepsNodeWithinTolerance(t *testing.T) {
	fast := latencyServer(t, 0)
	slow := latencyServer(t, 60*time.Millisecond)

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{
		&forwardingDialer{name: "slow", addr: serverAddr(slow)},
		&forwardingDialer{name: "fast", addr: serverAddr(fast)},
	})
	manager := NewManager(registry, testLogger{}, config.Settings{})

	region := &Region{
		Name:      "US",
		Members:   []string{"slow", "fast"},
		Target:    fast.URL + "/health",
		Tolerance: 200,
		Mode:      "url-test",
	}
	region.active.Store(0)

	manager.sweep(context.Background(), region)
	assert.Equal(t, int32(0), region.active.Load(), "slow stayed inside the band and must not be replaced")
}

// TestSweepSwitchesOutsideTolerance is the other half: with tolerance disabled the
// fastest node wins, which is what an operator who sets tolerance: 0 asked for.
func TestSweepSwitchesOutsideTolerance(t *testing.T) {
	fast := latencyServer(t, 0)
	slow := latencyServer(t, 60*time.Millisecond)

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{
		&forwardingDialer{name: "slow", addr: serverAddr(slow)},
		&forwardingDialer{name: "fast", addr: serverAddr(fast)},
	})
	manager := NewManager(registry, testLogger{}, config.Settings{})

	region := &Region{
		Name:    "US",
		Members: []string{"slow", "fast"},
		Target:  fast.URL + "/health",
		Mode:    "url-test",
	}
	region.active.Store(0)

	manager.sweep(context.Background(), region)
	assert.Equal(t, int32(1), region.active.Load(), "the faster node must win when tolerance is zero")
}

// TestSweepFallbackPicksFirstHealthy proves fallback follows member order instead
// of latency, which is what distinguishes it from url-test.
func TestSweepFallbackPicksFirstHealthy(t *testing.T) {
	fast := latencyServer(t, 0)
	slower := latencyServer(t, 20*time.Millisecond)

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{
		&refusingDialer{name: "dead"},
		&forwardingDialer{name: "second", addr: serverAddr(slower)},
		&forwardingDialer{name: "third", addr: serverAddr(fast)},
	})
	manager := NewManager(registry, testLogger{}, config.Settings{})

	region := &Region{
		Name:    "US",
		Members: []string{"dead", "second", "third"},
		Target:  fast.URL + "/health",
		Mode:    "fallback",
	}
	region.active.Store(2)

	manager.sweep(context.Background(), region)
	assert.Equal(t, int32(1), region.active.Load(), "fallback must take the first healthy member in order")
}

// TestSweepSelectKeepsPinnedNode proves a pinned region stays pinned while the
// node answers, even when a faster member exists.
func TestSweepSelectKeepsPinnedNode(t *testing.T) {
	fast := latencyServer(t, 0)
	slower := latencyServer(t, 20*time.Millisecond)

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{
		&forwardingDialer{name: "fast", addr: serverAddr(fast)},
		&forwardingDialer{name: "pinned", addr: serverAddr(slower)},
	})
	manager := NewManager(registry, testLogger{}, config.Settings{})

	region := &Region{
		Name:    "US",
		Members: []string{"fast", "pinned"},
		Target:  fast.URL + "/health",
		Mode:    "select",
	}
	region.active.Store(1)

	manager.sweep(context.Background(), region)
	assert.Equal(t, int32(1), region.active.Load(), "a pinned node that still answers must not be replaced")
}

// TestSweepSelectFailsOverFromPinnedNode proves pinning is a preference: a pinned
// node that stopped answering must be abandoned.
func TestSweepSelectFailsOverFromPinnedNode(t *testing.T) {
	fast := latencyServer(t, 0)

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{
		&forwardingDialer{name: "fast", addr: serverAddr(fast)},
		&refusingDialer{name: "pinned"},
	})
	manager := NewManager(registry, testLogger{}, config.Settings{})

	region := &Region{
		Name:    "US",
		Members: []string{"fast", "pinned"},
		Target:  fast.URL + "/health",
		Mode:    "select",
	}
	region.active.Store(1)

	manager.sweep(context.Background(), region)
	assert.Equal(t, int32(0), region.active.Load(), "a dead pinned node must be abandoned")
}

// TestNormalizedGroupTypeReportsDeclaredAlgorithm pins the mapping and the warning
// path for a type the kernel cannot run.
func TestNormalizedGroupTypeReportsDeclaredAlgorithm(t *testing.T) {
	cases := map[string]string{
		"":             "url-test",
		"url-test":     "url-test",
		"select":       "select",
		"fallback":     "fallback",
		"load-balance": "load-balance",
		"LOAD-BALANCE": "load-balance",
		"random":       "url-test",
	}

	for declared, want := range cases {
		assert.Equal(t, want, normalizedGroupType(declared, testLogger{}, "US"), declared)
	}
}
