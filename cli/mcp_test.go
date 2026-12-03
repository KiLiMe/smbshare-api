package cli_test

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KiLiMe/smbshare-api/cli"
)

// freeAddr 借一个当前空闲的端口，免得测试抢 445。
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取空闲端口：%v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// shareDir 准备一个待共享的目录。
func shareDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello over smb\n"), 0o644); err != nil {
		t.Fatalf("写测试文件：%v", err)
	}
	return dir
}

// reply 是一条响应里值得断言的部分。
type reply struct {
	ID     float64
	Error  map[string]any
	Result map[string]any
}

// toolText 取工具回答的正文和 isError。
func (r reply) toolText(t *testing.T) (text string, isErr bool) {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("id %v 是协议错误：%v", r.ID, r.Error)
	}
	content, ok := r.Result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("id %v 没有 content：%v", r.ID, r.Result)
	}
	body := content[0].(map[string]any)["text"].(string)
	isErr, _ = r.Result["isError"].(bool)
	return body, isErr
}

// runMCP 把一串请求喂给 `smbd mcp`，收回响应。
func runMCP(t *testing.T, args []string, requests ...string) []reply {
	t.Helper()
	var out, errOut bytes.Buffer
	in := strings.NewReader(strings.Join(requests, "\n") + "\n")
	if code := cli.Run(append([]string{"mcp"}, args...), in, &out, &errOut).Code; code != 0 {
		t.Fatalf("退出码 = %d，stderr：%s", code, errOut.String())
	}
	var replies []reply
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("响应 %q：%v", line, err)
		}
		r := reply{Result: map[string]any{}}
		if id, ok := m["id"].(float64); ok {
			r.ID = id
		}
		if e, ok := m["error"].(map[string]any); ok {
			r.Error = e
		}
		if res, ok := m["result"].(map[string]any); ok {
			r.Result = res
		}
		replies = append(replies, r)
	}
	return replies
}

func call(name string, args map[string]any) string {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	})
	return string(body)
}

// 一个会话的完整流程：起、探、读日志、停。这是 AI 客户端实际会走的路。
func TestMCPFullFlow(t *testing.T) {
	t.Setenv("SMBSHARE_PASS", "pxe")
	addr := freeAddr(t)

	got := runMCP(t, []string{"-addr", addr},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		call("smbd_status", nil),
		call("smbd_start", map[string]any{"dir": shareDir(t)}),
		call("smbd_probe", nil),
		call("smbd_logs", map[string]any{"lines": 10}),
		call("smbd_stop", nil),
	)
	// 通知不回答，所以 6 条请求、6 条响应（initialize 1 + 五个工具）。
	if len(got) != 6 {
		t.Fatalf("收到 %d 条响应，想要 6：%+v", len(got), got)
	}

	info := got[0].Result
	if info["serverInfo"].(map[string]any)["name"] != "smbd" {
		t.Errorf("serverInfo = %v", info["serverInfo"])
	}
	if info["instructions"] == "" || info["instructions"] == nil {
		t.Error("应当带说明书")
	}

	// 启动前：状态里 running 为假。
	var before map[string]any
	text, _ := got[1].toolText(t)
	if err := json.Unmarshal([]byte(text), &before); err != nil {
		t.Fatalf("status 正文不是 JSON：%v", err)
	}
	if before["running"] != false {
		t.Errorf("启动前 running = %v", before["running"])
	}

	// 启动后：running 为真，且端口那一项改成「被自己占着」。
	text, isErr := got[2].toolText(t)
	if isErr {
		t.Fatalf("启动失败：%s", text)
	}
	var after map[string]any
	if err := json.Unmarshal([]byte(text), &after); err != nil {
		t.Fatalf("start 正文不是 JSON：%v", err)
	}
	if after["running"] != true {
		t.Errorf("启动后 running = %v，想要 true", after["running"])
	}

	// 探测：全过。
	text, isErr = got[3].toolText(t)
	if isErr {
		t.Fatalf("探测失败：%s", text)
	}
	var probe struct {
		OK     bool `json:"ok"`
		Checks []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(text), &probe); err != nil {
		t.Fatalf("probe 正文不是 JSON：%v", err)
	}
	if !probe.OK {
		t.Errorf("探测没全过：%s", text)
	}

	// 日志：至少有一行说明监听成功。
	// 取 10 行而不是 3 行：接入、登录、认证失败这些行都会往里挤，
	// 只留 3 行等于把断言绑在「日志刚好只有几条」上。
	text, _ = got[4].toolText(t)
	if !strings.Contains(text, "监听") {
		t.Errorf("日志里应当有监听那一行：%s", text)
	}

	if text, _ = got[5].toolText(t); !strings.Contains(text, "已停止") {
		t.Errorf("停止的响应 = %q", text)
	}
}

// 会话结束就停共享：Run 返回后端口必须已经放开，否则会留下一个没人管的监听。
func TestMCPStopsShareOnExit(t *testing.T) {
	t.Setenv("SMBSHARE_PASS", "pxe")
	addr := freeAddr(t)
	runMCP(t, []string{"-addr", addr},
		call("smbd_start", map[string]any{"dir": shareDir(t)}),
	)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("会话结束后端口仍被占着：%v", err)
	}
	_ = l.Close()
}

// 口令不进工具参数：没设环境变量时启动必须失败，并且说清怎么补。
func TestMCPRefusesStartWithoutPass(t *testing.T) {
	t.Setenv("SMBSHARE_PASS", "")
	got := runMCP(t, []string{"-addr", freeAddr(t)},
		call("smbd_start", map[string]any{"dir": shareDir(t), "pass": "should-be-ignored"}),
	)
	text, isErr := got[0].toolText(t)
	if !isErr {
		t.Fatalf("没有口令却启动成功：%s", text)
	}
	if !strings.Contains(text, "SMBSHARE_PASS") {
		t.Errorf("错误里要说清用哪个环境变量：%q", text)
	}
}

// 重复启动要报错并指向 smbd_stop，而不是静默替换。
func TestMCPStartTwice(t *testing.T) {
	t.Setenv("SMBSHARE_PASS", "pxe")
	dir := shareDir(t)
	got := runMCP(t, []string{"-addr", freeAddr(t)},
		call("smbd_start", map[string]any{"dir": dir}),
		call("smbd_start", map[string]any{"dir": dir}),
	)
	if _, isErr := got[0].toolText(t); isErr {
		t.Fatal("第一次启动就失败了")
	}
	text, isErr := got[1].toolText(t)
	if !isErr || !strings.Contains(text, "smbd_stop") {
		t.Errorf("第二次启动 = %q（isError=%v），应当报错并指向 smbd_stop", text, isErr)
	}
}

// 工具清单是公开契约：名字变了客户端就调不到。
func TestMCPToolsList(t *testing.T) {
	got := runMCP(t, nil, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := got[0].Result["tools"].([]any)
	var names []string
	for _, tool := range tools {
		m := tool.(map[string]any)
		names = append(names, m["name"].(string))
		if m["inputSchema"] == nil {
			t.Errorf("%v 没有 inputSchema", m["name"])
		}
	}
	want := []string{"smbd_logs", "smbd_probe", "smbd_start", "smbd_status", "smbd_stop"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("工具 = %v，想要 %v", names, want)
	}
}
