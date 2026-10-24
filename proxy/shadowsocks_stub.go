//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

// Shadowsocks belongs to the full build (ADR-010, B1). The lite build keeps the
// ADR-001 scope, so the type is refused when the profile loads rather than being
// half-supported at dial time.
func newShadowsocksDialer(config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: shadowsocks needs -tags full", ErrUnsupported)
}
