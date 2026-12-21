package ade

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

// OTLP/HTTP JSON encoding of traces, as far as the Daemon sends them
// (OTLP 1.12.0, opentelemetry-proto v1.12.0). Field names are lowerCamelCase,
// enums are numbers, 64-bit integers are decimal strings, trace and span IDs
// are hex. A receiver ignores fields it does not know.

type otlpValue struct {
	String *string     `json:"stringValue,omitempty"`
	Bool   *bool       `json:"boolValue,omitempty"`
	Int    *string     `json:"intValue,omitempty"`
	Double *float64    `json:"doubleValue,omitempty"`
	Array  *otlpValues `json:"arrayValue,omitempty"`
}

type otlpValues struct {
	Values []otlpValue `json:"values"`
}

type otlpAttribute struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

func otlpString(key, value string) otlpAttribute {
	return otlpAttribute{Key: key, Value: otlpValue{String: &value}}
}

func otlpInt(key string, value int64) otlpAttribute {
	text := strconv.FormatInt(value, 10)
	return otlpAttribute{Key: key, Value: otlpValue{Int: &text}}
}

func otlpBool(key string, value bool) otlpAttribute {
	return otlpAttribute{Key: key, Value: otlpValue{Bool: &value}}
}

func otlpDouble(key string, value float64) otlpAttribute {
	return otlpAttribute{Key: key, Value: otlpValue{Double: &value}}
}

const (
	otlpSpanKindInternal = 1
	otlpSpanKindClient   = 3
	otlpStatusCodeError  = 2
)

type otlpStatus struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type otlpSpan struct {
	TraceID      string          `json:"traceId"`
	SpanID       string          `json:"spanId"`
	ParentSpanID string          `json:"parentSpanId,omitempty"`
	Name         string          `json:"name"`
	Kind         int             `json:"kind"`
	Start        string          `json:"startTimeUnixNano"`
	End          string          `json:"endTimeUnixNano"`
	Attributes   []otlpAttribute `json:"attributes,omitempty"`
	Status       *otlpStatus     `json:"status,omitempty"`
}

type otlpScope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type otlpScopeSpans struct {
	Scope otlpScope  `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpResource struct {
	Attributes []otlpAttribute `json:"attributes"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpTraceRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

// otlpCount is an int64 as OTLP/JSON writes it: a decimal string, or a
// number from a receiver that writes numbers.
type otlpCount int64

func (c *otlpCount) UnmarshalJSON(raw []byte) error {
	text := strings.Trim(string(raw), `"`)
	if text == "" || text == "null" {
		*c = 0
		return nil
	}
	n, err := strconv.ParseInt(text, 10, 64)
	*c = otlpCount(n)
	return err
}

type otlpTraceResponse struct {
	PartialSuccess *struct {
		RejectedSpans otlpCount `json:"rejectedSpans"`
		ErrorMessage  string    `json:"errorMessage"`
	} `json:"partialSuccess"`
}

// encodeTraces returns the request body for one batch of spans.
func encodeTraces(version string, spans []otlpSpan) ([]byte, error) {
	request := otlpTraceRequest{ResourceSpans: []otlpResourceSpans{{
		Resource: otlpResource{Attributes: []otlpAttribute{
			otlpString(semconvServiceName, "ez-code"),
			otlpString(semconvServiceVersion, version),
		}},
		ScopeSpans: []otlpScopeSpans{{Scope: otlpScope{Name: "ez-code", Version: version}, Spans: spans}},
	}}}
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(request); err != nil {
		return nil, err
	}
	return bytes.TrimRight(body.Bytes(), "\n"), nil
}

// otlpID derives a trace or span ID from what names the thing it stands
// for, so a span sent again after a restart carries the same IDs and a
// receiver can tell it is the same one. An all-zero ID is invalid in OTLP.
func otlpID(size int, kind string, parts ...string) string {
	sum := sha256.Sum256([]byte("ez-code " + kind + "\x00" + strings.Join(parts, "\x00")))
	id := sum[:size]
	if bytes.Equal(id, make([]byte, size)) {
		id[size-1] = 1
	}
	return hex.EncodeToString(id)
}

// genAIProviders maps OpenCode's provider IDs (models.dev) to the well-known
// gen_ai.provider.name values of the GenAI semantic conventions v0.1.0,
// which must be used where one applies. Any other provider is named by its
// OpenCode ID.
var genAIProviders = map[string]string{
	"anthropic":               "anthropic",
	"openai":                  "openai",
	"google":                  "gcp.gemini",
	"google-vertex":           "gcp.vertex_ai",
	"google-vertex-anthropic": "gcp.vertex_ai",
	"amazon-bedrock":          "aws.bedrock",
	"azure":                   "azure.ai.openai",
	"groq":                    "groq",
	"mistral":                 "mistral",
	"deepseek":                "deepseek",
	"xai":                     "x_ai",
	"cohere":                  "cohere",
	"perplexity":              "perplexity",
	"moonshotai":              "moonshot_ai",
	"moonshotai-cn":           "moonshot_ai",
	"ollama-cloud":            "ollama",
	"watsonx":                 "ibm.watsonx.ai",
}

// splitModel splits a ledger model "<provider>/<model>" at its first slash:
// model IDs may hold slashes of their own (openrouter/anthropic/claude-...).
func splitModel(model string) (provider, id string) {
	provider, id, found := strings.Cut(model, "/")
	if !found {
		return "", model
	}
	return provider, id
}

func genAIProvider(provider string) string {
	if name, ok := genAIProviders[provider]; ok {
		return name
	}
	return provider
}
