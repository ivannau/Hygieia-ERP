// Package obs builds the process logger. One structured logger is created at
// startup and injected; packages never reach for a global.
package obs

import (
	"log/slog"
	"os"
)

// NewLogger returns a JSON logger at the requested level, defaulting to info
// when the level is unknown.
func NewLogger(level string) *slog.Logger {
	var parsed slog.Level
	if err := parsed.UnmarshalText([]byte(level)); err != nil {
		parsed = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: parsed}))
}
