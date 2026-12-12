// 用法：go run ./cmd/harness tasks/export-filter.json
// 子命令 stop-hook 是给 Claude Code 调用的 Stop hook，驾驭器会把它写进 worktree 的 .claude/settings.local.json。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"agentlab/harness"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if len(os.Args) == 2 && os.Args[1] == "stop-hook" {
		os.Exit(harness.RunStopHook(ctx, os.Stdin, os.Stderr))
	}
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if len(os.Args) != 2 {
		return errors.New("用法：go run ./cmd/harness <任务文件.json>")
	}
	task, err := harness.LoadTask(os.Args[1])
	if err != nil {
		return err
	}
	wtPath, err := harness.WorktreePath(task)
	if err != nil {
		return err
	}

	// ---- 1. 人确认后才启动 ----
	fmt.Printf("任务：%s\n仓库：%s（基于 %s，新分支 %s）\n", task.Title, task.Repo, task.Base, harness.BranchName(task))
	fmt.Printf("工作目录：%s\n执行方：%s，最多 %d 轮，预算 $%g\n验收点：\n", wtPath, task.Agent, task.MaxSessions, task.MaxCostUSD)
	for i, a := range task.Acceptance {
		fmt.Printf("  F%d. %s\n", i+1, a)
	}
	if !harness.ConfirmByTyping("确认启动？", task.ID) {
		return nil
	}

	// ---- 2. 隔离的工作目录与驾驭文件 ----
	wt, err := harness.CreateWorktree(ctx, task)
	if err != nil {
		return err
	}
	dir := filepath.Join(wt, ".harness")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	featuresFile := filepath.Join(dir, "features.json")
	if _, err := os.Stat(featuresFile); errors.Is(err, fs.ErrNotExist) {
		if err := writeJSON(featuresFile, harness.InitFeatures(task.Acceptance)); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "progress.md"), []byte(harness.InitialProgress(task)), 0o644); err != nil {
			return err
		}
	}
	if task.Agent == string(harness.AgentClaude) {
		if err := writeHookSettings(wt); err != nil {
			return err
		}
	}
	events := filepath.Join(dir, "events.jsonl")
	record := func(typ string, data map[string]any) {
		data["ts"], data["type"] = time.Now().UTC().Format(time.RFC3339Nano), typ
		if err := appendJSONLine(events, data); err != nil {
			fmt.Fprintln(os.Stderr, "  ! 事件记录写入失败：", err)
		}
	}

	// ---- 3. 逐轮推进：每轮一个全新上下文，只做一个功能 ----
	spent := 0.0
	stalled := 0
	for session := 1; session <= task.MaxSessions; session++ {
		before, err := readFeatures(featuresFile)
		if err != nil {
			return err
		}
		if harness.AllPass(before) {
			break
		}
		prev, err := harness.TakeSnapshot(ctx, wt, task.Base)
		if err != nil {
			return err
		}
		fmt.Printf("\n== 第 %d 轮 ==\n", session)
		outcome, err := harness.RunSession(ctx, harness.AgentKind(task.Agent), wt, harness.SessionPrompt(task, session), func(e harness.AgentEvent) {
			if e.Kind == harness.EventTool {
				fmt.Printf("  · %s\n", e.Tool)
			}
			record("agent", map[string]any{"session": session, "kind": e.Kind, "tool": e.Tool, "text": truncate(e.Text, 500)})
		}, 0)
		if err != nil {
			return err
		}
		spent += outcome.CostUSD

		// 功能清单只许改 passes：越权的改动恢复，合法的保留
		after, _ := os.ReadFile(featuresFile) // 读不到（被删了）也按越权处理
		if violations := harness.CheckIntegrity(before, after); len(violations) > 0 {
			if err := writeJSON(featuresFile, harness.Repair(before, after)); err != nil {
				return err
			}
			record("violation", map[string]any{"session": session, "violations": violations})
			fmt.Fprintf(os.Stderr, "  ! 功能清单被越权修改，已恢复：%s\n", strings.Join(violations, "；"))
		}
		snap, err := harness.TakeSnapshot(ctx, wt, task.Base)
		if err != nil {
			return err
		}
		features, err := readFeatures(featuresFile)
		if err != nil {
			return err
		}
		record("session", map[string]any{"session": session, "exitCode": outcome.ExitCode, "costUsd": outcome.CostUSD, "sessionId": outcome.SessionID, "snapshot": snap})
		fmt.Printf("  %s · 功能 %d/%d · 累计 $%.2f\n", harness.Describe(snap), countPassed(features), len(features), spent)

		// 刹车：超预算、连续两轮没有任何新提交
		if spent >= task.MaxCostUSD {
			fmt.Fprintln(os.Stderr, "已达预算上限，停止。")
			break
		}
		if len(snap.Commits) > len(prev.Commits) {
			stalled = 0
		} else {
			stalled++
		}
		if stalled >= 2 {
			fmt.Fprintln(os.Stderr, `连续两轮没有新提交，停下等人看 .harness/progress.md 的"待人决定"。`)
			break
		}
	}

	// ---- 4. 独立复核：不采信 agent 的自述 ----
	features, err := readFeatures(featuresFile)
	if err != nil {
		return err
	}
	verify, err := harness.Sh(ctx, task.Verify, wt, 15*time.Minute)
	if err != nil {
		return err
	}
	snap, err := harness.TakeSnapshot(ctx, wt, task.Base)
	if err != nil {
		return err
	}
	fmt.Println("\n== 复核 ==")
	for _, f := range features {
		mark := "✗"
		if f.Passes {
			mark = "✓"
		}
		fmt.Printf("  %s %s %s\n", mark, f.ID, f.Description)
	}
	verdict := "通过"
	if verify.Code != 0 {
		verdict = fmt.Sprintf("失败（%d）", verify.Code)
	}
	fmt.Printf("  复核命令 %s：%s\n  %s\n", strings.Join(task.Verify, " "), verdict, harness.Describe(snap))
	done := harness.AllPass(features) && verify.Code == 0 && len(snap.Dirty) == 0 && snap.CI != harness.CiFailure
	record("verify", map[string]any{"done": done, "verifyCode": verify.Code, "snapshot": snap, "spent": spent})
	if !done {
		fmt.Println("\n结论：还不能交付，见上面未通过的项。")
		return nil
	}
	fmt.Println("\n结论：可以交给人评审 PR。")

	// ---- 5. 收尾清理（需确认，且有未保存的工作时拒绝） ----
	if !harness.ConfirmByTyping("删除工作目录？分支与 PR 保留。", "remove") {
		return nil
	}
	check, err := harness.CheckRemovable(ctx, wt)
	if err != nil {
		return err
	}
	if !check.OK {
		fmt.Fprintf(os.Stderr, "不删除：\n%s\n", strings.Join(check.Reasons, "\n"))
		return nil
	}
	archive, err := harness.RemoveWorktree(ctx, task)
	if err != nil {
		return err
	}
	fmt.Printf("已删除工作目录；功能清单、进度与事件记录归档在 %s\n", archive)
	return nil
}

// writeHookSettings 注册 Stop hook，命令就是驾驭器自己的 stop-hook 子命令。
// 用 go run 时可执行文件在临时目录，驾驭器运行期间一直在；每次启动都会重写这份设置。
func writeHookSettings(wt string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(wt, ".claude"), 0o755); err != nil {
		return err
	}
	hook := map[string]any{"type": "command", "command": shellQuote(exe) + " stop-hook"}
	settings := map[string]any{"hooks": map[string]any{"Stop": []any{map[string]any{"hooks": []any{hook}}}}}
	return writeJSON(filepath.Join(wt, ".claude", "settings.local.json"), settings)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func readFeatures(path string) ([]harness.Feature, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var fs []harness.Feature
	if err := json.Unmarshal(raw, &fs); err != nil {
		return nil, fmt.Errorf("%s 不是合法的功能清单：%w", path, err)
	}
	return fs, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func appendJSONLine(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

func countPassed(fs []harness.Feature) int {
	n := 0
	for _, f := range fs {
		if f.Passes {
			n++
		}
	}
	return n
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
