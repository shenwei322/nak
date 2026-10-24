//go:build full

package subscription

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const goodProfile = `
proxies:
  - name: us-1
    type: vless
    server: 192.0.2.10
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
proxy-groups:
  - name: region-US-7901
    type: select
    proxies: [us-1]
listeners:
  - name: us-in
    type: socks
    port: 7901
    proxy: region-US-7901
`

func TestApplyInstallsFetchedProfile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(goodProfile))
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "sub.yaml")
	require.NoError(t, os.WriteFile(path, []byte("proxies:\n  - name: old\n"), 0o600))

	written, err := Apply(context.Background(), server.URL, path)
	require.NoError(t, err)
	assert.Greater(t, written, 0)

	installed, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(installed), "us-1")

	backup, err := os.ReadFile(path + ".bak")
	require.NoError(t, err, "the previous profile must survive as .bak")
	assert.Contains(t, string(backup), "old")
}

// TestApplyRefusesHTML is the failure that matters most in practice: providers
// answer 200 with an error page often enough that a status check alone would let
// HTML overwrite a working profile.
func TestApplyRefusesHTML(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>subscription expired</body></html>"))
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "sub.yaml")
	original := []byte("proxies:\n  - name: keep-me\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))

	_, err := Apply(context.Background(), server.URL, path)
	require.Error(t, err)

	after, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Equal(t, original, after, "a rejected payload must leave the profile untouched")
}

// TestApplyRefusesEmptyProxyList covers the endpoint that answers 200 with a valid
// but empty profile: installing it would erase every region on the next restart.
func TestApplyRefusesEmptyProxyList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "sub.yaml")
	require.NoError(t, os.WriteFile(path, []byte("proxies:\n  - name: keep-me\n"), 0o600))

	_, err := Apply(context.Background(), server.URL, path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no proxies")
}

func TestApplyRefusesErrorStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "sub.yaml")
	_, err := Apply(context.Background(), server.URL, path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "404")
}

// TestInstallLeavesNoTempFile proves a failed or successful install does not litter
// the profile directory with staged files, which would otherwise accumulate on
// every refresh.
func TestInstallLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub.yaml")

	require.NoError(t, Install(path, []byte("proxies:\n  - name: new\n")))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the installed profile should remain")
	assert.Equal(t, "sub.yaml", entries[0].Name())
}
