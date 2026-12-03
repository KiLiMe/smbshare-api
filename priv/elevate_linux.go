//go:build linux

package priv

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// errCancelled 是「人在授权框上点了取消」，errDenied 是「polkit 拒了这次请求」。
// 两者都不是「命令失败」：重试同样的按钮不会变好，界面该说的是换个办法，而不是
// 让人再点一次。
var (
	errCancelled = errors.New("授权被取消")
	errDenied    = errors.New("授权被拒绝")
)

// capState 是文件上那份能力的状态。分这么细是因为「有名字」不等于「生效」：
// setcap 写 =p 也算有，但执行时不带 effective 位，绑端口照样 EACCES。
type capState int

const (
	// capUnknown：系统里没有 getcap，问不出来。
	capUnknown capState = iota
	// capNone：文件上没有这个能力。
	capNone
	// capPartial：有这个名字，但没有 effective 位（=p、=i）。
	capPartial
	// capEffective：exec 后真的生效（ep、eip 之类）。
	capEffective
)

// Grant 用 pkexec 给可执行文件加上 CAP_NET_BIND_SERVICE：polkit 弹一次认证框，
// 通过了才由 setcap 把能力写进文件的扩展属性。不经过 shell，路径里带空格、引号
// 也不会被拆开；也不用 sudo——它要的是终端里的密码，而这里的入口是图形界面。
//
// 能力只落在文件上：当前进程的 CapEff 不会因此改变，调用方得重启程序才用得上。
func Grant(exe string) error {
	if exe == "" {
		return errors.New("拿不到可执行文件路径，请手动执行：" + ManualCommand(""))
	}
	// 文件上已经有效的能力就别再弹一次认证框：重编、升级、拷来拷去之后重复点是常事。
	if fileCapState(exe) == capEffective {
		return nil
	}
	// 两个都取绝对路径：pkexec 会把 PATH 重置成 /usr/{,s}bin:/sbin，而 setcap 在
	// Debian 系住在 /usr/sbin，交相对名字过去就会在提权进程里找不到。
	setcap, err := exec.LookPath("setcap")
	if err != nil {
		return fmt.Errorf("系统里没有 setcap（装 libcap2-bin 包）：%w\n手动执行：%s", err, ManualCommand(exe))
	}
	pkexec, err := exec.LookPath("pkexec")
	if err != nil {
		return fmt.Errorf("系统里没有 pkexec（装 polkit 包，它才是弹认证框的那一层）：%w\n手动执行：%s", err, ManualCommand(exe))
	}
	// nosuid 挂载点上 setcap 会报成功但能力被内核忽略，与其白弹一次认证框，
	// 不如当场说清「得把程序挪走」。
	if onNoSUIDMount(exe) {
		return fmt.Errorf("%s 在带 nosuid 的挂载点上，文件能力会被内核忽略，setcap 做了也不生效；\n把程序挪到普通目录（例如 ~/smbshare）再试", filepath.Dir(exe))
	}

	if err := runElevated(pkexec, []string{setcap, CapabilityName + "=+ep", exe}); err != nil {
		// 取消与拒绝不是「命令失败」：人不想授权，或者策略不许。再试一次只会
		// 再弹一次框，直接收手，把人引到终端里那行命令去。
		if errors.Is(err, errCancelled) || errors.Is(err, errDenied) {
			return fmt.Errorf("%w；这个端口仍然绑不了，也可以自己在终端里执行：%s", err, ManualCommand(exe))
		}
		return fmt.Errorf("pkexec 没能加上能力：%w\n手动执行：%s", err, ManualCommand(exe))
	}

	// 能力是在 exec 时生效的，当前进程验不出来，只能核对文件上的 xattr。
	switch fileCapState(exe) {
	case capEffective:
		return nil
	case capPartial:
		return fmt.Errorf("能力名写上了却没有 effective 位（=p 不生效，要 =ep）\n手动执行：%s", ManualCommand(exe))
	case capUnknown:
		return nil // 没有 getcap 就核对不了，只能信 setcap 的退出码
	default:
		return fmt.Errorf("setcap 报告成功，但文件上没有这个能力：所在文件系统可能不支持扩展属性，换个安装位置（如 ~/.local/opt）再试")
	}
}

// fileCapState 读文件上的能力（setcap 写过 xattr 就能看到）。
func fileCapState(exe string) capState {
	getcap, err := exec.LookPath("getcap")
	if err != nil {
		return capUnknown
	}
	out, err := exec.Command(getcap, exe).Output()
	if err != nil {
		return capUnknown
	}
	return parseGetcap(string(out))
}

// parseGetcap 从 getcap 的输出里判断这个能力生不生效。
//
// 输出形如「/path/to/exe cap_net_bind_service=ep」，多个能力用逗号分隔。只认
// 带 e 的那些：=p 是 permitted 位，文件上写着它、绑端口照样 EACCES——把 =p
// 当成功是这里最容易犯的错，报「已授权」后重启仍失败，比不报还糟。
func parseGetcap(out string) capState {
	for _, field := range strings.Fields(out) {
		names, flags, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		// 能力名是逗号分隔的一串（getcap 把同一组标志位的都并在一段里），
		// 所以整体比较名字会漏掉「cap_chown,cap_net_bind_service=ep」这种写法。
		hit := false
		for _, name := range strings.Split(names, ",") {
			if name == CapabilityName {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		if strings.ContainsRune(flags, 'e') {
			return capEffective
		}
		return capPartial
	}
	return capNone
}

// runElevated 跑一次授权命令，带上超时：pkexec 的密码框没人管时不该把界面卡死。
func runElevated(bin string, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if ctx.Err() != nil {
		return errors.New("等待授权超时（2 分钟内没完成）")
	}
	if err == nil {
		return nil
	}
	// pkexec 用退出码区分「人取消」（126）和「认证失败/策略拒绝」（127），
	// 这两种都不该被当成「命令跑挂了」去重试。
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		switch exitErr.ExitCode() {
		case 126:
			return errCancelled
		case 127:
			return errDenied
		}
	}
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return fmt.Errorf("%v：%s", err, msg)
	}
	return err
}

// onNoSUIDMount 判断路径所在挂载点是否带 nosuid：带的话文件能力会被内核忽略，
// setcap 看着成功、启动照样 EACCES（/tmp 通常就是 nosuid）。
func onNoSUIDMount(path string) bool {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return false // 读不到就当没问题，后面还有 fileCapState 兜底
	}
	return st.Flags&unix.ST_NOSUID != 0
}
