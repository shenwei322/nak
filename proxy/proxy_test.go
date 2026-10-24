package proxy

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// TestBuildSkipsUnsupportedNodeTypesKeepsRest proves a subscription carrying node
// types this kernel cannot dial still yields a working set instead of failing.
func TestBuildSkipsUnsupportedNodeTypesKeepsRest(t *testing.T) {
	profile := &config.Profile{
		Proxies: []config.ProxyEntry{
			{Name: "socks-a", Type: "socks5", Server: "203.0.113.1", Port: 1080},
			// wireguard is a transport this kernel does not implement. hysteria2 used to
			// stand here and no longer can, which is the point of a test like this: it
			// fails the moment the gap it describes closes.
			{Name: "wireguard-a", Type: "wireguard", Server: "203.0.113.2", Port: 51820},
			{Name: "vless-a", Type: "vless", Server: "203.0.113.3", Port: 443, UUID: "11111111-2222-3333-4444-555555555555"},
			{Name: "unknown", Type: "made-up", Server: "203.0.113.4", Port: 443},
		},
	}

	dialers, err := Build(profile, testLogger{})
	require.NoError(t, err)

	names := make([]string, 0, len(dialers))
	for _, dialer := range dialers {
		names = append(names, dialer.Name())
	}
	// DIRECT is always registered, because a profile may reference it without
	// declaring it as a proxy.
	assert.Equal(t, []string{"DIRECT", "socks-a", "vless-a"}, names)
}

// TestBuildRejectsProfileWithNoDialableNodes keeps a silently empty kernel from
// starting and reporting itself as healthy.
func TestBuildRejectsProfileWithNoDialableNodes(t *testing.T) {
	profile := &config.Profile{
		Proxies: []config.ProxyEntry{
			{Name: "tuic-a", Type: "tuic", Server: "203.0.113.2", Port: 443},
		},
	}

	_, err := Build(profile, testLogger{})
	require.Error(t, err)
}

// TestBuildRejectsNodeMissingRequiredFields surfaces a broken entry instead of
// creating a dialer that fails on first use.
func TestBuildRejectsNodeMissingRequiredFields(t *testing.T) {
	cases := []struct {
		name  string
		entry config.ProxyEntry
	}{
		{name: "vless without uuid", entry: config.ProxyEntry{Name: "v", Type: "vless", Server: "203.0.113.9", Port: 443}},
		{name: "socks without port", entry: config.ProxyEntry{Name: "s", Type: "socks5", Server: "203.0.113.9"}},
		{name: "trojan without password", entry: config.ProxyEntry{Name: "t", Type: "trojan", Server: "203.0.113.9", Port: 443}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := Build(&config.Profile{Proxies: []config.ProxyEntry{testCase.entry}}, testLogger{})
			require.Error(t, err)
		})
	}
}

// TestRegistryTracksFailureCooldown proves a failed node is skipped and later
// cleared, which is what makes failover work.
func TestRegistryTracksFailureCooldown(t *testing.T) {
	registry := NewRegistry()
	registry.Add([]Dialer{&stubDialer{name: "node-a"}})

	health := registry.HealthOf("node-a")
	assert.Equal(t, int32(0), health.Failures)
	assert.Equal(t, int64(0), health.CoolUntil)

	coolUntil := time.Now().Add(time.Minute).Unix()
	registry.ReportFailure("node-a", coolUntil)

	health = registry.HealthOf("node-a")
	assert.Equal(t, int32(1), health.Failures)
	assert.Equal(t, coolUntil, health.CoolUntil)

	registry.ReportSuccess("node-a")
	health = registry.HealthOf("node-a")
	assert.Equal(t, int64(0), health.CoolUntil, "success must clear the cooldown")
}

// TestRegistryIgnoresDuplicateNames keeps two profile entries with the same name
// from silently replacing each other.
func TestRegistryIgnoresDuplicateNames(t *testing.T) {
	registry := NewRegistry()
	registry.Add([]Dialer{&stubDialer{name: "node-a"}, &stubDialer{name: "node-a"}})
	assert.Equal(t, []string{"node-a"}, registry.Names())
}
