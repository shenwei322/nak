package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"

	utls "github.com/metacubex/utls"

	"github.com/shenwei322/nak/config"
)

// nodeTLS carries one node's TLS settings and decides how the handshake runs.
//
// Three paths share this type so a protocol dialer never chooses between them:
// plain crypto/tls when the profile declares no fingerprint, uTLS when it does,
// and REALITY when reality-opts is present. uTLS costs a per-connection
// allocation that crypto/tls does not, so a profile that does not ask for a
// fingerprint keeps the cheaper path.
type nodeTLS struct {
	config      *tls.Config
	fingerprint utls.ClientHelloID
	useUTLS     bool
	reality     *realityConfig
	// omitSNI suppresses the SNI extension while the certificate is still checked
	// against config.ServerName. Only uTLS can express that combination.
	omitSNI bool
}

// newNodeTLS builds the TLS settings for one entry. It returns nil when the node
// does not use TLS at all.
func newNodeTLS(entry config.ProxyEntry) (*nodeTLS, error) {
	if !entry.TLS && entry.RealityOpts == nil {
		return nil, nil
	}

	serverName := strings.TrimSpace(entry.TLSServerName())
	nextProtos := entry.ALPN
	if len(nextProtos) == 0 {
		if entry.UsesH2() || entry.UsesGrpc() {
			nextProtos = []string{"h2"}
		} else {
			nextProtos = []string{"http/1.1"}
		}
	}

	cfg := &tls.Config{
		ServerName:         serverName,
		InsecureSkipVerify: entry.SkipCertVerify,
		MinVersion:         tls.VersionTLS12,
		NextProtos:         nextProtos,
	}
	if pinned := strings.TrimSpace(entry.Fingerprint); pinned != "" {
		verifyPinnedCertificate(cfg, pinned)
	}

	reality, err := parseReality(entry)
	if err != nil {
		return nil, err
	}

	fp, hasFP, err := fingerprintID(entry.ClientFingerprint)
	if err != nil {
		return nil, err
	}
	// REALITY authenticates the ClientHello itself, so it cannot run on the Go
	// stack. A profile that enables REALITY without naming a fingerprint gets
	// Chrome, which is what the servers in the wild accept.
	if reality != nil && !hasFP {
		fp, hasFP = utls.HelloChrome_Auto, true
	}
	// Omitting SNI is not expressible on crypto/tls without also giving up host
	// verification, so the uTLS path is required whenever the profile asks for it.
	omitSNI := entry.DisableSNI
	if omitSNI && !hasFP {
		fp, hasFP = utls.HelloChrome_Auto, true
	}

	return &nodeTLS{
		config:      cfg,
		fingerprint: fp,
		useUTLS:     hasFP,
		reality:     reality,
		omitSNI:     omitSNI,
	}, nil
}

// handshake wraps raw with TLS on the path the profile selected.
func (t *nodeTLS) handshake(ctx context.Context, raw net.Conn) (net.Conn, error) {
	if t == nil {
		return raw, nil
	}
	if t.reality != nil {
		return t.realityHandshake(ctx, raw)
	}
	if !t.useUTLS {
		tlsConn := tls.Client(raw, t.config)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return nil, fmt.Errorf("tls handshake: %w", err)
		}
		return tlsConn, nil
	}

	cfg := &utls.Config{
		ServerName:            t.config.ServerName,
		InsecureSkipVerify:    t.config.InsecureSkipVerify,
		MinVersion:            t.config.MinVersion,
		NextProtos:            t.config.NextProtos,
		VerifyPeerCertificate: t.config.VerifyPeerCertificate,
	}
	conn := utls.UClient(raw, cfg, t.fingerprint)
	if t.omitSNI {
		if err := conn.RemoveSNIExtension(); err != nil {
			return nil, fmt.Errorf("tls omit sni: %w", err)
		}
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("tls handshake with fingerprint: %w", err)
	}
	return conn, nil
}

// nextProtosWith returns the configured ALPN list, or the given default when the
// profile did not set one.
func (t *nodeTLS) nextProtosWith(defaults ...string) []string {
	if t != nil && len(t.config.NextProtos) > 0 {
		return t.config.NextProtos
	}
	return defaults
}

// serverName returns the SNI to present, which transports also use as the HTTP
// Host when the profile did not override it.
func (t *nodeTLS) serverName() string {
	if t == nil {
		return ""
	}
	return t.config.ServerName
}
