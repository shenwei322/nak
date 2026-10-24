//go:build full

package proxy

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shenwei322/nak/config"
)

// TestNodeTLSDisableSNIOmitsServerName reads the ClientHello at the server. A
// node configured with disable-sni must still verify the certificate against
// `servername`, but must not put that name on the wire.
func TestNodeTLSDisableSNIOmitsServerName(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			select {
			case seen <- hello.ServerName:
			default:
			}
			return nil, nil
		},
	}
	server.StartTLS()
	defer server.Close()

	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	tlsClient, err := newNodeTLS(config.ProxyEntry{
		Server:         host,
		Port:           port,
		TLS:            true,
		ServerName:     "example.com",
		DisableSNI:     true,
		SkipCertVerify: true,
	})
	require.NoError(t, err)
	require.NotNil(t, tlsClient)

	raw, err := net.Dial("tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	conn, err := tlsClient.handshake(context.Background(), raw)
	require.NoError(t, err)
	defer conn.Close()

	assert.Equal(t, "", <-seen, "disable-sni must leave the server name off the wire")
}

// TestNodeTLSKeepsSNIWhenNotDisabled is the control: the same profile without
// the flag must still send the name, otherwise the test above could pass for the
// wrong reason.
func TestNodeTLSKeepsSNIWhenNotDisabled(t *testing.T) {
	seen := make(chan string, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			select {
			case seen <- hello.ServerName:
			default:
			}
			return nil, nil
		},
	}
	server.StartTLS()
	defer server.Close()

	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	tlsClient, err := newNodeTLS(config.ProxyEntry{
		Server:         host,
		Port:           port,
		TLS:            true,
		ServerName:     "example.com",
		SkipCertVerify: true,
	})
	require.NoError(t, err)

	raw, err := net.Dial("tcp", server.Listener.Addr().String())
	require.NoError(t, err)
	conn, err := tlsClient.handshake(context.Background(), raw)
	require.NoError(t, err)
	defer conn.Close()

	assert.Equal(t, "example.com", <-seen)
}
