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
	return nil, nil
}
