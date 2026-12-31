package config

import (
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds the complete configuration for the TraceGuard controller.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	TrapGRPC  GRPCConfig      `yaml:"trap_grpc"`
	OTLP      OTLPConfig      `yaml:"otlp"`
	Chaos     ChaosConfig     `yaml:"chaos"`
	Telemetry TelemetryConfig `yaml:"telemetry"`
	Analyst   AnalystConfig   `yaml:"analyst"`
	Store     StoreConfig     `yaml:"store"`
	Logging   LoggingConfig   `yaml:"logging"`
}

// ServerConfig configures the primary HTTP API, health, and metrics server.
type ServerConfig struct {
	Addr            string        `yaml:"addr"`
	ReadTimeout     time.Duration `yaml:"read_timeout"`
	WriteTimeout    time.Duration `yaml:"write_timeout"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
}

// GRPCConfig configures a gRPC listener.
type GRPCConfig struct {
	Enabled bool   `yaml:"enabled"`
	Addr    string `yaml:"addr"`
}

// HTTPConfig configures an HTTP listener.
type HTTPConfig struct {
	Enabled bool   `yaml:"enabled"`
	Addr    string `yaml:"addr"`
}

// OTLPConfig configures the OpenTelemetry OTLP gRPC and HTTP receivers.
type OTLPConfig struct {
	GRPC GRPCConfig `yaml:"grpc"`
	HTTP HTTPConfig `yaml:"http"`
}

// ChaosConfig configures global chaos engine defaults and guardrails.
type ChaosConfig struct {
	Enabled            bool          `yaml:"enabled"`
	DefaultMode        string        `yaml:"default_mode"`
	DefaultProbability float64       `yaml:"default_probability"`
	DefaultFaultType   string        `yaml:"default_fault_type"`
	Cooldown           time.Duration `yaml:"cooldown"`
}

// TelemetryConfig configures trace-chaos correlation buffering.
type TelemetryConfig struct {
	CorrelationWindow time.Duration `yaml:"correlation_window"`
	MaxPendingTraces  int           `yaml:"max_pending_traces"`
}

// AnalystConfig configures the pluggable Telemetry Analyst module.
type AnalystConfig struct {
	Mode   string         `yaml:"mode"`
	Params map[string]any `yaml:"params"`
}

// StoreConfig configures the in-memory state store retention and bounds.
type StoreConfig struct {
	EventTTL  time.Duration `yaml:"event_ttl"`
	MaxEvents int           `yaml:"max_events"`
}

// LoggingConfig configures structured application logging.
type LoggingConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// Default returns a Config populated with built-in defaults so the controller
// can operate without an external YAML file.
func Default() Config {
	return Config{
		Server: ServerConfig{
			Addr:            ":8080",
			ReadTimeout:     5 * time.Second,
			WriteTimeout:    10 * time.Second,
			ShutdownTimeout: 10 * time.Second,
		},
		TrapGRPC: GRPCConfig{
			Enabled: true,
			Addr:    ":9091",
		},
		OTLP: OTLPConfig{
			GRPC: GRPCConfig{
				Enabled: true,
				Addr:    ":4317",
			},
			HTTP: HTTPConfig{
				Enabled: true,
				Addr:    ":4318",
			},
		},
		Chaos: ChaosConfig{
			Enabled:            true,
			DefaultMode:        "probabilistic",
			DefaultProbability: 0.25,
			DefaultFaultType:   "GENERIC_ERROR",
			Cooldown:           2 * time.Second,
		},
		Telemetry: TelemetryConfig{
			CorrelationWindow: 5 * time.Second,
			MaxPendingTraces:  10000,
		},
		Analyst: AnalystConfig{
			Mode:   "default",
			Params: map[string]any{},
		},
		Store: StoreConfig{
			EventTTL:  1 * time.Hour,
			MaxEvents: 50000,
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "json",
		},
	}
}

// Load builds configuration using precedence: env vars > YAML file > built-in defaults.
// If path is empty, TRACEGUARD_CONFIG is checked; if both are empty, YAML loading is skipped.
func Load(path string) (Config, error) {
	cfg := Default()

	if path == "" {
		path = os.Getenv("TRACEGUARD_CONFIG")
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read config file %q: %w", path, err)
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config file %q: %w", path, err)
		}
		if cfg.Analyst.Params == nil {
			cfg.Analyst.Params = map[string]any{}
		}
	}

	if err := applyEnvOverrides(&cfg); err != nil {
		return Config{}, err
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// Validate verifies all configuration invariants before network listeners are bound.
func (c *Config) Validate() error {
	if math.IsNaN(c.Chaos.DefaultProbability) || math.IsInf(c.Chaos.DefaultProbability, 0) ||
		c.Chaos.DefaultProbability < 0.0 || c.Chaos.DefaultProbability > 1.0 {
		return fmt.Errorf("chaos.default_probability must be finite and in [0.0, 1.0], got %v", c.Chaos.DefaultProbability)
	}

	switch c.Chaos.DefaultMode {
	case "disabled", "always", "probabilistic", "targeted", "once_per_block":
	default:
		return fmt.Errorf("chaos.default_mode %q is invalid; must be one of disabled, always, probabilistic, targeted, once_per_block", c.Chaos.DefaultMode)
	}

	if strings.TrimSpace(c.Chaos.DefaultFaultType) == "" {
		return fmt.Errorf("chaos.default_fault_type must not be empty")
	}

	if c.Chaos.Cooldown < 0 {
		return fmt.Errorf("chaos.cooldown must be >= 0, got %s", c.Chaos.Cooldown)
	}

	if c.Telemetry.CorrelationWindow <= 0 {
		return fmt.Errorf("telemetry.correlation_window must be > 0, got %s", c.Telemetry.CorrelationWindow)
	}
	if c.Telemetry.MaxPendingTraces <= 0 {
		return fmt.Errorf("telemetry.max_pending_traces must be > 0, got %d", c.Telemetry.MaxPendingTraces)
	}

	if c.Store.EventTTL <= 0 {
		return fmt.Errorf("store.event_ttl must be > 0, got %s", c.Store.EventTTL)
	}
	if c.Store.MaxEvents <= 0 {
		return fmt.Errorf("store.max_events must be > 0, got %d", c.Store.MaxEvents)
	}

	if c.Server.ReadTimeout <= 0 {
		return fmt.Errorf("server.read_timeout must be > 0, got %s", c.Server.ReadTimeout)
	}
	if c.Server.WriteTimeout <= 0 {
		return fmt.Errorf("server.write_timeout must be > 0, got %s", c.Server.WriteTimeout)
	}
	if c.Server.ShutdownTimeout < 0 {
		return fmt.Errorf("server.shutdown_timeout must be >= 0, got %s", c.Server.ShutdownTimeout)
	}

	c.Logging.Level = strings.ToLower(strings.TrimSpace(c.Logging.Level))
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("logging.level %q is invalid; must be one of debug, info, warn, error", c.Logging.Level)
	}

	c.Logging.Format = strings.ToLower(strings.TrimSpace(c.Logging.Format))
	switch c.Logging.Format {
	case "json", "text":
	default:
		return fmt.Errorf("logging.format %q is invalid; must be one of json, text", c.Logging.Format)
	}

	type listener struct {
		name    string
		addr    string
		enabled bool
	}

	listeners := []listener{
		{name: "server.addr", addr: c.Server.Addr, enabled: true},
		{name: "trap_grpc.addr", addr: c.TrapGRPC.Addr, enabled: c.TrapGRPC.Enabled},
		{name: "otlp.grpc.addr", addr: c.OTLP.GRPC.Addr, enabled: c.OTLP.GRPC.Enabled},
		{name: "otlp.http.addr", addr: c.OTLP.HTTP.Addr, enabled: c.OTLP.HTTP.Enabled},
	}

	usedPorts := make(map[int]string, len(listeners))
	for _, l := range listeners {
		if !l.enabled {
			continue
		}
		port, err := validateListenAddr(l.name, l.addr)
		if err != nil {
			return err
		}
		if port != 0 {
			if prev, exists := usedPorts[port]; exists {
				return fmt.Errorf("listener port conflict: %s (%q) and %s both use port %d", l.name, l.addr, prev, port)
			}
			usedPorts[port] = l.name
		}
	}

	return nil
}

func validateListenAddr(field, addr string) (int, error) {
	if strings.TrimSpace(addr) == "" {
		return 0, fmt.Errorf("%s must not be empty when enabled", field)
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not a valid host:port address: %w", field, addr, err)
	}
	if portStr == "" {
		return 0, fmt.Errorf("%s %q must include a port", field, addr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return 0, fmt.Errorf("%s %q has invalid port %q: must be in [0, 65535]", field, addr, portStr)
	}
	return port, nil
}

func applyEnvOverrides(cfg *Config) error {
	setString("TRACEGUARD_SERVER_ADDR", &cfg.Server.Addr)
	if err := setDuration("TRACEGUARD_SERVER_READ_TIMEOUT", &cfg.Server.ReadTimeout); err != nil {
		return err
	}
	if err := setDuration("TRACEGUARD_SERVER_WRITE_TIMEOUT", &cfg.Server.WriteTimeout); err != nil {
		return err
	}
	if err := setDuration("TRACEGUARD_SERVER_SHUTDOWN_TIMEOUT", &cfg.Server.ShutdownTimeout); err != nil {
		return err
	}

	if err := setBool("TRACEGUARD_TRAP_GRPC_ENABLED", &cfg.TrapGRPC.Enabled); err != nil {
		return err
	}
	setString("TRACEGUARD_TRAP_GRPC_ADDR", &cfg.TrapGRPC.Addr)

	if err := setBool("TRACEGUARD_OTLP_GRPC_ENABLED", &cfg.OTLP.GRPC.Enabled); err != nil {
		return err
	}
	setString("TRACEGUARD_OTLP_GRPC_ADDR", &cfg.OTLP.GRPC.Addr)

	if err := setBool("TRACEGUARD_OTLP_HTTP_ENABLED", &cfg.OTLP.HTTP.Enabled); err != nil {
		return err
	}
	setString("TRACEGUARD_OTLP_HTTP_ADDR", &cfg.OTLP.HTTP.Addr)

	if err := setBool("TRACEGUARD_CHAOS_ENABLED", &cfg.Chaos.Enabled); err != nil {
		return err
	}
	setString("TRACEGUARD_CHAOS_DEFAULT_MODE", &cfg.Chaos.DefaultMode)
	if err := setFloat64("TRACEGUARD_CHAOS_DEFAULT_PROBABILITY", &cfg.Chaos.DefaultProbability); err != nil {
		return err
	}
	setString("TRACEGUARD_CHAOS_DEFAULT_FAULT_TYPE", &cfg.Chaos.DefaultFaultType)
	if err := setDuration("TRACEGUARD_CHAOS_COOLDOWN", &cfg.Chaos.Cooldown); err != nil {
		return err
	}

	if err := setDuration("TRACEGUARD_TELEMETRY_CORRELATION_WINDOW", &cfg.Telemetry.CorrelationWindow); err != nil {
		return err
	}
	if err := setInt("TRACEGUARD_TELEMETRY_MAX_PENDING_TRACES", &cfg.Telemetry.MaxPendingTraces); err != nil {
		return err
	}

	setString("TRACEGUARD_ANALYST_MODE", &cfg.Analyst.Mode)

	if err := setDuration("TRACEGUARD_STORE_EVENT_TTL", &cfg.Store.EventTTL); err != nil {
		return err
	}
	if err := setInt("TRACEGUARD_STORE_MAX_EVENTS", &cfg.Store.MaxEvents); err != nil {
		return err
	}

	setString("TRACEGUARD_LOG_LEVEL", &cfg.Logging.Level)
	setString("TRACEGUARD_LOG_FORMAT", &cfg.Logging.Format)

	return nil
}

func setString(envKey string, dst *string) {
	if val, ok := os.LookupEnv(envKey); ok {
		*dst = val
	}
}

func setBool(envKey string, dst *bool) error {
	val, ok := os.LookupEnv(envKey)
	if !ok {
		return nil
	}
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return fmt.Errorf("invalid boolean for %s=%q: %w", envKey, val, err)
	}
	*dst = parsed
	return nil
}

func setInt(envKey string, dst *int) error {
	val, ok := os.LookupEnv(envKey)
	if !ok {
		return nil
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return fmt.Errorf("invalid integer for %s=%q: %w", envKey, val, err)
	}
	*dst = parsed
	return nil
}

func setFloat64(envKey string, dst *float64) error {
	val, ok := os.LookupEnv(envKey)
	if !ok {
		return nil
	}
	parsed, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return fmt.Errorf("invalid float for %s=%q: %w", envKey, val, err)
	}
	*dst = parsed
	return nil
}

func setDuration(envKey string, dst *time.Duration) error {
	val, ok := os.LookupEnv(envKey)
	if !ok {
		return nil
	}
	parsed, err := time.ParseDuration(val)
	if err != nil {
		return fmt.Errorf("invalid duration for %s=%q: %w", envKey, val, err)
	}
	*dst = parsed
	return nil
}
