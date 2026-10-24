//go:build !full

package proxy

import (
	"context"
	"fmt"
	"net"

	"github.com/shenwei322/nak/config"
)

// transportSupported reports the transports this build cannot open at all.
//
// h2 and gun both need golang.org/x/net/http2, which drags in x/net/idna for
// 0.72 MB together. That is more than the whole size budget allows, so the
// default build refuses these two transports at load time instead of failing on
// every connection. `-tags full` restores them.
func transportSupported(entry config.ProxyEntry) error {
	switch {
	case entry.UsesH2():
		return fmt.Errorf("%w: h2 transport needs -tags full", ErrUnsupported)
	case entry.UsesGrpc():
		return fmt.Errorf("%w: grpc transport needs -tags full", ErrUnsupported)
	}
	return nil
}

func dialH2(context.Context, config.ProxyEntry, *nodeTLS) (net.Conn, error) {
	return nil, fmt.Errorf("%w: h2 transport needs -tags full", ErrUnsupported)
}

func dialGun(context.Context, config.ProxyEntry, *nodeTLS) (net.Conn, error) {
	return nil, fmt.Errorf("%w: grpc transport needs -tags full", ErrUnsupported)
}
