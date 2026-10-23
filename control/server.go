// Package control exposes the small HTTP API the gateway uses to discover
// regions.
//
// It deliberately implements only the endpoints new-api reads. A full kernel
// controller has dozens of routes for switching nodes and editing config at
// runtime; this one reports state and nothing else, which keeps the surface a
// monitoring caller cannot misuse.
package control

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/nak/config"
	"github.com/QuantumNous/nak/proxy"
	"github.com/QuantumNous/nak/region"
)

// regionGroupPrefix marks a proxy group as one of this kernel's region exits,
// matching the contract the gateway reads.
const regionGroupPrefix = "region-"

// Server serves the controller API.
type Server struct {
	manager  *region.Manager
	registry *proxy.Registry
	settings config.Settings
	logger   interface {
		Debug(msg string, args ...any)
		Warn(msg string, args ...any)
	}
	startedAt time.Time
	http      *http.Server
}

// NewServer returns a controller bound to the given manager. The caller owns
// the listener so a bind failure is reported before the kernel announces itself
// as ready.
func NewServer(manager *region.Manager, registry *proxy.Registry, logger interface {
	Debug(msg string, args ...any)
	Warn(msg string, args ...any)
}, settings config.Settings) *Server {
	server := &Server{
		manager:   manager,
		registry:  registry,
		settings:  settings,
		logger:    logger,
		startedAt: time.Now(),
	}

	mux := http.NewServeMux()
	// The gateway reads /proxies and looks for region-* groups, which is the same
	// contract a full kernel exposes.
	mux.HandleFunc("/proxies", server.handleProxies)
	mux.HandleFunc("/configs", server.handleConfigs)
	mux.HandleFunc("/version", server.handleVersion)
	mux.HandleFunc("/", server.handleRoot)

	server.http = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	return server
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
			Type:  "url-test",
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
	writeJSON(w, map[string]any{
		"mode":           "rule",
		"log-level":      s.settings.LogLevel.String(),
		"tcp-concurrent": true,
		"listeners":      s.manager.Endpoints(),
	})
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"version": "nak/1.0",
		"meta":    true,
		"uptime":  int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"hello": "nak"})
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		// The header is already sent, so the only honest signal left is the log.
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
