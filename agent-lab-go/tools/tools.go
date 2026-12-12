// Package tools 定义工具接口与 P1 的三个工具。
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentlab/model"
	"agentlab/schema"
)

// Tool = 给模型看的名字和说明 + 参数 schema + 真正执行的代码。
// 自带 JSON Schema 的工具（例如来自 MCP 服务）直接实现这个接口即可。
type Tool interface {
	Spec() model.ToolSpec
	// Call 先校验参数再执行；参数不合法时返回 *ArgsError，工具不会被执行。
	Call(ctx context.Context, args json.RawMessage) (string, error)
}

// ArgsError 表示模型给的参数没通过校验。循环据此区分"参数不合法"和"执行出错"。
type ArgsError struct{ Err error }

func (e *ArgsError) Error() string { return e.Err.Error() }
func (e *ArgsError) Unwrap() error { return e.Err }

// New 定义一个工具：参数类型 A 推导出 JSON Schema，一份定义两种用途——发给模型看，执行前校验模型给的参数。
func New[A any](name, description string, run func(ctx context.Context, args A) (string, error)) Tool {
	return NewWithSchema(name, description, schema.For[A](nil), run)
}

// NewWithSchema 同 New，但用调用方给的 schema：Go 类型表达不了的约束（长度、取值范围）先用 schema.For 的 edit 补上。
func NewWithSchema[A any](name, description string, s *schema.Schema[A], run func(ctx context.Context, args A) (string, error)) Tool {
	return &typed[A]{name: name, description: description, schema: s, run: run}
}

type typed[A any] struct {
	name, description string
	schema            *schema.Schema[A]
	run               func(ctx context.Context, args A) (string, error)
}

func (t *typed[A]) Spec() model.ToolSpec {
	return model.ToolSpec{Name: t.name, Description: t.description, InputSchema: t.schema.JSON()}
}

func (t *typed[A]) Call(ctx context.Context, raw json.RawMessage) (string, error) {
	args, err := t.schema.Parse(raw)
	if err != nil {
		return "", &ArgsError{Err: err}
	}
	return t.run(ctx, args)
}

type GetTimeArgs struct {
	Timezone string `json:"timezone" jsonschema:"IANA 时区名，例如 Asia/Shanghai、Europe/London"`
}

var GetTime = New("get_time", `查询某个时区的当前日期和时间。需要知道"今天几号""现在几点"时调用。`,
	func(_ context.Context, a GetTimeArgs) (string, error) {
		// 时区写错时 LoadLocation 返回错误，由循环当成工具错误回灌给模型
		loc, err := time.LoadLocation(a.Timezone)
		if err != nil {
			return "", err
		}
		now := time.Now().In(loc)
		weekday := [...]string{"日", "一", "二", "三", "四", "五", "六"}[now.Weekday()]
		return now.Format("2006年1月2日") + " 星期" + weekday + now.Format(" 15:04:05 MST（UTC-07:00）"), nil
	})

type CalculatorArgs struct {
	Expression string `json:"expression" jsonschema:"例如 (1200 - 300) * 1.06 / 12"`
}

var Calculator = New("calculator", "计算四则运算表达式，支持 + - * / 和括号。涉及任何算术都用它，不要心算。",
	func(_ context.Context, a CalculatorArgs) (string, error) {
		v, err := Evaluate(a.Expression)
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	})

var tokenRe = regexp.MustCompile(`\d+(?:\.\d+)?|[()+\-*/]|\S`)

// Evaluate 递归下降求值：只认数字、运算符和括号。绝不交给任何"执行代码"的东西——参数来自模型，等于来自不可信输入。
func Evaluate(input string) (float64, error) {
	tokens := tokenRe.FindAllString(input, -1)
	pos := 0
	peek := func() string {
		if pos < len(tokens) {
			return tokens[pos]
		}
		return ""
	}
	next := func() string { t := peek(); pos++; return t }

	var expr func() (float64, error)
	var primary func() (float64, error)
	primary = func() (float64, error) {
		t := next()
		switch {
		case t == "(":
			v, err := expr()
			if err != nil {
				return 0, err
			}
			if next() != ")" {
				return 0, errors.New("缺少右括号")
			}
			return v, nil
		case t == "-":
			v, err := primary()
			return -v, err
		case t != "" && t[0] >= '0' && t[0] <= '9':
			return strconv.ParseFloat(t, 64)
		case t == "":
			return 0, errors.New("无法识别的符号：（表达式结尾）")
		}
		return 0, fmt.Errorf("无法识别的符号：%s", t)
	}
	term := func() (float64, error) {
		v, err := primary()
		for err == nil && (peek() == "*" || peek() == "/") {
			op := next()
			var r float64
			if r, err = primary(); err != nil {
				break
			}
			if op == "/" && r == 0 {
				return 0, errors.New("除数为 0")
			}
			if op == "*" {
				v *= r
			} else {
				v /= r
			}
		}
		return v, err
	}
	expr = func() (float64, error) {
		v, err := term()
		for err == nil && (peek() == "+" || peek() == "-") {
			op := next()
			var r float64
			if r, err = term(); err == nil {
				if op == "+" {
					v += r
				} else {
					v -= r
				}
			}
		}
		return v, err
	}

	v, err := expr()
	if err != nil {
		return 0, err
	}
	if pos < len(tokens) {
		return 0, fmt.Errorf("多余的符号：%s", tokens[pos])
	}
	return v, nil
}

type ReadNoteArgs struct {
	Name string `json:"name" jsonschema:"笔记文件名，例如 weekly.md；传 \"?\" 列出全部"`
}

// ReadNote 只能读 dir 目录下的笔记。先用 filepath.IsLocal 挡住 ../ 和绝对路径，
// 再经 os.Root 打开：它连"目录里的符号链接指向目录外"也会拒绝，只检查字符串是不够的。
func ReadNote(dir string) Tool {
	return New("read_note", `读取一篇本地笔记的全文。不知道文件名时，先传 "?" 列出所有笔记。`,
		func(_ context.Context, a ReadNoteArgs) (string, error) {
			root, err := os.OpenRoot(dir)
			if err != nil {
				return "", err
			}
			defer root.Close()
			all, err := fs.Glob(root.FS(), "*.md") // 按文件名排序
			if err != nil {
				return "", err
			}
			if a.Name == "?" {
				if len(all) == 0 {
					return "（没有笔记）", nil
				}
				return strings.Join(all, "\n"), nil
			}
			if !filepath.IsLocal(a.Name) {
				return "", errors.New("只能读取笔记目录里的文件")
			}
			f, err := root.Open(a.Name)
			if errors.Is(err, fs.ErrNotExist) {
				existing := strings.Join(all, "、")
				if existing == "" {
					existing = "无"
				}
				return "", fmt.Errorf("没有 %s。现有笔记：%s", a.Name, existing)
			}
			if err != nil {
				return "", fmt.Errorf("只能读取笔记目录里的文件：%w", err)
			}
			defer f.Close()
			b, err := io.ReadAll(f)
			return string(b), err
		})
}
