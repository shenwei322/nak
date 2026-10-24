package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/admin"
	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/region"
)

// newTestServer builds a controller over one region so the API contract can be
// asserted without a live kernel.
func newTestServer(t *testing.T) *Server {
	t.Helper()

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{&stubDialer{name: "node-a"}, &stubDialer{name: "node-b"}})

	manager := region.NewManager(registry, testLogger{}, config.Settings{})
	require.NoError(t, manager.Initialize(&config.Profile{
		Proxies: []config.ProxyEntry{
			{Name: "node-a", Type: "socks5", Server: "203.0.113.1", Port: 1080},
			{Name: "node-b", Type: "socks5", Server: "203.0.113.2", Port: 1080},
		},
		ProxyGroups: []config.ProxyGroup{
			{Name: "region-US-7901", Type: "url-test", Proxies: []string{"node-a", "node-b"}},
		},
		Listeners: []config.Listener{
			{Name: "in-us", Type: "socks", Port: 7901, Listen: "127.0.0.1", Proxy: "region-US-7901"},
		},
	}))

	server, err := NewServer(manager, registry, nil, testLogger{}, config.Settings{})
	require.NoError(t, err)
	return server
}

func get(t *testing.T, server *Server, path string) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

// TestProxiesReportsRegionGroupWithPort is the contract new-api depends on: the
// group name carries the port, because the kernel does not report listener ports
// anywhere else.
func TestProxiesReportsRegionGroupWithPort(t *testing.T) {
	recorder := get(t, newTestServer(t), "/proxies")
	require.Equal(t, http.StatusOK, recorder.Code)

	var payload struct {
		Proxies map[string]struct {
			All   []string `json:"all"`
			Now   string   `json:"now"`
			Alive bool     `json:"alive"`
			Type  string   `json:"type"`
		} `json:"proxies"`
	}
	require.NoError(t, decodeResponse(recorder, &payload))

	group, ok := payload.Proxies["region-US-7901"]
	require.True(t, ok, "region group missing from /proxies")
	assert.Equal(t, []string{"node-a", "node-b"}, group.All)
	assert.Equal(t, "url-test", group.Type)

	// DIRECT is enumerated by callers that walk every entry.
	_, hasDirect := payload.Proxies["DIRECT"]
	assert.True(t, hasDirect)
}

// TestProxiesReportsActiveNode proves the selected node is exposed only once it has
// been measured. Before a health sweep the kernel must not claim an exit is alive,
// because doing so tells the gateway to route traffic into an unverified path.
func TestProxiesReportsActiveNode(t *testing.T) {
	server := newTestServer(t)

	// Before any sweep the region is reported down with no active node.
	recorder := get(t, server, "/proxies")
	require.Equal(t, http.StatusOK, recorder.Code)

	var before struct {
		Proxies map[string]struct {
			Now   string `json:"now"`
			Alive bool   `json:"alive"`
		} `json:"proxies"`
	}
	require.NoError(t, decodeResponse(recorder, &before))

	group := before.Proxies["region-US-7901"]
	assert.Empty(t, group.Now, "an unmeasured region must not name an active node")
	assert.False(t, group.Alive, "an unmeasured region must not report itself alive")
}

// TestProxiesReportsAliveAfterSuccessfulSweep proves a region whose node answers is
// reported alive with that node named, which is what makes discovery useful.
func TestProxiesReportsAliveAfterSuccessfulSweep(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()

	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{&forwardingDialer{addr: target.Listener.Addr().String()}})

	manager := region.NewManager(registry, testLogger{}, config.Settings{})
	require.NoError(t, manager.Initialize(&config.Profile{
		Proxies: []config.ProxyEntry{{Name: "node-a", Type: "socks5", Server: "203.0.113.1", Port: 1080}},
		ProxyGroups: []config.ProxyGroup{{
			Name:      "region-US-7901",
			Type:      "url-test",
			Proxies:   []string{"node-a"},
			URL:       "http://" + target.Listener.Addr().String() + "/health",
			Interval:  600,
			Tolerance: 50,
		}},
		Listeners: []config.Listener{{Name: "in-us", Type: "socks", Port: 7901, Listen: "127.0.0.1", Proxy: "region-US-7901"}},
	}))

	// StartHealthChecks sweeps immediately, so the region becomes measurable without
	// waiting for the interval.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.StartHealthChecks(ctx)

	controller, err := NewServer(manager, registry, nil, testLogger{}, config.Settings{})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		recorder := httptest.NewRecorder()
		controller.http.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/proxies", nil))

		var payload struct {
			Proxies map[string]struct {
				Now   string `json:"now"`
				Alive bool   `json:"alive"`
			} `json:"proxies"`
		}
		if err := decodeResponse(recorder, &payload); err != nil {
			return false
		}
		group := payload.Proxies["region-US-7901"]
		return group.Alive && group.Now == "node-a"
	}, 10*time.Second, 100*time.Millisecond, "region never reported the working node as alive")
}

// TestConfigsListsListeners keeps discovery working when a caller reads the
// listener list instead of the groups.
func TestConfigsListsListeners(t *testing.T) {
	recorder := get(t, newTestServer(t), "/configs")
	require.Equal(t, http.StatusOK, recorder.Code)

	var payload struct {
		Listeners []struct {
			Region  string `json:"region"`
			Port    int    `json:"port"`
			Address string `json:"address"`
		} `json:"listeners"`
	}
	require.NoError(t, decodeResponse(recorder, &payload))
	require.Len(t, payload.Listeners, 1)
	assert.Equal(t, "US", payload.Listeners[0].Region)
	assert.Equal(t, 7901, payload.Listeners[0].Port)
}

// TestRejectsNonGetRequests keeps the controller read-only, since it exposes
// state and nothing else.
func TestRejectsNonGetRequests(t *testing.T) {
	server := newTestServer(t)
	recorder := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/proxies", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
}

// TestNewServerRefusesOpenWritesOnPublicBind is the guard that keeps a routable
// controller from accepting anonymous reconfiguration.
func TestNewServerRefusesOpenWritesOnPublicBind(t *testing.T) {
	registry := proxy.NewRegistry()
	registry.Add([]proxy.Dialer{&stubDialer{name: "node-a"}})

	manager := region.NewManager(registry, testLogger{}, config.Settings{})
	require.NoError(t, manager.Initialize(&config.Profile{
		Proxies: []config.ProxyEntry{{Name: "node-a", Type: "socks5", Server: "203.0.113.1", Port: 1080}},
		ProxyGroups: []config.ProxyGroup{
			{Name: "region-US-7901", Type: "url-test", Proxies: []string{"node-a"}},
		},
		Listeners: []config.Listener{
			{Name: "in-us", Type: "socks", Port: 7901, Listen: "127.0.0.1", Proxy: "region-US-7901"},
		},
	}))

	adminManager := admin.NewManager("", registry, manager)

	_, err := NewServer(manager, registry, adminManager, testLogger{}, config.Settings{ExternalController: "0.0.0.0:9091"})
	require.Error(t, err, "a public bind without a secret must be refused")
	assert.Contains(t, err.Error(), "needs a secret")

	// The same address with a secret is allowed, and loopback without one is too.
	_, err = NewServer(manager, registry, adminManager, testLogger{}, config.Settings{ExternalController: "0.0.0.0:9091", Secret: "s3cret"})
	require.NoError(t, err)

	_, err = NewServer(manager, registry, adminManager, testLogger{}, config.Settings{ExternalController: "127.0.0.1:9091"})
	require.NoError(t, err)
}

// TestConfigsOmitsUnimplementedModes proves the response no longer claims a rule
// engine or concurrent dialing exists. Those keys used to carry mihomo's shape
// while nothing behind them was implemented.
func TestConfigsOmitsUnimplementedModes(t *testing.T) {
	recorder := get(t, newTestServer(t), "/configs")
	require.Equal(t, http.StatusOK, recorder.Code)

	var payload map[string]any
	require.NoError(t, decodeResponse(recorder, &payload))
	assert.NotContains(t, payload, "mode")
	assert.NotContains(t, payload, "tcp-concurrent")
	assert.Contains(t, payload, "listeners")
}

// TestConnectionsAndTrafficReportCounters covers the two observability endpoints:
// a forwarded stream shows up in the connection log and its bytes in the counters.
func TestConnectionsAndTrafficReportCounters(t *testing.T) {
	server := newTestServer(t)
	slot := server.manager.BeginConnection("US", "node-a", "example.com:443")
	server.manager.Traffic().Up.Add(120)
	server.manager.Traffic().Down.Add(340)

	var connections struct {
		Connections []region.Connection `json:"connections"`
	}
	recorder := get(t, server, "/connections")
	require.Equal(t, http.StatusOK, recorder.Code)
	require.NoError(t, decodeResponse(recorder, &connections))
	require.Len(t, connections.Connections, 1)
	assert.Equal(t, "example.com:443", connections.Connections[0].Destination)
	assert.Equal(t, "US", connections.Connections[0].Region)

	var traffic struct {
		Up   int64 `json:"up"`
		Down int64 `json:"down"`
	}
	recorder = get(t, server, "/traffic")
	require.Equal(t, http.StatusOK, recorder.Code)
	require.NoError(t, decodeResponse(recorder, &traffic))
	assert.Equal(t, int64(120), traffic.Up)
	assert.Equal(t, int64(340), traffic.Down)

	server.manager.FinishConnection(slot)
	assert.NotZero(t, server.manager.Connections()[0].Ended)
}

// TestProxyDelayRejectsUnknownRegion proves the probe reports a failure instead of
// answering with a fabricated latency.
func TestProxyDelayRejectsUnknownRegion(t *testing.T) {
	recorder := get(t, newTestServer(t), "/proxies/region-XX-7901/delay")
	assert.Equal(t, http.StatusGatewayTimeout, recorder.Code)
}

// TestMemoryReportsHeap keeps the memory endpoint wired to the runtime counters.
func TestMemoryReportsHeap(t *testing.T) {
	recorder := get(t, newTestServer(t), "/memory")
	require.Equal(t, http.StatusOK, recorder.Code)

	var payload struct {
		HeapInuse uint64 `json:"heap_inuse"`
	}
	require.NoError(t, decodeResponse(recorder, &payload))
	assert.Positive(t, payload.HeapInuse)
}
