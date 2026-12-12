// 用法：go run ./cmd/evals --suite regression --k 3 --concurrency 4 [--no-judge] [--min-pass 0.98] [--baseline evals/baseline.json] [--save-baseline]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"agentlab/evals"
	"agentlab/model/openai"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	suite := flag.String("suite", "regression", "跑哪个任务集：regression 或 capability")
	k := flag.Int("k", 3, "每个任务跑几次")
	concurrency := flag.Int("concurrency", 4, "同时在跑的试验上限")
	noJudge := flag.Bool("no-judge", false, "只跑代码 grader，不请判官")
	minPass := flag.Float64("min-pass", 0, "CI 闸门：pass@1 的下限，0 表示不设闸门")
	baselinePath := flag.String("baseline", "evals/baseline.json", "基线文件")
	saveBaseline := flag.Bool("save-baseline", false, "把这次结果存为新基线")
	flag.Parse()

	all, err := evals.LoadTasks("evals/tasks.jsonl")
	if err != nil {
		return err
	}
	var tasks []evals.EvalTask
	for _, t := range all {
		if string(t.Suite) == *suite {
			tasks = append(tasks, t)
		}
	}
	if len(tasks) == 0 {
		return fmt.Errorf("没有 suite=%s 的任务", *suite)
	}

	m, err := openai.FromEnv()
	if err != nil {
		return err
	}
	opts := evals.RunOptions{
		K:           *k,
		Concurrency: *concurrency,
		Targets:     map[evals.TargetName]evals.Target{evals.TargetTriage: evals.TriageTarget(m), evals.TargetAgent: evals.AgentTarget(m)},
		OnProgress:  func(done, total int) { fmt.Fprintf(os.Stderr, "\r%d/%d", done, total) },
	}
	if !*noJudge {
		opts.Judge = evals.NewJudge(m)
	}
	results, err := evals.RunEval(ctx, tasks, opts)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}

	var baseline []evals.TrialResult
	if raw, err := os.ReadFile(*baselinePath); err == nil {
		if err := json.Unmarshal(raw, &baseline); err != nil {
			return fmt.Errorf("基线 %s 不是合法的结果文件：%w", *baselinePath, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	report := evals.RenderReport(results, *k, baseline)
	stamp := strings.ReplaceAll(time.Now().UTC().Format("2006-01-02T15-04-05.000Z"), ".", "-")
	if err := os.MkdirAll("evals/results", 0o755); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join("evals/results", stamp+".json"), results); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join("evals/results", stamp+".md"), []byte(report), 0o644); err != nil {
		return err
	}
	fmt.Print(report)
	if *saveBaseline {
		if err := writeJSON(*baselinePath, results); err != nil {
			return err
		}
	}

	// CI 闸门：整体通过率达标，且没有一次都没过的任务。
	if *minPass > 0 {
		s := evals.Summarize(results, *k)
		var dead []string
		for _, t := range evals.TaskStats(results) {
			if t.Passed == 0 {
				dead = append(dead, t.TaskID)
			}
		}
		if s.PassAt1 < *minPass || len(dead) > 0 {
			deadList := strings.Join(dead, "、")
			if deadList == "" {
				deadList = "无"
			}
			return fmt.Errorf("未达标：pass@1=%.3f，要求 ≥ %g；全部失败的任务：%s", s.PassAt1, *minPass, deadList)
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
