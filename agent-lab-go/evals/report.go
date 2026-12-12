package evals

import (
	"fmt"
	"strings"
)

type Diff struct {
	Regressions []string
	Fixes       []string
}

// DiffBaseline 与基线逐任务比较：以前每次都过、现在有失败 = 回归；以前有失败、现在每次都过 = 修复。
func DiffBaseline(current, baseline []TrialResult) Diff {
	before := map[string]float64{}
	for _, s := range TaskStats(baseline) {
		before[s.TaskID] = s.Rate
	}
	d := Diff{Regressions: []string{}, Fixes: []string{}}
	for _, s := range TaskStats(current) {
		b, ok := before[s.TaskID]
		if !ok {
			continue
		}
		if b == 1 && s.Rate < 1 {
			d.Regressions = append(d.Regressions, s.TaskID)
		}
		if b < 1 && s.Rate == 1 {
			d.Fixes = append(d.Fixes, s.TaskID)
		}
	}
	return d
}

func pct(x float64) string { return fmt.Sprintf("%.1f%%", x*100) }

// RenderReport 生成 Markdown 报告；baseline 为 nil 时不做基线对比。
func RenderReport(results []TrialResult, k int, baseline []TrialResult) string {
	s := Summarize(results, k)
	lines := []string{
		"# 评测报告",
		"",
		fmt.Sprintf("| 任务数 | pass@1 | pass@%d | pass^%d | 判官无法判断的试验 |", k, k),
		"|---|---|---|---|---|",
		fmt.Sprintf("| %d | %s | %s | %s | %d |", s.Tasks, pct(s.PassAt1), pct(s.PassAtK), pct(s.PassHatK), s.UnknownTrials),
		"",
		"## 失败模式",
		"",
	}
	for _, c := range FailureCounts(results) {
		lines = append(lines, fmt.Sprintf("- %s：%d 次", c.Mode, c.Count))
	}
	if baseline != nil {
		b := Summarize(baseline, k)
		d := DiffBaseline(results, baseline)
		lines = append(lines,
			"",
			"## 与基线对比",
			"",
			fmt.Sprintf("pass@1 %s → %s，pass^%d %s → %s", pct(b.PassAt1), pct(s.PassAt1), k, pct(b.PassHatK), pct(s.PassHatK)),
			"",
			"回归（以前全过、现在有失败）："+joinOr(d.Regressions, "无"),
			"修复（以前有失败、现在全过）："+joinOr(d.Fixes, "无"),
		)
	}
	var failed []TrialResult
	for _, r := range results {
		if r.Verdict != Pass {
			failed = append(failed, r)
		}
	}
	if len(failed) > 0 {
		lines = append(lines, "", "## 失败明细（先读这些 transcript，再改提示词）", "")
		for _, r := range failed[:min(len(failed), 30)] {
			details := make([]string, len(r.Failures))
			for i, f := range r.Failures {
				details[i] = f.Detail
			}
			lines = append(lines, fmt.Sprintf("- %s#%d [%s] %s", r.TaskID, r.Trial, r.Verdict, strings.Join(details, "；")))
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
