// Package priv 答两件事：当前进程能不能绑 <1024 的端口，以及怎么给这个可执行
// 文件加上「能绑」的能力。
//
// 为什么单独成包而不是留在界面里：绑不了端口不是界面的事。界面要在启动之前就
// 提醒、`smbd diag` 要把它算作一项检查、一键授权要真去 setcap——三处问的是同一个
// 问题，答案也只该有一份。
//
// 平台差异按 build tag 分文件：能力位（`priv_linux.go`）、授权路径
// （`elevate_linux.go`）各一对，其余问题两边同一份答案。
package priv

import "os"

// CapabilityName 是 CAP_NET_BIND_SERVICE 在 setcap/getcap 里的写法，也是给人
// 看的名字。放在无平台差异的这里，是因为报告里的说明文字两边共用。
const CapabilityName = "cap_net_bind_service"

// NeedsCapability 报告「这个监听地址现在绑不了，缺的是特权端口能力」。
//
// 它不探测端口：能不能绑由能力决定，端口是否被占是另一回事，那件事交给
// listenErr 去说（会带上占用者的 PID）。
func NeedsCapability(addr string) bool {
	port, ok := Port(addr)
	if !ok {
		return false // 地址本身不合法，由 share 的校验去报
	}
	return IsPrivileged(port) && !CanBindPrivilegedPorts()
}

// Executable 是当前进程的可执行文件路径；取不到返回空串。
func Executable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}
