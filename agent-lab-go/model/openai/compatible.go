// Package openai 是 OpenAI Chat Completions 兼容接口的适配器：多数模型厂商与本地推理服务都提供这套接口。
// 只用 net/http，不引 SDK，好让你看清线上传的到底是什么。
package openai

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

	"agentlab/model"
)

type Options struct {
	BaseURL   string
	APIKey    string
	Model     string
	MaxTokens int // 0 表示不传，用服务端默认值
}

type CompatibleModel struct {
	opts   Options
	client *http.Client
}

func New(opts Options) *CompatibleModel {
	return &CompatibleModel{opts: opts, client: http.DefaultClient}
}

// FromEnv 从环境变量读取配置。Go 不会自动读 .env，先 set -a; source .env; set +a。
func FromEnv() (*CompatibleModel, error) {
	name := os.Getenv("LLM_MODEL")
	if name == "" {
		return nil, errors.New("请设置 LLM_MODEL（以及 LLM_BASE_URL、LLM_API_KEY），见 .env.example")
	}
	baseURL := os.Getenv("LLM_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return New(Options{BaseURL: baseURL, APIKey: os.Getenv("LLM_API_KEY"), Model: name}), nil
}

type wireToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function *struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function,omitempty"`
}

type wireResponse struct {
	Choices []struct {
		FinishReason *string `json:"finish_reason"`
		Message      struct {
			Content   *string        `json:"content"`
			Refusal   *string        `json:"refusal"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (m *CompatibleModel) Generate(ctx context.Context, req model.GenerateRequest) (model.GenerateResult, error) {
	body := map[string]any{"model": m.opts.Model, "messages": toWire(req.Messages)}
	if m.opts.MaxTokens > 0 {
		body["max_tokens"] = m.opts.MaxTokens
	}
	if len(req.Tools) > 0 {
		wireTools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			wireTools[i] = map[string]any{
				"type":     "function",
				"function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.InputSchema},
			}
		}
		body["tools"] = wireTools
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return model.GenerateResult{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(m.opts.BaseURL, "/")+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return model.GenerateResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if m.opts.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+m.opts.APIKey)
	}
	res, err := m.client.Do(httpReq)
	if err != nil {
		return model.GenerateResult{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return model.GenerateResult{}, fmt.Errorf("模型接口返回 %d：%s", res.StatusCode, text)
	}
	var data wireResponse
	if err := json.NewDecoder(res.Body).Decode(&data); err != nil {
		return model.GenerateResult{}, fmt.Errorf("模型接口返回的不是合法 JSON：%w", err)
	}
	if len(data.Choices) == 0 {
		return model.GenerateResult{}, errors.New("模型接口没有返回 choices")
	}
	choice := data.Choices[0]

	var calls []model.ToolCall
	for _, c := range choice.Message.ToolCalls {
		if c.Type == "function" && c.Function != nil {
			calls = append(calls, model.ToolCall{ID: c.ID, Name: c.Function.Name, Args: parseArgs(c.Function.Arguments)})
		}
	}
	result := model.GenerateResult{
		Content:    deref(choice.Message.Content),
		ToolCalls:  calls,
		StopReason: stopReasonOf(deref(choice.FinishReason), deref(choice.Message.Refusal)),
	}
	if result.Content == "" {
		result.Content = deref(choice.Message.Refusal)
	}
	if u := data.Usage; u != nil {
		result.Usage = model.Usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens}
		if u.PromptTokensDetails != nil {
			result.Usage.CachedInputTokens = u.PromptTokensDetails.CachedTokens
		}
	}
	return result, nil
}

func toWire(messages []model.Message) []map[string]any {
	out := make([]map[string]any, len(messages))
	for i, m := range messages {
		switch m.Role {
		case model.RoleAssistant:
			w := map[string]any{"role": "assistant", "content": nil}
			if m.Content != "" { // 有的兼容端点要求只有工具调用时 content 为 null
				w["content"] = m.Content
			}
			if len(m.ToolCalls) > 0 {
				calls := make([]map[string]any, len(m.ToolCalls))
				for j, c := range m.ToolCalls {
					args := string(c.Args)
					if args == "" {
						args = "{}"
					}
					calls[j] = map[string]any{
						"id": c.ID, "type": "function",
						"function": map[string]any{"name": c.Name, "arguments": args},
					}
				}
				w["tool_calls"] = calls
			}
			out[i] = w
		case model.RoleTool:
			content := m.Content
			if m.IsError {
				content = "[错误] " + content
			}
			out[i] = map[string]any{"role": "tool", "tool_call_id": m.ToolCallID, "content": content}
		default:
			out[i] = map[string]any{"role": string(m.Role), "content": m.Content}
		}
	}
	return out
}

// 模型生成的 arguments 是字符串，不保证是合法 JSON。不合法就当作一个 JSON 字符串原样交出去，由参数校验报错回灌。
func parseArgs(raw string) json.RawMessage {
	if json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	quoted, _ := json.Marshal(raw)
	return quoted
}

func stopReasonOf(finish, refusal string) model.StopReason {
	switch {
	case refusal != "":
		return model.StopRefusal
	case finish == "tool_calls":
		return model.StopToolUse
	case finish == "length":
		return model.StopMaxTokens
	case finish == "content_filter":
		return model.StopRefusal
	}
	return model.StopEnd
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
