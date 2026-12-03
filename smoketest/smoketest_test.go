package smoketest_test

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KiLiMe/smbshare-api/share"
	"github.com/KiLiMe/smbshare-api/smoketest"
)

// freeAddr 借一个当前空闲的本地端口，免得测试抢 445。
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

// serve 起一个共享并在测试结束时停掉，返回探测用的配置。
func serve(t *testing.T, readOnly bool, pass string) smoketest.Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello over smb\n"), 0o644); err != nil {
		t.Fatalf("写测试文件：%v", err)
	}
	addr := freeAddr(t)
	s := share.New()
	o := share.Options{Dir: dir, Share: "pxe", User: "pxe", Pass: "pxe", Addr: addr, ReadOnly: readOnly}
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)
	return smoketest.Config{Addr: addr, Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: readOnly}
}

func names(r smoketest.Result) []string {
	out := make([]string, 0, len(r.Checks))
	for _, c := range r.Checks {
		if !c.OK {
			out = append(out, c.Name+"("+c.Detail+")")
			continue
		}
		out = append(out, c.Name)
	}
	return out
}

func TestRunReadOnly(t *testing.T) {
	r := smoketest.Run(serve(t, true, "pxe"))
	if !r.OK {
		t.Fatalf("只读共享应当全过，实际：%v", names(r))
	}
	if !contains(names(r), "readonly") {
		t.Fatalf("只读共享要验写入被拒，实际跑了：%v", names(r))
	}
}

func TestRunWritable(t *testing.T) {
	r := smoketest.Run(serve(t, false, "pxe"))
	if !r.OK {
		t.Fatalf("可写共享应当全过，实际：%v", names(r))
	}
	if !contains(names(r), "writable") {
		t.Fatalf("可写共享要验写入成功，实际跑了：%v", names(r))
	}
}

// 关键用例：探测必须能抓出「只读没生效」。故意把可写共享当成只读来验，
// readonly 这一项就该失败——否则探测只是在走过场。
func TestRunCatchesBrokenReadOnly(t *testing.T) {
	cfg := serve(t, false, "pxe") // 实际可写
	cfg.ReadOnly = true           // 却声称只读
	r := smoketest.Run(cfg)
	if r.OK {
		t.Fatalf("只读没生效却报全过：%v", names(r))
	}
	bad := r.Failed()
	if len(bad) != 1 || bad[0].Name != "readonly" {
		t.Fatalf("失败项应当只有 readonly，实际：%v", names(r))
	}
}

func TestRunBadPasswordStopsAtAuth(t *testing.T) {
	cfg := serve(t, true, "pxe")
	cfg.Pass = "wrong"
	r := smoketest.Run(cfg)
	if r.OK {
		t.Fatal("错误口令不该全过")
	}
	if got := names(r); len(got) != 2 || !strings.HasPrefix(got[1], "auth(") {
		t.Fatalf("应当在 connect 之后停在 auth，实际：%v", got)
	}
}

func TestRunReportsRejectedConnection(t *testing.T) {
	cfg := smoketest.Config{Addr: freeAddr(t), Share: "pxe", User: "pxe", Pass: "pxe"}
	r := smoketest.Run(cfg)
	if r.OK {
		t.Fatal("没人监听的地址不该通过")
	}
	if got := names(r); len(got) != 1 || !strings.HasPrefix(got[0], "connect(") {
		t.Fatalf("应当只有 connect 一项且失败，实际：%v", got)
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
