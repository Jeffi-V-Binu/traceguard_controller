package analyst

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
)

const (
	defaultMinStackLength   = 16
	defaultErrorSeverityMin = int32(17) // OTel SeverityNumber ERROR starts at 17
)

var defaultFallbackKeywords = []string{
	"fallback",
	"retry",
	"retrying",
	"circuit",
	"degraded",
	"cache",
	"cached",
	"recovered",
}

// DefaultClassifier is the baseline rule-based implementation of domain.BlockClassifier.
// Teammate 3 (Telemetry Analyst) can extend or replace this implementation inside
// internal/analyst/ without modifying any other package.
type DefaultClassifier struct {
	bus              domain.EventBus
	logger           *slog.Logger
	fallbackKeywords []string
	minStackLength   int
	errorSeverityMin int32
}

// NewClassifier constructs the Telemetry Analyst BlockClassifier.
// This is the single constructor called by cmd/controller/main.go.
func NewClassifier(cfg config.AnalystConfig, bus domain.EventBus, logger *slog.Logger) domain.BlockClassifier {
	if logger == nil {
		logger = slog.Default()
	}

	c := &DefaultClassifier{
		bus:              bus,
		logger:           logger.With(slog.String("component", "analyst")),
		fallbackKeywords: append([]string(nil), defaultFallbackKeywords...),
		minStackLength:   defaultMinStackLength,
		errorSeverityMin: defaultErrorSeverityMin,
	}

	c.applyParams(cfg.Params)
	return c
}

func (c *DefaultClassifier) applyParams(params map[string]any) {
	if len(params) == 0 {
		return
	}

	if raw, ok := params["fallback_keywords"]; ok {
		switch v := raw.(type) {
		case []string:
			if kw := normalizeKeywords(v); len(kw) > 0 {
				c.fallbackKeywords = kw
			}
		case []any:
			strs := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok {
					strs = append(strs, s)
				}
			}
			if kw := normalizeKeywords(strs); len(kw) > 0 {
				c.fallbackKeywords = kw
			}
		}
	}

	if raw, ok := params["min_stack_length"]; ok {
		if n, ok := toInt(raw); ok && n >= 0 {
			c.minStackLength = n
		}
	}

	if raw, ok := params["error_severity_min"]; ok {
		if n, ok := toInt(raw); ok && n > 0 {
			c.errorSeverityMin = int32(n)
		}
	}
}

// Classify analyzes a correlated TraceBundle and returns a resilience classification.
func (c *DefaultClassifier) Classify(_ context.Context, bundle domain.TraceBundle) (domain.ClassificationResult, error) {
	res := domain.ClassificationResult{
		BlockID:      bundle.ChaosEvent.BlockID,
		ServiceName:  bundle.ChaosEvent.ServiceName,
		InjectionID:  bundle.ChaosEvent.InjectionID,
		TraceID:      bundle.ChaosEvent.TraceID,
		ClassifiedAt: time.Now().UTC(),
	}

	if len(bundle.Spans) == 0 && len(bundle.Logs) == 0 {
		res.Category = domain.CategoryUnclassified
		res.Confidence = 0.0
		res.Reason = "insufficient telemetry: no spans or logs in trace bundle"
		res.Evidence = map[string]any{
			"span_count": 0,
			"log_count":  0,
		}
		return res, nil
	}

	httpStatus := extractHTTPStatus(bundle)
	hasSpanError := hasErrorSpan(bundle)
	exceptionEventCount, hasSpanStack := inspectSpanEvents(bundle, c.minStackLength)
	errorLogCount, hasLogStack, logFallback := inspectLogs(bundle.Logs, c.errorSeverityMin, c.minStackLength, c.fallbackKeywords)
	spanFallback := inspectFallbackSpans(bundle.Spans, c.fallbackKeywords)

	hasErrorLog := errorLogCount > 0
	hasStack := hasSpanStack || hasLogStack
	hasFallback := logFallback != "" || spanFallback != ""

	isFailure := httpStatus >= 500 || (httpStatus == 0 && hasSpanError)

	res.HTTPStatus = httpStatus
	res.HasErrorLog = hasErrorLog
	res.HasStack = hasStack

	evidence := map[string]any{
		"span_count":            len(bundle.Spans),
		"log_count":             len(bundle.Logs),
		"error_log_count":       errorLogCount,
		"exception_event_count": exceptionEventCount,
		"has_span_error":        hasSpanError,
		"has_fallback":          hasFallback,
	}
	if spanFallback != "" {
		evidence["fallback_span"] = spanFallback
	}
	if logFallback != "" {
		evidence["fallback_keyword"] = logFallback
	}
	res.Evidence = evidence

	switch {
	case isFailure && (hasErrorLog || hasStack):
		res.Category = domain.CategoryDebuggable
		res.Confidence = 0.90
		if httpStatus >= 500 {
			res.Reason = fmt.Sprintf("HTTP %d failure surfaced with error log or stack trace", httpStatus)
		} else {
			res.Reason = "span ERROR status surfaced with error log or stack trace"
		}
	case isFailure:
		res.Category = domain.CategoryObservable
		res.Confidence = 0.85
		if httpStatus >= 500 {
			res.Reason = fmt.Sprintf("HTTP %d failure surfaced without error logs or stack trace", httpStatus)
		} else {
			res.Reason = "span ERROR status surfaced without error logs or stack trace"
		}
	case hasFallback:
		res.Category = domain.CategoryResilient
		res.Confidence = 0.90
		res.Reason = "non-error outcome with fallback or retry evidence"
	default:
		res.Category = domain.CategorySilent
		res.Confidence = 0.85
		if httpStatus > 0 {
			res.Reason = fmt.Sprintf("HTTP %d outcome with no error log, stack trace, or fallback evidence", httpStatus)
		} else {
			res.Reason = "non-error outcome with no error log, stack trace, or fallback evidence"
		}
	}

	return res, nil
}

func extractHTTPStatus(bundle domain.TraceBundle) int {
	if bundle.RootSpan != nil && bundle.RootSpan.HTTPStatus > 0 {
		return bundle.RootSpan.HTTPStatus
	}
	for _, s := range bundle.Spans {
		if s.HTTPStatus > 0 {
			return s.HTTPStatus
		}
	}
	return 0
}

func hasErrorSpan(bundle domain.TraceBundle) bool {
	if bundle.RootSpan != nil && strings.EqualFold(bundle.RootSpan.StatusCode, "ERROR") {
		return true
	}
	for _, s := range bundle.Spans {
		if strings.EqualFold(s.StatusCode, "ERROR") {
			return true
		}
	}
	return false
}

func inspectSpanEvents(bundle domain.TraceBundle, minStackLen int) (eventCount int, hasStack bool) {
	check := func(events []domain.SpanEvent) {
		for _, ev := range events {
			if strings.EqualFold(ev.Name, "exception") {
				eventCount++
				if raw, ok := ev.Attributes["exception.stacktrace"]; ok {
					if st, ok := raw.(string); ok && len(strings.TrimSpace(st)) >= minStackLen {
						hasStack = true
					}
				}
			}
		}
	}
	if bundle.RootSpan != nil {
		check(bundle.RootSpan.Events)
	}
	for _, s := range bundle.Spans {
		check(s.Events)
	}
	return eventCount, hasStack
}

func inspectLogs(logs []domain.NormalizedLog, errorSeverityMin int32, minStackLen int, keywords []string) (errorCount int, hasStack bool, matchedFallback string) {
	for _, l := range logs {
		sev := strings.ToUpper(strings.TrimSpace(l.SeverityText))
		isErr := sev == "ERROR" || sev == "ERR" || sev == "FATAL" || sev == "CRITICAL" || l.SeverityNum >= errorSeverityMin
		if isErr {
			errorCount++
		}

		if !hasStack {
			if raw, ok := l.Attributes["exception.stacktrace"]; ok {
				if st, ok := raw.(string); ok && len(strings.TrimSpace(st)) >= minStackLen {
					hasStack = true
				}
			}
			if !hasStack && len(l.Body) >= minStackLen {
				lowerBody := strings.ToLower(l.Body)
				if strings.Contains(lowerBody, "\n    at ") || strings.Contains(lowerBody, "traceback") || strings.Contains(lowerBody, "stacktrace") {
					hasStack = true
				}
			}
		}

		if matchedFallback == "" {
			matchedFallback = matchKeyword(l.Body, keywords)
		}
	}
	return errorCount, hasStack, matchedFallback
}

func inspectFallbackSpans(spans []domain.NormalizedSpan, keywords []string) string {
	for _, s := range spans {
		if strings.EqualFold(s.StatusCode, "ERROR") {
			continue
		}
		if kw := matchKeyword(s.Name, keywords); kw != "" {
			return s.Name
		}
	}
	return ""
}

func matchKeyword(text string, keywords []string) string {
	lower := strings.ToLower(text)
	for _, kw := range keywords {
		if kw != "" && strings.Contains(lower, kw) {
			return kw
		}
	}
	return ""
}

func normalizeKeywords(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.ToLower(strings.TrimSpace(s))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
