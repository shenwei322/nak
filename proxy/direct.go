package proxy

import (
	"context"
	"net"
)

// directDialer connects without any upstream, which is what the built-in DIRECT
// destination means in a Clash-style profile.
type directDialer struct{}

// DirectName is the reserved name a profile uses for a direct connection.
const DirectName = "DIRECT"

func (d *directDialer) Name() string { return DirectName }

func (d *directDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	return dialTCP(ctx, address)
}
