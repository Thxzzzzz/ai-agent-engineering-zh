package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agentlab/schema"
)

// stdio 传输下 stdout 专用于协议消息：日志一律写 stderr，否则客户端会解析失败。
var logger = log.New(os.Stderr, "[calendar] ", 0)

type listEventsInput struct {
	From    string  `json:"from" jsonschema:"ISO 8601 UTC 时间，例如 2026-12-01T09:00:00Z"`
	To      string  `json:"to" jsonschema:"ISO 8601 UTC 时间，例如 2026-12-01T09:00:00Z"`
	Keyword *string `json:"keyword" jsonschema:"标题关键词；不过滤时传 null"`
}

type listEventsOutput struct {
	Events []Event `json:"events"`
}

type findFreeSlotsInput struct {
	From            string `json:"from" jsonschema:"ISO 8601 UTC 时间，例如 2026-12-01T09:00:00Z"`
	To              string `json:"to" jsonschema:"ISO 8601 UTC 时间，例如 2026-12-01T09:00:00Z"`
	DurationMinutes int    `json:"durationMinutes" jsonschema:"会议时长，15–240 分钟"`
	Limit           int    `json:"limit" jsonschema:"最多返回几个时段，1–10"`
}

type findFreeSlotsOutput struct {
	Slots []Slot `json:"slots"`
}

type createDraftInput struct {
	Title     string   `json:"title"`
	Start     string   `json:"start" jsonschema:"ISO 8601 UTC 时间，例如 2026-12-01T09:00:00Z"`
	End       string   `json:"end" jsonschema:"ISO 8601 UTC 时间，例如 2026-12-01T09:00:00Z"`
	Attendees []string `json:"attendees"`
	Agenda    *string  `json:"agenda"`
}

type Draft struct {
	ID        string   `json:"id"`
	Status    string   `json:"status"` // 恒为 draft
	Title     string   `json:"title"`
	Start     string   `json:"start"`
	End       string   `json:"end"`
	Attendees []string `json:"attendees"`
	Agenda    *string  `json:"agenda"`
}

type createDraftOutput struct {
	Draft Draft `json:"draft"`
}

// inputSchema 从 Go 类型推导 JSON Schema（与 agent-lab 其他地方同一套规则），Go 类型表达不了的约束在 edit 里补。
// SDK 收到调用时先按它校验参数，不合格直接返回 invalid params 错误，处理函数根本不会执行。
func inputSchema[T any](edit func(s *jsonschema.Schema)) map[string]any {
	return schema.For[T](func(s *jsonschema.Schema) {
		for _, name := range []string{"from", "to", "start", "end"} {
			if p, ok := s.Properties[name]; ok {
				p.Format = "date-time"
			}
		}
		if edit != nil {
			edit(s)
		}
	}).JSON()
}

func between(s *jsonschema.Schema, lo, hi float64) {
	s.Minimum, s.Maximum = jsonschema.Ptr(lo), jsonschema.Ptr(hi)
}

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: jsonschema.Ptr(false)}

// New 构造日程 MCP 服务：3 个工具 + 1 个资源。两个只读工具；起草工具只产出草稿，不写日历——这就是最小权限。
func New() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "calendar", Version: "0.1.0"}, nil)

	mcp.AddTool(s, &mcp.Tool{
		Name:         "list_events",
		Title:        "列出日程",
		Description:  `列出时间范围内的日程（最多 31 天），可按标题关键词过滤。用于回答"某天有什么会""某个会在什么时候"。只读。`,
		InputSchema:  inputSchema[listEventsInput](nil),
		OutputSchema: schema.For[listEventsOutput](nil).JSON(),
		Annotations:  readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listEventsInput) (*mcp.CallToolResult, listEventsOutput, error) {
		events, err := ListEvents(SampleEvents, in.From, in.To, in.Keyword)
		if err != nil {
			return nil, listEventsOutput{}, err // 普通错误由 SDK 包成 isError 的结果，模型能看到并修正
		}
		text := "这段时间没有日程。"
		if len(events) > 0 {
			lines := make([]string, len(events))
			for i, e := range events {
				lines[i] = fmt.Sprintf("%s ~ %s %s（%d 人）", e.Start, e.End, e.Title, len(e.Attendees))
			}
			text = strings.Join(lines, "\n")
		}
		return textResult(text), listEventsOutput{Events: events}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "find_free_slots",
		Title:       "查找空闲时段",
		Description: "在工作日 09:00–18:00（UTC）内查找能容纳指定时长的空闲时段，按时间先后返回。用于安排会议前找时间。只读。",
		InputSchema: inputSchema[findFreeSlotsInput](func(s *jsonschema.Schema) {
			between(s.Properties["durationMinutes"], 15, 240)
			between(s.Properties["limit"], 1, 10)
		}),
		OutputSchema: schema.For[findFreeSlotsOutput](nil).JSON(),
		Annotations:  readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in findFreeSlotsInput) (*mcp.CallToolResult, findFreeSlotsOutput, error) {
		slots, err := FindFreeSlots(SampleEvents, SlotQuery(in))
		if err != nil {
			return nil, findFreeSlotsOutput{}, err
		}
		text := "没有符合条件的空闲时段。可以放宽时间范围或缩短时长。"
		if len(slots) > 0 {
			lines := make([]string, len(slots))
			for i, sl := range slots {
				lines[i] = fmt.Sprintf("%d. %s ~ %s", i+1, sl.Start, sl.End)
			}
			text = strings.Join(lines, "\n")
		}
		return textResult(text), findFreeSlotsOutput{Slots: slots}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "create_event_draft",
		Title:       "起草会议邀请",
		Description: "生成一份会议邀请草稿，供用户确认。不会写入日历、不会通知任何人；真正创建需要用户在应用里批准。",
		InputSchema: inputSchema[createDraftInput](func(s *jsonschema.Schema) {
			s.Properties["title"].MinLength, s.Properties["title"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(80)
			s.Properties["attendees"].MaxItems = jsonschema.Ptr(20)
			s.Properties["agenda"].MaxLength = jsonschema.Ptr(500)
		}),
		OutputSchema: schema.For[createDraftOutput](func(s *jsonschema.Schema) {
			s.Properties["draft"].Properties["status"].Enum = []any{"draft"}
		}).JSON(),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: jsonschema.Ptr(false)},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in createDraftInput) (*mcp.CallToolResult, createDraftOutput, error) {
		start, errS := time.Parse(time.RFC3339, in.Start)
		end, errE := time.Parse(time.RFC3339, in.End)
		if errS != nil || errE != nil {
			return nil, createDraftOutput{}, errors.New("时间格式无效，请使用 ISO 8601，例如 2026-12-01T09:00:00Z")
		}
		if !start.Before(end) {
			return nil, createDraftOutput{}, errors.New("start 必须早于 end")
		}
		draft := Draft{ID: "draft-" + strings.ToLower(rand.Text()), Status: "draft", Title: in.Title, Start: in.Start, End: in.End,
			Attendees: in.Attendees, Agenda: in.Agenda}
		logger.Println("生成草稿", draft.ID)
		text := fmt.Sprintf("已生成草稿 %s（未写入日历）：%s %s ~ %s", draft.ID, in.Title, in.Start, in.End)
		return textResult(text), createDraftOutput{Draft: draft}, nil
	})

	s.AddResource(&mcp.Resource{
		Name:     "working-hours",
		Title:    "工作时间规则",
		URI:      "calendar://policy/working-hours",
		MIMEType: "application/json",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		raw, err := json.Marshal(WorkingHours)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/json", Text: string(raw)}}}, nil
	})
	return s
}

// textResult 给人（和模型）读的文字；机读的 structuredContent 由 SDK 从处理函数返回的 Out 值填上。
func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// Serve 在 stdin/stdout 上运行服务，直到客户端断开或 ctx 取消。
func Serve(ctx context.Context) error {
	logger.Println("已就绪")
	return New().Run(ctx, &mcp.StdioTransport{})
}
