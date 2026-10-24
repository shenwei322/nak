//go:build full

package proxy

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"

	hysclient "github.com/apernet/hysteria/core/v2/client"

	"github.com/shenwei322/nak/config"
)

// hysteria2 runs over QUIC with its own congestion control and a bandwidth negotiation
// step that has no equivalent in the other protocols here. The client keeps one QUIC
// connection and opens a stream per destination, like TUIC, so the connection is built on
// first use and shared afterwards.
//
// Only the plain form is implemented: no salamander obfuscation, no bandwidth override,
// no fast-open. Those live in hysteria's `extras` module, which would pull its own
// dependency set for features no current profile asks for.

type hysteria2Dialer struct {
	name    string
	address string
	auth    string
	entry   config.ProxyEntry

	mu     sync.Mutex
	client hysclient.Client
}

// hysteriaConnFactory hands the library a fresh UDP socket per QUIC connection. The
// client owns its lifetime.
type hysteriaConnFactory struct{}

func (hysteriaConnFactory) New(net.Addr) (net.PacketConn, error) {
	return net.ListenUDP("udp", nil)
}

func newHysteria2Dialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("hysteria2 node needs server and port")
	}
	if entry.Password == "" {
		return nil, fmt.Errorf("hysteria2 node needs a password")
	}

	return &hysteria2Dialer{
		name:    entry.Name,
		address: net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		auth:    entry.Password,
		entry:   entry,
	}, nil
}

func (d *hysteria2Dialer) Name() string { return d.name }

func (d *hysteria2Dialer) connect() (hysclient.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.client != nil {
		return d.client, nil
	}

	addr, err := net.ResolveUDPAddr("udp", d.address)
	if err != nil {
		return nil, fmt.Errorf("hysteria2 resolve %s: %w", d.address, err)
	}

	client, _, err := hysclient.NewClient(&hysclient.Config{
		ConnFactory: hysteriaConnFactory{},
		ServerAddr:  addr,
		Auth:        d.auth,
		TLSConfig: hysclient.TLSConfig{
			ServerName:         d.entry.TLSServerName(),
			InsecureSkipVerify: d.entry.SkipCertVerify,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("hysteria2 connect %s: %w", d.address, err)
	}

	d.client = client
	return client, nil
}

func (d *hysteria2Dialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	client, err := d.connect()
	if err != nil {
		return nil, err
	}

	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, tcpErr := client.TCP(address)
		done <- result{conn, tcpErr}
	}()

	select {
	case outcome := <-done:
		if outcome.err != nil {
			return nil, fmt.Errorf("hysteria2 dial %s: %w", address, outcome.err)
		}
		return outcome.conn, nil
	case <-ctx.Done():
		// The library has no context-aware open, so the goroutine finishes on its own and
		// its connection is dropped. Returning the deadline is what the caller acts on.
		return nil, ctx.Err()
	}
}
