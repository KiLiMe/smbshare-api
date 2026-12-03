//go:build !linux

package priv

import "fmt"

// Grant 在非 Linux 上没有实现：Windows 不限制 <1024 的端口，macOS 上得用
// 管理员权限启动整个程序，没有「悄悄给文件加个能力」这一步。
func Grant(exe string) error {
	return fmt.Errorf("自动授权只在 Linux 上有实现；请以管理员权限手动启动：%s", exe)
}
