//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

// newHysteria2Dialer names the build for the same reason the shadowsocks one does: a
// hysteria2 node in a lite profile is a capability the operator asked for and did not
// get, not a typo in the type name.
func newHysteria2Dialer(entry config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: hysteria2 needs -tags full", ErrUnsupported)
}
