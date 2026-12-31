package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/cive202/Poseidon/internal/core"
)

const (
	openrouterChatURL = "https://openrouter.ai/api/v1/chat/completions"
	openrouterTitle   = "poseidon"

	nvidiaChatURL = "https://integrate.api.nvidia.com/v1/chat/completions"
)

// OpenRouterProvider speaks the OpenAI chat-completions format. NVIDIA uses the
// same format, so name and chatURL are what tell the two vendors apart.
type OpenRouterProvider struct {
	name       string
	chatURL    string
	model      string
	apiKey     string
	httpClient *http.Client
}

func NewOpenRouterProvider(model, apiKey string) *OpenRouterProvider {
	return newChatProvider("openrouter", openrouterChatURL, model, apiKey)
}

// NewNvidiaProvider talks to NVIDIA's hosted models at build.nvidia.com.
func NewNvidiaProvider(model, apiKey string) *OpenRouterProvider {
	return newChatProvider("nvidia", nvidiaChatURL, model, apiKey)
}

func newChatProvider(name, chatURL, model, apiKey string) *OpenRouterProvider {
	return &OpenRouterProvider{
		name:    name,
		chatURL: chatURL,
		model:   model,
		apiKey:  apiKey,
		// These services can proxy to slow upstreams; give it room without being unbounded.
		httpClient: &http.Client{Timeout: 5 * time.Minute},
	}
}

// Name is the vendor this provider sends requests to.
func (op *OpenRouterProvider) Name() string { return op.name }

// ---- wire types: private to this file, mirror OpenAI / OpenRouter chat-completions exactly ----

type openrouterRequest struct {
	Model     string              `json:"model"`
	Messages  []openrouterMessage `json:"messages"`
	Tools     []openrouterTool    `json:"tools,omitempty"`
	MaxTokens int                 `json:"max_tokens,omitempty"`
}

type openrouterMessage struct {
	Role       string               `json:"role"`
	Content    string               `json:"content,omitempty"`
	ToolCalls  []openrouterToolCall `json:"tool_calls,omitempty"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
	Name       string               `json:"name,omitempty"`
}

type openrouterTool struct {
	Type     string                `json:"type"`
	Function openrouterFunctionDef `json:"function"`
}

type openrouterFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type openrouterToolCall struct {
	ID       string                 `json:"id"`
	Type     string                 `json:"type"`
	Function openrouterFunctionCall `json:"function"`
}

type openrouterFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openrouterResponse struct {
	ID      string             `json:"id"`
	Model   string             `json:"model"`
	Choices []openrouterChoice `json:"choices"`
	Usage   openrouterUsage    `json:"usage"`
}

type openrouterChoice struct {
	Index        int               `json:"index"`
	Message      openrouterMessage `json:"message"`
	FinishReason string            `json:"finish_reason"`
	Usage        openrouterUsage   `json:"usage,omitempty"`
}

type openrouterUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type openrouterError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

var _ core.Provider = (*OpenRouterProvider)(nil)

// Complete is the only side effect: translate → marshal → POST → status check → decode → translate back.
func (op *OpenRouterProvider) Complete(ctx context.Context, request core.CompletionRequest) (core.CompletionResponse, error) {
	wireReq, err := op.toWire(request)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("%s: to wire: %w", op.name, err)
	}
	body, err := json.Marshal(wireReq)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("%s: marshal: %w", op.name, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, op.chatURL, bytes.NewReader(body))
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("%s: build request: %w", op.name, err)
	}
	req.Header.Set("Authorization", "Bearer "+op.apiKey)
	req.Header.Set("Content-Type", "application/json")
	if op.name == "openrouter" {
		// Optional but recommended for OpenRouter rankings/identification.
		req.Header.Set("X-OpenRouter-Title", openrouterTitle)
	}

	resp, err := op.httpClient.Do(req)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("%s: send: %w", op.name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return core.CompletionResponse{}, op.errorFromResponse(resp)
	}

	var wireResp openrouterResponse
	if err := json.NewDecoder(resp.Body).Decode(&wireResp); err != nil {
		return core.CompletionResponse{}, fmt.Errorf("%s: decode: %w", op.name, err)
	}
	if len(wireResp.Choices) == 0 {
		return core.CompletionResponse{}, fmt.Errorf("%s: empty choices", op.name)
	}

	return op.fromWire(wireResp.Choices[0], wireResp.Usage)
}

// ---- neutral → wire ----

func (op *OpenRouterProvider) toWire(request core.CompletionRequest) (openrouterRequest, error) {
	messages := make([]openrouterMessage, 0, 1+len(request.Messages))
	messages = append(messages, openrouterMessage{Role: "system", Content: request.System})

	for _, message := range request.Messages {
		msgs, err := messagesToOpenRouter(message)
		if err != nil {
			return openrouterRequest{}, err
		}
		messages = append(messages, msgs...)
	}

	tools := make([]openrouterTool, len(request.Tools))
	for i, tool := range request.Tools {
		tools[i] = openrouterTool{
			Type: "function",
			Function: openrouterFunctionDef{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.InputSchema,
			},
		}
	}

	return openrouterRequest{
		Model:     op.model,
		Messages:  messages,
		Tools:     tools,
		MaxTokens: request.MaxTokens,
	}, nil
}

// messagesToOpenRouter converts one neutral Message into one or more wire messages.
// A user message containing tool results becomes N {role:"tool"} messages; everything
// else maps to a single message with content + tool_calls inline.
func messagesToOpenRouter(message core.Message) ([]openrouterMessage, error) {
	switch message.Role {
	case core.RoleUser:
		// tool_result blocks become separate {role:"tool"} messages; remaining text is ignored.
		var results []openrouterMessage
		for _, b := range message.Content {
			if b.Type == core.BlockToolResult {
				results = append(results, openrouterMessage{
					Role:       "tool",
					ToolCallID: b.ToolUseID,
					Content:    b.Content,
				})
			}
		}
		// If there were no tool_result blocks, it's a regular user message.
		if len(results) == 0 {
			return []openrouterMessage{{Role: "user", Content: textOf(message.Content)}}, nil
		}
		return results, nil

	case core.RoleAssistant:
		msg := openrouterMessage{Role: "assistant"}
		msg.Content = textOf(message.Content)
		for _, b := range message.Content {
			if b.Type == core.BlockToolUse {
				// OpenAI/OpenRouter expect arguments as a string, not an object.
				args, err := json.Marshal(b.Input)
				if err != nil {
					return nil, fmt.Errorf("marshal arguments for tool %q: %w", b.Name, err)
				}
				msg.ToolCalls = append(msg.ToolCalls, openrouterToolCall{
					ID:   b.ID,
					Type: "function",
					Function: openrouterFunctionCall{
						Name:      b.Name,
						Arguments: string(args),
					},
				})
			}
		}
		return []openrouterMessage{msg}, nil

	default:
		return nil, fmt.Errorf("unknown role %q", message.Role)
	}
}

// ---- wire → neutral ----

func (op *OpenRouterProvider) fromWire(choice openrouterChoice, usage openrouterUsage) (core.CompletionResponse, error) {
	stopReason, err := stopReasonFromOpenRouter(choice.FinishReason, len(choice.Message.ToolCalls) > 0)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("%s: %w", op.name, err)
	}

	var blocks []core.ContentBlock
	if choice.Message.Content != "" {
		blocks = append(blocks, core.TextBlock(choice.Message.Content))
	}
	for _, tc := range choice.Message.ToolCalls {
		// arguments come as a JSON string; parse back into a raw object for core.
		var input json.RawMessage
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &input); err != nil {
			return core.CompletionResponse{}, fmt.Errorf("parse arguments for tool %q: %w", tc.Function.Name, err)
		}
		blocks = append(blocks, core.ToolUseBlock(tc.ID, tc.Function.Name, input))
	}

	return core.CompletionResponse{
		Content:    blocks,
		StopReason: stopReason,
		Usage: core.Usage{
			InputTokens:     usage.PromptTokens,
			OutputTokens:    usage.CompletionTokens,
			CacheReadTokens: 0,
		},
	}, nil
}

// stopReasonFromOpenRouter trusts the presence of tool calls over finish_reason, since
// upstream providers behind OpenRouter report it inconsistently.
func stopReasonFromOpenRouter(s string, hasToolCalls bool) (core.StopReason, error) {
	if hasToolCalls {
		return core.StopReasonToolUse, nil
	}
	switch s {
	case "stop", "content_filter", "":
		return core.StopReasonEndTurn, nil
	case "length":
		return core.StopReasonMaxTokens, nil
	case "error":
		return "", fmt.Errorf("upstream finished with error")
	default:
		return "", fmt.Errorf("unknown finish_reason %q", s)
	}
}

// errorFromResponse mirrors anthropic's handler; both use shared *provider.Error.
func (op *OpenRouterProvider) errorFromResponse(resp *http.Response) error {
	perr := &Error{
		Provider:   op.name,
		StatusCode: resp.StatusCode,
		Type:       http.StatusText(resp.StatusCode),
		Retryable:  retryableStatus(resp.StatusCode),
	}

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var wireErr openrouterError
	if json.Unmarshal(raw, &wireErr) == nil && wireErr.Error.Message != "" {
		perr.Type = wireErr.Error.Type
		perr.Message = wireErr.Error.Message
	} else {
		perr.Message = string(bytes.TrimSpace(raw))
	}
	return perr
}

// textOf joins text blocks; used where the wire format needs a single string.
func textOf(blocks []core.ContentBlock) string {
	var sb bytes.Buffer
	for _, b := range blocks {
		if b.Type == core.BlockText {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

var _ core.Provider = (*OpenRouterProvider)(nil)
