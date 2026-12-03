package share_test

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/KiLiMe/smbshare-api/share"
)

// 这份文件名清单是给「文件名按 rune 编 UTF-16LE」那个补丁用的锁。
//
// 上游（servesmb v1.0.2 及 fork 的 v1.0.3-smb1refuse.1）在 QUERY_DIRECTORY 与
// 三处 QUERY_INFO 里手写 `make([]byte, len(s)*2)` + `for i, r := range s`：range
// 给的是字节偏移，被当成 UTF-16 单元下标，于是每个非 ASCII 字符后面留一串
// 0x0000，客户端读名字遇到第一个 NUL 就停——列表里中文名只剩第一个字。
//
// 摘掉 go.mod 里那条 replace，这个用例必红（客户端拿到的是 "中"、"简" 这种半截名）。
func TestUnicodeNamesSurviveListing(t *testing.T) {
	names := []string{
		"中文文件.txt",
		"简体说明.md",
		"混合 name 与空格.txt",
		"𝄞音符.txt", // BMP 之外：要编成代理对
		"ascii.txt",
	}
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatalf("写 %q：%v", n, err)
		}
	}

	addr := start(t, share.Options{Dir: dir, Share: "pxe", User: "pxe", Pass: "pxe", ReadOnly: true})
	cl, err := mount(t, addr, "pxe", "pxe", "pxe")
	if err != nil {
		t.Fatalf("挂载失败：%v", err)
	}

	entries, err := cl.ReadDir("")
	if err != nil {
		t.Fatalf("列目录：%v", err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	sort.Strings(got)

	want := append([]string(nil), names...)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("目录项数量 = %d（%q），想要 %d（%q）", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 项是 %q，想要 %q；整份列表：%q", i, got[i], want[i], got)
		}
	}

	// 名字能列出来还不够：按中文名打开文件这一路（CREATE 解 UTF-16LE）也得通。
	body, err := cl.ReadFile("中文文件.txt")
	if err != nil {
		t.Fatalf("按中文名读文件：%v", err)
	}
	if string(body) != "x" {
		t.Fatalf("读到的内容不对：%q", body)
	}
}
