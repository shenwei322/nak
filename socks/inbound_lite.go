//go:build !full

package socks

import (
	"context"
	"net"
	"strings"
)

// ServeAs serves one listener. The lite build carries SOCKS5 only: http and mixed are full
// features (ADR-012), so a profile asking for them is served SOCKS5 with a warning rather
// than refused. KnownListenerType has already rejected a typo at startup, which is why an
// unrecognized value here cannot be a misspelling.
func (s *Server) ServeAs(ctx context.Context, listener net.Listener, mode string) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", ModeSocks:
		return s.acceptLoop(ctx, listener, s.handle)
	default:
		s.logger.Warn("listener type needs the full build; serving SOCKS5 instead",
			"region", s.endpoint.Region, "type", mode)
		return s.acceptLoop(ctx, listener, s.handle)
	}
}
