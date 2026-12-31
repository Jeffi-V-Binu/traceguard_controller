package telemetry

import (
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/traceguard/controller/internal/domain"
)

// Normalizer converts raw OTLP protobuf requests into protocol-agnostic domain models.
type Normalizer struct{}

// NewNormalizer creates a new OTLP Normalizer.
func NewNormalizer() *Normalizer {
	return &Normalizer{}
}

// NormalizeTraces converts an ExportTraceServiceRequest into normalized domain spans.
func (n *Normalizer) NormalizeTraces(req *coltracepb.ExportTraceServiceRequest) []domain.NormalizedSpan {
	if req == nil {
		return nil
	}

	var out []domain.NormalizedSpan
	for _, rs := range req.GetResourceSpans() {
		serviceName := extractServiceName(rs.GetResource().GetAttributes())
		for _, ss := range rs.GetScopeSpans() {
			for _, sp := range ss.GetSpans() {
				attrs := keyValuesToMap(sp.GetAttributes())
				events := make([]domain.SpanEvent, 0, len(sp.GetEvents()))
				for _, ev := range sp.GetEvents() {
					events = append(events, domain.SpanEvent{
						Name:       ev.GetName(),
						Timestamp:  unixNanoToTime(ev.GetTimeUnixNano()),
						Attributes: keyValuesToMap(ev.GetAttributes()),
					})
				}

				statusCode := "UNSET"
				statusMsg := ""
				if st := sp.GetStatus(); st != nil {
					statusMsg = st.GetMessage()
					switch st.GetCode() {
					case tracepb.Status_STATUS_CODE_OK:
						statusCode = "OK"
					case tracepb.Status_STATUS_CODE_ERROR:
						statusCode = "ERROR"
					default:
						statusCode = "UNSET"
					}
				}

				out = append(out, domain.NormalizedSpan{
					TraceID:       encodeHexID(sp.GetTraceId()),
					SpanID:        encodeHexID(sp.GetSpanId()),
					ParentSpanID:  encodeHexID(sp.GetParentSpanId()),
					ServiceName:   serviceName,
					Name:          sp.GetName(),
					Kind:          spanKindToString(sp.GetKind()),
					StartTime:     unixNanoToTime(sp.GetStartTimeUnixNano()),
					EndTime:       unixNanoToTime(sp.GetEndTimeUnixNano()),
					StatusCode:    statusCode,
					StatusMessage: statusMsg,
					HTTPStatus:    extractHTTPStatus(attrs),
					Attributes:    attrs,
					Events:        events,
				})
			}
		}
	}

	return out
}

// NormalizeLogs converts an ExportLogsServiceRequest into normalized domain logs.
func (n *Normalizer) NormalizeLogs(req *collogspb.ExportLogsServiceRequest) []domain.NormalizedLog {
	if req == nil {
		return nil
	}

	var out []domain.NormalizedLog
	for _, rl := range req.GetResourceLogs() {
		serviceName := extractServiceName(rl.GetResource().GetAttributes())
		for _, sl := range rl.GetScopeLogs() {
			for _, lr := range sl.GetLogRecords() {
				ts := lr.GetTimeUnixNano()
				if ts == 0 {
					ts = lr.GetObservedTimeUnixNano()
				}
				out = append(out, domain.NormalizedLog{
					TraceID:      encodeHexID(lr.GetTraceId()),
					SpanID:       encodeHexID(lr.GetSpanId()),
					ServiceName:  serviceName,
					Timestamp:    unixNanoToTime(ts),
					SeverityText: lr.GetSeverityText(),
					SeverityNum:  int32(lr.GetSeverityNumber()),
					Body:         anyValueToString(lr.GetBody()),
					Attributes:   keyValuesToMap(lr.GetAttributes()),
				})
			}
		}
	}

	return out
}

func encodeHexID(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return hex.EncodeToString(b)
}

func unixNanoToTime(ns uint64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(ns)).UTC()
}

func spanKindToString(k tracepb.Span_SpanKind) string {
	switch k {
	case tracepb.Span_SPAN_KIND_INTERNAL:
		return "INTERNAL"
	case tracepb.Span_SPAN_KIND_SERVER:
		return "SERVER"
	case tracepb.Span_SPAN_KIND_CLIENT:
		return "CLIENT"
	case tracepb.Span_SPAN_KIND_PRODUCER:
		return "PRODUCER"
	case tracepb.Span_SPAN_KIND_CONSUMER:
		return "CONSUMER"
	default:
		return "UNSPECIFIED"
	}
}

func extractServiceName(attrs []*commonpb.KeyValue) string {
	for _, kv := range attrs {
		if kv.GetKey() == "service.name" {
			return anyValueToString(kv.GetValue())
		}
	}
	return ""
}

// extractHTTPStatus checks both modern (http.response.status_code) and legacy
// (http.status_code) OTel semantic conventions.
func extractHTTPStatus(attrs map[string]any) int {
	if len(attrs) == 0 {
		return 0
	}
	for _, key := range []string{"http.response.status_code", "http.status_code"} {
		if raw, ok := attrs[key]; ok {
			if status, ok := toInt(raw); ok && status > 0 {
				return status
			}
		}
	}
	return 0
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		return int(n), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func keyValuesToMap(kvs []*commonpb.KeyValue) map[string]any {
	if len(kvs) == 0 {
		return nil
	}
	m := make(map[string]any, len(kvs))
	for _, kv := range kvs {
		m[kv.GetKey()] = anyValueToNative(kv.GetValue())
	}
	return m
}

func anyValueToNative(v *commonpb.AnyValue) any {
	if v == nil || v.Value == nil {
		return nil
	}
	switch val := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return val.StringValue
	case *commonpb.AnyValue_BoolValue:
		return val.BoolValue
	case *commonpb.AnyValue_IntValue:
		return val.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return val.DoubleValue
	case *commonpb.AnyValue_BytesValue:
		return val.BytesValue
	case *commonpb.AnyValue_ArrayValue:
		if val.ArrayValue == nil {
			return []any{}
		}
		arr := make([]any, 0, len(val.ArrayValue.GetValues()))
		for _, elem := range val.ArrayValue.GetValues() {
			arr = append(arr, anyValueToNative(elem))
		}
		return arr
	case *commonpb.AnyValue_KvlistValue:
		if val.KvlistValue == nil {
			return map[string]any{}
		}
		return keyValuesToMap(val.KvlistValue.GetValues())
	default:
		return nil
	}
}

func anyValueToString(v *commonpb.AnyValue) string {
	if v == nil || v.Value == nil {
		return ""
	}
	switch val := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return val.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(val.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(val.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(val.DoubleValue, 'f', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return string(val.BytesValue)
	default:
		return v.String()
	}
}
