package analyst

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
)

func baseChaosEvent() domain.ChaosEvent {
	return domain.ChaosEvent{
		InjectionID: "inj-001",
		BlockID:     "block_1",
		ServiceName: "booking-svc",
		TraceID:     "0123456789abcdef0123456789abcdef",
		SpanID:      "0123456789abcdef",
		Injected:    true,
		Fault: &domain.FaultSpec{
			FaultType:    "DB_TIMEOUT",
			ErrorMessage: "connection timed out",
		},
		OccurredAt: time.Now().UTC(),
	}
}

func TestDefaultClassifier_AllCategories(t *testing.T) {
	c := NewClassifier(config.AnalystConfig{}, nil, nil)
	ctx := context.Background()

	tests := []struct {
		name         string
		bundle       domain.TraceBundle
		wantCategory domain.ResilienceCategory
		wantHTTP     int
		wantErrLog   bool
		wantStack    bool
		wantFallback bool
	}{
		{
			name: "unclassified when spans and logs empty",
			bundle: domain.TraceBundle{
				BundleID:   "b-unclassified",
				ChaosEvent: baseChaosEvent(),
			},
			wantCategory: domain.CategoryUnclassified,
			wantHTTP:     0,
			wantErrLog:   false,
			wantStack:    false,
			wantFallback: false,
		},
		{
			name: "silent HTTP 200 with no error log or fallback",
			bundle: domain.TraceBundle{
				BundleID:   "b-silent-200",
				ChaosEvent: baseChaosEvent(),
				RootSpan: &domain.NormalizedSpan{
					TraceID:    "0123456789abcdef0123456789abcdef",
					SpanID:     "1111111111111111",
					Name:       "POST /book",
					Kind:       "SERVER",
					StatusCode: "OK",
					HTTPStatus: 200,
				},
				Spans: []domain.NormalizedSpan{
					{
						TraceID:    "0123456789abcdef0123456789abcdef",
						SpanID:     "1111111111111111",
						Name:       "POST /book",
						Kind:       "SERVER",
						StatusCode: "OK",
						HTTPStatus: 200,
					},
				},
				Logs: []domain.NormalizedLog{
					{
						SeverityText: "INFO",
						SeverityNum:  9,
						Body:         "request completed",
					},
				},
			},
			wantCategory: domain.CategorySilent,
			wantHTTP:     200,
			wantErrLog:   false,
			wantStack:    false,
			wantFallback: false,
		},
		{
			name: "observable HTTP 500 with no error log or stacktrace",
			bundle: domain.TraceBundle{
				BundleID:   "b-observable-500",
				ChaosEvent: baseChaosEvent(),
				RootSpan: &domain.NormalizedSpan{
					Name:       "POST /book",
					Kind:       "SERVER",
					StatusCode: "ERROR",
					HTTPStatus: 500,
				},
				Spans: []domain.NormalizedSpan{
					{
						Name:       "POST /book",
						Kind:       "SERVER",
						StatusCode: "ERROR",
						HTTPStatus: 500,
					},
				},
			},
			wantCategory: domain.CategoryObservable,
			wantHTTP:     500,
			wantErrLog:   false,
			wantStack:    false,
			wantFallback: false,
		},
		{
			name: "debuggable HTTP 500 with OTel ERROR log",
			bundle: domain.TraceBundle{
				BundleID:   "b-debuggable-log",
				ChaosEvent: baseChaosEvent(),
				RootSpan: &domain.NormalizedSpan{
					Name:       "POST /book",
					Kind:       "SERVER",
					StatusCode: "ERROR",
					HTTPStatus: 500,
				},
				Spans: []domain.NormalizedSpan{
					{
						Name:       "POST /book",
						Kind:       "SERVER",
						StatusCode: "ERROR",
						HTTPStatus: 500,
					},
				},
				Logs: []domain.NormalizedLog{
					{
						SeverityText: "ERROR",
						SeverityNum:  17,
						Body:         "DB query failed: timeout",
					},
				},
			},
			wantCategory: domain.CategoryDebuggable,
			wantHTTP:     500,
			wantErrLog:   true,
			wantStack:    false,
			wantFallback: false,
		},
		{
			name: "debuggable HTTP 503 with exception span event stacktrace",
			bundle: domain.TraceBundle{
				BundleID:   "b-debuggable-stack",
				ChaosEvent: baseChaosEvent(),
				Spans: []domain.NormalizedSpan{
					{
						Name:       "db.query",
						Kind:       "CLIENT",
						StatusCode: "ERROR",
						HTTPStatus: 503,
						Events: []domain.SpanEvent{
							{
								Name: "exception",
								Attributes: map[string]any{
									"exception.stacktrace": "Error: DB timeout\n    at query (db.js:42:11)",
								},
							},
						},
					},
				},
			},
			wantCategory: domain.CategoryDebuggable,
			wantHTTP:     503,
			wantErrLog:   false,
			wantStack:    true,
			wantFallback: false,
		},
		{
			name: "resilient HTTP 200 with fallback keyword in log",
			bundle: domain.TraceBundle{
				BundleID:   "b-resilient-log",
				ChaosEvent: baseChaosEvent(),
				RootSpan: &domain.NormalizedSpan{
					Name:       "POST /book",
					Kind:       "SERVER",
					StatusCode: "OK",
					HTTPStatus: 200,
				},
				Spans: []domain.NormalizedSpan{
					{
						Name:       "POST /book",
						Kind:       "SERVER",
						StatusCode: "OK",
						HTTPStatus: 200,
					},
				},
				Logs: []domain.NormalizedLog{
					{
						SeverityText: "WARN",
						SeverityNum:  13,
						Body:         "primary DB failed, using cached fallback response",
					},
				},
			},
			wantCategory: domain.CategoryResilient,
			wantHTTP:     200,
			wantErrLog:   false,
			wantStack:    false,
			wantFallback: true,
		},
		{
			name: "resilient HTTP 200 with successful retry child span",
			bundle: domain.TraceBundle{
				BundleID:   "b-resilient-span",
				ChaosEvent: baseChaosEvent(),
				Spans: []domain.NormalizedSpan{
					{
						Name:       "POST /book",
						Kind:       "SERVER",
						StatusCode: "OK",
						HTTPStatus: 200,
					},
					{
						Name:       "db.query.retry",
						Kind:       "CLIENT",
						StatusCode: "OK",
					},
				},
			},
			wantCategory: domain.CategoryResilient,
			wantHTTP:     200,
			wantErrLog:   false,
			wantStack:    false,
			wantFallback: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := c.Classify(ctx, tc.bundle)
			if err != nil {
				t.Fatalf("Classify returned unexpected error: %v", err)
			}
			if res.Category != tc.wantCategory {
				t.Errorf("Category = %q, want %q (reason=%q)", res.Category, tc.wantCategory, res.Reason)
			}
			if res.HTTPStatus != tc.wantHTTP {
				t.Errorf("HTTPStatus = %d, want %d", res.HTTPStatus, tc.wantHTTP)
			}
			if res.HasErrorLog != tc.wantErrLog {
				t.Errorf("HasErrorLog = %v, want %v", res.HasErrorLog, tc.wantErrLog)
			}
			if res.HasStack != tc.wantStack {
				t.Errorf("HasStack = %v, want %v", res.HasStack, tc.wantStack)
			}
			if res.BlockID != "block_1" || res.ServiceName != "booking-svc" || res.InjectionID != "inj-001" {
				t.Errorf("metadata mismatch: block=%q svc=%q inj=%q", res.BlockID, res.ServiceName, res.InjectionID)
			}
			if res.Reason == "" {
				t.Error("expected non-empty Reason")
			}
			if res.ClassifiedAt.IsZero() {
				t.Error("expected non-zero ClassifiedAt")
			}
			if tc.wantCategory != domain.CategoryUnclassified {
				if res.Confidence <= 0 || res.Confidence > 1.0 {
					t.Errorf("Confidence = %v, want (0, 1]", res.Confidence)
				}
				if gotFB, _ := res.Evidence["has_fallback"].(bool); gotFB != tc.wantFallback {
					t.Errorf("Evidence[has_fallback] = %v, want %v", gotFB, tc.wantFallback)
				}
			}
		})
	}
}

func TestDefaultClassifier_NonHTTPTraces(t *testing.T) {
	c := NewClassifier(config.AnalystConfig{}, nil, nil)
	ctx := context.Background()

	t.Run("RootSpan nil with ERROR span and no logs => observable", func(t *testing.T) {
		res, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			RootSpan:   nil,
			Spans: []domain.NormalizedSpan{
				{Name: "worker.process", Kind: "INTERNAL", StatusCode: "ERROR", HTTPStatus: 0},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Category != domain.CategoryObservable {
			t.Errorf("got %q, want %q", res.Category, domain.CategoryObservable)
		}
		if res.HTTPStatus != 0 {
			t.Errorf("got HTTPStatus=%d, want 0", res.HTTPStatus)
		}
	})

	t.Run("RootSpan nil with ERROR span and SeverityNum log => debuggable", func(t *testing.T) {
		res, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			RootSpan:   nil,
			Spans: []domain.NormalizedSpan{
				{Name: "worker.process", Kind: "INTERNAL", StatusCode: "ERROR", HTTPStatus: 0},
			},
			Logs: []domain.NormalizedLog{
				{SeverityNum: 17, Body: "boom"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Category != domain.CategoryDebuggable {
			t.Errorf("got %q, want %q", res.Category, domain.CategoryDebuggable)
		}
		if !res.HasErrorLog {
			t.Error("expected HasErrorLog=true for SeverityNum 17")
		}
	})

	t.Run("RootSpan nil with OK span and no fallback => silent", func(t *testing.T) {
		res, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			RootSpan:   nil,
			Spans: []domain.NormalizedSpan{
				{Name: "worker.process", Kind: "INTERNAL", StatusCode: "OK", HTTPStatus: 0},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Category != domain.CategorySilent {
			t.Errorf("got %q, want %q", res.Category, domain.CategorySilent)
		}
	})

	t.Run("failed fallback span does not mark resilient", func(t *testing.T) {
		res, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			Spans: []domain.NormalizedSpan{
				{Name: "worker.process", Kind: "INTERNAL", StatusCode: "OK", HTTPStatus: 200},
				{Name: "cache.fallback", Kind: "CLIENT", StatusCode: "ERROR"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Category != domain.CategorySilent {
			t.Errorf("got %q, want %q (ERROR fallback span should not count as resilient)", res.Category, domain.CategorySilent)
		}
	})
}

func TestDefaultClassifier_StackAndParamsOverrides(t *testing.T) {
	ctx := context.Background()

	t.Run("custom params override defaults", func(t *testing.T) {
		c := NewClassifier(config.AnalystConfig{
			Params: map[string]any{
				"fallback_keywords":  []any{"secondary_pool"},
				"min_stack_length":   float64(5),
				"error_severity_min": 13, // treat WARN (13) as error
			},
		}, nil, nil)

		// Custom fallback keyword matches.
		res1, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			Spans:      []domain.NormalizedSpan{{Name: "op", StatusCode: "OK", HTTPStatus: 200}},
			Logs:       []domain.NormalizedLog{{SeverityText: "INFO", Body: "switched to secondary_pool"}},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res1.Category != domain.CategoryResilient {
			t.Errorf("got %q, want resilient for custom fallback keyword", res1.Category)
		}

		// Short stacktrace qualifies with min_stack_length=5.
		res2, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			Spans: []domain.NormalizedSpan{
				{
					Name:       "op",
					StatusCode: "ERROR",
					HTTPStatus: 500,
					Events: []domain.SpanEvent{
						{Name: "exception", Attributes: map[string]any{"exception.stacktrace": "err:1"}},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res2.HasStack || res2.Category != domain.CategoryDebuggable {
			t.Errorf("got category=%q hasStack=%v, want debuggable/true", res2.Category, res2.HasStack)
		}

		// SeverityNum=13 qualifies as error with error_severity_min=13.
		res3, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			Spans:      []domain.NormalizedSpan{{Name: "op", StatusCode: "ERROR", HTTPStatus: 500}},
			Logs:       []domain.NormalizedLog{{SeverityText: "WARN", SeverityNum: 13, Body: "degraded"}},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res3.HasErrorLog || res3.Category != domain.CategoryDebuggable {
			t.Errorf("got category=%q hasErrorLog=%v, want debuggable/true", res3.Category, res3.HasErrorLog)
		}
	})

	t.Run("malformed params fall back cleanly to defaults", func(t *testing.T) {
		c := NewClassifier(config.AnalystConfig{
			Params: map[string]any{
				"fallback_keywords":  12345,
				"min_stack_length":   -10,
				"error_severity_min": "not-a-number",
			},
		}, nil, nil)

		res, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			Spans:      []domain.NormalizedSpan{{Name: "op", StatusCode: "OK", HTTPStatus: 200}},
			Logs:       []domain.NormalizedLog{{SeverityText: "INFO", Body: "used fallback value"}},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Category != domain.CategoryResilient {
			t.Errorf("got %q, want resilient (default keywords should remain active)", res.Category)
		}
	})

	t.Run("log body stacktrace detection", func(t *testing.T) {
		c := NewClassifier(config.AnalystConfig{}, nil, nil)
		res, err := c.Classify(ctx, domain.TraceBundle{
			ChaosEvent: baseChaosEvent(),
			Spans:      []domain.NormalizedSpan{{Name: "op", StatusCode: "ERROR", HTTPStatus: 500}},
			Logs: []domain.NormalizedLog{
				{SeverityText: "INFO", SeverityNum: 9, Body: "Traceback (most recent call last): boom"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.HasStack || res.Category != domain.CategoryDebuggable {
			t.Errorf("got category=%q hasStack=%v, want debuggable/true", res.Category, res.HasStack)
		}
	})
}

func TestDefaultClassifier_ConcurrentClassify(t *testing.T) {
	c := NewClassifier(config.AnalystConfig{}, nil, nil)
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			bundle := domain.TraceBundle{
				ChaosEvent: baseChaosEvent(),
				Spans: []domain.NormalizedSpan{
					{Name: "op", StatusCode: "OK", HTTPStatus: 200},
				},
			}
			if id%2 == 0 {
				bundle.Logs = []domain.NormalizedLog{{SeverityText: "INFO", Body: "cache fallback used"}}
			}
			res, err := c.Classify(ctx, bundle)
			if err != nil {
				errs <- err
				return
			}
			if id%2 == 0 && res.Category != domain.CategoryResilient {
				errs <- errString("expected resilient")
			}
			if id%2 == 1 && res.Category != domain.CategorySilent {
				errs <- errString("expected silent")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !strings.Contains(err.Error(), "") {
			t.Error(err)
		} else if err != nil {
			t.Error(err)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }
