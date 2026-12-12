// Package triage 是 P2 的工单分诊管线：模型判断工单是什么，代码决定分到哪、下一步做什么。
package triage

import (
	"github.com/google/jsonschema-go/jsonschema"

	"agentlab/schema"
)

// Ticket 是送进模型的原始工单。Channel 取 email / chat / form。
type Ticket struct {
	ID         string `json:"id"`
	From       string `json:"from"`
	Channel    string `json:"channel"`
	Subject    string `json:"subject"`
	Body       string `json:"body"`
	ReceivedAt string `json:"receivedAt"`
}

type (
	Category string
	Urgency  string
	Owner    string
)

const (
	CategoryBug      Category = "bug"
	CategoryRequest  Category = "request"
	CategoryQuestion Category = "question"
	CategoryAccess   Category = "access"
	CategoryOther    Category = "other"

	UrgencyLow      Urgency = "low"
	UrgencyNormal   Urgency = "normal"
	UrgencyHigh     Urgency = "high"
	UrgencyCritical Urgency = "critical"

	OwnerMe        Owner = "me"
	OwnerRequester Owner = "requester"
	OwnerUnknown   Owner = "unknown"
)

// TicketAnalysis 是给模型填的结构。字段全部必填、不允许多余字段；"可以没有"用指针（null），兼容各家 strict 模式。
// jsonschema 标签是字段说明，会进 JSON Schema 发给模型，相当于写在合同里的条款。
type TicketAnalysis struct {
	Summary     string   `json:"summary" jsonschema:"一句话摘要，不超过 60 字"`
	Category    Category `json:"category" jsonschema:"故障 / 需求 / 咨询 / 权限申请 / 其他"`
	Urgency     Urgency  `json:"urgency" jsonschema:"critical 仅用于影响多人且无法绕过的问题"`
	NeedsReply  bool     `json:"needs_reply" jsonschema:"对方是否在等我们答复"`
	Todos       []Todo   `json:"todos"`
	MissingInfo []string `json:"missing_info" jsonschema:"推进这件事还缺的信息，每条写成可以直接发出去的问题；不缺就是空数组"`
	ReplyDraft  *string  `json:"reply_draft" jsonschema:"needs_reply 为 true 时的回复草稿；否则为 null"`
	Confidence  float64  `json:"confidence" jsonschema:"你对以上判断整体的把握，0 到 1"`
}

type Todo struct {
	Title string  `json:"title" jsonschema:"动词开头的一句话"`
	Owner Owner   `json:"owner"`
	Due   *string `json:"due" jsonschema:"YYYY-MM-DD；原文没提到期限就是 null，不要猜"`
}

// AnalysisSchema 由上面的 struct 推导，再补上 Go 类型表达不了的约束：枚举和取值范围。
var AnalysisSchema = schema.For[TicketAnalysis](func(s *jsonschema.Schema) {
	s.Properties["category"].Enum = enum(CategoryBug, CategoryRequest, CategoryQuestion, CategoryAccess, CategoryOther)
	s.Properties["urgency"].Enum = enum(UrgencyLow, UrgencyNormal, UrgencyHigh, UrgencyCritical)
	s.Properties["todos"].Items.Properties["owner"].Enum = enum(OwnerMe, OwnerRequester, OwnerUnknown)
	s.Properties["confidence"].Minimum = jsonschema.Ptr(0.0)
	s.Properties["confidence"].Maximum = jsonschema.Ptr(1.0)
})

func enum[T ~string](values ...T) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}
