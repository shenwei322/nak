package control

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTrafficReportsListenerQuotas covers the gap that made quotas invisible: the
// kernel enforced a byte budget and the only way to learn it had been spent was to read
// the log line written at the moment of refusal. By then it is too late to plan.
func TestTrafficReportsListenerQuotas(t *testing.T) {
	server := newTestServer(t)
	server.SetListenerStats(func() []ListenerStats {
		return []ListenerStats{
			{Port: 7901, Used: 512, Limit: 1024, Rate: 2 * 1024 * 1024},
			{Port: 7902, Used: 0, Limit: 0},
		}
	})

	recorder := get(t, server, "/traffic")
	require.Equal(t, http.StatusOK, recorder.Code)

	var body struct {
		Up        int64 `json:"up"`
		Down      int64 `json:"down"`
		Listeners []struct {
			Port  int     `json:"port"`
			Used  int64   `json:"used"`
			Limit int64   `json:"limit"`
			Rate  float64 `json:"rate"`
		} `json:"listeners"`
	}
	require.NoError(t, decodeResponse(recorder, &body))

	require.Len(t, body.Listeners, 2)
	assert.Equal(t, 7901, body.Listeners[0].Port)
	assert.Equal(t, int64(512), body.Listeners[0].Used)
	assert.Equal(t, int64(1024), body.Listeners[0].Limit)

	// A listener without a quota reports zero for both, which is how a caller tells
	// "no budget" from "budget with nothing spent".
	assert.Equal(t, int64(0), body.Listeners[1].Limit)

	// The configured rate has to be visible for the same reason the quota is: a limit
	// nobody can read is a limit nobody can confirm is in effect. Zero means the listener
	// has none, matching how Limit reports "no budget".
	assert.Equal(t, float64(2*1024*1024), body.Listeners[0].Rate)
	assert.Equal(t, float64(0), body.Listeners[1].Rate,
		"a listener without a rate limit reports zero, not a missing field")
}

// TestTrafficWithoutListenerStatsOmitsTheKey keeps the response shape compatible for a
// controller built without listeners: a parser that does not know the field must not
// start receiving null in its place.
func TestTrafficWithoutListenerStatsOmitsTheKey(t *testing.T) {
	server := newTestServer(t)

	recorder := get(t, server, "/traffic")
	require.Equal(t, http.StatusOK, recorder.Code)

	var body map[string]any
	require.NoError(t, decodeResponse(recorder, &body))
	_, present := body["listeners"]
	assert.False(t, present, "the key must be absent rather than null")
	assert.Contains(t, body, "up")
}
