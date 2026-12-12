package triage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sync/errgroup"

	"agentlab/model"
	"agentlab/prompts"
	"agentlab/structured"
)

// Route.Queue 取 engineering / it / product / inbox；Route.Action 取 escalate / clarify / reply / archive。
type Route struct {
	Queue  string
	Action string
}

// Triaged 是一张工单的分诊结果。OK 为 false 时只有 Ticket、Err、Prompt 有意义。
type Triaged struct {
	OK       bool
	Ticket   Ticket
	Analysis TicketAnalysis
	Route    Route
	Prompt   string // 产生这条结果的提示词版本，如 triage@3
	Usage    model.Usage
	Attempts int
	Err      string
}

// RouteOf 是确定性代码：模型只负责分类，"分到哪、下一步做什么"由规则决定，可测、可审计。顺序就是优先级。
func RouteOf(a TicketAnalysis) Route {
	queue := map[Category]string{CategoryBug: "engineering", CategoryAccess: "it", CategoryRequest: "product"}[a.Category]
	if queue == "" {
		queue = "inbox"
	}
	switch {
	case a.Urgency == UrgencyCritical:
		return Route{queue, "escalate"}
	case len(a.MissingInfo) > 0:
		return Route{queue, "clarify"}
	case a.NeedsReply:
		return Route{queue, "reply"}
	}
	return Route{queue, "archive"}
}

// 工单内容用 <ticket> 标签包起来，和指令明确分开。
func formatTicket(t Ticket) string {
	return fmt.Sprintf("<ticket id=\"%s\" channel=\"%s\" from=\"%s\" received=\"%s\">\n主题：%s\n\n%s\n</ticket>", t.ID, t.Channel, t.From, t.ReceivedAt, t.Subject, t.Body)
}

func AnalyzeTicket(ctx context.Context, m model.Model, t Ticket, p prompts.Prompt, today string) (Triaged, error) {
	system, err := prompts.Render(p, map[string]string{"today": today})
	if err != nil {
		return Triaged{}, err
	}
	r, err := structured.Complete(ctx, m, structured.Request[TicketAnalysis]{
		Schema:          AnalysisSchema,
		System:          system,
		User:            formatTicket(t),
		ToolDescription: "提交这张工单的分诊结果。",
	})
	var failed *structured.Error
	if errors.As(err, &failed) {
		return Triaged{Ticket: t, Err: fmt.Sprintf("%s: %s", failed.Reason, failed.Msg), Prompt: p.Label()}, nil
	}
	if err != nil {
		return Triaged{}, err // 网络、鉴权这类错误交给上层统一处理
	}
	return Triaged{OK: true, Ticket: t, Analysis: r.Value, Route: RouteOf(r.Value), Prompt: p.Label(), Usage: r.Usage, Attempts: r.Attempts}, nil
}

type BatchOptions struct {
	Concurrency int    // 0 表示默认 4
	Today       string // 空表示今天（YYYY-MM-DD）
}

// Batch 并发分诊一批工单（限制并发数），结果顺序与输入一致；单张失败不拖垮整批。
func Batch(ctx context.Context, m model.Model, tickets []Ticket, opts BatchOptions) ([]Triaged, error) {
	p, err := prompts.Load("triage")
	if err != nil {
		return nil, err
	}
	today := opts.Today
	if today == "" {
		today = time.Now().Format(time.DateOnly)
	}
	limit := opts.Concurrency
	if limit <= 0 {
		limit = 4
	}
	results := make([]Triaged, len(tickets))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(limit)
	for i, t := range tickets {
		g.Go(func() error {
			r, err := AnalyzeTicket(ctx, m, t, p, today)
			results[i] = r
			return err
		})
	}
	return results, g.Wait()
}
