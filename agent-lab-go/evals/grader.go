package evals

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

// plain 把任意输出规整成普通 JSON 值（map[string]any、[]any、float64…），取路径和比较都只面对这几种类型。
func plain(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("输出无法编码成 JSON：%w", err)
	}
	var out any
	err = json.Unmarshal(b, &out)
	return out, err
}

// GetPath 按 "a.b.0.c" 取值；数组支持下标和 length（与 TS 版一致）。路径不存在时 ok 为 false，
// 和"值是 null"区分开。
func GetPath(value any, path string) (any, bool) {
	cur := value
	for _, key := range strings.Split(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[key]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			if key == "length" {
				cur = float64(len(v))
				continue
			}
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

func show(v any, ok bool) string {
	if !ok {
		return "（缺失）"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// GradeAssertions 的 output 必须已经是普通 JSON 值（runner 会先规整）。
func GradeAssertions(output any, assertions []Assertion) []Failure {
	failures := []Failure{}
	for _, a := range assertions {
		actual, found := GetPath(output, a.Path)
		text, isString := actual.(string)
		if !isString {
			text = show(actual, true)
		}
		var ok bool
		var want string
		switch a.Op {
		case OpEquals:
			ok = found && reflect.DeepEqual(actual, a.Want)
			want = "等于 " + show(a.Want, true)
		case OpOneOf:
			for _, x := range a.Want.([]any) {
				ok = ok || (found && reflect.DeepEqual(actual, x))
			}
			want = "属于 " + show(a.Want, true)
		case OpIncludes:
			ok = found && strings.Contains(text, a.Want.(string))
			want = fmt.Sprintf("包含 %q", a.Want)
		case OpExcludes:
			ok = found && !strings.Contains(text, a.Want.(string))
			want = fmt.Sprintf("不包含 %q", a.Want)
		case OpMatches:
			// Go 的 regexp 是 RE2 语法，不支持反向引用和环视；任务里的正则按 RE2 写
			re, err := regexp.Compile(a.Want.(string))
			ok = err == nil && found && re.MatchString(text)
			want = fmt.Sprintf("匹配 /%s/", a.Want)
		}
		if !ok {
			failures = append(failures, Failure{Mode: "assert:" + a.Path, Detail: fmt.Sprintf("%s 应%s，实际 %s", a.Path, want, show(actual, found))})
		}
	}
	return failures
}
