package proxy

import (
	"crypto/tls"
	"strings"

	"github.com/shenwei322/nak/config"
)

// usesTLS reports whether a node needs a TLS layer at all. REALITY implies TLS
// even when the profile omits the flag.
func usesTLS(entry config.ProxyEntry) bool {
	return entry.TLS || entry.RealityOpts != nil
}

// buildTLSConfig assembles the settings both build variants share. The uTLS
// build copies these into a utls.Config; the default build hands them straight
// to crypto/tls.
func buildTLSConfig(entry config.ProxyEntry) *tls.Config {
	nextProtos := entry.ALPN
	if len(nextProtos) == 0 {
		// gRPC also runs on HTTP/2, so it needs the same ALPN as the h2 network.
		if entry.UsesH2() || entry.UsesGrpc() {
			nextProtos = []string{"h2"}
		} else {
			nextProtos = []string{"http/1.1"}
		}
	}

	cfg := &tls.Config{
		ServerName:         strings.TrimSpace(entry.TLSServerName()),
		InsecureSkipVerify: entry.SkipCertVerify,
		MinVersion:         tls.VersionTLS12,
		NextProtos:         nextProtos,
	}
	if pinned := strings.TrimSpace(entry.Fingerprint); pinned != "" {
		verifyPinnedCertificate(cfg, pinned)
	}
	return cfg
}
