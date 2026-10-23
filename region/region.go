// Package region groups nodes into exit regions and picks a working node for
// each connection.
//
// A region is defined by the profile's own group name ("region-US-7901"), which
// carries both the label and the port the console reads back. Health checks are
// lazy: a region only polls while a listener is actually forwarding, so an idle
// region costs nothing.
package region

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
)

// Endpoint is one region's inbound listener.
type Endpoint struct {
	Region  string
	Port    int
	Address string
	Members []string
}

const (
	regionGroupPrefix = "region-"
	// defaultHealthTarget answers with a redirect or an error but always
	// responds, which proves reachability without needing credentials.
	defaultHealthTarget = "http://www.gstatic.com/generate_204"
	// failureCooldown is how long a node that failed to dial is skipped.
	failureCooldown = 60 * time.Second
)

// Manager owns region state and node selection.
type Manager struct {
	registry *proxy.Registry
	settings config.Settings
	logger   interface {
		Info(msg string, args ...any)
		Warn(msg string, args ...any)
		Debug(msg string, args ...any)
	}

	mu        sync.RWMutex
	regions   map[string]*Region
	endpoints []Endpoint
}

// Region is one exit region with its candidate nodes.
type Region struct {
	Name      string
	Port      int
	Target    string
	Interval  time.Duration
	Tolerance int

	// membersMu guards Members, which an operator can replace while connections
	// are being forwarded through this region.
	membersMu sync.RWMutex
	Members   []string

	// active is the index of the node currently preferred.
	active atomic.Int32
	// inFlight counts live forwarded connections, which drives lazy polling.
	inFlight atomic.Int32
	// lastCheck is the unix time of the last completed health sweep.
	lastCheck atomic.Int64
}

// NewManager returns a manager over the given registry.
func NewManager(registry *proxy.Registry, logger interface {
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Debug(msg string, args ...any)
}, settings config.Settings) *Manager {
	return &Manager{
		registry: registry,
		settings: settings,
		logger:   logger,
		regions:  make(map[string]*Region),
	}
}

// Initialize builds regions from the profile's listeners and starts health
// checking.
func (m *Manager) Initialize(profile *config.Profile) error {
	groups := make(map[string]config.ProxyGroup, len(profile.ProxyGroups))
	for _, group := range profile.ProxyGroups {
		groups[group.Name] = group
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, listener := range profile.Listeners {
		if !strings.EqualFold(listener.Type, "socks") {
			continue
		}
		group, ok := groups[listener.Proxy]
		if !ok {
			// A listener may point straight at a node, which is valid but has no
			// region semantics; skip it rather than inventing a label.
			m.logger.Warn("listener target is not a group", "listener", listener.Name, "target", listener.Proxy)
			continue
		}

		label, namePort, ok := parseRegionGroup(group.Name)
		if !ok {
			label = group.Name
		}

		// The listener's declared port is what the kernel binds; the port in the
		// group name exists so the gateway can map a group back to a listener and
		// must never override the real bind port. A group name carrying no port
		// therefore falls back to the listener, not the other way round.
		port := listener.Port
		if port == 0 {
			port = namePort
		}
		if port == 0 {
			m.logger.Warn("listener declares no port", "listener", listener.Name)
			continue
		}

		members := dialableMembers(group.Proxies, m.registry)
		if len(members) == 0 {
			m.logger.Warn("region has no dialable members", "region", label)
			continue
		}

		target := group.URL
		if target == "" {
			target = defaultHealthTarget
		}
		interval := time.Duration(group.Interval) * time.Second
		if interval <= 0 {
			interval = m.settings.HealthCheckInterval
		}

		listen := listener.Listen
		if listen == "" {
			listen = "0.0.0.0"
		}

		m.regions[label] = &Region{
			Name:      label,
			Port:      port,
			Members:   members,
			Target:    target,
			Interval:  interval,
			Tolerance: group.Tolerance,
		}
		m.endpoints = append(m.endpoints, Endpoint{
			Region:  label,
			Port:    port,
			Address: net.JoinHostPort(listen, strconv.Itoa(port)),
			Members: members,
		})
	}

	if len(m.endpoints) == 0 {
		return fmt.Errorf("profile declares no usable region listener")
	}

	sort.Slice(m.endpoints, func(i, j int) bool { return m.endpoints[i].Port < m.endpoints[j].Port })
	return nil
}

// Endpoints lists the configured listeners in port order.
func (m *Manager) Endpoints() []Endpoint {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]Endpoint(nil), m.endpoints...)
}

// Region returns the region named by label.
func (m *Manager) Region(label string) (*Region, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	region, ok := m.regions[label]
	return region, ok
}

// Regions lists every region sorted by name.
func (m *Manager) Regions() []*Region {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Region, 0, len(m.regions))
	for _, region := range m.regions {
		out = append(out, region)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SelectNode pins a region to one of its members, which is what an operator does
// when they want a specific exit rather than the fastest one.
//
// The selection is advisory in the sense that failover still applies: if the
// pinned node stops working, Acquire moves on to the next member instead of
// dropping the connection. Pinning therefore expresses preference, not a hard
// constraint that would take a region down.
func (m *Manager) SelectNode(label string, node string) error {
	region, ok := m.Region(label)
	if !ok {
		return fmt.Errorf("unknown region %q", label)
	}

	region.membersMu.RLock()
	members := append([]string(nil), region.Members...)
	region.membersMu.RUnlock()

	for index, member := range members {
		if member != node {
			continue
		}
		region.active.Store(int32(index))
		// A manually chosen node must be usable immediately, so clear the cooldown
		// that a previous failure may have set.
		m.registry.ReportSuccess(node)
		return nil
	}
	return fmt.Errorf("node %q is not a member of region %q", node, label)
}

// ActiveNode reports which member a region currently prefers.
func (m *Manager) ActiveNode(label string) (string, bool) {
	region, ok := m.Region(label)
	if !ok {
		return "", false
	}
	region.membersMu.RLock()
	defer region.membersMu.RUnlock()
	index := int(region.active.Load())
	if index < 0 || index >= len(region.Members) {
		return "", false
	}
	return region.Members[index], true
}

// SetRegionMembers replaces a region's candidate list, which lets an operator
// add or drop nodes without editing the profile and restarting.
//
// The replacement is rejected when it would leave the region with nothing
// dialable, because a region with no members is a listener that can only fail.
func (m *Manager) SetRegionMembers(label string, nodes []string) error {
	region, ok := m.Region(label)
	if !ok {
		return fmt.Errorf("unknown region %q", label)
	}

	dialable := dialableMembers(nodes, m.registry)
	if len(dialable) == 0 {
		return fmt.Errorf("region %q would have no dialable members", label)
	}

	region.membersMu.Lock()
	region.Members = dialable
	region.membersMu.Unlock()

	// The previous index may now point at a different node, so reset it and let
	// the next sweep or connection pick again.
	region.active.Store(0)

	m.mu.Lock()
	for index := range m.endpoints {
		if m.endpoints[index].Region == label {
			m.endpoints[index].Members = dialable
			break
		}
	}
	m.mu.Unlock()

	return nil
}

// StartHealthChecks runs a lazy sweep per region until ctx is cancelled.
func (m *Manager) StartHealthChecks(ctx context.Context) {
	for _, region := range m.Regions() {
		go m.checkLoop(ctx, region)
	}
}

func (m *Manager) checkLoop(ctx context.Context, region *Region) {
	ticker := time.NewTicker(region.Interval)
	defer ticker.Stop()

	// The first sweep runs immediately so a freshly started kernel has a working
	// node before the first connection arrives.
	m.sweep(ctx, region)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Lazy: an idle region costs nothing. A region with live traffic is
			// polled so failover stays current.
			if region.inFlight.Load() == 0 && region.lastCheck.Load() != 0 {
				m.logger.Debug("skipping idle region health check", "region", region.Name)
				continue
			}
			m.sweep(ctx, region)
		}
	}
}

// sweep measures every member and points the region at the fastest one.
func (m *Manager) sweep(ctx context.Context, region *Region) {
	type result struct {
		name    string
		latency time.Duration
		ok      bool
	}

	// Snapshot the member list once so a concurrent SetRegionMembers cannot make
	// the results slice and the loop disagree about length.
	region.membersMu.RLock()
	members := append([]string(nil), region.Members...)
	region.membersMu.RUnlock()

	results := make([]result, len(members))
	var waitGroup sync.WaitGroup
	for index, member := range members {
		waitGroup.Go(func() {
			latency, ok := m.measure(ctx, region, member)
			results[index] = result{name: member, latency: latency, ok: ok}
		})
	}
	waitGroup.Wait()

	best := -1
	var bestLatency time.Duration
	for index, item := range results {
		if !item.ok {
			m.registry.ReportFailure(item.name, time.Now().Add(failureCooldown).Unix())
			continue
		}
		m.registry.ReportSuccess(item.name)
		if best == -1 || item.latency < bestLatency {
			best = index
			bestLatency = item.latency
		}
	}

	if best >= 0 {
		region.active.Store(int32(best))
		m.logger.Debug("region health sweep", "region", region.Name, "active", results[best].name, "latency", bestLatency)
	} else {
		m.logger.Warn("region has no reachable node", "region", region.Name)
	}
	region.lastCheck.Store(time.Now().Unix())
}

// measure checks one node end to end and returns its latency.
//
// A bare TCP handshake is not enough: a node whose port is open but whose
// credentials are wrong, or whose traffic is rejected upstream, still completes a
// handshake. Only a real request proves the node can carry data, so the check
// sends a minimal HTTP GET through the node and requires a response.
func (m *Manager) measure(ctx context.Context, region *Region, member string) (time.Duration, bool) {
	dialer, ok := m.registry.Lookup(member)
	if !ok {
		return 0, false
	}

	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	target := region.Target
	address := hostFromURL(target)

	start := time.Now()
	conn, err := dialer.DialContext(checkCtx, address)
	if err != nil {
		return 0, false
	}
	defer conn.Close()

	deadline := time.Now().Add(8 * time.Second)
	if ctxDeadline, hasDeadline := checkCtx.Deadline(); hasDeadline && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	// A HEAD request keeps the response tiny while still proving the whole path.
	// Host is set from the URL because the destination may be reached by name.
	host, _, _ := net.SplitHostPort(address)
	request := fmt.Sprintf("HEAD %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: nak/1.0\r\nConnection: close\r\n\r\n", pathFromURL(target), host)
	if _, err := conn.Write([]byte(request)); err != nil {
		return 0, false
	}

	// Any well-formed HTTP status line counts as success. A 4xx still proves the
	// node carried a request and got a response back, which is what the health
	// check is for; requiring 200 would reject nodes that block the health path.
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		return 0, false
	}
	if !strings.HasPrefix(statusLine, "HTTP/1.") {
		return 0, false
	}

	return time.Since(start), true
}

// pathFromURL returns the request path for a health-check URL.
func pathFromURL(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	index := strings.IndexByte(trimmed, '/')
	if index < 0 {
		return "/"
	}
	path := trimmed[index:]
	// Drop any query or fragment so the request line stays well formed.
	if cut := strings.IndexAny(path, "?#"); cut >= 0 {
		path = path[:cut]
	}
	if path == "" {
		return "/"
	}
	return path
}

// Acquire returns a connected stream through the region, trying nodes in
// preference order and failing over on error.
//
// On success the caller owns the returned connection and must call Release once it
// finishes. On failure the counter is decremented here, because the caller has no
// connection to pair with a Release and a leaked count would keep the region
// looking busy forever.
func (m *Manager) Acquire(ctx context.Context, region *Region, address string) (net.Conn, string, error) {
	region.inFlight.Add(1)

	conn, member, err := m.acquireConn(ctx, region, address)
	if err != nil {
		region.inFlight.Add(-1)
		return nil, "", err
	}
	return conn, member, nil
}

// acquireConn holds the selection loop, so Acquire can guarantee the in-flight
// counter is balanced on every path.
func (m *Manager) acquireConn(ctx context.Context, region *Region, address string) (net.Conn, string, error) {
	region.membersMu.RLock()
	members := append([]string(nil), region.Members...)
	region.membersMu.RUnlock()
	if len(members) == 0 {
		return nil, "", fmt.Errorf("region %q has no members", region.Name)
	}
	active := int(region.active.Load())

	// Each attempt gets its own budget. Without one, a node that accepts a TCP
	// connection but never completes the protocol handshake blocks the caller for
	// as long as the upstream stays silent, and failover never gets a turn.
	attemptBudget := m.settings.DialTimeout
	if attemptBudget <= 0 {
		attemptBudget = proxy.DefaultHandshakeTimeout
	}

	var lastErr error
	// Try the active node first, then the rest in order, so a single bad node
	// cannot take a region down.
	for offset := range len(members) {
		index := (active + offset) % len(members)
		member := members[index]

		health := m.registry.HealthOf(member)
		if health.CoolUntil > time.Now().Unix() {
			continue
		}

		dialer, ok := m.registry.Lookup(member)
		if !ok {
			continue
		}

		// Stop early if the caller gave up while earlier nodes were failing.
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}

		attemptCtx, cancel := context.WithTimeout(ctx, attemptBudget)
		conn, err := dialer.DialContext(attemptCtx, address)
		cancel()
		if err != nil {
			lastErr = err
			m.registry.ReportFailure(member, time.Now().Add(failureCooldown).Unix())
			m.logger.Debug("node dial failed", "region", region.Name, "node", member, "error", err)
			continue
		}

		m.registry.ReportSuccess(member)
		// Promote a node that just worked so the next connection starts there.
		region.active.Store(int32(index))
		return conn, member, nil
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("all nodes in region %s are cooling down", region.Name)
	}
	return nil, "", lastErr
}

// Release records that a forwarded connection finished.
func (m *Manager) Release(region *Region) {
	region.inFlight.Add(-1)
}

// Snapshot is the observable state of one region for the controller.
type Snapshot struct {
	Region   string   `json:"region"`
	Port     int      `json:"port"`
	URL      string   `json:"url"`
	Nodes    int      `json:"nodes"`
	Alive    bool     `json:"alive"`
	Now      string   `json:"now,omitempty"`
	Members  []string `json:"members,omitempty"`
	InFlight int32    `json:"in_flight"`
}

// Snapshots reports every region's current state.
func (m *Manager) Snapshots() []Snapshot {
	out := make([]Snapshot, 0, len(m.endpoints))
	for _, endpoint := range m.endpoints {
		region, ok := m.Region(endpoint.Region)
		if !ok {
			continue
		}

		// Alive means a node was measured as reachable on the last sweep, not
		// merely that an index exists. Reporting a region as alive because it has a
		// member would tell the gateway to route traffic into a dead exit, which is
		// worse than reporting it down.
		region.membersMu.RLock()
		members := append([]string(nil), region.Members...)
		region.membersMu.RUnlock()

		active := int(region.active.Load())
		now := ""
		alive := false
		if active >= 0 && active < len(members) && region.lastCheck.Load() != 0 {
			candidate := members[active]
			// A node cooling down from a failure is not alive regardless of index.
			if m.registry.HealthOf(candidate).CoolUntil <= time.Now().Unix() {
				now = candidate
				alive = true
			}
		}

		out = append(out, Snapshot{
			Region:   region.Name,
			Port:     region.Port,
			URL:      fmt.Sprintf("socks5h://127.0.0.1:%d", region.Port),
			Nodes:    len(members),
			Alive:    alive,
			Now:      now,
			Members:  members,
			InFlight: region.inFlight.Load(),
		})
	}
	return out
}

// parseRegionGroup splits "region-US-7901" into its label and port. A group name
// without a port is still a valid region, so the caller falls back to the
// listener port.
func parseRegionGroup(name string) (string, int, bool) {
	trimmed, isRegion := strings.CutPrefix(name, regionGroupPrefix)
	if !isRegion {
		return "", 0, false
	}
	separator := strings.LastIndex(trimmed, "-")
	if separator <= 0 || separator == len(trimmed)-1 {
		return trimmed, 0, true
	}
	port, err := strconv.Atoi(trimmed[separator+1:])
	if err != nil || port <= 0 || port > 65535 {
		return trimmed, 0, true
	}
	return trimmed[:separator], port, true
}

// dialableMembers keeps only the members this kernel can actually dial.
func dialableMembers(names []string, registry *proxy.Registry) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := registry.Lookup(name); ok {
			out = append(out, name)
		}
	}
	return out
}

// hostFromURL turns a health-check URL into a dialable host:port. The scheme
// decides the default port, because dialing 80 for an https target makes every
// check fail against a perfectly healthy node.
func hostFromURL(raw string) string {
	defaultPort := "80"
	trimmed := raw
	if rest, isTLS := strings.CutPrefix(trimmed, "https://"); isTLS {
		trimmed = rest
		defaultPort = "443"
	} else {
		trimmed = strings.TrimPrefix(trimmed, "http://")
	}

	if index := strings.IndexAny(trimmed, "/?#"); index >= 0 {
		trimmed = trimmed[:index]
	}
	if !strings.Contains(trimmed, ":") {
		trimmed += ":" + defaultPort
	}
	return trimmed
}
