//go:build full

package proxy

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	utls "github.com/metacubex/utls"
	"golang.org/x/crypto/hkdf"

	"github.com/shenwei322/nak/config"
)

// realityMaxShortIDLen is the fixed tail REALITY reserves in the ClientHello
// session id for the short id.
const realityMaxShortIDLen = 8

// realityConfig is the parsed form of a profile's reality-opts.
type realityConfig struct {
	publicKey *ecdh.PublicKey
	shortID   [realityMaxShortIDLen]byte
}

func parseReality(entry config.ProxyEntry) (*realityConfig, error) {
	if entry.RealityOpts == nil {
		return nil, nil
	}

	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(entry.RealityOpts.PublicKey))
	if err != nil || len(raw) != 32 {
		return nil, fmt.Errorf("reality public-key must be 32 base64url bytes")
	}
	publicKey, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("reality public-key: %w", err)
	}

	var shortID [realityMaxShortIDLen]byte
	if text := strings.TrimSpace(entry.RealityOpts.ShortID); text != "" {
		// hex.Decode writes without a bounds check, so an oversized short id has
		// to be rejected before the destination slice is handed over.
		if len(text) > realityMaxShortIDLen*2 {
			return nil, fmt.Errorf("reality short-id must be at most 8 hex bytes")
		}
		n, err := hex.Decode(shortID[:], []byte(text))
		if err != nil {
			return nil, fmt.Errorf("reality short-id must be hex: %w", err)
		}
		if n > realityMaxShortIDLen {
			return nil, fmt.Errorf("reality short-id must be at most 8 hex bytes")
		}
	}

	return &realityConfig{publicKey: publicKey, shortID: shortID}, nil
}

// realityVerifier checks that the server proved possession of the auth key. A
// REALITY server signs the ephemeral public key with HMAC-SHA512 over the
// derived key, so a certificate that verifies is the only evidence the peer is
// the node and not a real website answering the borrowed ServerName.
type realityVerifier struct {
	authKey  []byte
	verified bool
}

func (v *realityVerifier) verifyConnection(state utls.ConnectionState) error {
	if len(state.PeerCertificates) == 0 {
		return fmt.Errorf("reality: server presented no certificate")
	}
	certificate := state.PeerCertificates[0]

	pub, ok := certificate.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil
	}
	mac := hmac.New(sha512.New, v.authKey)
	mac.Write(pub)
	if hmac.Equal(mac.Sum(nil), certificate.Signature) {
		v.verified = true
	}
	return nil
}

// realityHandshake performs the REALITY client handshake.
//
// REALITY authenticates the ClientHello itself: the session id carries an
// encrypted timestamp and the short id, and the X25519 share must be the one the
// server expects. That is why it cannot run on crypto/tls and always uses uTLS.
func (t *nodeTLS) realityHandshake(ctx context.Context, raw net.Conn) (net.Conn, error) {
	if t.reality == nil {
		return nil, fmt.Errorf("reality: missing configuration")
	}

	fingerprint := t.fingerprint
	if fingerprint == (utls.ClientHelloID{}) {
		fingerprint = utls.HelloChrome_Auto
	}

	// Rebuilding the ClientHello can fail transiently when the preset does not
	// produce an X25519 share; the upstream implementation retries too.
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		conn, err := t.realityAttempt(ctx, raw, fingerprint)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

func (t *nodeTLS) realityAttempt(ctx context.Context, raw net.Conn, fingerprint utls.ClientHelloID) (net.Conn, error) {
	verifier := &realityVerifier{}
	config := &utls.Config{
		Time:                   time.Now,
		ServerName:             t.config.ServerName,
		InsecureSkipVerify:     true,
		SessionTicketsDisabled: true,
		VerifyConnection:       verifier.verifyConnection,
	}

	conn := utls.UClient(raw, config, fingerprint)
	if err := conn.BuildHandshakeState(); err != nil {
		return nil, fmt.Errorf("reality: build client hello: %w", err)
	}
	// Older REALITY servers cannot parse the X25519MLKEM768 share that current
	// Chrome presets advertise, so the share is removed before the hello is
	// rebuilt.
	if err := removeMLKEMKeyShare(conn); err != nil {
		return nil, err
	}

	hello := conn.HandshakeState.Hello
	// Raw holds the handshake message without the record header: four bytes of
	// handshake header, two of version, thirty-two of random, one of session id
	// length. The session id therefore starts at 39.
	rawSessionID := hello.Raw[39 : 39+32]
	for index := range rawSessionID {
		rawSessionID[index] = 0
	}

	binary.BigEndian.PutUint64(hello.SessionId, uint64(time.Now().Unix()))
	copy(hello.SessionId[8:], t.reality.shortID[:])
	hello.SessionId[0] = 1
	hello.SessionId[1] = 8
	hello.SessionId[2] = 2

	keys := conn.HandshakeState.State13.KeyShareKeys
	if keys == nil || keys.Ecdhe == nil {
		return nil, fmt.Errorf("reality: preset produced no X25519 key share")
	}
	authKey, err := keys.Ecdhe.ECDH(t.reality.publicKey)
	if err != nil {
		return nil, fmt.Errorf("reality: derive auth key: %w", err)
	}
	if len(authKey) != 32 {
		return nil, fmt.Errorf("reality: auth key is %d bytes", len(authKey))
	}
	verifier.authKey = authKey

	if _, err := hkdf.New(sha256.New, authKey, hello.Random[:20], []byte("REALITY")).Read(authKey); err != nil {
		return nil, fmt.Errorf("reality: derive session id key: %w", err)
	}
	block, err := aes.NewCipher(authKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	aead.Seal(hello.SessionId[:0], hello.Random[20:], hello.SessionId[:16], hello.Raw)
	copy(hello.Raw[39:], hello.SessionId)

	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("reality: handshake: %w", err)
	}
	if !verifier.verified {
		return nil, fmt.Errorf("reality: server did not authenticate")
	}
	return conn, nil
}

// removeMLKEMKeyShare drops the post-quantum share and rebuilds the hello. The
// rebuild is what makes the removal visible in the wire bytes.
func removeMLKEMKeyShare(conn *utls.UConn) error {
	for _, extension := range conn.Extensions {
		if curves, ok := extension.(*utls.SupportedCurvesExtension); ok {
			curves.Curves = slices.DeleteFunc(curves.Curves, func(id utls.CurveID) bool {
				return id == utls.X25519MLKEM768
			})
		}
		if shares, ok := extension.(*utls.KeyShareExtension); ok {
			shares.KeyShares = slices.DeleteFunc(shares.KeyShares, func(share utls.KeyShare) bool {
				return share.Group == utls.X25519MLKEM768
			})
		}
	}
	if err := conn.BuildHandshakeState(); err != nil {
		return fmt.Errorf("reality: rebuild client hello: %w", err)
	}
	return nil
}
