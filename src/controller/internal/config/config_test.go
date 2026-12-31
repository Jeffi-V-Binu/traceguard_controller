package config_test

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/config"
)

var allTraceguardEnvKeys = []string{
	"TRACEGUARD_CONFIG",
	"TRACEGUARD_SERVER_ADDR",
	"TRACEGUARD_SERVER_READ_TIMEOUT",
	"TRACEGUARD_SERVER_WRITE_TIMEOUT",
	"TRACEGUARD_SERVER_SHUTDOWN_TIMEOUT",
	"TRACEGUARD_TRAP_GRPC_ENABLED",
	"TRACEGUARD_TRAP_GRPC_ADDR",
	"TRACEGUARD_OTLP_GRPC_ENABLED",
	"TRACEGUARD_OTLP_GRPC_ADDR",
	"TRACEGUARD_OTLP_HTTP_ENABLED",
	"TRACEGUARD_OTLP_HTTP_ADDR",
	"TRACEGUARD_CHAOS_ENABLED",
	"TRACEGUARD_CHAOS_DEFAULT_MODE",
	"TRACEGUARD_CHAOS_DEFAULT_PROBABILITY",
	"TRACEGUARD_CHAOS_DEFAULT_FAULT_TYPE",
	"TRACEGUARD_CHAOS_COOLDOWN",
	"TRACEGUARD_TELEMETRY_CORRELATION_WINDOW",
	"TRACEGUARD_TELEMETRY_MAX_PENDING_TRACES",
	"TRACEGUARD_ANALYST_MODE",
	"TRACEGUARD_STORE_EVENT_TTL",
	"TRACEGUARD_STORE_MAX_EVENTS",
	"TRACEGUARD_LOG_LEVEL",
	"TRACEGUARD_LOG_FORMAT",
}

// clearTraceguardEnv unsets all TRACEGUARD_* env vars for the duration of the test
// and restores any pre-existing values during cleanup.
func clearTraceguardEnv(t *testing.T) {
	t.Helper()
	type savedEnv struct {
		val     string
		present bool
	}
	saved := make(map[string]savedEnv, len(allTraceguardEnvKeys))
	for _, k := range allTraceguardEnvKeys {
		v, ok := os.LookupEnv(k)
		saved[k] = savedEnv{val: v, present: ok}
		if ok {
			if err := os.Unsetenv(k); err != nil {
				t.Fatalf("unsetenv %s: %v", k, err)
			}
		}
	}
	t.Cleanup(func() {
		for _, k := range allTraceguardEnvKeys {
			s := saved[k]
			if s.present {
				_ = os.Setenv(k, s.val)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	})
}

func TestLoad_ZeroYAMLDefaults(t *testing.T) {
	clearTraceguardEnv(t)

	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("Load(\"\") returned unexpected error: %v", err)
	}

	if cfg.Server.Addr != ":8080" {
		t.Errorf("Server.Addr = %q, want :8080", cfg.Server.Addr)
	}
	if cfg.Server.ReadTimeout != 5*time.Second {
		t.Errorf("Server.ReadTimeout = %s, want 5s", cfg.Server.ReadTimeout)
	}
	if cfg.Server.WriteTimeout != 10*time.Second {
		t.Errorf("Server.WriteTimeout = %s, want 10s", cfg.Server.WriteTimeout)
	}
	if cfg.Server.ShutdownTimeout != 10*time.Second {
		t.Errorf("Server.ShutdownTimeout = %s, want 10s", cfg.Server.ShutdownTimeout)
	}

	if !cfg.TrapGRPC.Enabled || cfg.TrapGRPC.Addr != ":9091" {
		t.Errorf("TrapGRPC = %+v, want {Enabled:true Addr::9091}", cfg.TrapGRPC)
	}
	if !cfg.OTLP.GRPC.Enabled || cfg.OTLP.GRPC.Addr != ":4317" {
		t.Errorf("OTLP.GRPC = %+v, want {Enabled:true Addr::4317}", cfg.OTLP.GRPC)
	}
	if !cfg.OTLP.HTTP.Enabled || cfg.OTLP.HTTP.Addr != ":4318" {
		t.Errorf("OTLP.HTTP = %+v, want {Enabled:true Addr::4318}", cfg.OTLP.HTTP)
	}

	if !cfg.Chaos.Enabled {
		t.Errorf("Chaos.Enabled = false, want true")
	}
	if cfg.Chaos.DefaultMode != "probabilistic" {
		t.Errorf("Chaos.DefaultMode = %q, want probabilistic", cfg.Chaos.DefaultMode)
	}
	if cfg.Chaos.DefaultProbability != 0.25 {
		t.Errorf("Chaos.DefaultProbability = %v, want 0.25", cfg.Chaos.DefaultProbability)
	}
	if cfg.Chaos.DefaultFaultType != "GENERIC_ERROR" {
		t.Errorf("Chaos.DefaultFaultType = %q, want GENERIC_ERROR", cfg.Chaos.DefaultFaultType)
	}
	if cfg.Chaos.Cooldown != 2*time.Second {
		t.Errorf("Chaos.Cooldown = %s, want 2s", cfg.Chaos.Cooldown)
	}

	if cfg.Telemetry.CorrelationWindow != 5*time.Second {
		t.Errorf("Telemetry.CorrelationWindow = %s, want 5s", cfg.Telemetry.CorrelationWindow)
	}
	if cfg.Telemetry.MaxPendingTraces != 10000 {
		t.Errorf("Telemetry.MaxPendingTraces = %d, want 10000", cfg.Telemetry.MaxPendingTraces)
	}

	if cfg.Analyst.Mode != "default" {
		t.Errorf("Analyst.Mode = %q, want default", cfg.Analyst.Mode)
	}
	if cfg.Analyst.Params == nil {
		t.Errorf("Analyst.Params = nil, want non-nil map")
	}

	if cfg.Store.EventTTL != time.Hour {
		t.Errorf("Store.EventTTL = %s, want 1h", cfg.Store.EventTTL)
	}
	if cfg.Store.MaxEvents != 50000 {
		t.Errorf("Store.MaxEvents = %d, want 50000", cfg.Store.MaxEvents)
	}

	if cfg.Logging.Level != "info" {
		t.Errorf("Logging.Level = %q, want info", cfg.Logging.Level)
	}
	if cfg.Logging.Format != "json" {
		t.Errorf("Logging.Format = %q, want json", cfg.Logging.Format)
	}
}

func TestLoad_ExampleYAML(t *testing.T) {
	clearTraceguardEnv(t)

	examplePath := filepath.Join("..", "..", "configs", "controller.example.yaml")
	cfg, err := config.Load(examplePath)
	if err != nil {
		t.Fatalf("Load(%q) failed: %v", examplePath, err)
	}

	def := config.Default()
	if cfg.Server != def.Server || cfg.TrapGRPC != def.TrapGRPC || cfg.OTLP != def.OTLP ||
		cfg.Chaos != def.Chaos || cfg.Telemetry != def.Telemetry || cfg.Store != def.Store ||
		cfg.Logging != def.Logging || cfg.Analyst.Mode != def.Analyst.Mode {
		t.Errorf("example YAML diverges from Default(): got %+v, want %+v", cfg, def)
	}
}

func TestLoad_MissingExplicitFileErrors(t *testing.T) {
	clearTraceguardEnv(t)

	missing := filepath.Join(t.TempDir(), "missing.yaml")
	if _, err := config.Load(missing); err == nil {
		t.Fatalf("expected error loading nonexistent explicit path %q, got nil", missing)
	}

	t.Setenv("TRACEGUARD_CONFIG", missing)
	if _, err := config.Load(""); err == nil {
		t.Fatalf("expected error loading nonexistent TRACEGUARD_CONFIG %q, got nil", missing)
	}
}

func TestLoad_YAMLAndAnalystParams(t *testing.T) {
	clearTraceguardEnv(t)

	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "controller.yaml")
	content := `
server:
  addr: "127.0.0.1:18080"
  read_timeout: 3s
  write_timeout: 7s
  shutdown_timeout: 15s
trap_grpc:
  enabled: false
  addr: ""
otlp:
  grpc:
    enabled: true
    addr: "127.0.0.1:14317"
  http:
    enabled: true
    addr: "127.0.0.1:14318"
chaos:
  enabled: false
  default_mode: "targeted"
  default_probability: 0.75
  default_fault_type: "DB_TIMEOUT"
  cooldown: 500ms
telemetry:
  correlation_window: 8s
  max_pending_traces: 2500
analyst:
  mode: "custom-heuristic"
  params:
    threshold: 0.85
    strict: true
    ignored_statuses:
      - 404
      - 429
    nested:
      strategy: "stack-depth"
store:
  event_ttl: 30m
  max_events: 1200
logging:
  level: "debug"
  format: "text"
`
	if err := os.WriteFile(yamlPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	// Load via TRACEGUARD_CONFIG when path arg is empty.
	t.Setenv("TRACEGUARD_CONFIG", yamlPath)
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("Load via TRACEGUARD_CONFIG failed: %v", err)
	}

	if cfg.Server.Addr != "127.0.0.1:18080" || cfg.Server.ReadTimeout != 3*time.Second ||
		cfg.Server.WriteTimeout != 7*time.Second || cfg.Server.ShutdownTimeout != 15*time.Second {
		t.Errorf("unexpected Server config: %+v", cfg.Server)
	}
	if cfg.TrapGRPC.Enabled || cfg.TrapGRPC.Addr != "" {
		t.Errorf("unexpected TrapGRPC config: %+v", cfg.TrapGRPC)
	}
	if cfg.Chaos.Enabled || cfg.Chaos.DefaultMode != "targeted" || cfg.Chaos.DefaultProbability != 0.75 ||
		cfg.Chaos.DefaultFaultType != "DB_TIMEOUT" || cfg.Chaos.Cooldown != 500*time.Millisecond {
		t.Errorf("unexpected Chaos config: %+v", cfg.Chaos)
	}
	if cfg.Telemetry.CorrelationWindow != 8*time.Second || cfg.Telemetry.MaxPendingTraces != 2500 {
		t.Errorf("unexpected Telemetry config: %+v", cfg.Telemetry)
	}
	if cfg.Analyst.Mode != "custom-heuristic" {
		t.Errorf("Analyst.Mode = %q, want custom-heuristic", cfg.Analyst.Mode)
	}
	if cfg.Analyst.Params["threshold"] != 0.85 || cfg.Analyst.Params["strict"] != true {
		t.Errorf("unexpected Analyst.Params scalar values: %+v", cfg.Analyst.Params)
	}
	nested, ok := cfg.Analyst.Params["nested"].(map[string]any)
	if !ok || nested["strategy"] != "stack-depth" {
		t.Errorf("unexpected Analyst.Params nested map: %#v", cfg.Analyst.Params["nested"])
	}
	if cfg.Store.EventTTL != 30*time.Minute || cfg.Store.MaxEvents != 1200 {
		t.Errorf("unexpected Store config: %+v", cfg.Store)
	}
	if cfg.Logging.Level != "debug" || cfg.Logging.Format != "text" {
		t.Errorf("unexpected Logging config: %+v", cfg.Logging)
	}

	// Verify explicit path takes precedence over TRACEGUARD_CONFIG and initializes nil params map.
	minimalPath := filepath.Join(dir, "minimal.yaml")
	if err := os.WriteFile(minimalPath, []byte("analyst:\n  mode: \"minimal\"\n  params: null\n"), 0o600); err != nil {
		t.Fatalf("write minimal yaml: %v", err)
	}
	cfg2, err := config.Load(minimalPath)
	if err != nil {
		t.Fatalf("Load(minimalPath) failed: %v", err)
	}
	if cfg2.Analyst.Mode != "minimal" {
		t.Errorf("expected explicit path to override TRACEGUARD_CONFIG, got mode %q", cfg2.Analyst.Mode)
	}
	if cfg2.Analyst.Params == nil {
		t.Errorf("expected nil YAML params to be normalized to non-nil map")
	}
}

func TestLoad_EnvOverridePrecedence(t *testing.T) {
	clearTraceguardEnv(t)

	yamlPath := filepath.Join(t.TempDir(), "override.yaml")
	yamlContent := `
server:
  addr: ":18080"
  read_timeout: 2s
  write_timeout: 3s
  shutdown_timeout: 4s
trap_grpc:
  enabled: false
  addr: ":19091"
otlp:
  grpc:
    enabled: false
    addr: ":14317"
  http:
    enabled: false
    addr: ":14318"
chaos:
  enabled: false
  default_mode: "disabled"
  default_probability: 0.1
  default_fault_type: "NULL_REFERENCE"
  cooldown: 1s
telemetry:
  correlation_window: 2s
  max_pending_traces: 100
analyst:
  mode: "yaml-mode"
store:
  event_ttl: 10m
  max_events: 500
logging:
  level: "error"
  format: "text"
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	t.Setenv("TRACEGUARD_SERVER_ADDR", ":28080")
	t.Setenv("TRACEGUARD_SERVER_READ_TIMEOUT", "11s")
	t.Setenv("TRACEGUARD_SERVER_WRITE_TIMEOUT", "12s")
	t.Setenv("TRACEGUARD_SERVER_SHUTDOWN_TIMEOUT", "13s")
	t.Setenv("TRACEGUARD_TRAP_GRPC_ENABLED", "true")
	t.Setenv("TRACEGUARD_TRAP_GRPC_ADDR", ":29091")
	t.Setenv("TRACEGUARD_OTLP_GRPC_ENABLED", "true")
	t.Setenv("TRACEGUARD_OTLP_GRPC_ADDR", ":24317")
	t.Setenv("TRACEGUARD_OTLP_HTTP_ENABLED", "true")
	t.Setenv("TRACEGUARD_OTLP_HTTP_ADDR", ":24318")
	t.Setenv("TRACEGUARD_CHAOS_ENABLED", "true")
	t.Setenv("TRACEGUARD_CHAOS_DEFAULT_MODE", "always")
	t.Setenv("TRACEGUARD_CHAOS_DEFAULT_PROBABILITY", "0.9")
	t.Setenv("TRACEGUARD_CHAOS_DEFAULT_FAULT_TYPE", "NETWORK_ERROR")
	t.Setenv("TRACEGUARD_CHAOS_COOLDOWN", "250ms")
	t.Setenv("TRACEGUARD_TELEMETRY_CORRELATION_WINDOW", "9s")
	t.Setenv("TRACEGUARD_TELEMETRY_MAX_PENDING_TRACES", "4200")
	t.Setenv("TRACEGUARD_ANALYST_MODE", "env-mode")
	t.Setenv("TRACEGUARD_STORE_EVENT_TTL", "2h")
	t.Setenv("TRACEGUARD_STORE_MAX_EVENTS", "9999")
	t.Setenv("TRACEGUARD_LOG_LEVEL", "warn")
	t.Setenv("TRACEGUARD_LOG_FORMAT", "json")

	cfg, err := config.Load(yamlPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.Server.Addr != ":28080" || cfg.Server.ReadTimeout != 11*time.Second ||
		cfg.Server.WriteTimeout != 12*time.Second || cfg.Server.ShutdownTimeout != 13*time.Second {
		t.Errorf("env did not override Server: %+v", cfg.Server)
	}
	if !cfg.TrapGRPC.Enabled || cfg.TrapGRPC.Addr != ":29091" {
		t.Errorf("env did not override TrapGRPC: %+v", cfg.TrapGRPC)
	}
	if !cfg.OTLP.GRPC.Enabled || cfg.OTLP.GRPC.Addr != ":24317" {
		t.Errorf("env did not override OTLP.GRPC: %+v", cfg.OTLP.GRPC)
	}
	if !cfg.OTLP.HTTP.Enabled || cfg.OTLP.HTTP.Addr != ":24318" {
		t.Errorf("env did not override OTLP.HTTP: %+v", cfg.OTLP.HTTP)
	}
	if !cfg.Chaos.Enabled || cfg.Chaos.DefaultMode != "always" || cfg.Chaos.DefaultProbability != 0.9 ||
		cfg.Chaos.DefaultFaultType != "NETWORK_ERROR" || cfg.Chaos.Cooldown != 250*time.Millisecond {
		t.Errorf("env did not override Chaos: %+v", cfg.Chaos)
	}
	if cfg.Telemetry.CorrelationWindow != 9*time.Second || cfg.Telemetry.MaxPendingTraces != 4200 {
		t.Errorf("env did not override Telemetry: %+v", cfg.Telemetry)
	}
	if cfg.Analyst.Mode != "env-mode" {
		t.Errorf("env did not override Analyst.Mode: %q", cfg.Analyst.Mode)
	}
	if cfg.Store.EventTTL != 2*time.Hour || cfg.Store.MaxEvents != 9999 {
		t.Errorf("env did not override Store: %+v", cfg.Store)
	}
	if cfg.Logging.Level != "warn" || cfg.Logging.Format != "json" {
		t.Errorf("env did not override Logging: %+v", cfg.Logging)
	}
}

func TestLoad_MalformedYAML(t *testing.T) {
	clearTraceguardEnv(t)

	tests := []struct {
		name string
		yaml string
	}{
		{name: "syntax error", yaml: "server:\n  addr: [unclosed\n"},
		{name: "type mismatch float", yaml: "chaos:\n  default_probability: \"not-a-float\"\n"},
		{name: "type mismatch duration", yaml: "server:\n  read_timeout: \"invalid\"\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "bad.yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write yaml: %v", err)
			}
			if _, err := config.Load(p); err == nil {
				t.Fatalf("expected error for malformed YAML (%s), got nil", tc.name)
			}
		})
	}
}

func TestLoad_InvalidEnvVarValues(t *testing.T) {
	tests := []struct {
		envKey string
		val    string
	}{
		{"TRACEGUARD_TRAP_GRPC_ENABLED", "maybe"},
		{"TRACEGUARD_OTLP_GRPC_ENABLED", "notabool"},
		{"TRACEGUARD_OTLP_HTTP_ENABLED", "2"},
		{"TRACEGUARD_CHAOS_ENABLED", "yes_please"},
		{"TRACEGUARD_SERVER_READ_TIMEOUT", "5sec"},
		{"TRACEGUARD_SERVER_WRITE_TIMEOUT", "abc"},
		{"TRACEGUARD_SERVER_SHUTDOWN_TIMEOUT", "never"},
		{"TRACEGUARD_CHAOS_COOLDOWN", "10"},
		{"TRACEGUARD_TELEMETRY_CORRELATION_WINDOW", "bad"},
		{"TRACEGUARD_STORE_EVENT_TTL", "forever"},
		{"TRACEGUARD_CHAOS_DEFAULT_PROBABILITY", "half"},
		{"TRACEGUARD_TELEMETRY_MAX_PENDING_TRACES", "1.5"},
		{"TRACEGUARD_STORE_MAX_EVENTS", "lots"},
	}

	for _, tc := range tests {
		t.Run(tc.envKey+"="+tc.val, func(t *testing.T) {
			clearTraceguardEnv(t)
			t.Setenv(tc.envKey, tc.val)
			if _, err := config.Load(""); err == nil {
				t.Fatalf("expected error for %s=%q, got nil", tc.envKey, tc.val)
			}
		})
	}
}

func TestValidate_ProbabilityAndChaosInvariants(t *testing.T) {
	validProbs := []float64{0.0, 0.25, 1.0}
	for _, p := range validProbs {
		cfg := config.Default()
		cfg.Chaos.DefaultProbability = p
		if err := cfg.Validate(); err != nil {
			t.Errorf("expected probability %v to be valid, got: %v", p, err)
		}
	}

	invalidProbs := []float64{-0.0001, -1.0, 1.0001, 1.5, math.NaN(), math.Inf(1), math.Inf(-1)}
	for _, p := range invalidProbs {
		cfg := config.Default()
		cfg.Chaos.DefaultProbability = p
		if err := cfg.Validate(); err == nil {
			t.Errorf("expected probability %v to fail validation, got nil", p)
		}
	}

	validModes := []string{"disabled", "always", "probabilistic", "targeted", "once_per_block"}
	for _, m := range validModes {
		cfg := config.Default()
		cfg.Chaos.DefaultMode = m
		if err := cfg.Validate(); err != nil {
			t.Errorf("expected mode %q to be valid, got: %v", m, err)
		}
	}

	invalidModes := []string{"", "unknown", "ALWAYS", "prob"}
	for _, m := range invalidModes {
		cfg := config.Default()
		cfg.Chaos.DefaultMode = m
		if err := cfg.Validate(); err == nil {
			t.Errorf("expected mode %q to fail validation, got nil", m)
		}
	}

	cfg := config.Default()
	cfg.Chaos.DefaultFaultType = "   "
	if err := cfg.Validate(); err == nil {
		t.Errorf("expected whitespace default_fault_type to fail validation")
	}

	cfg = config.Default()
	cfg.Chaos.Cooldown = 0
	if err := cfg.Validate(); err != nil {
		t.Errorf("expected zero cooldown to be valid, got: %v", err)
	}
	cfg.Chaos.Cooldown = -1 * time.Millisecond
	if err := cfg.Validate(); err == nil {
		t.Errorf("expected negative cooldown to fail validation")
	}
}

func TestValidate_OtherBoundsAndLogging(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*config.Config)
	}{
		{"zero correlation window", func(c *config.Config) { c.Telemetry.CorrelationWindow = 0 }},
		{"negative correlation window", func(c *config.Config) { c.Telemetry.CorrelationWindow = -time.Second }},
		{"zero max pending traces", func(c *config.Config) { c.Telemetry.MaxPendingTraces = 0 }},
		{"zero event ttl", func(c *config.Config) { c.Store.EventTTL = 0 }},
		{"zero max events", func(c *config.Config) { c.Store.MaxEvents = 0 }},
		{"zero read timeout", func(c *config.Config) { c.Server.ReadTimeout = 0 }},
		{"zero write timeout", func(c *config.Config) { c.Server.WriteTimeout = 0 }},
		{"negative shutdown timeout", func(c *config.Config) { c.Server.ShutdownTimeout = -time.Millisecond }},
		{"invalid log level", func(c *config.Config) { c.Logging.Level = "trace" }},
		{"invalid log format", func(c *config.Config) { c.Logging.Format = "xml" }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}

	// Case-insensitive whitespace normalization for logging fields and zero shutdown timeout.
	cfg := config.Default()
	cfg.Server.ShutdownTimeout = 0
	cfg.Logging.Level = " DEBUG "
	cfg.Logging.Format = " TEXT "
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if cfg.Logging.Level != "debug" || cfg.Logging.Format != "text" {
		t.Errorf("expected normalized logging config, got %+v", cfg.Logging)
	}
}

func TestValidate_ListenersAndPortCollisions(t *testing.T) {
	t.Run("empty addr when enabled fails", func(t *testing.T) {
		mutations := []struct {
			name   string
			mutate func(*config.Config)
		}{
			{"server.addr", func(c *config.Config) { c.Server.Addr = "" }},
			{"trap_grpc.addr", func(c *config.Config) { c.TrapGRPC.Enabled = true; c.TrapGRPC.Addr = "  " }},
			{"otlp.grpc.addr", func(c *config.Config) { c.OTLP.GRPC.Enabled = true; c.OTLP.GRPC.Addr = "" }},
			{"otlp.http.addr", func(c *config.Config) { c.OTLP.HTTP.Enabled = true; c.OTLP.HTTP.Addr = "" }},
		}
		for _, m := range mutations {
			cfg := config.Default()
			m.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Errorf("expected empty %s to fail validation", m.name)
			}
		}
	})

	t.Run("malformed listen addresses fail", func(t *testing.T) {
		badAddrs := []string{"8080", "localhost", "localhost:", ":65536", ":-1", ":abc"}
		for _, addr := range badAddrs {
			cfg := config.Default()
			cfg.Server.Addr = addr
			if err := cfg.Validate(); err == nil {
				t.Errorf("expected invalid address %q to fail validation", addr)
			}
		}
	})

	t.Run("port collision across enabled listeners fails", func(t *testing.T) {
		collisions := []struct {
			name   string
			mutate func(*config.Config)
		}{
			{
				name: "server and trap_grpc same port",
				mutate: func(c *config.Config) {
					c.Server.Addr = ":8080"
					c.TrapGRPC.Enabled = true
					c.TrapGRPC.Addr = "127.0.0.1:8080"
				},
			},
			{
				name: "server and otlp_http same port",
				mutate: func(c *config.Config) {
					c.Server.Addr = ":4318"
					c.OTLP.HTTP.Enabled = true
					c.OTLP.HTTP.Addr = ":4318"
				},
			},
			{
				name: "otlp_grpc and otlp_http same port",
				mutate: func(c *config.Config) {
					c.OTLP.GRPC.Enabled = true
					c.OTLP.GRPC.Addr = ":4317"
					c.OTLP.HTTP.Enabled = true
					c.OTLP.HTTP.Addr = "0.0.0.0:4317"
				},
			},
		}
		for _, tc := range collisions {
			cfg := config.Default()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Errorf("%s: expected port collision error, got nil", tc.name)
				continue
			}
			if !strings.Contains(strings.ToLower(err.Error()), "conflict") {
				t.Errorf("%s: expected descriptive conflict error, got: %v", tc.name, err)
			}
		}
	})

	t.Run("disabled listener does not collide and allows empty addr", func(t *testing.T) {
		cfg := config.Default()
		cfg.Server.Addr = ":8080"
		cfg.TrapGRPC.Enabled = false
		cfg.TrapGRPC.Addr = ":8080" // same port as server, but disabled
		cfg.OTLP.GRPC.Enabled = false
		cfg.OTLP.GRPC.Addr = "" // empty addr, but disabled
		cfg.OTLP.HTTP.Enabled = false
		cfg.OTLP.HTTP.Addr = ":8080"

		if err := cfg.Validate(); err != nil {
			t.Fatalf("disabled listeners should not cause collision or addr errors, got: %v", err)
		}
	})

	t.Run("ephemeral port 0 allowed on multiple enabled listeners", func(t *testing.T) {
		cfg := config.Default()
		cfg.Server.Addr = "127.0.0.1:0"
		cfg.TrapGRPC.Addr = "127.0.0.1:0"
		cfg.OTLP.GRPC.Addr = "127.0.0.1:0"
		cfg.OTLP.HTTP.Addr = "127.0.0.1:0"

		if err := cfg.Validate(); err != nil {
			t.Fatalf("ephemeral port :0 should be allowed across listeners, got: %v", err)
		}
	})
}
