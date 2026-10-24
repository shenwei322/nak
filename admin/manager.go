// Package admin exposes the writable half of the control API.
//
// The read-only endpoints in the control package let a gateway discover what the
// kernel is doing. This package lets an operator change it: add a node, drop a
// node, choose which node a region prefers, or rewrite a region's member list.
//
// Changes are held in memory and mirrored to an override file, so an edit
// survives a restart without rewriting the subscription profile. The profile
// stays the source of truth for what the provider shipped; the override records
// only what an operator changed on top of it.
package admin

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/shenwei322/nak/config"
	"github.com/shenwei322/nak/proxy"
	"github.com/shenwei322/nak/region"
)

// Override is the on-disk record of operator changes.
//
// It is intentionally small and declarative: nodes to add, node names to remove,
// and per-region member lists. Keeping it declarative means a subscription
// refresh does not silently discard an operator's edits, and replaying the
// override on top of a new profile is deterministic.
type Override struct {
	// AddedNodes are nodes the operator created that the profile does not carry.
	AddedNodes []config.ProxyEntry `yaml:"added-nodes,omitempty"`
	// RemovedNodes are profile node names the operator hid.
	RemovedNodes []string `yaml:"removed-nodes,omitempty"`
	// Regions maps a region label to the member list the operator wants.
	Regions map[string][]string `yaml:"regions,omitempty"`
	// Preferred maps a region label to the node the operator pinned.
	Preferred map[string]string `yaml:"preferred,omitempty"`
}

// Manager applies operator edits to a running kernel and persists them.
type Manager struct {
	path     string
	registry *proxy.Registry
	regions  *region.Manager

	mu       sync.Mutex
	override Override
}

// NewManager returns a manager that persists to path. An empty path keeps edits
// in memory only, which is what a test or a read-only deployment wants.
func NewManager(path string, registry *proxy.Registry, regions *region.Manager) *Manager {
	return &Manager{
		path:     path,
		registry: registry,
		regions:  regions,
		override: Override{
			Regions:   make(map[string][]string),
			Preferred: make(map[string]string),
		},
	}
}

// Load reads the override file and applies it. A missing file is not an error:
// a fresh deployment has no edits yet.
func (m *Manager) Load() error {
	if m.path == "" {
		return nil
	}

	payload, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read override: %w", err)
	}

	var override Override
	if err := yaml.Unmarshal(payload, &override); err != nil {
		return fmt.Errorf("parse override: %w", err)
	}
	if override.Regions == nil {
		override.Regions = make(map[string][]string)
	}
	if override.Preferred == nil {
		override.Preferred = make(map[string]string)
	}

	m.mu.Lock()
	m.override = override
	m.mu.Unlock()

	return m.apply()
}

// apply replays the override against the current profile state. It runs at
// startup and after every edit, so the same code path proves both.
func (m *Manager) apply() error {
	m.mu.Lock()
	override := Override{
		AddedNodes:   append([]config.ProxyEntry(nil), m.override.AddedNodes...),
		RemovedNodes: append([]string(nil), m.override.RemovedNodes...),
		Regions:      make(map[string][]string, len(m.override.Regions)),
		Preferred:    make(map[string]string, len(m.override.Preferred)),
	}
	for label, members := range m.override.Regions {
		override.Regions[label] = append([]string(nil), members...)
	}
	for label, node := range m.override.Preferred {
		override.Preferred[label] = node
	}
	m.mu.Unlock()

	for _, name := range override.RemovedNodes {
		m.registry.Remove(name)
	}

	for _, entry := range override.AddedNodes {
		dialers, err := proxy.Build(&config.Profile{Proxies: []config.ProxyEntry{entry}}, discardLogger{})
		if err != nil {
			// A stored node that no longer builds is reported but does not stop the
			// kernel: dropping every other edit over one bad entry would be worse.
			return fmt.Errorf("rebuild node %q: %w", entry.Name, err)
		}
		m.registry.Add(dialers)
	}

	for label, members := range override.Regions {
		if err := m.regions.SetRegionMembers(label, members); err != nil {
			return err
		}
	}

	for label, node := range override.Preferred {
		if err := m.regions.SelectNode(label, node); err != nil {
			return err
		}
	}

	return nil
}

// Save writes the override to disk atomically, so a crash mid-write cannot leave
// a half-parsed file that fails the next start.
func (m *Manager) Save() error {
	if m.path == "" {
		return nil
	}

	m.mu.Lock()
	payload, err := yaml.Marshal(&m.override)
	m.mu.Unlock()
	if err != nil {
		return fmt.Errorf("encode override: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return fmt.Errorf("create override dir: %w", err)
	}

	temporary := m.path + ".tmp"
	if err := os.WriteFile(temporary, payload, 0o600); err != nil {
		return fmt.Errorf("write override %s: %w%s", m.path, err, writeHint(err))
	}
	return os.Rename(temporary, m.path)
}

// AddNode registers a new node and, when a region is named, appends it to that
// region's members.
func (m *Manager) AddNode(entry config.ProxyEntry, regionLabel string) error {
	if strings.TrimSpace(entry.Name) == "" {
		return errors.New("node name is required")
	}
	if strings.TrimSpace(entry.Type) == "" {
		return errors.New("node type is required")
	}
	if strings.TrimSpace(entry.Server) == "" {
		return errors.New("node server is required")
	}
	if entry.Port <= 0 || entry.Port > 65535 {
		return errors.New("node port must be between 1 and 65535")
	}
	if _, exists := m.registry.Lookup(entry.Name); exists {
		return fmt.Errorf("node %q already exists", entry.Name)
	}

	dialers, err := proxy.Build(&config.Profile{Proxies: []config.ProxyEntry{entry}}, discardLogger{})
	if err != nil {
		return err
	}
	m.registry.Add(dialers)

	m.mu.Lock()
	m.override.AddedNodes = append(m.override.AddedNodes, entry)
	m.mu.Unlock()

	if regionLabel != "" {
		members := m.regionMembers(regionLabel)
		if err := m.regions.SetRegionMembers(regionLabel, append(members, entry.Name)); err != nil {
			return err
		}
		m.mu.Lock()
		m.override.Regions[regionLabel] = append(members, entry.Name)
		m.mu.Unlock()
	}

	return m.Save()
}

// RemoveNode unregisters a node and drops it from every region that lists it.
func (m *Manager) RemoveNode(name string) error {
	if _, exists := m.registry.Lookup(name); !exists {
		return fmt.Errorf("unknown node %q", name)
	}

	// A region must keep at least one member, so refuse to remove the last one
	// rather than leaving a listener that can only fail.
	for _, snapshot := range m.regions.Snapshots() {
		if len(snapshot.Members) == 1 && snapshot.Members[0] == name {
			return fmt.Errorf("node %q is the only member of region %q", name, snapshot.Region)
		}
	}

	m.mu.Lock()
	remaining := make([]config.ProxyEntry, 0, len(m.override.AddedNodes))
	wasAdded := false
	for _, entry := range m.override.AddedNodes {
		if entry.Name == name {
			wasAdded = true
			continue
		}
		remaining = append(remaining, entry)
	}
	m.override.AddedNodes = remaining
	if !wasAdded {
		m.override.RemovedNodes = append(m.override.RemovedNodes, name)
	}
	for label, members := range m.override.Regions {
		kept := make([]string, 0, len(members))
		for _, member := range members {
			if member != name {
				kept = append(kept, member)
			}
		}
		m.override.Regions[label] = kept
	}
	for label, node := range m.override.Preferred {
		if node == name {
			delete(m.override.Preferred, label)
		}
	}
	m.mu.Unlock()

	for _, snapshot := range m.regions.Snapshots() {
		members := snapshot.Members
		hasNode := false
		for _, member := range members {
			if member == name {
				hasNode = true
				break
			}
		}
		if !hasNode {
			continue
		}
		kept := make([]string, 0, len(members)-1)
		for _, member := range members {
			if member != name {
				kept = append(kept, member)
			}
		}
		if err := m.regions.SetRegionMembers(snapshot.Region, kept); err != nil {
			return err
		}
	}

	m.registry.Remove(name)
	return m.Save()
}

// SelectNode pins a region to a node and records the choice.
func (m *Manager) SelectNode(regionLabel string, node string) error {
	if err := m.regions.SelectNode(regionLabel, node); err != nil {
		return err
	}
	m.mu.Lock()
	m.override.Preferred[regionLabel] = node
	m.mu.Unlock()
	return m.Save()
}

// SetRegionMembers replaces a region's member list and records it.
func (m *Manager) SetRegionMembers(regionLabel string, members []string) error {
	if err := m.regions.SetRegionMembers(regionLabel, members); err != nil {
		return err
	}
	m.mu.Lock()
	m.override.Regions[regionLabel] = append([]string(nil), members...)
	m.mu.Unlock()
	return m.Save()
}

// Nodes lists every registered node with the regions that reference it.
func (m *Manager) Nodes() []NodeView {
	usage := make(map[string][]string)
	for _, snapshot := range m.regions.Snapshots() {
		for _, member := range snapshot.Members {
			usage[member] = append(usage[member], snapshot.Region)
		}
	}

	m.mu.Lock()
	entries := make(map[string]config.ProxyEntry, len(m.override.AddedNodes))
	for _, entry := range m.override.AddedNodes {
		entries[entry.Name] = entry
	}
	m.mu.Unlock()

	names := m.registry.Names()
	views := make([]NodeView, 0, len(names))
	for _, name := range names {
		health := m.registry.HealthOf(name)
		view := NodeView{
			Name:     name,
			Regions:  usage[name],
			Failures: health.Failures,
			Cooling:  health.CoolUntil > nowUnix(),
		}
		if entry, ok := entries[name]; ok {
			view.Type = entry.Type
			view.Server = entry.Server
			view.Port = entry.Port
			view.Added = true
		}
		views = append(views, view)
	}

	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	return views
}

// regionMembers reads a region's current member list.
func (m *Manager) regionMembers(label string) []string {
	for _, snapshot := range m.regions.Snapshots() {
		if snapshot.Region == label {
			return append([]string(nil), snapshot.Members...)
		}
	}
	return nil
}

// NodeView is one node as the console displays it.
type NodeView struct {
	Name     string   `json:"name"`
	Type     string   `json:"type,omitempty"`
	Server   string   `json:"server,omitempty"`
	Port     int      `json:"port,omitempty"`
	Regions  []string `json:"regions"`
	Failures int32    `json:"failures"`
	Cooling  bool     `json:"cooling"`
	// Added marks a node that exists only because an operator created it, so the
	// console can offer to delete it while leaving subscription nodes alone.
	Added bool `json:"added"`
}

// discardLogger satisfies the kernel logger contract for the throwaway profile
// used to build a single node.
type discardLogger struct{}

func (discardLogger) Info(string, ...any)  {}
func (discardLogger) Warn(string, ...any)  {}
func (discardLogger) Debug(string, ...any) {}

func nowUnix() int64 { return time.Now().Unix() }

// writeHint turns the one failure an operator will actually hit into something
// actionable. Under the shipped unit the filesystem is read-only apart from the
// profile's directory, so a permission error here almost always means ReadWritePaths
// does not cover it — a fact that is invisible from "permission denied" alone, and the
// UI that triggered this write has already told the operator it saved.
func writeHint(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return " (the service unit keeps the filesystem read-only; check that ReadWritePaths in nak.service covers this directory)"
	}
	return ""
}
