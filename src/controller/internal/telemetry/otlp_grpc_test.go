package telemetry

import (
	"context"
	"net"
	"testing"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestOTLPGRPC_TracesAndLogsExport(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer ln.Close()

	ing := &spyIngestor{}
	srv := NewOTLPGRPCServer(NewNormalizer(), ing, nil)
	go func() {
		_ = srv.Serve(ln)
	}()
	defer srv.GracefulStop()

	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("failed to dial grpc: %v", err)
	}
	defer conn.Close()

	traceClient := coltracepb.NewTraceServiceClient(conn)
	logsClient := collogspb.NewLogsServiceClient(conn)

	if _, err := traceClient.Export(context.Background(), sampleTraceReq()); err != nil {
		t.Fatalf("TraceService.Export failed: %v", err)
	}
	if _, err := logsClient.Export(context.Background(), sampleLogsReq()); err != nil {
		t.Fatalf("LogsService.Export failed: %v", err)
	}

	ing.mu.Lock()
	defer ing.mu.Unlock()
	if len(ing.spans) != 1 || ing.spans[0].ServiceName != "http-svc" {
		t.Errorf("unexpected grpc ingested spans: %+v", ing.spans)
	}
	if len(ing.logs) != 1 || ing.logs[0].SeverityText != "ERROR" {
		t.Errorf("unexpected grpc ingested logs: %+v", ing.logs)
	}
}

func TestOTLPGRPC_EmptyAndNilIngestor(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer ln.Close()

	srv := NewOTLPGRPCServer(nil, nil, nil)
	go func() {
		_ = srv.Serve(ln)
	}()
	defer srv.Stop()

	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("failed to dial grpc: %v", err)
	}
	defer conn.Close()

	traceClient := coltracepb.NewTraceServiceClient(conn)
	logsClient := collogspb.NewLogsServiceClient(conn)

	if _, err := traceClient.Export(context.Background(), &coltracepb.ExportTraceServiceRequest{}); err != nil {
		t.Fatalf("empty TraceService.Export failed: %v", err)
	}
	if _, err := logsClient.Export(context.Background(), &collogspb.ExportLogsServiceRequest{}); err != nil {
		t.Fatalf("empty LogsService.Export failed: %v", err)
	}
}
