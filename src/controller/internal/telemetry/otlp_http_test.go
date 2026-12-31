package telemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/traceguard/controller/internal/domain"
)

type spyIngestor struct {
	mu    sync.Mutex
	spans []domain.NormalizedSpan
	logs  []domain.NormalizedLog
}

func (s *spyIngestor) IngestSpans(_ context.Context, spans []domain.NormalizedSpan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, spans...)
	return nil
}

func (s *spyIngestor) IngestLogs(_ context.Context, logs []domain.NormalizedLog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, logs...)
	return nil
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		t.Fatalf("gzip write failed: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close failed: %v", err)
	}
	return buf.Bytes()
}

func sampleTraceReq() *coltracepb.ExportTraceServiceRequest {
	return &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "http-svc")},
				},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Spans: []*tracepb.Span{
							{
								TraceId: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
								SpanId:  []byte{1, 2, 3, 4, 5, 6, 7, 8},
								Name:    "GET /health",
								Kind:    tracepb.Span_SPAN_KIND_SERVER,
							},
						},
					},
				},
			},
		},
	}
}

func sampleLogsReq() *collogspb.ExportLogsServiceRequest {
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "http-svc")},
				},
				ScopeLogs: []*logspb.ScopeLogs{
					{
						LogRecords: []*logspb.LogRecord{
							{
								TraceId:      []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
								SeverityText: "ERROR",
								Body:         &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "err"}},
							},
						},
					},
				},
			},
		},
	}
}

func TestOTLPHTTP_TracesAndLogs_ProtobufJSONGzip(t *testing.T) {
	ing := &spyIngestor{}
	srv := NewOTLPHTTPServer(":0", NewNormalizer(), ing, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Traces protobuf
	pbTrace, err := proto.Marshal(sampleTraceReq())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/v1/traces", contentTypeProtobuf, bytes.NewReader(pbTrace))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("traces protobuf: got %d, want 200", resp.StatusCode)
	}

	// 2. Traces JSON + gzip
	jsonTrace, err := protojson.Marshal(sampleTraceReq())
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/traces", bytes.NewReader(gzipBytes(t, jsonTrace)))
	req.Header.Set("Content-Type", contentTypeJSON)
	req.Header.Set("Content-Encoding", "gzip")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("traces json+gzip: got %d, want 200", resp.StatusCode)
	}

	// 3. Logs protobuf + gzip
	pbLogs, err := proto.Marshal(sampleLogsReq())
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/logs", bytes.NewReader(gzipBytes(t, pbLogs)))
	req.Header.Set("Content-Type", contentTypeProtobuf)
	req.Header.Set("Content-Encoding", "gzip")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logs protobuf+gzip: got %d, want 200", resp.StatusCode)
	}

	// 4. Logs JSON
	jsonLogs, err := protojson.Marshal(sampleLogsReq())
	if err != nil {
		t.Fatal(err)
	}
	resp, err = http.Post(ts.URL+"/v1/logs", contentTypeJSON, bytes.NewReader(jsonLogs))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logs json: got %d, want 200", resp.StatusCode)
	}

	ing.mu.Lock()
	defer ing.mu.Unlock()
	if len(ing.spans) != 2 {
		t.Errorf("expected 2 ingested spans, got %d", len(ing.spans))
	}
	if len(ing.logs) != 2 {
		t.Errorf("expected 2 ingested logs, got %d", len(ing.logs))
	}
}

func TestOTLPHTTP_ErrorHandling(t *testing.T) {
	srv := NewOTLPHTTPServer(":0", NewNormalizer(), &spyIngestor{}, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Malformed JSON -> 400
	resp, err := http.Post(ts.URL+"/v1/traces", contentTypeJSON, bytes.NewBufferString("{bad json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed json: got %d, want 400", resp.StatusCode)
	}

	// Malformed protobuf -> 400
	resp, err = http.Post(ts.URL+"/v1/logs", contentTypeProtobuf, bytes.NewBuffer([]byte{0xff, 0xff, 0xff}))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed protobuf: got %d, want 400", resp.StatusCode)
	}

	// Bad gzip -> 400
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/traces", bytes.NewBufferString("not-gzip"))
	req.Header.Set("Content-Type", contentTypeProtobuf)
	req.Header.Set("Content-Encoding", "gzip")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad gzip: got %d, want 400", resp.StatusCode)
	}

	// Unsupported content type -> 415
	resp, err = http.Post(ts.URL+"/v1/traces", "text/plain", bytes.NewBufferString("hi"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("unsupported content type: got %d, want 415", resp.StatusCode)
	}

	// Wrong HTTP method -> 405
	resp, err = http.Get(ts.URL + "/v1/traces")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("wrong method GET: got %d, want 405", resp.StatusCode)
	}
}
