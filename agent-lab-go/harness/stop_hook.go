package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// Claude Code 的 Stop hook：agent 想停下时运行（由 cmd/harness 的 stop-hook 子命令调用）。
// 有未提交改动 → 退出码 2，stderr 的内容会交回给 agent，它会继续干活；只提醒一次。
// 注意：退出码 1 不会阻止停止，只有 2 才会。
type HookInput struct {
	StopHookActive bool   `json:"stop_hook_active"`
	Cwd            string `json:"cwd"`
}

func Decide(input HookInput, dirtyFiles []string) (code int, message string) {
	// 已经因为 Stop hook 继续过一次了：放行，避免无限循环
	if input.StopHookActive || len(dirtyFiles) == 0 {
		return 0, ""
	}
	lines := []string{fmt.Sprintf("停下之前还有 %d 个文件的改动没有提交：", len(dirtyFiles))}
	lines = append(lines, dirtyFiles[:min(len(dirtyFiles), 20)]...)
	lines = append(lines, "请确认这些改动是否属于本次功能：属于就运行测试后提交，并更新 .harness/progress.md；不属于就还原。")
	return 2, strings.Join(lines, "\n")
}

// RunStopHook 是 hook 进程的全部 IO：从 stdin 读 hook 输入，看 git 状态，把提醒写到 stderr，返回退出码。
func RunStopHook(ctx context.Context, stdin io.Reader, stderr io.Writer) int {
	var input HookInput
	if err := json.NewDecoder(stdin).Decode(&input); err != nil {
		fmt.Fprintln(stderr, "Stop hook 读不到输入：", err)
		return 1 // 非 2 的错误码不阻止停止，hook 自己出错时不把 agent 卡住
	}
	cwd := input.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	r, err := Sh(ctx, []string{"git", "status", "--porcelain"}, cwd, 0)
	if err != nil {
		fmt.Fprintln(stderr, "Stop hook 无法运行 git：", err)
		return 1
	}
	var dirty []string
	for _, l := range strings.Split(r.Stdout, "\n") {
		if strings.TrimSpace(l) != "" && !strings.Contains(l, ".harness/") {
			dirty = append(dirty, l)
		}
	}
	code, message := Decide(input, dirty)
	if message != "" {
		fmt.Fprintln(stderr, message)
	}
	return code
}
