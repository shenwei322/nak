//go:build full

package proxy

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha1"
	"io"
	"net"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

func TestShadowsocksAddressEncoding(t *testing.T) {
	cases := []struct {
		name    string
		address string
		want    []byte
	}{
		{
			name:    "ipv4",
			address: "127.0.0.1:443",
			want:    []byte{0x01, 127, 0, 0, 1, 0x01, 0xBB},
		},
		{
			name:    "domain",
			address: "api.example.com:80",
			want:    append([]byte{0x03, 0x0F}, append([]byte("api.example.com"), 0x00, 0x50)...),
		},
		{
			name:    "ipv6",
			address: "[::1]:8080",
			want:    append([]byte{0x04}, append(net.ParseIP("::1").To16(), 0x1F, 0x90)...),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := socksAddr(tc.address)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	_, err := socksAddr("no-port")
	assert.Error(t, err)
}

func TestShadowsocksKeyDerivationIsStable(t *testing.T) {
	// The derivation is fixed by the protocol, so the same password must always
	// produce the same master key for a given cipher width.
	for _, keyLen := range []int{16, 24, 32} {
		first := evpBytesToKey("hunter2", keyLen)
		second := evpBytesToKey("hunter2", keyLen)
		assert.Len(t, first, keyLen)
		assert.Equal(t, first, second)
	}
	assert.NotEqual(t, evpBytesToKey("hunter2", 32), evpBytesToKey("hunter3", 32))
}

// ssEchoServerOnce plays the server half of the AEAD spec: it reads the client's
// salt through ssReader, unwraps the destination header, then echoes the next
// chunk back through its own fresh salt.
//
// Writing the server half out is the point. A dialer tested against its own writer
// would pass even if both directions misread the framing the same way, and the
// nonce order in particular is easy to get wrong symmetrically.
func ssEchoServerOnce(t *testing.T, listener net.Listener, keyLen int, master []byte, newAEAD func([]byte) (cipher.AEAD, error)) {
	t.Helper()

	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()

	reader := &ssReader{conn: conn, master: master, keyLen: keyLen, newAEAD: newAEAD}

	header := make([]byte, 300)
	n, err := reader.Read(header)
	if err != nil {
		t.Errorf("server: read header: %v", err)
		return
	}
	if n < 7 {
		t.Errorf("server: header too short: %d bytes", n)
		return
	}
	if header[0] != 0x01 && header[0] != 0x03 && header[0] != 0x04 {
		t.Errorf("server: unexpected address type %#x", header[0])
		return
	}

	salt := make([]byte, keyLen)
	if _, err := rand.Read(salt); err != nil {
		t.Errorf("server: salt: %v", err)
		return
	}
	subkey, err := hkdf.Key(sha1.New, master, salt, "ss-subkey", keyLen)
	if err != nil {
		t.Errorf("server: hkdf: %v", err)
		return
	}
	aead, err := newAEAD(subkey)
	if err != nil {
		t.Errorf("server: aead: %v", err)
		return
	}
	if _, err := conn.Write(salt); err != nil {
		return
	}
	writer := &ssWriter{conn: conn, aead: aead, nonce: make([]byte, aead.NonceSize())}

	payload := make([]byte, 4)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Errorf("server: read payload: %v", err)
		return
	}
	if _, err := writer.Write(payload); err != nil {
		t.Errorf("server: write echo: %v", err)
	}
}

func TestShadowsocksCarriesStreamBothCiphers(t *testing.T) {
	for _, method := range []string{"aes-256-gcm", "chacha20-ietf-poly1305"} {
		t.Run(method, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = listener.Close() })

			host, portText, err := net.SplitHostPort(listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)

			dialer, err := newShadowsocksDialer(config.ProxyEntry{
				Name:     "ss-" + method,
				Type:     "ss",
				Server:   host,
				Port:     port,
				Cipher:   method,
				Password: "correct horse battery staple",
			})
			require.NoError(t, err)

			ss := dialer.(*shadowsocksDialer)
			go ssEchoServerOnce(t, listener, ss.keyLen, ss.master, ss.newAEAD)

			conn, err := dialer.DialContext(context.Background(), "api.example.com:443")
			require.NoError(t, err)
			defer conn.Close()

			_, err = conn.Write([]byte("ping"))
			require.NoError(t, err)

			echo := make([]byte, 4)
			_, err = io.ReadFull(conn, echo)
			require.NoError(t, err)
			assert.Equal(t, "ping", string(echo))
		})
	}
}

func TestNewShadowsocksDialerRejectsUnknownCipher(t *testing.T) {
	_, err := newShadowsocksDialer(config.ProxyEntry{
		Name:     "ss",
		Type:     "ss",
		Server:   "127.0.0.1",
		Port:     8388,
		Cipher:   "rc4-md5",
		Password: "x",
	})
	assert.Error(t, err)
}

func TestNewShadowsocksDialerRequiresPassword(t *testing.T) {
	_, err := newShadowsocksDialer(config.ProxyEntry{
		Name:   "ss",
		Type:   "ss",
		Server: "127.0.0.1",
		Port:   8388,
		Cipher: "aes-256-gcm",
	})
	assert.Error(t, err)
}
