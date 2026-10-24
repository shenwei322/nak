//go:build full

// Package resolver answers hostname lookups for the rule engine. It exists
// because a rule set that contains IP-CIDR entries cannot match a domain target
// without one: the destination a SOCKS client sends is a name, and comparing that
// name against a CIDR never matches anything.
package resolver

import (
	"context"
	"net"
	"sync"
	"time"
)

const (
	// cacheEntries bounds the map. A rule set with a few thousand domains would
	// otherwise grow without limit on a host whose memory budget is stated in
	// megabytes.
	cacheEntries  = 2048
	lookupTimeout = 4 * time.Second
	// maxTTL exists because the DNS socket in front of us may not report one, and
	// an entry that never expires turns a provider's re-IP into a permanent outage.
	maxTTL = 10 * time.Minute
)

type entry struct {
	ips     []net.IP
	expires time.Time
}

// Resolver caches positive answers only. Failures are not cached: a transient
// error that sticks for a TTL would make the rule engine match the wrong target
// for minutes after the network recovered.
type Resolver struct {
	lookup func(ctx context.Context, host string) ([]net.IP, error)

	mu    sync.Mutex
	cache map[string]entry
}

// New builds a resolver that asks the given servers. An empty list uses the host's
// own configuration, which is the right default: a kernel that hard-codes a public
// resolver behaves differently from the machine it runs on.
func New(servers []string) *Resolver {
	// A DoH endpoint is a different transport, not a different address, so it is
	// chosen before the plain-DNS path is built.
	if len(servers) > 0 && isDoH(servers[0]) {
		return &Resolver{
			lookup: dohLookup(servers[0]),
			cache:  make(map[string]entry),
		}
	}

	client := &net.Resolver{PreferGo: true}
	if len(servers) > 0 {
		client = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network string, _ string) (net.Conn, error) {
				dialer := net.Dialer{Timeout: lookupTimeout}
				return dialer.DialContext(ctx, network, net.JoinHostPort(servers[0], "53"))
			},
		}
	}
	return &Resolver{
		lookup: func(ctx context.Context, host string) ([]net.IP, error) {
			return client.LookupIP(ctx, "ip", host)
		},
		cache: make(map[string]entry),
	}
}

// LookupIP returns the cached or freshly resolved addresses. A nil result means the
// lookup failed, and the caller is expected to fall through to its next rule.
func (r *Resolver) LookupIP(host string) []net.IP {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	if found, ok := r.cache[host]; ok {
		if time.Now().Before(found.expires) {
			r.mu.Unlock()
			return found.ips
		}
		delete(r.cache, host)
	}
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()

	ips, err := r.lookup(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil
	}

	r.mu.Lock()
	if len(r.cache) >= cacheEntries {
		// Dropping the whole map on overflow is crude, but it keeps the hot path
		// free of an LRU list and the cost only lands once per fill.
		r.cache = make(map[string]entry, cacheEntries)
	}
	r.cache[host] = entry{ips: ips, expires: time.Now().Add(maxTTL)}
	r.mu.Unlock()

	return ips
}

// Len reports the cache size, for tests and for the panel.
func (r *Resolver) Len() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cache)
}
