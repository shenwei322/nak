package socks

import (
	"github.com/QuantumNous/nak/region"
)

// testLogger discards log output so test runs stay readable.
type testLogger struct{}

func (testLogger) Debug(string, ...any) {}
func (testLogger) Warn(string, ...any)  {}

// regionEndpointForTest returns an endpoint shaped like a real region listener.
func regionEndpointForTest() region.Endpoint {
	return region.Endpoint{
		Region:  "US",
		Port:    7901,
		Address: "127.0.0.1:7901",
		Members: []string{"node-a"},
	}
}
