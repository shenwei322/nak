//go:build full

package proxy

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/shenwei322/nak/config"
)

// Shadowsocks AEAD, the pre-2022 spec: a length-prefixed chunk stream where every
// chunk is [sealed 2-byte length][sealed payload], each sealed with the same
// session key and a nonce counter that increments per chunk. Each direction picks
// its own salt, sent in the clear before the first chunk, and derives its session
// key with HKDF-SHA1 over the master key.
//
// The 2022 spec is not implemented here. It derives subkeys with BLAKE3, which is
// not in the standard library, so supporting it means taking on a hash dependency
// for one cipher family — a decision that belongs in ADR-010's B1b, not in a
// transport commit.
const ssMaxChunk = 0x3FFF

// shadowsocksDialer carries the master key so each connection can derive its own
// session key from a fresh salt. Sharing one cipher.AEAD across connections would
// reuse a nonce, which is the one failure mode that breaks AEAD outright.
type shadowsocksDialer struct {
	entry   config.ProxyEntry
	method  string
	keyLen  int
	master  []byte
	newAEAD func([]byte) (cipher.AEAD, error)
}

func newShadowsocksDialer(entry config.ProxyEntry) (Dialer, error) {
	if isShadowsocks2022(entry.Cipher) {
		return newShadowsocks2022Dialer(entry)
	}

	method := strings.ToLower(strings.TrimSpace(entry.Cipher))
	if method == "" {
		method = "aes-256-gcm"
	}

	var (
		keyLen  int
		newAEAD func([]byte) (cipher.AEAD, error)
	)
	switch method {
	case "aes-128-gcm":
		keyLen, newAEAD = 16, newAESGCM
	case "aes-192-gcm":
		keyLen, newAEAD = 24, newAESGCM
	case "aes-256-gcm":
		keyLen, newAEAD = 32, newAESGCM
	case "chacha20-ietf-poly1305", "chacha20-poly1305":
		keyLen, newAEAD = 32, chacha20poly1305.New
	default:
		return nil, fmt.Errorf("%w: shadowsocks cipher %q", ErrUnsupported, method)
	}
	if entry.Password == "" {
		return nil, fmt.Errorf("shadowsocks node %q has no password", entry.Name)
	}

	return &shadowsocksDialer{
		entry:   entry,
		method:  method,
		keyLen:  keyLen,
		master:  evpBytesToKey(entry.Password, keyLen),
		newAEAD: newAEAD,
	}, nil
}

func newAESGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// evpBytesToKey is the derivation Shadowsocks inherited from OpenSSL: MD5 chained
// until keyLen bytes exist. It is a key-derivation function the protocol fixes,
// not a password hash, so MD5 here is not a weakness being introduced.
func evpBytesToKey(password string, keyLen int) []byte {
	key := make([]byte, 0, keyLen+md5.Size)
	var prev []byte
	for len(key) < keyLen {
		h := md5.New()
		h.Write(prev)
		h.Write([]byte(password))
		prev = h.Sum(nil)
		key = append(key, prev...)
	}
	return key[:keyLen]
}

func (d *shadowsocksDialer) Name() string { return d.entry.Name }

func (d *shadowsocksDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	header, err := socksAddr(address)
	if err != nil {
		return nil, err
	}

	raw, err := dialTCP(ctx, nodeAddress(d.entry))
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(handshakeDeadline(ctx))

	salt := make([]byte, d.keyLen)
	if _, err := rand.Read(salt); err != nil {
		raw.Close()
		return nil, err
	}
	subkey, err := hkdf.Key(sha1.New, d.master, salt, "ss-subkey", d.keyLen)
	if err != nil {
		raw.Close()
		return nil, err
	}
	aead, err := d.newAEAD(subkey)
	if err != nil {
		raw.Close()
		return nil, err
	}

	writer := &ssWriter{conn: raw, aead: aead, nonce: make([]byte, aead.NonceSize())}
	if _, err := raw.Write(salt); err != nil {
		raw.Close()
		return nil, err
	}
	// The destination header is the first chunk, so the server sees the address
	// exactly where it expects the payload to start.
	if _, err := writer.Write(header); err != nil {
		raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})

	reader := &ssReader{conn: raw, master: d.master, keyLen: d.keyLen, newAEAD: d.newAEAD}
	return &ssConn{Conn: raw, reader: reader, writer: writer}, nil
}

// ssAddrEncoder is kept as a named function so the test can assert the three
// address forms without dialling anything.
func socksAddr(address string) ([]byte, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("shadowsocks: bad port %q", portText)
	}

	buf := make([]byte, 0, 1+1+len(host)+2)
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			buf = append(buf, 0x01)
			buf = append(buf, v4...)
		} else {
			buf = append(buf, 0x04)
			buf = append(buf, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return nil, fmt.Errorf("shadowsocks: bad host %q", host)
		}
		buf = append(buf, 0x03, byte(len(host)))
		buf = append(buf, host...)
	}
	return binary.BigEndian.AppendUint16(buf, uint16(port)), nil
}

// increment treats the nonce as a little-endian counter, which is what the
// Shadowsocks AEAD spec requires and what crypto/cipher expects to be unique.
func increment(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}

type ssWriter struct {
	conn  net.Conn
	aead  cipher.AEAD
	nonce []byte

	mu  sync.Mutex
	buf []byte
}

func (w *ssWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	written := 0
	for written < len(p) {
		end := written + ssMaxChunk
		if end > len(p) {
			end = len(p)
		}
		if err := w.writeChunk(p[written:end]); err != nil {
			return written, err
		}
		written = end
	}
	return written, nil
}

func (w *ssWriter) writeChunk(chunk []byte) error {
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(chunk)))

	// Both the length and the payload are sealed, and a reader that cannot open
	// either one fails the connection rather than resynchronising: a chunk stream
	// has no framing to resync to.
	w.buf = w.aead.Seal(w.buf[:0], w.nonce, length[:], nil)
	increment(w.nonce)
	w.buf = w.aead.Seal(w.buf, w.nonce, chunk, nil)
	increment(w.nonce)

	_, err := w.conn.Write(w.buf)
	return err
}

type ssReader struct {
	conn    net.Conn
	master  []byte
	keyLen  int
	newAEAD func([]byte) (cipher.AEAD, error)

	aead        cipher.AEAD
	nonce       []byte
	pending     []byte
	initialized bool
}

func (r *ssReader) Read(p []byte) (int, error) {
	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if !r.initialized {
		if err := r.init(); err != nil {
			return 0, err
		}
	}

	length := make([]byte, 2+r.aead.Overhead())
	if _, err := io.ReadFull(r.conn, length); err != nil {
		return 0, err
	}
	plainLength, err := r.aead.Open(length[:0], r.nonce, length, nil)
	if err != nil {
		return 0, fmt.Errorf("shadowsocks: chunk length not authentic: %w", err)
	}
	increment(r.nonce)

	size := int(binary.BigEndian.Uint16(plainLength))
	if size == 0 {
		return 0, nil
	}
	payload := make([]byte, size+r.aead.Overhead())
	if _, err := io.ReadFull(r.conn, payload); err != nil {
		return 0, err
	}
	plain, err := r.aead.Open(payload[:0], r.nonce, payload, nil)
	if err != nil {
		return 0, fmt.Errorf("shadowsocks: chunk payload not authentic: %w", err)
	}
	increment(r.nonce)

	n := copy(p, plain)
	if n < len(plain) {
		r.pending = append(r.pending[:0], plain[n:]...)
	}
	return n, nil
}

// init reads the server's salt and derives this direction's session key. The salt
// is per-direction, so the reader cannot reuse the writer's.
func (r *ssReader) init() error {
	salt := make([]byte, r.keyLen)
	if _, err := io.ReadFull(r.conn, salt); err != nil {
		return err
	}
	subkey, err := hkdf.Key(sha1.New, r.master, salt, "ss-subkey", r.keyLen)
	if err != nil {
		return err
	}
	aead, err := r.newAEAD(subkey)
	if err != nil {
		return err
	}
	r.aead = aead
	r.nonce = make([]byte, aead.NonceSize())
	r.initialized = true
	return nil
}

type ssConn struct {
	net.Conn
	reader *ssReader
	writer *ssWriter
}

func (c *ssConn) Read(p []byte) (int, error)  { return c.reader.Read(p) }
func (c *ssConn) Write(p []byte) (int, error) { return c.writer.Write(p) }

// CloseWrite half-closes the TCP stream. Shadowsocks has no end-of-stream frame,
// so the FIN is the only signal the server gets.
func (c *ssConn) CloseWrite() error {
	if closer, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return nil
}
