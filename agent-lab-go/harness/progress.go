package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// 客观进度：不听 agent 自己说做到哪了，直接读 git 和 gh。
type CiState string

const (
	CiNone    CiState = "none"
	CiPending CiState = "pending"
	CiSuccess CiState = "success"
	CiFailure CiState = "failure"
)

type PR struct {
	URL   string `json:"url"`
	State string `json:"state"`
}

type Snapshot struct {
	Dirty    []string `json:"dirty"`
	Commits  []string `json:"commits"`
	Unpushed int      `json:"unpushed"` // 不在任何远端分支上的本地提交数
	PR       *PR      `json:"pr"`
	CI       CiState  `json:"ci"`
}

type Check struct {
	Typename   string `json:"__typename"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"` // 还没跑完时是 null，解码成空串
	State      string `json:"state"`
}

var badStates = []string{"FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE"}

// ClassifyChecks 汇总 CI 状态：失败优先于进行中，进行中优先于成功。
// gh 的 statusCheckRollup 里混着两种记录：CheckRun（status + conclusion）与 StatusContext（state）。
func ClassifyChecks(checks []Check) CiState {
	if len(checks) == 0 {
		return CiNone
	}
	pending := false
	for _, c := range checks {
		var r CiState
		if c.Typename == "StatusContext" || (c.State != "" && c.Status == "") {
			s := strings.ToUpper(c.State)
			switch {
			case slices.Contains(badStates, s):
				r = CiFailure
			case s == "SUCCESS":
				r = CiSuccess
			default:
				r = CiPending
			}
		} else if strings.ToUpper(c.Status) != "COMPLETED" {
			r = CiPending
		} else if slices.Contains(badStates, strings.ToUpper(c.Conclusion)) {
			r = CiFailure
		} else {
			r = CiSuccess // SUCCESS、NEUTRAL、SKIPPED 都不挡路
		}
		if r == CiFailure {
			return CiFailure
		}
		pending = pending || r == CiPending
	}
	if pending {
		return CiPending
	}
	return CiSuccess
}

func lines(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, "\n")
}

func TakeSnapshot(ctx context.Context, path, base string) (Snapshot, error) {
	run := func(cmd ...string) (ShResult, error) { return Sh(ctx, cmd, path, 0) }
	status, err := run("git", "status", "--porcelain")
	if err != nil {
		return Snapshot{}, err
	}
	log, err := run("git", "log", "--oneline", "origin/"+base+"..HEAD")
	if err != nil {
		return Snapshot{}, err
	}
	// 不和 @{u} 比：从 origin/main 建出的分支默认跟踪 origin/main，推送时没加 -u 会把已推送的提交也算进来
	ahead, err := run("git", "rev-list", "--count", "HEAD", "--not", "--remotes")
	if err != nil {
		return Snapshot{}, err
	}
	pr, err := run("gh", "pr", "view", "--json", "url,state,statusCheckRollup")
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Dirty: lines(status.Stdout), Commits: lines(log.Stdout), CI: CiNone}
	if ahead.Code == 0 {
		s.Unpushed, _ = strconv.Atoi(strings.TrimSpace(ahead.Stdout))
	}
	if pr.Code == 0 { // 没有 PR 时 gh 以非 0 退出
		var data struct {
			URL               string  `json:"url"`
			State             string  `json:"state"`
			StatusCheckRollup []Check `json:"statusCheckRollup"`
		}
		if err := json.Unmarshal([]byte(pr.Stdout), &data); err != nil {
			return Snapshot{}, fmt.Errorf("gh pr view 的输出解析失败：%w", err)
		}
		s.PR = &PR{URL: data.URL, State: data.State}
		s.CI = ClassifyChecks(data.StatusCheckRollup)
	}
	return s, nil
}

func Describe(s Snapshot) string {
	pr := "无 PR"
	if s.PR != nil {
		pr = fmt.Sprintf("PR %s %s", s.PR.State, s.PR.URL)
	}
	return strings.Join([]string{
		fmt.Sprintf("未提交 %d 个文件", len(s.Dirty)),
		fmt.Sprintf("新提交 %d 个", len(s.Commits)),
		fmt.Sprintf("待推送 %d", s.Unpushed),
		pr,
		"CI " + string(s.CI),
	}, " · ")
}
