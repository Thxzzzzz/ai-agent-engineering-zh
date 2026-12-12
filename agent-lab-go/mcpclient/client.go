// Package mcpclient 连接 MCP 服务，把它的工具带着防护转成 agent-lab 的 tools.Tool：
// 允许列表、定义锁定（哈希）、命名空间前缀、描述限长、结果截断。
package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agentlab/model"
	"agentlab/tools"
)

type ServerConfig struct {
	Name       string            // 命名空间前缀，只允许小写字母、数字和连字符
	AllowTools []string          // 允许暴露给模型的工具（server 端原名）
	Pins       map[string]string // 工具原名 → 已批准的定义哈希
}

const (
	MaxResultChars      = 6000
	MaxDescriptionChars = 1024
)

// PinError 表示工具定义与已批准的不一致：描述被投毒，或 server 悄悄升级了。用 errors.As 判断。
type PinError struct {
	Server, Tool, Expected, Actual string
}

func (e *PinError) Error() string {
	expected := e.Expected
	if expected == "" {
		expected = "未登记"
	}
	return fmt.Sprintf("工具 %s/%s 的定义与已批准的不一致（期望 %s，实际 %s）。"+
		"请审阅新的描述与 schema，确认无误后运行 go run ./cmd/mcp --pin 更新 mcp-lock.json。", e.Server, e.Tool, expected, e.Actual)
}

// HashToolDefinition 对名字、描述、输入 schema 取哈希。json.Marshal 会给 map 的键排序，同一份定义总得到同一个哈希。
func HashToolDefinition(t *mcp.Tool) (string, error) {
	canonical, err := json.Marshal(struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema any    `json:"inputSchema"`
	}{t.Name, t.Description, t.InputSchema})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// TruncateResult 截断过长的结果，并告诉模型怎样拿到更小的结果，而不是把大结果原样塞进上下文。
func TruncateResult(text string, max int) string {
	n := utf8.RuneCountInString(text)
	if n <= max {
		return text
	}
	return fmt.Sprintf("%s\n…[结果已截断：原文 %d 字，只显示前 %d 字。请缩小时间范围或加关键词后重试]", string([]rune(text)[:max]), n, max)
}

// ResultToText 把 MCP 的调用结果转成给模型看的文字：文本块原样拼接，其他类型的块只留一个占位。
func ResultToText(res *mcp.CallToolResult) (text string, isError bool) {
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		raw, _ := c.MarshalJSON()
		_ = json.Unmarshal(raw, &head)
		parts = append(parts, fmt.Sprintf("[%s 内容已省略]", head.Type))
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		raw, _ := json.Marshal(res.StructuredContent)
		parts = append(parts, string(raw))
	}
	return TruncateResult(strings.Join(parts, "\n"), MaxResultChars), res.IsError
}

// Conn 是一个 MCP 服务的连接，以及从它那里拿到、已经过滤和核对过的工具。
type Conn struct {
	Tools   []tools.Tool
	session *mcp.ClientSession
}

func (c *Conn) Close() error { return c.session.Close() }

// 子进程只拿到这几个环境变量：exec.Cmd 默认会继承全部环境变量，密钥也会一起给到第三方 server。
var safeEnv = []string{"HOME", "LOGNAME", "PATH", "SHELL", "TERM", "USER"}

// Command 构造以子进程方式启动 server 的 stdio 传输。server 的 stderr（日志）接到本进程的 stderr。
func Command(name string, args ...string) *mcp.CommandTransport {
	cmd := exec.Command(name, args...)
	cmd.Env = []string{}
	for _, k := range safeEnv {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Stderr = os.Stderr
	return &mcp.CommandTransport{Command: cmd}
}

var serverName = regexp.MustCompile(`^[a-z0-9-]+$`)

// Connect 连接 server、发现工具，只留下允许列表里且定义哈希与已批准一致的工具。任何一项不满足就断开并报错。
func Connect(ctx context.Context, cfg ServerConfig, transport mcp.Transport) (*Conn, error) {
	if !serverName.MatchString(cfg.Name) {
		return nil, fmt.Errorf("MCP 服务名只能用小写字母、数字和连字符：%s", cfg.Name)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "agent-lab", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, err
	}
	conn, err := discover(ctx, cfg, session)
	if err != nil {
		session.Close()
		return nil, err
	}
	return conn, nil
}

func discover(ctx context.Context, cfg ServerConfig, session *mcp.ClientSession) (*Conn, error) {
	discovered := map[string]*mcp.Tool{}
	for t, err := range session.Tools(ctx, nil) { // 迭代器自动按 nextCursor 翻页
		if err != nil {
			return nil, err
		}
		discovered[t.Name] = t
	}
	conn := &Conn{session: session}
	for _, name := range cfg.AllowTools {
		def, ok := discovered[name]
		if !ok {
			return nil, fmt.Errorf("MCP 服务 %s 没有提供允许列表中的工具 %s", cfg.Name, name)
		}
		actual, err := HashToolDefinition(def)
		if err != nil {
			return nil, err
		}
		if cfg.Pins[name] != actual {
			return nil, &PinError{Server: cfg.Name, Tool: name, Expected: cfg.Pins[name], Actual: actual}
		}
		inputSchema, ok := def.InputSchema.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("工具 %s/%s 的输入 schema 不是 JSON 对象", cfg.Name, name)
		}
		conn.Tools = append(conn.Tools, &mcpTool{server: cfg.Name, def: def, inputSchema: inputSchema, session: session})
	}
	return conn, nil
}

// mcpTool 直接实现 tools.Tool：schema 用 server 给的，参数细节由 server 按它校验。
type mcpTool struct {
	server      string
	def         *mcp.Tool
	inputSchema map[string]any
	session     *mcp.ClientSession
}

func (t *mcpTool) Spec() model.ToolSpec {
	description := t.def.Description
	if utf8.RuneCountInString(description) > MaxDescriptionChars {
		description = string([]rune(description)[:MaxDescriptionChars])
	}
	return model.ToolSpec{
		Name:        t.server + "__" + t.def.Name,
		Description: fmt.Sprintf("[来自 MCP 服务 %s] %s", t.server, description),
		InputSchema: t.inputSchema,
	}
}

// Call 交给 P1 的循环：返回 *tools.ArgsError = 参数不合法；返回其他错误 = 执行出错。两种都会以 isError 回灌，模型可以据此修正。
func (t *mcpTool) Call(ctx context.Context, raw json.RawMessage) (string, error) {
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return "", &tools.ArgsError{Err: errors.New("参数必须是一个 JSON 对象")} // 本地只保证是一个对象
	}
	res, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: t.def.Name, Arguments: args})
	// Go SDK 的 server 在参数没通过 schema 校验时返回 invalid params 协议错误，连接本身不受影响
	var wire *jsonrpc.Error
	if errors.As(err, &wire) && wire.Code == jsonrpc.CodeInvalidParams {
		return "", &tools.ArgsError{Err: errors.New(wire.Message)}
	}
	if err != nil {
		return "", err
	}
	text, isError := ResultToText(res)
	if isError {
		return "", errors.New(text)
	}
	return text, nil
}
