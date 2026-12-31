package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	stdhttp "net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/traceguard/controller/internal/analyst"
	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/metrics"
	"github.com/traceguard/controller/internal/observability"
	"github.com/traceguard/controller/internal/store"
	"github.com/traceguard/controller/internal/telemetry"
	grpctransport "github.com/traceguard/controller/internal/transport/grpc"
	httptransport "github.com/traceguard/controller/internal/transport/http"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "traceguard-controller: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("traceguard-controller", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to optional YAML configuration file (or set TRACEGUARD_CONFIG)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	baseLogger := observability.NewLogger(cfg.Logging)
	logger := observability.WithComponent(baseLogger, "controller")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	memStore := store.NewMemoryStore(ctx, cfg.Store)
	bus := events.NewBus(0)
	defer bus.Close()

	metricsRecorder := metrics.NewPrometheusRecorder()

	registry := chaos.NewRegistry(memStore)
	policyMgr := chaos.NewPolicyManager(memStore, cfg.Chaos)
	chaosEngine := chaos.NewEngine(registry, policyMgr, memStore, bus, metricsRecorder, cfg.Chaos, baseLogger)
	classifier := analyst.NewClassifier(cfg.Analyst, bus, baseLogger)
	correlator := telemetry.NewCorrelator(memStore, classifier, bus, metricsRecorder, baseLogger, cfg.Telemetry)
	normalizer := telemetry.NewNormalizer()
	trapHandler := httptransport.NewTrapHandler(chaosEngine, registry, baseLogger)
	adminHandler := httptransport.NewAdminHandler(memStore, registry, policyMgr, baseLogger)

	health := httptransport.NewHealthHandler()
	httpServer := httptransport.NewServer(cfg.Server, health, baseLogger)
	httpServer.RegisterMetricsHandler(metricsRecorder.Handler())
	httpServer.RegisterTrapRoutes(trapHandler)
	httpServer.RegisterAdminRoutes(adminHandler)

	ln, err := net.Listen("tcp", cfg.Server.Addr)
	if err != nil {
		logger.Error("failed to bind http listener",
			slog.String("addr", cfg.Server.Addr),
			slog.Any("error", err),
		)
		return fmt.Errorf("listen %s: %w", cfg.Server.Addr, err)
	}

	var (
		otlpHTTPServer *telemetry.OTLPHTTPServer
		otlpHTTPLn     net.Listener
		otlpGRPCServer *telemetry.OTLPGRPCServer
		otlpGRPCLn     net.Listener
		trapGRPCServer *grpctransport.TrapServer
		trapGRPCLn     net.Listener
	)

	if cfg.OTLP.HTTP.Enabled {
		otlpHTTPLn, err = net.Listen("tcp", cfg.OTLP.HTTP.Addr)
		if err != nil {
			_ = ln.Close()
			logger.Error("failed to bind otlp http listener",
				slog.String("addr", cfg.OTLP.HTTP.Addr),
				slog.Any("error", err),
			)
			return fmt.Errorf("listen otlp http %s: %w", cfg.OTLP.HTTP.Addr, err)
		}
		otlpHTTPServer = telemetry.NewOTLPHTTPServer(cfg.OTLP.HTTP.Addr, normalizer, correlator, baseLogger)
	}

	if cfg.OTLP.GRPC.Enabled {
		otlpGRPCLn, err = net.Listen("tcp", cfg.OTLP.GRPC.Addr)
		if err != nil {
			_ = ln.Close()
			if otlpHTTPLn != nil {
				_ = otlpHTTPLn.Close()
			}
			logger.Error("failed to bind otlp grpc listener",
				slog.String("addr", cfg.OTLP.GRPC.Addr),
				slog.Any("error", err),
			)
			return fmt.Errorf("listen otlp grpc %s: %w", cfg.OTLP.GRPC.Addr, err)
		}
		otlpGRPCServer = telemetry.NewOTLPGRPCServer(normalizer, correlator, baseLogger)
	}

	if cfg.TrapGRPC.Enabled {
		trapGRPCLn, err = net.Listen("tcp", cfg.TrapGRPC.Addr)
		if err != nil {
			_ = ln.Close()
			if otlpHTTPLn != nil {
				_ = otlpHTTPLn.Close()
			}
			if otlpGRPCLn != nil {
				_ = otlpGRPCLn.Close()
			}
			logger.Error("failed to bind trap grpc listener",
				slog.String("addr", cfg.TrapGRPC.Addr),
				slog.Any("error", err),
			)
			return fmt.Errorf("listen trap grpc %s: %w", cfg.TrapGRPC.Addr, err)
		}
		trapGRPCServer = grpctransport.NewTrapServer(chaosEngine, registry, baseLogger)
	}

	errCh := make(chan error, 4)
	go func() {
		if serveErr := httpServer.Serve(ln); serveErr != nil && !errors.Is(serveErr, stdhttp.ErrServerClosed) {
			errCh <- fmt.Errorf("http server error: %w", serveErr)
			return
		}
		errCh <- nil
	}()

	if otlpHTTPServer != nil {
		go func() {
			if serveErr := otlpHTTPServer.Serve(otlpHTTPLn); serveErr != nil && !errors.Is(serveErr, stdhttp.ErrServerClosed) {
				errCh <- fmt.Errorf("otlp http server error: %w", serveErr)
				return
			}
			errCh <- nil
		}()
	}

	if otlpGRPCServer != nil {
		go func() {
			if serveErr := otlpGRPCServer.Serve(otlpGRPCLn); serveErr != nil {
				errCh <- fmt.Errorf("otlp grpc server error: %w", serveErr)
				return
			}
			errCh <- nil
		}()
	}

	if trapGRPCServer != nil {
		go func() {
			if serveErr := trapGRPCServer.Serve(trapGRPCLn); serveErr != nil {
				errCh <- fmt.Errorf("trap grpc server error: %w", serveErr)
				return
			}
			errCh <- nil
		}()
	}

	// Mark readiness only after all listeners are bound and serving.
	health.SetReady(true)
	logger.Info("traceguard controller started",
		slog.String("http_addr", ln.Addr().String()),
		slog.String("chaos_mode", cfg.Chaos.DefaultMode),
		slog.Bool("chaos_enabled", cfg.Chaos.Enabled),
	)

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case serveErr := <-errCh:
		if serveErr != nil {
			runErr = serveErr
			logger.Error("server stopped unexpectedly", slog.Any("error", serveErr))
		}
	}

	// Mark unready immediately so probes stop routing new traffic during drain.
	health.SetReady(false)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()

	if shutdownErr := httpServer.Shutdown(shutdownCtx); shutdownErr != nil {
		logger.Error("graceful http shutdown failed", slog.Any("error", shutdownErr))
		if runErr == nil {
			runErr = fmt.Errorf("http server shutdown: %w", shutdownErr)
		}
	}
	if otlpHTTPServer != nil {
		if shutdownErr := otlpHTTPServer.Shutdown(shutdownCtx); shutdownErr != nil {
			logger.Error("graceful otlp http shutdown failed", slog.Any("error", shutdownErr))
			if runErr == nil {
				runErr = fmt.Errorf("otlp http server shutdown: %w", shutdownErr)
			}
		}
	}
	if otlpGRPCServer != nil {
		otlpGRPCServer.GracefulStop()
	}
	if trapGRPCServer != nil {
		trapGRPCServer.GracefulStop()
	}
	if closeErr := correlator.Close(shutdownCtx); closeErr != nil {
		logger.Error("correlator drain failed", slog.Any("error", closeErr))
		if runErr == nil {
			runErr = fmt.Errorf("correlator close: %w", closeErr)
		}
	}

	if runErr == nil {
		logger.Info("traceguard controller stopped cleanly")
	}

	return runErr
}
