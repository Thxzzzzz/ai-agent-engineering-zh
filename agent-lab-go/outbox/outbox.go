// Package outbox 把发件箱里排队的消息发出去，并提供几种发送器。
package outbox

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"agentlab/proposals"
	"agentlab/store"
)

// Message 是一条要发出去的消息。IdempotencyKey 由内容决定，重试时不变。
type Message struct {
	IdempotencyKey string
	Target         string
	Body           string
}

// Sender 是外部发送接口的抽象。真实实现可以是邮件、IM、工单系统；要求它支持幂等键（或自己按幂等键去重）。
type Sender interface {
	Send(ctx context.Context, msg Message) (remoteID string, err error)
}

type Options struct {
	MaxAttempts int              // 0 表示默认 3
	Now         func() time.Time // nil 表示 time.Now
}

type Report struct {
	Sent   int `json:"sent"`
	Failed int `json:"failed"`
}

type row struct {
	key, proposalID, target, body string
	attempts                      int
}

// Drain 把发件箱里排队的消息发出去。每条：approved → executing → done；失败重试，超过次数标 failed 交还给人。
// 外部调用一律在事务之外：网络请求可能很慢，不能长时间锁住数据库。
func Drain(ctx context.Context, db *sql.DB, sender Sender, opts Options) (Report, error) {
	maxAttempts := opts.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	rows, err := queued(ctx, db)
	if err != nil {
		return Report{}, err
	}
	var report Report
	for _, r := range rows {
		if err := proposals.Transition(ctx, db, r.proposalID, []proposals.Status{proposals.Approved}, proposals.Executing, proposals.Fields{}, now()); err != nil {
			return report, err
		}
		for attempt := r.attempts + 1; ; attempt++ {
			remoteID, sendErr := sender.Send(ctx, Message{IdempotencyKey: r.key, Target: r.target, Body: r.body})
			if sendErr == nil {
				err := store.InTx(ctx, db, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE outbox SET status = 'sent', attempts = ?, remote_id = ?, sent_at = ? WHERE idempotency_key = ?",
						attempt, remoteID, now().UnixMilli(), r.key)
					if err != nil {
						return err
					}
					return proposals.Transition(ctx, tx, r.proposalID, []proposals.Status{proposals.Executing}, proposals.Done, proposals.Fields{}, now())
				})
				if err != nil {
					return report, err
				}
				report.Sent++
				break
			}
			msg := sendErr.Error()
			if _, err := db.ExecContext(ctx, "UPDATE outbox SET attempts = ?, last_error = ? WHERE idempotency_key = ?", attempt, msg, r.key); err != nil {
				return report, err
			}
			if attempt >= maxAttempts {
				err := store.InTx(ctx, db, func(tx *sql.Tx) error {
					if _, err := tx.ExecContext(ctx, "UPDATE outbox SET status = 'failed' WHERE idempotency_key = ?", r.key); err != nil {
						return err
					}
					failure := fmt.Sprintf("发送失败 %d 次：%s", attempt, msg)
					return proposals.Transition(ctx, tx, r.proposalID, []proposals.Status{proposals.Executing}, proposals.Failed, proposals.Fields{Error: &failure}, now())
				})
				if err != nil {
					return report, err
				}
				report.Failed++
				break
			}
			// 指数退避；用户叫停就不再等，提案停在 executing，下次启动由 RecoverInterrupted 退回待审批
			select {
			case <-time.After(200 * time.Millisecond << (attempt - 1)):
			case <-ctx.Done():
				return report, ctx.Err()
			}
		}
	}
	return report, nil
}

func queued(ctx context.Context, db *sql.DB) ([]row, error) {
	rs, err := db.QueryContext(ctx, "SELECT idempotency_key, proposal_id, target, body, attempts FROM outbox WHERE status = 'queued' ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.key, &r.proposalID, &r.target, &r.body, &r.attempts); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}
