package memory_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"agentlab/memory"
	"agentlab/model"
	"agentlab/proposals"
	"agentlab/store"
)

var (
	ctx  = context.Background()
	t0   = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	msgs = []memory.ChatMessage{{ID: "m1", From: "同事甲", Text: "月报导出以后归我管了，之前是同事乙", At: t0.UnixMilli()}}
)

func emit(args any) model.Step {
	return model.Reply(model.GenerateResult{ToolCalls: []model.ToolCall{model.Call("", "emit_result", args)}})
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func insert(t *testing.T, db *sql.DB, m memory.NewMemory, now time.Time) memory.Memory {
	t.Helper()
	if m.Importance == 0 {
		m.Importance = 5
	}
	if m.Origin == "" {
		m.Origin = memory.OriginAuto
	}
	out, err := memory.Insert(ctx, db, m, now)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func valid(t *testing.T, db *sql.DB, subject string) []memory.Memory {
	t.Helper()
	ms, err := memory.Valid(ctx, db, subject)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func retrieve(t *testing.T, db *sql.DB, query string, opts memory.RetrieveOptions) []memory.Scored {
	t.Helper()
	r, err := memory.Retrieve(ctx, db, query, opts)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func fact(subject, content, source string) map[string]any {
	return map[string]any{"subject": subject, "content": content, "importance": 7, "source_message_id": source}
}

// ---- 写入记忆 ----

// 拦：直接删除旧记忆，"以前是谁负责"再也答不上来；或新事实没有指向它取代的那条
func TestChangedFactInvalidatesOldOne(t *testing.T) {
	db := openDB(t)
	old := insert(t, db, memory.NewMemory{Subject: "月报导出", Content: "月报导出模块由同事乙负责", SourceMessageID: "m0", Importance: 7}, t0.Add(-30*24*time.Hour))
	m := model.NewFake(
		emit(map[string]any{"facts": []any{fact("月报导出", "月报导出模块由同事甲负责", "m1")}}),
		emit(map[string]any{"op": "INVALIDATE", "target_id": old.ID, "content": nil, "reason": "负责人变了"}),
	)
	log, err := memory.Ingest(ctx, db, m, msgs, t0)
	if err != nil {
		t.Fatal(err)
	}
	if log[0].Op != memory.OpInvalidate {
		t.Fatalf("操作是 %s", log[0].Op)
	}
	v := valid(t, db, "月报导出")
	if len(v) != 1 || v[0].Content != "月报导出模块由同事甲负责" {
		t.Fatalf("有效记忆是 %+v", v)
	}
	if v[0].Supersedes == nil || *v[0].Supersedes != old.ID {
		t.Fatalf("新记忆没有指向旧记忆：%v", v[0].Supersedes)
	}
	got, err := memory.Get(ctx, db, old.ID)
	if err != nil {
		t.Fatalf("旧记忆不见了：%v", err)
	}
	if got.ValidTo == nil || *got.ValidTo != t0.UnixMilli() {
		t.Fatalf("旧记忆的 valid_to 是 %v，期望消息时间 %d", got.ValidTo, t0.UnixMilli())
	}
}

// 拦：信任模型给的出处 id 和目标 id，编造的事实与不存在的目标照样落库
func TestFabricatedSourceAndTargetAreSkipped(t *testing.T) {
	db := openDB(t)
	insert(t, db, memory.NewMemory{Subject: "月报导出", Content: "月报导出模块由同事乙负责", SourceMessageID: "m0", Importance: 7}, t0)
	m := model.NewFake(
		emit(map[string]any{"facts": []any{
			fact("月报导出", "月报导出模块由同事甲负责", "m1"),
			fact("同事甲", "同事甲下周休假", "m99"),
		}}),
		emit(map[string]any{"op": "UPDATE", "target_id": "not-a-real-id", "content": "……", "reason": ""}),
	)
	log, err := memory.Ingest(ctx, db, m, msgs, t0)
	if err != nil {
		t.Fatal(err)
	}
	var ops []memory.Op
	for _, l := range log {
		ops = append(ops, l.Op)
	}
	if !slices.Equal(ops, []memory.Op{memory.OpSkip, memory.OpSkip}) {
		t.Fatalf("操作是 %v", ops)
	}
	if v := valid(t, db, "同事甲"); len(v) != 0 {
		t.Fatalf("编造出处的事实落库了：%+v", v)
	}
	if v := valid(t, db, "月报导出"); len(v) != 1 || v[0].Content != "月报导出模块由同事乙负责" {
		t.Fatalf("指向不存在目标的更新改动了记忆：%+v", v)
	}
}

// 拦：自动流程把人手写的记忆失效或改写
func TestManualMemoryIsNotChangedAutomatically(t *testing.T) {
	db := openDB(t)
	manual := insert(t, db, memory.NewMemory{Subject: "月报导出", Content: "月报导出模块由同事乙负责", SourceMessageID: "manual", Importance: 9, Origin: memory.OriginManual}, t0)
	m := model.NewFake(
		emit(map[string]any{"facts": []any{fact("月报导出", "月报导出模块由同事甲负责", "m1")}}),
		emit(map[string]any{"op": "INVALIDATE", "target_id": manual.ID, "content": nil, "reason": ""}),
	)
	if _, err := memory.Ingest(ctx, db, m, msgs, t0); err != nil {
		t.Fatal(err)
	}
	if v := valid(t, db, "月报导出"); len(v) != 1 || v[0].ID != manual.ID {
		t.Fatalf("有效记忆是 %+v", v)
	}
}

// ---- 检索打分 ----

// 拦：最近性或重要性没有参与打分（或方向反了），旧而不重要的记忆排在前面
func TestImportantAndRecentRankFirst(t *testing.T) {
	db := openDB(t)
	now := t0.Add(10 * 24 * time.Hour)
	insert(t, db, memory.NewMemory{Subject: "同事甲", Content: "同事甲负责月报导出", SourceMessageID: "a", Importance: 3}, t0)
	fresh := insert(t, db, memory.NewMemory{Subject: "同事甲", Content: "同事甲负责月报导出的筛选功能", SourceMessageID: "b", Importance: 8}, now.Add(-time.Hour))
	top := retrieve(t, db, "月报导出谁负责", memory.RetrieveOptions{Now: now, Weights: memory.Weights{Recency: 1, Importance: 1, Relevance: 0}})
	if len(top) == 0 || top[0].ID != fresh.ID {
		t.Fatalf("排第一的不是重要且最近的那条：%+v", top)
	}
}

// 拦：检索没有过滤 valid_to，已经不成立的事实还会影响回答
func TestInvalidatedMemoryIsNotRetrieved(t *testing.T) {
	db := openDB(t)
	m := insert(t, db, memory.NewMemory{Subject: "同事乙", Content: "同事乙负责月报导出", SourceMessageID: "a", Importance: 9}, t0)
	if _, err := memory.Invalidate(ctx, db, m.ID, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if top := retrieve(t, db, "月报导出", memory.RetrieveOptions{}); len(top) != 0 {
		t.Fatalf("检索到了失效的记忆：%+v", top)
	}
}

type fakeEmbedder struct{}

func (fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float64, error) {
	out := make([][]float64, len(texts))
	for i, t := range texts {
		x := 0.0
		if strings.Contains(t, "筛选") || strings.Contains(t, "部门") {
			x = 1
		}
		out[i] = []float64{x, 1}
	}
	return out, nil
}

// 拦：给了 Embedder 却仍然用关键词相关性打分
func TestEmbedderReplacesKeywordRelevance(t *testing.T) {
	db := openDB(t)
	a := insert(t, db, memory.NewMemory{Subject: "x", Content: "月报导出按部门筛选", SourceMessageID: "a"}, t0)
	insert(t, db, memory.NewMemory{Subject: "x", Content: "月报导出的周会时间", SourceMessageID: "b"}, t0)
	top := retrieve(t, db, "月报导出按部门", memory.RetrieveOptions{Embedder: fakeEmbedder{}, Weights: memory.Weights{Relevance: 1}})
	if len(top) == 0 || top[0].ID != a.ID {
		t.Fatalf("排第一的不是向量最相近的那条：%+v", top)
	}
}

// ---- 档案与反思 ----

func createProposal(t *testing.T, db *sql.DB, d proposals.Draft) proposals.Proposal {
	t.Helper()
	p, err := proposals.Create(ctx, db, d, t0)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func profile(t *testing.T, db *sql.DB, subject string) *memory.StoredProfile {
	t.Helper()
	p, err := memory.GetProfile(ctx, db, subject)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func status(t *testing.T, db *sql.DB, id string) proposals.Status {
	t.Helper()
	p, err := proposals.Get(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	return p.Status
}

// 拦：反思直接改档案，跳过了人的审批
func TestReflectCreatesPendingProposal(t *testing.T) {
	db := openDB(t)
	for i, reason := range []string{"太长了", "他只看结论", "先说结论"} {
		p := createProposal(t, db, proposals.Draft{Kind: "reply", Target: "同事甲", Body: fmt.Sprintf("草稿%d", i), Confidence: 0.8, SourceRef: fmt.Sprintf("s%d", i)})
		if err := proposals.Reject(ctx, db, p.ID, reason, t0); err != nil {
			t.Fatal(err)
		}
	}
	m := model.NewFake(emit(map[string]any{"changes": []any{
		map[string]any{"field": "communication", "new_value": "先给结论和时间点，细节放后面", "evidence": "三次因冗长被拒"},
	}}))
	ids, err := memory.Reflect(ctx, db, m, "同事甲", t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || status(t, db, ids[0]) != proposals.Pending {
		t.Fatalf("反思应生成 1 条待审批提案，得到 %v", ids)
	}
	if profile(t, db, "同事甲") != nil {
		t.Fatal("还没批准，档案就被写了")
	}
	if err := memory.ApproveProfileUpdate(ctx, db, ids[0], t0); err != nil {
		t.Fatal(err)
	}
	got := profile(t, db, "同事甲")
	if got == nil || got.Profile.Communication == nil || *got.Profile.Communication != "先给结论和时间点，细节放后面" {
		t.Fatalf("批准后档案是 %+v", got)
	}
	if s := status(t, db, ids[0]); s != proposals.Done {
		t.Fatalf("批准后提案状态是 %s", s)
	}
}

// 拦：批准时不核对旧值，覆盖了人在提案生成之后手改的档案
func TestStaleProfileUpdateIsRefused(t *testing.T) {
	db := openDB(t)
	if _, err := db.ExecContext(ctx, "INSERT INTO profiles (subject, profile, updated_at) VALUES ('同事甲', ?, 0)",
		`{"role":null,"responsibilities":[],"communication":"先说结论","working_notes":[]}`); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"field": "communication", "before": "原来的写法", "after": "新写法", "evidence": ""})
	p := createProposal(t, db, proposals.Draft{Kind: "profile_update", Target: "同事甲", Body: string(body), Confidence: 0.5, SourceRef: "reflect"})
	if err := memory.ApproveProfileUpdate(ctx, db, p.ID, t0); err != nil {
		t.Fatal(err)
	}
	if s := status(t, db, p.ID); s != proposals.Failed {
		t.Fatalf("提案状态是 %s，期望 failed", s)
	}
	if c := profile(t, db, "同事甲").Profile.Communication; c == nil || *c != "先说结论" {
		t.Fatalf("档案被覆盖成了 %v", c)
	}
}

// 拦：档案修改被当成对外消息写进发件箱
func TestProfileUpdateNeverEntersOutbox(t *testing.T) {
	db := openDB(t)
	p := createProposal(t, db, proposals.Draft{Kind: "profile_update", Target: "同事甲", Body: "{}", Confidence: 0.5, SourceRef: "reflect"})
	if err := proposals.Approve(ctx, db, p.ID, proposals.ApproveOptions{}, t0); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("发件箱里有 %d 条", n)
	}
}

// 拦：忘掉一个人时漏删全文索引或档案，删掉的内容还能被检索出来
func TestForgetDeletesEverything(t *testing.T) {
	db := openDB(t)
	insert(t, db, memory.NewMemory{Subject: "同事甲", Content: "同事甲负责月报导出", SourceMessageID: "a"}, t0)
	if _, err := db.ExecContext(ctx, "INSERT INTO profiles (subject, profile, updated_at) VALUES ('同事甲', '{}', 0)"); err != nil {
		t.Fatal(err)
	}
	n, err := memory.Forget(ctx, db, "同事甲")
	if err != nil || n != 1 {
		t.Fatalf("删除了 %d 条，错误 %v", n, err)
	}
	if top := retrieve(t, db, "月报导出", memory.RetrieveOptions{}); len(top) != 0 {
		t.Fatalf("还能检索到：%+v", top)
	}
	var fts int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories_fts").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if fts != 0 || profile(t, db, "同事甲") != nil {
		t.Fatalf("索引剩 %d 行，档案 %v", fts, profile(t, db, "同事甲"))
	}
}
