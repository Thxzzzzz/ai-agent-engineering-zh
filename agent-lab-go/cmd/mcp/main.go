// 用 MCP 日程工具跑一次 agent：
//
//	go run ./cmd/mcp --pin   审阅工具定义并写入 mcp-lock.json（提交进仓库）
//	go run ./cmd/mcp         用日程工具跑一次 agent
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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agentlab/agent"
	"agentlab/mcpclient"
	"agentlab/model/openai"
)

const lockPath = "mcp-lock.json"

// server 是 cmd/mcp-server 编出来的程序；用 go run 启动，第一次会先编译。
func server() *mcp.CommandTransport { return mcpclient.Command("go", "run", "./cmd/mcp-server") }

func main() {
	pin := flag.Bool("pin", false, "审阅 MCP 工具定义并写入 "+lockPath)
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	run := runAgent
	if *pin {
		run = pinTools
	}
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}

func runAgent(ctx context.Context) error {
	raw, err := os.ReadFile(lockPath)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("还没有 mcp-lock.json：先运行 go run ./cmd/mcp --pin，审阅工具描述后再来")
	}
	if err != nil {
		return err
	}
	var lock struct {
		Calendar map[string]string `json:"calendar"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return fmt.Errorf("%s 格式不对：%w", lockPath, err)
	}
	m, err := openai.FromEnv() // 先读模型配置：缺配置时不必启动 MCP 服务
	if err != nil {
		return err
	}
	calendar, err := mcpclient.Connect(ctx, mcpclient.ServerConfig{
		Name:       "calendar",
		AllowTools: []string{"list_events", "find_free_slots", "create_event_draft"},
		Pins:       lock.Calendar,
	}, server())
	if err != nil {
		return err
	}
	defer calendar.Close()

	result, err := agent.Run(ctx, "帮我在 12 月 1 日到 2 日之间找一个 45 分钟的时间，和 alice、carol 过一下月报，起草邀请。", agent.Options{
		Model:  m,
		Tools:  calendar.Tools,
		System: "你是日程助手。安排会议时先查空闲时段，再起草邀请；草稿需要用户确认，不要声称已经创建。今天是 2026-11-30（UTC）。",
	})
	if err != nil {
		return err
	}
	fmt.Println(result.Text)
	return nil
}

// pinTools 打印每个工具的描述与 schema 供人审阅，并登记它们的哈希。
func pinTools(ctx context.Context) error {
	client := mcp.NewClient(&mcp.Implementation{Name: "agent-lab-pin", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, server(), nil)
	if err != nil {
		return err
	}
	defer session.Close()
	pins := map[string]string{}
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		schema, _ := json.MarshalIndent(t.InputSchema, "", "  ")
		fmt.Printf("\n== %s\n%s\n%s\n", t.Name, t.Description, schema)
		if pins[t.Name], err = mcpclient.HashToolDefinition(t); err != nil {
			return err
		}
	}
	out, err := json.MarshalIndent(map[string]any{"calendar": pins}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(lockPath, append(out, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Println("\n已写入 mcp-lock.json。请确认上面的描述里没有可疑指令后再提交。")
	return nil
}
