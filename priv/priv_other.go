//go:build !linux

// 非 Linux 上没有「给文件加能力」这一步：Windows 不限制 <1024 的端口（绑得上
// 就算能绑），macOS 要放开低位端口得以 root 启动整个程序。所以这里只回答
// 「不用管」，界面也就不画那个开关。
package priv

// CanBindPrivilegedPorts 报告当前进程能不能绑 <1024 的端口。
//
// 非 Linux 上恒为 true：真绑不上时 net.Listen 会报错，由 share 的 listenErr
// 说清楚，不需要提前拦。
func CanBindPrivilegedPorts() bool { return true }

// IsPrivileged 报告端口号是否落在特权区间：非 Linux 没有这个区间。
func IsPrivileged(port int) bool { return false }

// ManualCommand 是自动授权失败时给的兜底命令。
func ManualCommand(exe string) string { return "以管理员权限重新启动：" + exe }
