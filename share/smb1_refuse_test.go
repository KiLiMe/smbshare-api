package share_test

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/KiLiMe/smbshare-api/share"
)

// 只说 SMB1 的客户端（禁用 SMB2/3 的 WinPE、老 XP/2003 内核）不能被晾着：
// 库原来直接关连接、一个字都不回，客户端等到自己超时才失败，Windows 报的是
// 「找不到网络路径」（错误 53）——和真实原因毫无关系。现在要立刻回一个
// STATUS_NOT_SUPPORTED 的 SMB1 应答，并在日志里说清它只会哪些方言。
//
// 这条用例锁住 go.mod 里 servicesmb 的 replace：摘掉它，库在协商阶段直接关连接、
// 一个字都不回，exchange 读到 EOF——就是 WinPE 看到的那个错误 53 的现场。
func TestSMB1OnlyClientIsRefused(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pub", User: "u", Pass: "p", Addr: freeAddr(t)}
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)

	conn, err := net.Dial("tcp", o.Addr)
	if err != nil {
		t.Fatalf("连接：%v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	// 方言清单按真实客户端的样子只留 SMB1 那几档。
	response := exchange(t, conn, smb1NegotiateFrame(0x72,
		[]string{"PC NETWORK PROGRAM 1.0", "LANMAN1.0", "NT LM 0.12"}))

	if !strings.HasPrefix(string(response[:4]), "\xffSMB") {
		t.Fatalf("响应不是 SMB1：%x", response[:4])
	}
	if got := binary.LittleEndian.Uint32(response[5:9]); got != 0xC00000BB {
		t.Fatalf("Status = %#08x，想要 0xC00000BB（NOT_SUPPORTED）", got)
	}
	if response[9]&0x80 == 0 {
		t.Errorf("flags = %#02x，少了 SMB_FLAGS_SERVER_TO_REDIR", response[9])
	}

	// 日志面板要说得出「它只会 SMB1」和它的方言清单。
	line := waitLine(t, s, "只会 SMB1")
	for _, want := range []string{"NT LM 0.12", "LANMAN1.0"} {
		if !strings.Contains(line, want) {
			t.Errorf("日志行里没提方言 %q：%s", want, line)
		}
	}
}

// 正常协商的连接也要在日志里留一条「接入」：认证成功之前库什么都不回调，
// 没有这行就分不清「客户端根本没连上」和「连上了谈崩」。
func TestConnectionIsLogged(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pub", User: "u", Pass: "p", Addr: freeAddr(t)}
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)

	conn, err := net.Dial("tcp", o.Addr)
	if err != nil {
		t.Fatalf("连接：%v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	exchange(t, conn, smb2NegotiateFrame(0x0202, 0x0210))

	line := waitLine(t, s, "接入")
	if !strings.Contains(line, conn.LocalAddr().String()) {
		t.Errorf("接入行里没有客户端地址：%s", line)
	}
}

// 连上却不发数据的客户端（端口探一下、或被自己的参数检查劝退的 smbclient）
// 只留一行 INFO：报成 WARN 会把面板刷成一片红。
func TestSilentClientIsNotAWarning(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pub", User: "u", Pass: "p", Addr: freeAddr(t)}
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)

	conn, err := net.Dial("tcp", o.Addr)
	if err != nil {
		t.Fatalf("连接：%v", err)
	}
	_ = conn.Close()

	if line := waitLine(t, s, "没发数据"); !strings.Contains(line, " INFO ") {
		t.Errorf("应当记成 INFO：%s", line)
	}
}

// waitLine 等日志里出现含 substr 的那一行（接收协程是异步的），超时就报出已有日志。
func waitLine(t *testing.T, s *share.Server, substr string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := s.Status()
		for _, l := range st.Lines {
			if strings.Contains(l.Text, substr) {
				return l.Text
			}
		}
		if time.Now().After(deadline) {
			var all []string
			for _, l := range st.Lines {
				all = append(all, l.Text)
			}
			t.Fatalf("等不到含 %q 的日志行，现有：\n%s", substr, strings.Join(all, "\n"))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
