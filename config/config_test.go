package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	second = time.Second
	minute = time.Minute
)

func writeProfile(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "sub.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// TestLoadRejectsGroupReferencingUnknownProxy turns a typo into a startup error
// instead of a dial failure discovered under load.
func TestLoadRejectsGroupReferencingUnknownProxy(t *testing.T) {
	path := writeProfile(t, `
proxies:
  - {name: a, type: socks5, server: 203.0.113.1, port: 1080}
proxy-groups:
  - {name: region-US-7901, type: url-test, proxies: [a, ghost]}
`)

	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ghost")
}

// TestLoadRejectsListenerReferencingUnknownGroup catches a listener wired to a
// group that does not exist.
func TestLoadRejectsListenerReferencingUnknownGroup(t *testing.T) {
	path := writeProfile(t, `
proxies:
  - {name: a, type: socks5, server: 203.0.113.1, port: 1080}
listeners:
  - {name: in-us, type: socks, port: 7901, proxy: missing-group}
`)

	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing-group")
}

// TestLoadRejectsProfileWithoutProxies keeps an empty subscription from starting
// a kernel that forwards nothing.
func TestLoadRejectsProfileWithoutProxies(t *testing.T) {
	path := writeProfile(t, "proxies: []\n")
	_, err := Load(path)
	require.Error(t, err)
}

// TestLoadAcceptsNodeNamesWithEmoji proves the parser handles the provider's real
// naming, which includes flag emoji and parentheses.
func TestLoadAcceptsNodeNamesWithEmoji(t *testing.T) {
	path := writeProfile(t, `
proxies:
  - {name: "🇺🇸西美-E(通用)", type: socks5, server: 203.0.113.1, port: 1080}
proxy-groups:
  - {name: region-US-7901, type: url-test, proxies: ["🇺🇸西美-E(通用)"]}
`)

	profile, err := Load(path)
	require.NoError(t, err)
	require.Len(t, profile.Proxies, 1)
	assert.Equal(t, "🇺🇸西美-E(通用)", profile.Proxies[0].Name)
}

// TestSettingsHonorsGroupInterval proves a group's own cadence wins, so an
// operator can tune one region without touching the rest.
func TestSettingsHonorsGroupInterval(t *testing.T) {
	profile := &Profile{
		LogLevel: "warning",
		ProxyGroups: []ProxyGroup{
			{Name: "region-US-7901", Interval: 600, Tolerance: 50},
		},
	}

	settings := profile.Settings()
	assert.Equal(t, 600*second, settings.HealthCheckInterval)
	assert.Equal(t, 50, settings.HealthCheckToleranceMs)
	assert.Equal(t, "WARN", settings.LogLevel.String())
}

// TestSettingsDefaultsSuitSmallHost checks the fallbacks are conservative, since a
// short interval is what made the original kernel expensive.
func TestSettingsDefaultsSuitSmallHost(t *testing.T) {
	settings := (&Profile{}).Settings()
	assert.GreaterOrEqual(t, settings.HealthCheckInterval, 10*minute)
	assert.Positive(t, settings.DialTimeout)
}

// TestParseLogLevelMapsProviderSpellings covers the spellings a profile may use.
func TestParseLogLevelMapsProviderSpellings(t *testing.T) {
	cases := map[string]string{
		"debug":    "DEBUG",
		"info":     "INFO",
		"warning":  "WARN",
		"warn":     "WARN",
		"error":    "ERROR",
		"silent":   "ERROR",
		"":         "INFO",
		"nonsense": "INFO",
	}
	for input, want := range cases {
		assert.Equal(t, want, parseLogLevel(input).String(), "input %q", input)
	}
}
