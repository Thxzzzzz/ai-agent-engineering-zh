package outbox_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentlab/outbox"
	"agentlab/policy"
	"agentlab/proposals"
	"agentlab/store"
)

var ctx = context.Background()

func setup(t *testing.T) (*sql.DB, proposals.Proposal, *outbox.FakeMessageAPI) {
	t.Helper()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p, err := proposals.Create(ctx, db, proposals.Draft{Kind: "reply", Target: "同事甲", Body: "收到，下午给你。", Confidence: 0.9, SourceRef: "t1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return db, p, &outbox.FakeMessageAPI{}
}

func approve(t *testing.T, db *sql.DB, id string, opts proposals.ApproveOptions) {
	t.Helper()
	if err := proposals.Approve(ctx, db, id, opts, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func drain(t *testing.T, db *sql.DB, api outbox.Sender, maxAttempts int) outbox.Report {
	t.Helper()
	r, err := outbox.Drain(ctx, db, api, outbox.Options{MaxAttempts: maxAttempts})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func status(t *testing.T, db *sql.DB, id string) proposals.Status {
	t.Helper()
	p, err := proposals.Get(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	return p.Status
}

func expectDelivered(t *testing.T, api *outbox.FakeMessageAPI, n int) {
	t.Helper()
	if got := len(api.Delivered()); got != n {
		t.Fatalf("对方收到 %d 条，期望 %d 条", got, n)
	}
}

// 拦：状态检查缺失或幂等键随机生成，导致重复发送
func TestApproveTwiceSendsOnce(t *testing.T) {
	db, p, api := setup(t)
	approve(t, db, p.ID, proposals.ApproveOptions{})
	if err := proposals.Approve(ctx, db, p.ID, proposals.ApproveOptions{}, time.Now()); !errors.Is(err, proposals.ErrConflict) {
		t.Fatalf("第二次批准应该冲突，得到 %v", err)
	}
	drain(t, db, api, 0)
	drain(t, db, api, 0)
	expectDelivered(t, api, 1)
	if s := status(t, db, p.ID); s != proposals.Done {
		t.Fatalf("状态是 %s", s)
	}
}

// 拦：发出去的是模型的原稿，而不是人改过的版本
func TestEditedBodyIsSent(t *testing.T) {
	db, p, api := setup(t)
	approve(t, db, p.ID, proposals.ApproveOptions{EditedBody: "收到，3 点前给你。"})
	drain(t, db, api, 0)
	if got := api.Delivered()[0].Body; got != "收到，3 点前给你。" {
		t.Fatalf("发出的是 %q", got)
	}
}

// 拦：一次网络抖动就让提案失败
func TestTransientFailuresAreRetried(t *testing.T) {
	db, p, api := setup(t)
	api.FailNext = 2
	approve(t, db, p.ID, proposals.ApproveOptions{})
	if r := drain(t, db, api, 3); r != (outbox.Report{Sent: 1, Failed: 0}) {
		t.Fatalf("得到 %+v", r)
	}
	expectDelivered(t, api, 1)
}

// 拦："其实已送达"的消息因为重试被发了两遍
func TestLostResponseIsDeduplicatedByKey(t *testing.T) {
	db, p, api := setup(t)
	api.LoseResponseNext = 1
	approve(t, db, p.ID, proposals.ApproveOptions{})
	drain(t, db, api, 0)
	expectDelivered(t, api, 1)
	if s := status(t, db, p.ID); s != proposals.Done {
		t.Fatalf("状态是 %s", s)
	}
}

// 拦：失败的提案卡死，人无法重新处理
func TestFailedCanBeApprovedAgain(t *testing.T) {
	db, p, api := setup(t)
	api.FailNext = 5
	approve(t, db, p.ID, proposals.ApproveOptions{})
	if r := drain(t, db, api, 2); r != (outbox.Report{Sent: 0, Failed: 1}) {
		t.Fatalf("得到 %+v", r)
	}
	if s := status(t, db, p.ID); s != proposals.Failed {
		t.Fatalf("状态是 %s", s)
	}
	api.FailNext = 0
	approve(t, db, p.ID, proposals.ApproveOptions{})
	drain(t, db, api, 0)
	expectDelivered(t, api, 1)
}

// 拦：重启后自动重发"可能已经发过"的消息，或者提案永远卡在 executing
func TestCrashWhileSendingRecoversWithoutDuplicate(t *testing.T) {
	db, p, api := setup(t)
	approve(t, db, p.ID, proposals.ApproveOptions{})
	// 模拟：对方已经收到，但我们还没来得及把状态写成 done 进程就退出了
	var key string
	if err := db.QueryRowContext(ctx, "SELECT idempotency_key FROM outbox").Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Send(ctx, outbox.Message{IdempotencyKey: key, Target: p.Target, Body: p.Body}); err != nil {
		t.Fatal(err)
	}
	if err := proposals.Transition(ctx, db, p.ID, []proposals.Status{proposals.Approved}, proposals.Executing, proposals.Fields{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n, err := proposals.RecoverInterrupted(ctx, db, time.Now()); err != nil || n != 1 {
		t.Fatalf("恢复了 %d 条，%v", n, err)
	}
	if s := status(t, db, p.ID); s != proposals.Pending {
		t.Fatalf("状态是 %s", s)
	}
	approve(t, db, p.ID, proposals.ApproveOptions{})
	drain(t, db, api, 0)
	expectDelivered(t, api, 1)
}

// 拦：状态机允许了不该有的箭头
func TestRejectedCannotBeApproved(t *testing.T) {
	db, p, _ := setup(t)
	if err := proposals.Reject(ctx, db, p.ID, "语气太随意", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := proposals.Approve(ctx, db, p.ID, proposals.ApproveOptions{}, time.Now()); !errors.Is(err, proposals.ErrConflict) {
		t.Fatalf("应该冲突，得到 %v", err)
	}
}

var at10 = time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)

func autoFor(target string) policy.Policy {
	p := policy.Default()
	p.Modes[target] = policy.Auto
	return p
}

func decide(t *testing.T, db *sql.DB, p policy.Policy, c policy.Candidate) policy.Decision {
	t.Helper()
	d, err := policy.Decide(ctx, db, p, c, at10)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// 拦：策略在没有显式授权时自动放行
func TestPolicyDefaultsToHumanApproval(t *testing.T) {
	db, _, _ := setup(t)
	d := decide(t, db, policy.Default(), policy.Candidate{Target: "同事乙", Body: "好的", Confidence: 0.99})
	if d.Action != policy.ActionPending {
		t.Fatalf("得到 %+v", d)
	}
}

// 拦：护栏被绕过——原文里的敏感词没查
func TestPolicyDenyKeywordFallsBackToHuman(t *testing.T) {
	db, _, _ := setup(t)
	d := decide(t, db, autoFor("同事甲"), policy.Candidate{Target: "同事甲", Body: "好的", Confidence: 0.95, SourceText: "合同今天能签吗"})
	if d.Action != policy.ActionPending || !strings.Contains(strings.Join(d.Reasons, ","), "合同") {
		t.Fatalf("得到 %+v", d)
	}
}

// 拦：护栏被绕过——自动发送没有频率上限
func TestPolicyHourlyCapFallsBackToHuman(t *testing.T) {
	db, _, _ := setup(t)
	for i := range 3 {
		p, err := proposals.Create(ctx, db, proposals.Draft{Kind: "reply", Target: "同事甲", Body: "收到", Confidence: 0.95, SourceRef: fmt.Sprintf("s%d", i)}, at10)
		if err != nil {
			t.Fatal(err)
		}
		if err := proposals.Approve(ctx, db, p.ID, proposals.ApproveOptions{Auto: true}, at10); err != nil {
			t.Fatal(err)
		}
	}
	d := decide(t, db, autoFor("同事甲"), policy.Candidate{Target: "同事甲", Body: "收到", Confidence: 0.95})
	if d.Action != policy.ActionPending {
		t.Fatalf("得到 %+v", d)
	}
}
