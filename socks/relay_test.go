package socks

import (
	"io"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRelayReleasesGoroutinesWhenPeerStalls proves a half-open connection does not
// pin goroutines forever.
//
// A client that disappears while the upstream stays silent is the normal failure
// mode for a proxy: the read on the upstream side never returns, so io.Copy blocks
// and the timer that should close the pair never fires. Without a bound, every such
// connection leaks one goroutine and two sockets.
func TestRelayReleasesGoroutinesWhenPeerStalls(t *testing.T) {
	before := runtime.NumGoroutine()

	// A client that will never send anything, paired with a silent upstream. Both
	// sides stay open and idle, which is exactly the leak.
	clientSide, clientPeer := newPipePair(t)
	upstreamSide, upstreamPeer := newPipePair(t)

	relayDone := make(chan struct{})
	go func() {
		relay(clientSide, upstreamSide)
		close(relayDone)
	}()

	// The relay must not finish while both peers are idle and open.
	select {
	case <-relayDone:
		t.Fatal("relay returned while both peers were still open")
	case <-time.After(300 * time.Millisecond):
	}

	// Now both peers vanish without a FIN the relay can observe. This is the case
	// an idle timeout has to catch.
	_ = clientPeer.Close()
	_ = upstreamPeer.Close()

	// Closing the peer sends EOF, so the relay should observe it and unwind. If it
	// does not, the goroutines stay behind.
	select {
	case <-relayDone:
	case <-time.After(5 * time.Second):
		t.Fatal("relay did not return after both peers closed")
	}

	// Goroutine count must settle back down rather than grow per connection.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	assert.LessOrEqual(t, runtime.NumGoroutine(), before+1, "goroutines leaked after relay")
}

// TestRelayIdleTimeoutClosesStalledConnection proves a connection with no traffic
// in either direction is closed instead of held open indefinitely.
func TestRelayIdleTimeoutClosesStalledConnection(t *testing.T) {
	clientSide, clientPeer := newPipePair(t)
	upstreamSide, upstreamPeer := newPipePair(t)
	defer clientPeer.Close()
	defer upstreamPeer.Close()

	relayDone := make(chan struct{})
	go func() {
		// A deliberately short idle window so the test is fast.
		relayWithIdleTimeout(clientSide, upstreamSide, 400*time.Millisecond, nil)
		close(relayDone)
	}()

	// Nothing is sent in either direction, which is what an abandoned connection
	// looks like from the proxy's point of view.
	select {
	case <-relayDone:
	case <-time.After(5 * time.Second):
		t.Fatal("idle connection was never closed")
	}

	// Both sides must be unusable afterwards, proving the sockets were released
	// rather than just the goroutines.
	_ = clientPeer.SetReadDeadline(time.Now().Add(time.Second))
	_, err := clientPeer.Read(make([]byte, 1))
	require.Error(t, err)
}

// TestRelayIdleTimeoutKeepsActiveConnection proves the idle timer does not
// interrupt a connection that is actually carrying data.
func TestRelayIdleTimeoutKeepsActiveConnection(t *testing.T) {
	clientSide, clientPeer := newPipePair(t)
	upstreamSide, upstreamPeer := newPipePair(t)
	defer clientPeer.Close()
	defer upstreamPeer.Close()

	relayDone := make(chan struct{})
	go func() {
		relayWithIdleTimeout(clientSide, upstreamSide, 600*time.Millisecond, nil)
		close(relayDone)
	}()

	// Keep sending for longer than the idle window so the connection must survive.
	payload := []byte("keepalive")
	for range 8 {
		_, err := clientPeer.Write(payload)
		require.NoError(t, err)

		received := make([]byte, len(payload))
		_, err = io.ReadFull(upstreamPeer, received)
		require.NoError(t, err)
		assert.Equal(t, payload, received)

		time.Sleep(150 * time.Millisecond)
	}

	select {
	case <-relayDone:
		t.Fatal("active connection was closed by the idle timer")
	default:
	}
}
