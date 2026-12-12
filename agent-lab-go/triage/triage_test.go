package triage_test

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"agentlab/model"
	"agentlab/triage"
)

func analysis(edit func(a *triage.TicketAnalysis)) triage.TicketAnalysis {
	draft := "收到，我先确认一下范围。"
	a := triage.TicketAnalysis{
		Summary:     "月报导出需要按部门筛选",
		Category:    triage.CategoryRequest,
		Urgency:     triage.UrgencyNormal,
		NeedsReply:  true,
		Todos:       []triage.Todo{},
		MissingInfo: []string{},
		ReplyDraft:  &draft,
		Confidence:  0.8,
	}
	if edit != nil {
		edit(&a)
	}
	return a
}

func ticket(id string) triage.Ticket {
	return triage.Ticket{ID: id, From: "同事甲", Channel: "email", Subject: "月报导出", Body: "加个部门筛选", ReceivedAt: "2026-11-20T09:00:00Z"}
}

// 拦：路由优先级被改乱，紧急工单被当成普通追问
func TestCriticalAlwaysEscalates(t *testing.T) {
	a := analysis(func(a *triage.TicketAnalysis) {
		a.Urgency = triage.UrgencyCritical
		a.MissingInfo = []string{"影响哪些人？"}
	})
	if got := triage.RouteOf(a).Action; got != "escalate" {
		t.Fatalf("得到 %s", got)
	}
}

// 拦：缺信息时直接回复，而不是先追问
func TestMissingInfoClarifiesBeforeReply(t *testing.T) {
	a := analysis(func(a *triage.TicketAnalysis) { a.MissingInfo = []string{"默认导出全部部门吗？"} })
	if got := triage.RouteOf(a).Action; got != "clarify" {
		t.Fatalf("得到 %s", got)
	}
}

// 拦：一张工单出错导致整批丢失；提示词版本没记下来，事后无法对照评测
func TestBatchIsolatesFailuresAndKeepsOrder(t *testing.T) {
	good := model.Reply(model.GenerateResult{ToolCalls: []model.ToolCall{model.Call("", "emit_result", analysis(nil))}})
	refuse := model.Reply(model.GenerateResult{StopReason: model.StopRefusal})
	// 并发 1，保证脚本按顺序消费
	m := model.NewFake(good, refuse, good)
	results, err := triage.Batch(context.Background(), m, []triage.Ticket{ticket("t1"), ticket("t2"), ticket("t3")},
		triage.BatchOptions{Concurrency: 1, Today: "2026-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range results {
		got = append(got, r.Ticket.ID+":"+map[bool]string{true: "ok", false: "fail"}[r.OK])
	}
	if want := []string{"t1:ok", "t2:fail", "t3:ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("得到 %v", got)
	}
	if results[0].Prompt != "triage@3" {
		t.Fatalf("提示词版本是 %q", results[0].Prompt)
	}
	if system := m.Requests()[0].Messages[0].Content; !strings.Contains(system, "今天是 2026-11-25") {
		t.Fatalf("系统提示里没有日期：%s", system)
	}
}

type recorder struct {
	mu      sync.Mutex
	flushed map[string][]string
	batches [][]string
}

func (r *recorder) onFlush(key string, items []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.flushed == nil {
		r.flushed = map[string][]string{}
	}
	r.flushed[key] = items
	r.batches = append(r.batches, items)
}

// 拦：拆开发的消息被逐条分析
func TestBatcherMergesAfterQuiet(t *testing.T) {
	var rec recorder
	b := triage.NewBatcher(30*time.Millisecond, 10, rec.onFlush)
	b.Add("甲", "月报导出")
	b.Add("甲", "加个部门筛选")
	b.Add("乙", "权限申请")
	time.Sleep(60 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	want := map[string][]string{"甲": {"月报导出", "加个部门筛选"}, "乙": {"权限申请"}}
	if !reflect.DeepEqual(rec.flushed, want) || len(rec.batches) != 2 {
		t.Fatalf("得到 %v（%d 批）", rec.flushed, len(rec.batches))
	}
}

// 拦：攒满上限还在等安静
func TestBatcherFlushesWhenFull(t *testing.T) {
	var rec recorder
	b := triage.NewBatcher(10*time.Second, 2, rec.onFlush)
	b.Add("甲", "1")
	b.Add("甲", "2")
	if want := [][]string{{"1", "2"}}; !reflect.DeepEqual(rec.batches, want) {
		t.Fatalf("得到 %v", rec.batches)
	}
}
