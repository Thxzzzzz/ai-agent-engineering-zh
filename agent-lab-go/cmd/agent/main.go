// 命令行 agent：go run ./cmd/agent "你的问题"
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"agentlab/agent"
	"agentlab/model/openai"
	"agentlab/tools"
)

const system = `你是一个办公助理。可以查时间、做计算、读用户的本地笔记。
- 需要事实时先用工具查，不要编造；算术一律用 calculator。
- 工具报错时读错误信息，修正参数再试；同一个错误最多重试一次，仍失败就如实告诉用户。
- 回答用简体中文，简洁直接。`

func main() {
	goal := strings.TrimSpace(strings.Join(os.Args[1:], " "))
	if goal == "" {
		fmt.Fprintln(os.Stderr, `用法：go run ./cmd/agent "你的问题"`)
		os.Exit(1)
	}
	// Ctrl+C 取消 ctx：循环不再请求模型，正在执行的工具也会收到取消
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	m, err := openai.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	result, err := agent.Run(ctx, goal, agent.Options{
		Model:   m,
		Tools:   []tools.Tool{tools.GetTime, tools.Calculator, tools.ReadNote("notes")},
		System:  system,
		OnEvent: printEvent,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
	fmt.Printf("\n%s\n", result.Text)
	u := result.Usage
	fmt.Printf("\x1b[2m（%d 轮；输入 %d tokens，其中缓存命中 %d；输出 %d）\x1b[0m\n", result.Steps, u.InputTokens, u.CachedInputTokens, u.OutputTokens)
}

func printEvent(e agent.Event) {
	if e.Kind == agent.EventModel {
		if e.Content != "" {
			fmt.Printf("\x1b[2m[第 %d 轮] %s\x1b[0m\n", e.Step, e.Content)
		}
		for _, c := range e.ToolCalls {
			fmt.Printf("\x1b[36m→ %s(%s)\x1b[0m\n", c.Name, c.Args)
		}
		return
	}
	color := "\x1b[32m"
	if e.IsError {
		color = "\x1b[31m"
	}
	content := []rune(e.Content)
	if len(content) > 200 {
		content = content[:200]
	}
	fmt.Printf("%s← %s\x1b[0m\n", color, string(content))
}
