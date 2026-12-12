package evals

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// 从线上 trace 挑出值得变成评测任务的样本：出错的、被用户拒绝或改写的。命令行入口是 cmd/evals-from-traces。
// trace 每行 {id, ts, target, input, output, error, feedback}，feedback 取 "approved" | "edited" | "rejected" | null。
type TraceLine struct {
	ID       string          `json:"id"`
	TS       string          `json:"ts"`
	Target   TargetName      `json:"target"`
	Input    json.RawMessage `json:"input"`
	Output   json.RawMessage `json:"output"`
	Error    *string         `json:"error"`
	Feedback *string         `json:"feedback"`
}

// InputFingerprint 给输入算指纹。先压掉空白，同一个输入换了缩进也认得出来。
func InputFingerprint(input json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, input) != nil {
		buf.Reset()
		buf.Write(input)
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])[:16]
}

func PickCandidates(lines []TraceLine, existing map[string]bool) []EvalTask {
	seen := make(map[string]bool, len(existing))
	for fp := range existing {
		seen[fp] = true
	}
	out := []EvalTask{}
	for _, t := range lines {
		feedback := ""
		if t.Feedback != nil {
			feedback = *t.Feedback
		}
		interesting := t.Error != nil || feedback == "edited" || feedback == "rejected"
		if !interesting {
			continue
		}
		fp := InputFingerprint(t.Input)
		if seen[fp] {
			continue // 同样的输入只收一次
		}
		seen[fp] = true
		tag := "feedback:" + feedback
		if t.Error != nil {
			tag = "error"
		}
		out = append(out, EvalTask{
			ID:        fmt.Sprintf("%s-%s", t.Target, fp),
			Suite:     SuiteCapability, // 先进能力集，修好并稳定通过后再"毕业"进回归集
			Target:    t.Target,
			Input:     t.Input,
			Expect:    []Assertion{}, // 由人补上：期望的字段与判官要查的失败模式
			Judge:     []string{},
			Reference: nil,
			Tags:      []string{tag},
			Source:    "trace:" + t.ID,
		})
	}
	return out
}

func ReadTraces(paths []string) ([]TraceLine, error) {
	var lines []TraceLine
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		for i, l := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(l) == "" {
				continue
			}
			var t TraceLine
			if err := json.Unmarshal([]byte(l), &t); err != nil {
				return nil, fmt.Errorf("%s 第 %d 行：%w", p, i+1, err)
			}
			lines = append(lines, t)
		}
	}
	return lines, nil
}

// ExistingFingerprints 返回任务集里已有输入的指纹；任务集还不存在时返回空集合。
func ExistingFingerprints(tasksPath string) (map[string]bool, error) {
	tasks, err := LoadTasks(tasksPath)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		out[InputFingerprint(t.Input)] = true
	}
	return out, nil
}
