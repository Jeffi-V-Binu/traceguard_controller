package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/observability"
)

var stdoutMu sync.Mutex

// captureStdout redirects os.Stdout while fn runs and returns the captured bytes.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	stdoutMu.Lock()
	defer stdoutMu.Unlock()

	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w

	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&buf, r)
		done <- copyErr
	}()

	fn()

	_ = w.Close()
	os.Stdout = orig
	if copyErr := <-done; copyErr != nil {
		t.Fatalf("io.Copy stdout: %v", copyErr)
	}
	_ = r.Close()

	return buf.String()
}

func TestStandardFieldKeys(t *testing.T) {
	want := map[string]string{
		"KeyComponent":   observability.KeyComponent,
		"KeyBlockID":     observability.KeyBlockID,
		"KeyInjectionID": observability.KeyInjectionID,
		"KeyTraceID":     observability.KeyTraceID,
		"KeyServiceName": observability.KeyServiceName,
	}
	expected := map[string]string{
		"KeyComponent":   "component",
		"KeyBlockID":     "block_id",
		"KeyInjectionID": "injection_id",
		"KeyTraceID":     "trace_id",
		"KeyServiceName": "service_name",
	}
	for k, got := range want {
		if got != expected[k] {
			t.Errorf("%s = %q, want %q", k, got, expected[k])
		}
	}
}

func TestNewLogger_JSONFormatAndStandardFields(t *testing.T) {
	for _, format := range []string{"json", "JSON", "", "unknown-format"} {
		t.Run("format="+format, func(t *testing.T) {
			out := captureStdout(t, func() {
				base := observability.NewLogger(config.LoggingConfig{
					Level:  "info",
					Format: format,
				})
				log := observability.WithComponent(base, "chaos-engine")
				log.Info("fault evaluated",
					slog.String(observability.KeyBlockID, "block_1"),
					slog.String(observability.KeyInjectionID, "inj_123"),
					slog.String(observability.KeyTraceID, "4bf92f3577b34da6a3ce929d0e0e4736"),
					slog.String(observability.KeyServiceName, "checkout-api"),
				)
			})

			line := strings.TrimSpace(out)
			var parsed map[string]any
			if err := json.Unmarshal([]byte(line), &parsed); err != nil {
				t.Fatalf("expected valid JSON log output for format=%q, got %q: %v", format, line, err)
			}

			checks := map[string]string{
				"msg":                        "fault evaluated",
				"level":                      "INFO",
				observability.KeyComponent:   "chaos-engine",
				observability.KeyBlockID:     "block_1",
				observability.KeyInjectionID: "inj_123",
				observability.KeyTraceID:     "4bf92f3577b34da6a3ce929d0e0e4736",
				observability.KeyServiceName: "checkout-api",
			}
			for k, want := range checks {
				if parsed[k] != want {
					t.Errorf("json[%q] = %v, want %q", k, parsed[k], want)
				}
			}
		})
	}
}

func TestNewLogger_TextFormat(t *testing.T) {
	for _, format := range []string{"text", " TEXT "} {
		t.Run("format="+format, func(t *testing.T) {
			out := captureStdout(t, func() {
				base := observability.NewLogger(config.LoggingConfig{
					Level:  "info",
					Format: format,
				})
				log := observability.WithComponent(base, "http-server")
				log.Info("server started", slog.String(observability.KeyBlockID, "block_42"))
			})

			line := strings.TrimSpace(out)
			var js map[string]any
			if err := json.Unmarshal([]byte(line), &js); err == nil {
				t.Fatalf("expected text format, not JSON: %s", line)
			}
			for _, substr := range []string{
				"level=INFO",
				`msg="server started"`,
				"component=http-server",
				"block_id=block_42",
			} {
				if !strings.Contains(line, substr) {
					t.Errorf("text log %q missing %q", line, substr)
				}
			}
		})
	}
}

func TestNewLogger_LevelsAndUnknownFallback(t *testing.T) {
	tests := []struct {
		rawLevel  string
		wantDebug bool
		wantInfo  bool
		wantWarn  bool
		wantError bool
	}{
		{"debug", true, true, true, true},
		{" DEBUG ", true, true, true, true},
		{"info", false, true, true, true},
		{"warn", false, false, true, true},
		{"error", false, false, false, true},
		{"unknown", false, true, true, true}, // falls back to info
		{"", false, true, true, true},        // falls back to info
	}

	for _, tc := range tests {
		t.Run("level="+tc.rawLevel, func(t *testing.T) {
			var logger *slog.Logger
			out := captureStdout(t, func() {
				logger = observability.NewLogger(config.LoggingConfig{
					Level:  tc.rawLevel,
					Format: "json",
				})
				logger.Debug("msg-debug")
				logger.Info("msg-info")
				logger.Warn("msg-warn")
				logger.Error("msg-error")
			})

			ctx := context.Background()
			if got := logger.Enabled(ctx, slog.LevelDebug); got != tc.wantDebug {
				t.Errorf("Enabled(Debug) = %v, want %v", got, tc.wantDebug)
			}
			if got := logger.Enabled(ctx, slog.LevelInfo); got != tc.wantInfo {
				t.Errorf("Enabled(Info) = %v, want %v", got, tc.wantInfo)
			}
			if got := logger.Enabled(ctx, slog.LevelWarn); got != tc.wantWarn {
				t.Errorf("Enabled(Warn) = %v, want %v", got, tc.wantWarn)
			}
			if got := logger.Enabled(ctx, slog.LevelError); got != tc.wantError {
				t.Errorf("Enabled(Error) = %v, want %v", got, tc.wantError)
			}

			if strings.Contains(out, "msg-debug") != tc.wantDebug {
				t.Errorf("debug log presence mismatch in output %q", out)
			}
			if strings.Contains(out, "msg-info") != tc.wantInfo {
				t.Errorf("info log presence mismatch in output %q", out)
			}
			if strings.Contains(out, "msg-warn") != tc.wantWarn {
				t.Errorf("warn log presence mismatch in output %q", out)
			}
			if strings.Contains(out, "msg-error") != tc.wantError {
				t.Errorf("error log presence mismatch in output %q", out)
			}
		})
	}
}

func TestWithComponent_NilLoggerSafe(t *testing.T) {
	child := observability.WithComponent(nil, "correlator")
	if child == nil {
		t.Fatal("WithComponent(nil, ...) returned nil")
	}
	var buf bytes.Buffer
	custom := slog.New(slog.NewJSONHandler(&buf, nil))
	withComp := observability.WithComponent(custom, "correlator")
	withComp.Info("test")

	var parsed map[string]any
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal log: %v", err)
	}
	if parsed[observability.KeyComponent] != "correlator" {
		t.Errorf("component = %v, want correlator", parsed[observability.KeyComponent])
	}
}
