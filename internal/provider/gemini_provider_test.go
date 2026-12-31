package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cive202/Poseidon/internal/core"
)

// geminiCall is one request captured by the fake server.
type geminiCall struct {
	path   string
	query  string
	apiKey string
	body   map[string]any
}

// newFakeGemini serves the given responses in order and records each request.
func newFakeGemini(t *testing.T, status int, responses ...string) (*GeminiProvider, *[]geminiCall) {
	t.Helper()
	calls := &[]geminiCall{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		if len(*calls) >= len(responses) {
			t.Errorf("unexpected extra request: %s", raw)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		response := responses[len(*calls)]
		*calls = append(*calls, geminiCall{r.URL.Path, r.URL.RawQuery, r.Header.Get("x-goog-api-key"), body})
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)

	gp := NewGeminiProvider("test-model", "test-key")
	gp.baseURL = server.URL
	return gp, calls
}

func userRequest(text string) core.CompletionRequest {
	return core.CompletionRequest{
		Messages:  []core.Message{{Role: core.RoleUser, Content: []core.ContentBlock{core.TextBlock(text)}}},
		MaxTokens: 100,
	}
}

func assertJSONEqual(t *testing.T, got any, want string) {
	t.Helper()
	var wantValue any
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("bad expected JSON: %v", err)
	}
	if !reflect.DeepEqual(got, wantValue) {
		gotJSON, _ := json.Marshal(got)
		t.Errorf("JSON mismatch\n got: %s\nwant: %s", gotJSON, want)
	}
}

func TestGeminiSendsCompleteRequest(t *testing.T) {
	gp, calls := newFakeGemini(t, 200, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	request := core.CompletionRequest{
		System: "be brief",
		Messages: []core.Message{
			{Role: core.RoleUser, Content: []core.ContentBlock{core.TextBlock("hi")}},
			{Role: core.RoleAssistant, Content: []core.ContentBlock{
				{Type: core.BlockText, Text: "looking"},
				{Type: core.BlockToolUse, ID: "a", Name: "read_file", Input: json.RawMessage(`{"file_path":"x"}`), Signature: "sig=="},
				{Type: core.BlockToolUse, ID: "b", Name: "list_dir"},
			}},
			{Role: core.RoleUser, Content: []core.ContentBlock{
				core.ToolResultBlock("a", "data", false),
				core.ToolResultBlock("b", "denied", true),
			}},
		},
		Tools:     []core.ToolDefination{{Name: "read_file", Description: "reads", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}},
		MaxTokens: 100,
	}

	if _, err := gp.Complete(context.Background(), request); err != nil {
		t.Fatal(err)
	}

	call := (*calls)[0]
	if call.path != "/models/test-model:generateContent" {
		t.Errorf("path = %q", call.path)
	}
	if call.apiKey != "test-key" || strings.Contains(call.query, "test-key") {
		t.Errorf("key must be sent in the header only: header=%q query=%q", call.apiKey, call.query)
	}
	assertJSONEqual(t, call.body, `{
		"systemInstruction":{"parts":[{"text":"be brief"}]},
		"contents":[
			{"role":"user","parts":[{"text":"hi"}]},
			{"role":"model","parts":[
				{"text":"looking"},
				{"functionCall":{"id":"a","name":"read_file","args":{"file_path":"x"}},"thoughtSignature":"sig=="},
				{"functionCall":{"id":"b","name":"list_dir","args":{}}}]},
			{"role":"user","parts":[
				{"functionResponse":{"id":"a","name":"read_file","response":{"output":"data"}}},
				{"functionResponse":{"id":"b","name":"list_dir","response":{"error":"denied"}}}]}],
		"tools":[{"functionDeclarations":[{"name":"read_file","description":"reads","parametersJsonSchema":{"type":"object","additionalProperties":false}}]}],
		"generationConfig":{"maxOutputTokens":100}}`)
}

func TestGeminiOmitsEmptyOptionalFields(t *testing.T) {
	gp, calls := newFakeGemini(t, 200, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)

	if _, err := gp.Complete(context.Background(), userRequest("hi")); err != nil {
		t.Fatal(err)
	}

	for _, field := range []string{"tools", "systemInstruction"} {
		if _, present := (*calls)[0].body[field]; present {
			t.Errorf("%s should be omitted when empty", field)
		}
	}
}

func TestGeminiParsesResponse(t *testing.T) {
	gp, _ := newFakeGemini(t, 200, `{
		"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[
			{"text":"private reasoning","thought":true},
			{"text":"checking","thoughtSignature":"s1"},
			{"functionCall":{"id":"c1","name":"read_file","args":{"file_path":"go.mod"}},"thoughtSignature":"s2"},
			{"functionCall":{"id":"c2","name":"list_dir"}}]}}],
		"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":7,"cachedContentTokenCount":3}}`)

	got, err := gp.Complete(context.Background(), userRequest("hi"))
	if err != nil {
		t.Fatal(err)
	}

	want := core.CompletionResponse{
		StopReason: core.StopReasonToolUse,
		Content: []core.ContentBlock{
			{Type: core.BlockText, Text: "checking", Signature: "s1"},
			{Type: core.BlockToolUse, ID: "c1", Name: "read_file", Input: json.RawMessage(`{"file_path":"go.mod"}`), Signature: "s2"},
			{Type: core.BlockToolUse, ID: "c2", Name: "list_dir", Input: json.RawMessage(`{}`)},
		},
		Usage: core.Usage{InputTokens: 10, OutputTokens: 12, CacheReadTokens: 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got: %+v\nwant: %+v", got, want)
	}
}

func TestGeminiFinishReasons(t *testing.T) {
	const text = `[{"text":"x"}]`
	const call = `[{"functionCall":{"id":"1","name":"read_file","args":{}}}]`
	tests := []struct {
		name, reason, parts string
		want                core.StopReason
		wantErr             string
	}{
		{name: "stop with text ends the turn", reason: "STOP", parts: text, want: core.StopReasonEndTurn},
		{name: "stop with a call requests a tool", reason: "STOP", parts: call, want: core.StopReasonToolUse},
		{name: "truncated call must not run", reason: "MAX_TOKENS", parts: call, want: core.StopReasonMaxTokens},
		{name: "continuation counts as truncated", reason: "CONTINUATION", parts: call, want: core.StopReasonMaxTokens},
		{name: "safety is an error", reason: "SAFETY", parts: `[]`, wantErr: "SAFETY"},
		{name: "malformed call is an error", reason: "MALFORMED_FUNCTION_CALL", parts: call, wantErr: "MALFORMED_FUNCTION_CALL"},
		{name: "missing reason is an error", reason: "", parts: text, wantErr: "finish reason"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gp, _ := newFakeGemini(t, 200, `{"candidates":[{"finishReason":"`+tt.reason+`","content":{"parts":`+tt.parts+`}}]}`)

			got, err := gp.Complete(context.Background(), userRequest("hi"))

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.StopReason != tt.want {
				t.Errorf("stop reason = %q, want %q", got.StopReason, tt.want)
			}
		})
	}
}

func TestGeminiReportsUnusableResponses(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"blocked prompt", `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`, "PROHIBITED_CONTENT"},
		{"no candidates", `{}`, "no candidates"},
		{"invalid JSON", `not json`, "decode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gp, _ := newFakeGemini(t, 200, tt.body)

			_, err := gp.Complete(context.Background(), userRequest("hi"))

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestGeminiHTTPErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   Error
	}{
		{"structured", 400, `{"error":{"code":400,"message":"bad schema","status":"INVALID_ARGUMENT"}}`,
			Error{Provider: "gemini", StatusCode: 400, Type: "INVALID_ARGUMENT", Message: "bad schema"}},
		{"rate limited", 429, `{"error":{"code":429,"message":"slow down","status":"RESOURCE_EXHAUSTED"}}`,
			Error{Provider: "gemini", StatusCode: 429, Type: "RESOURCE_EXHAUSTED", Message: "slow down", Retryable: true}},
		{"plain text", 503, "unavailable\n",
			Error{Provider: "gemini", StatusCode: 503, Type: "Service Unavailable", Message: "unavailable", Retryable: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gp, _ := newFakeGemini(t, tt.status, tt.body)

			_, err := gp.Complete(context.Background(), userRequest("hi"))

			var got *Error
			if !errors.As(err, &got) {
				t.Fatalf("err = %v, want *Error", err)
			}
			if *got != tt.want {
				t.Errorf("got %+v, want %+v", *got, tt.want)
			}
		})
	}
}

func TestGeminiRejectsInvalidHistory(t *testing.T) {
	tests := []struct {
		name    string
		message core.Message
		want    string
	}{
		{"unknown role", core.Message{Role: "system"}, "unknown role"},
		{"unknown block", core.Message{Role: core.RoleUser, Content: []core.ContentBlock{{Type: "image"}}}, "unknown block"},
		{"orphan result", core.Message{Role: core.RoleUser, Content: []core.ContentBlock{core.ToolResultBlock("ghost", "x", false)}}, "ghost"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gp, _ := newFakeGemini(t, 200)

			_, err := gp.Complete(context.Background(), core.CompletionRequest{Messages: []core.Message{tt.message}})

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestGeminiCancellationStopsRequest(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	gp := NewGeminiProvider("m", "k")
	gp.baseURL = server.URL
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := gp.Complete(ctx, userRequest("hi"))

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
}

// echoTools is a ToolExecutor that returns its raw input.
type echoTools struct{}

func (echoTools) Definations() []core.ToolDefination { return nil }
func (echoTools) Execute(_ context.Context, _ string, input json.RawMessage) (string, bool) {
	return string(input), false
}

// Runs the real agent loop: the second request must return signatures to the
// exact parts they came from, and pair results with calls that had no ID.
func TestGeminiAgentLoopRoundTrip(t *testing.T) {
	gp, calls := newFakeGemini(t, 200,
		`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[
			{"functionCall":{"name":"echo","args":{"n":1}},"thoughtSignature":"sigA"},
			{"functionCall":{"name":"echo","args":{"n":2}}},
			{"text":"","thoughtSignature":"sigB"}]}}]}`,
		`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"done"}]}}]}`)
	agent := core.NewAgent(gp, echoTools{}, "", core.Budget{MaxTurns: 3})

	var final core.AgentEvent
	callIDs := map[string]bool{}
	for event := range agent.Run(context.Background(), "go") {
		if event.Type == core.EventToolCall {
			callIDs[event.ToolUseID] = true
		}
		final = event
	}

	if final.Type != core.EventRunEnd || final.FinalText != "done" {
		t.Fatalf("final event = %+v", final)
	}
	if len(callIDs) != 2 || callIDs[""] {
		t.Errorf("calls need distinct non-empty IDs, got %v", callIDs)
	}
	assertJSONEqual(t, (*calls)[1].body["contents"], `[
		{"role":"user","parts":[{"text":"go"}]},
		{"role":"model","parts":[
			{"functionCall":{"name":"echo","args":{"n":1}},"thoughtSignature":"sigA"},
			{"functionCall":{"name":"echo","args":{"n":2}}},
			{"text":"","thoughtSignature":"sigB"}]},
		{"role":"user","parts":[
			{"functionResponse":{"name":"echo","response":{"output":"{\"n\":1}"}}},
			{"functionResponse":{"name":"echo","response":{"output":"{\"n\":2}"}}}]}]`)
}
