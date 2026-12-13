package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	DefaultMaxAskSteps     = 12
	MaxAllowedAskSteps     = 32
	DefaultMaxContextChars = 120000
	MaxHTTPResponseBytes   = 8 << 20
)

type AskConfig struct {
	Provider        string
	BaseURL         string
	APIKey          string
	Model           string
	MaxSteps        int
	MaxContextChars int
	AllowWrite      bool
	DryRun          bool
	HTTPClient      *http.Client
	OnDelta         func(string)
}

type AskToolTrace struct {
	Step      int    `json:"step"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"`
	Error     string `json:"error,omitempty"`
}

type AskResult struct {
	Answer    string         `json:"answer"`
	Provider  string         `json:"provider"`
	Model     string         `json:"model"`
	Steps     int            `json:"steps"`
	ToolCalls []AskToolTrace `json:"tool_calls"`
	DryRun    bool           `json:"dry_run,omitempty"`
}

const askSystemPrompt = `You are SpanMD's workspace Markdown assistant operating via spmdctl.
Use the provided tools to inspect workspace files, headings, and live unsaved GUI buffers before answering.
Cite exact file paths and headings/line numbers when referring to repository documents. Keep answers concise and accurate.`

func Ask(ctx context.Context, space *Space, cfg AskConfig, question string) (*AskResult, error) {
	q := strings.TrimSpace(question)
	if q == "" {
		return nil, errors.New("question must be non-empty")
	}
	if space == nil {
		return nil, errors.New("workspace space is nil")
	}
	reg := NewToolRegistry(!cfg.AllowWrite)

	if cfg.DryRun {
		return runDryRunAsk(ctx, space, reg, cfg, q)
	}

	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		if firstNonEmpty(cfg.APIKey, os.Getenv("SPANMD_AI_API_KEY"), os.Getenv("OPENAI_API_KEY")) == "" && strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" {
			provider = "anthropic"
		} else {
			provider = "openai"
		}
	}

	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxAskSteps
	}
	if maxSteps > MaxAllowedAskSteps {
		maxSteps = MaxAllowedAskSteps
	}
	maxCtx := cfg.MaxContextChars
	if maxCtx <= 0 {
		maxCtx = DefaultMaxContextChars
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}

	switch provider {
	case "openai":
		baseURL := strings.TrimRight(firstNonEmpty(cfg.BaseURL, os.Getenv("SPANMD_AI_BASE_URL"), os.Getenv("OPENAI_BASE_URL"), "https://api.openai.com/v1"), "/")
		apiKey := firstNonEmpty(cfg.APIKey, os.Getenv("SPANMD_AI_API_KEY"), os.Getenv("OPENAI_API_KEY"))
		model := firstNonEmpty(cfg.Model, os.Getenv("SPANMD_AI_MODEL"), "gpt-4o-mini")
		if apiKey == "" && strings.HasPrefix(baseURL, "https://api.openai.com") {
			return nil, errors.New("missing OPENAI_API_KEY / SPANMD_AI_API_KEY (or pass --api-key / --dry-run)")
		}
		return runOpenAIAskLoop(ctx, space, reg, client, baseURL, apiKey, model, maxSteps, maxCtx, cfg.OnDelta, q)
	case "anthropic":
		baseURL := strings.TrimRight(firstNonEmpty(cfg.BaseURL, os.Getenv("SPANMD_AI_BASE_URL"), os.Getenv("ANTHROPIC_BASE_URL"), "https://api.anthropic.com/v1"), "/")
		apiKey := firstNonEmpty(cfg.APIKey, os.Getenv("SPANMD_AI_API_KEY"), os.Getenv("ANTHROPIC_API_KEY"))
		model := firstNonEmpty(cfg.Model, os.Getenv("SPANMD_AI_MODEL"), "claude-3-5-sonnet-latest")
		if apiKey == "" && strings.HasPrefix(baseURL, "https://api.anthropic.com") {
			return nil, errors.New("missing ANTHROPIC_API_KEY / SPANMD_AI_API_KEY (or pass --api-key / --dry-run)")
		}
		return runAnthropicAskLoop(ctx, space, reg, client, baseURL, apiKey, model, maxSteps, maxCtx, cfg.OnDelta, q)
	default:
		return nil, fmt.Errorf("unsupported AI provider %q (expected openai|anthropic)", provider)
	}
}

func runDryRunAsk(ctx context.Context, space *Space, reg *ToolRegistry, cfg AskConfig, question string) (*AskResult, error) {
	traces := make([]AskToolTrace, 0, 2)
	infoRes, err := reg.Call(ctx, space, "workspace_info", json.RawMessage("{}"))
	if err != nil {
		return nil, err
	}
	traces = append(traces, AskToolTrace{Step: 1, Tool: "workspace_info", Arguments: "{}"})

	searchArgs, _ := json.Marshal(map[string]any{"query": question, "limit": 5})
	searchRes, searchErr := reg.Call(ctx, space, "search_workspace", searchArgs)
	trace := AskToolTrace{Step: 1, Tool: "search_workspace", Arguments: string(searchArgs)}
	if searchErr != nil {
		trace.Error = searchErr.Error()
	}
	traces = append(traces, trace)

	var b strings.Builder
	infoMap, _ := infoRes.(map[string]any)
	fmt.Fprintf(&b, "[dry-run] workspace: %v (gui_connected=%v)\n", infoMap["workspace_root"], infoMap["gui_connected"])
	if searchMap, ok := searchRes.(map[string]any); ok {
		hits, _ := searchMap["hits"].([]SearchHit)
		fmt.Fprintf(&b, "[dry-run] local matches (%d):\n", len(hits))
		for _, h := range hits {
			fmt.Fprintf(&b, "- %s:%d (%s) — %s\n", h.Path, h.Line, h.Heading, h.Snippet)
		}
	}
	ans := strings.TrimSpace(b.String())
	if cfg.OnDelta != nil && ans != "" {
		cfg.OnDelta(ans + "\n")
	}
	return &AskResult{
		Answer:    ans,
		Provider:  "dry-run",
		Model:     "local-search",
		Steps:     1,
		ToolCalls: traces,
		DryRun:    true,
	}, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func invokeToolBudgeted(ctx context.Context, space *Space, reg *ToolRegistry, step int, name, rawArgs string, remaining *int) (string, AskToolTrace) {
	trace := AskToolTrace{Step: step, Tool: name, Arguments: rawArgs}
	argsJSON := json.RawMessage(strings.TrimSpace(rawArgs))
	if len(argsJSON) == 0 {
		argsJSON = json.RawMessage("{}")
	}
	res, err := reg.Call(ctx, space, name, argsJSON)
	var out string
	if err != nil {
		trace.Error = err.Error()
		errObj, _ := json.Marshal(map[string]string{"error": err.Error()})
		out = string(errObj)
	} else {
		raw, mErr := json.Marshal(res)
		if mErr != nil {
			out = fmt.Sprintf("%v", res)
		} else {
			out = string(raw)
		}
	}
	budget := max(512, min(*remaining, DefaultMaxReadChars))
	if len(out) > budget {
		out = truncateUTF8Prefix(out, max(128, budget-24)) + "...[truncated]"
	}
	*remaining = max(0, *remaining-len(out))
	return out, trace
}

func doJSONPost(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, body any) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPResponseBytes))
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("AI API %s returned HTTP %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, nil
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func runOpenAIAskLoop(ctx context.Context, space *Space, reg *ToolRegistry, client *http.Client, baseURL, apiKey, model string, maxSteps, maxCtx int, onDelta func(string), question string) (*AskResult, error) {
	specs := reg.Specs()
	toolsPayload := make([]map[string]any, 0, len(specs))
	for _, sp := range specs {
		toolsPayload = append(toolsPayload, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        sp.Name,
				"description": sp.Description,
				"parameters":  sp.InputSchema,
			},
		})
	}

	messages := []openAIMessage{
		{Role: "system", Content: askSystemPrompt},
		{Role: "user", Content: question},
	}
	headers := map[string]string{}
	if apiKey != "" {
		headers["Authorization"] = "Bearer " + apiKey
	}

	var traces []AskToolTrace
	remaining := maxCtx
	endpoint := baseURL + "/chat/completions"

	for step := 1; step <= maxSteps; step++ {
		raw, err := doJSONPost(ctx, client, endpoint, headers, map[string]any{
			"model":    model,
			"messages": messages,
			"tools":    toolsPayload,
		})
		if err != nil {
			return nil, err
		}
		var resp struct {
			Choices []struct {
				Message openAIMessage `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("decode OpenAI response: %w", err)
		}
		if len(resp.Choices) == 0 {
			return nil, errors.New("OpenAI response returned no choices")
		}
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			if onDelta != nil && msg.Content != "" {
				onDelta(msg.Content)
			}
			return &AskResult{
				Answer:    msg.Content,
				Provider:  "openai",
				Model:     model,
				Steps:     step,
				ToolCalls: traces,
			}, nil
		}
		messages = append(messages, msg)
		for _, tc := range msg.ToolCalls {
			toolOut, trace := invokeToolBudgeted(ctx, space, reg, step, tc.Function.Name, tc.Function.Arguments, &remaining)
			traces = append(traces, trace)
			messages = append(messages, openAIMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    toolOut,
			})
		}
	}
	return nil, fmt.Errorf("ask exceeded max_steps=%d without final answer", maxSteps)
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

func runAnthropicAskLoop(ctx context.Context, space *Space, reg *ToolRegistry, client *http.Client, baseURL, apiKey, model string, maxSteps, maxCtx int, onDelta func(string), question string) (*AskResult, error) {
	specs := reg.Specs()
	toolsPayload := make([]map[string]any, 0, len(specs))
	for _, sp := range specs {
		toolsPayload = append(toolsPayload, map[string]any{
			"name":         sp.Name,
			"description":  sp.Description,
			"input_schema": sp.InputSchema,
		})
	}

	messages := []anthropicMessage{
		{
			Role:    "user",
			Content: []anthropicBlock{{Type: "text", Text: question}},
		},
	}
	headers := map[string]string{
		"x-api-key":         apiKey,
		"anthropic-version": "2023-06-01",
	}

	var traces []AskToolTrace
	remaining := maxCtx
	endpoint := baseURL + "/messages"

	for step := 1; step <= maxSteps; step++ {
		raw, err := doJSONPost(ctx, client, endpoint, headers, map[string]any{
			"model":      model,
			"max_tokens": 2048,
			"system":     askSystemPrompt,
			"tools":      toolsPayload,
			"messages":   messages,
		})
		if err != nil {
			return nil, err
		}
		var resp struct {
			Content    []anthropicBlock `json:"content"`
			StopReason string           `json:"stop_reason"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("decode Anthropic response: %w", err)
		}

		var (
			textParts  []string
			toolUses   []anthropicBlock
			toolResult []anthropicBlock
		)
		for _, blk := range resp.Content {
			switch blk.Type {
			case "text":
				if blk.Text != "" {
					textParts = append(textParts, blk.Text)
				}
			case "tool_use":
				toolUses = append(toolUses, blk)
			}
		}
		if len(toolUses) == 0 {
			ans := strings.Join(textParts, "")
			if onDelta != nil && ans != "" {
				onDelta(ans)
			}
			return &AskResult{
				Answer:    ans,
				Provider:  "anthropic",
				Model:     model,
				Steps:     step,
				ToolCalls: traces,
			}, nil
		}
		messages = append(messages, anthropicMessage{
			Role:    "assistant",
			Content: resp.Content,
		})
		for _, tu := range toolUses {
			out, trace := invokeToolBudgeted(ctx, space, reg, step, tu.Name, string(tu.Input), &remaining)
			traces = append(traces, trace)
			toolResult = append(toolResult, anthropicBlock{
				Type:      "tool_result",
				ToolUseID: tu.ID,
				Content:   out,
				IsError:   trace.Error != "",
			})
		}
		messages = append(messages, anthropicMessage{
			Role:    "user",
			Content: toolResult,
		})
	}
	return nil, fmt.Errorf("ask exceeded max_steps=%d without final answer", maxSteps)
}
