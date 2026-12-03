package mcp

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// nan 和 inf 是 JSON 解不出来的数字：客户端发 1e999 会得到 +Inf，
// 这些值照样会进 ArgInt。
func nan() float64 { return math.NaN() }

func inf(sign int) float64 { return math.Inf(sign) }

// serve 逐行喂请求，收回响应。
func serve(t *testing.T, s *Server, requests ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	s.In = strings.NewReader(strings.Join(requests, "\n") + "\n")
	s.Out = &out
	if err := s.Serve(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var replies []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("响应 %q: %v", line, err)
		}
		replies = append(replies, m)
	}
	return replies
}

func testServer() *Server {
	return &Server{
		Name:    "test",
		Version: "1.0",
		Tools: []Tool{{
			Name:        "echo",
			Description: "echoes",
			Schema:      ObjectSchema(map[string]any{"text": Prop("string", "what to say")}, []string{"text"}),
			Run: func(args map[string]any) (string, error) {
				text := ArgString(args, "text", "")
				if text == "" {
					return "no text", errNoText
				}
				return text, nil
			},
		}},
		Resources: []Resource{{
			URI:      "test://hello",
			Name:     "hello",
			MimeType: "text/plain",
			Read:     func() (string, error) { return "world", nil },
		}},
	}
}

var errNoText = &RPCError{Code: CodeBadParams, Message: "no text"}

func TestInitialize(t *testing.T) {
	got := serve(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	info := got[0]["result"].(map[string]any)
	if info["protocolVersion"] != ProtocolVersion {
		t.Errorf("protocolVersion = %v，想要 %s", info["protocolVersion"], ProtocolVersion)
	}
	caps := info["capabilities"].(map[string]any)
	if caps["tools"] == nil || caps["resources"] == nil {
		t.Errorf("capabilities = %v，想要 tools 和 resources", caps)
	}
	server := info["serverInfo"].(map[string]any)
	if server["name"] != "test" || server["version"] != "1.0" {
		t.Errorf("serverInfo = %v", server)
	}
}

func TestToolsList(t *testing.T) {
	got := serve(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := got[0]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v，想要一个", tools)
	}
	tool := tools[0].(map[string]any)
	if tool["name"] != "echo" || tool["inputSchema"] == nil {
		t.Errorf("tool = %v", tool)
	}
}

func TestCallTool(t *testing.T) {
	got := serve(t, testServer(),
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/nope"}`,
	)
	ok := got[0]["result"].(map[string]any)
	content := ok["content"].([]any)[0].(map[string]any)
	if content["text"] != "hi" || ok["isError"] != nil {
		t.Errorf("result = %v，想要那段文本", ok)
	}
	// 工具自己失败走 isError，不是协议错误。
	failed := got[1]["result"].(map[string]any)
	if failed["isError"] != true {
		t.Errorf("result = %v，想要 isError", failed)
	}
	for _, i := range []int{2, 3} {
		if got[i]["error"] == nil {
			t.Errorf("响应 %d = %v，想要一个错误", i, got[i])
		}
	}
	if code := got[2]["error"].(map[string]any)["code"].(float64); int(code) != CodeBadParams {
		t.Errorf("code = %v，想要 %d", code, CodeBadParams)
	}
	if code := got[3]["error"].(map[string]any)["code"].(float64); int(code) != CodeNoMethod {
		t.Errorf("code = %v，想要 %d", code, CodeNoMethod)
	}
}

func TestResources(t *testing.T) {
	got := serve(t, testServer(),
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"test://hello"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"test://nope"}}`,
	)
	list := got[0]["result"].(map[string]any)["resources"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["uri"] != "test://hello" {
		t.Errorf("resources = %v", list)
	}
	contents := got[1]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)
	if contents["text"] != "world" || contents["mimeType"] != "text/plain" {
		t.Errorf("contents = %v", contents)
	}
	if got[2]["error"] == nil {
		t.Errorf("响应 = %v，想要一个错误", got[2])
	}
}

func TestNotificationsGetNoAnswer(t *testing.T) {
	got := serve(t, testServer(),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
	)
	if len(got) != 1 {
		t.Fatalf("收到 %d 条响应，想要一条", len(got))
	}
	if got[0]["id"].(float64) != 1 {
		t.Errorf("响应 = %v，想要那个 pong", got[0])
	}
}

func TestNoStream(t *testing.T) {
	s := &Server{}
	if err := s.Serve(); err != ErrNoStream {
		t.Errorf("Serve() = %v，想要 ErrNoStream", err)
	}
}

// 不是 JSON 的一行是 parse error 且没有 id，它后面那些行照样读：一条坏消息
// 不该让客户端丢掉整个会话。
func TestParseError(t *testing.T) {
	got := serve(t, testServer(),
		`{oops`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
	)
	if len(got) != 2 {
		t.Fatalf("收到 %d 条响应，想要两条", len(got))
	}
	errObj := got[0]["error"].(map[string]any)
	if code := int(errObj["code"].(float64)); code != CodeParse {
		t.Errorf("code = %d，想要 %d", code, CodeParse)
	}
	if got[0]["id"] != nil {
		t.Errorf("响应 = %v，parse error 不该带 id", got[0])
	}
	if got[1]["id"].(float64) != 2 || got[1]["error"] != nil {
		t.Errorf("响应 = %v，想要坏行之后的 pong", got[1])
	}
}

// 规范要求每条请求都写明版本；写法不同是「无效请求」，不是「未知方法」。
func TestInvalidJSONRPC(t *testing.T) {
	got := serve(t, testServer(),
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		`{"id":2,"method":"ping"}`,
	)
	for i := range got {
		if got[i]["error"] == nil {
			t.Fatalf("响应 = %v，想要一个错误", got[i])
		}
		if code := int(got[i]["error"].(map[string]any)["code"].(float64)); code != CodeInvalid {
			t.Errorf("code = %d，想要 %d", code, CodeInvalid)
		}
		if got[i]["id"] == nil {
			t.Errorf("响应 = %v，想要回显 id", got[i])
		}
	}
}

// 超过 maxLine 的消息被拒并结束会话：这一行剩下的部分不是消息边界，
// 流没法再捡起来。
func TestOversizedMessage(t *testing.T) {
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","x":"` + strings.Repeat("a", maxLine) + `"}`
	var out bytes.Buffer
	s := testServer()
	s.In = strings.NewReader(big + "\n")
	s.Out = &out
	if err := s.Serve(); err == nil {
		t.Error("Serve() = nil，想要读错误")
	}
}

func TestArgInt(t *testing.T) {
	args := func(v any) map[string]any { return map[string]any{"n": v} }
	cases := []struct {
		name string
		args map[string]any
		want int
	}{
		{"缺省", map[string]any{}, 7},
		{"类型不对", args("3"), 7},
		{"范围内", args(5.0), 5},
		{"低于下限", args(-3.0), 1},
		{"高于上限", args(1e300), 10},
		{"负向溢出", args(-1e300), 1},
		// 这两个数若在夹取之前先转 int64 会回绕成范围内的值。
		{"刚过 int64", args(9.3e18), 10},
		{"nan", args(nan()), 7},
		{"+inf", args(inf(1)), 7},
		{"-inf", args(inf(-1)), 7},
	}
	for _, c := range cases {
		if got := ArgInt(c.args, "n", 7, 1, 10); got != c.want {
			t.Errorf("%s：ArgInt() = %d，想要 %d", c.name, got, c.want)
		}
	}
}

func TestArgBool(t *testing.T) {
	for _, c := range []struct {
		name string
		args map[string]any
		want bool
	}{
		{"缺省", map[string]any{}, true},
		{"显式 false", map[string]any{"b": false}, false},
		{"显式 true", map[string]any{"b": true}, true},
		{"类型不对", map[string]any{"b": "false"}, true},
	} {
		if got := ArgBool(c.args, "b", true); got != c.want {
			t.Errorf("%s：ArgBool() = %v，想要 %v", c.name, got, c.want)
		}
	}
}
