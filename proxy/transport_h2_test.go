package proxy

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// h2EchoServer answers with headers immediately, then echoes what it reads, so
// the dialer's RoundTrip can return before the caller has written anything.
func h2EchoServer(t *testing.T, size int) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		buffer := make([]byte, size)
		if _, err := io.ReadFull(r.Body, buffer); err != nil {
			return
		}
		_, _ = w.Write(buffer)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func serverEntry(t *testing.T, server *httptest.Server, network string) config.ProxyEntry {
	t.Helper()
	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return config.ProxyEntry{
		Server:         host,
		Port:           port,
		Network:        network,
		TLS:            true,
		ServerName:     "example.com",
		SkipCertVerify: true,
	}
}

// TestH2CarriesStream proves the h2 transport negotiates HTTP/2 through ALPN and
// carries bytes both ways. Without the ALPN fix for grpc this drops to http/1.1
// and NewClientConn fails, so the test is also the regression guard for that.
func TestH2CarriesStream(t *testing.T) {
	server := h2EchoServer(t, 4)
	entry := serverEntry(t, server, "h2")

	tlsClient, err := newNodeTLS(entry)
	require.NoError(t, err)
	require.Equal(t, []string{"h2"}, tlsClient.config.NextProtos)

	conn, err := dialH2(context.Background(), entry, tlsClient)
	require.NoError(t, err)
	defer conn.Close()

	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)
	echo := make([]byte, 4)
	_, err = io.ReadFull(conn, echo)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(echo))
}

// TestGunCarriesFrames proves the gun transport posts to the service path with
// the gRPC content type and that a payload survives the frame header.
func TestGunCarriesFrames(t *testing.T) {
	paths := make(chan string, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "application/grpc", r.Header.Get("Content-Type"))
		select {
		case paths <- r.URL.Path:
		default:
		}
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		header := make([]byte, 5)
		if _, err := io.ReadFull(r.Body, header); err != nil {
			return
		}
		payload := make([]byte, binary.BigEndian.Uint32(header[1:]))
		if _, err := io.ReadFull(r.Body, payload); err != nil {
			return
		}
		_, _ = w.Write(header)
		_, _ = w.Write(payload)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	entry := serverEntry(t, server, "grpc")
	entry.GrpcOpts = &config.GrpcOptions{ServiceName: "svc"}

	tlsClient, err := newNodeTLS(entry)
	require.NoError(t, err)
	require.Equal(t, []string{"h2"}, tlsClient.config.NextProtos, "grpc needs HTTP/2 through ALPN")

	conn, err := dialGun(context.Background(), entry, tlsClient)
	require.NoError(t, err)
	defer conn.Close()

	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)
	echo := make([]byte, 4)
	_, err = io.ReadFull(conn, echo)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(echo))
	assert.Equal(t, "/svc/Tun", <-paths)
}
