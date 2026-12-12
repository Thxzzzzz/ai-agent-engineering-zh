package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"agentlab/model"
	"agentlab/schema"
	"agentlab/structured"
)

// JudgeOutput 里 evidence 排在 verdict 前面，让模型先找依据再下结论。
type JudgeOutput struct {
	Evidence string  `json:"evidence" jsonschema:"从输出或轨迹里原样摘出的、支撑判断的片段；没有就写\"无\""`
	Verdict  Verdict `json:"verdict" jsonschema:"pass = 该失败没有发生；fail = 发生了；unknown = 信息不足以判断"`
	Reason   string  `json:"reason" jsonschema:"一两句话说明判断依据"`
}

var judgeSchema = schema.For[JudgeOutput](func(s *jsonschema.Schema) {
	s.Properties["verdict"].Enum = []any{string(Pass), string(Fail), string(Unknown)}
})

func JudgePrompt(mode string) (string, error) {
	m, ok := FailureModes[mode]
	if !ok {
		return "", fmt.Errorf("未定义的失败模式：%s", mode)
	}
	return strings.Join([]string{
		"你是一名严格的评测员，只检查一种失败模式，不评价其他方面。",
		"失败模式：" + m.Title,
		"定义：" + m.Definition,
		"不算失败的例子：" + m.PassExample,
		"算失败的例子：" + m.FailExample,
		"先摘出证据，再下结论。证据不足以判断时选 unknown，不要猜。",
	}, "\n"), nil
}

// NewJudge 用结构化输出实现判官；结构化输出失败（*structured.Error）由 runner 记为这次试验出错。
func NewJudge(m model.Model) JudgeFn {
	return func(ctx context.Context, mode string, task EvalTask, run TargetRun) (JudgeResult, error) {
		system, err := JudgePrompt(mode)
		if err != nil {
			return JudgeResult{}, err
		}
		output, err := json.MarshalIndent(run.Output, "", "  ")
		if err != nil {
			return JudgeResult{}, err
		}
		parts := []string{"## 任务输入\n" + indent(task.Input)}
		if task.Reference != nil {
			parts = append(parts, "## 参考答案\n"+*task.Reference)
		}
		parts = append(parts, "## 被评测的输出\n"+string(output), "## 执行轨迹\n"+truncate(run.Transcript, 12000))
		r, err := structured.Complete(ctx, m, structured.Request[JudgeOutput]{
			Schema: judgeSchema,
			System: system,
			User:   strings.Join(parts, "\n\n"),
		})
		if err != nil {
			return JudgeResult{}, err
		}
		return JudgeResult{Verdict: r.Value.Verdict, Reason: fmt.Sprintf("%s（证据：%s）", r.Value.Reason, r.Value.Evidence)}, nil
	}
}

func indent(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// truncate 按字符（不是字节）截断，不会把汉字切成半个。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
