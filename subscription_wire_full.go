//go:build full

package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/subscription"
)

// startSubscriptionRefresh keeps the profile file current. It deliberately does
// not reload the running regions: rebuilding them drops every live connection, so
// the new file takes effect on the next start and the log says as much. A silent
// swap that only half applies would be worse than a clear "restart to load it".
func startSubscriptionRefresh(ctx context.Context, profile *config.Profile, path string, logger *slog.Logger) {
	settings := profile.Subscription
	if settings.URL == "" || settings.Interval <= 0 {
		return
	}

	interval := time.Duration(settings.Interval) * time.Second
	logger.Warn("subscription refresh enabled", "interval_seconds", settings.Interval)

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			written, err := subscription.Apply(ctx, settings.URL, path)
			if err != nil {
				logger.Warn("subscription refresh failed", "error", err)
				continue
			}
			logger.Warn("subscription refreshed; restart to load it", "bytes", written)
		}
	}()
}
