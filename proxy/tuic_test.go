package proxy

import (
	"crypto/tls"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// TUIC had no test file at all until this one. The matrix marked it supported, which was
// true of the code and unverified everywhere else. These cases cover the construction
// path: what a profile must contain, and what the TLS configuration ends up meaning.
//
// They do not perform a handshake. A real TUIC v5 server is needed for that, and the
// matrix says so in its verification column rather than letting a ✓ imply more than it
// should.

const tuicUUID = "b7d4b8a1-5c2e-4f3a-9d61-0e2f8c4a7b93"

func TestTUICRejectsIncompleteProfiles(t *testing.T) {
	cases := map[string]config.ProxyEntry{
		"no server":   {Name: "t", Type: "tuic", Port: 443, UUID: tuicUUID, Password: "p"},
		"no port":     {Name: "t", Type: "tuic", Server: "1.2.3.4", UUID: tuicUUID, Password: "p"},
		"no uuid":     {Name: "t", Type: "tuic", Server: "1.2.3.4", Port: 443, Password: "p"},
		"no password": {Name: "t", Type: "tuic", Server: "1.2.3.4", Port: 443, UUID: tuicUUID},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newTUICDialer(entry)
			require.Error(t, err)
		})
	}
}

// TestTUICDefaultsToHTTP3ALPN covers the assumption baked into the constructor: TUIC v5
// runs over HTTP/3, so an empty alpn has to become h3 rather than an empty list. An empty
// NextProtos would still connect to a server that does not check, and fail confusingly
// against one that does.
func TestTUICDefaultsToHTTP3ALPN(t *testing.T) {
	dialer, err := newTUICDialer(config.ProxyEntry{
		Name:     "tuic-a",
		Type:     "tuic",
		Server:   "203.0.113.9",
		Port:     443,
		UUID:     tuicUUID,
		Password: "secret",
	})
	require.NoError(t, err)

	tuic, ok := dialer.(*tuicDialer)
	require.True(t, ok, "got %T", dialer)

	assert.Equal(t, "tuic-a", tuic.Name())
	assert.Equal(t, []string{"h3"}, tuic.tlsConfig.NextProtos)
	assert.Equal(t, uint16(tls.VersionTLS13), tuic.tlsConfig.MinVersion,
		"QUIC requires TLS 1.3; a lower minimum would fail at handshake time instead of here")
	assert.False(t, tuic.tlsConfig.InsecureSkipVerify)
	assert.Equal(t, "203.0.113.9", tuic.tlsConfig.ServerName)
}

// TestTUICHonoursDeclaredALPN keeps an explicit list from being overwritten, which is how
// a node behind something that terminates h3 differently is expressed.
func TestTUICHonoursDeclaredALPN(t *testing.T) {
	dialer, err := newTUICDialer(config.ProxyEntry{
		Name:     "tuic-b",
		Type:     "tuic",
		Server:   "203.0.113.9",
		Port:     443,
		UUID:     tuicUUID,
		Password: "secret",
		ALPN:     []string{"h3", "custom"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"h3", "custom"}, dialer.(*tuicDialer).tlsConfig.NextProtos)
}

func TestTUICRejectsMalformedUUID(t *testing.T) {
	_, err := newTUICDialer(config.ProxyEntry{
		Name: "tuic-c", Type: "tuic", Server: "203.0.113.9", Port: 443,
		UUID: "not-a-uuid", Password: "secret",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "uuid")
}
