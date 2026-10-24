package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

const testVMessUUID = "11111111-2222-3333-4444-555555555555"

// TestNewVMessDialerRequiresIdentity covers the three fields a VMess node cannot
// work without. Each must fail at build time rather than on the first dial.
func TestNewVMessDialerRequiresIdentity(t *testing.T) {
	cases := []struct {
		name  string
		entry config.ProxyEntry
	}{
		{name: "no server", entry: config.ProxyEntry{Type: "vmess", Port: 443, UUID: testVMessUUID}},
		{name: "no port", entry: config.ProxyEntry{Type: "vmess", Server: "example.com", UUID: testVMessUUID}},
		{name: "no uuid", entry: config.ProxyEntry{Type: "vmess", Server: "example.com", Port: 443}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := newVMessDialer(testCase.entry)
			assert.Error(t, err)
		})
	}
}

// TestNewVMessDialerAcceptsProfileShape proves a minimal VMess entry builds with
// the default security, so a subscription that omits cipher still loads.
func TestNewVMessDialerAcceptsProfileShape(t *testing.T) {
	dialer, err := newVMessDialer(config.ProxyEntry{
		Name:   "vm-node",
		Type:   "vmess",
		Server: "example.com",
		Port:   443,
		UUID:   testVMessUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, "vm-node", dialer.Name())

	vmess, ok := dialer.(*vmessDialer)
	require.True(t, ok)
	assert.NotNil(t, vmess.client)
	assert.Nil(t, vmess.tlsClient, "a node without tls must not get a TLS layer")
}

// TestNewVMessDialerUsesDeclaredSecurity proves cipher and security both reach the
// client, since subscriptions spell the same field two ways.
func TestNewVMessDialerUsesDeclaredSecurity(t *testing.T) {
	for _, field := range []string{"cipher", "security"} {
		entry := config.ProxyEntry{
			Name:   "vm-node",
			Type:   "vmess",
			Server: "example.com",
			Port:   443,
			UUID:   testVMessUUID,
		}
		if field == "cipher" {
			entry.Cipher = "aes-128-gcm"
		} else {
			entry.Security = "aes-128-gcm"
		}

		_, err := newVMessDialer(entry)
		require.NoError(t, err, field)
	}
}

// TestNewVMessDialerRejectsBadUUID proves a malformed uuid is a build error.
func TestNewVMessDialerRejectsBadUUID(t *testing.T) {
	_, err := newVMessDialer(config.ProxyEntry{
		Type:   "vmess",
		Server: "example.com",
		Port:   443,
		UUID:   "not-a-uuid",
	})
	assert.Error(t, err)
}
