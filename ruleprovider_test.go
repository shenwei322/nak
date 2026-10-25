//go:build full

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// writeList drops a yaml rule list on disk and returns its path.
func writeList(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// TestRuleProviderExpandsDomainPayload covers the prefix mapping, which is the part a reader
// of Clash's documentation would most easily get wrong.
func TestRuleProviderExpandsDomainPayload(t *testing.T) {
	path := writeList(t, `payload:
  - '+.google.com'
  - '.doubleclick.net'
  - 'exact.example.org'
  - '# a comment'
  - ''
`)
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"ads": {Type: "file", Behavior: "domain", Path: path},
	}, discardLogger())

	expanded, err := provider("ads")
	require.NoError(t, err)

	want := []proxy.ExpandedRule{
		{Kind: proxy.RuleDomainSuffix, Value: "google.com"},
		{Kind: proxy.RuleDomainSuffix, Value: "doubleclick.net"},
		{Kind: proxy.RuleDomain, Value: "exact.example.org"},
	}
	assert.Equal(t, want, expanded, "comments and blank lines have to drop out")
}

// TestRuleProviderExpandsIPCIDRPayload checks the v4/v6 split by shape.
func TestRuleProviderExpandsIPCIDRPayload(t *testing.T) {
	path := writeList(t, `payload:
  - '203.0.113.0/24'
  - '2001:db8::/32'
`)
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"blocked": {Type: "file", Behavior: "ipcidr", Path: path},
	}, discardLogger())

	expanded, err := provider("blocked")
	require.NoError(t, err)
	require.Len(t, expanded, 2)
	assert.Equal(t, proxy.RuleCIDR, expanded[0].Kind)
	assert.Equal(t, proxy.RuleCIDR6, expanded[1].Kind)
}

// TestRuleProviderRefusesClassical is the security boundary ADR-011 draws: a classical
// payload could insert MATCH and redirect everything.
func TestRuleProviderRefusesClassical(t *testing.T) {
	path := writeList(t, `payload:
  - 'MATCH,DIRECT'
`)
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"evil": {Type: "file", Behavior: "classical", Path: path},
	}, discardLogger())

	_, err := provider("evil")
	require.Error(t, err)
	// Asserting only that the message mentions "classical" would also pass for the
	// unknown-behavior branch, which is a different code path and a different decision.
	assert.Contains(t, err.Error(), "not supported")
}

// TestRuleProviderRejectsUnknownBehavior keeps a typo from silently becoming a domain list.
func TestRuleProviderRejectsUnknownBehavior(t *testing.T) {
	path := writeList(t, "payload:\n  - 'x.example'\n")
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"typo": {Type: "file", Behavior: "domains", Path: path},
	}, discardLogger())

	_, err := provider("typo")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "domains")
}

// TestRuleProviderRejectsEmptyPayload covers the case only the length guard can catch. The
// all-comments variant below is caught later, by expandRulePayload, so testing only that one
// would leave the guard unverified.
func TestRuleProviderRejectsEmptyPayload(t *testing.T) {
	path := writeList(t, "payload: []\n")
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"empty": {Type: "file", Behavior: "domain", Path: path},
	}, discardLogger())

	_, err := provider("empty")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty payload")
}

// TestRuleProviderRejectsPayloadWithNoUsableEntries covers the second guard: a file with
// entries that all drop out leaves nothing to match on.
func TestRuleProviderRejectsPayloadWithNoUsableEntries(t *testing.T) {
	path := writeList(t, "payload:\n  - '# nothing'\n  - ''\n")
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"blank": {Type: "file", Behavior: "domain", Path: path},
	}, discardLogger())

	_, err := provider("blank")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no usable entries")
}

// TestRuleProviderDeduplicates keeps a merged community list from compiling duplicates.
func TestRuleProviderDeduplicates(t *testing.T) {
	path := writeList(t, `payload:
  - 'example.com'
  - 'example.com'
  - '+.example.com'
  - 'example.com'
`)
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"dupes": {Type: "file", Behavior: "domain", Path: path},
	}, discardLogger())

	expanded, err := provider("dupes")
	require.NoError(t, err)
	assert.Len(t, expanded, 2, "one DOMAIN and one DOMAIN-SUFFIX survive")
}

// TestRuleProviderUnknownNameIsReported covers the third failure tier.
func TestRuleProviderUnknownNameIsReported(t *testing.T) {
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{}, discardLogger())

	_, err := provider("missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
}

// TestRuleProviderReadsOnlyOnce checks the memoisation: a second call must not hit the disk
// again, which is why a provider deleted after first use still resolves.
func TestRuleProviderReadsOnlyOnce(t *testing.T) {
	path := writeList(t, "payload:\n  - 'once.example'\n")
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"once": {Type: "file", Behavior: "domain", Path: path},
	}, discardLogger())

	first, err := provider("once")
	require.NoError(t, err)
	require.Len(t, first, 1)

	require.NoError(t, os.Remove(path))

	second, err := provider("once")
	require.NoError(t, err, "the result is cached, so the missing file does not matter")
	assert.Equal(t, first, second)
}

// TestRuleProviderDrivesRealRouting is the end-to-end check: a yaml file on disk, compiled
// through the rule engine, deciding where a host goes.
func TestRuleProviderDrivesRealRouting(t *testing.T) {
	path := writeList(t, `payload:
  - '+.doubleclick.net'
  - 'ads.example.org'
`)
	provider := newRuleProvider(context.Background(), map[string]config.RuleProvider{
		"ads": {Type: "file", Behavior: "domain", Path: path},
	}, discardLogger())

	set, err := proxy.ParseRulesWithProviders([]string{
		"RULE-SET,ads,DIRECT",
		"MATCH,region-US-7901",
	}, provider)
	require.NoError(t, err)
	assert.Empty(t, set.Skipped(), "a resolvable provider leaves nothing skipped")

	_, direct := set.Route("pagead.doubleclick.net:443")
	assert.True(t, direct)

	_, direct = set.Route("ads.example.org:443")
	assert.True(t, direct)

	label, direct := set.Route("api.anthropic.com:443")
	assert.False(t, direct)
	assert.Equal(t, "region-US-7901", label)
}
