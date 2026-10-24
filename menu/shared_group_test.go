package menu

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSharedGroupIsRefusedRatherThanRenamed covers a coupling the port editor
// would otherwise break: two listeners may point at the same proxy group, and the
// group name can only carry one port. Renaming it for one listener would leave the
// other pointing at a name that no longer exists, which the kernel rejects at
// startup — a service that will not come up, caused by a menu edit.
//
// Refusing is the honest outcome: the fix is to split the group, which is a
// decision the user has to make, not something the menu should guess.
func TestSharedGroupIsRefusedRatherThanRenamed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `proxies:
  - {name: node-a, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a]
listeners:
  - {name: a, type: socks, port: 7901, proxy: region-US-7901}
  - {name: b, type: socks, port: 7902, proxy: region-US-7901}
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("1\n1\n8901\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "被 2 个监听共用", "a shared group must be reported")

	doc, err := openProfile(path)
	require.NoError(t, err)

	// The refusal must leave the file untouched: no port change, no dangling name.
	entries := doc.listeners()
	assert.Equal(t, 7901, entries[0].Port, "a refused edit must not change the port")
	assert.Equal(t, "region-US-7901", entries[0].Proxy)
	assert.Equal(t, "region-US-7901", entries[1].Proxy)

	names := doc.groupNames()
	for _, entry := range entries {
		assert.Contains(t, names, entry.Proxy, "listener %s must still name an existing group", entry.Name)
	}
}

// TestSoleListenerRenameStillWorks keeps the refusal from being over-broad: the
// normal one-listener-per-group case must still rename.
func TestSoleListenerRenameStillWorks(t *testing.T) {
	path := writeFixture(t)

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("1\n1\n8901\n0\n"), Out: &screen}))

	doc, err := openProfile(path)
	require.NoError(t, err)

	entries := doc.listeners()
	assert.Equal(t, 8901, entries[0].Port)
	assert.Equal(t, "region-US-8901", entries[0].Proxy)

	names := doc.groupNames()
	for _, entry := range entries {
		assert.Contains(t, names, entry.Proxy, "every listener must name an existing group")
	}
}
