// Package evals 是 P6 的评测流水线：任务集 → 每任务 k 次试验 → 代码 grader 与 LLM 判官 → 指标与报告。
// 任务写在 evals/tasks.jsonl，每行一个 EvalTask。
package evals

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Op 是断言的种类。TS 版用判别联合，这里用 Op 字段区分。
type Op string

const (
	OpEquals   Op = "equals"
	OpOneOf    Op = "oneOf"
	OpIncludes Op = "includes"
	OpExcludes Op = "excludes"
	OpMatches  Op = "matches"
)

var ops = []Op{OpEquals, OpOneOf, OpIncludes, OpExcludes, OpMatches}

// Assertion 在 JSON 里写成 {"path": "a.b", "<op>": 期望}，每条只能有一种 op。
// Want 是解码后的普通 JSON 值：equals 为任意值，oneOf 为 []any，其余为 string。
type Assertion struct {
	Path string
	Op   Op
	Want any
}

func (a *Assertion) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("断言必须是对象：%w", err)
	}
	if err := json.Unmarshal(m["path"], &a.Path); err != nil || a.Path == "" {
		return fmt.Errorf("断言缺少 path")
	}
	delete(m, "path")
	if len(m) != 1 {
		return fmt.Errorf("断言 %s 必须恰好有一种判断（%v）", a.Path, ops)
	}
	for key, raw := range m {
		a.Op = Op(key)
		var err error
		switch a.Op {
		case OpEquals:
			err = json.Unmarshal(raw, &a.Want)
		case OpOneOf:
			var list []any
			err = json.Unmarshal(raw, &list)
			a.Want = list
		case OpIncludes, OpExcludes, OpMatches:
			var s string
			err = json.Unmarshal(raw, &s)
			a.Want = s
		default:
			return fmt.Errorf("断言 %s 的判断 %q 不认识，可用：%v", a.Path, key, ops)
		}
		if err != nil {
			return fmt.Errorf("断言 %s 的 %s 取值不对：%w", a.Path, key, err)
		}
	}
	return nil
}

func (a Assertion) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"path": a.Path, string(a.Op): a.Want})
}

type Suite string

const (
	SuiteRegression Suite = "regression" // 回归集应接近全过
	SuiteCapability Suite = "capability" // 能力集一开始通过率偏低是正常的
)

type TargetName string

const (
	TargetTriage TargetName = "triage"
	TargetAgent  TargetName = "agent"
)

type EvalTask struct {
	ID        string          `json:"id"`
	Suite     Suite           `json:"suite"`
	Target    TargetName      `json:"target"`
	Input     json.RawMessage `json:"input"`     // 交给 target 自己解码，评测框架不关心它的结构
	Expect    []Assertion     `json:"expect"`    // 代码 grader：能用代码判的都用代码判
	Judge     []string        `json:"judge"`     // 需要 LLM 判官检查的失败模式 id（见 failure_modes.go）
	Reference *string         `json:"reference"` // 参考答案，给人和判官看
	Tags      []string        `json:"tags"`
	Source    string          `json:"source"` // manual 或 trace:<id>
}

type Verdict string

const (
	Pass    Verdict = "pass"
	Fail    Verdict = "fail"
	Unknown Verdict = "unknown"
)

type Failure struct {
	Mode   string `json:"mode"`
	Detail string `json:"detail"`
}

type TrialResult struct {
	TaskID   string    `json:"taskId"`
	Trial    int       `json:"trial"`
	Verdict  Verdict   `json:"verdict"`
	Failures []Failure `json:"failures"`
	Output   any       `json:"output"` // 已规整成普通 JSON 值（map[string]any、[]any…）
	Error    *string   `json:"error"`
	Ms       float64   `json:"ms"`
}

// TargetRun 是被评测对象跑一次的结果。Output 可以是任意能编码成 JSON 的值。
type TargetRun struct {
	Output     any
	Transcript string
}

// Target 每次调用都要重新建环境，试验之间不共享任何状态。
type Target func(ctx context.Context, input json.RawMessage) (TargetRun, error)

type JudgeResult struct {
	Verdict Verdict
	Reason  string
}

type JudgeFn func(ctx context.Context, mode string, task EvalTask, run TargetRun) (JudgeResult, error)

// joinOr 把列表用顿号连起来，空列表显示 empty。
func joinOr(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return strings.Join(items, "、")
}
