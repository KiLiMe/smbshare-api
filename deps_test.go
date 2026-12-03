package api_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 分层是硬规则（见 AGENTS.md 约定 1、6、7），靠人眼守不住，所以机械校验。
// 规则变了就改这里，别在 review 里靠眼力。
//
// 本仓库是「服务层」：它不知道自己会被谁驱动，既不能沾界面库（mygo），也不能
// 让配置、路径这些叶子层反过来依赖 share。界面侧的引用方向由 smbshare-ui 的
// deps_test.go 校验——那边能看见两边，这边只看自己。

// bannedImports 是本仓库的包不许 import 的包，值是给人看的原因。
var bannedImports = []struct {
	pkg    string // 命中的包路径
	prefix string // 该规则作用于 import 路径以此开头的包
	sub    bool   // true 表示连子包一起禁（log 不禁 log/slog：结构化日志是接口，不是打印）
	why    string
}{
	{"github.com/egoist/mygo", "github.com/KiLiMe/smbshare-api", true, "服务层与界面解耦：本仓库不得依赖任何界面库"},

	// 配置是叶子层：它只该知道「文件和目录在哪」，再往上都是反向依赖。
	{"github.com/KiLiMe/smbshare-api/share", "github.com/KiLiMe/smbshare-api/settings", true, "配置层不得依赖 share"},
	{"github.com/KiLiMe/smbshare-api/share", "github.com/KiLiMe/smbshare-api/paths", true, "路径层不得依赖 share"},
	{"github.com/KiLiMe/smbshare-api/share", "github.com/KiLiMe/smbshare-api/logbook", true, "日志层不得依赖 share"},
	{"github.com/KiLiMe/smbshare-api/priv", "github.com/KiLiMe/smbshare-api/paths", true, "路径层不得依赖权限层"},
}

// printing 是往控制台写的两种写法：不指定 writer 的 fmt.Print*，以及显式写
// os.Stdout/os.Stderr 的那种。
//
// 写进传进来的 io.Writer 不算：那可能是终端出口层在写自己的 out/errOut，
// 也可能是往 strings.Builder 里拼字符串——两者都不是「绕过回调直接打日志」。
var printing = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:fmt\.Print\w*|print|println)\s*\(`),
	regexp.MustCompile(`\b(?:fmt\.Fprint\w*|print|println)\s*\(\s*(?:os\.)?Std(?:out|err)\b`),
}

// pkg 是 go list 列出的一个包。
type pkg struct {
	path    string
	dir     string
	imports []string
}

// packages 列出本仓库除 cmd/ 外的包及其 import。cmd/ 是入口，允许往 stdout 写。
func packages(t *testing.T) []pkg {
	t.Helper()
	out, err := exec.Command("go", "list",
		"-f", `{{.ImportPath}}|{{.Dir}}|{{join .Imports ","}}`, "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list 失败：%v\n%s", err, out)
	}
	var pkgs []pkg
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(line, "|", 3)
		if len(f) != 3 {
			t.Fatalf("go list 输出无法解析：%q", line)
		}
		// cmd/ 是入口，允许往 stdout 写；仓库根这一层只放这份校验本身。
		if strings.Contains(f[0], "/cmd/") || f[0] == "github.com/KiLiMe/smbshare-api" {
			continue
		}
		p := pkg{path: f[0], dir: f[1]}
		if f[2] != "" {
			p.imports = strings.Split(f[2], ",")
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		t.Fatal("没有列出任何包：校验规则无从生效")
	}
	return pkgs
}

// TestImportDirection 校验包的 import 方向。
func TestImportDirection(t *testing.T) {
	for _, p := range packages(t) {
		for _, imp := range p.imports {
			for _, rule := range bannedImports {
				if !strings.HasPrefix(p.path, rule.prefix) {
					continue
				}
				if imp == rule.pkg || (rule.sub && strings.HasPrefix(imp, rule.pkg+"/")) {
					t.Errorf("%s import 了 %q：%s", p.path, imp, rule.why)
				}
			}
		}
	}
}

// TestNoDirectPrint 校验非入口包不直接往控制台写：输出只走调用方传进来的 writer，
// 否则界面版的日志面板收不到、脚本重定向也带不走。
func TestNoDirectPrint(t *testing.T) {
	for _, p := range packages(t) {
		files, err := filepath.Glob(filepath.Join(p.dir, "*.go"))
		if err != nil {
			t.Fatalf("列 %s 失败：%v", p.dir, err)
		}
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("读 %s 失败：%v", f, err)
			}
			for i, line := range strings.Split(string(src), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue
				}
				for _, re := range printing {
					if m := re.FindString(line); m != "" {
						t.Errorf("%s:%d 直接输出 %q：日志一律走 share 的回调", f, i+1, m)
					}
				}
			}
		}
	}
}

// TestPlatformFilePairs 校验平台差异是成对落地的：有 *_linux.go 就该有 *_other.go，
// 反过来也是。少一半时另一个平台会编译不过，或者悄悄少了实现。
func TestPlatformFilePairs(t *testing.T) {
	checked := 0
	for _, dir := range topDirs(t) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", dir, err)
		}
		present := map[string]bool{}
		for _, e := range entries {
			present[e.Name()] = true
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || strings.HasSuffix(name, "_test.go") {
				continue
			}
			var twin string
			switch {
			case strings.HasSuffix(name, "_linux.go"):
				twin = strings.TrimSuffix(name, "_linux.go") + "_other.go"
			case strings.HasSuffix(name, "_other.go"):
				twin = strings.TrimSuffix(name, "_other.go") + "_linux.go"
			default:
				continue
			}
			checked++
			if !present[twin] {
				t.Errorf("%s 缺少配对的 %s：平台差异要两个平台都落地", filepath.Join(dir, name), twin)
			}
		}
	}
	if checked == 0 {
		t.Fatal("没有找到任何平台后缀文件：校验规则无从生效")
	}
}

// topDirs 是仓库一层的源码目录（不含 cmd、build、.git 这些）。
func topDirs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读仓库根失败：%v", err)
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		switch e.Name() {
		case "cmd", "build", "Scripts":
			continue
		}
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dirs = append(dirs, e.Name())
	}
	return dirs
}

// TestPrintRuleCatchesConsole 校验打印规则本身：它松到不管 strings.Builder，
// 但必须紧到抓住真往控制台写的两种形式。规则写错时这里先失败，而不是等到
// 某个包悄悄往 stdout 打了东西。
func TestPrintRuleCatchesConsole(t *testing.T) {
	for _, c := range []struct {
		line string
		want bool
	}{
		{`fmt.Printf("%d\n", n)`, true},
		{`fmt.Println("x")`, true},
		{`fmt.Print(err)`, true},
		{`println("x")`, true},
		{`fmt.Fprintln(os.Stderr, err)`, true},
		{`fmt.Fprintf(os.Stdout, "%s", s)`, true},
		{`fmt.Fprintf(&b, "省略 %d 行", n)`, false},
		{`fmt.Fprintf(w, "结论：%s", s)`, false},
		{`b.WriteString("x")`, false},
		{`t.Errorf("x %v", err)`, false},
	} {
		got := false
		for _, re := range printing {
			if re.FindString(c.line) != "" {
				got = true
			}
		}
		if got != c.want {
			t.Errorf("%q：想要 %v，实际 %v", c.line, c.want, got)
		}
	}
}

// TestMCPStaysStandardLibrary 校验协议层不沾本项目的任何包。
//
// mcp 是一份可整体搬走的协议实现（与 wt-go 的同名包同源），一旦它 import 了
// share 或其它本仓库的包，就再也没法复用到别的项目上——而「能搬走」正是它
// 值得存在的理由。标准库以外的第三方包同样不许：那会把依赖树带进来。
func TestMCPStaysStandardLibrary(t *testing.T) {
	const target = "github.com/KiLiMe/smbshare-api/mcp"
	for _, p := range packages(t) {
		if p.path != target {
			continue
		}
		for _, imp := range p.imports {
			first := strings.SplitN(imp, "/", 2)[0]
			own := strings.HasPrefix(imp, "github.com/KiLiMe/smbshare-api")
			external := strings.Contains(first, ".")
			if own || external {
				t.Errorf("%s import 了 %q：协议层只许用标准库，好整个搬走", target, imp)
			}
		}
		return
	}
	t.Fatalf("没有找到 %s：校验无从生效", target)
}
