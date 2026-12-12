// Package schema 让一份 Go 类型同时承担两种用途：推导成 JSON Schema 发给模型，再用同一份 schema 校验模型给回的值。
// 它在 Go 里扮演 TS 版 zod 的角色；推导与校验用 MCP Go SDK 也在用的 github.com/google/jsonschema-go。
package schema

import (
	"encoding/json"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
)

// Schema 绑定一个 Go 类型 T 和它的 JSON Schema。
type Schema[T any] struct {
	def      *jsonschema.Schema
	resolved *jsonschema.Resolved
}

// For 从 T 的字段推导 JSON Schema：json 标签定名字，jsonschema 标签写字段说明（它会发给模型，和提示词一样重要）。
// 推导出的 schema 字段全部必填、不允许多余字段，兼容各家 strict 模式；"可以没有"用指针类型，推导成 null | 类型。
// Go 类型表达不了的约束（枚举、取值范围）在 edit 里补上。schema 写错是程序错误，直接 panic。
func For[T any](edit func(s *jsonschema.Schema)) *Schema[T] {
	def, err := jsonschema.For[T](nil)
	if err != nil {
		panic(fmt.Sprintf("推导 JSON Schema 失败：%v", err))
	}
	arraysNotNull(def)
	if edit != nil {
		edit(def)
	}
	resolved, err := def.Resolve(nil)
	if err != nil {
		panic(fmt.Sprintf("JSON Schema 不合法：%v", err))
	}
	return &Schema[T]{def: def, resolved: resolved}
}

// JSON 返回发给模型的 JSON Schema。
func (s *Schema[T]) JSON() map[string]any {
	raw, err := json.Marshal(s.def)
	if err != nil {
		panic(fmt.Sprintf("JSON Schema 无法编码：%v", err))
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(fmt.Sprintf("JSON Schema 无法解码：%v", err))
	}
	return m
}

// Parse 先按 schema 校验，通过了才解码成 T。raw 来自模型，可能不是 JSON、不是对象、缺字段、多字段或取值不对；
// 错误信息里带着出错的字段路径，原样回灌给模型就能让它自己修正。
func (s *Schema[T]) Parse(raw json.RawMessage) (T, error) {
	var zero T
	var instance any
	if err := json.Unmarshal(raw, &instance); err != nil {
		return zero, fmt.Errorf("不是合法的 JSON：%w", err)
	}
	if err := s.resolved.Validate(instance); err != nil {
		return zero, err
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return zero, err
	}
	return v, nil
}

// Go 的切片可以是 nil，所以推导结果是 null | array。我们要求模型总给数组（没有就给空数组），改回 array。
func arraysNotNull(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if len(s.Types) == 2 && s.Types[0] == "null" && s.Types[1] == "array" {
		s.Types, s.Type = nil, "array"
	}
	arraysNotNull(s.Items)
	for _, p := range s.Properties {
		arraysNotNull(p)
	}
}
