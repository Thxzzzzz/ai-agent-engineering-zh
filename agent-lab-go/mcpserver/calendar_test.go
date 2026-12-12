package mcpserver_test

import (
	"strings"
	"testing"
	"time"

	"agentlab/mcpserver"
)

func freeSlots(t *testing.T, events []mcpserver.Event, q mcpserver.SlotQuery) []mcpserver.Slot {
	t.Helper()
	slots, err := mcpserver.FindFreeSlots(events, q)
	if err != nil {
		t.Fatal(err)
	}
	return slots
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// 拦：空档计算把会议时间也当成空闲（区间重叠判断写反）
func TestFreeSlotsDoNotOverlapEvents(t *testing.T) {
	slots := freeSlots(t, mcpserver.SampleEvents, mcpserver.SlotQuery{From: "2026-12-01T00:00:00Z", To: "2026-12-02T00:00:00Z", DurationMinutes: 60, Limit: 10})
	for _, s := range slots {
		for _, e := range mcpserver.SampleEvents {
			if at(t, s.Start).Before(at(t, e.End)) && at(t, e.Start).Before(at(t, s.End)) {
				t.Fatalf("空档 %v 与会议 %s 重叠", s, e.Title)
			}
		}
	}
	want := mcpserver.Slot{Start: "2026-12-01T10:00:00.000Z", End: "2026-12-01T11:00:00.000Z"}
	if len(slots) == 0 || slots[0] != want {
		t.Fatalf("第一个空档是 %v，期望 %v", slots, want)
	}
}

// 拦：忘了限制在工作时间内，或把下班前不足时长的零头也算进去
func TestFreeSlotsStayInWorkingHours(t *testing.T) {
	slots := freeSlots(t, mcpserver.SampleEvents, mcpserver.SlotQuery{From: "2026-12-01T00:00:00Z", To: "2026-12-02T00:00:00Z", DurationMinutes: 120, Limit: 10})
	if len(slots) == 0 {
		t.Fatal("一整天都没有两小时的空档")
	}
	for _, s := range slots {
		if at(t, s.Start).Hour() < 9 || at(t, s.End).After(at(t, "2026-12-01T18:00:00Z")) {
			t.Fatalf("空档 %v 超出工作时间", s)
		}
	}
}

// 拦：周末也排会
func TestFreeSlotsSkipWeekends(t *testing.T) {
	// 2026-12-05、06 是周六、周日
	slots := freeSlots(t, nil, mcpserver.SlotQuery{From: "2026-12-05T00:00:00Z", To: "2026-12-07T00:00:00Z", DurationMinutes: 30, Limit: 5})
	if len(slots) != 0 {
		t.Fatalf("周末排出了空档：%v", slots)
	}
}

// 拦：时间范围反了也照常返回，模型得不到可修正的错误
func TestInvalidRangeGivesActionableError(t *testing.T) {
	_, err := mcpserver.ListEvents(mcpserver.SampleEvents, "2026-12-02T00:00:00Z", "2026-12-01T00:00:00Z", nil)
	if err == nil || !strings.Contains(err.Error(), "from 必须早于 to") {
		t.Fatalf("错误是 %v", err)
	}
}
