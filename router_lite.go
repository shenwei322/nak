//go:build !full

package main

import (
	"log/slog"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/socks"
)

// buildRouter returns nil. The lite build keeps the ADR-001 scope, so the rules
// it parsed are reported as not applied instead of being dropped in silence:
// an operator whose profile says DIRECT for one host needs to know why it is not.
func buildRouter(profile *config.Profile, logger *slog.Logger) (socks.Router, error) {
	if len(profile.Rules) > 0 {
		logger.Warn("profile rules are not applied by this build; rebuild with -tags full", "count", len(profile.Rules))
	}
	// A dns section is the rule engine's address source: the resolver only exists to give
	// IP-CIDR rules something to match. Saying so here keeps the promise ADR-010 makes that
	// lite parses these keys and reports them as unused, rather than dropping them in
	// silence while the operator assumes their nameservers are being honoured.
	// Same reasoning as rules and dns: the section is parsed so the operator learns it had no
	// effect, rather than wondering why a RULE-SET line never matched anything.
	if len(profile.RuleProviders) > 0 {
		logger.Warn("profile rule-providers are not fetched by this build; RULE-SET lines need -tags full",
			"providers", len(profile.RuleProviders))
	}
	if profile.DNS.Enable || len(profile.DNS.Nameserver) > 0 {
		logger.Warn("profile dns is not used by this build; it resolves names for IP-CIDR rules, which need -tags full",
			"servers", len(profile.DNS.Nameserver))
	}
	return nil, nil
}
