// Package prompts 管理提示词文件。提示词放在本目录的 *.md 里，编译时嵌进程序，测试和命令行不依赖当前目录。
// 第一行 <!-- 名字@版本 --> 标明版本；每次调用都记下版本，评测和回溯时才对得上。
package prompts

import (
	"embed"
	"fmt"
	"regexp"
	"strconv"
)

//go:embed *.md
var files embed.FS

type Prompt struct {
	Name    string
	Version int
	Text    string
}

// Label 是写进每条结果里的"名字@版本"。
func (p Prompt) Label() string { return fmt.Sprintf("%s@%d", p.Name, p.Version) }

var headRe = regexp.MustCompile(`^<!--\s*([\w-]+)@(\d+)\s*-->\n`)

func Load(name string) (Prompt, error) {
	raw, err := files.ReadFile(name + ".md")
	if err != nil {
		return Prompt{}, fmt.Errorf("没有提示词 %s：%w", name, err)
	}
	head := headRe.FindSubmatch(raw)
	if head == nil || string(head[1]) != name {
		return Prompt{}, fmt.Errorf("%s.md 第一行必须是 <!-- %s@版本号 -->", name, name)
	}
	version, _ := strconv.Atoi(string(head[2]))
	return Prompt{Name: name, Version: version, Text: string(raw[len(head[0]):])}, nil
}

var varRe = regexp.MustCompile(`\{\{(\w+)\}\}`)

// Render 做变量替换。会变的内容（如日期）放在提示词末尾，前面不变的部分才能命中提示词缓存。
func Render(p Prompt, vars map[string]string) (string, error) {
	var missing string
	text := varRe.ReplaceAllStringFunc(p.Text, func(m string) string {
		key := varRe.FindStringSubmatch(m)[1]
		v, ok := vars[key]
		if !ok && missing == "" {
			missing = key
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("提示词 %s 缺少变量 %s", p.Name, missing)
	}
	return text, nil
}
