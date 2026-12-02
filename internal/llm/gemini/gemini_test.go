package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

const fakeKey = "test-key-never-printed-0123456789"

const schema = `{"type":"object","properties":{"kind":{"type":"string","enum":["bill"]}},"required":["kind"],"additionalProperties":false}`

func request() llm.Request {
	return llm.Request{
		Job: "line_items", Provider: Name, Model: "gemini-4-hydrogen",
		Prompt:          llm.Prompt{ID: "line_items", Version: "v1", Text: []byte("Copy every line.")},
		Schema:          llm.Schema{ID: "line_items", Version: "v1", JSON: []byte(schema)},
		MaxOutputTokens: 1024, Thinking: "low", Sample: 7,
		Parts: []llm.Part{llm.TextPart("Here is the bill."), llm.FilePart(llm.MIMEPDF, []byte("%PDF-1.7 synthetic"))},
	}
}

// server answers with status and body, recording each request it gets.
func server(t *testing.T, status int, body string) (*httptest.Server, *[]map[string]any, *atomic.Int32) {
	t.Helper()
	var got []map[string]any
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("x-goog-api-key") != fakeKey {
			t.Errorf("the key wasn't sent in the x-goog-api-key header")
		}
		if strings.Contains(r.URL.String(), fakeKey) {
			t.Errorf("the key is in the URL")
		}
		if !strings.HasSuffix(r.URL.Path, "/v1beta/models/gemini-4-hydrogen:generateContent") {
			t.Errorf("path %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Errorf("request body: %v", err)
		}
		got = append(got, m)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got, &calls
}

func adapter(t *testing.T, url string) *Adapter {
	t.Helper()
	a, err := New(context.Background(), fakeKey, Options{BaseURL: url + "/", HTTPClient: http.DefaultClient})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestGenerate(t *testing.T) {
	body := `{
	  "candidates": [{"content": {"role": "model", "parts": [
	    {"text": "thinking about it", "thought": true},
	    {"text": "{\"kind\":"}, {"text": "\"bill\"}"}
	  ]}, "finishReason": "STOP"}],
	  "usageMetadata": {"promptTokenCount": 1200, "candidatesTokenCount": 9, "thoughtsTokenCount": 30, "cachedContentTokenCount": 0},
	  "modelVersion": "gemini-4-hydrogen-001"
	}`
	srv, got, _ := server(t, 200, body)
	resp, err := adapter(t, srv.URL).Generate(context.Background(), request())
	if err != nil {
		t.Fatal(err)
	}
	want := llm.Response{Output: `{"kind":"bill"}`, Stop: llm.StopEnd, StopDetail: "STOP", ModelVersion: "gemini-4-hydrogen-001",
		Usage: llm.Usage{InputTokens: 1200, OutputTokens: 9, ThinkingTokens: 30}}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("response %+v, want %+v", resp, want)
	}
	if len(*got) != 1 {
		t.Fatalf("%d requests", len(*got))
	}
	sent, _ := json.Marshal((*got)[0])
	s := string(sent)
	for _, w := range []string{
		`"responseMimeType":"application/json"`,
		`"responseJsonSchema":{"additionalProperties":false`,
		`"thinkingLevel":"LOW"`,
		`"maxOutputTokens":1024`,
		`"mimeType":"application/pdf"`,
		`"text":"Here is the bill."`,
		`"systemInstruction"`,
		`"text":"Copy every line."`,
	} {
		if !strings.Contains(s, w) {
			t.Errorf("request lacks %s:\n%s", w, s)
		}
	}
	if strings.Contains(s, "sample") || strings.Contains(s, ":7") {
		t.Errorf("the sample index was sent:\n%s", s)
	}
}

func TestGenerateStops(t *testing.T) {
	tests := []struct {
		name string
		body string
		stop llm.StopReason
	}{
		{"max tokens", `{"candidates":[{"content":{"parts":[{"text":"{\"ki"}]},"finishReason":"MAX_TOKENS"}]}`, llm.StopMaxTokens},
		{"safety", `{"candidates":[{"finishReason":"SAFETY"}]}`, llm.StopSafety},
		{"recitation", `{"candidates":[{"finishReason":"RECITATION"}]}`, llm.StopRecitation},
		{"blocked prompt", `{"promptFeedback":{"blockReason":"SAFETY"}}`, llm.StopBlocked},
		{"no candidates", `{}`, llm.StopOther},
		{"malformed call", `{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`, llm.StopMalformedCall},
		{"unexpected call", `{"candidates":[{"finishReason":"UNEXPECTED_TOOL_CALL"}]}`, llm.StopMalformedCall},
		{"other", `{"candidates":[{"finishReason":"TOO_MANY_TOOL_CALLS"}]}`, llm.StopOther},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, _ := server(t, 200, tt.body)
			resp, err := adapter(t, srv.URL).Generate(context.Background(), request())
			if err != nil {
				t.Fatal(err)
			}
			if resp.Stop != tt.stop || resp.Failed() == nil {
				t.Errorf("stop %s (%v), want %s and a failed attempt", resp.Stop, resp.Failed(), tt.stop)
			}
		})
	}
}

func TestGenerateErrors(t *testing.T) {
	tests := []struct {
		status int
		want   error // nil: neither a rate limit nor unavailable
	}{
		{429, llm.ErrRateLimited},
		{503, llm.ErrUnavailable},
		{500, llm.ErrUnavailable},
		{400, nil},
	}
	for _, tt := range tests {
		body := fmt.Sprintf(`{"error":{"code":%d,"message":"something went wrong","status":"X"}}`, tt.status)
		srv, _, calls := server(t, tt.status, body)
		_, err := adapter(t, srv.URL).Generate(context.Background(), request())
		if err == nil {
			t.Fatalf("%d: no error", tt.status)
		}
		if tt.want != nil && !errors.Is(err, tt.want) {
			t.Errorf("%d: %v, want %v", tt.status, err, tt.want)
		}
		if tt.want == nil && (errors.Is(err, llm.ErrRateLimited) || errors.Is(err, llm.ErrUnavailable)) {
			t.Errorf("%d: %v", tt.status, err)
		}
		if strings.Contains(err.Error(), fakeKey) {
			t.Errorf("%d: the key is in the error", tt.status)
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("%d: %d attempts; the SDK's retries must be off", tt.status, n)
		}
	}
}

func TestNewNeedsKey(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "from-the-environment")
	t.Setenv("GOOGLE_API_KEY", "from-the-environment")
	if _, err := New(context.Background(), "", Options{}); err == nil {
		t.Error("an empty key fell back to the environment")
	}
}

const lookupParams = `{"type":"object","properties":{"description":{"type":"string"}},"required":["description"],"additionalProperties":false}`

// toolRequest is a loop's second turn, with no response schema: two tools, a required call,
// and the first turn's call (with its signature) and result.
func toolRequest() llm.Request {
	r := request()
	r.Schema = llm.Schema{}
	r.Tools = []llm.Tool{
		{Name: "lookup_item_list", Description: "Look an item up in Annexure A.", Parameters: []byte(lookupParams)},
		{Name: "flag_for_review", Description: "Flag lines for a person.", Parameters: []byte(`{"type":"object","properties":{"reason":{"type":"string"}},"required":["reason"],"additionalProperties":false}`)},
	}
	r.ToolChoice = llm.ToolChoiceRequired
	r.Turns = []llm.Turn{
		{Role: llm.RoleModel, Calls: []llm.ToolCall{{ID: "call-1", Name: "lookup_item_list", Arguments: json.RawMessage(`{"description":"Nebulisation"}`), Signature: []byte("sig-1")}}},
		{Role: llm.RoleTool, Results: []llm.ToolResult{{CallID: "call-1", Name: "lookup_item_list", Content: json.RawMessage(`{"candidates":[]}`)}}},
	}
	return r
}

// TestGenerateToolCall: the declarations, the required-call mode and the earlier turns go out
// as Gemini's function calling lays them out, with the first call's signature sent back as it
// came; the turn's call comes back with its arguments, ID and signature, and fits its tool.
func TestGenerateToolCall(t *testing.T) {
	body := `{
	  "candidates": [{"content": {"role": "model", "parts": [
	    {"functionCall": {"id": "call-2", "name": "flag_for_review", "args": {"reason": "lookup_disagreement"}}, "thoughtSignature": "c2lnLTI="}
	  ]}, "finishReason": "STOP"}],
	  "usageMetadata": {"promptTokenCount": 900, "candidatesTokenCount": 12},
	  "modelVersion": "gemini-4-hydrogen-001"
	}`
	srv, got, _ := server(t, 200, body)
	req := toolRequest()
	resp, err := adapter(t, srv.URL).Generate(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []llm.ToolCall{{ID: "call-2", Name: "flag_for_review", Arguments: json.RawMessage(`{"reason":"lookup_disagreement"}`), Signature: []byte("sig-2")}}
	if resp.Stop != llm.StopEnd || resp.Output != "" || !reflect.DeepEqual(resp.Calls, want) {
		t.Errorf("response %+v, want the call %+v and a finished turn", resp, want)
	}
	if err := llm.CheckCalls(req, resp.Calls); err != nil {
		t.Errorf("the call doesn't fit its tool: %v", err)
	}
	sent, _ := json.Marshal((*got)[0])
	s := string(sent)
	for _, w := range []string{
		`"functionDeclarations":[{"description":"Look an item up in Annexure A.","name":"lookup_item_list","parametersJsonSchema":{"additionalProperties":false`,
		`"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`,
		`{"parts":[{"functionCall":{"args":{"description":"Nebulisation"},"id":"call-1","name":"lookup_item_list"},"thoughtSignature":"c2lnLTE="}],"role":"model"}`,
		`{"parts":[{"functionResponse":{"id":"call-1","name":"lookup_item_list","response":{"output":{"candidates":[]}}}}],"role":"user"}`,
	} {
		if !strings.Contains(s, w) {
			t.Errorf("request lacks %s:\n%s", w, s)
		}
	}
	if strings.Contains(s, "responseJsonSchema") || strings.Contains(s, "responseMimeType") {
		t.Errorf("a tool request with no schema sent one:\n%s", s)
	}
}

// TestGenerateMalformedCall: a call the provider couldn't form is a failed turn, and a call
// that names no declared tool, or whose arguments don't fit, is caught by llm.CheckCalls.
func TestGenerateMalformedCall(t *testing.T) {
	srv, _, _ := server(t, 200, `{"candidates":[{"content":{"parts":[]},"finishReason":"MALFORMED_FUNCTION_CALL"}]}`)
	resp, err := adapter(t, srv.URL).Generate(context.Background(), toolRequest())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Stop != llm.StopMalformedCall || resp.Failed() == nil {
		t.Errorf("stop %s, want %s and a failed turn", resp.Stop, llm.StopMalformedCall)
	}
	for name, body := range map[string]string{
		"an undeclared tool": `{"functionCall":{"name":"get_claim_facts","args":{}}}`,
		"a wrong argument":   `{"functionCall":{"name":"lookup_item_list","args":{"description":7}}}`,
		"an extra argument":  `{"functionCall":{"name":"flag_for_review","args":{"reason":"x","amountPaise":100}}}`,
	} {
		srv, _, _ := server(t, 200, `{"candidates":[{"content":{"parts":[`+body+`]},"finishReason":"STOP"}]}`)
		req := toolRequest()
		resp, err := adapter(t, srv.URL).Generate(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := llm.CheckCalls(req, resp.Calls); !errors.Is(err, llm.ErrMalformedCall) {
			t.Errorf("%s: %v, want ErrMalformedCall", name, err)
		}
	}
}

// TestRefusesToolsWhereUnsupported: a provider that doesn't declare strict tool inputs is never
// sent a request with tools; the Gemini adapter declares them.
func TestRefusesToolsWhereUnsupported(t *testing.T) {
	srv, _, calls := server(t, 200, `{}`)
	a := adapter(t, srv.URL)
	if !a.Capabilities().StrictToolInputs {
		t.Fatal("the adapter doesn't declare strict tool inputs")
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	lim, err := llm.NewLimiter(cfg.Limits(), "")
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeLive, Provider: withoutTools{a}, Limiter: lim, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Call(context.Background(), toolRequest()); !errors.Is(err, llm.ErrUnsupported) {
		t.Errorf("tools to a provider without strict inputs: %v, want ErrUnsupported", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("%d requests reached the server", n)
	}
}

// withoutTools is the adapter with strict tool inputs taken away.
type withoutTools struct{ *Adapter }

func (w withoutTools) Capabilities() llm.Capabilities {
	c := w.Adapter.Capabilities()
	c.StrictToolInputs = false
	return c
}

func TestBuildRequestRefuses(t *testing.T) {
	r := request()
	r.Provider = "claude"
	if _, _, err := buildRequest(r); err == nil {
		t.Error("another provider's request: no error")
	}
	r = request()
	r.MaxOutputTokens = 1 << 21
	if _, _, err := buildRequest(r); err == nil {
		t.Error("an absurd token cap: no error")
	}
}
