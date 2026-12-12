package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"agentlab/model"
	"agentlab/prompts"
	"agentlab/schema"
	"agentlab/store"
	"agentlab/structured"
)

// ChatMessage 是一条对话消息；At 是 Unix 毫秒（与 chat.json 的格式一致）。
type ChatMessage struct {
	ID   string `json:"id"`
	From string `json:"from"`
	Text string `json:"text"`
	At   int64  `json:"at"`
}

type Fact struct {
	Subject         string `json:"subject"`
	Content         string `json:"content"`
	Importance      int    `json:"importance"`
	SourceMessageID string `json:"source_message_id"`
}

type extracted struct {
	Facts []Fact `json:"facts"`
}

var extractedSchema = schema.For[extracted](func(s *jsonschema.Schema) {
	imp := s.Properties["facts"].Items.Properties["importance"]
	imp.Minimum, imp.Maximum = jsonschema.Ptr(1.0), jsonschema.Ptr(10.0)
})

type Op string

const (
	OpAdd        Op = "ADD"
	OpUpdate     Op = "UPDATE"
	OpInvalidate Op = "INVALIDATE"
	OpNoop       Op = "NOOP"
	OpSkip       Op = "SKIP" // 不是模型的选项：代码校验没通过，这条事实不落库
)

type updateDecision struct {
	Op       Op      `json:"op"`
	TargetID *string `json:"target_id"`
	Content  *string `json:"content"`
	Reason   string  `json:"reason"`
}

var decisionSchema = schema.For[updateDecision](func(s *jsonschema.Schema) {
	s.Properties["op"].Enum = []any{string(OpAdd), string(OpUpdate), string(OpInvalidate), string(OpNoop)}
})

type IngestLog struct {
	Fact   string `json:"fact"`
	Op     Op     `json:"op"`
	Detail string `json:"detail"`
}

// Ingest 是写入流程：抽取 → 找相似 → 让模型选操作 → 代码校验后落库。每条事实独立处理，一条出错不影响其他。
func Ingest(ctx context.Context, db *sql.DB, m model.Model, messages []ChatMessage, now time.Time) ([]IngestLog, error) {
	extractPrompt, err := loadPrompt("memory-extract")
	if err != nil {
		return nil, err
	}
	updatePrompt, err := loadPrompt("memory-update")
	if err != nil {
		return nil, err
	}
	lines := make([]string, len(messages))
	byID := make(map[string]ChatMessage, len(messages))
	for i, msg := range messages {
		lines[i] = fmt.Sprintf("[%s] %s：%s", msg.ID, msg.From, msg.Text)
		byID[msg.ID] = msg
	}
	ex, err := structured.Complete(ctx, m, structured.Request[extracted]{Schema: extractedSchema, System: extractPrompt, User: strings.Join(lines, "\n")})
	if err != nil {
		return nil, err
	}

	var log []IngestLog
	for _, fact := range ex.Value.Facts {
		entry, err := ingestFact(ctx, db, m, updatePrompt, fact, byID, now)
		if err != nil {
			return log, err
		}
		log = append(log, entry)
	}
	return log, nil
}

func ingestFact(ctx context.Context, db *sql.DB, m model.Model, updatePrompt string, fact Fact, byID map[string]ChatMessage, now time.Time) (IngestLog, error) {
	skip := func(detail string) (IngestLog, error) {
		return IngestLog{Fact: fact.Content, Op: OpSkip, Detail: detail}, nil
	}
	source, ok := byID[fact.SourceMessageID]
	// 模型给的 id 不可信：出处必须真的在这批消息里，否则这条"记忆"无从追溯
	if !ok {
		return skip(fmt.Sprintf("出处 %s 不在本批消息里", fact.SourceMessageID))
	}
	similar, err := Search(ctx, db, fact.Content, SearchOptions{Subject: fact.Subject, Limit: 5})
	if err != nil {
		return IngestLog{}, err
	}
	decision := updateDecision{Op: OpAdd, Reason: "没有相似记忆"}
	if len(similar) > 0 {
		list := make([]string, len(similar))
		for i, s := range similar {
			list[i] = fmt.Sprintf("- id=%s：%s", s.ID, s.Content)
		}
		r, err := structured.Complete(ctx, m, structured.Request[updateDecision]{
			Schema: decisionSchema,
			System: updatePrompt,
			User:   fmt.Sprintf("新事实（subject=%s）：%s\n\n已有记忆：\n%s", fact.Subject, fact.Content, strings.Join(list, "\n")),
		})
		if err != nil {
			return IngestLog{}, err
		}
		decision = r.Value
	}

	base := NewMemory{Subject: fact.Subject, Content: fact.Content, SourceMessageID: fact.SourceMessageID,
		Importance: fact.Importance, Origin: OriginAuto, ValidFrom: time.UnixMilli(source.At)}
	if decision.Op == OpAdd {
		mem, err := Insert(ctx, db, base, now)
		if err != nil {
			return IngestLog{}, err
		}
		return IngestLog{Fact: fact.Content, Op: OpAdd, Detail: mem.ID}, nil
	}
	var target *Candidate
	for i := range similar {
		if decision.TargetID != nil && similar[i].ID == *decision.TargetID {
			target = &similar[i]
		}
	}
	if target == nil {
		return skip(fmt.Sprintf("模型指向的 %s 不在候选里", deref(decision.TargetID, "null")))
	}
	if decision.Op == OpNoop {
		return IngestLog{Fact: fact.Content, Op: OpNoop, Detail: target.ID}, nil
	}
	if current, err := Get(ctx, db, target.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return IngestLog{}, err
	} else if err == nil && current.Origin == OriginManual {
		return skip("手写的记忆不被自动流程改动")
	}
	if decision.Op == OpUpdate {
		base.Content = deref(decision.Content, fact.Content)
	}
	base.Supersedes = target.ID
	err = store.InTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := Invalidate(ctx, tx, target.ID, time.UnixMilli(source.At)); err != nil {
			return err
		}
		_, err := insert(ctx, tx, base, now)
		return err
	})
	if err != nil {
		return IngestLog{}, err
	}
	return IngestLog{Fact: fact.Content, Op: decision.Op, Detail: fmt.Sprintf("%s → %s", target.ID, base.Content)}, nil
}

// 两个提示词都没有变量；仍然经 Render，以后加了变量却忘了传会直接报错，而不是把 {{…}} 原样发给模型。
func loadPrompt(name string) (string, error) {
	p, err := prompts.Load(name)
	if err != nil {
		return "", err
	}
	return prompts.Render(p, nil)
}

func deref(s *string, fallback string) string {
	if s == nil {
		return fallback
	}
	return *s
}
