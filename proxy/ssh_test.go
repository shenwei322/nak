//go:build full

package proxy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/shenwei322/nak/config"
)

// startEcho answers every byte it receives. Using it as the channel target means a
// successful round trip proves the whole path: ssh handshake, direct-tcpip channel,
// and the relay this dialer hands back.
func startEcho(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener.Addr().String()
}

type directTCPIPPayload struct {
	Host       string
	Port       uint32
	OriginHost string
	OriginPort uint32
}

// startSSHServer accepts one password and serves direct-tcpip channels. It is a
// deliberately small server: enough of the protocol that a kernel bug shows up as a
// failed round trip rather than as a handshake this test also got wrong.
func startSSHServer(t *testing.T, user, password string) string {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(privateKey)
	require.NoError(t, err)

	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(metadata ssh.ConnMetadata, offered []byte) (*ssh.Permissions, error) {
			if metadata.User() == user && string(offered) == password {
				return nil, nil
			}
			return nil, io.EOF
		},
	}
	serverConfig.AddHostKey(signer)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go serveSSHConn(conn, serverConfig)
		}
	}()

	return listener.Addr().String()
}

func serveSSHConn(conn net.Conn, serverConfig *ssh.ServerConfig) {
	serverConn, channels, requests, err := ssh.NewServerConn(conn, serverConfig)
	if err != nil {
		conn.Close()
		return
	}
	defer serverConn.Close()
	go ssh.DiscardRequests(requests)

	for newChannel := range channels {
		if newChannel.ChannelType() != "direct-tcpip" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "only direct-tcpip is served")
			continue
		}

		var payload directTCPIPPayload
		if err := ssh.Unmarshal(newChannel.ExtraData(), &payload); err != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, "bad payload")
			continue
		}

		target, dialErr := net.Dial("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port))))
		if dialErr != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, dialErr.Error())
			continue
		}

		channel, channelRequests, acceptErr := newChannel.Accept()
		if acceptErr != nil {
			target.Close()
			continue
		}
		go ssh.DiscardRequests(channelRequests)
		go func() {
			defer channel.Close()
			defer target.Close()
			_, _ = io.Copy(target, channel)
		}()
		go func() {
			defer channel.Close()
			defer target.Close()
			_, _ = io.Copy(channel, target)
		}()
	}
}

func TestSSHForwardsThroughDirectTCPIP(t *testing.T) {
	echoAddress := startEcho(t)
	sshAddress := startSSHServer(t, "tester", "secret")

	host, portText, err := net.SplitHostPort(sshAddress)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newSSHDialer(config.ProxyEntry{
		Name:     "ssh-test",
		Type:     "ssh",
		Server:   host,
		Port:     port,
		Username: "tester",
		Password: "secret",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := dialer.DialContext(ctx, echoAddress)
	require.NoError(t, err)
	defer conn.Close()

	_, err = conn.Write([]byte("through ssh"))
	require.NoError(t, err)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply := make([]byte, 32)
	n, err := conn.Read(reply)
	require.NoError(t, err)
	assert.Equal(t, "through ssh", string(reply[:n]))
}

// TestSSHRejectsWrongPassword is the failure that matters operationally: a node with
// stale credentials must fail loudly at dial time, not hand back a connection that
// cannot carry anything.
func TestSSHRejectsWrongPassword(t *testing.T) {
	sshAddress := startSSHServer(t, "tester", "secret")
	host, portText, err := net.SplitHostPort(sshAddress)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newSSHDialer(config.ProxyEntry{
		Name:     "ssh-bad",
		Type:     "ssh",
		Server:   host,
		Port:     port,
		Username: "tester",
		Password: "wrong",
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err = dialer.DialContext(ctx, "127.0.0.1:1")
	require.Error(t, err)
}

func TestSSHNeedsCredentials(t *testing.T) {
	_, err := newSSHDialer(config.ProxyEntry{
		Name:     "ssh-empty",
		Type:     "ssh",
		Server:   "127.0.0.1",
		Port:     22,
		Username: "tester",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "password or private-key")
}
