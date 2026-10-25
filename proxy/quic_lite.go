//go:build !full

package proxy

import (
	"fmt"

	"github.com/shenwei322/nak/config"
)

// newQUICDialer names the build. QUIC pulls in the transport stack that TUIC and hysteria2
// already cost, which is exactly the weight lite exists to avoid.
func newQUICDialer(entry config.ProxyEntry) (Dialer, error) {
	return nil, fmt.Errorf("%w: the quic transport needs -tags full", ErrUnsupported)
}
