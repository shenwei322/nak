//go:build full

package control

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPanelServesSelfContainedHTML pins the two things that make this page usable
// on an operations network: it is served as HTML, and it references no external
// origin. A CDN link would render an unstyled page behind a firewall, which looks
// like the kernel is broken.
func TestPanelServesSelfContainedHTML(t *testing.T) {
	server := &Server{}
	recorder := httptest.NewRecorder()

	server.handlePanel(recorder, httptest.NewRequest(http.MethodGet, "/panel", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")

	body := recorder.Body.String()
	assert.Contains(t, body, "<title>nak</title>")
	assert.Contains(t, body, "/proxies", "the page must read the endpoint that lists regions")
	assert.NotContains(t, body, "http://", "the panel must not reference an external origin")
	assert.NotContains(t, body, "https://")
	assert.NotContains(t, body, "//cdn")
}

func TestPanelRejectsWrites(t *testing.T) {
	server := &Server{}
	recorder := httptest.NewRecorder()

	server.handlePanel(recorder, httptest.NewRequest(http.MethodPost, "/panel", strings.NewReader("{}")))

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	assert.Contains(t, recorder.Header().Get("Allow"), "GET")
}
