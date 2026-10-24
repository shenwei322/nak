package socks

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRateLimit(t *testing.T) {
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
		{spec: " 2m ", expected: 2 * 1024 * 1024},
		{spec: "1.5M", expected: 1.5 * 1024 * 1024},
		{spec: "0", wantErr: true},
		{spec: "-5M", wantErr: true},
		{spec: "fast", wantErr: true},
		{spec: "M", wantErr: true},
	}

	for _, tc := range cases {
		got, err := ParseRateLimit(tc.spec)
		if tc.wantErr {
			assert.Error(t, err, "spec %q must be rejected", tc.spec)
			continue
		}
		require.NoError(t, err, "spec %q", tc.spec)
		assert.InDelta(t, tc.expected, got, 0.01, "spec %q", tc.spec)
	}
}

// TestLimiterPacesThroughput proves the budget is enforced rather than recorded: a
// quarter-megabyte at 256 KB/s cannot finish in well under a second, and the burst
// is only a tenth of a second. It measures the limiter directly, because routing
// the bytes through net.Pipe would test pipe semantics as much as pacing.
func TestLimiterPacesThroughput(t *testing.T) {
	limiter := NewLimiter(256 * 1024)

	start := time.Now()
	require.NoError(t, limiter.wait(context.Background(), 256*1024))
	elapsed := time.Since(start)

	assert.GreaterOrEqual(t, elapsed, 500*time.Millisecond,
		"256 KB at 256 KB/s must take at least half a second, took %s", elapsed)
}

// TestLimiterIsOffByDefault keeps the no-limit path free: a listener that never
// mentions rate-limit must not pay for a timer per read.
func TestLimiterIsOffByDefault(t *testing.T) {
	server := &Server{}
	assert.Nil(t, server.limit(nil), "no rate limit means the connection is returned untouched")

	server.SetRateLimit(1024)
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	assert.NotNil(t, server.limit(client))
}
