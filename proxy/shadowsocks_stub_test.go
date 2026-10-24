//go:build !full

package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shenwei322/nak/config"
)

// TestBuildRejectsShadowsocksInLite pins the ADR-010 split: the lite build keeps
// the ADR-001 scope, so a Shadowsocks node must be refused when the profile
// loads rather than fail on the first request.
func TestBuildRejectsShadowsocksInLite(t *testing.T) {
	entry := config.ProxyEntry{
		Name:     "ss",
		Type:     "ss",
		Server:   "127.0.0.1",
		Port:     8388,
		Cipher:   "aes-256-gcm",
		Password: "x",
	}
	_, err := Build(&config.Profile{Proxies: []config.ProxyEntry{entry}}, testLogger{})
	assert.Error(t, err)
}
