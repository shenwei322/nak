//go:build full

package main

import (
	"fmt"
	"log/slog"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/socks"
)

// buildRouter compiles the profile's rule list. An unparsable line is fatal:
// routing traffic to the wrong country without a symptom is worse than refusing
// to start, and the startup path is the only place the operator is still looking.
func buildRouter(profile *config.Profile, logger *slog.Logger) (socks.Router, error) {
	if len(profile.Rules) == 0 {
		return nil, nil
	}

	rules, err := proxy.ParseRules(profile.Rules)
	if err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	for _, line := range rules.Skipped() {
		logger.Warn("rule skipped: this build carries no geo database or script host", "rule", line)
	}
	if count := len(profile.Rules) - len(rules.Skipped()); count > 0 {
		logger.Info("rules loaded", "count", count, "skipped", len(rules.Skipped()))
	}
	return rules, nil
}
