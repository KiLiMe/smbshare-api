// Package cli 是终端出口：把参数变成一次运行、一份诊断或一次探测，并打印结果。
//
// 图形界面（main.go）不走这里——它有自己的状态机和提示条。这里只服务无界面
// 入口，所以所有输出都写调用方传进来的 out/errOut，绝不碰 os.Stdout：
// deps_test.go 的 TestInternalNoDirectPrint 守着这一条。
package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/KiLiMe/smbshare-api/settings"
	"github.com/KiLiMe/smbshare-api/share"
)

// Result 是一次命令的结果：Code 是退出码，0 表示成功。
type Result struct {
	Code int
}

const usage = `用法：smbd [子命令] [参数]

子命令：
  serve    起共享并打印日志（默认；不给子命令、直接写参数时等价于 serve）
  diag     只检查参数与环境，不启动任何东西
  probe    短暂起一次共享，用真客户端自检后停掉
  mcp      以 MCP 服务端运行（JSON-RPC 走 stdin/stdout），供 AI 客户端调用
  config   打印配置文件的路径与内容
  version  打印版本
  help     打印这段说明

公共参数：
  -dir      要共享的本地目录（默认 .）
  -share    共享名（默认 pxe）
  -user     NTLM 用户名（默认 pxe）
  -pass     口令。默认读环境变量 SMBSHARE_PASS：写在命令行上会留在 ps 和历史里
  -addr     监听地址（默认 :445）
  -writable 允许客户端写入/删除（默认只读）
  -no-config 不读也不写配置文件（排查「为什么默认值和上次不一样」时用）

diag 与 probe 另有：
  -json     以 JSON 输出，给脚本和 AI 读

退出码：0 成功，1 检查或探测失败，2 用法错误。
`

// Run 执行一次命令行，返回退出码所在的结果。
//
// in 只给 `mcp` 子命令用（它就是 MCP 那条流）；其余子命令不读标准输入。
func Run(args []string, in io.Reader, out, errOut io.Writer) Result {
	if len(args) == 0 {
		return serve(nil, out, errOut)
	}
	switch cmd := args[0]; {
	case cmd == "help", cmd == "-h", cmd == "--help", cmd == "-help":
		fmt.Fprint(out, usage)
		return Result{}
	case cmd == "version":
		return version(out)
	case cmd == "serve":
		return serve(args[1:], out, errOut)
	case cmd == "diag":
		return diag(args[1:], out, errOut)
	case cmd == "probe":
		return probe(args[1:], out, errOut)
	case cmd == "mcp":
		return serveMCP(args[1:], in, out, errOut)
	case cmd == "config":
		return configCmd(args[1:], out, errOut)
	case strings.HasPrefix(cmd, "-"):
		// 老用法：smbd -dir X -addr :4450，等价于 serve。
		return serve(args, out, errOut)
	default:
		fmt.Fprintf(errOut, "未知子命令 %q\n\n%s", cmd, usage)
		return Result{Code: 2}
	}
}

// flags 是 serve/diag/probe 共用的参数；默认值只在这里写一遍。
type flags struct {
	dir      *string
	share    *string
	user     *string
	pass     *string
	addr     *string
	writable *bool
	json     *bool
	noConfig *bool
	// set 记着哪几个 flag 是命令行上真写了的：配置文件里的值只填没写的那些，
	// 否则「显式指定」会被上次存下的值悄悄盖掉。
	set map[string]bool
}

// newFlags 建一个不往 stderr 打字的 FlagSet：用法错误由 Run 自己报，
// 免得 flag 的输出和我们的提示混在一起。
func newFlags(name string) (*flag.FlagSet, *flags) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	f := &flags{
		dir:      fs.String("dir", ".", "要共享的本地目录"),
		share:    fs.String("share", "pxe", "共享名"),
		user:     fs.String("user", "pxe", "NTLM 用户名"),
		pass:     fs.String("pass", os.Getenv("SMBSHARE_PASS"), "NTLM 口令（默认读环境变量 SMBSHARE_PASS）"),
		addr:     fs.String("addr", ":445", "监听地址"),
		writable: fs.Bool("writable", false, "允许客户端写入/删除（默认只读）"),
		json:     fs.Bool("json", false, "以 JSON 输出"),
		noConfig: fs.Bool("no-config", false, "不读也不写配置文件"),
		set:      map[string]bool{},
	}
	return fs, f
}

// parse 解析参数，失败时已经把原因打到 errOut，返回的 ok 为 false。
func (f *flags) parse(fs *flag.FlagSet, args []string, errOut io.Writer) (code int, ok bool) {
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			fmt.Fprint(errOut, usage)
			return 2, false
		}
		fmt.Fprintf(errOut, "%v\n", err)
		return 2, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "多余的参数：%s\n", strings.Join(fs.Args(), " "))
		return 2, false
	}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })
	return 0, true
}

// adopt 把配置文件里的取值填成默认值：命令行上写了的 flag 不动。
//
// 读不出来只提示一句就继续——配置坏了不该让人开不了程序。
func (f *flags) adopt(errOut io.Writer) {
	if *f.noConfig {
		return
	}
	s, err := settings.Load()
	if err != nil {
		fmt.Fprintf(errOut, "配置文件读不了，这次用默认值：%v\n", err)
	}
	if !f.set["dir"] && s.Dir != "" {
		*f.dir = s.Dir
	}
	if !f.set["share"] && s.Share != "" {
		*f.share = s.Share
	}
	if !f.set["user"] && s.User != "" {
		*f.user = s.User
	}
	if !f.set["addr"] && s.Addr != "" {
		*f.addr = s.Addr
	}
	if !f.set["writable"] {
		*f.writable = s.Writable
	}
}

// remember 把这次生效的参数记下来，下次就是默认值。
//
// 只记不带口令的那几项：口令落盘等于交给任何能读这个文件的人。
// 存不下只是提示一句——配置写不进去不该让正在跑的共享停掉。
func (f *flags) remember(errOut io.Writer) {
	if *f.noConfig {
		return
	}
	s := settings.Settings{
		Dir: *f.dir, Share: *f.share, User: *f.user,
		Addr: *f.addr, Writable: *f.writable,
	}
	if err := settings.Save(s); err != nil {
		fmt.Fprintf(errOut, "设置没能存下来（不影响这次运行）：%v\n", err)
	}
}

// options 把参数收成 share.Options。
func (f *flags) options() share.Options {
	return share.Options{
		Dir: *f.dir, Share: *f.share, User: *f.user, Pass: *f.pass,
		Addr: *f.addr, ReadOnly: !*f.writable,
	}
}

// serve 起共享、把日志逐行打到 out，直到收到 SIGINT/SIGTERM。
func serve(args []string, out, errOut io.Writer) Result {
	fs, f := newFlags("smbd")
	if code, ok := f.parse(fs, args, errOut); !ok {
		return Result{Code: code}
	}
	f.adopt(errOut)
	o := f.options()
	if o.Pass == "" {
		// 与老行为一致：没给口令就回退默认值，并明确说一句。
		o.Pass = "pxe"
		fmt.Fprintln(errOut, "警告：没给口令，回退成默认 pxe；建议用 SMBSHARE_PASS 环境变量传。")
	}

	s := share.New()
	if err := s.LogToDefault(); err != nil {
		fmt.Fprintln(errOut, err) // 打不开不算错：共享是主功能，日志是留痕
	}
	defer s.CloseLog()
	if err := s.Start(o); err != nil {
		fmt.Fprintln(errOut, err)
		return Result{Code: 1}
	}
	defer s.Stop()
	f.remember(errOut)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var seen uint64 // 已打印到哪条日志；用序号而不是长度，缓冲裁剪后也不会错位
	for {
		select {
		case <-stop:
			return Result{}
		case <-ticker.C:
			st := s.Status()
			if lines, dropped := st.Since(seen); len(lines) > 0 || dropped > 0 {
				if dropped > 0 {
					fmt.Fprintf(out, "……（省略 %d 行）\n", dropped)
				}
				for _, l := range lines {
					fmt.Fprintln(out, l.Text)
				}
				seen = st.LastSeq
			}
			if !st.Running && !st.Starting && st.Err != nil {
				fmt.Fprintln(errOut, "服务已退出：", st.Err)
				return Result{Code: 1}
			}
		}
	}
}

// version 打印版本、Go 版本与构建修订，供报告问题时报上来。
func version(out io.Writer) Result {
	fmt.Fprintf(out, "smbd (smbshare) %s %s %s/%s\n", revision(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
	return Result{}
}

// revision 取构建时的 VCS 修订；没编进版本信息时给出可读的占位。
func revision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(devel)"
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			if len(s.Value) > 12 {
				return s.Value[:12]
			}
			return s.Value
		}
	}
	return "(devel)"
}
