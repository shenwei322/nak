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

// These tests lock in fixes for defects the probes found. Each one failed before
// the fix, so they are regression guards rather than coverage padding.

// TestControllerEmptyAnswerCancelsAndDashDisables covers the contradiction where a
// prompt offered "empty to disable" and then treated empty as a cancel.
func TestControllerEmptyAnswerCancelsAndDashDisables(t *testing.T) {
	path := writeFixture(t)

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("2\n\n0\n"), Out: &screen}))

	doc, err := openProfile(path)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:9091", doc.controller(), "an empty answer must leave the setting alone")
	assert.Contains(t, screen.String(), "输入 - 表示禁用", "the prompt must name the real clear gesture")

	// The documented clear gesture must actually clear.
	screen.Reset()
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("2\n-\n0\n"), Out: &screen}))

	doc, err = openProfile(path)
	require.NoError(t, err)
	assert.Empty(t, doc.controller(), "- must disable the controller")
	assert.Contains(t, screen.String(), "已禁用")
}

// TestControllerRejectsInvalidAddress is the defect that would have produced a
// daemon that could not start, discovered only at restart time.
func TestControllerRejectsInvalidAddress(t *testing.T) {
	path := writeFixture(t)

	cases := []string{"not-an-address", "127.0.0.1", ":9091", "127.0.0.1:0", "127.0.0.1:70000", "example.com:9091"}
	for _, value := range cases {
		var screen bytes.Buffer
		input := strings.NewReader("2\n" + value + "\n0\n")
		require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: input, Out: &screen}))

		doc, err := openProfile(path)
		require.NoError(t, err)
		assert.Equal(t, "127.0.0.1:9091", doc.controller(), "invalid address %q must be refused", value)
	}
}

// TestControllerAcceptsValidAddresses keeps the validation from being too strict:
// the two shapes a deployment actually uses must pass.
func TestControllerAcceptsValidAddresses(t *testing.T) {
	for _, value := range []string{"127.0.0.1:9091", "0.0.0.0:9091", "localhost:9091", "[::1]:9091"} {
		path := writeFixture(t)
		var screen bytes.Buffer
		require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("2\n" + value + "\n0\n"), Out: &screen}))

		doc, err := openProfile(path)
		require.NoError(t, err)
		assert.Equal(t, value, doc.controller(), "address %q should be accepted", value)
	}
}

// TestPublicBindWithoutSecretWarns is the one combination the kernel refuses to
// start with, so the menu must not let it pass silently.
func TestPublicBindWithoutSecretWarns(t *testing.T) {
	path := writeFixture(t)

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("2\n0.0.0.0:9091\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "否则内核会拒绝启动")
}

// TestEverySaveMentionsRestart is the usability gap: an edit writes the file, but
// a running kernel already read it, so success without a restart hint invites the
// user to believe the change is live.
func TestEverySaveMentionsRestart(t *testing.T) {
	cases := map[string]string{
		"port":       "1\n1\n8901\n0\n",
		"controller": "2\n127.0.0.1:9999\n0\n",
		"secret":     "3\nabc123\n0\n",
	}
	for name, input := range cases {
		path := writeFixture(t)
		var screen bytes.Buffer
		require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader(input), Out: &screen}))
		assert.Contains(t, screen.String(), "systemctl restart nak", "%s edit should say a restart is needed", name)
	}
}

// TestValidateReportsProblems proves the replaced menu item does real work instead
// of claiming a save that already happened.
func TestValidateReportsProblems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `external-controller: '0.0.0.0:9091'
proxies:
  - {name: node-a, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a]
  - name: region-JP-7901
    proxies: [node-a]
listeners:
  - {name: a, type: socks, port: 7901, proxy: region-US-7901}
  - {name: b, type: socks, port: 7901, proxy: region-JP-7901}
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("5\n\n0\n"), Out: &screen}))

	output := screen.String()
	assert.Contains(t, output, "同时占用", "a duplicate port must be reported")
	assert.Contains(t, output, "没有写入密钥", "an open public bind must be reported")
}

// TestValidatePassesOnCleanProfile keeps the check from crying wolf, which would
// train the user to ignore it.
func TestValidatePassesOnCleanProfile(t *testing.T) {
	path := writeFixture(t)
	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("5\n\n0\n"), Out: &screen}))
	assert.Contains(t, screen.String(), "未发现问题")
}

// TestPortCollisionIsDetectedWithDuplicateNames is the check that a name-based
// comparison missed: two listeners may share a name, and the port is what collides.
func TestPortCollisionIsDetectedWithDuplicateNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `proxies:
  - {name: node-a, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a]
  - name: region-JP-7902
    proxies: [node-a]
listeners:
  - {name: same, type: socks, port: 7901, proxy: region-US-7901}
  - {name: same, type: socks, port: 7902, proxy: region-JP-7902}
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("1\n1\n7902\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "已被", "the collision must be refused even when names match")

	doc, err := openProfile(path)
	require.NoError(t, err)
	assert.Equal(t, 7901, doc.listeners()[0].Port, "a refused edit must not change the file")
}

// TestMissingProfileMidSessionKeepsMenuUsable covers a subscription refresh or an
// editor replacing the file while the menu is open. Ending the session there would
// lose the user's place for a transient absence.
func TestMissingProfileMidSessionKeepsMenuUsable(t *testing.T) {
	path := writeFixture(t)

	reader := &removingReader{
		steps:  []string{"9\n", "9\n", "0\n"},
		remove: func() { _ = os.Remove(path) },
	}

	var screen bytes.Buffer
	err := Run(Options{ConfigPath: path, Version: "nak/test", In: reader, Out: &screen})
	require.NoError(t, err, "a missing profile must not end the session")

	output := screen.String()
	assert.Contains(t, output, "配置文件暂时无法读取")
	// The menu must still draw after the removal, so the user can keep going.
	assert.Greater(t, strings.Count(output, "Narrow AI Kernel"), 1)
}

// TestMissingProfileAtStartupFails keeps a genuinely unusable invocation from
// showing a menu over nothing.
func TestMissingProfileAtStartupFails(t *testing.T) {
	var screen bytes.Buffer
	err := Run(Options{
		ConfigPath: filepath.Join(t.TempDir(), "absent.yaml"),
		Version:    "nak/test",
		In:         strings.NewReader("0\n"),
		Out:        &screen,
	})
	require.Error(t, err)
}

// removingReader yields scripted lines and runs a side effect after the first.
type removingReader struct {
	steps  []string
	index  int
	remove func()
}

func (r *removingReader) Read(p []byte) (int, error) {
	if r.index >= len(r.steps) {
		return 0, os.ErrClosed
	}
	if r.index == 1 {
		r.remove()
	}
	line := r.steps[r.index]
	r.index++
	return copy(p, line), nil
}
