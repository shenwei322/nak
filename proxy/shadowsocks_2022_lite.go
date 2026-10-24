//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

func isShadowsocks2022(method string) bool { return false }

// newShadowsocks2022Dialer names the build, because a 2022 cipher in a lite profile is
// a configuration the operator asked for and did not get, not a typo.
func newShadowsocks2022Dialer(entry config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: shadowsocks 2022 ciphers need -tags full", ErrUnsupported)
}
