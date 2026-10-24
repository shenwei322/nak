//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

// newSSHDialer keeps the protocol switch build-independent. ssh is a full-only
// capability: a node of this type in a lite profile fails at load time with a named
// reason rather than at first dial, where it would look like an unreachable server.
func newSSHDialer(entry config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: ssh needs -tags full", ErrUnsupported)
}
