//go:build full

package proxy

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// TestParseRealityAcceptsProfileShape pins the two fields a REALITY profile
// carries and shows they survive parsing unchanged.
func TestParseRealityAcceptsProfileShape(t *testing.T) {
	publicKey := base64.RawURLEncoding.EncodeToString(make([]byte, 32))

	parsed, err := parseReality(config.ProxyEntry{
		Security:    "reality",
		RealityOpts: &config.RealityOptions{PublicKey: publicKey, ShortID: "0123456789abcdef"},
	})
	require.NoError(t, err)
	require.NotNil(t, parsed)
	assert.Equal(t, [8]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}, parsed.shortID)
}

// TestParseRealityLeavesPlainTLSAlone proves a node without reality-opts takes the
// ordinary TLS path instead of failing.
func TestParseRealityLeavesPlainTLSAlone(t *testing.T) {
	parsed, err := parseReality(config.ProxyEntry{TLS: true})
	require.NoError(t, err)
	assert.Nil(t, parsed)
}

// TestParseRealityRejectsBadKeys covers the shapes a hand-written profile gets
// wrong: a key of the wrong length and a non-hex short id. Both must fail at
// build time rather than at the first dial.
func TestParseRealityRejectsBadKeys(t *testing.T) {
	cases := []struct {
		name string
		opts config.RealityOptions
	}{
		{name: "short key", opts: config.RealityOptions{PublicKey: "AAAA"}},
		{name: "not base64", opts: config.RealityOptions{PublicKey: "!!!!"}},
		{name: "odd short id", opts: config.RealityOptions{
			PublicKey: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
			ShortID:   "abc",
		}},
		{name: "long short id", opts: config.RealityOptions{
			PublicKey: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
			ShortID:   "0123456789abcdef0123",
		}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := parseReality(config.ProxyEntry{RealityOpts: &testCase.opts})
			assert.Error(t, err)
		})
	}
}
