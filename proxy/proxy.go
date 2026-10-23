// Package proxy turns profile entries into dialers.
//
// Every node type reduces to one interface: given a destination, return a
// connected stream. The rest of the kernel never needs to know which protocol
// carried the bytes.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/nak/config"
)

// Dialer opens a stream to a destination address.
type Dialer interface {
	// DialContext connects to address, which is "host:port" and may name a host
	// that only resolves on the remote side.
	DialContext(ctx context.Context, address string) (net.Conn, error)
	// Name identifies the node in logs.
	Name() string
}

// DefaultHandshakeTimeout bounds a protocol handshake when the caller does not
// supply a deadline. It exists because a handshake left unbounded pins a goroutine
// and a socket for as long as the upstream stays silent.
const DefaultHandshakeTimeout = 15 * time.Second

// handshakeDeadline picks the deadline for a handshake: the caller's own deadline
// when it is sooner, otherwise the default. An unbounded handshake is what lets a
// silent upstream hold a connection open indefinitely.
func handshakeDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(DefaultHandshakeTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

// ErrUnsupported reports a node type this kernel cannot dial. It is returned at
// build time so a profile either loads completely or fails with a clear reason.
var ErrUnsupported = errors.New("unsupported proxy type")

// Build converts every proxy entry into a dialer, in profile order. The built-in
// DIRECT destination is always available, so a group that lists it stays usable.
func Build(profile *config.Profile, logger interface {
	Warn(msg string, args ...any)
}) ([]Dialer, error) {
	dialers := make([]Dialer, 0, len(profile.Proxies)+1)
	dialers = append(dialers, &directDialer{})

	added := 0
	for _, entry := range profile.Proxies {
		dialer, err := buildOne(entry)
		if err != nil {
			// A subscription often carries node types this kernel does not
			// implement. Skipping them keeps the rest usable, and the warning
			// makes the omission visible instead of silent.
			if errors.Is(err, ErrUnsupported) {
				logger.Warn("skipping unsupported proxy", "name", entry.Name, "type", entry.Type)
				continue
			}
			return nil, fmt.Errorf("proxy %q: %w", entry.Name, err)
		}
		dialers = append(dialers, dialer)
		added++
	}
	// DIRECT alone means the profile declared nothing this kernel can forward
	// through, so starting would only disguise a broken subscription.
	if added == 0 {
		return nil, fmt.Errorf("no dialable proxies in profile")
	}
	return dialers, nil
}

func buildOne(entry config.ProxyEntry) (Dialer, error) {
	switch strings.ToLower(entry.Type) {
	case "socks5", "socks":
		return newSocks5Dialer(entry)
	case "http":
		return newHTTPDialer(entry)
	case "vless":
		return newVLESSDialer(entry)
	case "tuic":
		return newTUICDialer(entry)
	case "trojan":
		return newTrojanDialer(entry)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, entry.Type)
	}
}

// Registry maps node names to dialers and keeps per-node failure state so a
// region can skip a node that just refused a connection.
type Registry struct {
	byName map[string]Dialer
	order  []string
	health map[string]*nodeHealth
}

type nodeHealth struct {
	failures  atomic.Int32
	coolUntil atomic.Int64
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		byName: make(map[string]Dialer),
		health: make(map[string]*nodeHealth),
	}
}

// Add registers dialers under their names.
func (r *Registry) Add(dialers []Dialer) {
	for _, dialer := range dialers {
		name := dialer.Name()
		if _, exists := r.byName[name]; exists {
			continue
		}
		r.byName[name] = dialer
		r.order = append(r.order, name)
		r.health[name] = &nodeHealth{}
	}
}

// Lookup returns the dialer registered for name.
func (r *Registry) Lookup(name string) (Dialer, bool) {
	dialer, ok := r.byName[name]
	return dialer, ok
}

// Names lists registered nodes in profile order.
func (r *Registry) Names() []string {
	return append([]string(nil), r.order...)
}

// Health returns the failure tracker for a node, creating it on first use so a
// node referenced only by a group still records state.
func (r *Registry) Health(name string) *nodeHealth {
	if health, ok := r.health[name]; ok {
		return health
	}
	health := &nodeHealth{}
	r.health[name] = health
	return health
}

// NodeHealth is the observable failure state of one node.
type NodeHealth struct {
	Failures  int32
	CoolUntil int64
}

// HealthOf reports a node's current failure state.
func (r *Registry) HealthOf(name string) NodeHealth {
	health := r.Health(name)
	return NodeHealth{
		Failures:  health.failures.Load(),
		CoolUntil: health.coolUntil.Load(),
	}
}

// ReportFailure records a failed dial and starts the node's cooldown.
func (r *Registry) ReportFailure(name string, coolDown int64) {
	health := r.Health(name)
	health.failures.Add(1)
	if coolDown > 0 {
		health.coolUntil.Store(coolDown)
	}
}

// ReportSuccess clears a node's failure state.
func (r *Registry) ReportSuccess(name string) {
	health := r.Health(name)
	health.coolUntil.Store(0)
}
