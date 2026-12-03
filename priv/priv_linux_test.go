//go:build linux

package priv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 一行 CapEff 就够判定能力，但它得取对：取错一位，程序会在 445 上白撞一次。
func TestParseCapEff(t *testing.T) {
	cases := []struct {
		name   string
		status string
		want   uint64
		ok     bool
	}{
		{"没有这一行", "Name:\tsmbd\nUid:\t1000\n", 0, false},
		{"空", "", 0, false},
		{"零", "CapEff:\t0000000000000000\n", 0, true},
		{"全开", "CapEff:\t000001ffffffffff\n", 0x1ffffffffff, true},
		{"前面有别的行", "Name:\tsmbd\nCapEff:\t0000000000000400\nCapBnd:\t0\n", 1 << 10, true},
		{"三位十六进制", "CapEff:\t400\n", 0x400, true},
		{"不是十六进制", "CapEff:\tzz\n", 0, false},
	}
	for _, c := range cases {
		got, ok := parseCapEff(c.status)
		if ok != c.ok || got != c.want {
			t.Errorf("%s：parseCapEff = (%#x, %v)，要的是 (%#x, %v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

// 判定看 CapEff 而不是 euid：容器里常见「root 但 drop 掉了能力」，
// 按 euid 猜会给出相反的结论，然后程序在 445 上白撞一次。
func TestCanBindPrivilegedPortsReadsCapEff(t *testing.T) {
	defer stubStatus(t, "CapEff:\t0000000000000000\n")()
	if CanBindPrivilegedPorts() {
		t.Fatal("CapEff 为 0 却报能绑特权端口")
	}

	defer stubStatus(t, "CapEff:\t0000000000000400\n")()
	if !CanBindPrivilegedPorts() {
		t.Fatal("CapEff 有第 10 位（NET_BIND_SERVICE）却报不能绑")
	}

	// 第 9 位是别的能力，不该被当成 NET_BIND_SERVICE。
	defer stubStatus(t, "CapEff:\t0000000000000200\n")()
	if CanBindPrivilegedPorts() {
		t.Fatal("只有第 9 位却报能绑特权端口")
	}
}

// 读不到 /proc 时退回 euid：这条兜底不能错，否则非 Linux 的 /proc 布局下
// 程序会永远报「需要授权」。
func TestCanBindPrivilegedPortsFallsBackToEuid(t *testing.T) {
	defer stubStatusPath(t, filepath.Join(t.TempDir(), "没有这个文件"))()
	want := os.Geteuid() == 0
	if got := CanBindPrivilegedPorts(); got != want {
		t.Fatalf("读不到 /proc 时按 euid 判定：euid=%d，got %v", os.Geteuid(), got)
	}
}

func TestIsPrivileged(t *testing.T) {
	defer stubPortStart(t, "1024")()
	for _, c := range []struct {
		port int
		want bool
	}{
		{0, true}, {1, true}, {445, true}, {1023, true},
		{1024, false}, {4450, false}, {65535, false},
	} {
		if got := IsPrivileged(c.port); got != c.want {
			t.Errorf("IsPrivileged(%d) = %v，要的是 %v", c.port, got, c.want)
		}
	}
}

// 下限被 sysctl 放开之后 445 不再需要能力：预检若还按 1024 算，会白弹一次
// 授权框，人就以为「不授权就跑不起来」。
func TestIsPrivilegedFollowsSysctl(t *testing.T) {
	defer stubPortStart(t, "443")()
	if IsPrivileged(445) {
		t.Fatal("下限已放到 443，445 不该再算特权端口")
	}
	if !IsPrivileged(442) {
		t.Fatal("442 在下限之下，仍是特权端口")
	}

	defer stubPortStart(t, "garbage")()
	if !IsPrivileged(445) {
		t.Fatal("下限读不成数字时应当按 1024 兜底")
	}
}

// stubPortStart 换掉内核下限那个文件，返回恢复函数。
func stubPortStart(t *testing.T, content string) func() {
	t.Helper()
	p := filepath.Join(t.TempDir(), "start")
	if err := os.WriteFile(p, []byte(content+"\n"), 0o644); err != nil {
		t.Fatalf("写假的下限文件失败：%v", err)
	}
	old := portStartPath
	portStartPath = p
	return func() { portStartPath = old }
}

// NeedsCapability 只在「特权端口 + 没能力」时为真：这两件事缺一个都不该
// 让界面弹授权条。
func TestNeedsCapability(t *testing.T) {
	defer stubStatus(t, "CapEff:\t0000000000000000\n")()

	for _, c := range []struct {
		addr string
		want bool
	}{
		{":445", true},
		{"0.0.0.0:445", true},
		{"[::]:139", true},
		{":4450", false},
		{":1024", false},
		{"", false}, // 地址不合法：由 share 的校验去报
		{"garbage", false},
	} {
		if got := NeedsCapability(c.addr); got != c.want {
			t.Errorf("NeedsCapability(%q) = %v，要的是 %v", c.addr, got, c.want)
		}
	}

	defer stubStatus(t, "CapEff:\t0000000000000400\n")()
	if NeedsCapability(":445") {
		t.Error("已经有能力了还说缺能力")
	}
}

// 兜底命令必须是真的能粘贴执行的那一条：带上 +ep，别只写能力名。
func TestManualCommand(t *testing.T) {
	cmd := ManualCommand("/opt/smbshare/smbshare")
	if !strings.Contains(cmd, "pkexec setcap cap_net_bind_service=+ep /opt/smbshare/smbshare") {
		t.Errorf("命令不对：%q", cmd)
	}
	if cmd := ManualCommand(""); !strings.Contains(cmd, "<可执行文件绝对路径>") {
		t.Errorf("拿不到路径时要留占位符：%q", cmd)
	}
}

// stubStatus 把 /proc/self/status 换成给定正文，返回恢复函数。
func stubStatus(t *testing.T, status string) func() {
	t.Helper()
	p := filepath.Join(t.TempDir(), "status")
	if err := os.WriteFile(p, []byte(status), 0o644); err != nil {
		t.Fatalf("写假的 status 失败：%v", err)
	}
	return stubStatusPath(t, p)
}

// stubStatusPath 只换路径，不写文件：用来模拟「读不到 /proc」。
func stubStatusPath(t *testing.T, path string) func() {
	t.Helper()
	old := statusPath
	statusPath = path
	return func() { statusPath = old }
}
