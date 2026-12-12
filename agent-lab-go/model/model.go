// Package model 是模型层的最小契约：整个 agent-lab 只依赖这几个类型，换厂商只换适配器。
package model

import (
	"context"
	"encoding/json"
)

// ToolCall 是模型请求的一次工具调用。Args 在校验之前不可信。
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message 用一个 struct 表示四种消息；ToolCalls 只用于 assistant，ToolCallID/IsError 只用于 tool。
type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	IsError    bool       `json:"isError,omitempty"`
}

type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type Usage struct {
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	CachedInputTokens int `json:"cachedInputTokens"`
}

// Add 逐项相加：重试和多轮调用花的 token 都要记账。
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:       u.InputTokens + o.InputTokens,
		OutputTokens:      u.OutputTokens + o.OutputTokens,
		CachedInputTokens: u.CachedInputTokens + o.CachedInputTokens,
	}
}

type StopReason string

const (
	StopEnd       StopReason = "end"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopRefusal   StopReason = "refusal"
)

type GenerateRequest struct {
	Messages []Message
	Tools    []ToolSpec
}

type GenerateResult struct {
	Content    string
	ToolCalls  []ToolCall
	Usage      Usage
	StopReason StopReason
}

// Model 是模型层的最小契约；取消与超时走 ctx。
type Model interface {
	Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error)
}
