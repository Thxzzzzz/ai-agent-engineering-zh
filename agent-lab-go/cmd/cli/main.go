// 提案与审批的命令行：go run ./cmd/cli <命令>
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"agentlab/model/openai"
	"agentlab/outbox"
	"agentlab/policy"
	"agentlab/proposals"
	"agentlab/store"
	"agentlab/triage"
)

const help = `用法：go run ./cmd/cli <命令>
  triage <tickets.json>          分诊工单，需要回复的生成提案（按策略决定是否自动批准）
  list [--status pending]        列出提案
  show <id>                      查看一条提案
  approve <id> [--edit 新正文]    批准（可改写后批准）
  reject <id> --reason 理由       拒绝
  send                           把发件箱里排队的消息发出去
  expire                         作废过期的待审批提案`

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		if errors.Is(err, proposals.ErrConflict) {
			fmt.Fprintln(os.Stderr, "✗", err)
		} else {
			fmt.Fprintln(os.Stderr, "错误：", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("cli", flag.ContinueOnError)
	status := fs.String("status", "", "只列出这个状态的提案")
	edit := fs.String("edit", "", "改写后的正文")
	reason := fs.String("reason", "", "拒绝理由")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	command, arg := at(positionals, 0), at(positionals, 1)

	dbPath := os.Getenv("AGENT_LAB_DB")
	if dbPath == "" {
		dbPath = "agent-lab.db"
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	recovered, err := proposals.RecoverInterrupted(ctx, db, time.Now())
	if err != nil {
		return err
	}
	if recovered > 0 {
		fmt.Printf("⚠ 有 %d 条提案在上次发送时中断，已退回待审批\n", recovered)
	}
	var sender outbox.Sender = outbox.JSONLSender{Path: "sent.jsonl"}
	if url := os.Getenv("SEND_WEBHOOK_URL"); url != "" {
		sender = outbox.WebhookSender{URL: url}
	}

	switch command {
	case "triage":
		if arg == "" {
			return errors.New("缺少 tickets.json")
		}
		return triageToProposals(ctx, db, arg)
	case "list":
		list, err := proposals.List(ctx, db, proposals.Status(*status))
		if err != nil {
			return err
		}
		for _, p := range list {
			body := p.Body
			if p.FinalBody != nil {
				body = *p.FinalBody
			}
			if r := []rune(body); len(r) > 40 {
				body = string(r[:40])
			}
			fmt.Printf("%s  %-9s %s  %s\n", p.ID, p.Status, p.Target, strings.ReplaceAll(body, "\n", " "))
		}
	case "show":
		p, err := proposals.Get(ctx, db, arg)
		if errors.Is(err, sql.ErrNoRows) {
			fmt.Println("没有这条提案")
			return nil
		}
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(p, "", "  ")
		fmt.Println(string(out))
	case "approve":
		if err := proposals.Approve(ctx, db, arg, proposals.ApproveOptions{EditedBody: *edit}, time.Now()); err != nil {
			return err
		}
		fmt.Printf("已批准 %s，执行 send 发出\n", arg)
	case "reject":
		if *reason == "" {
			return errors.New("拒绝时请写 --reason，它是改进提示词最好的材料")
		}
		if err := proposals.Reject(ctx, db, arg, *reason, time.Now()); err != nil {
			return err
		}
		fmt.Printf("已拒绝 %s\n", arg)
	case "send":
		report, err := outbox.Drain(ctx, db, sender, outbox.Options{})
		if err != nil {
			return err
		}
		fmt.Printf("已发出 %d 条，失败 %d 条\n", report.Sent, report.Failed)
	case "expire":
		n, err := proposals.ExpireStale(ctx, db, time.Now())
		if err != nil {
			return err
		}
		fmt.Printf("作废 %d 条\n", n)
	default:
		fmt.Println(help)
	}
	return nil
}

// triageToProposals 把 P2 的结果接进来：需要追问的生成追问提案，需要回复的生成回复提案，交给策略层决定是否自动批准。
func triageToProposals(ctx context.Context, db *sql.DB, file string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var tickets []triage.Ticket
	if err := json.Unmarshal(raw, &tickets); err != nil {
		return fmt.Errorf("%s 不是合法的工单列表：%w", file, err)
	}
	m, err := openai.FromEnv()
	if err != nil {
		return err
	}
	results, err := triage.Batch(ctx, m, tickets, triage.BatchOptions{})
	if err != nil {
		return err
	}
	for _, r := range results {
		if !r.OK {
			fmt.Printf("✗ %s 分析失败：%s\n", r.Ticket.ID, r.Err)
			continue
		}
		body := ""
		if r.Route.Action == "clarify" {
			body = strings.Join(r.Analysis.MissingInfo, "\n")
		} else if r.Analysis.ReplyDraft != nil {
			body = *r.Analysis.ReplyDraft
		}
		if body == "" || r.Route.Action == "archive" {
			continue
		}
		now := time.Now()
		d, err := policy.Decide(ctx, db, policy.Default(), policy.Candidate{
			Target: r.Ticket.From, Body: body, Confidence: r.Analysis.Confidence, SourceText: r.Ticket.Body,
		}, now)
		if err != nil {
			return err
		}
		if d.Action == policy.ActionDrop {
			continue
		}
		p, err := proposals.Create(ctx, db, proposals.Draft{
			Kind: "reply", Target: r.Ticket.From, Body: body, Confidence: r.Analysis.Confidence, SourceRef: r.Ticket.ID,
		}, now)
		if err != nil {
			return err
		}
		label := "• 待审批"
		if d.Action == policy.ActionAuto {
			if err := proposals.Approve(ctx, db, p.ID, proposals.ApproveOptions{Auto: true}, now); err != nil {
				return err
			}
			label = "⚡ 自动批准"
		}
		fmt.Printf("%s %s → %s（%s）\n", label, p.ID, p.Target, strings.Join(d.Reasons, "；"))
	}
	return nil
}

// Go 的 flag 遇到第一个位置参数就停止解析；这里让 "approve <id> --edit 新正文" 这种写法也能用。
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var positionals []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positionals, nil
		}
		positionals = append(positionals, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func at(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}
