//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

// newAnyTLSDialer names the build for the same reason the shadowsocks one does: an anytls
// node in a lite profile is a capability the operator asked for and did not get.
func newAnyTLSDialer(entry config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: anytls needs -tags full", ErrUnsupported)
}
