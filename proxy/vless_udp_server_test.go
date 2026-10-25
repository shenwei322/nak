//go:build full

package proxy

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/metacubex/sing-vmess/vless"
	"github.com/metacubex/sing/common/buf"
	E "github.com/metacubex/sing/common/exceptions"
	"github.com/metacubex/sing/common/logger"
	M "github.com/metacubex/sing/common/metadata"
	N "github.com/metacubex/sing/common/network"

	"github.com/shenwei322/nak/config"
)

type discardLogger struct{}

func (discardLogger) Trace(...any) {}
func (discardLogger) Debug(...any) {}
func (discardLogger) Info(...any)  {}
func (discardLogger) Warn(...any)  {}
func (discardLogger) Error(...any) {}
func (discardLogger) Fatal(...any) {}
func (discardLogger) Panic(...any) {}

// recordingHandler is a vless server that records what it receives. It does not echo:
// the library's WritePacket expects a buffer with two bytes of header room, and a buffer
// returned by ReadPacket has none. Building one by hand would make this test assert its
// own construction instead of the dialer.
//
// What it does prove is the direction that was previously unverified: a real server
// implementation parsed the request header, accepted the UUID, decoded the target
// address, and read the payload intact. The client read path is covered by the type
// assertions in vless_udp_test.go.
type recordingHandler struct {
	messages chan []byte
	targets  chan string
}

func (h *recordingHandler) NewConnection(ctx context.Context, conn net.Conn, metadata M.Metadata) error {
	buffer := make([]byte, 4096)
	for {
		if _, err := conn.Read(buffer); err != nil {
			return nil
		}
	}
}

func (h *recordingHandler) NewPacketConnection(ctx context.Context, conn N.PacketConn, metadata M.Metadata) error {
	for {
		buffer := buf.New()
		source, err := conn.ReadPacket(buffer)
		if err != nil {
			buffer.Release()
			return nil
		}
		payload := make([]byte, len(buffer.Bytes()))
		copy(payload, buffer.Bytes())
		buffer.Release()

		// An empty datagram is a real event, not noise to filter out: it is a payload of
		// zero length that the peer has to interpret. Recording it is how the test below
		// counts them, which is the only way to tell "the header needs an empty write"
		// from "the handshake already happened and this is a stray packet".
		select {
		case h.messages <- payload:
			h.targets <- source.String()
		default:
		}
	}
}

func (h *recordingHandler) NewError(ctx context.Context, err error) {}

var _ E.Handler = (*recordingHandler)(nil)
var _ logger.Logger = discardLogger{}

func startVLESServer(t *testing.T, userUUID string) (string, *recordingHandler) {
	t.Helper()

	handler := &recordingHandler{
		messages: make(chan []byte, 4),
		targets:  make(chan string, 4),
	}
	service := vless.NewService[string](discardLogger{}, handler)
	service.UpdateUsers([]string{"test-user"}, []string{userUUID}, []string{""})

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
				_ = service.NewConnection(context.Background(), conn, M.Metadata{})
			}()
		}
	}()

	return listener.Addr().String(), handler
}

func TestVLESSExchangeUDPWithRealServer(t *testing.T) {
	const userUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"
	serverAddress, handler := startVLESServer(t, userUUID)

	host, portText, err := net.SplitHostPort(serverAddress)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer, err := newVLESSDialer(config.ProxyEntry{
		Name:   "vless-udp",
		Type:   "vless",
		Server: host,
		Port:   port,
		UUID:   userUUID,
	})
	require.NoError(t, err)

	udpDialer, ok := dialer.(UDPDialerTo)
	require.True(t, ok, "the vless dialer must carry per-target UDP")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	const destination = "127.0.0.1:53"
	conn, err := udpDialer.DialUDPTo(ctx, destination)
	require.NoError(t, err)
	defer conn.Close()

	payload := []byte("udp through vless")
	require.NoError(t, conn.WriteTo(payload, destination))

	// The first datagram is the empty one carrying the request header; the payload follows.
	select {
	case first := <-handler.messages:
		<-handler.targets
		require.Empty(t, first, "the first datagram carries the request header")

		select {
		case received := <-handler.messages:
			assert.Equal(t, string(payload), string(received),
				"the server read a different payload; the framing is wrong")
			assert.Equal(t, destination, <-handler.targets,
				"the server read a different destination; the request header is wrong")
		case <-time.After(5 * time.Second):
			t.Fatal("the payload never arrived behind the header datagram")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server received nothing; the request header or handshake is wrong")
	}
}
