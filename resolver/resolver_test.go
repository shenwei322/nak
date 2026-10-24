//go:build full

package resolver

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func stub(ips []net.IP, err error, calls *int) *Resolver {
	instance := New(nil)
	instance.lookup = func(_ context.Context, _ string) ([]net.IP, error) {
		if calls != nil {
			*calls++
		}
		return ips, err
	}
	return instance
}

func TestLookupCachesAnswers(t *testing.T) {
	calls := 0
	instance := stub([]net.IP{net.ParseIP("203.0.113.9")}, nil, &calls)

	first := instance.LookupIP("api.example.com")
	second := instance.LookupIP("api.example.com")

	assert.Len(t, first, 1)
	assert.Equal(t, first, second)
	assert.Equal(t, 1, calls, "a cached answer must not go back to the network")
	assert.Equal(t, 1, instance.Len())
}

func TestLookupDoesNotCacheFailures(t *testing.T) {
	calls := 0
	instance := stub(nil, errors.New("servfail"), &calls)

	assert.Nil(t, instance.LookupIP("api.example.com"))
	assert.Nil(t, instance.LookupIP("api.example.com"))

	assert.Equal(t, 2, calls, "a transient failure must not stick for the TTL")
	assert.Equal(t, 0, instance.Len())
}

func TestLookupExpires(t *testing.T) {
	calls := 0
	instance := stub([]net.IP{net.ParseIP("203.0.113.9")}, nil, &calls)

	instance.LookupIP("api.example.com")
	instance.mu.Lock()
	instance.cache["api.example.com"] = entry{
		ips:     []net.IP{net.ParseIP("203.0.113.9")},
		expires: time.Now().Add(-time.Second),
	}
	instance.mu.Unlock()

	instance.LookupIP("api.example.com")
	assert.Equal(t, 2, calls, "an expired entry must be looked up again")
}

func TestCacheIsBounded(t *testing.T) {
	instance := stub([]net.IP{net.ParseIP("203.0.113.9")}, nil, nil)

	instance.mu.Lock()
	instance.cache = make(map[string]entry, cacheEntries)
	for i := 0; i < cacheEntries; i++ {
		instance.cache[string(rune('a'+i%26))+string(rune('a'+i/26))] = entry{expires: time.Now().Add(time.Hour)}
	}
	instance.mu.Unlock()

	instance.LookupIP("overflow.example.com")
	assert.LessOrEqual(t, instance.Len(), cacheEntries, "the cache must not grow past its bound")
}
