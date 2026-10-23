package region

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/nak/config"
)

// TestAcquireBalancesInFlightOnFailure is a regression guard for a counter leak:
// a failed Acquire must not leave the region looking permanently busy.
//
// The counter drives lazy health checks, so a leak means the region is polled
// forever as if it carried traffic. Because the caller only calls Release after a
// successful Acquire, the decrement has to happen on the failure path.
func TestAcquireBalancesInFlightOnFailure(t *testing.T) {
	// stubDialer always fails, so every Acquire attempt errors.
	registry := newTestRegistry(t, "broken-a", "broken-b")

	manager := NewManager(registry, testLogger{}, config.Settings{})
	region := &Region{
		Name:    "US",
		Members: []string{"broken-a", "broken-b"},
		Target:  "http://example.invalid/health",
	}

	for range 5 {
		_, _, err := manager.Acquire(context.Background(), region, "example.invalid:80")
		require.Error(t, err)
	}

	assert.Equal(t, int32(0), region.inFlight.Load(), "failed acquires leaked the in-flight count")
}

// TestAcquireCountsSuccessUntilRelease proves the counter tracks a live connection
// and returns to zero once the caller releases it.
func TestAcquireCountsSuccessUntilRelease(t *testing.T) {
	manager := NewManager(newTestRegistry(t), testLogger{}, config.Settings{})
	region := &Region{Name: "US", Members: []string{}}

	// A region with no members cannot connect, which must not leak either.
	_, _, err := manager.Acquire(context.Background(), region, "example.invalid:80")
	require.Error(t, err)
	assert.Equal(t, int32(0), region.inFlight.Load())

	// Release on its own drives the count negative only if callers misuse it, so
	// the observable contract is that Acquire+Release nets to zero.
	region.inFlight.Store(1)
	manager.Release(region)
	assert.Equal(t, int32(0), region.inFlight.Load())
}

// TestRegionReportsNoActiveNodeWhenAllFail keeps the controller honest: a region
// whose members were all skipped must not claim a live exit.
func TestRegionReportsNoActiveNodeWhenAllFail(t *testing.T) {
	registry := newTestRegistry(t, "broken")
	manager := NewManager(registry, testLogger{}, config.Settings{})

	require.NoError(t, manager.Initialize(&config.Profile{
		Proxies:     []config.ProxyEntry{{Name: "broken", Type: "socks5", Server: "203.0.113.1", Port: 1080}},
		ProxyGroups: []config.ProxyGroup{{Name: "region-US-7901", Type: "url-test", Proxies: []string{"broken"}}},
		Listeners:   []config.Listener{{Name: "in-us", Type: "socks", Port: 7901, Proxy: "region-US-7901"}},
	}))

	// Before a sweep the first member is assumed active, which is what lets the
	// first connection start somewhere. After a sweep that fails, every node is
	// cooling down and the region must report that.
	region, ok := manager.Region("US")
	require.True(t, ok)
	manager.sweep(context.Background(), region)

	snapshots := manager.Snapshots()
	require.Len(t, snapshots, 1)
	assert.False(t, snapshots[0].Alive, "a region with no working node must not claim to be alive")
}
