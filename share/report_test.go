package share_test

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/KiLiMe/smbshare-api/priv"
	"github.com/KiLiMe/smbshare-api/share"
)

// okOptions 是一组能起来的参数；各个用例只改它关心的那一项。
func okOptions(t *testing.T) share.Options {
	t.Helper()
	return share.Options{
		Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe",
		Addr: freeAddr(t), ReadOnly: true,
	}
}

func TestDiagnosePasses(t *testing.T) {
	o := okOptions(t)
	r := share.New().Diagnose(o)
	if !r.Passed() {
		t.Fatalf("这组参数应当全过，失败项：%+v", r.Failed())
	}
	if r.Running || r.Starting {
		t.Fatalf("还没启动却报在跑：%+v", r)
	}
	if r.Dial != o.Addr {
		t.Fatalf("Dial 应当就是可连地址：%q，要的是 %q", r.Dial, o.Addr)
	}
	if len(r.Checks) != 7 {
		t.Fatalf("应当有 7 项检查（dir/share/user/addr/privileged/pass/port），实际 %d：%+v", len(r.Checks), r.Checks)
	}
}

// 诊断的价值在「一次报全」：Start 只返回第一个错，这里要把每一项都说出来。
func TestDiagnoseReportsEveryProblem(t *testing.T) {
	r := share.New().Diagnose(share.Options{}) // 全部留空

	failed := map[string]string{}
	for _, c := range r.Failed() {
		failed[c.Name] = c.Detail
	}
	for _, want := range []string{"dir", "share", "user", "pass"} {
		if _, ok := failed[want]; !ok {
			t.Errorf("%q 应当失败，实际失败项：%v", want, failed)
		}
	}
	if got := failed["dir"]; !strings.Contains(got, "共享目录不能为空") {
		t.Errorf("dir 的说明不对：%q", got)
	}
	if got := failed["pass"]; !strings.Contains(got, "SMBSHARE_PASS") {
		t.Errorf("空口令要说清怎么传口令：%q", got)
	}
	// 地址空着是被 clean 补成 :445 的，所以它不算错——但 445 一般是特权端口，
	// 真跑诊断时它常常是唯一失败项，这正是要提前说出来的那种事。
	if got, ok := failed["addr"]; ok {
		t.Errorf("空地址应当补成 :445 而不是报错，却说：%q", got)
	}
	if r.Addr != ":445" {
		t.Errorf("空地址应当补成 :445，实际 %q", r.Addr)
	}
}

func TestDiagnosePortInUse(t *testing.T) {
	o := okOptions(t)
	// 先占住这个地址，诊断应当认出「端口被占」并说清是谁。
	ln, err := net.Listen("tcp", o.Addr)
	if err != nil {
		t.Fatalf("占端口：%v", err)
	}
	defer ln.Close()

	r := share.New().Diagnose(o)
	var port *share.Check
	for i, c := range r.Checks {
		if c.Name == "port" {
			port = &r.Checks[i]
		}
	}
	if port == nil {
		t.Fatalf("没有 port 这一项：%+v", r.Checks)
	}
	if port.OK {
		t.Fatal("端口被占着却报可监听")
	}
	if !strings.Contains(port.Detail, "占用") {
		t.Errorf("要说清端口被占，实际：%q", port.Detail)
	}
}

func TestDiagnoseRunningSkipsPort(t *testing.T) {
	o := okOptions(t)
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)

	r := s.Diagnose(o)
	if !r.Running {
		t.Fatal("已启动却报没在跑")
	}
	// 端口被自己占着，若仍去绑就会误报 EADDRINUSE。
	if !r.Passed() {
		t.Fatalf("运行时诊断不应因端口失败：%+v", r.Failed())
	}
}

// 报告会进终端、日志和模型上下文，口令一个字节都不能出现在里面。
func TestDiagnoseNeverLeaksPass(t *testing.T) {
	o := okOptions(t)
	o.Pass = "hunter2-secret"
	r := share.New().Diagnose(o)

	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), "hunter2-secret") {
		t.Fatalf("报告里出现了口令原文：%s", b)
	}
}

func TestReportJSONShape(t *testing.T) {
	r := share.New().Diagnose(okOptions(t))
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"dir", "share", "user", "addr", "dial", "readonly", "running", "last_seq", "checks"} {
		if _, ok := got[key]; !ok {
			t.Errorf("JSON 里缺少 %q：%s", key, b)
		}
	}
	if _, ok := got["err"]; ok {
		t.Errorf("没有错误时不该有 err 字段：%s", b)
	}
}

// 特权端口那一项只看能力，不看端口占没占着：445 空着也绑不上，
// 而「缺能力」有现成解法（setcap），值得单独说一句。
func TestDiagnosePrivilegedCheck(t *testing.T) {
	if priv.CanBindPrivilegedPorts() {
		t.Skip("这台机器（或这个测试进程）本来就能绑特权端口，两个分支都不成立")
	}

	o := okOptions(t)
	o.Addr = ":445"
	r := share.New().Diagnose(o)
	c, ok := findCheck(r, "privileged")
	if !ok {
		t.Fatalf("没有 privileged 这一项：%+v", r.Checks)
	}
	if c.OK {
		t.Fatalf("没有能力却报通过：%+v", c)
	}
	for _, want := range []string{"CAP_NET_BIND_SERVICE", "setcap cap_net_bind_service=+ep"} {
		if !strings.Contains(c.Detail, want) {
			t.Errorf("失败说明里要含 %q，实际 %q", want, c.Detail)
		}
	}

	// 换成高端口就该过：这一项不拦人，只解释为什么 445 现在不行。
	o.Addr = ":4450"
	if c, ok := findCheck(share.New().Diagnose(o), "privileged"); !ok || !c.OK {
		t.Fatalf("4450 不需要特权，应当通过：%+v", c)
	}
}

func findCheck(r share.Report, name string) (share.Check, bool) {
	for _, c := range r.Checks {
		if c.Name == name {
			return c, true
		}
	}
	return share.Check{}, false
}
