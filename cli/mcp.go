package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/KiLiMe/smbshare-api/mcp"
	"github.com/KiLiMe/smbshare-api/share"
	"github.com/KiLiMe/smbshare-api/smoketest"
)

// Boundary: `smbd mcp` —— 把共享的起停与诊断暴露成 MCP 工具，让 AI 客户端
// 直接调，而不是拼命令行。协议层在 mcp，这里只放工具本身。

// instructions 是 initialize 时给客户端看的说明书。
//
// 第一句就说明先调哪个工具，因为模型通常在 tools/list 之后立刻做决定；
// 「共享由本进程持有」这一句必须写，否则客户端会把这里当成常驻服务用。
const instructions = `smbd 把本机的一个目录通过 SMB 共享出去，主要给 WinPE 和 Windows 客户端用。

先调 smbd_status 看当前状态和参数自检；要确认「真能挂载」时调 smbd_probe
（它用一个真客户端从外面验认证、列目录、读文件、只读拒绝和错误口令）。

共享由这个进程持有：MCP 会话结束时（stdin 关闭）共享会被停掉，别把这里当常驻服务。

口令不经过工具参数，只从启动本进程的环境变量 SMBSHARE_PASS 读。没有它时
smbd_start 会失败并说明原因——这是故意的：工具参数会进客户端日志和模型上下文。

445 是特权端口，本进程不提权。用它一般会失败，错误里给了 setcap / sysctl 两条路。`

// session 是一个 MCP 会话持有的共享。
//
// 工具由 Serve 逐条调用，所以不用加锁；share.Server 自己保证并发安全。
type session struct {
	srv  *share.Server
	opts share.Options // 上一次启动用的参数；没启动过时是命令行给的默认值
	// remember 把生效的参数记进配置文件；由 serveMCP 填，-no-config 时是空操作。
	remember func()
}

// serveMCP 把 stdin/stdout 变成一条 MCP 流，直到对端关闭。
func serveMCP(args []string, in io.Reader, out, errOut io.Writer) Result {
	fs, f := newFlags("mcp")
	if code, ok := f.parse(fs, args, errOut); !ok {
		return Result{Code: code}
	}
	f.adopt(errOut)
	s := &session{srv: share.New(), opts: f.options(), remember: func() { f.remember(errOut) }}
	if err := s.srv.LogToDefault(); err != nil {
		fmt.Fprintln(errOut, err) // 不打日志不影响会话
	}
	defer s.srv.CloseLog()
	// 会话结束就停共享：留一个没人管的监听端口，比少一个常驻服务更难排查。
	defer s.srv.Stop()

	srv := &mcp.Server{
		Name:         "smbd",
		Version:      revision(),
		Instructions: instructions,
		Tools:        s.tools(),
		Resources:    s.resources(),
		In:           in,
		Out:          out,
		// 协议层提示走 stderr：stdout 只走协议。
		Logf: func(format string, a ...any) {
			fmt.Fprintf(errOut, "mcp: "+format+"\n", a...)
		},
	}
	if err := srv.Serve(); err != nil {
		fmt.Fprintln(errOut, err)
		return Result{Code: 1}
	}
	return Result{}
}

// tools 是这个服务端发布的工具。名字统一 smbd_ 前缀，免得和客户端别的服务撞。
func (s *session) tools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name:  "smbd_status",
			Title: "共享状态与自检",
			Description: "返回当前共享的参数、运行状态和逐项自检结果（目录、共享名、用户名、" +
				"地址、口令、端口）。不启动任何东西，先调它。",
			Schema: mcp.ObjectSchema(nil, nil),
			Run: func(map[string]any) (string, error) {
				return mcp.JSON(s.srv.Diagnose(s.opts))
			},
		},
		{
			Name:  "smbd_start",
			Title: "启动共享",
			Description: "启动一个 SMB 共享。参数缺省时用启动本进程时的命令行取值。" +
				"口令不在这里传：它只从环境变量 SMBSHARE_PASS 读。已经启动时返回错误，" +
				"先调 smbd_stop。",
			Schema: mcp.ObjectSchema(map[string]any{
				"dir":      mcp.Prop("string", "要共享的本地目录（绝对路径更稳）"),
				"share":    mcp.Prop("string", "共享名，客户端访问 \\\\主机\\<共享名>"),
				"user":     mcp.Prop("string", "NTLM 用户名；Win10/11 默认禁用来宾共享，必填"),
				"addr":     mcp.Prop("string", "监听地址，缺省 :445"),
				"readonly": mcp.Prop("boolean", "只读共享，缺省 true。设成 false 才能写入"),
			}, nil),
			Run: s.start,
		},
		{
			Name:        "smbd_stop",
			Title:       "停止共享",
			Description: "停掉当前共享并释放端口。本来就没在运行时也返回成功。",
			Schema:      mcp.ObjectSchema(nil, nil),
			Run: func(map[string]any) (string, error) {
				if !s.srv.Status().Running && !s.srv.Status().Starting {
					return "本来就没在运行", nil
				}
				s.srv.Stop()
				return "已停止", nil
			},
		},
		{
			Name:  "smbd_probe",
			Title: "端到端探测",
			Description: "用真 SMB 客户端从外面验一遍：连接、认证、挂载、列目录、读文件、" +
				"写权限（只读共享验拒绝）、错误口令被拒。共享没在运行时自己起一个、验完停掉。" +
				"这是「Start 返回 nil」之外唯一能证明它真能用的办法。",
			Schema: mcp.ObjectSchema(map[string]any{
				"dir":      mcp.Prop("string", "要共享的本地目录；共享已在运行时忽略"),
				"share":    mcp.Prop("string", "共享名；共享已在运行时忽略"),
				"user":     mcp.Prop("string", "NTLM 用户名；共享已在运行时忽略"),
				"addr":     mcp.Prop("string", "监听地址；共享已在运行时忽略"),
				"readonly": mcp.Prop("boolean", "只读共享，缺省 true；共享已在运行时忽略"),
			}, nil),
			Run: s.probe,
		},
		{
			Name:        "smbd_logs",
			Title:       "最近日志",
			Description: "返回服务最近的日志行（旧的在前）。日志含库的输出与错误，排查连接问题时看它。",
			Schema: mcp.ObjectSchema(map[string]any{
				"lines": mcp.Prop("integer", "返回多少行，缺省 40，范围 1..500"),
			}, nil),
			Run: s.logs,
		},
	}
}

// resources 把状态也挂成一个可读资源，客户端可以主动轮询而不必调工具。
func (s *session) resources() []mcp.Resource {
	return []mcp.Resource{{
		URI:         "smbd://status",
		Name:        "status",
		Description: "当前共享的状态与自检，与 smbd_status 相同",
		MimeType:    "application/json",
		Read: func() (string, error) {
			return mcp.JSON(s.srv.Diagnose(s.opts))
		},
	}}
}

func (s *session) start(args map[string]any) (string, error) {
	if st := s.srv.Status(); st.Running || st.Starting {
		return "", errors.New("共享已经在运行；先调 smbd_stop，或用 smbd_status 看当前参数")
	}
	o := s.options(args)
	if o.Pass == "" {
		return "", errors.New("没有口令：启动本进程时用环境变量 SMBSHARE_PASS 传。" +
			"工具参数不收回令——它会进客户端日志和模型上下文")
	}
	if err := s.srv.Start(o); err != nil {
		return "", err
	}
	s.opts = o
	s.remember()
	return mcp.JSON(s.srv.Diagnose(o))
}

func (s *session) probe(args map[string]any) (string, error) {
	o := s.opts
	started := false
	if !s.srv.Status().Running {
		o = s.options(args)
		if o.Pass == "" {
			return "", errors.New("没有口令：启动本进程时用环境变量 SMBSHARE_PASS 传")
		}
		if err := s.srv.Start(o); err != nil {
			return "", err
		}
		s.opts = o
		started = true
	}

	res := smoketest.Run(smoketest.Config{
		Addr:     s.srv.Diagnose(o).Dial,
		Share:    o.Share,
		User:     o.User,
		Pass:     o.Pass,
		ReadOnly: o.ReadOnly,
	})
	// 只为这次探测起的服务，验完就停：留着它等于让探测改变会话状态。
	if started {
		s.srv.Stop()
	}
	if !res.OK {
		// 返回正文 + 错误：客户端两样都显示，失败的那几项才不会被吞掉。
		text, _ := mcp.JSON(res)
		return text, errors.New(res.String())
	}
	return mcp.JSON(res)
}

func (s *session) logs(args map[string]any) (string, error) {
	n := mcp.ArgInt(args, "lines", 40, 1, 500)
	st := s.srv.Status()
	lines, dropped := st.Since(0)
	if len(lines) > n {
		dropped += len(lines) - n
		lines = lines[len(lines)-n:]
	}
	texts := make([]string, 0, len(lines))
	for _, l := range lines {
		texts = append(texts, l.Text)
	}
	return mcp.JSON(struct {
		Lines   []string `json:"lines"`
		Dropped int      `json:"dropped"` // 比要的还早、已经裁掉的条数
		LastSeq uint64   `json:"last_seq"`
	}{texts, dropped, st.LastSeq})
}

// options 把工具参数叠在上一次的参数上；没给的沿用旧值。
func (s *session) options(args map[string]any) share.Options {
	o := s.opts
	if v := mcp.ArgString(args, "dir", ""); v != "" {
		o.Dir = v
	}
	if v := mcp.ArgString(args, "share", ""); v != "" {
		o.Share = v
	}
	if v := mcp.ArgString(args, "user", ""); v != "" {
		o.User = v
	}
	if v := mcp.ArgString(args, "addr", ""); v != "" {
		o.Addr = v
	}
	o.ReadOnly = mcp.ArgBool(args, "readonly", o.ReadOnly)
	return o
}
