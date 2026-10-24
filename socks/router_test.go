package socks

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

type stubRouter struct {
	region string
	direct bool
	calls  []string
}

func (r *stubRouter) Route(destination string) (string, bool) {
	r.calls = append(r.calls, destination)
	return r.region, r.direct
}

// TestRouteForKeepsListenerRegionWithoutRouter pins the lite path: no router means
// the listener's region stands and nothing is dialled directly.
func TestRouteForKeepsListenerRegionWithoutRouter(t *testing.T) {
	server := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	label, direct := server.routeFor("api.example.com:443")
	assert.Equal(t, server.endpoint.Region, label)
	assert.False(t, direct)
}

func TestRouteForHonoursRouterRegion(t *testing.T) {
	server := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	router := &stubRouter{region: "region-JP-7902"}
	server.SetRouter(router)

	label, direct := server.routeFor("api.anthropic.com:443")
	assert.Equal(t, "region-JP-7902", label)
	assert.False(t, direct)
	assert.Equal(t, []string{"api.anthropic.com:443"}, router.calls)
}

func TestRouteForHonoursDirect(t *testing.T) {
	server := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	server.SetRouter(&stubRouter{direct: true})

	label, direct := server.routeFor("example.cn:443")
	assert.True(t, direct)
	// The label still names the listener's region because that is what the
	// connection counter is keyed on; the direct target is recorded separately.
	assert.Equal(t, server.endpoint.Region, label)
}

// TestRouteForFallsBackWhenRouterAbstains covers a rule list whose lines all
// missed: the router returns nothing, and the listener's region must still serve.
func TestRouteForFallsBackWhenRouterAbstains(t *testing.T) {
	server := NewServer(regionEndpointForTest(), nil, testLogger{}, 0)
	server.SetRouter(&stubRouter{})

	label, direct := server.routeFor("unknown.example:443")
	assert.Equal(t, server.endpoint.Region, label)
	assert.False(t, direct)
}
