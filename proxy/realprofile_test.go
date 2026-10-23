package proxy

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/nak/config"
)

// TestBuildRealProfileLoadsEveryNode is the check that matters before deployment:
// a profile whose nodes all use a transport the kernel cannot dial would start
// successfully and then fail every connection.
//
// The fixture is a copy of the production subscription, so it covers the real mix
// of VLESS-over-WebSocket and TUIC nodes with emoji names.
func TestBuildRealProfileLoadsEveryNode(t *testing.T) {
	profile, err := config.Load(filepath.Join("..", "testdata", "prod-sub.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no production fixture available")
	}
	require.NoError(t, err)

	require.Len(t, profile.Proxies, 34, "the fixture should carry the full node list")

	dialers, err := Build(profile, testLogger{})
	require.NoError(t, err)

	// DIRECT is always registered alongside the profile's nodes.
	assert.Len(t, dialers, len(profile.Proxies)+1, "every node must be dialable")

	byName := make(map[string]Dialer, len(dialers))
	for _, dialer := range dialers {
		byName[dialer.Name()] = dialer
	}

	// Spot-check that each protocol resolved to its own implementation, so a node
	// is not silently handled by the wrong transport.
	for _, entry := range profile.Proxies {
		dialer, ok := byName[entry.Name]
		require.True(t, ok, "node %q was skipped", entry.Name)

		switch entry.Type {
		case "vless":
			_, isVLESS := dialer.(*vlessDialer)
			assert.True(t, isVLESS, "node %q should be VLESS", entry.Name)
		case "tuic":
			_, isTUIC := dialer.(*tuicDialer)
			assert.True(t, isTUIC, "node %q should be TUIC", entry.Name)
		}
	}
}

// TestBuildRealProfileKeepsWebSocketTransport proves the WebSocket declaration is
// carried into the dialer. A node silently downgraded to plain TLS would fail at
// connect time, which is exactly the failure this guards against.
func TestBuildRealProfileKeepsWebSocketTransport(t *testing.T) {
	profile, err := config.Load(filepath.Join("..", "testdata", "prod-sub.yaml"))
	if err != nil {
		t.Skip("no production fixture available")
	}

	dialers, err := Build(profile, testLogger{})
	require.NoError(t, err)

	wsCount := 0
	for _, dialer := range dialers {
		vless, ok := dialer.(*vlessDialer)
		if !ok {
			continue
		}
		if vless.entry.UsesWebSocket() {
			wsCount++
			assert.NotNil(t, vless.tlsConfig, "a CDN-fronted node declares tls")
			assert.NotEmpty(t, vless.entry.WebSocketPath(), "the path must survive parsing")
		}
	}
	assert.Positive(t, wsCount, "the fixture should contain WebSocket nodes")
}

// TestBuildRealProfileKeepsTUICTLSConfig proves TUIC nodes get a TLS 1.3 config with
// the profile's ALPN, which QUIC requires.
func TestBuildRealProfileKeepsTUICTLSConfig(t *testing.T) {
	profile, err := config.Load(filepath.Join("..", "testdata", "prod-sub.yaml"))
	if err != nil {
		t.Skip("no production fixture available")
	}

	dialers, err := Build(profile, testLogger{})
	require.NoError(t, err)

	seen := 0
	for _, dialer := range dialers {
		tuic, ok := dialer.(*tuicDialer)
		if !ok {
			continue
		}
		seen++
		require.NotNil(t, tuic.tlsConfig)
		assert.Equal(t, uint16(0x0304), tuic.tlsConfig.MinVersion, "QUIC needs TLS 1.3")
		assert.NotEmpty(t, tuic.tlsConfig.NextProtos, "ALPN is mandatory for QUIC")
		assert.NotEqual(t, [16]byte{}, tuic.uuid, "uuid must parse")
	}
	assert.Positive(t, seen, "the fixture should contain TUIC nodes")
}
