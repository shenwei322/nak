//go:build full

package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFingerprintIDMapsProfileNames covers the names subscriptions actually use.
// An empty name must stay "no uTLS" rather than silently selecting Chrome.
func TestFingerprintIDMapsProfileNames(t *testing.T) {
	for _, name := range []string{"chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq"} {
		id, ok, err := fingerprintID(name)
		require.NoError(t, err, name)
		assert.True(t, ok, name)
		assert.NotEmpty(t, id.Client, name)
	}

	_, ok, err := fingerprintID("")
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestFingerprintIDRejectsUnknownName proves a typo fails at build time. Falling
// back to the Go stack would turn it into a dial failure that reads like a node
// problem.
func TestFingerprintIDRejectsUnknownName(t *testing.T) {
	_, _, err := fingerprintID("chromium")
	assert.Error(t, err)
}
