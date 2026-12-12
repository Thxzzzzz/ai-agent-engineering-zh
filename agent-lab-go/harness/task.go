// Package harness 是 P7 的编码 agent 驾驭器：在隔离的 worktree 里逐轮驱动编码 agent，
// 用功能清单、git 与 gh 的客观状态和独立复核判断进度与完成。
package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// CodingTask 是一个开发任务：由人写好，驾驭器只负责执行与核对，不替人改需求。
type CodingTask struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Repo        string   `json:"repo"`        // 仓库主目录的绝对路径
	Base        string   `json:"base"`        // 缺省 main
	Agent       string   `json:"agent"`       // claude 或 codex，缺省 claude
	Acceptance  []string `json:"acceptance"`  // 验收点，每条一句可验证的话
	Verify      []string `json:"verify"`      // 独立复核用的命令，如 ["go", "test", "./..."]
	MaxSessions int      `json:"maxSessions"` // 1–30，缺省 8
	MaxCostUSD  float64  `json:"maxCostUsd"`  // 大于 0，缺省 5
}

var idRe = regexp.MustCompile(`^[a-z0-9-]{3,40}$`)

// ParseTask 解析并校验任务文件：先填缺省值再解码（文件里写了的字段会覆盖它），拼错的字段名直接报错。
func ParseTask(data []byte) (CodingTask, error) {
	t := CodingTask{Base: "main", Agent: "claude", MaxSessions: 8, MaxCostUSD: 5}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return CodingTask{}, err
	}
	if err := t.Validate(); err != nil {
		return CodingTask{}, err
	}
	return t, nil
}

// Validate 一次列出全部问题，人改一遍就能改完。
func (t CodingTask) Validate() error {
	var problems []string
	add := func(field, msg string) { problems = append(problems, fmt.Sprintf("✖ %s：%s", field, msg)) }
	// id 会拼进分支名和目录名
	if !idRe.MatchString(t.ID) {
		add("id", "只用小写字母、数字和连字符，3–40 位")
	}
	if t.Title == "" {
		add("title", "不能为空")
	}
	if t.Repo == "" {
		add("repo", "不能为空")
	}
	if t.Agent != "claude" && t.Agent != "codex" {
		add("agent", "只能是 claude 或 codex")
	}
	if len(t.Acceptance) == 0 {
		add("acceptance", "至少一条验收点")
	}
	for i, a := range t.Acceptance {
		if a == "" {
			add(fmt.Sprintf("acceptance[%d]", i), "不能为空")
		}
	}
	if len(t.Verify) == 0 {
		add("verify", "至少要有复核命令")
	}
	if t.MaxSessions < 1 || t.MaxSessions > 30 {
		add("maxSessions", "必须在 1 到 30 之间")
	}
	if t.MaxCostUSD <= 0 {
		add("maxCostUsd", "必须大于 0")
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "\n"))
	}
	return nil
}

func LoadTask(path string) (CodingTask, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return CodingTask{}, err
	}
	t, err := ParseTask(data)
	if err != nil {
		return CodingTask{}, fmt.Errorf("任务文件 %s 不合法：\n%w", path, err)
	}
	return t, nil
}

func BranchName(t CodingTask) string {
	return "agent/" + t.ID
}
