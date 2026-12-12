package evals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"

	"agentlab/agent"
	"agentlab/model"
	"agentlab/prompts"
	"agentlab/schema"
	"agentlab/tools"
	"agentlab/triage"
)

// EvalToday 固定"今天"，避免日期不同导致同一任务的期限判断漂移。
const EvalToday = "2026-11-30"

// TriageTarget 是 P2 的分诊管线：输入是一张工单，输出是分诊结果加上路由。
// 提示词只加载一次，版本写进轨迹。
func TriageTarget(m model.Model) Target {
	load := sync.OnceValues(func() (prompts.Prompt, error) { return prompts.Load("triage") })
	return func(ctx context.Context, input json.RawMessage) (TargetRun, error) {
		p, err := load()
		if err != nil {
			return TargetRun{}, err
		}
		var t triage.Ticket
		if err := json.Unmarshal(input, &t); err != nil {
			return TargetRun{}, fmt.Errorf("分诊任务的输入不是工单：%w", err)
		}
		r, err := triage.AnalyzeTicket(ctx, m, t, p, EvalToday)
		if err != nil {
			return TargetRun{}, err
		}
		if !r.OK {
			return TargetRun{}, errors.New(r.Err) // 结构化输出失败：记为这次试验出错
		}
		// 输出 = 分诊结果的字段 + route，断言里写 category、route.queue 这样的路径
		output, err := plain(r.Analysis)
		if err != nil {
			return TargetRun{}, err
		}
		output.(map[string]any)["route"] = map[string]any{"queue": r.Route.Queue, "action": r.Route.Action}
		b, _ := json.Marshal(output)
		return TargetRun{Output: output, Transcript: fmt.Sprintf("prompt=%s attempts=%d\n%s", r.Prompt, r.Attempts, b)}, nil
	}
}

type Todo struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

// TodoEnv 是 P1 agent 的被测环境：每次试验都新建一份待办清单，试验之间互不影响（干净环境）。
// 评的是最终状态（清单里有什么）和回答，而不是它调用工具的路径。
type TodoEnv struct {
	Tools  []tools.Tool
	todos  []Todo
	nextID int
}

type addTodoArgs struct {
	Title string `json:"title" jsonschema:"待办标题"`
}

type completeTodoArgs struct {
	ID int `json:"id"`
}

var addTodoSchema = schema.For[addTodoArgs](func(s *jsonschema.Schema) {
	s.Properties["title"].MinLength = jsonschema.Ptr(1)
	s.Properties["title"].MaxLength = jsonschema.Ptr(50)
})

func NewTodoEnv(seed []string) *TodoEnv {
	env := &TodoEnv{nextID: len(seed) + 1}
	for i, title := range seed {
		env.todos = append(env.todos, Todo{ID: i + 1, Title: title})
	}
	env.Tools = []tools.Tool{
		tools.New("list_todos", "列出全部待办，返回 JSON 数组。",
			func(context.Context, struct{}) (string, error) {
				b, err := json.Marshal(env.State())
				return string(b), err
			}),
		tools.NewWithSchema("add_todo", "新增一条待办。标题不超过 50 字；已存在同名待办时返回错误。", addTodoSchema,
			func(_ context.Context, a addTodoArgs) (string, error) {
				title := strings.TrimSpace(a.Title)
				if title == "" {
					return "", errors.New("标题不能为空")
				}
				if slices.ContainsFunc(env.todos, func(t Todo) bool { return t.Title == title }) {
					return "", fmt.Errorf("已存在同名待办：%s", title)
				}
				env.todos = append(env.todos, Todo{ID: env.nextID, Title: title})
				env.nextID++
				return fmt.Sprintf("已添加 #%d", env.nextID-1), nil
			}),
		tools.New("complete_todo", "把指定 id 的待办标记为完成。",
			func(_ context.Context, a completeTodoArgs) (string, error) {
				i := slices.IndexFunc(env.todos, func(t Todo) bool { return t.ID == a.ID })
				if i < 0 {
					return "", errors.New("没有这个 id 的待办，请先 list_todos")
				}
				env.todos[i].Done = true
				return fmt.Sprintf("已完成 #%d", a.ID), nil
			}),
	}
	return env
}

// State 返回清单的副本，调用方改它不会影响环境。
func (e *TodoEnv) State() []Todo {
	return append([]Todo{}, e.todos...)
}

func AgentTarget(m model.Model) Target {
	return func(ctx context.Context, input json.RawMessage) (TargetRun, error) {
		var in struct {
			Prompt string   `json:"prompt"`
			Seed   []string `json:"seed"`
		}
		if err := json.Unmarshal(input, &in); err != nil {
			return TargetRun{}, fmt.Errorf("agent 任务的输入不对：%w", err)
		}
		env := NewTodoEnv(in.Seed)
		result, err := agent.Run(ctx, in.Prompt, agent.Options{Model: m, Tools: env.Tools, System: "你是待办助手，只能通过工具读写待办。", MaxSteps: 8})
		if err != nil {
			return TargetRun{}, err
		}
		lines := make([]string, 0, len(result.Messages))
		for _, msg := range result.Messages {
			switch {
			case msg.Role == model.RoleAssistant:
				calls, _ := json.Marshal(msg.ToolCalls)
				lines = append(lines, fmt.Sprintf("assistant: %s %s", msg.Content, calls))
			case msg.Role == model.RoleTool && msg.IsError:
				lines = append(lines, "tool(错误): "+msg.Content)
			default:
				lines = append(lines, fmt.Sprintf("%s: %s", msg.Role, msg.Content))
			}
		}
		output := map[string]any{"answer": result.Text, "todos": env.State()}
		return TargetRun{Output: output, Transcript: strings.Join(lines, "\n")}, nil
	}
}
