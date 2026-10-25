//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

// newXHTTPDialer names the build, for the same reason the anytls and shadowsocks shims do:
// a profile asking for a transport this binary does not carry is a capability the operator
// wanted and did not get.
func newXHTTPDialer(entry config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: xhttp needs -tags full", ErrUnsupported)
}
