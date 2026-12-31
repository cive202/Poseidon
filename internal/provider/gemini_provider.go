package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cive202/Poseidon/internal/core"
)

const (
	geminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	geminiTimeout = 5 * time.Minute

	// geminiLocalIDPrefix marks call IDs we made up because Gemini sent none.
	// They pair calls with results inside core and are never sent to Gemini.
	geminiLocalIDPrefix = "poseidon-local-"

	geminiMaxErrorBytes = 1 << 16
)

type GeminiProvider struct {
	model      string
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

func NewGeminiProvider(model, apiKey string) *GeminiProvider {
	return &GeminiProvider{
		model:      model,
		apiKey:     apiKey,
		baseURL:    geminiBaseURL,
		httpClient: &http.Client{Timeout: geminiTimeout},
	}
}

// ---- wire types: private to this file, mirror Gemini generateContent ----

type geminiRequest struct {
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	Contents          []geminiContent        `json:"contents"`
	Tools             []geminiTool           `json:"tools,omitempty"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig"`
}

type geminiGenerationConfig struct {
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	// Text is a pointer because a part may hold an empty text plus a signature.
	Text             *string                 `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiFunctionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	ID       string            `json:"id,omitempty"`
	Name     string            `json:"name"`
	Response map[string]string `json:"response"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiFunctionDeclaration struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema,omitempty"`
}

type geminiResponse struct {
	Candidates     []geminiCandidate `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata geminiUsage `json:"usageMetadata"`
}

type geminiCandidate struct {
	Content       geminiContent `json:"content"`
	FinishReason  string        `json:"finishReason"`
	FinishMessage string        `json:"finishMessage"`
}

type geminiUsage struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

type geminiError struct {
	Error struct {
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// Complete is the only side effect: translate → POST → status check → decode → translate back.
func (gp *GeminiProvider) Complete(ctx context.Context, request core.CompletionRequest) (core.CompletionResponse, error) {
	wireReq, err := gp.toWire(request)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("gemini: to wire: %w", err)
	}
	body, err := json.Marshal(wireReq)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("gemini: marshal: %w", err)
	}

	endpoint := fmt.Sprintf("%s/models/%s:generateContent", gp.baseURL, url.PathEscape(gp.model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("gemini: build request: %w", err)
	}
	// The key goes in a header, not the URL, so it cannot leak through URL errors or logs.
	req.Header.Set("x-goog-api-key", gp.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := gp.httpClient.Do(req)
	if err != nil {
		return core.CompletionResponse{}, fmt.Errorf("gemini: send: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return core.CompletionResponse{}, gp.errorFromResponse(resp)
	}

	var wireResp geminiResponse
	if err := json.NewDecoder(resp.Body).Decode(&wireResp); err != nil {
		return core.CompletionResponse{}, fmt.Errorf("gemini: decode: %w", err)
	}
	return gp.fromWire(wireResp)
}

// ---- neutral → wire ----

func (gp *GeminiProvider) toWire(request core.CompletionRequest) (geminiRequest, error) {
	// Gemini wants the function name on each result; core only keeps the call ID.
	toolNames := toolNamesByID(request.Messages)

	contents := make([]geminiContent, 0, len(request.Messages))
	for _, message := range request.Messages {
		content, err := messageToGemini(message, toolNames)
		if err != nil {
			return geminiRequest{}, err
		}
		contents = append(contents, content)
	}

	wire := geminiRequest{
		Contents:         contents,
		Tools:            toolsToGemini(request.Tools),
		GenerationConfig: geminiGenerationConfig{MaxOutputTokens: request.MaxTokens},
	}
	if request.System != "" {
		wire.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: &request.System}}}
	}
	return wire, nil
}

func toolNamesByID(messages []core.Message) map[string]string {
	names := make(map[string]string)
	for _, message := range messages {
		for _, b := range message.Content {
			if b.Type == core.BlockToolUse {
				names[b.ID] = b.Name
			}
		}
	}
	return names
}

func toolsToGemini(definitions []core.ToolDefination) []geminiTool {
	if len(definitions) == 0 {
		return nil
	}
	declarations := make([]geminiFunctionDeclaration, len(definitions))
	for i, d := range definitions {
		declarations[i] = geminiFunctionDeclaration{
			Name:                 d.Name,
			Description:          d.Description,
			ParametersJSONSchema: d.InputSchema,
		}
	}
	return []geminiTool{{FunctionDeclarations: declarations}}
}

func messageToGemini(message core.Message, toolNames map[string]string) (geminiContent, error) {
	var role string
	switch message.Role {
	case core.RoleUser:
		role = "user"
	case core.RoleAssistant:
		role = "model"
	default:
		return geminiContent{}, fmt.Errorf("unknown role %q", message.Role)
	}

	parts := make([]geminiPart, len(message.Content))
	for i, b := range message.Content {
		part, err := blockToGemini(b, toolNames)
		if err != nil {
			return geminiContent{}, err
		}
		parts[i] = part
	}
	return geminiContent{Role: role, Parts: parts}, nil
}

func blockToGemini(b core.ContentBlock, toolNames map[string]string) (geminiPart, error) {
	switch b.Type {
	case core.BlockText:
		return geminiPart{Text: &b.Text, ThoughtSignature: b.Signature}, nil

	case core.BlockToolUse:
		return geminiPart{
			FunctionCall:     &geminiFunctionCall{ID: geminiWireID(b.ID), Name: b.Name, Args: objectOrEmpty(b.Input)},
			ThoughtSignature: b.Signature,
		}, nil

	case core.BlockToolResult:
		name, ok := toolNames[b.ToolUseID]
		if !ok {
			return geminiPart{}, fmt.Errorf("tool result %q has no matching tool call", b.ToolUseID)
		}
		key := "output"
		if b.IsError {
			key = "error"
		}
		return geminiPart{FunctionResponse: &geminiFunctionResponse{
			ID:       geminiWireID(b.ToolUseID),
			Name:     name,
			Response: map[string]string{key: b.Content},
		}}, nil

	default:
		return geminiPart{}, fmt.Errorf("unknown block type %q", b.Type)
	}
}

func geminiWireID(id string) string {
	if strings.HasPrefix(id, geminiLocalIDPrefix) {
		return ""
	}
	return id
}

func objectOrEmpty(input json.RawMessage) json.RawMessage {
	if len(input) == 0 {
		return json.RawMessage(`{}`)
	}
	return input
}

// ---- wire → neutral ----

func (gp *GeminiProvider) fromWire(response geminiResponse) (core.CompletionResponse, error) {
	if reason := response.PromptFeedback.BlockReason; reason != "" {
		return core.CompletionResponse{}, fmt.Errorf("gemini: prompt blocked: %s", reason)
	}
	if len(response.Candidates) == 0 {
		return core.CompletionResponse{}, errors.New("gemini: response has no candidates")
	}

	candidate := response.Candidates[0]
	blocks := partsFromGemini(candidate.Content.Parts)
	stopReason, err := stopReasonFromGemini(candidate, hasToolUse(blocks))
	if err != nil {
		return core.CompletionResponse{}, err
	}

	usage := response.UsageMetadata
	return core.CompletionResponse{
		Content:    blocks,
		StopReason: stopReason,
		Usage: core.Usage{
			InputTokens: usage.PromptTokenCount,
			// Gemini counts thinking tokens separately from the visible answer.
			OutputTokens:    usage.CandidatesTokenCount + usage.ThoughtsTokenCount,
			CacheReadTokens: usage.CachedContentTokenCount,
		},
	}, nil
}

// partsFromGemini keeps every signature on its own block. Gemini 3 and later
// reject the next request if a function call's signature is missing or moved.
func partsFromGemini(parts []geminiPart) []core.ContentBlock {
	var blocks []core.ContentBlock
	for _, part := range parts {
		switch {
		case part.Thought:
			// A summary of the model's reasoning, not part of its answer.
			continue
		case part.FunctionCall != nil:
			block := core.ToolUseBlock(part.FunctionCall.ID, part.FunctionCall.Name, objectOrEmpty(part.FunctionCall.Args))
			if block.ID == "" {
				block.ID = geminiLocalIDPrefix + rand.Text()
			}
			block.Signature = part.ThoughtSignature
			blocks = append(blocks, block)
		case part.Text != nil && (*part.Text != "" || part.ThoughtSignature != ""):
			block := core.TextBlock(*part.Text)
			block.Signature = part.ThoughtSignature
			blocks = append(blocks, block)
		}
	}
	return blocks
}

func hasToolUse(blocks []core.ContentBlock) bool {
	for _, b := range blocks {
		if b.Type == core.BlockToolUse {
			return true
		}
	}
	return false
}

// stopReasonFromGemini checks for truncation before tool calls, so a cut-off
// call is never executed. Gemini reports STOP for tool calls too.
func stopReasonFromGemini(candidate geminiCandidate, hasToolCalls bool) (core.StopReason, error) {
	switch candidate.FinishReason {
	case "MAX_TOKENS", "CONTINUATION":
		return core.StopReasonMaxTokens, nil
	case "STOP":
		if hasToolCalls {
			return core.StopReasonToolUse, nil
		}
		return core.StopReasonEndTurn, nil
	case "":
		return "", errors.New("gemini: response has no finish reason")
	default:
		return "", fmt.Errorf("gemini: stopped with %s: %s", candidate.FinishReason, candidate.FinishMessage)
	}
}

func (gp *GeminiProvider) errorFromResponse(resp *http.Response) error {
	perr := &Error{
		Provider:   "gemini",
		StatusCode: resp.StatusCode,
		Type:       http.StatusText(resp.StatusCode),
		Retryable:  retryableStatus(resp.StatusCode),
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, geminiMaxErrorBytes))
	if err != nil {
		perr.Message = fmt.Sprintf("read error body: %v", err)
		return perr
	}

	var wireErr geminiError
	if json.Unmarshal(raw, &wireErr) == nil && wireErr.Error.Message != "" {
		perr.Message = wireErr.Error.Message
		if wireErr.Error.Status != "" {
			perr.Type = wireErr.Error.Status
		}
		return perr
	}
	perr.Message = string(bytes.TrimSpace(raw))
	return perr
}

var _ core.Provider = (*GeminiProvider)(nil)
