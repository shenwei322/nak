package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJSONLogFormatEmitsOneObjectPerLine(t *testing.T) {
	var buffer bytes.Buffer
	handler, err := newLogHandler(&buffer, "json", slog.LevelInfo)
	require.NoError(t, err)

	logger := slog.New(handler)
	logger.Info("forwarding", "region", "JP", "port", 7902)

	// One record, one line: collectors split on newlines, and a pretty-printed object
	// would arrive as a dozen invalid fragments.
	lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
	require.Len(t, lines, 1)

	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &record))

	assert.Equal(t, "forwarding", record["msg"])
	assert.Equal(t, "INFO", record["level"])
	assert.Equal(t, "JP", record["region"])
	assert.EqualValues(t, 7902, record["port"])
}

func TestTextLogFormatStaysDefault(t *testing.T) {
	for _, format := range []string{"", "text", "TEXT", "  text  "} {
		var buffer bytes.Buffer
		handler, err := newLogHandler(&buffer, format, slog.LevelInfo)
		require.NoError(t, err, "format %q", format)

		slog.New(handler).Info("forwarding", "region", "JP")
		assert.False(t, json.Valid([]byte(strings.TrimSpace(buffer.String()))),
			"format %q must not produce json", format)
		assert.Contains(t, buffer.String(), "region=JP")
	}
}

// TestUnknownLogFormatFails keeps a typo from being absorbed. A profile that asks for
// "JSON" and silently receives text breaks the collector downstream, where the cause is
// invisible; failing at startup puts the error where the mistake is.
func TestUnknownLogFormatFails(t *testing.T) {
	var buffer bytes.Buffer
	_, err := newLogHandler(&buffer, "logfmt", slog.LevelInfo)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "log-format")
}

func TestLogFormatRespectsLevel(t *testing.T) {
	var buffer bytes.Buffer
	handler, err := newLogHandler(&buffer, "json", slog.LevelWarn)
	require.NoError(t, err)

	logger := slog.New(handler)
	logger.Debug("noise")
	logger.Info("also noise")
	logger.Warn("kept")

	assert.NotContains(t, buffer.String(), "noise")
	assert.Contains(t, buffer.String(), "kept")
}
