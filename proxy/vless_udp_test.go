//go:build full

package proxy

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestVlessUDPRejectsInvalidDestination checks the guard before the write, because a
// vless tunnel is bound to one target: an empty or malformed address must not reach
// the library, where it would either panic or send to a zero destination.
func TestVlessUDPRejectsInvalidDestination(t *testing.T) {
	conn := &vlessUDPConn{}
	assert.Error(t, conn.WriteTo([]byte("payload"), ""))
	assert.Error(t, conn.WriteTo([]byte("payload"), "not a socks address"))
}

// TestVlessImplementsPerTargetDialer is a compile-time fact restated as a test so a
// refactor that drops DialUDPTo shows up here rather than as a node that silently
// stops carrying UDP.
func TestVlessImplementsPerTargetDialer(t *testing.T) {
	var dialer Dialer = &vlessDialer{}
	_, ok := dialer.(UDPDialerTo)
	assert.True(t, ok, "vless binds the destination into its request header, so it must use the per-target form")
}
