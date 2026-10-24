package menu

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// profileDoc is an editable view of a profile file.
//
// Edits go through the parsed node tree rather than config.Profile, because a
// subscription profile carries fields this kernel ignores: rules, DNS, mixed-port,
// and whatever the provider adds next. Round-tripping a partial struct would
// silently delete them, and losing a user's rules to a port change would be far
// worse than not offering the menu at all.
type profileDoc struct {
	path string
	root *yaml.Node
}

// listenerEntry is one listener as the menu shows it.
type listenerEntry struct {
	Name  string
	Port  int
	Proxy string
	node  *yaml.Node
}

// validateControllerAddress rejects an address the kernel cannot bind, so a typo
// is caught in the menu instead of surfacing as a daemon that will not start.
//
// The check is deliberately about shape rather than reachability: whether a port
// is free is the kernel's problem at bind time, but "not-an-address" is a typo the
// menu can see immediately.
func validateControllerAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("地址需要写成 host:port，例如 127.0.0.1:9091")
	}
	parsed, err := strconv.Atoi(port)
	if err != nil || parsed < 1 || parsed > 65535 {
		return fmt.Errorf("端口必须是 1-65535")
	}
	if host == "" {
		return fmt.Errorf("需要写明监听地址，例如 0.0.0.0 或 127.0.0.1")
	}
	// A host that is neither a literal IP nor "localhost" would be resolved at
	// bind time, and a name that does not resolve fails there. Rejecting it here
	// keeps the menu from writing an address the kernel cannot use.
	if host != "localhost" && net.ParseIP(host) == nil {
		return fmt.Errorf("%q 不是有效的 IP 地址或 localhost", host)
	}
	return nil
}

// openProfile reads a profile into an editable tree.
func openProfile(path string) (*profileDoc, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read profile: %w", err)
	}

	var document yaml.Node
	if err := yaml.Unmarshal(payload, &document); err != nil {
		return nil, fmt.Errorf("parse profile: %w", err)
	}
	if len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("profile is not a YAML mapping")
	}

	return &profileDoc{path: path, root: document.Content[0]}, nil
}

// save writes the tree back, keeping one backup of the previous contents.
//
// The backup is deliberate: this edits a file the provider generated, so a user
// who dislikes the result needs a way back that does not mean re-downloading a
// subscription. A single .bak is used rather than a timestamped series because
// the menu is run by hand, not on a schedule.
func (d *profileDoc) save() error {
	original, err := os.ReadFile(d.path)
	if err != nil {
		return fmt.Errorf("read profile: %w", err)
	}
	if err := os.WriteFile(d.path+".bak", original, 0o600); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}

	var buffer strings.Builder
	encoder := yaml.NewEncoder(&buffer)
	// Two-space indent is what Clash profiles use, so the diff against the
	// provider's original stays readable.
	encoder.SetIndent(2)
	if err := encoder.Encode(d.root); err != nil {
		return fmt.Errorf("encode profile: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return fmt.Errorf("encode profile: %w", err)
	}

	temporary := d.path + ".tmp"
	if err := os.WriteFile(temporary, []byte(buffer.String()), 0o600); err != nil {
		return fmt.Errorf("write profile: %w", err)
	}
	return os.Rename(temporary, d.path)
}

// field returns the value node for a key in a mapping.
func field(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return mapping.Content[index+1]
		}
	}
	return nil
}

// setStringField sets a scalar as a string, appending the key when it is absent.
func setStringField(mapping *yaml.Node, key, value string) {
	setScalarField(mapping, key, value, "!!str")
}

// setIntField sets a scalar as an integer. The tag matters: encoding a port with
// the string tag would quote it and change the file's meaning.
func setIntField(mapping *yaml.Node, key string, value int) {
	setScalarField(mapping, key, strconv.Itoa(value), "!!int")
}

func setScalarField(mapping *yaml.Node, key, value, tag string) {
	if existing := field(mapping, key); existing != nil {
		existing.Kind = yaml.ScalarNode
		existing.Tag = tag
		existing.Value = value
		existing.Content = nil
		return
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value},
	)
}

// listeners lists the socks listeners in file order.
func (d *profileDoc) listeners() []listenerEntry {
	sequence := field(d.root, "listeners")
	if sequence == nil || sequence.Kind != yaml.SequenceNode {
		return nil
	}

	entries := make([]listenerEntry, 0, len(sequence.Content))
	for _, item := range sequence.Content {
		entry := listenerEntry{node: item}
		if value := field(item, "name"); value != nil {
			entry.Name = value.Value
		}
		if value := field(item, "proxy"); value != nil {
			entry.Proxy = value.Value
		}
		if value := field(item, "port"); value != nil {
			if port, err := strconv.Atoi(value.Value); err == nil {
				entry.Port = port
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// setListenerPort changes one listener's port and keeps the region group name in
// step with it.
//
// The group name carries the port as well, and a gateway reads that name back to
// map a group to a listener. Renaming alongside the listener keeps the file
// honest instead of leaving two different ports for the same region.
//
// A group referenced by more than one listener is refused rather than renamed.
// The name can only carry one port, so with two listeners the rename would either
// break the sibling's reference or leave the group claiming a port it no longer
// binds — and the kernel validates that reference at startup, so the result would
// be a service that will not come up.
func (d *profileDoc) setListenerPort(index int, port int) error {
	entries := d.listeners()
	if index < 0 || index >= len(entries) {
		return fmt.Errorf("listener %d does not exist", index+1)
	}

	entry := entries[index]
	if entry.Proxy != "" {
		shared := 0
		for position, other := range entries {
			if other.Proxy == entry.Proxy && position != index {
				shared++
			}
		}
		if shared > 0 {
			return fmt.Errorf("组 %s 被 %d 个监听共用，改端口会破坏其他监听；请先在配置文件中拆分为独立组",
				entry.Proxy, shared+1)
		}
	}

	oldPort := entry.Port
	setIntField(entry.node, "port", port)

	renamed, ok := d.renameGroupPort(entry.Proxy, oldPort, port)
	if !ok {
		return nil
	}
	if proxy := field(entry.node, "proxy"); proxy != nil {
		proxy.Value = renamed
	}
	return nil
}

// renameGroupPort rewrites a region group name whose trailing segment is the old
// port. A group name without that suffix is left alone, because the label is the
// provider's and only the port segment is this kernel's convention.
func (d *profileDoc) renameGroupPort(group string, oldPort, newPort int) (string, bool) {
	if group == "" || oldPort == 0 || oldPort == newPort {
		return "", false
	}

	groups := field(d.root, "proxy-groups")
	if groups == nil || groups.Kind != yaml.SequenceNode {
		return "", false
	}

	suffix := "-" + strconv.Itoa(oldPort)
	for _, item := range groups.Content {
		name := field(item, "name")
		if name == nil || name.Value != group {
			continue
		}
		if !strings.HasSuffix(name.Value, suffix) {
			return "", false
		}
		renamed := strings.TrimSuffix(name.Value, suffix) + "-" + strconv.Itoa(newPort)
		name.Value = renamed
		return renamed, true
	}
	return "", false
}

// controller reads the controller bind address.
func (d *profileDoc) controller() string {
	if value := field(d.root, "external-controller"); value != nil {
		return value.Value
	}
	return ""
}

// setController sets the controller bind address.
func (d *profileDoc) setController(address string) {
	setStringField(d.root, "external-controller", address)
}

// secret reads the controller write secret.
func (d *profileDoc) secret() string {
	if value := field(d.root, "secret"); value != nil {
		return value.Value
	}
	return ""
}

// setSecret sets or clears the controller write secret.
func (d *profileDoc) setSecret(secret string) {
	setStringField(d.root, "secret", secret)
}

// nodeCount counts the nodes the profile declares.
func (d *profileDoc) nodeCount() int {
	proxies := field(d.root, "proxies")
	if proxies == nil || proxies.Kind != yaml.SequenceNode {
		return 0
	}
	return len(proxies.Content)
}

// nodeNames lists the declared node names in file order.
func (d *profileDoc) nodeNames() []string {
	proxies := field(d.root, "proxies")
	if proxies == nil || proxies.Kind != yaml.SequenceNode {
		return nil
	}

	names := make([]string, 0, len(proxies.Content))
	for _, item := range proxies.Content {
		if name := field(item, "name"); name != nil {
			names = append(names, name.Value)
		}
	}
	return names
}

// regionsOfGroupMembers lists the members of a named group that the profile also
// declares as nodes. A member naming a node the profile does not define would load
// into the group but never dial, which is the state worth reporting.
func (d *profileDoc) regionsOfGroupMembers(group string) []string {
	groups := field(d.root, "proxy-groups")
	if groups == nil || groups.Kind != yaml.SequenceNode {
		return nil
	}

	known := make(map[string]struct{})
	for _, name := range d.nodeNames() {
		known[name] = struct{}{}
	}

	for _, item := range groups.Content {
		name := field(item, "name")
		if name == nil || name.Value != group {
			continue
		}
		members := field(item, "proxies")
		if members == nil || members.Kind != yaml.SequenceNode {
			return nil
		}

		dialable := make([]string, 0, len(members.Content))
		for _, member := range members.Content {
			if _, exists := known[member.Value]; exists {
				dialable = append(dialable, member.Value)
			}
		}
		return dialable
	}
	return nil
}

// regionsOf reports which region groups list a node, so the detail view answers
// "what will break if this node dies" rather than only what exists.
func (d *profileDoc) regionsOf(node string) []string {
	groups := field(d.root, "proxy-groups")
	if groups == nil || groups.Kind != yaml.SequenceNode {
		return nil
	}

	var regions []string
	for _, item := range groups.Content {
		members := field(item, "proxies")
		if members == nil || members.Kind != yaml.SequenceNode {
			continue
		}
		for _, member := range members.Content {
			if member.Value != node {
				continue
			}
			name := ""
			if value := field(item, "name"); value != nil {
				name = value.Value
			}
			if name != "" {
				regions = append(regions, regionLabel(name))
			}
			break
		}
	}
	return regions
}

// groupNames lists the declared proxy group names, which the validator needs to
// tell a listener that names a real group from one that names nothing.
func (d *profileDoc) groupNames() []string {
	groups := field(d.root, "proxy-groups")
	if groups == nil || groups.Kind != yaml.SequenceNode {
		return nil
	}
	names := make([]string, 0, len(groups.Content))
	for _, item := range groups.Content {
		if name := field(item, "name"); name != nil {
			names = append(names, name.Value)
		}
	}
	return names
}
