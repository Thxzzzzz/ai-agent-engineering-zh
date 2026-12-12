// Package agent 是 P1 的核心循环：请求模型 → 执行工具 → 结果回灌，直到模型不再调用工具。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"agentlab/model"
	"agentlab/tools"
)

type EventKind string

const (
	EventModel EventKind = "model"
	EventTool  EventKind = "tool"
)

// Event 是循环每一步的通知。Kind 为 model 时用 Step/Content/ToolCalls，为 tool 时用 Name/Args/Content/IsError。
type Event struct {
	Kind      EventKind
	Step      int
	Content   string
	ToolCalls []model.ToolCall
	Name      string
	Args      json.RawMessage
	IsError   bool
}

type Options struct {
	Model          model.Model
	Tools          []tools.Tool
	System         string
	MaxSteps       int // 0 表示默认 10
	MaxResultChars int // 0 表示默认 8000
	OnEvent        func(Event)
}

type Result struct {
	Text     string
	Messages []model.Message
	Steps    int
	Usage    model.Usage
}

// Error 带上完整消息记录返回，调用方能看到 agent 在哪一步、因为什么停下。
type Error struct {
	Msg      string
	Messages []model.Message
}

func (e *Error) Error() string { return e.Msg }

// Run 跑一次 agent。用户叫停（ctx 取消）时返回 ctx.Err()，不再请求模型。
func Run(ctx context.Context, goal string, opts Options) (Result, error) {
	maxSteps := orDefault(opts.MaxSteps, 10)
	byName := make(map[string]tools.Tool, len(opts.Tools))
	specs := make([]model.ToolSpec, 0, len(opts.Tools))
	for _, t := range opts.Tools {
		spec := t.Spec()
		byName[spec.Name] = t
		specs = append(specs, spec)
	}
	emit := func(e Event) {
		if opts.OnEvent != nil {
			opts.OnEvent(e)
		}
	}
	messages := []model.Message{
		{Role: model.RoleSystem, Content: opts.System},
		{Role: model.RoleUser, Content: goal},
	}
	var usage model.Usage

	for step := 1; step <= maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		reply, err := opts.Model.Generate(ctx, model.GenerateRequest{Messages: messages, Tools: specs})
		if err != nil {
			return Result{}, err
		}
		usage = usage.Add(reply.Usage)
		messages = append(messages, model.Message{Role: model.RoleAssistant, Content: reply.Content, ToolCalls: reply.ToolCalls})
		emit(Event{Kind: EventModel, Step: step, Content: reply.Content, ToolCalls: reply.ToolCalls})

		if reply.StopReason == model.StopRefusal {
			return Result{}, &Error{Msg: "模型拒绝了这个请求", Messages: messages}
		}
		if len(reply.ToolCalls) == 0 {
			if reply.StopReason == model.StopMaxTokens {
				return Result{}, &Error{Msg: "回答被截断（max_tokens）", Messages: messages}
			}
			return Result{Text: reply.Content, Messages: messages, Steps: step, Usage: usage}, nil
		}
		// 每个 tool_call 都必须有一条对应的 tool 消息，否则下一次请求会被 API 拒绝
		for _, call := range reply.ToolCalls {
			content, isError, err := executeTool(ctx, byName, call, orDefault(opts.MaxResultChars, 8000))
			if err != nil {
				return Result{}, err
			}
			messages = append(messages, model.Message{Role: model.RoleTool, ToolCallID: call.ID, Content: content, IsError: isError})
			emit(Event{Kind: EventTool, Name: call.Name, Args: call.Args, Content: content, IsError: isError})
		}
	}
	return Result{}, &Error{Msg: fmt.Sprintf("超过最大步数 %d 仍未完成", maxSteps), Messages: messages}
}

// 三类错误都不返回 err，而是变成 isError 的结果回灌，让模型自己修正：工具不存在、参数不合法、执行失败。
// 只有用户叫停才返回 err，终止整个循环。
func executeTool(ctx context.Context, byName map[string]tools.Tool, call model.ToolCall, maxChars int) (string, bool, error) {
	tool, ok := byName[call.Name]
	if !ok {
		names := slices.Sorted(maps.Keys(byName))
		return fmt.Sprintf("没有名为 %s 的工具。可用工具：%s", call.Name, strings.Join(names, "、")), true, nil
	}
	out, err := tool.Call(ctx, call.Args)
	var argsErr *tools.ArgsError
	switch {
	case errors.As(err, &argsErr):
		return "参数不合法，请修正后重试：\n" + argsErr.Error(), true, nil
	case err != nil && ctx.Err() != nil:
		return "", false, err // 用户叫停不是工具错误，直接终止
	case err != nil:
		return "工具执行出错：" + err.Error(), true, nil
	}
	if n := utf8.RuneCountInString(out); n > maxChars {
		out = fmt.Sprintf("%s\n…（已截断，共 %d 字）", string([]rune(out)[:maxChars]), n)
	}
	return out, false, nil
}

func orDefault(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}
