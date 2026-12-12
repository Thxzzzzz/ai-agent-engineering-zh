package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// 以 headless 方式启动编码 agent，并把它的事件流变成驾驭器能用的信息。
// 命令行参数与事件字段以各自的官方文档为准；解析器对不认识的事件只记录、不报错。
type AgentKind string

const (
	AgentClaude AgentKind = "claude"
	AgentCodex  AgentKind = "codex"
)

// BuildCommand 返回参数列表而不是一整条 shell 命令：提示词作为单个参数传入，不经 shell 拆分。
func BuildCommand(kind AgentKind, prompt string) []string {
	if kind == AgentClaude {
		return []string{
			"claude", "-p", prompt,
			"--output-format", "stream-json", "--verbose", // 逐行 JSON 事件；print 模式下流式输出需要 --verbose
			"--permission-mode", "acceptEdits", // 允许改文件；其余命令按下面的白名单放行
			// 白名单按练习仓库的构建与测试命令调整；这里假设它是 Go 仓库
			"--allowedTools", "Bash(go test:*)", "Bash(go vet:*)", "Bash(go build:*)", "Bash(git status:*)", "Bash(git diff:*)",
			"Bash(git add:*)", "Bash(git commit:*)", "Bash(git push:*)", "Bash(gh pr create:*)", "Bash(gh pr view:*)",
		}
	}
	// Codex：默认只读沙箱，workspace-write 允许写工作区；--json 输出 JSONL 事件
	return []string{"codex", "exec", "--json", "--sandbox", "workspace-write", prompt}
}

type EventKind string

const (
	EventInit   EventKind = "init"
	EventText   EventKind = "text"
	EventTool   EventKind = "tool"
	EventResult EventKind = "result"
	EventOther  EventKind = "other"
)

// AgentEvent 是事件流里的一行。Raw 是原始行，原样留档。
type AgentEvent struct {
	Kind      EventKind
	SessionID string
	Text      string
	Tool      string
	CostUSD   float64 // 只有 result 事件有
	IsError   bool
	Raw       string
}

type rawEvent struct {
	Type      string  `json:"type"`
	Subtype   *string `json:"subtype"`
	SessionID string  `json:"session_id"`
	Message   struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		} `json:"content"`
	} `json:"message"`
	Result       string  `json:"result"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	IsError      bool    `json:"is_error"`
}

// ParseEventLine 解析一行事件；空行返回 ok=false。
func ParseEventLine(line string) (AgentEvent, bool) {
	if strings.TrimSpace(line) == "" {
		return AgentEvent{}, false
	}
	var e rawEvent
	err := json.Unmarshal([]byte(line), &e)
	var typeErr *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &typeErr) {
		return AgentEvent{Kind: EventOther, Text: line, Raw: line}, true // 非 JSON 行（例如警告）原样记下
	}
	// 类型对不上的字段（例如某个版本把 result 改成了对象）被跳过、保持零值，其余字段照常可用
	ev := AgentEvent{Kind: EventOther, SessionID: e.SessionID, Raw: line}
	switch {
	case e.Type == "system" && e.Subtype != nil && *e.Subtype == "init":
		ev.Kind = EventInit
	case e.Type == "assistant":
		var text strings.Builder
		for _, b := range e.Message.Content {
			if b.Type == "tool_use" {
				ev.Kind, ev.Tool = EventTool, b.Name
				return ev, true
			}
			if b.Type == "text" {
				text.WriteString(b.Text)
			}
		}
		ev.Kind, ev.Text = EventText, text.String()
	case e.Type == "result":
		ev.Kind, ev.Text, ev.CostUSD = EventResult, e.Result, e.TotalCostUSD
		ev.IsError = e.IsError || (e.Subtype != nil && *e.Subtype != "success")
	}
	return ev, true
}

type SessionOutcome struct {
	ExitCode  int
	SessionID string
	CostUSD   float64
	FinalText string
	Tools     int
}

// RunSession 启动一轮 agent，逐行解析它的事件流并回调 onEvent。超时会杀掉进程，ExitCode 为 -1。
func RunSession(ctx context.Context, kind AgentKind, cwd, prompt string, onEvent func(AgentEvent), timeout time.Duration) (SessionOutcome, error) {
	if timeout == 0 {
		timeout = 45 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	argv := BuildCommand(kind, prompt)
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return SessionOutcome{}, err
	}
	if err := cmd.Start(); err != nil {
		return SessionOutcome{}, fmt.Errorf("无法启动 %s：%w", argv[0], err)
	}
	out := SessionOutcome{ExitCode: -1}
	// 一行事件可能很长（工具结果整段带回来），用 ReadString 而不是有行长上限的 Scanner
	r := bufio.NewReader(stdout)
	for {
		line, readErr := r.ReadString('\n')
		if e, ok := ParseEventLine(line); ok {
			if e.SessionID != "" {
				out.SessionID = e.SessionID
			}
			switch e.Kind {
			case EventTool:
				out.Tools++
			case EventResult:
				out.CostUSD, out.FinalText = e.CostUSD, e.Text
			}
			onEvent(e)
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				fmt.Fprintln(os.Stderr, "读取事件流出错：", readErr)
			}
			break
		}
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case err == nil:
		out.ExitCode = 0
	case errors.As(err, &exit):
		out.ExitCode = exit.ExitCode()
	default:
		return out, err
	}
	return out, nil
}
