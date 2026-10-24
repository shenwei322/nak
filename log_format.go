package main

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// newLogHandler picks the encoding from the profile. The default stays text: a
// deployment that never mentions log-format keeps reading exactly what it read before,
// and a format change is something an operator asks for rather than something a new
// release does to them.
//
// An unknown value is an error rather than a silent fallback. A profile asking for
// "JSON" and getting text would break whatever is parsing it, and the breakage would
// appear downstream where nobody can see the cause.
func newLogHandler(writer io.Writer, format string, level slog.Level) (slog.Handler, error) {
	options := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		return slog.NewTextHandler(writer, options), nil
	case "json":
		return slog.NewJSONHandler(writer, options), nil
	default:
		return nil, fmt.Errorf("unknown log-format %q; use text or json", format)
	}
}
