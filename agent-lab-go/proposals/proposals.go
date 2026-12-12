// Package proposals 是 P3 的提案状态机：一切对外动作皆提案，发不发由人（或人明确授权的策略）决定。
package proposals

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentlab/store"
)

type Status string

const (
	Pending   Status = "pending"
	Approved  Status = "approved"
	Rejected  Status = "rejected"
	Expired   Status = "expired"
	Executing Status = "executing"
	Done      Status = "done"
	Failed    Status = "failed"
)

// Proposal 对应 proposals 表的一行；时间都是 Unix 毫秒，可为 NULL 的列用指针。
type Proposal struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	Target       string  `json:"target"`
	Body         string  `json:"body"`
	FinalBody    *string `json:"final_body"`
	Status       Status  `json:"status"`
	Confidence   float64 `json:"confidence"`
	SourceRef    string  `json:"source_ref"`
	AutoApproved bool    `json:"auto_approved"`
	Reason       *string `json:"reason"`
	Error        *string `json:"error"`
	CreatedAt    int64   `json:"created_at"`
	UpdatedAt    int64   `json:"updated_at"`
	ExpiresAt    int64   `json:"expires_at"`
}

// ErrConflict 表示状态迁移没有成功：提案不存在，或当前状态不允许这条箭头。用 errors.Is 判断。
var ErrConflict = errors.New("状态冲突")

const columns = "id, kind, target, body, final_body, status, confidence, source_ref, auto_approved, reason, error, created_at, updated_at, expires_at"

// Draft 是新建提案需要的字段：模型起草的内容和它的依据。
type Draft struct {
	Kind       string
	Target     string
	Body       string
	Confidence float64
	SourceRef  string
	TTL        time.Duration // 0 表示默认 24 小时
}

func Create(ctx context.Context, db store.DBTX, p Draft, now time.Time) (Proposal, error) {
	ttl := p.TTL
	if ttl == 0 {
		ttl = 24 * time.Hour
	}
	id := strings.ToLower(rand.Text()[:8])
	ms := now.UnixMilli()
	_, err := db.ExecContext(ctx,
		`INSERT INTO proposals (id, kind, target, body, status, confidence, source_ref, created_at, updated_at, expires_at)
		 VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?)`,
		id, p.Kind, p.Target, p.Body, p.Confidence, p.SourceRef, ms, ms, now.Add(ttl).UnixMilli())
	if err != nil {
		return Proposal{}, err
	}
	if err := logEvent(ctx, db, id, "created", "", now); err != nil {
		return Proposal{}, err
	}
	return Get(ctx, db, id)
}

// Get 取一条提案；不存在时返回 sql.ErrNoRows。
func Get(ctx context.Context, db store.DBTX, id string) (Proposal, error) {
	return scan(db.QueryRowContext(ctx, "SELECT "+columns+" FROM proposals WHERE id = ?", id))
}

// List 按创建时间列出提案；status 为空表示全部。
func List(ctx context.Context, db store.DBTX, status Status) ([]Proposal, error) {
	query, args := "SELECT "+columns+" FROM proposals ORDER BY created_at", []any{}
	if status != "" {
		query, args = "SELECT "+columns+" FROM proposals WHERE status = ? ORDER BY created_at", []any{status}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Proposal
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func scan(row interface{ Scan(...any) error }) (Proposal, error) {
	var p Proposal
	err := row.Scan(&p.ID, &p.Kind, &p.Target, &p.Body, &p.FinalBody, &p.Status, &p.Confidence, &p.SourceRef,
		&p.AutoApproved, &p.Reason, &p.Error, &p.CreatedAt, &p.UpdatedAt, &p.ExpiresAt)
	return p, err
}

func logEvent(ctx context.Context, db store.DBTX, proposalID, typ, detail string, now time.Time) error {
	_, err := db.ExecContext(ctx, "INSERT INTO events (proposal_id, type, detail, at) VALUES (?, ?, ?, ?)",
		proposalID, typ, nullIfEmpty(detail), now.UnixMilli())
	return err
}

// Fields 是状态迁移时顺带要改的列；nil 表示不改。Reason、Error 指向空字符串表示清空（写 NULL）。
type Fields struct {
	FinalBody    *string
	AutoApproved *bool
	Reason       *string
	Error        *string
}

// Transition 是状态迁移的唯一入口：UPDATE … WHERE status IN (允许的起点)，靠影响行数判断成没成。
// 两个进程同时批准同一条，只有一个能把 pending 改掉，另一个拿到 ErrConflict。
func Transition(ctx context.Context, db store.DBTX, id string, from []Status, to Status, f Fields, now time.Time) error {
	sets := []string{"status = ?", "updated_at = ?"}
	args := []any{to, now.UnixMilli()}
	set := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
	if f.FinalBody != nil {
		set("final_body", *f.FinalBody)
	}
	if f.AutoApproved != nil {
		set("auto_approved", *f.AutoApproved)
	}
	if f.Reason != nil {
		set("reason", nullIfEmpty(*f.Reason))
	}
	if f.Error != nil {
		set("error", nullIfEmpty(*f.Error))
	}
	args = append(args, id)
	for _, s := range from {
		args = append(args, s)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(from)), ", ")
	res, err := db.ExecContext(ctx,
		fmt.Sprintf("UPDATE proposals SET %s WHERE id = ? AND status IN (%s)", strings.Join(sets, ", "), placeholders), args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		current, err := Get(ctx, db, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w：没有提案 %s", ErrConflict, id)
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("%w：提案 %s 当前是 %s，不能改成 %s", ErrConflict, id, current.Status, to)
	}
	detail := ""
	if f.Reason != nil {
		detail = *f.Reason
	} else if f.Error != nil {
		detail = *f.Error
	}
	return logEvent(ctx, db, id, string(to), detail, now)
}

// IdempotencyKey 由"这条消息是什么"决定：同一提案、同一正文得到同一个键；改写后的正文是另一条消息。
func IdempotencyKey(proposalID, body string) string {
	sum := sha256.Sum256([]byte(proposalID + "\n" + body))
	return hex.EncodeToString(sum[:])[:32]
}

type ApproveOptions struct {
	EditedBody string // 非空表示改写后批准
	Auto       bool   // 由策略自动批准
}

// Approve 改状态 + 写发件箱放在同一个事务里（transactional outbox）。要么都成，要么都没发生。
func Approve(ctx context.Context, db *sql.DB, id string, opts ApproveOptions, now time.Time) error {
	return store.InTx(ctx, db, func(tx *sql.Tx) error {
		p, err := Get(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w：没有提案 %s", ErrConflict, id)
		}
		if err != nil {
			return err
		}
		body := p.Body
		if opts.EditedBody != "" {
			body = opts.EditedBody
		}
		// failed 的可以再批准一次：同样的正文得到同样的幂等键，对方服务会去重
		err = Transition(ctx, tx, id, []Status{Pending, Failed}, Approved,
			Fields{FinalBody: &body, AutoApproved: &opts.Auto, Error: ptr("")}, now)
		if err != nil {
			return err
		}
		if p.Kind != "reply" {
			return nil // 非对外发送的提案（如 P4 的档案修改）由各自的执行器处理
		}
		key := IdempotencyKey(id, body)
		var existing string
		err = tx.QueryRowContext(ctx, "SELECT status FROM outbox WHERE idempotency_key = ?", key).Scan(&existing)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if existing == "sent" {
			return Transition(ctx, tx, id, []Status{Approved}, Done, Fields{Reason: ptr("这段内容之前已经发出过")}, now)
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO outbox (idempotency_key, proposal_id, target, body, status, created_at) VALUES (?, ?, ?, ?, 'queued', ?)
			 ON CONFLICT(idempotency_key) DO UPDATE SET status = 'queued', last_error = NULL WHERE outbox.status = 'failed'`,
			key, id, p.Target, body, now.UnixMilli())
		return err
	})
}

func Reject(ctx context.Context, db store.DBTX, id, reason string, now time.Time) error {
	return Transition(ctx, db, id, []Status{Pending, Failed}, Rejected, Fields{Reason: &reason}, now)
}

// ExpireStale 作废过期的待审批提案：待审批太久的草稿多半已经不合时宜，宁可作废也不要晚发。
func ExpireStale(ctx context.Context, db *sql.DB, now time.Time) (int, error) {
	ids, err := idsWhere(ctx, db, "status = 'pending' AND expires_at < ?", now.UnixMilli())
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := Transition(ctx, db, id, []Status{Pending}, Expired, Fields{Reason: ptr("超过有效期未处理")}, now); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// RecoverInterrupted 是启动恢复：上次进程在"发送中"退出，不知道到底发没发出去。不自动重发，退回待审批让人决定；
// 再批准时用的是同一个幂等键，对方若已收到会去重，不会发两遍。
func RecoverInterrupted(ctx context.Context, db *sql.DB, now time.Time) (int, error) {
	ids, err := idsWhere(ctx, db, "status = 'executing'")
	if err != nil {
		return 0, err
	}
	err = store.InTx(ctx, db, func(tx *sql.Tx) error {
		for _, id := range ids {
			msg := "上次发送时进程中断，不确定是否已发出；可直接重新批准，不会重复发送"
			if err := Transition(ctx, tx, id, []Status{Executing}, Pending, Fields{Error: &msg}, now); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE outbox SET status = 'failed', last_error = '进程中断' WHERE proposal_id = ? AND status = 'queued'", id)
			if err != nil {
				return err
			}
		}
		return nil
	})
	return len(ids), err
}

func idsWhere(ctx context.Context, db store.DBTX, where string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT id FROM proposals WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ptr[T any](v T) *T { return &v }
