// Package control exposes the HTTP API the gateway and the console use.
//
// The read endpoints report what the kernel is doing. The write endpoints let an
// operator add a node, drop a node, pin a region to a node, or rewrite a region's
// members. Writes require the shared secret when one is configured, because a
// listener that any local process can reconfigure is a foothold rather than a
// feature.
package control

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shenwei322/nak/admin"
	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/region"
)

// regionGroupPrefix marks a proxy group as one of this kernel's region exits,
// matching the contract the gateway reads.
const regionGroupPrefix = "region-"

// Server serves the controller API.
type Server struct {
	manager  *region.Manager
	registry *proxy.Registry
	admin    *admin.Manager
	settings config.Settings
	logger   interface {
		Debug(msg string, args ...any)
		Warn(msg string, args ...any)
	}
	startedAt time.Time
	http      *http.Server
	// listeners is optional. A controller built without it still serves every
	// endpoint; only the per-listener quota view is absent.
	listenerStats func() []ListenerStats
}

// NewServer returns a controller bound to the given manager. The caller owns
// the listener so a bind failure is reported before the kernel announces itself
// as ready.
//
// adminManager may be nil, which keeps the API read-only for a deployment that
// does not want remote reconfiguration.
func NewServer(manager *region.Manager, registry *proxy.Registry, adminManager *admin.Manager, logger interface {
	Debug(msg string, args ...any)
	Warn(msg string, args ...any)
}, settings config.Settings) (*Server, error) {
	// A writable API without a secret is only safe where nothing else can reach
	// it. Binding it to a routable address would hand reconfiguration to anyone
	// who can open a socket, so refuse the combination instead of trusting the
	// operator to notice.
	if adminManager != nil && settings.Secret == "" && !isLoopbackBind(settings.ExternalController) {
		return nil, fmt.Errorf("controller bound to %q needs a secret before writes are enabled", settings.ExternalController)
	}

	server := &Server{
		manager:   manager,
		registry:  registry,
		admin:     adminManager,
		settings:  settings,
		logger:    logger,
		startedAt: time.Now(),
	}

	mux := http.NewServeMux()
	// The gateway reads /proxies and looks for region-* groups, which is the same
	// contract a full kernel exposes.
	mux.HandleFunc("/proxies", server.handleProxies)
	mux.HandleFunc("/proxies/", server.handleProxyPath)
	mux.HandleFunc("/configs", server.handleConfigs)
	mux.HandleFunc("/version", server.handleVersion)
	mux.HandleFunc("/connections", server.handleConnections)
	mux.HandleFunc("/traffic", server.handleTraffic)
	mux.HandleFunc("/memory", server.handleMemory)
	mux.HandleFunc("/nodes", server.handleNodes)
	mux.HandleFunc("/nodes/select", server.handleSelectNode)
	mux.HandleFunc("/regions/members", server.handleRegionMembers)
	mux.HandleFunc("/panel", server.handlePanel)
	mux.HandleFunc("/", server.handleRoot)

	server.http = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	return server, nil
}

// isLoopbackBind reports whether a controller address is reachable only from this
// host. An address without a host part binds every interface, which is the case
// the secret requirement exists for.
func isLoopbackBind(address string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(address))
	if err != nil {
		return false
	}
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	parsed := net.ParseIP(host)
	return parsed != nil && parsed.IsLoopback()
}

// Serve accepts controller requests on an already-bound listener.
func (s *Server) Serve(listener net.Listener) error {
	return s.http.Serve(listener)
}

// Shutdown stops the controller.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

// proxyGroup mirrors the shape the gateway parses: a group name plus its
// members and the currently selected node.
type proxyGroup struct {
	All   []string `json:"all"`
	Now   string   `json:"now"`
	Alive bool     `json:"alive"`
	Type  string   `json:"type"`
}

func (s *Server) handleProxies(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	proxies := make(map[string]proxyGroup, len(s.manager.Endpoints())+1)
	for _, snapshot := range s.manager.Snapshots() {
		// The group name must carry the port so the gateway can map a group back to
		// the listener that forwards to it; the kernel does not report listener
		// ports anywhere else. A label that already ends with this listener's port
		// is left alone rather than duplicated.
		name := snapshot.Region
		if !strings.HasPrefix(name, regionGroupPrefix) {
			name = regionGroupPrefix + name
		}
		if !strings.HasSuffix(name, "-"+strconv.Itoa(snapshot.Port)) {
			name = name + "-" + strconv.Itoa(snapshot.Port)
		}
		proxies[name] = proxyGroup{
			All:   snapshot.Members,
			Now:   snapshot.Now,
			Alive: snapshot.Alive,
			Type:  snapshot.Type,
		}
	}
	// DIRECT is expected by callers that enumerate every entry.
	proxies["DIRECT"] = proxyGroup{All: []string{}, Type: "Direct"}

	writeJSON(w, map[string]any{"proxies": proxies})
}

func (s *Server) handleConfigs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// A full kernel reports its whole configuration here. This kernel reports the
	// few fields a caller can act on, so nothing implies support that is absent.
	// mode and tcp-concurrent are deliberately omitted: neither a rule engine nor
	// concurrent dialing exists, and reporting mihomo's shape for them told a
	// caller those switches did something.
	writeJSON(w, map[string]any{
		"log-level": s.settings.LogLevel.String(),
		"listeners": s.manager.Endpoints(),
	})
}

// handleProxyPath serves the per-proxy sub-resources Clash consoles expect.
// Only the delay probe is implemented; a management call that does not exist is
// reported rather than answered with an empty success.
func (s *Server) handleProxyPath(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/proxies/")
	if !strings.HasSuffix(path, "/delay") {
		writeError(w, http.StatusNotFound, "unknown proxy sub-resource")
		return
	}
	name, err := url.PathUnescape(strings.TrimSuffix(path, "/delay"))
	if err != nil || strings.TrimSpace(name) == "" {
		writeError(w, http.StatusBadRequest, "invalid proxy name")
		return
	}

	timeout := 5 * time.Second
	if raw := r.URL.Query().Get("timeout"); raw != "" {
		milliseconds, err := strconv.Atoi(raw)
		if err != nil || milliseconds <= 0 {
			writeError(w, http.StatusBadRequest, "timeout must be a positive number of milliseconds")
			return
		}
		timeout = time.Duration(milliseconds) * time.Millisecond
	}

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	latency, err := s.manager.MeasureRegion(ctx, name)
	if err != nil {
		writeError(w, http.StatusGatewayTimeout, err.Error())
		return
	}
	writeJSON(w, map[string]any{"delay": latency.Milliseconds()})
}

// handleConnections reports the retained connection log.
func (s *Server) handleConnections(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]any{"connections": s.manager.Connections()})
}

// ListenerStats is one listener's quota and rate view. Rate is the configured ceiling in
// bytes per second and stays zero when the listener has none, which is also what Limit
// does for a listener without a quota.
type ListenerStats struct {
	Port  int
	Used  int64
	Limit int64
	Rate  float64
}

// SetListenerStats lets the controller report per-listener quotas. It takes a function
// rather than the listeners themselves so this package depends on nothing that can dial,
// and so a test can answer /traffic without building a listener.
func (s *Server) SetListenerStats(stats func() []ListenerStats) {
	s.listenerStats = stats
}

// handleTraffic reports byte counters since start.
func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	traffic := s.manager.Traffic()
	payload := map[string]any{
		"up":   traffic.Up.Load(),
		"down": traffic.Down.Load(),
	}

	// Ports are listed in ascending order so the response is stable; a map would make
	// every poll produce a different body and defeat caching on the caller's side.
	if s.listenerStats != nil {
		stats := s.listenerStats()
		usage := make([]map[string]any, 0, len(stats))
		for _, entry := range stats {
			usage = append(usage, map[string]any{
				"port":  entry.Port,
				"used":  entry.Used,
				"limit": entry.Limit,
				"rate":  entry.Rate,
			})
		}
		payload["listeners"] = usage
	}

	writeJSON(w, payload)
}

// handleMemory reports the Go runtime's view of the heap. It reads the same
// counters the memory discipline is measured against, so an operator can check
// a deployment without attaching a profiler.
func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	writeJSON(w, map[string]any{
		"heap_inuse": stats.HeapInuse,
		"heap_sys":   stats.HeapSys,
		"sys":        stats.Sys,
		"num_gc":     stats.NumGC,
		// Goroutines are the leak that RSS hides: a goroutine parked forever costs two
		// kilobytes of stack plus whatever it closed over, and it never shows up as a
		// growing heap. One number here answers "did the last thousand connections
		// leave anything behind" without attaching a profiler.
		"goroutines": runtime.NumGoroutine(),
	})
}

// Version is what every surface reports: -version, the menu header and
// GET /version. new-api reads it from the endpoint, so keeping it in one place
// stops the three from drifting at release time.
const Version = "nak/1.0"

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"version": Version,
		"meta":    true,
		"uptime":  int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"hello": "nak"})
}

// authorizeWrite rejects a write that does not carry the configured secret.
//
// An empty secret means the operator deliberately left the controller open,
// which is the right default for a kernel bound to loopback on a trusted host.
// It is not the right default for one bound to 0.0.0.0, so the kernel refuses to
// start in that combination rather than silently exposing reconfiguration.
func (s *Server) authorizeWrite(w http.ResponseWriter, r *http.Request) bool {
	if s.settings.Secret == "" {
		return true
	}
	provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(provided), []byte(s.settings.Secret)) == 1 {
		return true
	}
	writeError(w, http.StatusUnauthorized, "invalid controller secret")
	return false
}

// handleNodes reports every node, or creates one when called with POST.
func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s.admin == nil {
			writeError(w, http.StatusNotImplemented, "node management is disabled")
			return
		}
		writeJSON(w, map[string]any{"nodes": s.admin.Nodes()})
	case http.MethodPost:
		if s.admin == nil {
			writeError(w, http.StatusNotImplemented, "node management is disabled")
			return
		}
		if !s.authorizeWrite(w, r) {
			return
		}

		var payload struct {
			Node   config.ProxyEntry `json:"node"`
			Region string            `json:"region"`
		}
		if err := decodeBody(r, &payload); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.admin.AddNode(payload.Node, payload.Region); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logger.Warn("node added", "node", payload.Node.Name, "region", payload.Region)
		writeJSON(w, map[string]any{"success": true, "nodes": s.admin.Nodes()})
	case http.MethodDelete:
		if s.admin == nil {
			writeError(w, http.StatusNotImplemented, "node management is disabled")
			return
		}
		if !s.authorizeWrite(w, r) {
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		if err := s.admin.RemoveNode(name); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logger.Warn("node removed", "node", name)
		writeJSON(w, map[string]any{"success": true, "nodes": s.admin.Nodes()})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handleSelectNode pins a region to a specific node.
func (s *Server) handleSelectNode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.admin == nil {
		writeError(w, http.StatusNotImplemented, "node management is disabled")
		return
	}
	if !s.authorizeWrite(w, r) {
		return
	}

	var payload struct {
		Region string `json:"region"`
		Node   string `json:"node"`
	}
	if err := decodeBody(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.admin.SelectNode(payload.Region, payload.Node); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.logger.Warn("region pinned to node", "region", payload.Region, "node", payload.Node)
	writeJSON(w, map[string]any{"success": true})
}

// handleRegionMembers rewrites a region's member list.
func (s *Server) handleRegionMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.admin == nil {
		writeError(w, http.StatusNotImplemented, "node management is disabled")
		return
	}
	if !s.authorizeWrite(w, r) {
		return
	}

	var payload struct {
		Region  string   `json:"region"`
		Members []string `json:"members"`
	}
	if err := decodeBody(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.admin.SetRegionMembers(payload.Region, payload.Members); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.logger.Warn("region members replaced", "region", payload.Region, "members", payload.Members)
	writeJSON(w, map[string]any{"success": true})
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		// The header is already sent, so the only honest signal left is the log.
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
}

// decodeBody reads a bounded JSON request body, so a caller cannot make the
// kernel allocate without limit.
func decodeBody(r *http.Request, out any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	return nil
}
