package admin

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/region"
)

// newTestKernel builds a two-node kernel with one region, which is the smallest
// shape that still exercises member replacement and node pinning.
func newTestKernel(t *testing.T, overridePath string) (*Manager, *region.Manager) {
	t.Helper()

	profile := &config.Profile{
		Proxies: []config.ProxyEntry{
			{Name: "node-a", Type: "socks5", Server: "127.0.0.1", Port: 1080},
			{Name: "node-b", Type: "socks5", Server: "127.0.0.1", Port: 1081},
		},
		ProxyGroups: []config.ProxyGroup{
			{Name: "region-US-7901", Type: "url-test", Proxies: []string{"node-a", "node-b"}},
		},
		Listeners: []config.Listener{
			{Name: "in-us", Type: "socks", Port: 7901, Proxy: "region-US-7901"},
		},
	}

	dialers, err := proxy.Build(profile, discardLogger{})
	require.NoError(t, err)
	registry := proxy.NewRegistry()
	registry.Add(dialers)

	regions := region.NewManager(registry, discardLogger{}, config.Settings{})
	require.NoError(t, regions.Initialize(profile))

	return NewManager(overridePath, registry, regions), regions
}

// TestAddNodeRegistersAndJoinsRegion covers the operator's primary action: create
// a node and have the region use it immediately.
func TestAddNodeRegistersAndJoinsRegion(t *testing.T) {
	manager, regions := newTestKernel(t, "")

	err := manager.AddNode(config.ProxyEntry{
		Name:   "node-c",
		Type:   "socks5",
		Server: "127.0.0.1",
		Port:   1082,
	}, "US")
	require.NoError(t, err)

	_, exists := manager.registry.Lookup("node-c")
	assert.True(t, exists, "the node should be dialable right after it is added")

	snapshot := findRegion(t, regions, "US")
	assert.Contains(t, snapshot.Members, "node-c")
}

// TestAddNodeRejectsDuplicateAndInvalidInput keeps a bad edit from corrupting the
// registry or leaving a half-configured node behind.
func TestAddNodeRejectsDuplicateAndInvalidInput(t *testing.T) {
	manager, _ := newTestKernel(t, "")

	require.Error(t, manager.AddNode(config.ProxyEntry{
		Name: "node-a", Type: "socks5", Server: "127.0.0.1", Port: 1080,
	}, ""), "a duplicate name must be refused")

	require.Error(t, manager.AddNode(config.ProxyEntry{
		Name: "node-d", Type: "socks5", Server: "127.0.0.1", Port: 0,
	}, ""), "an out-of-range port must be refused")

	_, exists := manager.registry.Lookup("node-d")
	assert.False(t, exists, "a refused node must not be registered")
}

// TestRemoveNodeRefusesToEmptyARegion guards the invariant that a listener always
// has something to dial. Removing the second-to-last member is allowed; removing
// the last one is refused.
func TestRemoveNodeRefusesToEmptyARegion(t *testing.T) {
	manager, regions := newTestKernel(t, "")

	require.NoError(t, manager.RemoveNode("node-a"))
	assert.Equal(t, []string{"node-b"}, findRegion(t, regions, "US").Members)

	err := manager.RemoveNode("node-b")
	require.Error(t, err, "the last member of a region must not be removable")
	assert.Contains(t, err.Error(), "only member")

	// The refusal must leave the region usable rather than half-updated.
	assert.Equal(t, []string{"node-b"}, findRegion(t, regions, "US").Members)
	_, exists := manager.registry.Lookup("node-b")
	assert.True(t, exists, "a refused removal must not unregister the node")
}

// TestRemoveNodeDropsMembershipEverywhere proves a removed node cannot linger in
// a region list and fail on the next connection.
func TestRemoveNodeDropsMembershipEverywhere(t *testing.T) {
	manager, regions := newTestKernel(t, "")

	require.NoError(t, manager.RemoveNode("node-b"))

	snapshot := findRegion(t, regions, "US")
	assert.Equal(t, []string{"node-a"}, snapshot.Members)
	assert.NotContains(t, snapshot.Members, "node-b")
}

// TestSelectNodePinsRegion covers choosing an exit explicitly instead of letting
// the health sweep decide.
func TestSelectNodePinsRegion(t *testing.T) {
	manager, regions := newTestKernel(t, "")

	require.NoError(t, manager.SelectNode("US", "node-b"))

	active, ok := regions.ActiveNode("US")
	require.True(t, ok)
	assert.Equal(t, "node-b", active)

	require.Error(t, manager.SelectNode("US", "missing"), "an unknown node must be refused")
	require.Error(t, manager.SelectNode("XX", "node-a"), "an unknown region must be refused")
}

// TestOverrideSurvivesRestart is the reason the override file exists: an operator
// edit must still be in force after the process comes back.
func TestOverrideSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "override.yaml")

	first, _ := newTestKernel(t, path)
	require.NoError(t, first.AddNode(config.ProxyEntry{
		Name: "node-c", Type: "socks5", Server: "127.0.0.1", Port: 1082,
	}, "US"))
	require.NoError(t, first.SelectNode("US", "node-c"))
	require.NoError(t, first.RemoveNode("node-b"))

	_, err := os.Stat(path)
	require.NoError(t, err, "the override file should have been written")

	second, secondRegions := newTestKernel(t, path)
	require.NoError(t, second.Load())

	_, exists := second.registry.Lookup("node-c")
	assert.True(t, exists, "an added node should be rebuilt from the override")

	_, exists = second.registry.Lookup("node-b")
	assert.False(t, exists, "a removed node should stay removed")

	active, ok := secondRegions.ActiveNode("US")
	require.True(t, ok)
	assert.Equal(t, "node-c", active, "the pinned node should survive a restart")
}

// TestLoadToleratesMissingFile keeps a first start from failing just because no
// operator has edited anything yet.
func TestLoadToleratesMissingFile(t *testing.T) {
	manager, _ := newTestKernel(t, filepath.Join(t.TempDir(), "absent.yaml"))
	require.NoError(t, manager.Load())
}

// findRegion returns one region snapshot by label.
func findRegion(t *testing.T, regions *region.Manager, label string) region.Snapshot {
	t.Helper()
	for _, snapshot := range regions.Snapshots() {
		if snapshot.Region == label {
			return snapshot
		}
	}
	t.Fatalf("region %q not found", label)
	return region.Snapshot{}
}
