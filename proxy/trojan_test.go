package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// TestTrojanDialerUsesSNIAsServerName covers the defect this build fixed: the
// dialer only read `servername`, so a profile that spelled the override `sni:`
// (the common spelling in real subscriptions) verified against the dial address
// and failed every CDN-fronted node.
func TestTrojanDialerUsesSNIAsServerName(t *testing.T) {
	dialer, err := newTrojanDialer(config.ProxyEntry{
		Name:     "tj",
		Type:     "trojan",
		Server:   "203.0.113.7",
		Port:     443,
		Password: "secret",
		SNI:      "cdn.example.com",
	})
	require.NoError(t, err)

	trojan, ok := dialer.(*trojanDialer)
	require.True(t, ok)
	require.NotNil(t, trojan.tlsClient)
	assert.Equal(t, "cdn.example.com", trojan.tlsClient.serverName())
}

// TestTrojanDialerPrefersServernameOverSNI pins the resolution order that the
// rest of the kernel uses, so trojan cannot drift from vless and vmess.
func TestTrojanDialerPrefersServernameOverSNI(t *testing.T) {
	dialer, err := newTrojanDialer(config.ProxyEntry{
		Name:       "tj",
		Type:       "trojan",
		Server:     "203.0.113.7",
		Port:       443,
		Password:   "secret",
		ServerName: "first.example.com",
		SNI:        "second.example.com",
	})
	require.NoError(t, err)

	trojan := dialer.(*trojanDialer)
	assert.Equal(t, "first.example.com", trojan.tlsClient.serverName())
}

// TestTrojanDialerForcesTLS proves a profile that omits `tls: true` still gets a
// TLS layer, because the protocol has no plaintext mode.
func TestTrojanDialerForcesTLS(t *testing.T) {
	dialer, err := newTrojanDialer(config.ProxyEntry{
		Name:     "tj",
		Type:     "trojan",
		Server:   "203.0.113.7",
		Port:     443,
		Password: "secret",
	})
	require.NoError(t, err)

	trojan := dialer.(*trojanDialer)
	require.NotNil(t, trojan.tlsClient)
	assert.True(t, trojan.entry.TLS)
}

// TestTrojanDialerRequiresPassword proves a missing credential fails at build
// time rather than producing an unauthorised connection later.
func TestTrojanDialerRequiresPassword(t *testing.T) {
	_, err := newTrojanDialer(config.ProxyEntry{
		Type:   "trojan",
		Server: "203.0.113.7",
		Port:   443,
	})
	assert.Error(t, err)
}
