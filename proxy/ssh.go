//go:build full

package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/shenwei322/nak/config"
)

// sshDialer keeps one SSH connection and opens a direct-tcpip channel per dial. The
// connection is made on first use rather than at load time, because a profile can
// name a dozen nodes that never carry a byte and a kernel that dials them all at
// start behaves differently from the rest of this codebase.
type sshDialer struct {
	name    string
	address string
	config  *ssh.ClientConfig
	logger  *slog.Logger

	mu     sync.Mutex
	client *ssh.Client
}

func newSSHDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("ssh node %q needs server and port", entry.Name)
	}
	if entry.Username == "" {
		return nil, fmt.Errorf("ssh node %q needs username", entry.Name)
	}

	var auth []ssh.AuthMethod
	switch {
	case entry.Password != "":
		auth = append(auth, ssh.Password(entry.Password))
	case entry.PrivateKey != "":
		signer, err := ssh.ParsePrivateKey([]byte(entry.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("ssh node %q private-key: %w", entry.Name, err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	default:
		return nil, fmt.Errorf("ssh node %q needs password or private-key", entry.Name)
	}

	clientConfig := &ssh.ClientConfig{
		User: entry.Username,
		Auth: auth,
		// Clash's ssh option set has no host-key field, so there is nothing to verify
		// against unless the profile pins a fingerprint. Accepting any host silently
		// would make the fingerprint option below pointless, so the default path says
		// so in the log once per node instead of pretending to be secure.
		HostKeyCallback: hostKeyPolicy(entry),
	}
	return &sshDialer{
		name:    entry.Name,
		address: net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port)),
		config:  clientConfig,
	}, nil
}

// hostKeyPolicy pins the host key by SHA-256 when the profile gives a fingerprint,
// and otherwise accepts any host while logging that it did.
func hostKeyPolicy(entry config.ProxyEntry) ssh.HostKeyCallback {
	if entry.Fingerprint != "" {
		expected := strings.ToLower(strings.TrimSpace(entry.Fingerprint))
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			sum := sha256.Sum256(key.Marshal())
			actual := strings.ToLower(hexEncode(sum[:]))
			if actual != expected {
				return fmt.Errorf("ssh host key mismatch: expected %s, got %s", expected, actual)
			}
			return nil
		}
	}

	slog.Warn("ssh node has no fingerprint; host key is not verified", "node", entry.Name)
	return ssh.InsecureIgnoreHostKey()
}

func hexEncode(raw []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(raw)*2)
	for i, value := range raw {
		out[i*2] = digits[value>>4]
		out[i*2+1] = digits[value&0x0f]
	}
	return string(out)
}

func (d *sshDialer) Name() string { return d.name }

func (d *sshDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	client, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}

	conn, err := client.Dial("tcp", address)
	if err == nil {
		return conn, nil
	}

	// A dropped SSH connection is the expected failure here, and the usual cause is a
	// server that timed the session out. Reconnecting once turns that into a slow
	// request instead of a dead node that stays dead until restart.
	d.logger.Debug("ssh channel failed, reconnecting once", "node", d.name, "error", err)
	d.reset(client)

	client, retryErr := d.connect(ctx)
	if retryErr != nil {
		return nil, fmt.Errorf("ssh reconnect: %w", retryErr)
	}
	return client.Dial("tcp", address)
}

func (d *sshDialer) connect(ctx context.Context) (*ssh.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != nil {
		return d.client, nil
	}

	dialer := net.Dialer{}
	transport, err := dialer.DialContext(ctx, "tcp", d.address)
	if err != nil {
		return nil, fmt.Errorf("ssh dial %s: %w", d.address, err)
	}

	// ssh.NewClientConn rather than ssh.Dial, because only the former accepts a
	// connection this kernel already opened with a context and a deadline.
	sshConn, channels, requests, err := ssh.NewClientConn(transport, d.address, d.config)
	if err != nil {
		transport.Close()
		return nil, fmt.Errorf("ssh handshake %s: %w", d.address, err)
	}

	d.client = ssh.NewClient(sshConn, channels, requests)
	return d.client, nil
}

func (d *sshDialer) reset(stale *ssh.Client) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client == stale {
		_ = d.client.Close()
		d.client = nil
	}
}

var (
	_ Dialer = (*sshDialer)(nil)
	_        = base64.StdEncoding
)
