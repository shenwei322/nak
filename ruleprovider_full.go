//go:build full

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/subscription"
)

// maxListBytes bounds one rule list. Community lists run to a few hundred kilobytes; four
// megabytes leaves room without letting a wrong URL stream into memory.
const maxListBytes = 4 << 20

// fetchTimeout is shorter than a profile's because rule lists are optional: a slow host
// should not delay startup by the same margin a subscription can.
const fetchTimeout = 15 * time.Second

// rulePayload is what a fetched list is stored as. Clash's yaml format is a single list.
type rulePayload struct {
	Payload []string `yaml:"payload"`
}

// newRuleProvider builds the resolver the rule engine calls for RULE-SET lines. Each provider
// is read on first use and kept for the process lifetime: rule sets change on the order of
// days, and re-reading them per connection would put file IO in the routing path.
//
// ADR-011 fixes the failure semantics. A provider that cannot be read returns an error, and
// ParseRulesWithProviders turns that into a skipped line with the reason attached. Startup
// does not fail: a missing ad-block list should not stop the kernel, but it must be visible.
func newRuleProvider(ctx context.Context, entries map[string]config.RuleProvider, logger *slog.Logger) proxy.RuleProvider {
	resolved := make(map[string][]proxy.ExpandedRule, len(entries))
	failed := make(map[string]error)
	attempted := make(map[string]bool)

	return func(name string) ([]proxy.ExpandedRule, error) {
		if attempted[name] {
			return resolved[name], failed[name]
		}
		attempted[name] = true

		entry, ok := entries[name]
		if !ok {
			failed[name] = fmt.Errorf("no rule-providers entry named %q", name)
			return nil, failed[name]
		}

		expanded, err := loadRuleProvider(ctx, entry, logger)
		if err != nil {
			failed[name] = err
			return nil, err
		}
		resolved[name] = expanded
		logger.Info("rule provider loaded", "name", name, "behavior", entry.Behavior, "entries", len(expanded))
		return expanded, nil
	}
}

// loadRuleProvider reads one provider, preferring the cache so a network failure after the
// first run does not empty the rule set.
func loadRuleProvider(ctx context.Context, entry config.RuleProvider, logger *slog.Logger) ([]proxy.ExpandedRule, error) {
	behavior := strings.ToLower(strings.TrimSpace(entry.Behavior))
	if behavior == "classical" {
		// ADR-011: a classical payload is a full rule list, which could insert MATCH and
		// silently redirect everything. Refused by name rather than ignored.
		return nil, fmt.Errorf("behavior \"classical\" is not supported: it could rewrite the whole rule table")
	}
	if behavior != "domain" && behavior != "ipcidr" {
		return nil, fmt.Errorf("unknown behavior %q", entry.Behavior)
	}

	data, source, err := readRuleProvider(ctx, entry, logger)
	if err != nil {
		return nil, err
	}
	if len(data) > maxListBytes {
		return nil, fmt.Errorf("%s is %d bytes, above the %d limit", source, len(data), maxListBytes)
	}

	var parsed rulePayload
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	if len(parsed.Payload) == 0 {
		return nil, fmt.Errorf("%s has an empty payload", source)
	}
	if len(parsed.Payload) > maxListEntries {
		return nil, fmt.Errorf("%s has %d entries, above the %d limit", source, len(parsed.Payload), maxListEntries)
	}

	return expandRulePayload(parsed.Payload, behavior)
}

// maxListEntries bounds how many rules one provider may contribute. A list this long is
// almost certainly a behavior mismatch rather than a real rule set.
const maxListEntries = 200000

// readRuleProvider prefers a cached file, then the network. A file provider has no cache
// step: the path is the source.
func readRuleProvider(ctx context.Context, entry config.RuleProvider, logger *slog.Logger) ([]byte, string, error) {
	switch strings.ToLower(strings.TrimSpace(entry.Type)) {
	case "file":
		data, err := os.ReadFile(entry.Path)
		if err != nil {
			return nil, entry.Path, err
		}
		return data, entry.Path, nil

	case "http", "":
		if entry.URL == "" {
			return nil, "", fmt.Errorf("http provider needs a url")
		}
		if entry.Path != "" {
			if cached, err := os.ReadFile(entry.Path); err == nil && len(cached) > 0 {
				return cached, entry.Path, nil
			}
		}
		fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
		defer cancel()
		data, err := subscription.Fetch(fetchCtx, entry.URL)
		if err != nil {
			return nil, entry.URL, err
		}
		if entry.Path != "" {
			if err := os.WriteFile(entry.Path, data, 0o600); err != nil {
				// The list is usable; only the cache write failed.
				logger.Warn("rule provider cache not written", "path", entry.Path, "error", err)
			}
		}
		return data, entry.URL, nil

	default:
		return nil, "", fmt.Errorf("unknown provider type %q", entry.Type)
	}
}

// expandRulePayload maps payload entries to rule kinds. Clash's domain behaviour uses two
// prefixes: "+." means the name and its subdomains, "." means subdomains only. Both become a
// suffix rule, because the engine has no prefix that excludes the apex and adding one for a
// distinction this small would be its own source of bugs.
func expandRulePayload(payload []string, behavior string) ([]proxy.ExpandedRule, error) {
	expanded := make([]proxy.ExpandedRule, 0, len(payload))
	seen := make(map[string]struct{}, len(payload))

	for _, raw := range payload {
		value := strings.TrimSpace(raw)
		if value == "" || strings.HasPrefix(value, "#") {
			continue
		}

		var entry proxy.ExpandedRule
		if behavior == "ipcidr" {
			if strings.Contains(value, ":") {
				entry = proxy.ExpandedRule{Kind: proxy.RuleCIDR6, Value: value}
			} else {
				entry = proxy.ExpandedRule{Kind: proxy.RuleCIDR, Value: value}
			}
		} else {
			switch {
			case strings.HasPrefix(value, "+."):
				entry = proxy.ExpandedRule{Kind: proxy.RuleDomainSuffix, Value: value[2:]}
			case strings.HasPrefix(value, "."):
				entry = proxy.ExpandedRule{Kind: proxy.RuleDomainSuffix, Value: value[1:]}
			default:
				entry = proxy.ExpandedRule{Kind: proxy.RuleDomain, Value: value}
			}
		}

		if entry.Value == "" {
			continue
		}
		// Duplicates are common in merged community lists; collapsing them keeps the compiled
		// list proportional to the distinct rules rather than to the file.
		key := fmt.Sprintf("%d:%s", entry.Kind, entry.Value)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		expanded = append(expanded, entry)
	}

	if len(expanded) == 0 {
		return nil, fmt.Errorf("payload had no usable entries")
	}
	return expanded, nil
}
