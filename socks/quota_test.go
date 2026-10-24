package socks

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBytes(t *testing.T) {
	cases := []struct {
		spec     string
		expected float64
		wantErr  bool
	}{
		{spec: "", expected: 0},
		{spec: "1024", expected: 1024},
		{spec: "512K", expected: 512 * 1024},
		{spec: "10M", expected: 10 * 1024 * 1024},
		{spec: "1G", expected: 1024 * 1024 * 1024},
		{spec: "50g", expected: 50 * 1024 * 1024 * 1024},
		{spec: " 2m ", expected: 2 * 1024 * 1024},
		{spec: "0", wantErr: true},
		{spec: "-5M", wantErr: true},
		{spec: "fast", wantErr: true},
		{spec: "M", wantErr: true},
	}

	for _, tc := range cases {
		got, err := ParseBytes(tc.spec)
		if tc.wantErr {
			assert.Error(t, err, "spec %q must be rejected", tc.spec)
			continue
		}
		require.NoError(t, err, "spec %q", tc.spec)
		assert.InDelta(t, tc.expected, got, 0.01, "spec %q", tc.spec)
	}
}

// TestQuotaIsUnlimitedByDefault keeps the common case free: a listener that never
// mentions a quota must not start refusing connections at zero bytes.
func TestQuotaIsUnlimitedByDefault(t *testing.T) {
	var missing *Quota
	assert.False(t, missing.Exceeded())
	assert.Equal(t, int64(0), missing.Used())

	server := &Server{}
	assert.Nil(t, server.limit(nil), "no budget means the connection is returned untouched")
}

func TestQuotaExceededAfterSpending(t *testing.T) {
	quota := NewQuota(100)
	assert.False(t, quota.Exceeded())

	quota.add(60)
	assert.False(t, quota.Exceeded())

	quota.add(40)
	assert.True(t, quota.Exceeded(), "spending the whole budget must stop new connections")
	assert.Equal(t, int64(100), quota.Used())
}

// TestQuotaCountsBothDirections pins the accounting rule: a quota of 100 bytes means
// 100 bytes through the port, not 100 each way.
func TestQuotaCountsBothDirections(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()

	quota := NewQuota(20)
	wrapped := newLimitedConn(client, nil, quota)

	go func() {
		buffer := make([]byte, 32)
		_, _ = peer.Read(buffer)
		_, _ = peer.Write(buffer[:8])
	}()

	_, err := wrapped.Write(make([]byte, 8))
	require.NoError(t, err)

	buffer := make([]byte, 8)
	_, err = wrapped.Read(buffer)
	require.NoError(t, err)

	assert.Equal(t, int64(16), quota.Used(), "write and read must both count against the same budget")
	assert.False(t, quota.Exceeded())
}
