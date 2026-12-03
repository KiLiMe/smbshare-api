package share

import (
	"errors"
	"net"

	"github.com/KiLiMe/smbshare-api/priv"
)

// errNoPass 是诊断里「口令为空」那一项的原因。
//
// 它不是启动错误：Start 不拦空口令（来宾访问由库和系统策略去拒），但诊断把
// 它算作不通过——Win10/11 默认禁用来宾共享，空口令的客户端多半连不上，提前
// 说出来比等他调半天 net use 好。
var errNoPass = errors.New("口令为空：Win10/11 默认禁用来宾共享，客户端会被拒；用 SMBSHARE_PASS 传")

// Check 是自检的一项。Name 是稳定标识，脚本和工具按它分支；Detail 是给人读的
// 一句话，失败时它本身就是解释，不必再查一张码表——这个项目的失败原因少而具体
// （目录不可读、端口没权限、口令为空），值得为每一条写清楚。
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Report 是当前状态的机器可读快照：参数自检 + 运行时状态。
//
// 与 Status 的分工：Status 给界面渲染用（带日志正文、带 error 值），Report 给
// 脚本和 AI 读（日志只留游标，去掉 error 类型）。两者都由同一个 Server 生成，
// 所以不会说出互相矛盾的话。
//
// 自检是「如果现在这样启动会怎样」的全部判断，不产生副作用（端口探测会短暂
// 绑一下随即放开）；它让 `smbd diag` 能在真启动前报出 445 的问题。
type Report struct {
	Dir      string  `json:"dir"`
	Share    string  `json:"share"`
	User     string  `json:"user"`
	Addr     string  `json:"addr"`
	Dial     string  `json:"dial"` // 客户端该连的地址：通配地址已换成回环
	ReadOnly bool    `json:"readonly"`
	Running  bool    `json:"running"`
	Starting bool    `json:"starting"`
	Err      string  `json:"err,omitempty"` // 上一次异常退出的原因
	LastSeq  uint64  `json:"last_seq"`      // 日志游标：把 Since 的 seen 传下去
	Checks   []Check `json:"checks"`
}

// Diagnose 返回一份诊断。
//
// 传 o 而不是读 Server 里存的参数：诊断的用处之一就是「我还没启动，先看看按
// 这组参数会怎样」。正在运行时调用方通常传当前生效的 Options，两者一致。
func (s *Server) Diagnose(o Options) Report {
	clean(&o)
	st := s.Status()
	return Report{
		Dir:      o.Dir,
		Share:    o.Share,
		User:     o.User,
		Addr:     o.Addr,
		Dial:     dialTarget(o.Addr),
		ReadOnly: o.ReadOnly,
		Running:  st.Running,
		Starting: st.Starting,
		Err:      errText(st.Err),
		LastSeq:  st.LastSeq,
		Checks:   checks(o, st),
	}
}

// Failed 是不通过的项。
func (r Report) Failed() []Check {
	out := make([]Check, 0, len(r.Checks))
	for _, c := range r.Checks {
		if !c.OK {
			out = append(out, c)
		}
	}
	return out
}

// Passed 是所有项都通过。
func (r Report) Passed() bool { return len(r.Failed()) == 0 }

// checks 按「用户从界面顶部填到底部」的顺序逐项检查。四项参数校验与 Start 走的
// 是同一批函数（options.go），差别只在 Start 遇错即返，这里收全。
//
// 只答「按这组参数现在能不能起」，不答「它是不是正在跑」——后者是状态而不是
// 问题，在 Report 的 Running 字段里，否则 `smbd diag` 在没启动时永远退出 1。
func checks(o Options, st Status) []Check {
	out := make([]Check, 0, 7)
	add := func(name string, err error, okDetail string) {
		if err != nil {
			out = append(out, Check{Name: name, Detail: err.Error()})
			return
		}
		out = append(out, Check{Name: name, OK: true, Detail: okDetail})
	}

	add("dir", checkDir(&o), o.Dir)
	add("share", checkShare(&o), o.Share)
	add("user", checkUser(&o), o.User)
	add("addr", checkAddr(&o), o.Addr)
	privErr, privOK := privilegedCheck(o)
	add("privileged", privErr, privOK)
	add("pass", checkPass(o), "已设置")

	// 端口：正在跑就是「端口被自己占着」，再去绑只会误报 EADDRINUSE。
	if st.Running {
		out = append(out, Check{Name: "port", OK: true, Detail: "端口被自己占着，不探测"})
	} else {
		out = append(out, checkPort(o.Addr))
	}
	return out
}

// checkPass 只说有没有口令，绝不说是什么：报告会进日志、终端和模型上下文。
func checkPass(o Options) error {
	if o.Pass == "" {
		return errNoPass
	}
	return nil
}

// privilegedCheck 答「现在这个进程能不能绑 <1024 的端口」，不通过时给出解法。
//
// 它与 port 那一项刻意分开：port 探「这个地址现在能不能绑」（会真绑一下，
// 因此也报 EADDRINUSE），这里只看能力——没能力时端口空着也绑不上，而
// 「缺能力」有现成解法，值得单独说一句、单独上色。
//
// 一次算完失败与成功两句话：前者解释为什么不行，后者说明「行」是什么意思，
// 分两个函数算就要把端口再解析一遍。
func privilegedCheck(o Options) (error, string) {
	port, ok := priv.Port(o.Addr)
	if !ok {
		return nil, o.Addr // 地址本身不合法，由 addr 那一项去报
	}
	text := priv.PortText(o.Addr)
	if !priv.NeedsCapability(o.Addr) {
		if priv.IsPrivileged(port) {
			return nil, "当前进程可以绑 " + text
		}
		return nil, "端口 " + text + " 不需要特权"
	}
	return errors.New("端口 " + text + " 是特权端口，当前进程没有 CAP_NET_BIND_SERVICE；" +
		priv.ManualCommand(priv.Executable()) +
		"（能力加在文件上，重新构建会清掉）"), ""
}

// checkPort 试着绑一下端口再立刻放开，好在他真启动之前就说出「445 绑不了」。
// 失败文本走 listenErr，因此带着解法（setcap / sysctl），而不是裸的
// permission denied。
func checkPort(addr string) Check {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return Check{Name: "port", Detail: listenErr(addr, err).Error()}
	}
	_ = ln.Close()
	return Check{Name: "port", OK: true, Detail: "可以监听 " + addr}
}

// errText 把 error 变成报告里的字符串，nil 留空——JSON 里不需要一个 null。
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
