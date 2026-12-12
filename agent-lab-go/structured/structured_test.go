package structured_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"agentlab/model"
	"agentlab/schema"
	"agentlab/structured"
)

type task struct {
	Title    string `json:"title"`
	Priority string `json:"priority"`
}

var taskSchema = schema.For[task](func(s *jsonschema.Schema) {
	s.Properties["priority"].Enum = []any{"low", "high"}
})

var req = structured.Request[task]{Schema: taskSchema, System: "提取任务", User: "月报导出加个按部门筛选，比较急"}

var usage = model.Usage{InputTokens: 100, OutputTokens: 10}

func emit(id string, args any) model.Step {
	return model.Reply(model.GenerateResult{ToolCalls: []model.ToolCall{model.Call(id, "emit_result", args)}, Usage: usage})
}

// 拦：给模型多塞了别的工具，让它有机会不调用 emit_result
func TestValidOnFirstTry(t *testing.T) {
	m := model.NewFake(emit("", map[string]any{"title": "月报导出加部门筛选", "priority": "high"}))
	r, err := structured.Complete(context.Background(), m, req)
	if err != nil {
		t.Fatal(err)
	}
	if r.Value != (task{"月报导出加部门筛选", "high"}) || r.Attempts != 1 {
		t.Fatalf("得到 %+v", r)
	}
	if tools := m.Requests()[0].Tools; len(tools) != 1 || tools[0].Name != "emit_result" {
		t.Fatalf("发出的工具是 %+v", tools)
	}
}

// 拦：不回灌直接重试（模型不知道错在哪），或回灌的信息里没有出错的字段
func TestFieldErrorsAreFedBack(t *testing.T) {
	m := model.NewFake(
		emit("a1", map[string]any{"title": "月报筛选", "priority": "urgent"}),
		emit("a2", map[string]any{"title": "月报筛选", "priority": "high"}),
	)
	r, err := structured.Complete(context.Background(), m, req)
	if err != nil {
		t.Fatal(err)
	}
	if r.Attempts != 2 || r.Usage.InputTokens != 200 {
		t.Fatalf("尝试 %d 次，输入 %d tokens", r.Attempts, r.Usage.InputTokens)
	}
	msgs := m.Requests()[1].Messages
	fed := msgs[len(msgs)-1]
	if fed.Role != model.RoleTool || fed.ToolCallID != "a1" || !fed.IsError || !strings.Contains(fed.Content, "priority") {
		t.Fatalf("回灌的是 %+v", fed)
	}
}

// 拦：模型输出了一段文字就被当成失败，白白浪费一次机会
func TestRemindsModelToCallTool(t *testing.T) {
	m := model.NewFake(model.Reply(model.GenerateResult{Content: "好的，这是结果：……"}), emit("", map[string]any{"title": "x", "priority": "low"}))
	r, err := structured.Complete(context.Background(), m, req)
	if err != nil {
		t.Fatal(err)
	}
	msgs := m.Requests()[1].Messages
	if r.Attempts != 2 || msgs[len(msgs)-1].Role != model.RoleUser {
		t.Fatalf("尝试 %d 次，最后一条消息是 %+v", r.Attempts, msgs[len(msgs)-1])
	}
}

// 拦：无限重试
func TestGivesUpAfterMaxAttempts(t *testing.T) {
	bad := emit("", map[string]any{"title": 1})
	m := model.NewFake(bad, bad, bad, bad)
	_, err := structured.Complete(context.Background(), m, req)
	var se *structured.Error
	if !errors.As(err, &se) || se.Reason != structured.FailInvalid {
		t.Fatalf("应该返回 invalid，得到 %v", err)
	}
	if n := len(m.Requests()); n != 3 {
		t.Fatalf("请求了 %d 次", n)
	}
}

// 拦：对重试没用的失败（拒答、截断）也重试，白花钱
func TestRefusalAndTruncationFailImmediately(t *testing.T) {
	for _, stop := range []model.StopReason{model.StopRefusal, model.StopMaxTokens} {
		t.Run(string(stop), func(t *testing.T) {
			m := model.NewFake(model.Reply(model.GenerateResult{StopReason: stop}), emit("", map[string]any{"title": "x", "priority": "low"}))
			_, err := structured.Complete(context.Background(), m, req)
			var se *structured.Error
			if !errors.As(err, &se) || string(se.Reason) != string(stop) {
				t.Fatalf("应该返回 %s，得到 %v", stop, err)
			}
			if n := len(m.Requests()); n != 1 {
				t.Fatalf("请求了 %d 次", n)
			}
		})
	}
}
