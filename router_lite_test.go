//go:build !full

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shenwei322/nak/config"
)

// The lite build parses keys it does not act on. ADR-010 promises it reports them rather
// than dropping them in silence, because an operator who wrote a nameserver or a rule has
// no other way to find out it was ignored. These tests pin that promise: without them the
// warnings can disappear in a refactor and nothing notices until someone wonders why their
// rules never fire.

func captureLog(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var buffer bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return logger, &buffer
}

func TestBuildRouterWarnsAboutRules(t *testing.T) {
	logger, output := captureLog(t)

	profile := &config.Profile{
		Rules: []string{"DOMAIN,api.example.com,JP"},
	}
	router, err := buildRouter(profile, logger)

	assert.NoError(t, err)
	assert.Nil(t, router, "the lite build has no rule engine to return")
	assert.Contains(t, output.String(), "rules are not applied by this build")
	assert.Contains(t, output.String(), "count=1", "the operator needs to know how many were ignored")
}

// A dns section is the rule engine's address source, so lite ignoring it has to be said
// out loud. The warning names the build flag, because "your nameservers are ignored" is
// only useful if it also says what to do about it.
func TestBuildRouterWarnsAboutDNS(t *testing.T) {
	logger, output := captureLog(t)

	profile := &config.Profile{
		DNS: config.DNS{
			Enable:     true,
			Nameserver: []string{"https://1.1.1.1/dns-query", "8.8.8.8"},
		},
	}
	_, err := buildRouter(profile, logger)

	assert.NoError(t, err)
	logged := output.String()
	assert.Contains(t, logged, "dns is not used by this build")
	assert.Contains(t, logged, "-tags full", "the warning has to name the build that carries it")
	assert.Contains(t, logged, "servers=2", "the operator needs to know how many were ignored")
}

// Nameservers without enable still describe intent, and a profile that sets them and gets
// no warning is exactly the silence this is meant to prevent.
func TestBuildRouterWarnsAboutNameserversWithoutEnable(t *testing.T) {
	logger, output := captureLog(t)

	profile := &config.Profile{
		DNS: config.DNS{Nameserver: []string{"1.1.1.1"}},
	}
	_, err := buildRouter(profile, logger)

	assert.NoError(t, err)
	assert.Contains(t, output.String(), "dns is not used by this build")
}

// A rule-providers section is the third key lite parses and does not act on. Without this
// warning an operator who wrote RULE-SET lines would see them never match and have nothing
// pointing at the build flag.
func TestBuildRouterWarnsAboutRuleProviders(t *testing.T) {
	logger, output := captureLog(t)

	profile := &config.Profile{
		RuleProviders: map[string]config.RuleProvider{
			"ads":    {Type: "http", Behavior: "domain", URL: "https://example.com/ads.yaml"},
			"stream": {Type: "http", Behavior: "domain", URL: "https://example.com/stream.yaml"},
		},
	}
	_, err := buildRouter(profile, logger)

	assert.NoError(t, err)
	logged := output.String()
	assert.Contains(t, logged, "rule-providers are not fetched by this build")
	assert.Contains(t, logged, "-tags full", "the warning has to name the build that carries it")
	assert.Contains(t, logged, "providers=2", "the operator needs to know how many were ignored")
}

// A profile with none of them must stay quiet, or the warnings become noise every lite
// deployment learns to ignore.
func TestBuildRouterIsSilentWithoutRulesOrDNS(t *testing.T) {
	logger, output := captureLog(t)

	_, err := buildRouter(&config.Profile{}, logger)

	assert.NoError(t, err)
	assert.NotContains(t, output.String(), "not applied by this build")
	assert.NotContains(t, output.String(), "dns is not used")
	assert.NotContains(t, output.String(), "rule-providers are not fetched")
}

func TestStartSubscriptionRefreshWarnsWhenURLIsSet(t *testing.T) {
	logger, output := captureLog(t)

	profile := &config.Profile{
		Subscription: config.Subscription{URL: "https://example.com/sub.yaml", Interval: 3600},
	}
	startSubscriptionRefresh(t.Context(), profile, "", logger)

	assert.Contains(t, output.String(), "subscription updates are not applied by this build")
}

func TestStartSubscriptionRefreshIsSilentWithoutURL(t *testing.T) {
	logger, output := captureLog(t)

	startSubscriptionRefresh(t.Context(), &config.Profile{}, "", logger)

	assert.False(t, strings.Contains(output.String(), "subscription updates"),
		"a profile with no subscription URL must not be told about subscription updates")
}
