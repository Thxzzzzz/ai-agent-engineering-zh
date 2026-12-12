// Package structured 是结构化输出的统一入口，P2 之后的项目都经它调用模型拿结构化结果。
package structured

import (
	"context"
	"fmt"

	"agentlab/model"
	"agentlab/schema"
)

type Request[T any] struct {
	Schema          *schema.Schema[T]
	System          string
	User            string
	ToolName        string // 空表示 emit_result
	ToolDescription string // 空表示"提交最终结果。"
	MaxAttempts     int    // 0 表示默认 3
}

type Result[T any] struct {
	Value    T
	Usage    model.Usage
	Attempts int
}

// Failure 是失败原因的分类：上层的处理方式不同——拒答可能要换个问法，截断要调参数，不合法要改 schema 或提示词。
type Failure string

const (
	FailRefusal   Failure = "refusal"
	FailMaxTokens Failure = "max_tokens"
	FailInvalid   Failure = "invalid"
)

// Error 带着失败原因和已花掉的用量：失败的调用同样要记账。
type Error struct {
	Msg      string
	Reason   Failure
	Attempts int
	Usage    model.Usage
}

func (e *Error) Error() string { return e.Msg }

// Complete 只给模型一个工具 emit_result，参数就是我们要的结构。
// 不合法就把校验错误回灌、让模型改，最多 MaxAttempts 次；拒答和截断重试也没用，直接报错。
// 网络、鉴权这类错误原样返回，不是 *Error。
func Complete[T any](ctx context.Context, m model.Model, req Request[T]) (Result[T], error) {
	toolName := req.ToolName
	if toolName == "" {
		toolName = "emit_result"
	}
	description := req.ToolDescription
	if description == "" {
		description = "提交最终结果。"
	}
	maxAttempts := req.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	tool := model.ToolSpec{Name: toolName, Description: description, InputSchema: req.Schema.JSON()}
	messages := []model.Message{
		{Role: model.RoleSystem, Content: fmt.Sprintf("%s\n\n必须且只能通过调用 %s 工具提交结果，不要输出其他文字。", req.System, toolName)},
		{Role: model.RoleUser, Content: req.User},
	}
	var usage model.Usage

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		reply, err := m.Generate(ctx, model.GenerateRequest{Messages: messages, Tools: []model.ToolSpec{tool}})
		if err != nil {
			return Result[T]{}, err
		}
		usage = usage.Add(reply.Usage)
		switch reply.StopReason {
		case model.StopRefusal:
			return Result[T]{}, &Error{Msg: "模型拒绝输出", Reason: FailRefusal, Attempts: attempt, Usage: usage}
		case model.StopMaxTokens:
			return Result[T]{}, &Error{Msg: "输出被截断：调大 max_tokens，或让 schema 少要一些内容", Reason: FailMaxTokens, Attempts: attempt, Usage: usage}
		}
		messages = append(messages, model.Message{Role: model.RoleAssistant, Content: reply.Content, ToolCalls: reply.ToolCalls})

		if len(reply.ToolCalls) == 0 {
			messages = append(messages, model.Message{Role: model.RoleUser, Content: fmt.Sprintf("你没有调用 %s。请调用它提交结果。", toolName)})
			continue
		}
		// 回灌时每个 tool_call 都要回应：模型偶尔会同时调用别的工具名，也要给它一条错误结果，否则下一次请求会被拒
		answered := false
		for _, c := range reply.ToolCalls {
			content := "只能调用 " + toolName
			if c.Name == toolName && !answered {
				answered = true
				value, err := req.Schema.Parse(c.Args)
				if err == nil {
					return Result[T]{Value: value, Usage: usage, Attempts: attempt}, nil
				}
				content = fmt.Sprintf("结果不符合要求，请修正后重新调用 %s：\n%v", toolName, err)
			}
			messages = append(messages, model.Message{Role: model.RoleTool, ToolCallID: c.ID, IsError: true, Content: content})
		}
	}
	return Result[T]{}, &Error{Msg: fmt.Sprintf("%d 次尝试后仍未得到合法结果", maxAttempts), Reason: FailInvalid, Attempts: maxAttempts, Usage: usage}
}
