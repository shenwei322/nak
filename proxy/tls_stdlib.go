//go:build !full

package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"

	"github.com/shenwei322/nak/config"
)

// nodeTLS on the default build carries only the crypto/tls settings.
//
// REALITY and ClientHello fingerprints both need uTLS, which forks all of
// crypto/tls and costs 1.85 MB. Keeping it out of the default build is what holds
// the binary inside its size budget; `-tags reality` restores it.
type nodeTLS struct {
	config *tls.Config
}

func newNodeTLS(entry config.ProxyEntry) (*nodeTLS, error) {
	if !usesTLS(entry) {
		return nil, nil
	}
	// A fingerprint is cosmetic: the handshake still works without it, so the
	// node stays usable and the loss is reported through tlsFallbacks. REALITY is
	// not cosmetic — the server rejects any ClientHello that was not sealed — so
	// that node cannot be dialled at all.
	if entry.RealityOpts != nil {
		return nil, fmt.Errorf("%w: node needs REALITY, rebuild with -tags reality", ErrUnsupported)
	}
	return &nodeTLS{config: buildTLSConfig(entry)}, nil
}

// handshake wraps raw with TLS. Without uTLS there is only one path.
func (t *nodeTLS) handshake(ctx context.Context, raw net.Conn) (net.Conn, error) {
	if t == nil {
		return raw, nil
	}
	tlsConn := tls.Client(raw, t.config)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("tls handshake: %w", err)
	}
	return tlsConn, nil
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

// tlsFallbacks lists the profile options this build cannot honour, so Build can
// report each one instead of degrading in silence.
func tlsFallbacks(entry config.ProxyEntry) []string {
	var out []string
	if strings.TrimSpace(entry.ClientFingerprint) != "" {
		out = append(out, "client-fingerprint is ignored: this build has no uTLS, rebuild with -tags reality to spoof it")
	}
	if entry.DisableSNI {
		out = append(out, "disable-sni is ignored: this build has no uTLS, the server name is sent")
	}
	return out
}
