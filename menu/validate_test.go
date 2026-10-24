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

// TestValidateCatchesDanglingGroupReference covers the condition the kernel rejects
// at startup: a listener naming a group that does not exist. Without this the check
// would pass a profile that cannot serve.
func TestValidateCatchesDanglingGroupReference(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `proxies:
  - {name: node-a, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a]
listeners:
  - {name: a, type: socks, port: 7901, proxy: region-US-7901}
  - {name: b, type: socks, port: 7902, proxy: region-MISSING-7902}
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("5\n\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "不存在", "a dangling group reference must be reported")
}

// TestValidateCatchesEmptyRegionGroup covers a group that loads but can never carry
// traffic, because none of its members is a declared node.
func TestValidateCatchesEmptyRegionGroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `proxies:
  - {name: node-a, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a]
  - name: region-JP-7902
    proxies: [node-that-does-not-exist]
listeners:
  - {name: a, type: socks, port: 7901, proxy: region-US-7901}
  - {name: b, type: socks, port: 7902, proxy: region-JP-7902}
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("5\n\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "没有任何可用节点")
}

// TestValidateAcceptsRealisticProfile keeps the check from reporting problems on a
// healthy file, which would train the user to ignore the output.
func TestValidateAcceptsRealisticProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `external-controller: '127.0.0.1:9091'
secret: 'abc123'
proxies:
  - {name: node-a, type: vless, server: a.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111}
  - {name: node-b, type: tuic, server: b.example.com, port: 443, uuid: 22222222-2222-2222-2222-222222222222, password: pw}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a, node-b]
  - name: region-JP-7902
    proxies: [node-b]
listeners:
  - {name: a, type: socks, port: 7901, proxy: region-US-7901}
  - {name: b, type: socks, port: 7902, proxy: region-JP-7902}
rules:
  - DOMAIN-SUFFIX,example.com,DIRECT
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("5\n\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "未发现问题")
}

// TestValidateAcceptsPublicBindWithSecret is the case a real deployment uses, and it
// must not be reported as a problem.
func TestValidateAcceptsPublicBindWithSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub.yaml")
	body := `external-controller: '0.0.0.0:9091'
secret: 'a-real-secret'
proxies:
  - {name: node-a, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - name: region-US-7901
    proxies: [node-a]
listeners:
  - {name: a, type: socks, port: 7901, proxy: region-US-7901}
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	var screen bytes.Buffer
	require.NoError(t, Run(Options{ConfigPath: path, Version: "nak/test", In: strings.NewReader("5\n\n0\n"), Out: &screen}))

	assert.Contains(t, screen.String(), "未发现问题")
}
