package harness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"agentlab/harness"
)

var ctx = context.Background()

// 测试二进制带上这个环境变量启动时，自己就充当 Stop hook 进程，用来测真实的 stdin 与退出码。
const hookEnv = "HARNESS_TEST_RUN_STOP_HOOK"

func TestMain(m *testing.M) {
	if os.Getenv(hookEnv) == "1" {
		os.Exit(harness.RunStopHook(context.Background(), os.Stdin, os.Stderr))
	}
	os.Exit(m.Run())
}

// ---- 功能清单 ----

var before = harness.InitFeatures([]string{"导出支持按部门筛选", "筛选条件写进文件名"})

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 拦：只改 passes 的合法更新被误判为越权
func TestOnlyPassesChangedIsFine(t *testing.T) {
	after := slices.Clone(before)
	after[0].Passes = true
	if v := harness.CheckIntegrity(before, mustJSON(t, after)); len(v) != 0 {
		t.Fatalf("误报违规：%v", v)
	}
}

// 拦：agent 改写验收描述、删掉做不出来的条目来"完成"任务
func TestRewriteOrDeleteIsViolationAndRepairKeepsPasses(t *testing.T) {
	after := mustJSON(t, []map[string]any{{"id": "F1", "description": "导出支持筛选（部门筛选另行处理）", "passes": true}})
	if v := harness.CheckIntegrity(before, after); len(v) < 2 {
		t.Fatalf("应至少两条违规，得到 %v", v)
	}
	want := []harness.Feature{
		{ID: "F1", Description: "导出支持按部门筛选", Passes: true},
		{ID: "F2", Description: "筛选条件写进文件名", Passes: false},
	}
	if got := harness.Repair(before, after); !reflect.DeepEqual(got, want) {
		t.Fatalf("修复结果 %+v", got)
	}
}

// ---- Stop hook ----

// 拦：有未提交改动时放行，agent 宣布完成但改动没保存
func TestStopHookBlocksWithDirtyFiles(t *testing.T) {
	if code, _ := harness.Decide(harness.HookInput{}, []string{" M src/export.go"}); code != 2 {
		t.Fatalf("退出码 %d，应为 2", code)
	}
}

// 拦：每次都阻止，agent 永远停不下来
func TestStopHookAllowsAfterOneContinuation(t *testing.T) {
	if code, _ := harness.Decide(harness.HookInput{StopHookActive: true}, []string{" M src/export.go"}); code != 0 {
		t.Fatalf("退出码 %d，应为 0", code)
	}
}

// 拦：hook 进程本身的 IO 写错（读不到 stdin、退出码不对）
func TestStopHookAsRealProcess(t *testing.T) {
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init 失败：%v %s", err, out)
	}
	run := func(input harness.HookInput) (int, string) {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), hookEnv+"=1")
		cmd.Stdin = bytes.NewReader(mustJSON(t, input))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), stderr.String()
	}
	if code, msg := run(harness.HookInput{Cwd: repo}); code != 0 {
		t.Fatalf("干净仓库退出码 %d：%s", code, msg)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, msg := run(harness.HookInput{Cwd: repo})
	if code != 2 || !strings.Contains(msg, "a.txt") {
		t.Fatalf("有改动时退出码 %d，stderr：%s", code, msg)
	}
	if code, _ := run(harness.HookInput{Cwd: repo, StopHookActive: true}); code != 0 {
		t.Fatalf("续跑过一次后退出码 %d，应为 0", code)
	}
}

// ---- CI 状态 ----

// 拦：有一个检查失败却报"通过"，或还在跑就报"通过"
func TestClassifyChecks(t *testing.T) {
	run := func(status, conclusion string) harness.Check {
		return harness.Check{Typename: "CheckRun", Status: status, Conclusion: conclusion}
	}
	status := func(state string) harness.Check { return harness.Check{Typename: "StatusContext", State: state} }
	cases := []struct {
		checks []harness.Check
		want   harness.CiState
	}{
		{nil, harness.CiNone},
		{[]harness.Check{run("COMPLETED", "SUCCESS"), run("IN_PROGRESS", "")}, harness.CiPending},
		{[]harness.Check{run("IN_PROGRESS", ""), status("FAILURE")}, harness.CiFailure},
		{[]harness.Check{run("COMPLETED", "SKIPPED"), status("SUCCESS")}, harness.CiSuccess},
	}
	for i, c := range cases {
		if got := harness.ClassifyChecks(c.checks); got != c.want {
			t.Errorf("第 %d 组：得到 %s，应为 %s", i+1, got, c.want)
		}
	}
}

// ---- 事件流解析 ----

// 拦：成本、会话 id 取不到，预算刹车形同虚设
func TestParseResultEvent(t *testing.T) {
	line := `{"type":"result","subtype":"success","is_error":false,"result":"完成 F1","session_id":"s1","total_cost_usd":0.42}`
	e, ok := harness.ParseEventLine(line)
	if !ok || e.Kind != harness.EventResult || e.CostUSD != 0.42 || e.SessionID != "s1" || e.IsError {
		t.Fatalf("得到 %+v", e)
	}
}

// 拦：遇到不认识的事件或非 JSON 行就崩溃
func TestUnknownAndNonJSONLines(t *testing.T) {
	for _, line := range []string{`{"type":"stream_event"}`, "warning: something"} {
		if e, ok := harness.ParseEventLine(line); !ok || e.Kind != harness.EventOther {
			t.Errorf("%s 应归为 other，得到 %+v", line, e)
		}
	}
	// 字段类型和预期不同（result 成了对象）时，其余字段照常取出
	if e, _ := harness.ParseEventLine(`{"type":"result","result":{"x":1},"total_cost_usd":0.1}`); e.Kind != harness.EventResult || e.CostUSD != 0.1 {
		t.Errorf("得到 %+v", e)
	}
	if _, ok := harness.ParseEventLine(""); ok {
		t.Error("空行应被忽略")
	}
}

// 拦：把工具调用当成普通文本，工具计数和进度显示失真
func TestParseToolUse(t *testing.T) {
	e, _ := harness.ParseEventLine(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{}}]}}`)
	if e.Kind != harness.EventTool || e.Tool != "Edit" {
		t.Fatalf("得到 %+v", e)
	}
}

// 拦：提示词被拆成多个参数，或忘了要求逐行 JSON 输出
func TestPromptIsSingleArgument(t *testing.T) {
	cmd := harness.BuildCommand(harness.AgentClaude, "做 F1；不要改 features 的描述")
	if got := cmd[slices.Index(cmd, "-p")+1]; got != "做 F1；不要改 features 的描述" {
		t.Fatalf("-p 后面是 %q", got)
	}
	if !slices.Contains(cmd, "stream-json") {
		t.Fatal("没有要求 stream-json 输出")
	}
}

// ---- 任务文件 ----

// 拦：任务 id 带空格或斜杠，拼进分支名和目录后出问题；缺省值没生效
func TestTaskIDSafeAndDefaults(t *testing.T) {
	if _, err := harness.ParseTask([]byte(`{"id":"Export Filter","title":"t","repo":"/r","acceptance":["a"],"verify":["go","test"]}`)); err == nil {
		t.Fatal("带空格和大写的 id 应被拒绝")
	}
	task, err := harness.ParseTask([]byte(`{"id":"export-filter","title":"t","repo":"/r","acceptance":["a"],"verify":["go","test"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if task.Base != "main" || task.Agent != "claude" || task.MaxSessions != 8 {
		t.Fatalf("缺省值没生效：%+v", task)
	}
}
