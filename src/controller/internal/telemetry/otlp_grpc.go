package telemetry

import (
	"context"
	"log/slog"
	"net"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"

	"github.com/traceguard/controller/internal/domain"
)

// OTLPGRPCServer serves OTLP/gRPC TraceService and LogsService ingestion.
type OTLPGRPCServer struct {
	grpcServer *grpc.Server
	normalizer *Normalizer
	ingestor   domain.TelemetryIngestor
	logger     *slog.Logger
}

// NewOTLPGRPCServer constructs an OTLP/gRPC server backed by normalizer and ingestor.
func NewOTLPGRPCServer(
	normalizer *Normalizer,
	ingestor domain.TelemetryIngestor,
	logger *slog.Logger,
) *OTLPGRPCServer {
	if normalizer == nil {
		normalizer = NewNormalizer()
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &OTLPGRPCServer{
		grpcServer: grpc.NewServer(),
		normalizer: normalizer,
		ingestor:   ingestor,
		logger:     logger.With("component", "otlp_grpc"),
	}
	coltracepb.RegisterTraceServiceServer(s.grpcServer, &traceServiceAdapter{parent: s})
	collogspb.RegisterLogsServiceServer(s.grpcServer, &logsServiceAdapter{parent: s})
	return s
}

// Serve accepts incoming gRPC connections on ln.
func (s *OTLPGRPCServer) Serve(ln net.Listener) error {
	return s.grpcServer.Serve(ln)
}

// GracefulStop gracefully stops the OTLP/gRPC server.
func (s *OTLPGRPCServer) GracefulStop() {
	s.grpcServer.GracefulStop()
}

// Stop immediately stops the OTLP/gRPC server.
func (s *OTLPGRPCServer) Stop() {
	s.grpcServer.Stop()
}

type traceServiceAdapter struct {
	coltracepb.UnimplementedTraceServiceServer
	parent *OTLPGRPCServer
}

func (a *traceServiceAdapter) Export(ctx context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	spans := a.parent.normalizer.NormalizeTraces(req)
	if a.parent.ingestor != nil && len(spans) > 0 {
		if err := a.parent.ingestor.IngestSpans(ctx, spans); err != nil {
			a.parent.logger.Error("failed to ingest spans via grpc", slog.Any("error", err))
		}
	}
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

type logsServiceAdapter struct {
	collogspb.UnimplementedLogsServiceServer
	parent *OTLPGRPCServer
}

func (a *logsServiceAdapter) Export(ctx context.Context, req *collogspb.ExportLogsServiceRequest) (*collogspb.ExportLogsServiceResponse, error) {
	logs := a.parent.normalizer.NormalizeLogs(req)
	if a.parent.ingestor != nil && len(logs) > 0 {
		if err := a.parent.ingestor.IngestLogs(ctx, logs); err != nil {
			a.parent.logger.Error("failed to ingest logs via grpc", slog.Any("error", err))
		}
	}
	return &collogspb.ExportLogsServiceResponse{}, nil
}
