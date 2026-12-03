package share

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"github.com/KiLiMe/smbshare-api/priv"
)

// clean 修剪输入并补默认值，不做校验。
//
// 与检查分开是因为诊断要一次报全：先 clean 一遍，再逐项检查，
// 每一项都拿到修剪过、带默认值的输入；normalize 则依次调用两者，
// 在第一个错误处停下（启动只需要「能不能起」，不需要清单）。
func clean(o *Options) {
	o.Dir = strings.TrimSpace(o.Dir)
	o.Share = strings.TrimSpace(o.Share)
	o.User = strings.TrimSpace(o.User)
	o.Addr = strings.TrimSpace(o.Addr)
	if o.Addr == "" {
		o.Addr = ":445"
	}
}

// normalize 修剪输入、补默认值并校验；只做能提前判死的检查。
func normalize(o *Options) error {
	clean(o)
	for _, check := range []func(*Options) error{checkDir, checkShare, checkUser, checkAddr} {
		if err := check(o); err != nil {
			return err
		}
	}
	return nil
}

// checkDir 确认共享目录存在、是文件夹、且能列出内容。
func checkDir(o *Options) error {
	if o.Dir == "" {
		return errors.New("共享目录不能为空")
	}
	info, err := os.Stat(o.Dir)
	if err != nil {
		return fmt.Errorf("共享目录不可用：%w", err)
	}
	if !info.IsDir() {
		return errors.New("共享目录不是文件夹")
	}
	return checkReadable(o.Dir)
}

// checkShare 确认共享名不带路径分隔符、不是保留名。
func checkShare(o *Options) error {
	if o.Share == "" {
		return errors.New("共享名不能为空")
	}
	if len(o.Share) > 80 {
		return fmt.Errorf("共享名过长（%d 字符，上限 80）", len(o.Share))
	}
	if strings.ContainsAny(o.Share, `\/`) {
		return fmt.Errorf("共享名不能包含 \\ 或 /：%q", o.Share)
	}
	if strings.EqualFold(o.Share, "IPC$") {
		return errors.New("共享名不能是保留名 IPC$")
	}
	return nil
}

// checkUser 确认用户名不为空、且不混进 NT 的域分隔符。
func checkUser(o *Options) error {
	if o.User == "" {
		return errors.New("用户名不能为空：Win10/11 默认禁用来宾共享，WinPE 挂载要带账号")
	}
	if strings.ContainsAny(o.User, `\@`) {
		// 域参与 NTOWFv2 计算；用户名里混进域分隔符会让哈希对不上。
		return fmt.Errorf(`用户名不能包含 \ 或 @（NT 用它们分隔域）：%q`, o.User)
	}
	return nil
}

// checkAddr 确认监听地址是 host:port 的形状。
func checkAddr(o *Options) error {
	if _, _, err := net.SplitHostPort(o.Addr); err != nil {
		return fmt.Errorf("监听地址不合法，要 host:port（例如 :445）：%w", err)
	}
	return nil
}

// checkReadable 确认目录能列出：Stat 得出来不代表能读（权限、挂载点失效）。
func checkReadable(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("共享目录不可读：%w", err)
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("共享目录不可读：%w", err)
	}
	return nil
}

// ErrPrivilegedPort 标记「端口是特权端口，当前用户没有监听权限」。
// 界面靠 errors.Is 认出这种失败，好给出「一键授权」而不是一段干货。
var ErrPrivilegedPort = errors.New("特权端口无监听权限")

// privilegedPortError 是 EACCES 的详细版本：消息里带解法，同时能被
// errors.Is(err, ErrPrivilegedPort) 和 errors.Is(err, syscall.EACCES) 认出。
type privilegedPortError struct {
	addr string
	port string
	err  error
}

func (e *privilegedPortError) Error() string {
	return fmt.Sprintf(`监听 %s 失败：端口 %s 是特权端口，当前用户没有监听权限。

Linux 上 <1024 的端口要 CAP_NET_BIND_SERVICE，%s 也不例外。二选一：
  1) 只给这个程序开能力（一次性，重启后仍有效）：
     %s
     注意：程序若放在 nosuid 挂载点上（/tmp 常是、某些容器的 overlay 也是），
     文件能力会被忽略，得换个目录。
  2) 放开非特权端口下限（整机生效，重启后失效，需写进 /etc/sysctl.d）：
     sudo sysctl -w net.ipv4.ip_unprivileged_port_start=443

原始错误：%v`, e.addr, e.port, e.addr, priv.ManualCommand(priv.Executable()), e.err)
}

func (e *privilegedPortError) Unwrap() error { return e.err }

// Is 让 errors.Is(err, ErrPrivilegedPort) 认出来，同时不干扰对原始错误的判断。
func (e *privilegedPortError) Is(target error) bool { return target == ErrPrivilegedPort }

// listenErr 把 listen 失败翻译成能直接指导操作的话。
func listenErr(addr string, err error) error {
	port := priv.PortText(addr)
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return fmt.Errorf("监听 %s 失败：%s%w", addr, portBusyHint(port), err)
	case errors.Is(err, syscall.EACCES):
		return &privilegedPortError{addr: addr, port: port, err: err}
	default:
		return fmt.Errorf("监听 %s 失败：%w", addr, err)
	}
}

var ssUserRe = regexp.MustCompile(`users:\(\("([^"]+)",pid=(\d+)`)

// portBusyHint 说清「谁占着这个端口」：本用户的进程能查到时给出 PID 和名字，
// 查不到（root 的 samba 之类）就只给一条查看命令。两种都以冒号收尾，好接在错误原文前。
func portBusyHint(port string) string {
	if owner := portOwner(port); owner != "" {
		return "端口已被 " + owner + " 占用，先停掉它再启动："
	}
	if port == "" {
		return "端口已被占用："
	}
	return "端口已被占用（不是本用户的进程，看不到是谁；用 sudo ss -ltnp 'sport = :" +
		port + "' 查看，Windows 上是 LanmanServer）："
}

// portOwner 解析 ss 的输出，只关心「是不是本用户的进程」这一层。
func portOwner(port string) string {
	if port == "" {
		return ""
	}
	ss, err := exec.LookPath("ss")
	if err != nil {
		return ""
	}
	out, err := exec.Command(ss, "-H", "-ltnp", "sport = :"+port).Output()
	if err != nil {
		return ""
	}
	m := ssUserRe.FindStringSubmatch(string(out))
	if m == nil {
		return ""
	}
	return fmt.Sprintf("PID %s（%s）", m[2], m[1])
}

// dialTarget 把监听地址换成可连的地址：空 host 和通配地址（0.0.0.0、::）改成回环。
func dialTarget(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
