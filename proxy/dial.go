package proxy

import (
	"context"
	"net"
)

// dialTCP opens a TCP connection preferring IPv4.
//
// A CDN-fronted node often publishes both address families, and a host without an
// IPv6 route then fails with "network is unreachable" even though the node is
// perfectly reachable over IPv4. Resolving first and trying IPv4 addresses before
// IPv6 turns that hard failure into a working connection.
func dialTCP(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}

	// An IP literal needs no resolution, so dial it as-is.
	if net.ParseIP(host) != nil {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", address)
	}

	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}

	var v4, v6 []string
	for _, candidate := range addresses {
		target := net.JoinHostPort(candidate.IP.String(), port)
		if candidate.IP.To4() != nil {
			v4 = append(v4, target)
		} else {
			v6 = append(v6, target)
		}
	}

	var lastErr error
	// IPv4 first, then IPv6 as a fallback so a working route is still used.
	for _, target := range append(v4, v6...) {
		var dialer net.Dialer
		conn, dialErr := dialer.DialContext(ctx, "tcp", target)
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = &net.AddrError{Err: "no addresses resolved", Addr: host}
	}
	return nil, lastErr
}
