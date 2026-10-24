//go:build !full

package main

import (
	"context"
	"log/slog"

	"github.com/shenwei322/nak/config"
)

// startSubscriptionRefresh does nothing in the lite build. Refreshing a profile is
// an operational capability outside the ADR-001 scope, and a lite deployment that
// names a URL gets one warning rather than an unexplained silence.
func startSubscriptionRefresh(_ context.Context, profile *config.Profile, _ string, logger *slog.Logger) {
	if profile.Subscription.URL != "" {
		logger.Warn("subscription updates are not applied by this build; rebuild with -tags full")
	}
}
