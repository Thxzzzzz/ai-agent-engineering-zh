package mcpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agentlab/mcpclient"
	"agentlab/mcpserver"
	"agentlab/tools"
)

var ctx = context.Background()

// serve 在内存传输上起一个日程服务，返回给客户端用的那一端。不起子进程、不访问网络。
func serve(t *testing.T) mcp.Transport {
	t.Helper()
	clientSide, serverSide := mcp.NewInMemoryTransports()
	ss, err := mcpserver.New().Connect(ctx, serverSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return clientSide
}

// currentPins 现场算出当前定义的哈希，模拟"已审阅并批准"。
func currentPins(t *testing.T) map[string]string {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, serve(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	pins := map[string]string{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if pins[tool.Name], err = mcpclient.HashToolDefinition(tool); err != nil {
			t.Fatal(err)
		}
	}
	return pins
}

func connect(t *testing.T, allow ...string) *mcpclient.Conn {
	t.Helper()
	conn, err := mcpclient.Connect(ctx, mcpclient.ServerConfig{Name: "calendar", AllowTools: allow, Pins: currentPins(t)}, serve(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func call(t *testing.T, tool tools.Tool, args any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Call(ctx, raw)
}

// 拦：允许列表失效，server 的全部工具都暴露给了模型；或忘了加命名空间
func TestOnlyAllowedToolsWithPrefix(t *testing.T) {
	conn := connect(t, "list_events")
	if len(conn.Tools) != 1 || conn.Tools[0].Spec().Name != "calendar__list_events" {
		var names []string
		for _, tool := range conn.Tools {
			names = append(names, tool.Spec().Name)
		}
		t.Fatalf("暴露的工具是 %v", names)
	}
}

// 拦：工具描述被改（投毒或悄悄升级）后客户端照用不误
func TestPinMismatchRefusesConnection(t *testing.T) {
	bad := maps.Clone(currentPins(t))
	bad["list_events"] = "deadbeef"
	_, err := mcpclient.Connect(ctx, mcpclient.ServerConfig{Name: "calendar", AllowTools: []string{"list_events"}, Pins: bad}, serve(t))
	var pinErr *mcpclient.PinError
	if !errors.As(err, &pinErr) {
		t.Fatalf("应该返回 PinError，得到 %v", err)
	}
}

// 拦：参数不合法时整个循环崩掉或连接断开，模型拿不到可修正的错误；
// 或者 server 的 schema 校验失败没被识别成"参数不合法"
func TestInvalidArgsReturnErrorAndKeepConnection(t *testing.T) {
	slots := connect(t, "find_free_slots").Tools[0]
	if _, err := call(t, slots, map[string]any{"from": "明天", "to": "后天", "durationMinutes": 30, "limit": 3}); err == nil {
		t.Fatal("时间格式不对却没有报错")
	}
	_, err := call(t, slots, map[string]any{"from": "2026-12-01T00:00:00Z", "to": "2026-12-02T00:00:00Z", "durationMinutes": 5, "limit": 3})
	var argsErr *tools.ArgsError
	if !errors.As(err, &argsErr) {
		t.Fatalf("时长低于下限应该是 ArgsError，得到 %v", err)
	}
	// 连接仍可用
	ok, err := call(t, slots, map[string]any{"from": "2026-12-01T00:00:00Z", "to": "2026-12-02T00:00:00Z", "durationMinutes": 30, "limit": 1})
	if err != nil || !strings.Contains(ok, "2026-12-01T10:00:00.000Z") {
		t.Fatalf("出错之后再调用得到 %q，错误 %v", ok, err)
	}
}

// 拦：起草工具实际改了数据（最小权限被破坏）
func TestCreateDraftDoesNotChangeCalendar(t *testing.T) {
	conn := connect(t, "list_events", "create_event_draft")
	list, draft := conn.Tools[0], conn.Tools[1]
	rng := map[string]any{"from": "2026-12-03T00:00:00Z", "to": "2026-12-04T00:00:00Z", "keyword": nil}
	before, err := call(t, list, rng)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, draft, map[string]any{"title": "对齐", "start": "2026-12-03T10:00:00Z", "end": "2026-12-03T10:30:00Z", "attendees": []string{"alice"}, "agenda": nil}); err != nil {
		t.Fatal(err)
	}
	after, err := call(t, list, rng)
	if err != nil || after != before {
		t.Fatalf("起草前 %q，起草后 %q（错误 %v）", before, after, err)
	}
}

// 拦：大结果原样塞进上下文
func TestLongResultIsTruncatedWithHint(t *testing.T) {
	out := mcpclient.TruncateResult(strings.Repeat("x", 10_000), 100)
	if utf8.RuneCountInString(out) >= 200 || !strings.Contains(out, "缩小") {
		t.Fatalf("截断结果是 %q", out)
	}
}
