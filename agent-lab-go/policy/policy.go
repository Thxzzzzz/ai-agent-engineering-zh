// Package policy 是策略层：决定一条新提案是等人批准（suggest），还是可以自动批准（auto）。
// 默认一切 suggest；auto 必须按对象显式开启，而且每条护栏都要通过。
package policy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agentlab/store"
)

type Mode string

const (
	Off     Mode = "off"
	Suggest Mode = "suggest"
	Auto    Mode = "auto"
)

// QuietHours 是本地时间的小时区间 [Start, End)，支持跨午夜，如 {22, 8}。
type QuietHours struct{ Start, End int }

type Policy struct {
	Modes          map[string]Mode // 按发送对象设置；没设置的用 DefaultMode
	DefaultMode    Mode
	MinConfidence  float64
	MaxAutoPerHour int
	DenyKeywords   []string
	QuietHours     *QuietHours // nil 表示不设静默时段
}

// Default 返回最保守的默认策略。每次返回新值，调用方改了也不会影响别人。
func Default() Policy {
	return Policy{
		Modes:          map[string]Mode{},
		DefaultMode:    Suggest,
		MinConfidence:  0.85,
		MaxAutoPerHour: 3,
		DenyKeywords:   []string{"合同", "报价", "付款", "薪资", "密码", "离职", "法务"},
		QuietHours:     &QuietHours{Start: 22, End: 8},
	}
}

type Action string

const (
	ActionDrop    Action = "drop"
	ActionPending Action = "pending"
	ActionAuto    Action = "auto"
)

// Decision 记下判断理由：退回人工审批时，人要知道是哪条护栏没过。
type Decision struct {
	Action  Action
	Reasons []string
}

// Candidate 是待判断的一条提案。SourceText 是它依据的原文，敏感词也要在原文里查。
type Candidate struct {
	Target     string
	Body       string
	Confidence float64
	SourceText string
}

func Decide(ctx context.Context, db store.DBTX, p Policy, c Candidate, now time.Time) (Decision, error) {
	mode, ok := p.Modes[c.Target]
	if !ok {
		mode = p.DefaultMode
	}
	switch mode {
	case Off:
		return Decision{ActionDrop, []string{"该对象已关闭"}}, nil
	case Suggest:
		return Decision{ActionPending, []string{"该对象需要人工审批"}}, nil
	}

	var reasons []string
	if c.Confidence < p.MinConfidence {
		reasons = append(reasons, fmt.Sprintf("置信度 %g 低于 %g", c.Confidence, p.MinConfidence))
	}
	for _, k := range p.DenyKeywords {
		if strings.Contains(c.Body, k) || strings.Contains(c.SourceText, k) {
			reasons = append(reasons, fmt.Sprintf("命中敏感词「%s」", k))
			break
		}
	}
	var n int
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM proposals WHERE target = ? AND auto_approved = 1 AND created_at > ?",
		c.Target, now.Add(-time.Hour).UnixMilli()).Scan(&n)
	if err != nil {
		return Decision{}, err
	}
	if n >= p.MaxAutoPerHour {
		reasons = append(reasons, fmt.Sprintf("近 1 小时已自动发送 %d 条", n))
	}
	if q := p.QuietHours; q != nil && q.contains(now.Hour()) {
		reasons = append(reasons, "静默时段")
	}
	if len(reasons) > 0 {
		return Decision{ActionPending, reasons}, nil
	}
	return Decision{ActionAuto, []string{"全部护栏通过"}}, nil
}

func (q QuietHours) contains(h int) bool {
	if q.Start <= q.End {
		return h >= q.Start && h < q.End
	}
	return h >= q.Start || h < q.End
}
