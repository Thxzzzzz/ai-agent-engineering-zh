package agent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentlab/agent"
	"agentlab/model"
	"agentlab/tools"
)

func opts(m model.Model) agent.Options {
	return agent.Options{Model: m, System: "测试", Tools: []tools.Tool{tools.Calculator}}
}

func calls(cs ...model.ToolCall) model.Step {
	return model.Reply(model.GenerateResult{ToolCalls: cs})
}

func text(s string) model.Step {
	return model.Reply(model.GenerateResult{Content: s})
}

func last(ms []model.Message) model.Message { return ms[len(ms)-1] }

// 拦：忘了把工具结果追加进上下文，模型第二轮看不到 42
func TestToolResultIsFedBack(t *testing.T) {
	m := model.NewFake(calls(model.Call("c1", "calculator", map[string]any{"expression": "6*7"})), text("答案是 42"))
	r, err := agent.Run(context.Background(), "6 乘 7 是多少", opts(m))
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "答案是 42" || r.Steps != 2 {
		t.Fatalf("得到 %q，%d 步", r.Text, r.Steps)
	}
	want := model.Message{Role: model.RoleTool, ToolCallID: "c1", Content: "42", IsError: false}
	if got := last(m.Requests()[1].Messages); !reflect.DeepEqual(got, want) {
		t.Fatalf("第二轮最后一条消息是 %+v", got)
	}
}

// 拦：模型幻觉出一个工具名，整个程序崩溃
func TestUnknownToolIsFedBackAndLoopContinues(t *testing.T) {
	m := model.NewFake(calls(model.Call("", "web_search", map[string]any{"q": "x"})), text("我没有搜索工具"))
	r, err := agent.Run(context.Background(), "搜一下", opts(m))
	if err != nil {
		t.Fatal(err)
	}
	if fed := last(m.Requests()[1].Messages); fed.Role != model.RoleTool || !fed.IsError {
		t.Fatalf("回灌的是 %+v", fed)
	}
	if r.Text != "我没有搜索工具" {
		t.Fatalf("得到 %q", r.Text)
	}
}

// 拦：不校验就执行工具，用错误的参数改了外部数据
func TestInvalidArgsAreNotExecuted(t *testing.T) {
	ran := false
	spy := tools.New("calculator", "", func(context.Context, tools.CalculatorArgs) (string, error) {
		ran = true
		return "0", nil
	})
	m := model.NewFake(calls(model.Call("", "calculator", map[string]any{"expr": "1+1"})), text("好"))
	o := opts(m)
	o.Tools = []tools.Tool{spy}
	if _, err := agent.Run(context.Background(), "算", o); err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Fatal("参数不合法时工具不应该被执行")
	}
	// 回灌的是字段级错误：jsonschema-go 报告第一处违规，这里是多出来的 expr 字段
	if fed := last(m.Requests()[1].Messages); !fed.IsError || !strings.Contains(fed.Content, `"expr"`) {
		t.Fatalf("回灌的是 %+v", fed)
	}
}

// 拦：模型绕圈时循环永不停止
func TestMaxStepsReturnsErrorWithTranscript(t *testing.T) {
	loopForever := func(model.GenerateRequest) model.GenerateResult {
		return model.GenerateResult{ToolCalls: []model.ToolCall{model.Call("", "calculator", map[string]any{"expression": "1+1"})}}
	}
	m := model.NewFake(loopForever, loopForever, loopForever)
	o := opts(m)
	o.MaxSteps = 3
	_, err := agent.Run(context.Background(), "绕圈", o)
	var agentErr *agent.Error
	if !errors.As(err, &agentErr) {
		t.Fatalf("应该返回 *agent.Error，得到 %v", err)
	}
	if n := len(agentErr.Messages); n != 2+3*2 {
		t.Fatalf("消息记录有 %d 条", n)
	}
}

// 拦：用户已经叫停，循环还在继续请求模型
func TestCancelStopsRequestingModel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := model.NewFake(
		func(model.GenerateRequest) model.GenerateResult {
			cancel()
			return model.GenerateResult{ToolCalls: []model.ToolCall{model.Call("", "calculator", map[string]any{"expression": "1+1"})}}
		},
		text("不应该走到这里"),
	)
	_, err := agent.Run(ctx, "算", opts(m))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应该返回 context.Canceled，得到 %v", err)
	}
	if n := len(m.Requests()); n != 1 {
		t.Fatalf("叫停后又请求了模型，共 %d 次", n)
	}
}

// 拦：把"抱歉，无法协助"当成正常答案返回给上层
func TestRefusalIsAnError(t *testing.T) {
	m := model.NewFake(model.Reply(model.GenerateResult{Content: "抱歉，无法协助", StopReason: model.StopRefusal}))
	_, err := agent.Run(context.Background(), "x", opts(m))
	if err == nil || !strings.Contains(err.Error(), "拒绝") {
		t.Fatalf("应该报拒绝，得到 %v", err)
	}
}

// 拦：路径穿越，读到笔记目录之外的文件
func TestReadNoteRejectsPathsOutsideDir(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "notes")
	must(t, os.Mkdir(notes, 0o755))
	must(t, os.WriteFile(filepath.Join(notes, "weekly.md"), []byte("周报模板"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "secret.md"), []byte("机密"), 0o644))
	must(t, os.Symlink(filepath.Join(dir, "secret.md"), filepath.Join(notes, "link.md")))
	readNote := tools.ReadNote(notes)
	ctx := context.Background()

	if out, err := readNote.Call(ctx, []byte(`{"name":"weekly.md"}`)); err != nil || out != "周报模板" {
		t.Fatalf("读 weekly.md 得到 %q, %v", out, err)
	}
	for _, name := range []string{"../../etc/passwd", "/etc/passwd", "link.md"} {
		out, err := readNote.Call(ctx, []byte(`{"name":"`+name+`"}`))
		if err == nil || !strings.Contains(err.Error(), "只能读取") {
			t.Fatalf("%s 应该被拒绝，得到 %q, %v", name, out, err)
		}
	}
}

// 拦：有人把 calculator 改成"执行代码"的实现
func TestCalculatorOnlyDoesArithmetic(t *testing.T) {
	for expr, want := range map[string]float64{"(1200 - 300) * 2 / 3": 600, "-3 + 5": 2} {
		if got, err := tools.Evaluate(expr); err != nil || got != want {
			t.Fatalf("%s = %v, %v；期望 %v", expr, got, err, want)
		}
	}
	if _, err := tools.Evaluate("process.exit(1)"); err == nil {
		t.Fatal("非算术表达式应该报错")
	}
	if _, err := tools.Evaluate("1 / 0"); err == nil || !strings.Contains(err.Error(), "除数为 0") {
		t.Fatalf("1 / 0 应该报除数为 0，得到 %v", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
