// 批量分诊：go run ./cmd/triage tickets.json
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"agentlab/model/openai"
	"agentlab/triage"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("用法：go run ./cmd/triage <tickets.json>")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		return err
	}
	var tickets []triage.Ticket
	if err := json.Unmarshal(raw, &tickets); err != nil {
		return fmt.Errorf("%s 不是合法的工单列表：%w", os.Args[1], err)
	}
	m, err := openai.FromEnv()
	if err != nil {
		return err
	}
	results, err := triage.Batch(context.Background(), m, tickets, triage.BatchOptions{Concurrency: 4})
	if err != nil {
		return err
	}
	for _, r := range results {
		if !r.OK {
			fmt.Printf("✗ %s %s\n  %s\n", r.Ticket.ID, r.Ticket.Subject, r.Err)
			continue
		}
		a := r.Analysis
		fmt.Printf("● %s [%s/%s] → %s · %s  (%s, %d 次)\n", r.Ticket.ID, a.Category, a.Urgency, r.Route.Queue, r.Route.Action, r.Prompt, r.Attempts)
		fmt.Printf("  %s\n", a.Summary)
		for _, q := range a.MissingInfo {
			fmt.Printf("  ？%s\n", q)
		}
		if a.ReplyDraft != nil && *a.ReplyDraft != "" {
			fmt.Printf("  ✎ %s\n", *a.ReplyDraft)
		}
	}
	return nil
}
