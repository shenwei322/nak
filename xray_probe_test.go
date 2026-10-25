//go:build probe

package proxy

import (
	"testing"

	_ "github.com/xtls/xray-core/transport/internet/splithttp"
)

func TestXrayProbe(t *testing.T) {}
