package share_test

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hirochachacha/go-smb2"

	"github.com/KiLiMe/smbshare-api/share"
)

// freeAddr 借一个当前空闲的本地端口：测试并行时不抢固定的 445。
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

// start 起一个共享并在测试结束时停掉；返回实际监听地址。
// Start 现在会等到端口真的能连上才返回，所以不需要再自己轮询。
func start(t *testing.T, o share.Options) string {
	t.Helper()
	if o.Addr == "" {
		o.Addr = freeAddr(t)
	}
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)
	return o.Addr
}

// prepare 准备一个待共享的目录。
func prepare(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello over smb\n"), 0o644); err != nil {
		t.Fatalf("写测试文件：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "second.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("写测试文件：%v", err)
	}
	return dir
}

// mount 用 go-smb2 客户端挂载共享；失败时返回错误而不是直接 Fatal，
// 好让「错误口令必须失败」这类用例自己判断。
func mount(t *testing.T, addr, shareName, user, pass string) (*smb2.Share, error) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	d := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: user, Password: pass}}
	sess, err := d.Dial(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	fs, err := sess.Mount(`\\127.0.0.1\` + shareName)
	if err != nil {
		_ = sess.Logoff()
		_ = conn.Close()
		return nil, err
	}
	t.Cleanup(func() {
		_ = fs.Umount()
		_ = sess.Logoff()
		_ = conn.Close()
	})
	return fs, nil
}

func TestServeWithNTLM(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true})

	cl, err := mount(t, addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("正确口令应当能挂载：%v", err)
	}
	body, err := cl.ReadFile("hello.txt")
	if err != nil {
		t.Fatalf("读文件：%v", err)
	}
	if string(body) != "hello over smb\n" {
		t.Fatalf("读到的内容不对：%q", body)
	}
	entries, err := cl.ReadDir("")
	if err != nil {
		t.Fatalf("列目录：%v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("目录项数量 = %d，想要 2", len(entries))
	}
}

func TestRejectWrongPassword(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe"})

	if _, err := mount(t, addr, "pxe", "pxe", "wrong"); err == nil {
		t.Fatal("错误口令不该挂载成功")
	}
}

func TestRejectUnknownUserWithEmptyPassword(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe"})
	if _, err := mount(t, addr, "pxe", "unknown", ""); err == nil {
		t.Fatal("未知用户不能用空口令挂载")
	}
}

// TestReadOnlyRejectsWrites 是只读包装的核心用例：写、建、删、改名、截断全要失败，
// 而且磁盘上的内容一个字节都不能变。
func TestReadOnlyRejectsWrites(t *testing.T) {
	dir := prepare(t)
	addr := start(t, share.Options{Dir: dir, Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true})

	cl, err := mount(t, addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("挂载：%v", err)
	}

	if _, err := cl.Create("new.txt"); !errors.Is(err, os.ErrPermission) {
		t.Errorf("只读共享创建应返回权限错误，得到 %v", err)
	}
	if err := cl.WriteFile("hello.txt", []byte("pwned"), 0o644); err == nil {
		t.Error("只读共享不该允许覆盖已存在的文件")
	}
	// 库不看 DesiredAccess，所以 O_RDWR 打开可能成功；真正要挡的是写本身。
	if f, err := cl.OpenFile("hello.txt", os.O_RDWR, 0); err == nil {
		if _, werr := f.Write([]byte("pwned")); werr == nil {
			t.Error("只读共享不该允许写入已打开的文件")
		}
		_ = f.Close()
	}
	if err := cl.Mkdir("evil", 0o755); err == nil {
		t.Error("只读共享不该允许建目录")
	}
	if err := cl.Remove("hello.txt"); err == nil {
		t.Error("只读共享不该允许删除")
	}
	if err := cl.Rename("hello.txt", "moved.txt"); !errors.Is(err, os.ErrPermission) {
		t.Errorf("只读共享改名应返回权限错误，得到 %v", err)
	}

	// 顺手确认「报错」不是「悄悄降级成写成功」。
	if body, err := os.ReadFile(filepath.Join(dir, "hello.txt")); err != nil || string(body) != "hello over smb\n" {
		t.Fatalf("磁盘内容被改了：%q, %v", body, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录：%v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("目录项数量 = %d，想要 2（只读共享不该新增/删除任何东西）", len(entries))
	}
}

// TestWritableAllowsWrite 证明 ReadOnly 这个开关真的双向生效。
func TestWritableAllowsWrite(t *testing.T) {
	dir := prepare(t)
	addr := start(t, share.Options{Dir: dir, Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: false})

	cl, err := mount(t, addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("挂载：%v", err)
	}
	f, err := cl.Create("new.txt")
	if err != nil {
		t.Fatalf("可写共享应当允许创建：%v", err)
	}
	if _, err := f.Write([]byte("written over smb")); err != nil {
		t.Fatalf("写入：%v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("关闭：%v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "new.txt"))
	if err != nil || string(body) != "written over smb" {
		t.Fatalf("磁盘上没看到写入的内容：%q, %v", body, err)
	}
	if err := cl.Remove("new.txt"); err != nil {
		t.Fatalf("可写共享应当允许删除：%v", err)
	}
}

// TestReadCaseInsensitive：Windows 客户端不管大小写，Linux 后端管。
func TestReadCaseInsensitive(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true})

	cl, err := mount(t, addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("挂载：%v", err)
	}
	body, err := cl.ReadFile("HELLO.TXT")
	if err != nil {
		t.Fatalf("大写文件名也应当能读到：%v", err)
	}
	if string(body) != "hello over smb\n" {
		t.Fatalf("读到的内容不对：%q", body)
	}
}

// TestStartTwice：第二次应当立刻拿到 ErrRunning，而不是把状态搅乱。
func TestStartTwice(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", Addr: freeAddr(t)}
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	t.Cleanup(s.Stop)
	if err := s.Start(o); !errors.Is(err, share.ErrRunning) {
		t.Fatalf("第二次 Start 的错误 = %v，想要 ErrRunning", err)
	}
	if !s.Status().Running {
		t.Fatal("重复 Start 失败不该把服务停掉")
	}
}

// TestStopThenStart 是回归用例：以前 Stop 不等旧监听收尾，紧接着 Start 会撞 EADDRINUSE。
func TestStopThenStart(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", Addr: freeAddr(t)}
	s := share.New()
	for i := 1; i <= 3; i++ {
		if err := s.Start(o); err != nil {
			t.Fatalf("第 %d 轮启动失败：%v", i, err)
		}
		s.Stop()
		if st := s.Status(); st.Running || st.Starting {
			t.Fatalf("第 %d 轮 Stop 之后状态没回到未运行：%+v", i, st)
		}
	}
}

func TestStopClosesClientConnections(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", Addr: freeAddr(t)}
	s := share.New()
	if err := s.Start(o); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	conn, err := net.Dial("tcp", o.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	response := exchange(t, conn, smb2NegotiateFrame(0x0210))
	checkNegotiate(t, response, 0x0210)

	s.Stop()
	if n, err := conn.Read(make([]byte, 1)); err == nil || n != 0 {
		t.Fatalf("连接未关闭，收到 %d 字节，错误 %v", n, err)
	} else if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatalf("等待连接关闭超时：%v", err)
	}

	// 连接是我们自己扭断的：不该逐条报「断开」，否则每次停止都是一片 WARN。
	for _, l := range s.Status().Lines {
		if strings.Contains(l.Text, "断开") {
			t.Errorf("停止时不该报连接断开：%s", l.Text)
		}
	}
}

// TestPortInUse：端口被占时 Start 要同步返回可读的错误。
func TestPortInUse(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", Addr: freeAddr(t)}
	first := share.New()
	if err := first.Start(o); err != nil {
		t.Fatalf("第一个共享应当起得来：%v", err)
	}
	t.Cleanup(first.Stop)

	second := share.New()
	err := second.Start(o)
	if err == nil {
		second.Stop()
		t.Fatal("同一端口上第二个共享不该启动成功")
	}
	if !strings.Contains(err.Error(), "占用") {
		t.Fatalf("端口冲突的提示应当说明被占用：%v", err)
	}
	if second.Status().Running {
		t.Error("启动失败后不该显示在运行")
	}
}

// TestFailedStartLeavesNoStuckError：启动失败的错误只报一次。
//
// 以前 Start 返回错误的同时 serve 也把同一个错误写进 Status.Err 并打一行 ERROR 日志，
// 界面于是三处同响（状态行 + 提示条 + 日志），截图里看着像出了三个问题。
func TestFailedStartLeavesNoStuckError(t *testing.T) {
	o := share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", Addr: freeAddr(t)}
	first := share.New()
	if err := first.Start(o); err != nil {
		t.Fatalf("第一个共享应当起得来：%v", err)
	}
	t.Cleanup(first.Stop)

	second := share.New()
	if err := second.Start(o); err == nil {
		second.Stop()
		t.Fatal("端口被占时应当启动失败")
	}
	st := second.Status()
	if st.Err != nil {
		t.Fatalf("启动失败不该在 Status.Err 里再存一份：%v", st.Err)
	}
	if st.Running || st.Starting {
		t.Fatalf("启动失败后状态不对：%+v", st)
	}
	for _, l := range st.Lines {
		if strings.Contains(l.Text, "ERROR") {
			t.Fatalf("启动失败不该再写 ERROR 日志（界面会重复提示）：%q", l.Text)
		}
	}
}

// TestStatusLogs：日志带时间与级别，序号单调递增且与 LastSeq 对齐。
func TestStatusLogs(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true})
	if _, err := mount(t, addr, "pxe", "pxe", "pxe"); err != nil {
		t.Fatalf("挂载：%v", err)
	}

	s := share.New()
	if err := s.Start(share.Options{Dir: prepare(t), Share: "pxe", User: "pxe", Pass: "pxe", Addr: freeAddr(t), ReadOnly: true}); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	defer s.Stop()

	st := s.Status()
	if st.LastSeq == 0 || len(st.Lines) == 0 {
		t.Fatal("启动后应当有日志")
	}
	if st.LastSeq != uint64(len(st.Lines)) {
		t.Fatalf("LastSeq = %d，日志行数 = %d（没裁剪时应当相等）", st.LastSeq, len(st.Lines))
	}
	if last := st.Lines[len(st.Lines)-1]; last.Seq != st.LastSeq {
		t.Fatalf("最后一行序号 = %d，LastSeq = %d", last.Seq, st.LastSeq)
	}
	for i := 1; i < len(st.Lines); i++ {
		if st.Lines[i].Seq <= st.Lines[i-1].Seq {
			t.Fatalf("日志序号没有递增：%d 之后是 %d", st.Lines[i-1].Seq, st.Lines[i].Seq)
		}
	}
	if !strings.Contains(st.Lines[0].Text, "INFO") {
		t.Fatalf("日志行应当带级别：%q", st.Lines[0].Text)
	}
}

func TestStartRejectsBadOptions(t *testing.T) {
	s := share.New()
	for _, tc := range []struct {
		name string
		opts share.Options
		want string
	}{
		{"空目录", share.Options{Share: "pxe", User: "pxe"}, "共享目录不能为空"},
		{"目录不存在", share.Options{Dir: filepath.Join(t.TempDir(), "nope"), Share: "pxe", User: "pxe"}, "共享目录不可用"},
		{"空共享名", share.Options{Dir: t.TempDir(), User: "pxe"}, "共享名不能为空"},
		{"共享名带斜杠", share.Options{Dir: t.TempDir(), Share: `a\b`, User: "pxe"}, "不能包含"},
		{"保留共享名", share.Options{Dir: t.TempDir(), Share: "IPC$", User: "pxe"}, "IPC$"},
		{"空用户名", share.Options{Dir: t.TempDir(), Share: "pxe"}, "用户名不能为空"},
		{"用户名带域", share.Options{Dir: t.TempDir(), Share: "pxe", User: `HOST\pxe`}, "不能包含"},
		{"地址缺端口", share.Options{Dir: t.TempDir(), Share: "pxe", User: "pxe", Addr: "0.0.0.0"}, "监听地址不合法"},
	} {
		err := s.Start(tc.opts)
		if err == nil {
			t.Errorf("%s：应当报错", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s：错误 = %q，想要包含 %q", tc.name, err, tc.want)
		}
	}
	if s.Status().Running {
		t.Error("参数不合法时不该进入运行状态")
	}
}
