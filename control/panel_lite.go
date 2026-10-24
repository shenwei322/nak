//go:build !full

package control

import "net/http"

// handlePanel answers with a named refusal instead of a 404: the lite build has no
// dashboard, and an operator who bookmarks /panel deserves to learn that from a
// sentence rather than from a missing page.
func (s *Server) handlePanel(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "the panel is not in this build; rebuild with -tags full", http.StatusNotImplemented)
}
