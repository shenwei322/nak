//go:build full

package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustRules(t *testing.T, lines ...string) *RuleSet {
	t.Helper()
	set, err := ParseRules(lines)
	require.NoError(t, err)
	return set
}

func TestRuleKindsMatch(t *testing.T) {
	set := mustRules(t,
		"DOMAIN,api.anthropic.com,region-US-7901",
		"DOMAIN-SUFFIX,openai.com,region-US-7901",
		"DOMAIN-KEYWORD,gemini,region-JP-7902",
		"IP-CIDR,198.51.100.0/24,DIRECT",
		"MATCH,region-SG-7903",
	)

	cases := []struct {
		name      string
		host      string
		wantLabel string
		wantDirec bool
	}{
		{"exact domain", "api.anthropic.com:443", "region-US-7901", false},
		{"suffix root", "openai.com:443", "region-US-7901", false},
		{"suffix child", "api.openai.com:443", "region-US-7901", false},
		{"suffix does not span labels", "notopenai.com:443", "region-SG-7903", false},
		{"keyword", "generativelanguage.gemini.example:443", "region-JP-7902", false},
		{"cidr", "198.51.100.7:443", "", true},
		{"fallthrough", "example.net:443", "region-SG-7903", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			label, direct := set.Route(tc.host)
			assert.Equal(t, tc.wantLabel, label)
			assert.Equal(t, tc.wantDirec, direct)
		})
	}
}

func TestRulesFirstMatchWins(t *testing.T) {
	// The order in the file is the semantic, so a broad rule placed first must
	// shadow a narrow one placed after it. Reversing the order here would change
	// the answer, which is exactly the property the test pins.
	set := mustRules(t,
		"DOMAIN-SUFFIX,example.com,region-A-1",
		"DOMAIN,api.example.com,region-B-2",
	)
	label, _ := set.Route("api.example.com:443")
	assert.Equal(t, "region-A-1", label)
}

func TestRuleDomainSuffixIsCaseInsensitive(t *testing.T) {
	set := mustRules(t, "DOMAIN-SUFFIX,API.OpenAI.com,region-US-1")
	label, _ := set.Route("Api.OpenAI.COM:443")
	assert.Equal(t, "region-US-1", label)
}

func TestRulesRejectMalformedLines(t *testing.T) {
	cases := []string{
		"DOMAIN,only-two-fields",
		"IP-CIDR,not-a-cidr,DIRECT",
		"MATCH",
		"NO-SUCH-TYPE,value,target",
	}
	for _, line := range cases {
		_, err := ParseRules([]string{line})
		assert.Error(t, err, "line should be rejected: %s", line)
	}
}

func TestRulesReportUnsupportedTypes(t *testing.T) {
	set := mustRules(t,
		"GEOIP,CN,DIRECT",
		"RULE-SET,https://example.com/set.yaml,region-A-1",
		"DOMAIN,api.example.com,region-B-2",
	)

	skipped := set.Skipped()
	require.Len(t, skipped, 2)
	assert.Contains(t, skipped[0], "GEOIP")
	assert.Contains(t, skipped[1], "RULE-SET")

	// The supported line still works, so skipping does not disable the rule list.
	label, _ := set.Route("api.example.com:443")
	assert.Equal(t, "region-B-2", label)
}

func TestEmptyRuleSetMatchesNothing(t *testing.T) {
	set := mustRules(t)
	label, direct := set.Route("api.example.com:443")
	assert.Equal(t, "", label)
	assert.False(t, direct)

	var missing *RuleSet
	label, direct = missing.Route("api.example.com:443")
	assert.Equal(t, "", label)
	assert.False(t, direct)
}
