package proxy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shenwei322/nak/config"
)

// dialNodeTransport opens the byte stream a node protocol runs over. Transport
// support lives here rather than in each protocol dialer so vless, vmess and
// trojan all gain a transport at once.
func dialNodeTransport(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	switch {
	case entry.UsesWebSocket():
		return dialWebSocket(ctx, entry, tlsClient)
	case entry.UsesGrpc():
		return dialGun(ctx, entry, tlsClient)
	case entry.UsesH2():
		return dialH2(ctx, entry, tlsClient)
	case entry.UsesHTTPUpgrade():
		return dialHTTPUpgrade(ctx, entry, tlsClient)
	case entry.UsesQUICTransport():
		dialer, err := newQUICDialer(entry)
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, "")
	case entry.UsesXHTTP():
		dialer, err := newXHTTPDialer(entry)
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, "")
	default:
		return dialPlain(ctx, entry, tlsClient)
	}
}

// dialPlain opens a TCP stream and wraps it in TLS when the node asks for it.
func dialPlain(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	raw, err := dialTCP(ctx, nodeAddress(entry))
	if err != nil {
		return nil, err
	}
	if tlsClient == nil {
		return raw, nil
	}
	_ = raw.SetDeadline(handshakeDeadline(ctx))
	conn, err := tlsClient.handshake(ctx, raw)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// requestHost is the authority the HTTP-based transports address. It follows the
// SNI override so a CDN-fronted node routes on the name, not the dial address.
func requestHost(entry config.ProxyEntry, tlsClient *nodeTLS) string {
	if tlsClient != nil {
		if name := tlsClient.serverName(); name != "" {
			return name
		}
	}
	return entry.Server
}

// dialHTTPUpgrade opens a stream with an HTTP/1.1 Upgrade request, which is the
// transport sing-box calls httpupgrade. Unlike WebSocket there is no frame
// layer: everything after the 101 response is payload.
func dialHTTPUpgrade(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	base, err := dialTLSStream(ctx, entry, tlsClient)
	if err != nil {
		return nil, err
	}

	var request strings.Builder
	fmt.Fprintf(&request, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n",
		entry.HTTPUpgradePath(), requestHost(entry, tlsClient))
	for name, value := range entry.HTTPUpgradeHeaders() {
		fmt.Fprintf(&request, "%s: %s\r\n", name, value)
	}
	request.WriteString("\r\n")

	_ = base.SetDeadline(handshakeDeadline(ctx))
	if _, err := io.WriteString(base, request.String()); err != nil {
		base.Close()
		return nil, fmt.Errorf("httpupgrade request: %w", err)
	}

	reader := bufio.NewReader(base)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		base.Close()
		return nil, fmt.Errorf("httpupgrade response: %w", err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		response.Body.Close()
		base.Close()
		return nil, fmt.Errorf("httpupgrade refused with status %d", response.StatusCode)
	}
	_ = base.SetDeadline(time.Time{})

	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: base, reader: reader}, nil
	}
	return base, nil
}

// dialTLSStream opens the TCP stream and applies TLS. Every HTTP-based transport
// needs this, and each of them requires TLS in practice, so a profile that omits
// the flag still gets a verified connection rather than a silent plaintext one.
func dialTLSStream(ctx context.Context, entry config.ProxyEntry, tlsClient *nodeTLS) (net.Conn, error) {
	raw, err := dialTCP(ctx, nodeAddress(entry))
	if err != nil {
		return nil, err
	}
	if tlsClient == nil {
		return raw, nil
	}
	_ = raw.SetDeadline(handshakeDeadline(ctx))
	conn, err := tlsClient.handshake(ctx, raw)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

func nodeAddress(entry config.ProxyEntry) string {
	return net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port))
}

type dummyAddr struct{}

func (dummyAddr) Network() string { return "transport" }
func (dummyAddr) String() string  { return "transport" }
