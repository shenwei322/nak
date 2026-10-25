//go:build !full

package socks

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestServeAsFallsBackToSOCKS5AndWarns pins the lite behaviour ADR-012 promises: a listener
// asking for a full-only inbound is served SOCKS5 with a warning, not refused and not
// silently. An operator who wrote type: mixed would otherwise see a client hang.
func TestServeAsFallsBackToSOCKS5AndWarns(t *testing.T) {
	for _, mode := range []string{ModeHTTP, ModeMixed} {
		t.Run(mode, func(t *testing.T) {
			var logged bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)

			server := NewServer(regionEndpointForTest(), nil, logger, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = server.ServeAs(ctx, listener, mode)
			}()

			// Prove it is actually serving SOCKS5 rather than merely accepting.
			conn, err := net.Dial("tcp", listener.Addr().String())
			require.NoError(t, err)
			_, err = conn.Write([]byte{0x05, 0x01, 0x00})
			require.NoError(t, err)

			reply := make([]byte, 2)
			_, err = conn.Read(reply)
			require.NoError(t, err)
			assert.Equal(t, []byte{0x05, 0x00}, reply, "the listener has to speak SOCKS5")
			_ = conn.Close()

			cancel()
			<-done

			assert.Contains(t, logged.String(), "listener type needs the full build")
			assert.Contains(t, logged.String(), mode)
		})
	}
}

// TestServeAsAcceptsSOCKS5Quietly keeps the default path free of warnings.
func TestServeAsAcceptsSOCKS5Quietly(t *testing.T) {
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	server := NewServer(regionEndpointForTest(), nil, logger, 0)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = server.ServeAs(ctx, listener, ModeSocks) }()
	cancel()

	assert.NotContains(t, logged.String(), "needs the full build",
		"a SOCKS5 listener must not warn about anything")
}
