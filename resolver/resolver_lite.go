//go:build !full

package resolver

import "net"

// Resolver is a no-op in the lite build: resolving names before dialling is a
// network-layer capability outside the ADR-001 scope, and the rule engine that
// needs it is not in this build either.
type Resolver struct{}

func New(_ []string) *Resolver { return &Resolver{} }

// LookupIP returns nothing, which makes every IP-CIDR rule fall through rather than
// match the wrong host.
func (r *Resolver) LookupIP(_ string) []net.IP { return nil }

func (r *Resolver) Len() int { return 0 }
