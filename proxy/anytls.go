//go:build full

package proxy

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"anytls/proxy/padding"
	"anytls/proxy/session"
	M "github.com/sagernet/sing/common/metadata"

	"github.com/shenwei322/nak/config"
)

// AnyTLS multiplexes streams over one TLS connection. The library keeps its protocol
// layer in proxy/session and ships the client and server halves side by side, so
// NewServerSession gives the tests a counterpart written by the anytls project rather than
// by this repository.
//
// The module declares its path as "anytls" while the repository lives at
// github.com/anytls/anytls-go, so go.mod pins it with a replace directive: "anytls" alone
// is not a legal module path and go get refuses it without one.
//
// Not implemented: the padding scheme is the library default, idle session reuse is on,
// and there is no UDP. None of those appear in a current profile.

const (
	anytlsIdleCheck = 30 * time.Second
	anytlsIdleTTL   = 30 * time.Second
)

type anytlsDialer struct {
	name    string
	address string
	entry   config.ProxyEntry
	digest  [32]byte

	mu     sync.Mutex
	client *session.Client
}

func newAnyTLSDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("anytls node needs server and port")
	}
	if entry.Password == "" {
		return nil, fmt.Errorf("anytls node needs a password")
	}

	// AnyTLS is TLS by definition, so a profile that omits the flag still gets TLS rather
	// than a plaintext connection the server would reject.
	entry.TLS = true

	dialer := &anytlsDialer{
		name:    entry.Name,
		address: net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		entry:   entry,
	}
	dialer.digest = sha256.Sum256([]byte(entry.Password))
	return dialer, nil
}

func (d *anytlsDialer) Name() string { return d.name }

// dialOut opens one session connection: TCP, TLS, then the authentication block the
// protocol puts before any frame. The session client calls this whenever it needs another
// connection, so it has to be safe to call repeatedly.
func (d *anytlsDialer) dialOut(ctx context.Context) (net.Conn, error) {
	tlsClient, err := newNodeTLS(d.entry)
	if err != nil {
		return nil, fmt.Errorf("anytls tls: %w", err)
	}

	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", d.address)
	if err != nil {
		return nil, err
	}

	conn := tls.Client(raw, tlsClient.config)
	if err := conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("anytls handshake: %w", err)
	}

	// sha256(password) then a zero-length padding block. The padding length is a big-endian
	// uint16 and the padding bytes follow it; sending none is legal and is what the
	// reference client does by default.
	block := make([]byte, 0, 34)
	block = append(block, d.digest[:]...)
	block = append(block, 0x00, 0x00)
	if _, err := conn.Write(block); err != nil {
		conn.Close()
		return nil, fmt.Errorf("anytls auth: %w", err)
	}

	return conn, nil
}

func (d *anytlsDialer) connect(ctx context.Context) (*session.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.client != nil {
		return d.client, nil
	}

	d.client = session.NewClient(ctx, d.dialOut, &padding.DefaultPaddingFactory,
		anytlsIdleCheck, anytlsIdleTTL, 0, false)
	return d.client, nil
}

func (d *anytlsDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	client, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}

	stream, err := client.CreateStream(ctx)
	if err != nil {
		return nil, fmt.Errorf("anytls open stream: %w", err)
	}

	// The destination goes inside the stream, not in the session frame: every stream starts
	// by naming where it wants to go.
	destination := M.ParseSocksaddr(address)
	if err := M.SocksaddrSerializer.WriteAddrPort(stream, destination); err != nil {
		stream.Close()
		return nil, fmt.Errorf("anytls write destination %s: %w", address, err)
	}

	return stream, nil
}
