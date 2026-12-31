package observability

import (
	"log/slog"
	"os"
	"strings"

	"github.com/traceguard/controller/internal/config"
)

// Standard structured logging field keys used across the controller.
const (
	KeyComponent   = "component"
	KeyBlockID     = "block_id"
	KeyInjectionID = "injection_id"
	KeyTraceID     = "trace_id"
	KeyServiceName = "service_name"
)

// NewLogger constructs a structured slog.Logger writing to os.Stdout according to cfg.
// Supported levels are debug, info, warn, and error (case-insensitive; defaults to info).
// Supported formats are json (default) and text (case-insensitive).
func NewLogger(cfg config.LoggingConfig) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level: parseLevel(cfg.Level),
	}

	var handler slog.Handler
	switch strings.ToLower(strings.TrimSpace(cfg.Format)) {
	case "text":
		handler = slog.NewTextHandler(os.Stdout, opts)
	case "json":
		handler = slog.NewJSONHandler(os.Stdout, opts)
	default:
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	return slog.New(handler)
}

// WithComponent returns a child logger with the component field attached.
func WithComponent(logger *slog.Logger, component string) *slog.Logger {
	if logger == nil {
		logger = slog.Default()
	}
	return logger.With(KeyComponent, component)
}

func parseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	case "info":
		return slog.LevelInfo
	default:
		return slog.LevelInfo
	}
}
