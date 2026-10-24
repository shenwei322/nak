//go:build full

package proxy

import (
	"fmt"
	"strings"

	utls "github.com/metacubex/utls"
)

// fingerprintID maps a profile's client-fingerprint name to a utls ClientHello.
// An unknown name is an error at build time: REALITY and strict CDN frontends
// reject a ClientHello that does not match what the profile declared, so falling
// back silently would turn a typo into a dial failure at first use.
func fingerprintID(name string) (utls.ClientHelloID, bool, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return utls.ClientHelloID{}, false, nil
	case "chrome":
		return utls.HelloChrome_Auto, true, nil
	case "firefox":
		return utls.HelloFirefox_Auto, true, nil
	case "safari":
		return utls.HelloSafari_Auto, true, nil
	case "ios":
		return utls.HelloIOS_Auto, true, nil
	case "android":
		return utls.HelloAndroid_11_OkHttp, true, nil
	case "edge":
		return utls.HelloEdge_Auto, true, nil
	case "360":
		return utls.Hello360_Auto, true, nil
	case "qq":
		return utls.HelloQQ_Auto, true, nil
	case "random", "randomized":
		return utls.HelloRandomized, true, nil
	case "randomized-alpn":
		return utls.HelloRandomizedALPN, true, nil
	case "randomized-no-alpn":
		return utls.HelloRandomizedNoALPN, true, nil
	default:
		return utls.ClientHelloID{}, false, fmt.Errorf("unknown client-fingerprint %q", name)
	}
}
