package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
)

// Step 是剧本的一步：根据收到的请求给出回复。固定回复用 Reply 包一下；
// 需要断言"模型这一轮看到了什么"、或模拟"看到某个工具结果后再决定怎么回"时直接写函数。
// 没填的字段按默认值补：Usage 为 100/20/0，StopReason 按有没有工具调用推断。
type Step func(req GenerateRequest) GenerateResult

// Reply 把一个固定回复包成一步剧本。
func Reply(r GenerateResult) Step {
	return func(GenerateRequest) GenerateResult { return r }
}

// FakeModel 是离线测试用的假模型：按剧本依次返回回复，并记下每次收到的请求。
// 可以被多个 goroutine 同时调用（分诊批处理会并发请求）。
type FakeModel struct {
	mu       sync.Mutex
	script   []Step
	requests []GenerateRequest
}

func NewFake(script ...Step) *FakeModel {
	return &FakeModel{script: script}
}

func (f *FakeModel) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	if err := ctx.Err(); err != nil {
		return GenerateResult{}, err
	}
	f.mu.Lock()
	// 存快照：调用方之后还会往同一个切片里 append，不复制的话断言会看到"未来"的消息
	f.requests = append(f.requests, GenerateRequest{Messages: cloneMessages(req.Messages), Tools: slices.Clone(req.Tools)})
	n := len(f.requests)
	f.mu.Unlock()
	if n > len(f.script) {
		return GenerateResult{}, fmt.Errorf("FakeModel 脚本用完了：第 %d 次调用没有预设回复", n)
	}
	r := f.script[n-1](req)
	if r.Usage == (Usage{}) {
		r.Usage = Usage{InputTokens: 100, OutputTokens: 20}
	}
	if r.StopReason == "" {
		r.StopReason = StopEnd
		if len(r.ToolCalls) > 0 {
			r.StopReason = StopToolUse
		}
	}
	return r, nil
}

// Requests 返回目前为止收到的全部请求（快照）。
func (f *FakeModel) Requests() []GenerateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

func cloneMessages(ms []Message) []Message {
	out := make([]Message, len(ms))
	for i, m := range ms {
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for j := range m.ToolCalls {
			m.ToolCalls[j].Args = bytes.Clone(m.ToolCalls[j].Args)
		}
		out[i] = m
	}
	return out
}

var seq atomic.Int64

// Call 构造一次工具调用；args 会被编码成 JSON，id 为空时自动编号。
func Call(id, name string, args any) ToolCall {
	if id == "" {
		id = fmt.Sprintf("call_%d", seq.Add(1))
	}
	raw, err := json.Marshal(args)
	if err != nil {
		panic(fmt.Sprintf("Call 的参数无法编码成 JSON：%v", err))
	}
	return ToolCall{ID: id, Name: name, Args: raw}
}
