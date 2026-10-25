// Package config reads the subset of a Clash-compatible profile this kernel
// needs. DNS and TUN are still ignored: they belong to a general-purpose kernel,
// and parsing them here would suggest support that does not exist. Rules are
// parsed because the full build applies them (ADR-010); the lite build reads them
// so one subscription serves both distributions, then says once that it skipped
// them.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// builtinTargets are the destination names a Clash-style profile may reference
// without declaring them as proxies.
var builtinTargets = []string{"DIRECT", "REJECT", "PASS", "COMPATIBLE"}

// Profile is the parsed form of a subscription profile.
type Profile struct {
	ExternalController string `yaml:"external-controller"`
	// Secret authenticates controller writes. The console sends it as a bearer
	// token; an empty value leaves writes open, which is only safe on loopback.
	Secret string `yaml:"secret"`
	// OverridePath is where the kernel stores operator edits, defaulting to a
	// file beside the profile.
	OverridePath string `yaml:"override-path"`
	LogLevel     string `yaml:"log-level"`
	// LogFormat selects the log encoding. Gateways aggregate by field, so a profile
	// that feeds a collector asks for json; a human reading a terminal keeps text.
	LogFormat               string       `yaml:"log-format"`
	Proxies                 []ProxyEntry `yaml:"proxies"`
	ProxyGroups             []ProxyGroup `yaml:"proxy-groups"`
	Listeners               []Listener   `yaml:"listeners"`
	Mode                    string       `yaml:"mode"`
	TCPConcurrent           bool         `yaml:"tcp-concurrent"`
	GlobalClientFingerprint string       `yaml:"global-client-fingerprint"`
	// Rules are Clash rule lines, kept in file order because the first match wins.
	Rules []string `yaml:"rules"`
	// RuleProviders declares remote rule lists a RULE-SET line can reference. Parsed in both
	// builds so lite can report the section rather than pretending the profile said nothing;
	// only full expands them (ADR-011).
	RuleProviders map[string]RuleProvider `yaml:"rule-providers"`

	// Subscription records where this profile came from and how often to fetch it
	// again. It is nak's own section: a Clash profile has nowhere to state its own
	// source, and a kernel that cannot refresh its node list needs a human to do it.
	Subscription Subscription `yaml:"subscription"`
	DNS          DNS          `yaml:"dns"`
}

// ProxyEntry is one outbound node. Only the fields this kernel can dial are
// declared; an unknown type is reported at load time rather than silently
// producing a node that fails on first use.
type ProxyEntry struct {
	Name     string `yaml:"name"`
	Type     string `yaml:"type"`
	Server   string `yaml:"server"`
	Port     int    `yaml:"port"`
	UUID     string `yaml:"uuid"`
	Flow     string `yaml:"flow"`
	Password string `yaml:"password"`
	// Username and PrivateKey serve the ssh protocol. Password alone is not enough:
	// most ssh deployments authenticate by key, and a node that silently cannot
	// authenticate looks like a dead server.
	Username          string `yaml:"username"`
	PrivateKey        string `yaml:"private-key"`
	AlterID           int    `yaml:"alterId"`
	Cipher            string `yaml:"cipher"`
	Network           string `yaml:"network"`
	TLS               bool   `yaml:"tls"`
	ServerName        string `yaml:"servername"`
	SkipCertVerify    bool   `yaml:"skip-cert-verify"`
	ClientFingerprint string `yaml:"client-fingerprint"`
	UDP               bool   `yaml:"udp"`
	// SNI is the TLS server name some providers use instead of "servername".
	// Both spellings appear in real profiles, so both are accepted.
	SNI string `yaml:"sni"`
	// Fingerprint pins the upstream certificate by SHA-256 of its DER bytes.
	Fingerprint string `yaml:"fingerprint"`
	// WSOpts describes the WebSocket transport, which most CDN-fronted nodes
	// require. Ignoring it makes such a node fail on first use.
	WSOpts *WSOptions `yaml:"ws-opts"`
	// GrpcOpts describes the gRPC transport.
	GrpcOpts *GrpcOptions `yaml:"grpc-opts"`
	// H2Opts describes the HTTP/2 transport.
	H2Opts *H2Options `yaml:"h2-opts"`
	// HTTPUpgradeOpts describes the HTTPUpgrade transport.
	HTTPUpgradeOpts *HTTPUpgradeOptions `yaml:"httpupgrade-opts"`
	// XHTTPOpts describes the xhttp / splithttp transport.
	XHTTPOpts *XHTTPOptions `yaml:"xhttp-opts"`
	// RealityOpts enables the REALITY handshake. It needs a client fingerprint
	// to present: a REALITY server rejects a bare Go ClientHello.
	RealityOpts *RealityOptions `yaml:"reality-opts"`
	// Security is the VMess cipher. "auto" lets the client pick.
	Security string `yaml:"security"`
	// Congestion control for QUIC-based nodes.
	CongestionController string `yaml:"congestion-controller"`
	// ALPN is needed by QUIC-based transports.
	ALPN []string `yaml:"alpn"`
	// UDPRelayMode selects the TUIC datagram strategy.
	UDPRelayMode string `yaml:"udp-relay-mode"`
	// ReduceRTT asks a QUIC transport to resume a previous session.
	ReduceRTT bool `yaml:"reduce-rtt"`
	// DisableSNI omits SNI from the TLS handshake.
	DisableSNI bool `yaml:"disable-sni"`
}

// WSOptions is the WebSocket transport configuration.
type WSOptions struct {
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers"`
}

// GrpcOptions is the gRPC transport configuration.
type GrpcOptions struct {
	ServiceName string `yaml:"grpc-service-name"`
}

// H2Options is the HTTP/2 transport configuration.
type H2Options struct {
	Host []string `yaml:"host"`
	Path string   `yaml:"path"`
}

// HTTPUpgradeOptions is the HTTPUpgrade transport configuration. It reuses the
// WebSocket option shape because both are an HTTP request followed by a stream.
type HTTPUpgradeOptions struct {
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers"`
}

// RealityOptions is the REALITY handshake configuration.
type RealityOptions struct {
	PublicKey string `yaml:"public-key"`
	ShortID   string `yaml:"short-id"`
}

// TLSServerName returns the name to present in the handshake. Providers use
// "servername" and "sni" interchangeably, and falling back to the dial address is
// wrong for CDN-fronted nodes, so all three are considered in order.
func (p ProxyEntry) TLSServerName() string {
	if name := strings.TrimSpace(p.ServerName); name != "" {
		return name
	}
	if name := strings.TrimSpace(p.SNI); name != "" {
		return name
	}
	return p.Server
}

// WebSocketPath returns the request path, defaulting to root.
func (p ProxyEntry) WebSocketPath() string {
	if p.WSOpts != nil {
		if path := strings.TrimSpace(p.WSOpts.Path); path != "" {
			if !strings.HasPrefix(path, "/") {
				return "/" + path
			}
			return path
		}
	}
	return "/"
}

// UsesWebSocket reports whether the entry's transport is WebSocket.
func (p ProxyEntry) UsesWebSocket() bool {
	return strings.EqualFold(strings.TrimSpace(p.Network), "ws")
}

// UsesGrpc reports whether the entry's transport is gRPC.
func (p ProxyEntry) UsesGrpc() bool {
	return strings.EqualFold(strings.TrimSpace(p.Network), "grpc")
}

// UsesH2 reports whether the entry's transport is HTTP/2.
func (p ProxyEntry) UsesH2() bool {
	return strings.EqualFold(strings.TrimSpace(p.Network), "h2")
}

// UsesHTTPUpgrade reports whether the entry's transport is HTTPUpgrade.
func (p ProxyEntry) UsesHTTPUpgrade() bool {
	network := strings.TrimSpace(p.Network)
	return strings.EqualFold(network, "httpupgrade") || strings.EqualFold(network, "http-upgrade")
}

// GrpcServiceName returns the gRPC service name, defaulting to the name gun
// implementations use when the profile omits it.
func (p ProxyEntry) GrpcServiceName() string {
	if p.GrpcOpts != nil {
		if name := strings.TrimSpace(p.GrpcOpts.ServiceName); name != "" {
			return name
		}
	}
	return "GunService"
}

// H2Path returns the HTTP/2 request path, defaulting to root.
func (p ProxyEntry) H2Path() string {
	if p.H2Opts != nil {
		if path := strings.TrimSpace(p.H2Opts.Path); path != "" {
			return ensureLeadingSlash(path)
		}
	}
	return "/"
}

// HTTPUpgradePath returns the HTTPUpgrade request path, defaulting to root.
func (p ProxyEntry) HTTPUpgradePath() string {
	if p.HTTPUpgradeOpts != nil {
		if path := strings.TrimSpace(p.HTTPUpgradeOpts.Path); path != "" {
			return ensureLeadingSlash(path)
		}
	}
	return "/"
}

// HTTPUpgradeHeaders returns the extra headers the profile asked for.
func (p ProxyEntry) HTTPUpgradeHeaders() map[string]string {
	if p.HTTPUpgradeOpts != nil {
		return p.HTTPUpgradeOpts.Headers
	}
	return nil
}

func ensureLeadingSlash(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return "/" + path
}

// XHTTPOptions describes the xhttp (splithttp) transport. Only the default shape is
// implemented: packet-up uploads with a streamed download, session and sequence in the
// path, payload in the body. The remaining keys are parsed so a profile that selects a
// different shape is refused by name instead of being silently mistranslated.
type XHTTPOptions struct {
	Path string `yaml:"path"`
	Host string `yaml:"host"`
	Mode string `yaml:"mode"`
	// UplinkDataPlacement moves the payload out of the POST body.
	UplinkDataPlacement string `yaml:"uplink-data-placement"`
}

// QUICALPN returns the ALPN list a quic-transport node asks for.
func (p ProxyEntry) QUICALPN() []string {
	if len(p.ALPN) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.ALPN))
	for _, name := range p.ALPN {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// UsesQUICTransport reports whether the entry's transport is QUIC.
func (p ProxyEntry) UsesQUICTransport() bool {
	return strings.EqualFold(strings.TrimSpace(p.Network), "quic")
}

// UsesXHTTP reports whether the entry's transport is xhttp / splithttp.
func (p ProxyEntry) UsesXHTTP() bool {
	network := strings.TrimSpace(p.Network)
	return strings.EqualFold(network, "xhttp") || strings.EqualFold(network, "splithttp")
}

// XHTTPPath returns the request path, defaulting to root.
func (p ProxyEntry) XHTTPPath() string {
	if p.XHTTPOpts != nil {
		if path := strings.TrimSpace(p.XHTTPOpts.Path); path != "" {
			return ensureLeadingSlash(path)
		}
	}
	return "/"
}

// XHTTPMode returns the configured mode, empty when the profile leaves it to the server.
func (p ProxyEntry) XHTTPMode() string {
	if p.XHTTPOpts == nil {
		return ""
	}
	return p.XHTTPOpts.Mode
}

// XHTTPUplinkDataPlacement returns where the upload payload goes, empty meaning body.
func (p ProxyEntry) XHTTPUplinkDataPlacement() string {
	if p.XHTTPOpts == nil {
		return ""
	}
	return p.XHTTPOpts.UplinkDataPlacement
}

// ProxyGroup is a selector or latency-test group.
type ProxyGroup struct {
	Name      string   `yaml:"name"`
	Type      string   `yaml:"type"`
	Proxies   []string `yaml:"proxies"`
	URL       string   `yaml:"url"`
	Interval  int      `yaml:"interval"`
	Tolerance int      `yaml:"tolerance"`
	// Lazy is a pointer so "unset" and "explicitly false" stay distinguishable:
	// unset keeps the ADR-006 behaviour of not polling an idle region.
	Lazy *bool `yaml:"lazy"`
}

// DNS is the part of Clash's dns section this kernel uses: servers to ask when a
// rule needs an address for a name. fake-ip is absent by design, not by omission:
// answering for a fake address needs a TUN device to route it, and ADR-010 excludes
// TUN permanently in both builds.
type DNS struct {
	Enable     bool     `yaml:"enable"`
	Nameserver []string `yaml:"nameserver"`
}

// RuleProvider is one entry of Clash's rule-providers section. Type is "http" or "file";
// Behavior is "domain", "ipcidr" or "classical" — ADR-011 supports the first two and refuses
// the third by name.
type RuleProvider struct {
	Type     string `yaml:"type"`
	Behavior string `yaml:"behavior"`
	URL      string `yaml:"url"`
	// Path is where the fetched list is cached. Empty means memory only: writing files is the
	// operator's decision, not a directory the kernel picks.
	Path     string `yaml:"path"`
	Interval int    `yaml:"interval"`
}

// Subscription is where the profile came from and how often to ask for it again.
// An interval of zero or less leaves refreshing off, which is the right default:
// a profile that does not name an interval should not be polled behind its
// operator's back.
type Subscription struct {
	URL      string `yaml:"url"`
	Interval int    `yaml:"interval"`
}

// Listener is an inbound SOCKS listener bound to one group.
// Inbound protocol names for listener.type. socks is the default; http and mixed are full
// features (ADR-012). Both builds parse all three so a typo is rejected at startup rather
// than producing a listener that accepts and then hangs.
const (
	ListenerSocks = "socks"
	ListenerHTTP  = "http"
	ListenerMixed = "mixed"
)

// KnownListenerType reports whether a listener type is one this kernel defines, in either
// build. It lives here rather than in socks because the region builder needs the same answer
// and depends on config, not on the inbound package.
func KnownListenerType(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", ListenerSocks, ListenerHTTP, ListenerMixed:
		return true
	default:
		return false
	}
}

// IsSOCKSListener reports whether a listener speaks the default inbound protocol. The region
// builder uses it to decide what counts as a region endpoint, which is every inbound this
// kernel can serve, not just the historical one.
func IsSOCKSListener(mode string) bool {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	return normalized == "" || normalized == ListenerSocks
}

type Listener struct {
	Name   string `yaml:"name"`
	Type   string `yaml:"type"`
	Port   int    `yaml:"port"`
	Listen string `yaml:"listen"`
	Proxy  string `yaml:"proxy"`
	// RateLimit caps this listener's throughput, written as a number with an
	// optional K, M or G suffix and read as bytes per second. It is an extension,
	// not a Clash key: the upstream profiles do not carry a per-listener budget,
	// and inventing a default would throttle traffic nobody asked to throttle.
	RateLimit string `yaml:"rate-limit"`
	// Quota is the total bytes this listener may relay before it stops accepting
	// connections. Also nak's own key; Clash profiles have no per-listener accounting.
	Quota string `yaml:"quota"`
}

// Settings holds the process-level options the kernel honors.
type Settings struct {
	// LogFormat is the encoding the profile asked for, already lowercased.
	LogFormat          string
	ExternalController string
	// Secret authenticates controller write requests. An empty secret leaves the
	// API read-only-safe only when the controller is bound to loopback, so the
	// kernel rejects an open write surface on a public bind.
	Secret string
	// OverridePath is where operator edits are persisted.
	OverridePath string
	// LogLevel is the verbosity the profile asked for.
	LogLevel slog.Level
	// HealthCheckInterval is how often a region re-tests its nodes.
	HealthCheckInterval time.Duration
	// HealthCheckToleranceMs keeps a working node from being replaced by one
	// that is only marginally faster.
	HealthCheckToleranceMs int
	// DialTimeout bounds how long a single connection attempt may take.
	DialTimeout time.Duration
	// IdleTimeout closes a forwarded connection that carries no traffic.
	IdleTimeout time.Duration
}

// Load reads and validates a profile.
func Load(path string) (*Profile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read profile: %w", err)
	}

	var profile Profile
	if err := yaml.Unmarshal(raw, &profile); err != nil {
		return nil, fmt.Errorf("parse profile: %w", err)
	}
	if len(profile.Proxies) == 0 {
		return nil, fmt.Errorf("profile declares no proxies")
	}

	// Group membership is validated once here so a typo surfaces at startup
	// instead of as a mysterious dial failure later.
	known := make(map[string]struct{}, len(profile.Proxies)+len(profile.ProxyGroups)+len(builtinTargets))
	for _, entry := range profile.Proxies {
		known[entry.Name] = struct{}{}
	}
	for _, group := range profile.ProxyGroups {
		known[group.Name] = struct{}{}
	}
	// DIRECT and REJECT are built into every Clash-style profile rather than
	// declared as proxies, so a group referring to them is valid.
	for _, name := range builtinTargets {
		known[name] = struct{}{}
	}
	for _, group := range profile.ProxyGroups {
		for _, member := range group.Proxies {
			if _, ok := known[member]; !ok {
				return nil, fmt.Errorf("group %q references unknown proxy %q", group.Name, member)
			}
		}
	}
	for _, listener := range profile.Listeners {
		if listener.Proxy == "" {
			continue
		}
		if _, ok := known[listener.Proxy]; !ok {
			return nil, fmt.Errorf("listener %q references unknown group %q", listener.Name, listener.Proxy)
		}
	}
	return &profile, nil
}

// Settings derives process settings from the profile, applying defaults that
// suit a memory-constrained host.
func (p *Profile) Settings() Settings {
	settings := Settings{
		ExternalController: strings.TrimSpace(p.ExternalController),
		Secret:             strings.TrimSpace(p.Secret),
		OverridePath:       strings.TrimSpace(p.OverridePath),
		LogLevel:           parseLogLevel(p.LogLevel),
		LogFormat:          strings.ToLower(strings.TrimSpace(p.LogFormat)),
		// Thirty-four nodes on a short cycle is steady background load. A longer
		// interval with lazy groups keeps failover useful without constant work.
		HealthCheckInterval:    10 * time.Minute,
		HealthCheckToleranceMs: 50,
		DialTimeout:            15 * time.Second,
		IdleTimeout:            90 * time.Second,
	}

	// A group that declares its own cadence wins, so an operator can tune one
	// region without touching the rest.
	for _, group := range p.ProxyGroups {
		if group.Interval > 0 {
			settings.HealthCheckInterval = time.Duration(group.Interval) * time.Second
			break
		}
	}
	for _, group := range p.ProxyGroups {
		if group.Tolerance > 0 {
			settings.HealthCheckToleranceMs = group.Tolerance
			break
		}
	}
	return settings
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warning", "warn":
		return slog.LevelWarn
	case "error", "silent":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
