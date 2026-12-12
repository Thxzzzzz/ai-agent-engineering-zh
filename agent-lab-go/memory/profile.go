package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"agentlab/model"
	"agentlab/proposals"
	"agentlab/schema"
	"agentlab/store"
	"agentlab/structured"
)

// Profile 是模型综合出的工作档案。没有依据的字段留空：指针为 null，切片为空数组。
type Profile struct {
	Role             *string  `json:"role" jsonschema:"职责与角色，一句话"`
	Responsibilities []string `json:"responsibilities"`
	Communication    *string  `json:"communication" jsonschema:"沟通习惯，以及我和他沟通时该注意什么"`
	WorkingNotes     []string `json:"working_notes" jsonschema:"合作中值得记住的具体事"`
}

var profileSchema = schema.For[Profile](nil)

// StoredProfile 是 profiles 表的一行：模型写的档案，加上人手写、自动流程永不覆盖的备注。
type StoredProfile struct {
	Profile     Profile
	ManualNotes string
}

// GetProfile 取一个人的档案；还没有档案时返回 nil。
func GetProfile(ctx context.Context, db store.DBTX, subject string) (*StoredProfile, error) {
	var raw, notes string
	err := db.QueryRowContext(ctx, "SELECT profile, manual_notes FROM profiles WHERE subject = ?", subject).Scan(&raw, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Profile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("%s 的档案不是合法的 JSON：%w", subject, err)
	}
	return &StoredProfile{Profile: p, ManualNotes: notes}, nil
}

// 只改 profile 列，人手写的 manual_notes 原样保留。
func saveProfile(ctx context.Context, db store.DBTX, subject string, p Profile, now time.Time) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO profiles (subject, profile, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(subject) DO UPDATE SET profile = excluded.profile, updated_at = excluded.updated_at`,
		subject, string(raw), now.UnixMilli())
	return err
}

// SynthesizeProfile 是定期综合：把一个人仍然有效的记忆条目压成一份档案。
func SynthesizeProfile(ctx context.Context, db *sql.DB, m model.Model, subject string, now time.Time) (Profile, error) {
	facts, err := Valid(ctx, db, subject)
	if err != nil {
		return Profile{}, err
	}
	existing, err := GetProfile(ctx, db, subject)
	if err != nil {
		return Profile{}, err
	}
	notes := "（无）"
	if existing != nil && existing.ManualNotes != "" {
		notes = existing.ManualNotes
	}
	lines := make([]string, len(facts))
	for i, f := range facts {
		lines[i] = "- " + f.Content
	}
	r, err := structured.Complete(ctx, m, structured.Request[Profile]{
		Schema: profileSchema,
		System: "根据记忆条目为这个人写一份工作档案。只写条目能支持的内容，没有依据的字段留空（null 或空数组）。手写备注的优先级最高，与条目冲突时以备注为准。",
		User:   fmt.Sprintf("对象：%s\n手写备注：%s\n记忆条目：\n%s", subject, notes, strings.Join(lines, "\n")),
	})
	if err != nil {
		return Profile{}, err
	}
	return r.Value, saveProfile(ctx, db, subject, r.Value, now)
}

type Field string

const (
	FieldCommunication Field = "communication"
	FieldWorkingNotes  Field = "working_notes"
)

type change struct {
	Field    Field  `json:"field"`
	NewValue string `json:"new_value" jsonschema:"communication 写改后的整句；working_notes 写要新增的一条"`
	Evidence string `json:"evidence" jsonschema:"依据哪几次拒绝或改写"`
}

type reflection struct {
	Changes []change `json:"changes"`
}

var reflectionSchema = schema.For[reflection](func(s *jsonschema.Schema) {
	s.Properties["changes"].Items.Properties["field"].Enum = []any{string(FieldCommunication), string(FieldWorkingNotes)}
})

// ProfileChange 是 profile_update 提案的正文。Before 记下生成提案时的旧值，批准时据此发现"档案已被人改过"。
type ProfileChange struct {
	Field    Field   `json:"field"`
	Before   *string `json:"before"`
	After    string  `json:"after"`
	Evidence string  `json:"evidence"`
}

// Reflect 是反思：从"我拒绝了哪些草稿、怎么改的"里找稳定规律，生成待审批的档案修改提案（复用 P3 的提案表）。
// 大多数时候不该改：一次偶然的改写不是规律。返回新提案的 id。
func Reflect(ctx context.Context, db *sql.DB, m model.Model, subject string, now time.Time) ([]string, error) {
	signals, err := feedbackSignals(ctx, db, subject)
	if err != nil || len(signals) < 3 {
		return nil, err
	}
	current, err := GetProfile(ctx, db, subject)
	if err != nil {
		return nil, err
	}
	var currentProfile *Profile
	if current != nil {
		currentProfile = &current.Profile
	}
	currentJSON, err := json.Marshal(currentProfile)
	if err != nil {
		return nil, err
	}
	r, err := structured.Complete(ctx, m, structured.Request[reflection]{
		Schema: reflectionSchema,
		System: "你在帮用户改进与某人沟通的方式。只有能概括成稳定习惯的规律才提出修改，偶然一次的不算；没有就返回空数组。",
		User:   fmt.Sprintf("对象：%s\n当前档案：%s\n\n最近的信号：\n%s", subject, currentJSON, strings.Join(signals, "\n")),
	})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, c := range r.Value.Changes {
		var before *string
		if c.Field == FieldCommunication && currentProfile != nil {
			before = currentProfile.Communication
		}
		body, err := json.Marshal(ProfileChange{Field: c.Field, Before: before, After: c.NewValue, Evidence: c.Evidence})
		if err != nil {
			return nil, err
		}
		p, err := proposals.Create(ctx, db, proposals.Draft{Kind: "profile_update", Target: subject, Body: string(body), Confidence: 0.5, SourceRef: "reflect"}, now)
		if err != nil {
			return nil, err
		}
		ids = append(ids, p.ID)
	}
	return ids, nil
}

// 最近被拒绝的草稿，和被改写后才发出的草稿，各写成一行。
func feedbackSignals(ctx context.Context, db store.DBTX, subject string) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT body, final_body, status, reason FROM proposals
		 WHERE kind = 'reply' AND target = ? AND (status = 'rejected' OR (status = 'done' AND final_body != body))
		 ORDER BY updated_at DESC LIMIT 30`, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body, status string
		var finalBody, reason *string
		if err := rows.Scan(&body, &finalBody, &status, &reason); err != nil {
			return nil, err
		}
		if status == string(proposals.Rejected) {
			out = append(out, fmt.Sprintf("- 拒绝了草稿「%s」，理由：%s", body, deref(reason, "无")))
		} else {
			out = append(out, fmt.Sprintf("- 草稿「%s」被改成「%s」", body, deref(finalBody, "")))
		}
	}
	return out, rows.Err()
}

// ApproveProfileUpdate 批准一条档案修改：先按 P3 的规则批准，再落到档案上，两步在同一个事务里。
// 生成提案之后档案被人改过的，拒绝覆盖：提案标为 failed，档案不动。
//
// 没有调用 proposals.Approve：它自己开事务，而连接池只有一个连接，嵌套进来会互相等待。
// 对非 reply 的提案，它做的就是下面这一次状态迁移（只有 pending、failed 能批准；冲突时返回 proposals.ErrConflict）。
func ApproveProfileUpdate(ctx context.Context, db *sql.DB, proposalID string, now time.Time) error {
	return store.InTx(ctx, db, func(tx *sql.Tx) error {
		p, err := proposals.Get(ctx, tx, proposalID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w：没有提案 %s", proposals.ErrConflict, proposalID)
		}
		if err != nil {
			return err
		}
		if p.Kind != "profile_update" {
			return fmt.Errorf("提案 %s 是 %s，不是档案修改", proposalID, p.Kind)
		}
		body, noErr := p.Body, ""
		err = proposals.Transition(ctx, tx, proposalID, []proposals.Status{proposals.Pending, proposals.Failed}, proposals.Approved,
			proposals.Fields{FinalBody: &body, Error: &noErr}, now)
		if err != nil {
			return err
		}
		var c ProfileChange
		if err := json.Unmarshal([]byte(body), &c); err != nil {
			return fmt.Errorf("提案 %s 的正文不是合法的档案修改：%w", proposalID, err)
		}
		stored, err := GetProfile(ctx, tx, p.Target)
		if err != nil {
			return err
		}
		current := Profile{Responsibilities: []string{}, WorkingNotes: []string{}}
		if stored != nil {
			current = stored.Profile
		}
		if c.Field == FieldCommunication && !equalPtr(current.Communication, c.Before) {
			msg := "档案在提案生成后被改过，请重新生成"
			return proposals.Transition(ctx, tx, proposalID, []proposals.Status{proposals.Approved}, proposals.Failed, proposals.Fields{Error: &msg}, now)
		}
		switch c.Field {
		case FieldCommunication:
			current.Communication = &c.After
		case FieldWorkingNotes:
			current.WorkingNotes = append(current.WorkingNotes, c.After)
		default:
			return fmt.Errorf("提案 %s 要改的字段 %q 不认识", proposalID, c.Field)
		}
		if err := saveProfile(ctx, tx, p.Target, current, now); err != nil {
			return err
		}
		return proposals.Transition(ctx, tx, proposalID, []proposals.Status{proposals.Approved}, proposals.Done, proposals.Fields{}, now)
	})
}

func equalPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
