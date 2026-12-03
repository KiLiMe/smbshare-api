package logbook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 会话头要带完整日期：日志文件跨天，只有时分秒分不清先后。
func TestOpenWritesSessionHeader(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "smbshare.log") // 目录不存在也要建出来
	s, err := Open(p)
	if err != nil {
		t.Fatalf("打开失败：%v", err)
	}
	s.Put("12:00:00 INFO 监听 :445")
	if err := s.Close(); err != nil {
		t.Fatalf("关闭失败：%v", err)
	}

	body := readFile(t, p)
	if !strings.Contains(body, "会话开始") {
		t.Errorf("缺会话头：%q", body)
	}
	if !strings.Contains(body, "12:00:00 INFO 监听 :445") {
		t.Errorf("行没落盘：%q", body)
	}
	// 会话头要能看出日期，所以不能只有 15:04:05 那种写法。
	if !strings.Contains(body, "/") && !strings.Contains(body, "-") {
		t.Errorf("会话头没有日期：%q", body)
	}
}

// Close 要把队列里剩下的行冲完：关窗时最后几行最可能是原因所在。
func TestCloseFlushesQueuedLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "smbshare.log")
	s, err := Open(p)
	if err != nil {
		t.Fatalf("打开失败：%v", err)
	}
	for i := 0; i < 100; i++ {
		s.Put("12:00:00 INFO 行")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭失败：%v", err)
	}
	if n := strings.Count(readFile(t, p), "行"); n != 100 {
		t.Fatalf("队列里 100 行只落了 %d 行", n)
	}
	// Close 可以重复调用：关窗与信号处理都可能各叫一次。
	if err := s.Close(); err != nil {
		t.Fatalf("第二次关闭失败：%v", err)
	}
	// 关掉之后再 Put 不该 panic（界面与后台协程会撞上这个时刻）。
	s.Put("12:00:01 INFO 迟到的一行")
}

// 超过上限就把旧的滚成 .old，只留一代，且新文件开头有交代。
func TestRotateKeepsOneGeneration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "smbshare.log")
	s, err := openFile(p, 200)
	if err != nil {
		t.Fatalf("打开失败：%v", err)
	}
	for i := 0; i < 20; i++ {
		s.Put(strings.Repeat("x", 40))
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭失败：%v", err)
	}
	old := p + ".old"
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("超限了却没轮转出 .old：%v", err)
	}
	if body := readFile(t, p); !strings.Contains(body, "轮转") {
		t.Errorf("新文件开头没有轮转标记：%q", body)
	}
	for i := 0; i < 20; i++ { // 再写一轮：.old 只留一代，不会出现 .old.1
		s.Put(strings.Repeat("y", 40))
	}
	_ = s.Close()
	entries, err := os.ReadDir(filepath.Dir(p))
	if err != nil {
		t.Fatalf("列目录失败：%v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 2 {
		t.Fatalf("只该有 %s 与 %s.old，实际 %v", filepath.Base(p), filepath.Base(p), names)
	}
}

// 目录建不出来时要把原因说清，而不是只报一句「失败」：
// 界面与终端都会把这句原文转给人看。
func TestOpenReportsPathOnFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatalf("造文件失败：%v", err)
	}
	// blocker 是个文件，它下面建不出目录来。
	_, err := Open(filepath.Join(blocker, "smbshare.log"))
	if err == nil {
		t.Fatal("应当打不开")
	}
	if !strings.Contains(err.Error(), "建日志目录") {
		t.Errorf("错误要说清哪一步失败：%v", err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", p, err)
	}
	return string(b)
}
