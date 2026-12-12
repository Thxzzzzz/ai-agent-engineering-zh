package harness

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Feature 是功能清单的一条：把验收点展开成 JSON，agent 只允许改 passes 字段。
// 用 JSON 而不是 Markdown：模型更不容易随手改写 JSON 的结构和措辞。
type Feature struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Passes      bool   `json:"passes"`
}

func InitFeatures(acceptance []string) []Feature {
	out := make([]Feature, len(acceptance))
	for i, d := range acceptance {
		out[i] = Feature{ID: fmt.Sprintf("F%d", i+1), Description: d}
	}
	return out
}

// 把 agent 改过的文件宽松地解成普通 JSON 值：它可能被改成任何样子，连 JSON 都不是也有可能。
func looseList(after json.RawMessage) ([]map[string]any, bool) {
	var v any
	if json.Unmarshal(after, &v) != nil {
		return nil, false
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, len(arr))
	for i, x := range arr {
		out[i], _ = x.(map[string]any) // 不是对象的条目当成空对象，下面逐项报违规
	}
	return out, true
}

// CheckIntegrity 对比一轮前后的清单：除了 passes，任何改动（删条目、改描述、加条目、加字段）都算违规。
func CheckIntegrity(before []Feature, after json.RawMessage) []string {
	list, ok := looseList(after)
	if !ok {
		return []string{"features.json 不再是数组"}
	}
	var violations []string
	if len(list) != len(before) {
		violations = append(violations, fmt.Sprintf("条目数从 %d 变成了 %d", len(before), len(list)))
	}
	for i, b := range before {
		if i >= len(list) {
			break
		}
		a := list[i]
		if id, _ := a["id"].(string); id != b.ID {
			violations = append(violations, fmt.Sprintf("第 %d 条的 id 被改成了 %v", i+1, a["id"]))
		}
		if d, _ := a["description"].(string); d != b.Description {
			violations = append(violations, b.ID+" 的描述被改动")
		}
		if _, isBool := a["passes"].(bool); !isBool {
			violations = append(violations, b.ID+" 的 passes 不是布尔值")
		}
		var extra []string
		for k := range a {
			if k != "id" && k != "description" && k != "passes" {
				extra = append(extra, k)
			}
		}
		if len(extra) > 0 {
			slices.Sort(extra)
			violations = append(violations, fmt.Sprintf("%s 多了字段：%s", b.ID, strings.Join(extra, "、")))
		}
	}
	return violations
}

// Repair 保留合法的那部分改动（passes），其余恢复原样。
func Repair(before []Feature, after json.RawMessage) []Feature {
	list, _ := looseList(after)
	out := slices.Clone(before)
	for i, b := range out {
		for _, a := range list {
			if id, _ := a["id"].(string); id == b.ID {
				if p, ok := a["passes"].(bool); ok {
					out[i].Passes = p
				}
				break
			}
		}
	}
	return out
}

func AllPass(features []Feature) bool {
	for _, f := range features {
		if !f.Passes {
			return false
		}
	}
	return true
}
