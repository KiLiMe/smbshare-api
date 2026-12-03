package mcp

import (
	"encoding/json"
	"math"
)

// Boundary: 读工具被调用时收到了什么、以及描述它收什么——几个对已解码 JSON
// 的纯函数。这里不认识任何具体工具。

// ArgString 读一个字符串参数，带默认值。
func ArgString(args map[string]any, key, def string) string {
	if v, ok := args[key].(string); ok && v != "" {
		return v
	}
	return def
}

// ArgInt 读一个数字参数，带默认值并夹到 [min, max]。
func ArgInt(args map[string]any, key string, def, min, max int) int {
	v, ok := args[key].(float64)
	if !ok {
		return def
	}
	// JSON 的数字解出来是 float64，而对不有限、或超出 int64 的值做 int(v)
	// 在 Go 里是未定义行为：它会回绕成一个落在范围内的数，正好从下面的夹取里
	// 溜过去。
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return def
	}
	if v <= float64(min) {
		return min
	}
	if v >= float64(max) {
		return max
	}
	return int(v)
}

// JSON 把 v 渲染成缩进 JSON，也就是工具回答的形态。
func JSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ObjectSchema 用属性和必填项名单拼一个对象 schema。
func ObjectSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// Prop 是工具 schema 里的一个属性。
func Prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

// ArgBool 读一个布尔参数，带默认值。
//
// 单独一个是因为「没传」和「传了 false」必须分得开：想关掉一个默认开启的开关
// 时，取不到值就当默认值会让调用方没法关。
func ArgBool(args map[string]any, key string, def bool) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return def
}
