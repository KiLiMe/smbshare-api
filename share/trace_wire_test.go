package share_test

import (
	"strings"
	"testing"
	"time"

	"github.com/KiLiMe/smbshare-api/share"
)

// SMBSHARE_TRACE=1 时要能在日志里看到逐条报文，并且能看到认证之后那几条
// （TREE_CONNECT/CREATE）——排查「登录成功之后卡住」就靠这些行。
func TestTraceLogsPDUs(t *testing.T) {
	t.Setenv("SMBSHARE_TRACE", "1")

	s := share.New()
	o := share.Options{Addr: freeAddr(t), Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true}
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)

	cl, err := mount(t, o.Addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("挂载失败：%v", err)
	}
	if _, err := cl.ReadDir(""); err != nil {
		t.Fatalf("列目录：%v", err)
	}

	var got []string
	for _, l := range s.Status().Lines {
		got = append(got, l.Text)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{
		"收到 请求 NEGOTIATE",
		"收到 请求 SESSION_SETUP",
		`收到 请求 TREE_CONNECT mid=`, // 认证之后的第一条：卡住通常就卡在这
		"收到 请求 CREATE",
		"STATUS_SUCCESS",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("日志里缺 %q\n%s", want, all)
		}
	}
	// 客户端断开后不该有半条报文残留造成的假日志：每条都是完整的一行。
	for _, l := range got {
		if strings.Contains(l, "命令 0x") && !strings.Contains(l, "SMB1") {
			t.Errorf("出现了认不出的命令码：%s", l)
		}
	}
}

// 不设环境变量时一条报文日志都不该出现（否则默认日志会被刷爆）。
func TestTraceOffByDefault(t *testing.T) {
	s := share.New()
	o := share.Options{Addr: freeAddr(t), Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true}
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)

	cl, err := mount(t, o.Addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("挂载失败：%v", err)
	}
	if _, err := cl.ReadDir(""); err != nil {
		t.Fatalf("列目录：%v", err)
	}
	time.Sleep(50 * time.Millisecond) // 让报文日志（若有）落进缓冲

	for _, l := range s.Status().Lines {
		if strings.Contains(l.Text, "收到 请求") || strings.Contains(l.Text, "发出 应答") {
			t.Fatalf("没开 trace 却有报文日志：%s", l.Text)
		}
	}
}
