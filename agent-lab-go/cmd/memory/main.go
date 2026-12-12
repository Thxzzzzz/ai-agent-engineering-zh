// 长期记忆的命令行：
//
//	go run ./cmd/memory ingest chat.json        从一段对话里抽取并更新记忆
//	go run ./cmd/memory recall "月报导出谁负责"   检索并显示打分明细
//	go run ./cmd/memory profile 同事甲          综合一份人物档案
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"agentlab/memory"
	"agentlab/model/openai"
	"agentlab/store"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) < 2 {
		fmt.Println("用法：ingest <chat.json> | recall <查询> | profile <对象>")
		return nil
	}
	command, arg := args[0], args[1]
	dbPath := os.Getenv("AGENT_LAB_DB")
	if dbPath == "" {
		dbPath = "agent-lab.db"
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	switch command {
	case "ingest":
		raw, err := os.ReadFile(arg)
		if err != nil {
			return err
		}
		var messages []memory.ChatMessage
		if err := json.Unmarshal(raw, &messages); err != nil {
			return fmt.Errorf("%s 不是消息数组：%w", arg, err)
		}
		m, err := openai.FromEnv()
		if err != nil {
			return err
		}
		log, err := memory.Ingest(ctx, db, m, messages, time.Now())
		for _, l := range log {
			fmt.Printf("%-10s %s  (%s)\n", l.Op, l.Fact, l.Detail)
		}
		return err
	case "recall":
		scored, err := memory.Retrieve(ctx, db, arg, memory.RetrieveOptions{})
		if err != nil {
			return err
		}
		for _, s := range scored {
			p := s.Parts
			fmt.Printf("%.2f  [近 %.2f 重 %.2f 相 %.2f]  %s：%s\n", s.Score, p.Recency, p.Importance, p.Relevance, s.Subject, s.Content)
		}
		return nil
	case "profile":
		m, err := openai.FromEnv()
		if err != nil {
			return err
		}
		p, err := memory.SynthesizeProfile(ctx, db, m, arg, time.Now())
		if err != nil {
			return err
		}
		out, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}
	fmt.Println("用法：ingest <chat.json> | recall <查询> | profile <对象>")
	return nil
}
