package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cive202/Poseidon/internal/core"
)

func newFakeNvidia(t *testing.T, status int, response string, inspect func(*http.Request, map[string]any)) *OpenRouterProvider {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		if inspect != nil {
			inspect(r, body)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)

	np := NewNvidiaProvider("test-model", "test-key")
	np.chatURL = server.URL
	return np
}

func TestNvidiaUsesNvidiaEndpoint(t *testing.T) {
	if got := NewNvidiaProvider("m", "k").chatURL; got != "https://integrate.api.nvidia.com/v1/chat/completions" {
		t.Errorf("chatURL = %q", got)
	}
	if got := NewOpenRouterProvider("m", "k").chatURL; got != "https://openrouter.ai/api/v1/chat/completions" {
		t.Errorf("openrouter chatURL = %q", got)
	}
}

func TestNvidiaToolCall(t *testing.T) {
	np := newFakeNvidia(t, 200, `{"choices":[{"message":{"content":null,"reasoning_content":"thinking","tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"file_path\":\"go.mod\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`,
		func(r *http.Request, body map[string]any) {
			if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
				t.Errorf("Authorization = %q", got)
			}
			if got := r.Header.Get("X-OpenRouter-Title"); got != "" {
				t.Errorf("OpenRouter header sent to NVIDIA: %q", got)
			}
			if body["model"] != "test-model" {
				t.Errorf("model = %v", body["model"])
			}
		})

	res, err := np.Complete(context.Background(), userRequest("read go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != core.StopReasonToolUse || len(res.Content) != 1 || res.Content[0].Name != "read_file" {
		t.Errorf("unexpected response: %+v", res)
	}
	if res.Usage.InputTokens != 7 || res.Usage.OutputTokens != 3 {
		t.Errorf("usage = %+v", res.Usage)
	}
}

func TestNvidiaErrorsNameNvidia(t *testing.T) {
	np := newFakeNvidia(t, 410, `{"title":"Gone","detail":"model retired"}`, nil)
	_, err := np.Complete(context.Background(), userRequest("hi"))
	var perr *Error
	if !errors.As(err, &perr) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if perr.Provider != "nvidia" || perr.StatusCode != 410 || !strings.Contains(perr.Message, "model retired") {
		t.Errorf("error = %+v", perr)
	}

	np = newFakeNvidia(t, 200, `{"choices":[{"message":{},"finish_reason":"error"}]}`, nil)
	if _, err := np.Complete(context.Background(), userRequest("hi")); err == nil || !strings.HasPrefix(err.Error(), "nvidia: ") {
		t.Errorf("err = %v, want nvidia prefix", err)
	}
}
