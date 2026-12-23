package ade

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

type weaverSample struct {
	Span     *weaverSpanSample     `json:"span,omitempty"`
	Resource *weaverResourceSample `json:"resource,omitempty"`
}

type weaverSpanSample struct {
	Name       string                  `json:"name"`
	Kind       string                  `json:"kind"`
	Attributes []weaverAttributeSample `json:"attributes"`
}

type weaverResourceSample struct {
	Attributes []weaverAttributeSample `json:"attributes"`
}

type weaverAttributeSample struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

func otlpKindName(kind int) string {
	switch kind {
	case otlpSpanKindClient:
		return "client"
	case otlpSpanKindInternal:
		return "internal"
	default:
		return "unspecified"
	}
}

func otlpAttrsToWeaver(attrs []otlpAttribute) []weaverAttributeSample {
	out := make([]weaverAttributeSample, 0, len(attrs))
	for _, a := range attrs {
		var val any
		switch {
		case a.Value.String != nil:
			val = *a.Value.String
		case a.Value.Bool != nil:
			val = *a.Value.Bool
		case a.Value.Int != nil:
			n, err := strconv.ParseInt(*a.Value.Int, 10, 64)
			if err == nil {
				val = n
			} else {
				val = *a.Value.Int
			}
		case a.Value.Double != nil:
			val = *a.Value.Double
		}
		out = append(out, weaverAttributeSample{Name: a.Key, Value: val})
	}
	return out
}

// TestTelemetryWeaverLiveCheckSamples builds real OTLP trace payloads from the
// Daemon's span constructors and, when EZ_CODE_WEAVER_SAMPLES_OUT is set,
// writes them in OpenTelemetry Weaver live-check JSON format for CI validation.
func TestTelemetryWeaverLiveCheckSamples(t *testing.T) {
	spans := []otlpSpan{
		turnSpan(telemetryTurn{
			Session:   "p1~ses_weaver",
			Turn:      "msg_u1",
			Native:    "ses_weaver",
			Agent:     "build",
			Created:   10_000,
			Completed: 18_500,
			complete:  true,
		}),
		usageSpan(telemetryRow{
			Session:      "p1~ses_weaver",
			Message:      "msg_a1",
			Parent:       "msg_u1",
			Native:       "ses_weaver",
			Model:        "anthropic/claude-sonnet-4-5",
			Created:      10_000,
			Completed:    16_000,
			FirstTokenAt: 10_420,
			FirstTextAt:  10_650,
			ToolMs:       145,
			TimingSource: timingSourceLive,
			Input:        200,
			Output:       230,
			Reasoning:    120,
			CacheRead:    800,
			Write:        200,
		}),
		usageSpan(telemetryRow{
			Session:      "p1~ses_weaver",
			Message:      "msg_a2",
			Parent:       "msg_u1",
			Native:       "ses_weaver",
			Model:        "openai/gpt-5",
			Created:      16_100,
			Completed:    18_500,
			TimingSource: timingSourceEstimated,
			Input:        400,
			Output:       160,
		}),
		toolSpan(telemetryTool{
			Session: "p1~ses_weaver",
			Call:    "call_ok",
			Turn:    "msg_u1",
			Name:    "read",
			Status:  "succeeded",
			Started: 11_000,
			Ended:   11_145,
		}),
		toolSpan(telemetryTool{
			Session: "p1~ses_weaver",
			Call:    "call_err",
			Turn:    "msg_u1",
			Name:    "bash",
			Status:  "failed",
			Started: 12_000,
			Ended:   12_250,
		}),
	}

	raw, err := encodeTraces(productVersion, spans)
	if err != nil {
		t.Fatalf("encodeTraces failed: %v", err)
	}
	var req otlpTraceRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("unmarshal encoded OTLP trace failed: %v", err)
	}
	if len(req.ResourceSpans) != 1 || len(req.ResourceSpans[0].ScopeSpans) != 1 {
		t.Fatalf("unexpected OTLP trace envelope: %+v", req)
	}

	samples := make([]weaverSample, 0, len(spans)+1)
	seen := map[string]bool{}
	resAttrs := otlpAttrsToWeaver(req.ResourceSpans[0].Resource.Attributes)
	for _, a := range resAttrs {
		seen[a.Name] = true
	}
	samples = append(samples, weaverSample{Resource: &weaverResourceSample{Attributes: resAttrs}})

	for _, sp := range req.ResourceSpans[0].ScopeSpans[0].Spans {
		attrs := otlpAttrsToWeaver(sp.Attributes)
		for _, a := range attrs {
			seen[a.Name] = true
		}
		samples = append(samples, weaverSample{
			Span: &weaverSpanSample{
				Name:       sp.Name,
				Kind:       otlpKindName(sp.Kind),
				Attributes: attrs,
			},
		})
	}

	expectedKeys := []string{
		semconvServiceName,
		semconvServiceVersion,
		semconvErrorType,
		semconvGenAiOperationName,
		semconvGenAiProviderName,
		semconvGenAiRequestModel,
		semconvGenAiRequestStream,
		semconvGenAiConversationId,
		semconvGenAiAgentName,
		semconvGenAiUsageInputTokens,
		semconvGenAiUsageOutputTokens,
		semconvGenAiUsageReasoningOutputTokens,
		semconvGenAiUsageCacheReadInputTokens,
		semconvGenAiUsageCacheWriteInputTokens,
		semconvGenAiServerTimeToFirstToken,
		semconvGenAiToolName,
		semconvGenAiToolCallId,
		semconvEzCodePerformanceTtfaSeconds,
		semconvEzCodePerformanceTokensPerSecond,
		semconvEzCodePerformanceTimingSource,
		semconvEzCodePerformanceToolDurationMs,
	}
	for _, key := range expectedKeys {
		if !seen[key] {
			t.Errorf("sample telemetry did not emit registry attribute %q", key)
		}
	}

	if outPath := os.Getenv("EZ_CODE_WEAVER_SAMPLES_OUT"); outPath != "" {
		encoded, err := json.MarshalIndent(samples, "", "  ")
		if err != nil {
			t.Fatalf("marshal weaver samples: %v", err)
		}
		if err := os.WriteFile(outPath, encoded, 0o600); err != nil {
			t.Fatalf("write weaver samples to %s: %v", outPath, err)
		}
	}
}
