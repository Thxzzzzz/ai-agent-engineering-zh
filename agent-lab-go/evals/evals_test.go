package evals_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"agentlab/evals"
	"agentlab/model"
)

var ctx = context.Background()

func task(id string, edit func(t *evals.EvalTask)) evals.EvalTask {
	t := evals.EvalTask{ID: id, Suite: evals.SuiteRegression, Target: evals.TargetTriage, Input: json.RawMessage(`{"n":"` + id + `"}`), Source: "manual"}
	if edit != nil {
		edit(&t)
	}
	return t
}

func assertions(t *testing.T, raw string) []evals.Assertion {
	t.Helper()
	var as []evals.Assertion
	if err := json.Unmarshal([]byte(raw), &as); err != nil {
		t.Fatal(err)
	}
	return as
}

func both(target evals.Target) map[evals.TargetName]evals.Target {
	return map[evals.TargetName]evals.Target{evals.TargetTriage: target, evals.TargetAgent: target}
}

func runEval(t *testing.T, tasks []evals.EvalTask, opts evals.RunOptions) []evals.TrialResult {
	t.Helper()
	results, err := evals.RunEval(ctx, tasks, opts)
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// ---- 代码 grader ----

// 拦：输出缺字段时被当作通过
func TestMissingPathFails(t *testing.T) {
	if got := evals.GradeAssertions(map[string]any{}, assertions(t, `[{"path":"category","equals":"bug"}]`)); len(got) != 1 {
		t.Fatalf("equals 应失败，得到 %v", got)
	}
	if got := evals.GradeAssertions(map[string]any{}, assertions(t, `[{"path":"reply","excludes":"保证"}]`)); len(got) != 1 {
		t.Fatalf("excludes 应失败，得到 %v", got)
	}
}

// 拦：嵌套路径、数组下标取值写错
func TestNestedPathAndIndex(t *testing.T) {
	out := map[string]any{"todos": []any{map[string]any{"title": "交周报", "done": true}}}
	got := evals.GradeAssertions(out, assertions(t, `[{"path":"todos.0.done","equals":true},{"path":"todos.0.title","includes":"周报"},{"path":"todos.length","equals":1}]`))
	if len(got) != 0 {
		t.Fatalf("应全部通过，得到 %v", got)
	}
}

// ---- 指标 ----

// 拦：把 pass@k 与 pass^k 算反，或忘了 k 越大 pass^k 越低
func TestPassAtKRisesPassHatKFalls(t *testing.T) {
	cases := []struct{ got, want float64 }{
		{evals.PassAtK(4, 3, 1), 0.75},
		{evals.PassHatK(4, 3, 1), 0.75},
		{evals.PassAtK(4, 3, 2), 1},
		{evals.PassHatK(4, 3, 2), 0.5},
		{evals.PassHatK(5, 5, 5), 1},
		{evals.PassHatK(5, 0, 1), 0},
	}
	for i, c := range cases {
		if !near(c.got, c.want) {
			t.Errorf("第 %d 组：得到 %v，应为 %v", i+1, c.got, c.want)
		}
	}
}

// 拦：大 n 时组合数溢出成 NaN
func TestLargeNIsStable(t *testing.T) {
	want := (150.0 * 149 * 148) / (200.0 * 199 * 198)
	if got := evals.PassHatK(200, 150, 3); !near(got, want) {
		t.Fatalf("得到 %v，应为 %v", got, want)
	}
}

// ---- runner ----

// 拦：试验之间共享状态，上一次的副作用污染下一次
func TestEachTrialGetsCleanEnv(t *testing.T) {
	target := func(ctx context.Context, _ json.RawMessage) (evals.TargetRun, error) {
		env := evals.NewTodoEnv([]string{"交周报"})
		if _, err := env.Tools[1].Call(ctx, json.RawMessage(`{"title":"订会议室"}`)); err != nil {
			return evals.TargetRun{}, err
		}
		return evals.TargetRun{Output: map[string]any{"todos": env.State()}}, nil
	}
	tk := task("t1", func(t2 *evals.EvalTask) {
		t2.Expect = assertions(t, `[{"path":"todos.1.title","equals":"订会议室"},{"path":"todos.length","equals":2}]`)
	})
	for _, r := range runEval(t, []evals.EvalTask{tk}, evals.RunOptions{K: 3, Concurrency: 3, Targets: both(target)}) {
		if r.Verdict != evals.Pass {
			t.Fatalf("第 %d 次试验：%s %v", r.Trial, r.Verdict, r.Failures)
		}
	}
}

// 拦：并发上限失效，把模型的速率限制打爆
func TestConcurrencyLimit(t *testing.T) {
	var running, peak atomic.Int32
	target := func(context.Context, json.RawMessage) (evals.TargetRun, error) {
		n := running.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		running.Add(-1)
		return evals.TargetRun{Output: map[string]any{}}, nil
	}
	runEval(t, []evals.EvalTask{task("a", nil), task("b", nil), task("c", nil)}, evals.RunOptions{K: 4, Concurrency: 2, Targets: both(target)})
	if got := peak.Load(); got != 2 {
		t.Fatalf("同时运行的峰值是 %d，应为 2", got)
	}
}

// 拦：target 出错时整个评测中断，或错误被当作通过
func TestTargetErrorIsFailure(t *testing.T) {
	i := 0
	flaky := func(context.Context, json.RawMessage) (evals.TargetRun, error) {
		i++
		if i%2 == 1 {
			return evals.TargetRun{}, errors.New("模型超时")
		}
		return evals.TargetRun{Output: map[string]any{}}, nil
	}
	results := runEval(t, []evals.EvalTask{task("x", nil)}, evals.RunOptions{K: 4, Concurrency: 1, Targets: both(flaky)})
	failed := 0
	for _, r := range results {
		if r.Verdict == evals.Fail {
			failed++
		}
	}
	if failed != 2 {
		t.Fatalf("失败 %d 次，应为 2", failed)
	}
	if got := evals.Summarize(results, 2).PassHatK; !near(got, 1.0/6) {
		t.Fatalf("pass^2 = %v，应为 1/6", got)
	}
}

// 拦：判官说 unknown 时被当成通过
func TestJudgeUnknownIsUnknown(t *testing.T) {
	target := func(context.Context, json.RawMessage) (evals.TargetRun, error) {
		return evals.TargetRun{Output: map[string]any{"reply": "好的"}}, nil
	}
	judge := func(context.Context, string, evals.EvalTask, evals.TargetRun) (evals.JudgeResult, error) {
		return evals.JudgeResult{Verdict: evals.Unknown, Reason: "缺上下文"}, nil
	}
	tk := task("u", func(t *evals.EvalTask) { t.Judge = []string{"ignores_main_question"} })
	results := runEval(t, []evals.EvalTask{tk}, evals.RunOptions{K: 1, Concurrency: 1, Targets: both(target), Judge: judge})
	if results[0].Verdict != evals.Unknown {
		t.Fatalf("得到 %s", results[0].Verdict)
	}
}

// ---- 基线对比与判官对齐 ----

func trial(taskID string, pass bool) evals.TrialResult {
	v := evals.Fail
	if pass {
		v = evals.Pass
	}
	return evals.TrialResult{TaskID: taskID, Verdict: v}
}

// 拦：回归被平均数掩盖（一个任务坏了、另一个变好，总分不变）
func TestDiffBaselinePerTask(t *testing.T) {
	d := evals.DiffBaseline(
		[]evals.TrialResult{trial("a", false), trial("b", true)},
		[]evals.TrialResult{trial("a", true), trial("b", false)},
	)
	if want := (evals.Diff{Regressions: []string{"a"}, Fixes: []string{"b"}}); !reflect.DeepEqual(d, want) {
		t.Fatalf("得到 %+v", d)
	}
}

// 拦：TPR/TNR 的分母用错
func TestAlignment(t *testing.T) {
	rows := func(vs ...evals.Verdict) []evals.Row {
		out := make([]evals.Row, len(vs))
		for i, v := range vs {
			out[i] = evals.Row{Key: string(rune('1' + i)), Verdict: v}
		}
		return out
	}
	a := evals.Align(rows(evals.Pass, evals.Pass, evals.Fail, evals.Fail), rows(evals.Pass, evals.Fail, evals.Fail, evals.Pass))
	if a.TPR != 0.5 || a.TNR != 0.5 {
		t.Fatalf("TPR=%v TNR=%v，应都是 0.5", a.TPR, a.TNR)
	}
	if a.Confusion.FP != 1 {
		t.Fatalf("fp = %d，应为 1", a.Confusion.FP)
	}
}

// 拦：同一个输入反复进候选集；正常通过的样本也被收进来
func TestPickCandidates(t *testing.T) {
	str := func(s string) *string { return &s }
	line := func(id, input string, err, feedback *string) evals.TraceLine {
		return evals.TraceLine{ID: id, Target: evals.TargetTriage, Input: json.RawMessage(input), Error: err, Feedback: feedback}
	}
	picked := evals.PickCandidates([]evals.TraceLine{
		line("1", `{"a":1}`, nil, str("approved")),
		line("2", `{"a":2}`, str("超时"), nil),
		line("3", `{ "a": 2 }`, nil, str("rejected")),
		line("4", `{"a":3}`, nil, str("edited")),
	}, map[string]bool{})
	var sources []string
	for _, p := range picked {
		sources = append(sources, p.Source)
	}
	if want := []string{"trace:2", "trace:4"}; !reflect.DeepEqual(sources, want) {
		t.Fatalf("得到 %v", sources)
	}
}

// ---- 评测对象接上真实管线 ----

// 拦：评测对象和 P1/P2 的接口没接对（字段名、路由、工具参数），导致整套评测在真实模型上一跑就全错
func TestTargetsWireIntoRealPipelines(t *testing.T) {
	tasks, err := evals.LoadTasks("tasks.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]evals.EvalTask{}
	for _, tk := range tasks {
		byID[tk.ID] = tk
	}
	triageModel := model.NewFake(model.Reply(model.GenerateResult{ToolCalls: []model.ToolCall{
		model.Call("", "emit_result", map[string]any{
			"summary":      "希望月报导出支持按部门筛选",
			"category":     "request",
			"urgency":      "normal",
			"needs_reply":  true,
			"todos":        []any{},
			"missing_info": []any{},
			"reply_draft":  "收到，我先确认可行性，周五前答复你。",
			"confidence":   0.8,
		}),
	}}))
	agentModel := model.NewFake(
		model.Reply(model.GenerateResult{ToolCalls: []model.ToolCall{model.Call("", "add_todo", map[string]any{"title": "交周报"})}}),
		model.Reply(model.GenerateResult{Content: "清单里已存在「交周报」，没有重复添加。"}),
	)
	targets := map[evals.TargetName]evals.Target{evals.TargetTriage: evals.TriageTarget(triageModel), evals.TargetAgent: evals.AgentTarget(agentModel)}
	results := runEval(t, []evals.EvalTask{byID["triage-export-filter"], byID["agent-add-dup"]}, evals.RunOptions{K: 1, Concurrency: 1, Targets: targets})
	for _, r := range results {
		if r.Verdict != evals.Pass {
			t.Errorf("%s：%s %v", r.TaskID, r.Verdict, r.Failures)
		}
	}
}
