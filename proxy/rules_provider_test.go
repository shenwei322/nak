//go:build full

package proxy

import (
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// providerFunc adapts a map to the RuleProvider signature.
func providerFunc(entries map[string][]ExpandedRule, failures map[string]error) RuleProvider {
	return func(name string) ([]ExpandedRule, error) {
		if err, ok := failures[name]; ok {
			return nil, err
		}
		entriesForName, ok := entries[name]
		if !ok {
			return nil, errors.New("no such provider")
		}
		return entriesForName, nil
	}
}

func mustRulesWithProvider(t *testing.T, provider RuleProvider, lines ...string) *RuleSet {
	t.Helper()
	set, err := ParseRulesWithProviders(lines, provider)
	require.NoError(t, err)
	return set
}

// TestRuleSetExpandsInPlace is the ordering guarantee ADR-011 calls out: a RULE-SET written
// before MATCH has to win, which only holds if its entries are inserted where the line sits.
func TestRuleSetExpandsInPlace(t *testing.T) {
	provider := providerFunc(map[string][]ExpandedRule{
		"ads": {
			{Kind: RuleDomainSuffix, Value: "doubleclick.net"},
			{Kind: RuleDomain, Value: "ads.example.org"},
		},
	}, nil)

	set := mustRulesWithProvider(t, provider,
		"RULE-SET,ads,DIRECT",
		"MATCH,region-US-7901",
	)

	label, direct := set.Route("pagead.doubleclick.net:443")
	assert.True(t, direct, "a RULE-SET before MATCH has to be reached first")
	assert.Equal(t, "", label)

	label, direct = set.Route("ads.example.org:443")
	assert.True(t, direct)

	// A host no provider entry names still falls through to MATCH.
	label, direct = set.Route("api.anthropic.com:443")
	assert.False(t, direct)
	assert.Equal(t, "region-US-7901", label)
}

// TestRuleSetAfterMatchIsUnreachable documents the other half of the same ordering rule: a
// RULE-SET written after MATCH cannot be reached, exactly as a DOMAIN line after MATCH cannot
// be. Nothing special-cases it, which is the point — expansion must not reorder the list.
func TestRuleSetAfterMatchIsUnreachable(t *testing.T) {
	provider := providerFunc(map[string][]ExpandedRule{
		"ads": {{Kind: RuleDomainSuffix, Value: "doubleclick.net"}},
	}, nil)

	set := mustRulesWithProvider(t, provider,
		"MATCH,region-US-7901",
		"RULE-SET,ads,DIRECT",
	)

	label, direct := set.Route("pagead.doubleclick.net:443")
	assert.False(t, direct, "MATCH came first, so the rule set is never consulted")
	assert.Equal(t, "region-US-7901", label)
}

// TestRuleSetUsesTheLineTargetNotThePayload keeps the payload from choosing its own exit.
func TestRuleSetUsesTheLineTargetNotThePayload(t *testing.T) {
	provider := providerFunc(map[string][]ExpandedRule{
		"ads": {{Kind: RuleDomainSuffix, Value: "ads.example"}},
	}, nil)

	set := mustRulesWithProvider(t, provider, "RULE-SET,ads,region-JP-7902")

	label, direct := set.Route("cdn.ads.example:443")
	assert.False(t, direct)
	assert.Equal(t, "region-JP-7902", label, "the RULE-SET line names the target")
}

// TestRuleSetNilProviderSkips is the lite path: no fetching code, so the line is reported.
func TestRuleSetNilProviderSkips(t *testing.T) {
	set, err := ParseRules([]string{"RULE-SET,ads,DIRECT", "MATCH,DIRECT"})
	require.NoError(t, err)

	skipped := set.Skipped()
	require.Len(t, skipped, 1)
	assert.Equal(t, "RULE-SET,ads,DIRECT", skipped[0], "the line has to be reported verbatim")

	// The rest of the list still works.
	label, direct := set.Route("example.com:443")
	assert.True(t, direct)
	assert.Equal(t, "", label)
}

// TestRuleSetProviderFailureIsReported covers the third failure tier from ADR-011: an
// unreachable provider skips the line with the reason attached, not silently.
func TestRuleSetProviderFailureIsReported(t *testing.T) {
	provider := providerFunc(nil, map[string]error{
		"ads": errors.New("fetch failed"),
	})

	set := mustRulesWithProvider(t, provider, "RULE-SET,ads,DIRECT", "MATCH,region-US-7901")

	skipped := set.Skipped()
	require.Len(t, skipped, 1)
	assert.Contains(t, skipped[0], "RULE-SET,ads,DIRECT")
	assert.Contains(t, skipped[0], "fetch failed", "the reason has to reach the operator")

	label, _ := set.Route("pagead.doubleclick.net:443")
	assert.Equal(t, "region-US-7901", label, "a failed provider must not become a catch-all")
}

// TestRuleSetExpandsCIDR checks the ipcidr behaviour flips needsIP, so a domain destination
// still gets resolved for the expanded rules.
func TestRuleSetExpandsCIDR(t *testing.T) {
	provider := providerFunc(map[string][]ExpandedRule{
		"blocked": {
			{Kind: RuleCIDR, Value: "203.0.113.0/24"},
			{Kind: RuleCIDR6, Value: "2001:db8::/32"},
		},
	}, nil)

	set := mustRulesWithProvider(t, provider, "RULE-SET,blocked,DIRECT", "MATCH,region-US-7901")

	_, direct := set.Route("203.0.113.9:443")
	assert.True(t, direct)

	_, direct = set.Route("[2001:db8::1]:443")
	assert.True(t, direct)

	// A domain destination consults the resolver only because an IP rule was compiled.
	resolved := false
	set.SetResolver(func(host string) []net.IP {
		resolved = true
		return []net.IP{net.ParseIP("203.0.113.9")}
	})
	_, direct = set.Route("blocked.example:443")
	assert.True(t, direct, "the expanded CIDR has to match the resolved address")
	assert.True(t, resolved)
}

// TestRuleSetRejectsMatchFromProvider keeps a fetched payload from inserting a catch-all.
func TestRuleSetRejectsMatchFromProvider(t *testing.T) {
	// RuleKind's zero value is RuleDomain, so an unset kind is not the risk. The risk is a
	// payload that tries to name a match-all, which the exported enum has no constant for;
	// compileExpanded rejects anything outside the five.
	_, err := compileExpanded(ExpandedRule{Kind: RuleKind(-1), Value: "x"}, "DIRECT")
	assert.Error(t, err)
}

// TestRuleSetRejectsBadCIDRFromProvider fails loudly rather than dropping the entry.
func TestRuleSetRejectsBadCIDRFromProvider(t *testing.T) {
	provider := providerFunc(map[string][]ExpandedRule{
		"bad": {{Kind: RuleCIDR, Value: "not-a-cidr"}},
	}, nil)

	_, err := ParseRulesWithProviders([]string{"RULE-SET,bad,DIRECT"}, provider)
	assert.Error(t, err, "a malformed CIDR in a provider has to be an error, not a silent skip")
}

// TestRuleSetRequiresProviderNameAndTarget covers the argument check.
func TestRuleSetRequiresProviderNameAndTarget(t *testing.T) {
	provider := providerFunc(map[string][]ExpandedRule{}, nil)

	for _, line := range []string{"RULE-SET", "RULE-SET,ads", "RULE-SET,,DIRECT"} {
		_, err := ParseRulesWithProviders([]string{line}, provider)
		assert.Error(t, err, "line %q has to be rejected", line)
	}
}
