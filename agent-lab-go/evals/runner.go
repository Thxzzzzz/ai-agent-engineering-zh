package evals

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

type RunOptions struct {
	K           int                   // 每个任务跑几次
	Concurrency int                   // 同时在跑的试验上限（受限于模型的速率限制）
	Targets     map[TargetName]Target // 按任务的 target 字段选被评测对象
	Judge       JudgeFn               // nil = 只跑代码 grader（快、免费）
	OnProgress  func(done, total int) // 串行调用，不用自己加锁
}

func runTrial(ctx context.Context, task EvalTask, trial int, opts RunOptions) TrialResult {
	started := time.Now()
	result := TrialResult{TaskID: task.ID, Trial: trial, Failures: []Failure{}}
	finish := func(err error) TrialResult {
		result.Ms = float64(time.Since(started).Microseconds()) / 1000
		if err != nil {
			msg := err.Error()
			result.Verdict, result.Error, result.Output = Fail, &msg, nil
			result.Failures = []Failure{{Mode: "error", Detail: msg}}
		}
		return result
	}
	target, ok := opts.Targets[task.Target]
	if !ok {
		return finish(fmt.Errorf("没有名为 %s 的评测对象", task.Target))
	}
	// 每次试验都调用 target 重新建环境，试验之间不共享任何状态。
	run, err := target(ctx, task.Input)
	if err != nil {
		return finish(err)
	}
	if result.Output, err = plain(run.Output); err != nil {
		return finish(err)
	}
	result.Failures = GradeAssertions(result.Output, task.Expect)
	unknown := false
	// 代码 grader 已经判失败时不再花钱问判官
	if len(result.Failures) == 0 && opts.Judge != nil {
		for _, mode := range task.Judge {
			j, err := opts.Judge(ctx, mode, task, run)
			if err != nil {
				return finish(err)
			}
			if j.Verdict == Fail {
				result.Failures = append(result.Failures, Failure{Mode: mode, Detail: j.Reason})
			}
			unknown = unknown || j.Verdict == Unknown
		}
	}
	switch {
	case len(result.Failures) > 0:
		result.Verdict = Fail
	case unknown:
		result.Verdict = Unknown
	default:
		result.Verdict = Pass
	}
	return finish(nil)
}

// RunEval 对每个任务跑 K 次试验，结果顺序与"任务 × 试验"的顺序一致。
// 单次试验出错记为失败，不中断其他试验；只有 ctx 被取消（用户叫停）时返回 error。
func RunEval(ctx context.Context, tasks []EvalTask, opts RunOptions) ([]TrialResult, error) {
	type job struct {
		task  EvalTask
		trial int
	}
	var jobs []job
	for _, t := range tasks {
		for i := range opts.K {
			jobs = append(jobs, job{t, i})
		}
	}
	out := make([]TrialResult, len(jobs))
	var mu sync.Mutex
	done := 0
	var g errgroup.Group
	g.SetLimit(max(opts.Concurrency, 1)) // 并发闸门：最多这么多个试验同时执行
	for i, j := range jobs {
		g.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			out[i] = runTrial(ctx, j.task, j.trial, opts)
			mu.Lock()
			defer mu.Unlock()
			done++
			if opts.OnProgress != nil {
				opts.OnProgress(done, len(jobs))
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err // 取消时进行中的试验会被记成失败，这批结果不能用
	}
	return out, nil
}

// LoadTasks 读取 JSONL 任务集：一行一个任务，任务 id 不许重复，也不许有拼错的字段名。
func LoadTasks(path string) ([]EvalTask, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tasks []EvalTask
	ids := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, len(data)+1)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		var t EvalTask
		if err := dec.Decode(&t); err != nil {
			return nil, fmt.Errorf("%s 第 %d 行不是合法的任务：%w", path, n, err)
		}
		if ids[t.ID] {
			return nil, fmt.Errorf("任务 id 重复：%s", t.ID)
		}
		ids[t.ID] = true
		tasks = append(tasks, t)
	}
	return tasks, sc.Err()
}
