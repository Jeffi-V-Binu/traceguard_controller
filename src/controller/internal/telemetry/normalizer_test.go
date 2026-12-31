package telemetry

import (
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

func strAttr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{
		Key:   k,
		Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}},
	}
}

func intAttr(k string, v int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{
		Key:   k,
		Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}},
	}
}

func TestNormalizer_NilAndEmptyRequests(t *testing.T) {
	n := NewNormalizer()

	if got := n.NormalizeTraces(nil); got != nil {
		t.Fatalf("expected nil for nil trace request, got %v", got)
	}
	if got := n.NormalizeTraces(&coltracepb.ExportTraceServiceRequest{}); len(got) != 0 {
		t.Fatalf("expected empty slice for empty trace request, got %d", len(got))
	}
	if got := n.NormalizeLogs(nil); got != nil {
		t.Fatalf("expected nil for nil logs request, got %v", got)
	}
	if got := n.NormalizeLogs(&collogspb.ExportLogsServiceRequest{}); len(got) != 0 {
		t.Fatalf("expected empty slice for empty logs request, got %d", len(got))
	}
}

func TestNormalizer_HexEncodingAndServiceName(t *testing.T) {
	n := NewNormalizer()
	traceID := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	spanID := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00, 0x11}
	parentID := []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}

	req := &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "payments-api")},
				},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Spans: []*tracepb.Span{
							{
								TraceId:           traceID,
								SpanId:            spanID,
								ParentSpanId:      parentID,
								Name:              "POST /pay",
								Kind:              tracepb.Span_SPAN_KIND_SERVER,
								StartTimeUnixNano: uint64(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano()),
								EndTimeUnixNano:   uint64(time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC).UnixNano()),
							},
						},
					},
				},
			},
		},
	}

	spans := n.NormalizeTraces(req)
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	sp := spans[0]
	if sp.TraceID != "0102030405060708090a0b0c0d0e0f10" {
		t.Errorf("unexpected TraceID: %q", sp.TraceID)
	}
	if sp.SpanID != "aabbccddeeff0011" {
		t.Errorf("unexpected SpanID: %q", sp.SpanID)
	}
	if sp.ParentSpanID != "1122334455667788" {
		t.Errorf("unexpected ParentSpanID: %q", sp.ParentSpanID)
	}
	if sp.ServiceName != "payments-api" {
		t.Errorf("unexpected ServiceName: %q", sp.ServiceName)
	}
	if sp.Kind != "SERVER" {
		t.Errorf("unexpected Kind: %q", sp.Kind)
	}
	if sp.StatusCode != "UNSET" {
		t.Errorf("unexpected default StatusCode: %q", sp.StatusCode)
	}
}

func TestNormalizer_HTTPStatusSemconv(t *testing.T) {
	n := NewNormalizer()
	cases := []struct {
		name string
		attrs []*commonpb.KeyValue
		want int
	}{
		{
			name:  "modern http.response.status_code",
			attrs: []*commonpb.KeyValue{intAttr("http.response.status_code", 503)},
			want:  503,
		},
		{
			name:  "legacy http.status_code",
			attrs: []*commonpb.KeyValue{intAttr("http.status_code", 500)},
			want:  500,
		},
		{
			name: "modern takes precedence over legacy",
			attrs: []*commonpb.KeyValue{
				intAttr("http.response.status_code", 200),
				intAttr("http.status_code", 500),
			},
			want: 200,
		},
		{
			name:  "string status code",
			attrs: []*commonpb.KeyValue{strAttr("http.status_code", "404")},
			want:  404,
		},
		{
			name:  "invalid status code",
			attrs: []*commonpb.KeyValue{strAttr("http.status_code", "not-a-number")},
			want:  0,
		},
		{
			name:  "no status code",
			attrs: nil,
			want:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &coltracepb.ExportTraceServiceRequest{
				ResourceSpans: []*tracepb.ResourceSpans{
					{
						ScopeSpans: []*tracepb.ScopeSpans{
							{Spans: []*tracepb.Span{{Name: "op", Attributes: tc.attrs}}},
						},
					},
				},
			}
			spans := n.NormalizeTraces(req)
			if len(spans) != 1 {
				t.Fatalf("expected 1 span, got %d", len(spans))
			}
			if spans[0].HTTPStatus != tc.want {
				t.Errorf("got HTTPStatus=%d, want %d", spans[0].HTTPStatus, tc.want)
			}
		})
	}
}

func TestNormalizer_ExceptionEventsAndAttributesPreserved(t *testing.T) {
	n := NewNormalizer()
	req := &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "orders")},
				},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Spans: []*tracepb.Span{
							{
								Name: "db.query",
								Kind: tracepb.Span_SPAN_KIND_CLIENT,
								Status: &tracepb.Status{
									Code:    tracepb.Status_STATUS_CODE_ERROR,
									Message: "connection refused",
								},
								Attributes: []*commonpb.KeyValue{
									strAttr("traceguard.block_id", "blk_1"),
									{
										Key: "tags",
										Value: &commonpb.AnyValue{
											Value: &commonpb.AnyValue_ArrayValue{
												ArrayValue: &commonpb.ArrayValue{
													Values: []*commonpb.AnyValue{
														{Value: &commonpb.AnyValue_StringValue{StringValue: "a"}},
														{Value: &commonpb.AnyValue_StringValue{StringValue: "b"}},
													},
												},
											},
										},
									},
								},
								Events: []*tracepb.Span_Event{
									{
										Name:         "exception",
										TimeUnixNano: uint64(time.Now().UnixNano()),
										Attributes: []*commonpb.KeyValue{
											strAttr("exception.type", "TimeoutError"),
											strAttr("exception.message", "db timeout"),
											strAttr("exception.stacktrace", "Error: db timeout\n  at query.js:42"),
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	spans := n.NormalizeTraces(req)
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	sp := spans[0]
	if sp.StatusCode != "ERROR" || sp.StatusMessage != "connection refused" {
		t.Errorf("unexpected status: %s / %s", sp.StatusCode, sp.StatusMessage)
	}
	if sp.Attributes["traceguard.block_id"] != "blk_1" {
		t.Errorf("expected traceguard.block_id=blk_1, got %v", sp.Attributes["traceguard.block_id"])
	}
	if len(sp.Events) != 1 || sp.Events[0].Name != "exception" {
		t.Fatalf("expected 1 exception event, got %+v", sp.Events)
	}
	if sp.Events[0].Attributes["exception.stacktrace"] != "Error: db timeout\n  at query.js:42" {
		t.Errorf("stacktrace not preserved: %v", sp.Events[0].Attributes["exception.stacktrace"])
	}
}

func TestNormalizer_LogsNormalization(t *testing.T) {
	n := NewNormalizer()
	traceID := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	spanID := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	observed := uint64(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC).UnixNano())

	req := &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "auth-svc")},
				},
				ScopeLogs: []*logspb.ScopeLogs{
					{
						LogRecords: []*logspb.LogRecord{
							{
								TraceId:              traceID,
								SpanId:               spanID,
								ObservedTimeUnixNano: observed,
								SeverityText:         "ERROR",
								SeverityNumber:       logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
								Body:                 &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "boom"}},
								Attributes:           []*commonpb.KeyValue{strAttr("component", "login")},
							},
						},
					},
				},
			},
		},
	}

	logs := n.NormalizeLogs(req)
	if len(logs) != 1 {
		t.Fatalf("expected 1 log, got %d", len(logs))
	}
	lg := logs[0]
	if lg.TraceID != "0102030405060708090a0b0c0d0e0f10" {
		t.Errorf("unexpected log TraceID: %q", lg.TraceID)
	}
	if lg.SpanID != "0102030405060708" {
		t.Errorf("unexpected log SpanID: %q", lg.SpanID)
	}
	if lg.ServiceName != "auth-svc" || lg.SeverityText != "ERROR" || lg.Body != "boom" {
		t.Errorf("unexpected log fields: %+v", lg)
	}
	if lg.Timestamp.IsZero() {
		t.Errorf("expected ObservedTimeUnixNano fallback timestamp")
	}
	if lg.Attributes["component"] != "login" {
		t.Errorf("expected component=login, got %v", lg.Attributes["component"])
	}
}
