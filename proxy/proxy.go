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
	"sync"
	"sync/atomic"
	"time"

	"github.com/shenwei322/nak/config"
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
		// A process-level fingerprint applies to every node that does not name its
		// own, which is how a subscription sets one value for all of them.
		if strings.TrimSpace(entry.ClientFingerprint) == "" {
			entry.ClientFingerprint = profile.GlobalClientFingerprint
		}
		warnIgnoredOptions(entry, profile.TCPConcurrent, logger)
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

// warnedOptions deduplicates the once-per-process warnings below. A subscription
// usually repeats the same ignored option on every node, and a wall of identical
// lines hides the one that matters.
var warnedOptions sync.Map

// warnIgnoredOptions reports options this kernel parses but does not act on.
// Accepting them silently is worse than not parsing them, because the operator
// then believes the declaration took effect.
func warnIgnoredOptions(entry config.ProxyEntry, tcpConcurrent bool, logger interface {
	Warn(msg string, args ...any)
}) {
	warnOnce := func(key, message string, args ...any) {
		if _, loaded := warnedOptions.LoadOrStore(key, struct{}{}); loaded {
			return
		}
		logger.Warn(message, args...)
	}

	if entry.UDP || strings.TrimSpace(entry.UDPRelayMode) != "" {
		warnOnce("udp", "udp relay is not implemented; the node's udp options have no effect", "node", entry.Name)
	}
	if tcpConcurrent {
		warnOnce("tcp-concurrent", "tcp-concurrent is not implemented")
	}
	if entry.CongestionController != "" {
		warnOnce("congestion-controller",
			"congestion-controller cannot be selected on this QUIC stack; the default sender is used",
			"node", entry.Name, "value", entry.CongestionController)
	}
	// The TLS layer reports what this build cannot express: the default build has
	// no uTLS, so a fingerprint or disable-sni is dropped rather than honoured.
	for _, message := range tlsFallbacks(entry) {
		warnOnce(message, message, "node", entry.Name)
	}
}

func buildOne(entry config.ProxyEntry) (Dialer, error) {
	if err := transportSupported(entry); err != nil {
		return nil, err
	}
	switch strings.ToLower(entry.Type) {
	case "socks5", "socks":
		return newSocks5Dialer(entry)
	case "http":
		return newHTTPDialer(entry)
	case "vmess":
		return newVMessDialer(entry)
	case "vless":
		return newVLESSDialer(entry)
	case "tuic":
		return newTUICDialer(entry)
	case "trojan":
		return newTrojanDialer(entry)
	case "ss", "shadowsocks":
		return newShadowsocksDialer(entry)
	case "ssh":
		return newSSHDialer(entry)
	case "hysteria2", "hy2":
		return newHysteria2Dialer(entry)
	case "anytls":
		return newAnyTLSDialer(entry)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, entry.Type)
	}
}

// Registry maps node names to dialers and keeps per-node failure state so a
// region can skip a node that just refused a connection.
//
// The registry is written at startup and again whenever an operator adds or
// removes a node through the control API, while every forwarded connection reads
// it concurrently. The mutex covers the maps; per-node health uses atomics so the
// hot path stays lock-free.
type Registry struct {
	mu     sync.RWMutex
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

// Add registers dialers under their names, replacing any dialer that already
// holds the same name so an edited node takes effect without a restart.
func (r *Registry) Add(dialers []Dialer) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, dialer := range dialers {
		name := dialer.Name()
		if _, exists := r.byName[name]; !exists {
			r.order = append(r.order, name)
		}
		r.byName[name] = dialer
		if _, exists := r.health[name]; !exists {
			r.health[name] = &nodeHealth{}
		}
	}
}

// Remove unregisters a node and forgets its health state.
func (r *Registry) Remove(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.byName[name]; !exists {
		return false
	}
	delete(r.byName, name)
	delete(r.health, name)
	for index, existing := range r.order {
		if existing == name {
			r.order = append(r.order[:index], r.order[index+1:]...)
			break
		}
	}
	return true
}

// Lookup returns the dialer registered for name.
func (r *Registry) Lookup(name string) (Dialer, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	dialer, ok := r.byName[name]
	return dialer, ok
}

// Names lists registered nodes in insertion order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// Health returns the failure tracker for a node, creating it on first use so a
// node referenced only by a group still records state.
func (r *Registry) Health(name string) *nodeHealth {
	r.mu.Lock()
	defer r.mu.Unlock()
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
