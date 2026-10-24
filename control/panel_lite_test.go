//go:build !full

package control

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestPanelIsAbsentInLite keeps the split visible from the outside: the endpoint
// exists and names the reason, so an operator with a bookmark learns the build is
// the problem rather than the route.
func TestPanelIsAbsentInLite(t *testing.T) {
	server := &Server{}
	recorder := httptest.NewRecorder()

	server.handlePanel(recorder, httptest.NewRequest(http.MethodGet, "/panel", nil))

	assert.Equal(t, http.StatusNotImplemented, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "-tags full")
}
