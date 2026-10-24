//go:build !full

package subscription

import (
	"context"
	"errors"
)

// ErrUnsupported marks a capability the lite build deliberately does not carry.
var ErrUnsupported = errors.New("subscription updates need -tags full")

// Apply is the lite build's answer: refuse with a named reason at the call site
// rather than at the next restart, when the operator is no longer looking.
func Apply(_ context.Context, _ string, _ string) (int, error) {
	return 0, ErrUnsupported
}
