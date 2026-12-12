// Package mcpserver 是 P5 的日程 MCP 服务。本文件是日程数据与查询逻辑，与 MCP 无关，单独可测。
package mcpserver

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// 时间在线上一律是 ISO 8601 字符串（UTC）；只在计算时解析成 time.Time。
type Event struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Start     string   `json:"start"`
	End       string   `json:"end"`
	Attendees []string `json:"attendees"`
}

type Slot struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

var SampleEvents = []Event{
	{ID: "e1", Title: "周会", Start: "2026-12-01T09:00:00Z", End: "2026-12-01T10:00:00Z", Attendees: []string{"me", "alice", "bob"}},
	{ID: "e2", Title: "月报评审", Start: "2026-12-01T14:00:00Z", End: "2026-12-01T15:30:00Z", Attendees: []string{"me", "carol"}},
	{ID: "e3", Title: "客户电话", Start: "2026-12-02T10:30:00Z", End: "2026-12-02T11:00:00Z", Attendees: []string{"me"}},
}

type Hours struct {
	Start        string `json:"start"`
	End          string `json:"end"`
	Timezone     string `json:"timezone"`
	WeekdaysOnly bool   `json:"weekdaysOnly"`
}

var WorkingHours = Hours{Start: "09:00", End: "18:00", Timezone: "UTC", WeekdaysOnly: true}

// isoMillis 与 JS 的 toISOString 同格式：毫秒精度、UTC、以 Z 结尾。
const isoMillis = "2006-01-02T15:04:05.000Z"

func clockOf(hhmm string) time.Duration {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		panic("工作时间配置写错了：" + hhmm)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
}

func parseRange(from, to string) (time.Time, time.Time, error) {
	a, errA := time.Parse(time.RFC3339, from)
	b, errB := time.Parse(time.RFC3339, to)
	if errA != nil || errB != nil {
		return a, b, errors.New("时间格式无效，请使用 ISO 8601，例如 2026-12-01T09:00:00Z")
	}
	if !a.Before(b) {
		return a, b, errors.New("from 必须早于 to")
	}
	if b.Sub(a) > 31*24*time.Hour {
		return a, b, errors.New("查询范围不能超过 31 天，请缩小范围")
	}
	return a.UTC(), b.UTC(), nil
}

func span(e Event) (time.Time, time.Time) {
	s, _ := time.Parse(time.RFC3339, e.Start)
	t, _ := time.Parse(time.RFC3339, e.End)
	return s, t
}

// ListEvents 列出与 [from, to) 有交集的日程；keyword 为 nil 表示不过滤。结果永远不是 nil。
func ListEvents(events []Event, from, to string, keyword *string) ([]Event, error) {
	a, b, err := parseRange(from, to)
	if err != nil {
		return nil, err
	}
	out := []Event{}
	for _, e := range events {
		s, t := span(e)
		if t.After(a) && s.Before(b) && (keyword == nil || strings.Contains(e.Title, *keyword)) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(x, y Event) int {
		sx, _ := span(x)
		sy, _ := span(y)
		return sx.Compare(sy)
	})
	return out, nil
}

type SlotQuery struct {
	From            string
	To              string
	DurationMinutes int
	Limit           int
}

// FindFreeSlots 在工作时间内找出能容纳 DurationMinutes 的空档，每个空档只给最早的一个时段。结果永远不是 nil。
func FindFreeSlots(events []Event, q SlotQuery) ([]Slot, error) {
	from, to, err := parseRange(q.From, q.To)
	if err != nil {
		return nil, err
	}
	need := time.Duration(q.DurationMinutes) * time.Minute
	type interval struct{ s, e time.Time }
	var busy []interval
	for _, ev := range events {
		s, e := span(ev)
		if e.After(from) && s.Before(to) {
			busy = append(busy, interval{s, e})
		}
	}
	slices.SortFunc(busy, func(x, y interval) int { return x.s.Compare(y.s) })

	slots := []Slot{}
	push := func(start time.Time) {
		slots = append(slots, Slot{Start: start.Format(isoMillis), End: start.Add(need).Format(isoMillis)})
	}
	for day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC); day.Before(to) && len(slots) < q.Limit; day = day.AddDate(0, 0, 1) {
		if wd := day.Weekday(); WorkingHours.WeekdaysOnly && (wd == time.Saturday || wd == time.Sunday) {
			continue
		}
		cursor := later(from, day.Add(clockOf(WorkingHours.Start)))
		dayEnd := earlier(to, day.Add(clockOf(WorkingHours.End)))
		for _, b := range busy {
			if !b.e.After(cursor) || !b.s.Before(dayEnd) {
				continue
			}
			if b.s.Sub(cursor) >= need {
				push(cursor)
			}
			cursor = later(cursor, b.e)
		}
		if dayEnd.Sub(cursor) >= need {
			push(cursor)
		}
	}
	return slots[:min(len(slots), q.Limit)], nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
