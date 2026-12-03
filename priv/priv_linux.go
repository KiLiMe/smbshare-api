//go:build linux

package priv

import (
	"os"
	"strconv"
	"strings"
)

const (
	// CapNetBindService 是 CAP_NET_BIND_SERVICE 在 CapEff 里的位号（capability(7)）。
	CapNetBindService = 10
	// privilegedPortLimit 是内核的默认下限，之下是特权端口：绑它们要上面那个
	// 能力。实际下限以 UnprivilegedStart 读到的为准。
	privilegedPortLimit = 1024
)

// statusPath 是取进程能力的地方，测试会临时换掉它。
var statusPath = "/proc/self/status"

// portStartPath 是内核允许非特权进程绑的那条下限，测试会临时换掉它。
var portStartPath = "/proc/sys/net/ipv4/ip_unprivileged_port_start"

// CanBindPrivilegedPorts 报告当前进程能不能绑 <1024 的端口。
//
// 以 CapEff 的第 10 位为准，而不是「是不是 root」：容器里常见 drop 掉能力的
// root（`--cap-drop=NET_BIND_SERVICE`），按 euid 判断会给出相反的结论。只有
// 读不到 /proc（非 Linux 的 /proc 布局、proc 没挂）时才退回看 euid。
func CanBindPrivilegedPorts() bool {
	if eff, ok := capEff(); ok {
		return eff&(1<<CapNetBindService) != 0
	}
	return os.Geteuid() == 0
}

// capEff 读 /proc/self/status 里的 CapEff。
func capEff() (uint64, bool) {
	b, err := os.ReadFile(statusPath)
	if err != nil {
		return 0, false
	}
	return parseCapEff(string(b))
}

// parseCapEff 从 status 的正文里取出 CapEff（十六进制位图）。
func parseCapEff(status string) (uint64, bool) {
	for _, line := range strings.Split(status, "\n") {
		v, ok := strings.CutPrefix(line, "CapEff:")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// IsPrivileged 报告端口号是否落在特权区间。
func IsPrivileged(port int) bool { return port >= 0 && port < UnprivilegedStart() }

// UnprivilegedStart 报告内核当前允许非特权进程从哪个端口开始绑。
//
// 不能拿 1024 当常数：`ip_unprivileged_port_start` 被 sysctl 改过之后（见
// docs/running-on-445.md 里免 setcap 的那条路），445 不需要能力也绑得上，
// 硬编码 1024 会让界面白提示一次「需要授权」、`diag` 白报一项失败。
func UnprivilegedStart() int {
	b, err := os.ReadFile(portStartPath)
	if err != nil {
		return privilegedPortLimit // 读不到（老内核、proc 没挂）就按惯例的 1024
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 {
		return privilegedPortLimit
	}
	return n
}

// ManualCommand 是自动授权失败时给的兜底命令。
func ManualCommand(exe string) string {
	if exe == "" {
		exe = "<可执行文件绝对路径>"
	}
	return "pkexec setcap " + CapabilityName + "=+ep " + exe
}
