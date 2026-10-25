//go:build full

package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/resolver"
	"github.com/shenwei322/nak/socks"
)

// buildRouter compiles the profile's rule list. An unparsable line is fatal:
// routing traffic to the wrong country without a symptom is worse than refusing
// to start, and the startup path is the only place the operator is still looking.
func buildRouter(profile *config.Profile, logger *slog.Logger) (socks.Router, error) {
	if len(profile.Rules) == 0 {
		return nil, nil
	}

	// Rule providers are resolved lazily through this closure: ParseRulesWithProviders asks for
	// one only when the rule list references it, so an unused provider costs nothing at startup.
	var provider proxy.RuleProvider
	if len(profile.RuleProviders) > 0 {
		provider = newRuleProvider(context.Background(), profile.RuleProviders, logger)
	}

	rules, err := proxy.ParseRulesWithProviders(profile.Rules, provider)
	if err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	for _, line := range rules.Skipped() {
		logger.Warn("rule skipped", "rule", line,
			"reason", "this build carries no geo database, script host, or reachable rule provider")
	}
	if count := len(profile.Rules) - len(rules.Skipped()); count > 0 {
		logger.Info("rules loaded", "count", count, "skipped", len(rules.Skipped()))
	}

	// Without this, an IP-CIDR rule silently never matches a domain destination,
	// and the operator sees traffic leave through the listener's region while the
	// rule they wrote says otherwise. A dns section that is absent or disabled
	// leaves the resolver off, which keeps the old behaviour explicit.
	if profile.DNS.Enable {
		rules.SetResolver(resolver.New(profile.DNS.Nameserver).LookupIP)
		logger.Info("rule engine will resolve names", "servers", len(profile.DNS.Nameserver))
	}

	return rules, nil
}
