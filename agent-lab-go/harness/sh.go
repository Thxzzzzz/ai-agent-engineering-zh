package harness

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// ShResult 是一次外部命令的退出码与输出。所有 git / gh / agent 调用都经 Sh，统一拿到这三样。
type ShResult struct {
	Code   int
	Stdout string
	Stderr string
}

// Sh 运行外部命令。退出码非 0 不算 error，由调用方看 Code；超时会杀掉进程，Code 为 -1。
// 只有命令根本没能运行（找不到可执行文件）或 ctx 被取消（用户叫停）时才返回 error。timeout 为 0 时用 2 分钟。
func Sh(ctx context.Context, cmd []string, cwd string, timeout time.Duration) (ShResult, error) {
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(runCtx, cmd[0], cmd[1:]...)
	c.Dir = cwd
	c.WaitDelay = 5 * time.Second // 子进程留下的孙进程占着管道时，不无限等下去
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	// 只去掉末尾空白：git status --porcelain 每行开头的空格有含义
	r := ShResult{Stdout: trimRight(stdout.String()), Stderr: trimRight(stderr.String())}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return r, ctx.Err()
	case errors.As(err, &exit):
		r.Code = exit.ExitCode()
		if runCtx.Err() != nil {
			r.Stderr += fmt.Sprintf("\n（超过 %s，已终止）", timeout)
		}
	case err != nil:
		return r, fmt.Errorf("无法运行 %s：%w", cmd[0], err)
	}
	return r, nil
}

// ShOK 要求命令成功，失败时把输出放进错误信息。
func ShOK(ctx context.Context, cmd []string, cwd string) (string, error) {
	r, err := Sh(ctx, cmd, cwd, 0)
	if err != nil {
		return "", err
	}
	if r.Code != 0 {
		out := r.Stderr
		if out == "" {
			out = r.Stdout
		}
		return "", fmt.Errorf("命令失败（%d）：%s\n%s", r.Code, strings.Join(cmd, " "), out)
	}
	return r.Stdout, nil
}

func trimRight(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) }

// 整个进程共用一个读取器：每次新建 bufio.Reader 会丢掉上一次多读进缓冲区的输入。
var stdin = bufio.NewReader(os.Stdin)

// ConfirmByTyping 是需要人确认的步骤：要求输入指定的词，避免手滑回车就放行。
func ConfirmByTyping(question, expected string) bool {
	fmt.Printf("%s\n确认请输入 %s：", question, expected)
	answer, err := stdin.ReadString('\n')
	if err != nil && answer == "" {
		return false
	}
	return strings.TrimSpace(answer) == expected
}
