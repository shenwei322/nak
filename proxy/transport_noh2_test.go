//go:build !full

package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shenwei322/nak/config"
)

// TestBuildRejectsTransportsTheBuildLacks pins the failure to load time. A node
// whose transport this build cannot open must be reported when the profile is
// built, not on the first connection, or a region would look healthy and fail on
// every request.
func TestBuildRejectsTransportsTheBuildLacks(t *testing.T) {
	for _, network := range []string{"h2", "grpc"} {
		entry := config.ProxyEntry{
			Name:     "n-" + network,
			Type:     "vless",
			Server:   "127.0.0.1",
			Port:     443,
			UUID:     "00000000-0000-0000-0000-000000000000",
			Network:  network,
			GrpcOpts: &config.GrpcOptions{ServiceName: "svc"},
		}
		_, err := Build(&config.Profile{Proxies: []config.ProxyEntry{entry}}, testLogger{})
		assert.Error(t, err, "%s must be rejected by this build", network)
	}
}

// TestBuildAcceptsTransportsTheBuildHas keeps the guard from over-reaching: the
// transports this build does ship must still load.
func TestBuildAcceptsTransportsTheBuildHas(t *testing.T) {
	for _, network := range []string{"tcp", "ws", "httpupgrade"} {
		entry := config.ProxyEntry{
			Name:    "n-" + network,
			Type:    "vless",
			Server:  "127.0.0.1",
			Port:    443,
			UUID:    "00000000-0000-0000-0000-000000000000",
			Network: network,
		}
		_, err := Build(&config.Profile{Proxies: []config.ProxyEntry{entry}}, testLogger{})
		assert.NoError(t, err, "%s must load in this build", network)
	}
}
