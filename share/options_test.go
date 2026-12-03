package share

import (
	"errors"
	"strings"
	"syscall"
	"testing"
)

// TestListenErrPrivilegedPort：445 是特权端口（Linux 上 <1024 要 CAP_NET_BIND_SERVICE），
// 这条错误必须直接给出能照抄的解决办法，而不是「权限不足」四个字。
func TestListenErrPrivilegedPort(t *testing.T) {
	err := listenErr(":445", syscall.EACCES)
	for _, want := range []string{
		"445", "特权端口", "pkexec setcap cap_net_bind_service=+ep",
		"net.ipv4.ip_unprivileged_port_start",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误里缺 %q：\n%s", want, err)
		}
	}
	// 原始错误要包住：调用方还得靠 errors.Is 判断 EACCES。
	if !errors.Is(err, syscall.EACCES) {
		t.Error("应当用 %w 包住原始错误")
	}
	// 界面靠这条判断「要不要显示授权提示条」，断了就等于没人管低端口。
	if !errors.Is(err, ErrPrivilegedPort) {
		t.Error("errors.Is(err, ErrPrivilegedPort) 应当成立")
	}
}

func TestListenErrAddrInUse(t *testing.T) {
	err := listenErr(":445", syscall.EADDRINUSE)
	if !strings.Contains(err.Error(), "已被占用") || !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("端口占用的提示不对：%v", err)
	}
}

func TestDialTarget(t *testing.T) {
	for _, tc := range [][2]string{
		{":445", "127.0.0.1:445"},
		{"0.0.0.0:445", "127.0.0.1:445"},
		{"127.0.0.1:1445", "127.0.0.1:1445"},
		{"[::]:445", "127.0.0.1:445"},
		{"192.168.1.2:445", "192.168.1.2:445"},
	} {
		if got := dialTarget(tc[0]); got != tc[1] {
			t.Errorf("dialTarget(%q) = %q，想要 %q", tc[0], got, tc[1])
		}
	}
}
