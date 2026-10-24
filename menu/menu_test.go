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

const fixture = `mixed-port: 7890
external-controller: '127.0.0.1:9091'
log-level: info

# A comment the provider wrote. It must survive an edit.
proxies:
  - {name: node-a, type: vless, server: a.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111, tls: true, network: ws}
  - {name: node-b, type: tuic, server: b.example.com, port: 443, uuid: 22222222-2222-2222-2222-222222222222, password: pw}

proxy-groups:
  - name: region-US-7901
    type: url-test
    proxies: [node-a, node-b]
  - name: region-JP-7902
    type: url-test
    proxies: [node-b]

listeners:
  - {name: in-us, type: socks, port: 7901, listen: 0.0.0.0, proxy: region-US-7901}
  - {name: in-jp, type: socks, port: 7902, listen: 0.0.0.0, proxy: region-JP-7902}

rules:
  - DOMAIN-SUFFIX,example.com,DIRECT
dns:
  enable: true
`

// writeFixture creates a profile in a temporary directory.
func writeFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub.yaml")
	require.NoError(t, os.WriteFile(path, []byte(fixture), 0o600))
	return path
}

// TestSetListenerPortRenamesGroup is the coupling that matters: the group name
// carries the port, and a gateway reads that name back. Leaving them out of step
// would point a gateway at the wrong listener.
func TestSetListenerPortRenamesGroup(t *testing.T) {
	path := writeFixture(t)
	doc, err := openProfile(path)
	require.NoError(t, err)

	require.NoError(t, doc.setListenerPort(0, 8901))

	entries := doc.listeners()
	require.Len(t, entries, 2)
	assert.Equal(t, 8901, entries[0].Port)
	assert.Equal(t, "region-US-8901", entries[0].Proxy, "the group name must follow the port")
	assert.Equal(t, 7902, entries[1].Port, "an unrelated listener must not move")
}

// TestSavePreservesUnknownSections guards against the failure mode that would make
// this feature destructive: the profile carries rules, DNS, and keys this kernel
// never reads, and an edit must not delete them.
func TestSavePreservesUnknownSections(t *testing.T) {
	path := writeFixture(t)
	doc, err := openProfile(path)
	require.NoError(t, err)

	require.NoError(t, doc.setListenerPort(0, 8901))
	require.NoError(t, doc.save())

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(saved)

	assert.Contains(t, text, "mixed-port: 7890", "an unread top-level key must survive")
	assert.Contains(t, text, "DOMAIN-SUFFIX,example.com,DIRECT", "rules must survive")
	assert.Contains(t, text, "enable: true", "dns must survive")
	assert.Contains(t, text, "A comment the provider wrote", "comments must survive")
	assert.Contains(t, text, "region-US-8901")
	assert.NotContains(t, text, "region-US-7901")
}

// TestSaveWritesBackup is the escape hatch: the file is provider-generated, so an
// edit must leave the previous contents recoverable.
func TestSaveWritesBackup(t *testing.T) {
	path := writeFixture(t)
	doc, err := openProfile(path)
	require.NoError(t, err)

	require.NoError(t, doc.setListenerPort(0, 8901))
	require.NoError(t, doc.save())

	backup, err := os.ReadFile(path + ".bak")
	require.NoError(t, err, "a backup must be written")
	assert.Equal(t, fixture, string(backup), "the backup must hold the original bytes")
}

// TestSetListenerPortRejectsUnknownIndex keeps a bad selection from silently doing
// nothing while reporting success.
func TestSetListenerPortRejectsUnknownIndex(t *testing.T) {
	path := writeFixture(t)
	doc, err := openProfile(path)
	require.NoError(t, err)

	require.Error(t, doc.setListenerPort(9, 8901))
	require.Error(t, doc.setListenerPort(-1, 8901))
}

// TestSetControllerAndSecret covers the two scalar settings the menu edits.
func TestSetControllerAndSecret(t *testing.T) {
	path := writeFixture(t)
	doc, err := openProfile(path)
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:9091", doc.controller())
	assert.Empty(t, doc.secret())

	doc.setController("0.0.0.0:9091")
	doc.setSecret("s3cret")
	require.NoError(t, doc.save())

	reopened, err := openProfile(path)
	require.NoError(t, err)
	assert.Equal(t, "0.0.0.0:9091", reopened.controller())
	assert.Equal(t, "s3cret", reopened.secret())
}

// TestRegionsOfReportsMembership backs the detail view: knowing a node is in two
// regions is what tells a user the blast radius of removing it.
func TestRegionsOfReportsMembership(t *testing.T) {
	path := writeFixture(t)
	doc, err := openProfile(path)
	require.NoError(t, err)

	assert.Equal(t, []string{"US"}, doc.regionsOf("node-a"))
	assert.Equal(t, []string{"US", "JP"}, doc.regionsOf("node-b"))
	assert.Empty(t, doc.regionsOf("missing"))
}

// TestRegionLabelStripsOnlyThePort keeps a label that merely ends in digits intact.
func TestRegionLabelStripsOnlyThePort(t *testing.T) {
	assert.Equal(t, "US", regionLabel("region-US-7901"))
	assert.Equal(t, "HK-2", regionLabel("region-HK-2-7903"))
	assert.Equal(t, "plain", regionLabel("plain"))
}

// TestMenuEditsThroughThePrompt drives the console the way a user does, which is
// the only way to know the numbered flow actually reaches the editor.
func TestMenuEditsThroughThePrompt(t *testing.T) {
	path := writeFixture(t)

	var screen bytes.Buffer
	// Choose option 1, listener 1, port 8901, then quit.
	input := strings.NewReader("1\n1\n8901\n0\n")

	err := Run(Options{
		ConfigPath: path,
		Version:    "nak/test",
		In:         input,
		Out:        &screen,
	})
	require.NoError(t, err)

	doc, err := openProfile(path)
	require.NoError(t, err)
	entries := doc.listeners()
	assert.Equal(t, 8901, entries[0].Port)
	assert.Equal(t, "region-US-8901", entries[0].Proxy)

	assert.Contains(t, screen.String(), "nak — Narrow AI Kernel")
	assert.Contains(t, screen.String(), "端口已改为 8901")
}

// TestMenuRejectsBadInputWithoutQuitting keeps a typo from ending the session.
func TestMenuRejectsBadInputWithoutQuitting(t *testing.T) {
	path := writeFixture(t)

	var screen bytes.Buffer
	// An invalid option, then an out-of-range listener, then quit.
	input := strings.NewReader("9\n1\n99\n0\n")

	err := Run(Options{ConfigPath: path, Version: "nak/test", In: input, Out: &screen})
	require.NoError(t, err)

	output := screen.String()
	assert.Contains(t, output, "无效选项")
	assert.Contains(t, output, "序号无效")

	doc, err := openProfile(path)
	require.NoError(t, err)
	assert.Equal(t, 7901, doc.listeners()[0].Port, "a rejected edit must not change the file")
}

// TestMenuRefusesPortCollision stops two listeners from claiming one port, which
// would make the kernel fail to bind on start.
func TestMenuRefusesPortCollision(t *testing.T) {
	path := writeFixture(t)

	var screen bytes.Buffer
	input := strings.NewReader("1\n1\n7902\n0\n")

	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: input, Out: &screen}))
	assert.Contains(t, screen.String(), "已被")

	doc, err := openProfile(path)
	require.NoError(t, err)
	assert.Equal(t, 7901, doc.listeners()[0].Port)
}
