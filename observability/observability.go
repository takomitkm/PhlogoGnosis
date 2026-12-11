// Package observability provides a minimal slog initialization for the reconstructed
// implementation. It deliberately does not carry over the earlier redaction wrapper.
package observability

import (
	"log/slog"
	"os"
	"strings"
)

// Init installs a JSON slog logger. Unknown levels default to info.
func Init(service string) {
	level := slog.LevelInfo
	switch strings.ToLower(os.Getenv("LOG_LEVEL")) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	slog.SetDefault(slog.New(h).With("service", service))
	slog.Info("observability initialized", "service", service)
}
