package evals

import (
	"fmt"
	"slices"
)

// comb 是组合数 C(n, k)，用连乘避免阶乘溢出。
func comb(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	r := 1.0
	for i := 1; i <= k; i++ {
		r = r * float64(n-k+i) / float64(i)
	}
	return r
}

// PassAtK 是 n 次试验里 c 次通过时，"k 次里至少一次通过"的无偏估计。k > n 是调用方的错误，直接 panic。
func PassAtK(n, c, k int) float64 {
	if k > n {
		panic(fmt.Sprintf("k=%d 不能大于试验次数 n=%d", k, n))
	}
	return 1 - comb(n-c, k)/comb(n, k)
}

// PassHatK 是"k 次全部通过"的估计：面向用户的 agent 更该看这个，用户每次都要它成功。
func PassHatK(n, c, k int) float64 {
	if k > n {
		panic(fmt.Sprintf("k=%d 不能大于试验次数 n=%d", k, n))
	}
	return comb(c, k) / comb(n, k)
}

type TaskStat struct {
	TaskID  string
	N       int
	Passed  int
	Unknown int
	Rate    float64
}

// TaskStats 按任务汇总，顺序是任务第一次出现的顺序。
func TaskStats(results []TrialResult) []TaskStat {
	var stats []TaskStat
	index := map[string]int{}
	for _, r := range results {
		i, ok := index[r.TaskID]
		if !ok {
			i = len(stats)
			index[r.TaskID] = i
			stats = append(stats, TaskStat{TaskID: r.TaskID})
		}
		s := &stats[i]
		s.N++
		switch r.Verdict {
		case Pass:
			s.Passed++
		case Unknown:
			s.Unknown++
		}
	}
	for i := range stats {
		stats[i].Rate = float64(stats[i].Passed) / float64(stats[i].N)
	}
	return stats
}

type Summary struct {
	Tasks         int
	PassAt1       float64
	PassAtK       float64
	PassHatK      float64
	UnknownTrials int
}

func Summarize(results []TrialResult, k int) Summary {
	stats := TaskStats(results)
	mean := func(f func(s TaskStat) float64) float64 {
		if len(stats) == 0 {
			return 0
		}
		sum := 0.0
		for _, s := range stats {
			sum += f(s)
		}
		return sum / float64(len(stats))
	}
	unknown := 0
	for _, s := range stats {
		unknown += s.Unknown
	}
	return Summary{
		Tasks:         len(stats),
		PassAt1:       mean(func(s TaskStat) float64 { return s.Rate }),
		PassAtK:       mean(func(s TaskStat) float64 { return PassAtK(s.N, s.Passed, min(k, s.N)) }),
		PassHatK:      mean(func(s TaskStat) float64 { return PassHatK(s.N, s.Passed, min(k, s.N)) }),
		UnknownTrials: unknown,
	}
}

type ModeCount struct {
	Mode  string
	Count int
}

// FailureCounts 按失败模式计数，次数多的在前；次数相同时保持首次出现的顺序。
func FailureCounts(results []TrialResult) []ModeCount {
	var counts []ModeCount
	index := map[string]int{}
	for _, r := range results {
		for _, f := range r.Failures {
			i, ok := index[f.Mode]
			if !ok {
				i = len(counts)
				index[f.Mode] = i
				counts = append(counts, ModeCount{Mode: f.Mode})
			}
			counts[i].Count++
		}
	}
	slices.SortStableFunc(counts, func(a, b ModeCount) int { return b.Count - a.Count })
	return counts
}
