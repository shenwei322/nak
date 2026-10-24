//go:build full

package proxy

import (
	"fmt"
	"net"
	"strings"
)

// DirectTarget is the rule target meaning "dial from this host". Profiles spell
// it DIRECT, and hand-written profiles are the input, so the comparison is
// case-insensitive but the constant keeps the canonical spelling.
const DirectTarget = "DIRECT"

type ruleKind int

const (
	ruleDomain ruleKind = iota
	ruleDomainSuffix
	ruleDomainKeyword
	ruleCIDR
	ruleMatch
)

type ruleEntry struct {
	kind   ruleKind
	value  string
	target string
	ipNet  *net.IPNet
}

// RuleSet evaluates lines in file order and stops at the first match. That order
// is the whole semantic of a Clash rule list: a final MATCH line only works
// because everything before it is tried first.
type RuleSet struct {
	entries []ruleEntry
	// skipped holds lines whose type needs a database or a script host this
	// kernel does not carry. Keeping them lets the caller report the omission
	// once at load time instead of silently applying a shorter rule list than the
	// profile asked for.
	skipped []string
	// resolve is nil unless a caller supplied one. It is only consulted when the
	// set contains an IP rule and the destination is a name, because that is the
	// only case where resolving can change the outcome.
	resolve func(host string) []net.IP
	// needsIP records whether any IP rule was compiled, so a rule set made only of
	// DOMAIN lines never pays for a lookup.
	needsIP bool
}

// ParseRules compiles Clash rule lines. An unparsable line is an error rather
// than a skip: a rule that does not mean what the operator wrote would route
// traffic to the wrong country without any symptom.
func ParseRules(lines []string) (*RuleSet, error) {
	set := &RuleSet{}
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.Split(line, ",")
		for j := range fields {
			fields[j] = strings.TrimSpace(fields[j])
		}

		switch kind := strings.ToUpper(fields[0]); kind {
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
			if len(fields) < 3 || fields[1] == "" || fields[2] == "" {
				return nil, fmt.Errorf("rule %d: %q needs a value and a target", i+1, line)
			}
			ruleKindValue := ruleDomain
			switch kind {
			case "DOMAIN-SUFFIX":
				ruleKindValue = ruleDomainSuffix
			case "DOMAIN-KEYWORD":
				ruleKindValue = ruleDomainKeyword
			}
			set.entries = append(set.entries, ruleEntry{
				kind:   ruleKindValue,
				value:  strings.ToLower(fields[1]),
				target: fields[2],
			})

		case "IP-CIDR", "IP-CIDR6":
			if len(fields) < 3 {
				return nil, fmt.Errorf("rule %d: %q needs a CIDR and a target", i+1, line)
			}
			_, ipNet, err := net.ParseCIDR(fields[1])
			if err != nil {
				return nil, fmt.Errorf("rule %d: %w", i+1, err)
			}
			set.needsIP = true
			set.entries = append(set.entries, ruleEntry{kind: ruleCIDR, ipNet: ipNet, target: fields[2]})

		case "MATCH", "FINAL":
			if len(fields) < 2 || fields[1] == "" {
				return nil, fmt.Errorf("rule %d: %q needs a target", i+1, line)
			}
			set.entries = append(set.entries, ruleEntry{kind: ruleMatch, target: fields[1]})

		case "GEOIP", "GEOSITE", "RULE-SET", "SCRIPT":
			set.skipped = append(set.skipped, line)

		default:
			return nil, fmt.Errorf("rule %d: unknown rule type %q", i+1, fields[0])
		}
	}
	return set, nil
}

// Skipped reports the rule lines this build parsed but cannot apply.
func (r *RuleSet) Skipped() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.skipped...)
}

// Route names the target for a destination. An empty label with direct false
// means no rule matched and the listener's own region should be used; direct true
// means this host should dial the destination itself.
//
// The signature is what socks.Router expects, so the rule set plugs in without
// the relay knowing rules exist.
func (r *RuleSet) Route(destination string) (string, bool) {
	if r == nil {
		return "", false
	}

	host := destination
	if h, _, err := net.SplitHostPort(destination); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	host = strings.Trim(host, "[]")

	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		ips = []net.IP{parsed}
	} else if r.needsIP && r.resolve != nil {
		// A domain against an IP-CIDR rule cannot match without an address, so the
		// lookup happens here rather than being deferred to the dial, where the rule
		// would already have been skipped.
		ips = r.resolve(host)
	}

	for _, entry := range r.entries {
		if !entry.matches(host, ips) {
			continue
		}
		if strings.EqualFold(entry.target, DirectTarget) {
			return "", true
		}
		return entry.target, false
	}
	return "", false
}

// SetResolver lets the rule engine turn a name into addresses. Passing nil disables
// lookups, which is what the lite build does and what a profile without a dns
// section gets.
func (r *RuleSet) SetResolver(resolve func(host string) []net.IP) {
	if r != nil {
		r.resolve = resolve
	}
}

func (e ruleEntry) matches(host string, ips []net.IP) bool {
	switch e.kind {
	case ruleDomain:
		return host == e.value
	case ruleDomainSuffix:
		// "example.com" covers "api.example.com" but not "notexample.com", which
		// is why the dot is part of the comparison.
		return host == e.value || strings.HasSuffix(host, "."+e.value)
	case ruleDomainKeyword:
		return strings.Contains(host, e.value)
	case ruleCIDR:
		for _, ip := range ips {
			if e.ipNet.Contains(ip) {
				return true
			}
		}
		return false
	case ruleMatch:
		return true
	}
	return false
}
