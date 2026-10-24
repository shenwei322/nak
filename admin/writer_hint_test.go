package admin

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestWriteHintNamesTheUnit covers the only failure an operator will meet in
// production. "permission denied" alone sends them looking at file modes and ownership,
// while the actual cause is the service unit's read-only filesystem.
func TestWriteHintNamesTheUnit(t *testing.T) {
	wrapped := errors.Join(errors.New("write override /opt/nak/sub.yaml.override.yaml"), fs.ErrPermission)
	hint := writeHint(wrapped)

	assert.Contains(t, hint, "ReadWritePaths")
	assert.Contains(t, hint, "nak.service")
}

func TestWriteHintStaysQuietForOtherErrors(t *testing.T) {
	assert.Empty(t, writeHint(errors.New("no space left on device")))
	assert.Empty(t, writeHint(nil))
}
