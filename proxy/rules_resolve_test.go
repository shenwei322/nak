//go:build full

package proxy

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIPRuleMatchesResolvedDomain is the reason the resolver exists: a SOCKS client
// sends a name, and comparing a name against a CIDR matches nothing. Before the
// lookup, this rule silently did nothing for every domain destination.
func TestIPRuleMatchesResolvedDomain(t *testing.T) {
	set, err := ParseRules([]string{"IP-CIDR,203.0.113.0/24,region-JP-7902"})
	require.NoError(t, err)

	target, direct := set.Route("api.example.com:443")
	assert.Empty(t, target, "without a resolver there is nothing to compare against")
	assert.False(t, direct)

	set.SetResolver(func(host string) []net.IP {
		assert.Equal(t, "api.example.com", host)
		return []net.IP{net.ParseIP("203.0.113.9")}
	})

	target, _ = set.Route("api.example.com:443")
	assert.Equal(t, "region-JP-7902", target)
}

// TestResolverIsNotConsultedWithoutIPRules guards the cost: a DOMAIN-only rule set
// must not turn every connection into a DNS lookup.
func TestResolverIsNotConsultedWithoutIPRules(t *testing.T) {
	set, err := ParseRules([]string{"DOMAIN-SUFFIX,example.com,DIRECT"})
	require.NoError(t, err)

	called := false
	set.SetResolver(func(string) []net.IP {
		called = true
		return nil
	})

	_, direct := set.Route("api.example.com:443")
	assert.True(t, direct)
	assert.False(t, called, "a rule set without IP rules must not pay for a lookup")
}

// TestNumericDestinationSkipsResolver keeps the common case free: a client that
// already sent an address needs no lookup to match an IP rule.
func TestNumericDestinationSkipsResolver(t *testing.T) {
	set, err := ParseRules([]string{"IP-CIDR,203.0.113.0/24,region-JP-7902"})
	require.NoError(t, err)

	called := false
	set.SetResolver(func(string) []net.IP {
		called = true
		return nil
	})

	target, _ := set.Route("203.0.113.9:443")
	assert.Equal(t, "region-JP-7902", target)
	assert.False(t, called)
}

// TestFailedLookupFallsThrough records the failure semantics: a lookup that returns
// nothing must leave the destination on its default path rather than matching an
// unrelated rule.
func TestFailedLookupFallsThrough(t *testing.T) {
	set, err := ParseRules([]string{
		"IP-CIDR,203.0.113.0/24,region-JP-7902",
		"MATCH,region-US-7901",
	})
	require.NoError(t, err)
	set.SetResolver(func(string) []net.IP { return nil })

	target, _ := set.Route("api.example.com:443")
	assert.Equal(t, "region-US-7901", target)
}
