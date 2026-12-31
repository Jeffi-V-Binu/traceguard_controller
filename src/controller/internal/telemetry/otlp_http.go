package telemetry

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/traceguard/controller/internal/domain"
)

const (
	contentTypeProtobuf = "application/x-protobuf"
	contentTypeJSON     = "application/json"
)

// OTLPHTTPServer serves OTLP/HTTP trace and log ingestion endpoints (/v1/traces, /v1/logs).
type OTLPHTTPServer struct {
	httpServer *http.Server
	mux        *http.ServeMux
	normalizer *Normalizer
	ingestor   domain.TelemetryIngestor
	logger     *slog.Logger
}

// NewOTLPHTTPServer constructs an OTLP/HTTP receiver bound to addr.
func NewOTLPHTTPServer(
	addr string,
	normalizer *Normalizer,
	ingestor domain.TelemetryIngestor,
	logger *slog.Logger,
) *OTLPHTTPServer {
	if normalizer == nil {
		normalizer = NewNormalizer()
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &OTLPHTTPServer{
		mux:        http.NewServeMux(),
		normalizer: normalizer,
		ingestor:   ingestor,
		logger:     logger.With("component", "otlp_http"),
	}
	s.mux.HandleFunc("POST /v1/traces", s.handleTraces)
	s.mux.HandleFunc("POST /v1/logs", s.handleLogs)

	s.httpServer = &http.Server{
		Addr:         addr,
		Handler:      s.mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}
	return s
}

// Handler returns the underlying HTTP handler (useful for httptest).
func (s *OTLPHTTPServer) Handler() http.Handler {
	return s.mux
}

// Serve accepts incoming connections on ln.
func (s *OTLPHTTPServer) Serve(ln net.Listener) error {
	return s.httpServer.Serve(ln)
}

// Shutdown gracefully stops the OTLP/HTTP server.
func (s *OTLPHTTPServer) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

func (s *OTLPHTTPServer) handleTraces(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		http.Error(w, "failed to read request body: "+err.Error(), http.StatusBadRequest)
		return
	}

	ct := normalizeContentType(r.Header.Get("Content-Type"))
	var req coltracepb.ExportTraceServiceRequest
	if err := unmarshalOTLP(ct, body, &req); err != nil {
		status := http.StatusBadRequest
		if ct != contentTypeProtobuf && ct != contentTypeJSON {
			status = http.StatusUnsupportedMediaType
		}
		http.Error(w, err.Error(), status)
		return
	}

	spans := s.normalizer.NormalizeTraces(&req)
	if s.ingestor != nil && len(spans) > 0 {
		if err := s.ingestor.IngestSpans(r.Context(), spans); err != nil {
			s.logger.Error("failed to ingest spans", slog.Any("error", err))
		}
	}

	writeOTLPResponse(w, ct, &coltracepb.ExportTraceServiceResponse{})
}

func (s *OTLPHTTPServer) handleLogs(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		http.Error(w, "failed to read request body: "+err.Error(), http.StatusBadRequest)
		return
	}

	ct := normalizeContentType(r.Header.Get("Content-Type"))
	var req collogspb.ExportLogsServiceRequest
	if err := unmarshalOTLP(ct, body, &req); err != nil {
		status := http.StatusBadRequest
		if ct != contentTypeProtobuf && ct != contentTypeJSON {
			status = http.StatusUnsupportedMediaType
		}
		http.Error(w, err.Error(), status)
		return
	}

	logs := s.normalizer.NormalizeLogs(&req)
	if s.ingestor != nil && len(logs) > 0 {
		if err := s.ingestor.IngestLogs(r.Context(), logs); err != nil {
			s.logger.Error("failed to ingest logs", slog.Any("error", err))
		}
	}

	writeOTLPResponse(w, ct, &collogspb.ExportLogsServiceResponse{})
}

func readBody(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	var reader io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		reader = gz
	}
	return io.ReadAll(reader)
}

func normalizeContentType(header string) string {
	if strings.TrimSpace(header) == "" {
		return contentTypeProtobuf
	}
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(header))
	}
	return strings.ToLower(mediaType)
}

func unmarshalOTLP(contentType string, data []byte, msg proto.Message) error {
	switch contentType {
	case contentTypeProtobuf:
		return proto.Unmarshal(data, msg)
	case contentTypeJSON:
		return protojson.Unmarshal(data, msg)
	default:
		return &unsupportedMediaTypeError{mediaType: contentType}
	}
}

type unsupportedMediaTypeError struct {
	mediaType string
}

func (e *unsupportedMediaTypeError) Error() string {
	return "unsupported content type: " + e.mediaType
}

func writeOTLPResponse(w http.ResponseWriter, contentType string, msg proto.Message) {
	var (
		payload []byte
		err     error
	)
	switch contentType {
	case contentTypeJSON:
		payload, err = protojson.Marshal(msg)
		w.Header().Set("Content-Type", contentTypeJSON)
	default:
		payload, err = proto.Marshal(msg)
		w.Header().Set("Content-Type", contentTypeProtobuf)
	}
	if err != nil {
		http.Error(w, "failed to encode response", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}
