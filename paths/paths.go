// Package paths 决定程序把文件放在哪。只回答「位置」，不关心存的是什么。
//
// 默认便携（参考 wt-go 的 ADR-83，但把默认反了过来）：
//
//  1. 可执行文件旁已有 data 目录 —— 用它。发布包带着这个目录解压就生效，
//     与 wt-go 的判定完全一致。
//  2. 可执行文件旁能建出 data 目录 —— 建出来用它。这是「默认便携」：
//     把程序拷到哪里，配置就跟到哪，不往用户配置目录里留东西。
//  3. 上面都不行（装到 /usr/bin 这类不可写的位置）—— 退回用户配置目录。
//
// 环境变量 SMBSHARE_DATA 指定了就照它来，跳过上面三条：测试要能站在临时目录上，
// 不碰开发机上真实的那份配置。
//
// 第 2 条要建目录才能判定，所以结果带缓存：一次运行只探一次。
package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// dataName 是可执行文件旁那个目录的名字。它的存在就是便携版的全部判定——
// 一个恰好叫 data 的文件不算，那里面存不了东西。
const dataName = "data"

// appName 是退回用户配置目录时用的子目录名。
const appName = "smbshare"

// Origin 说明位置是怎么定下来的，给 diag 和文档用。
type Origin string

const (
	// BesideExe：发布包自带 data 目录（显式便携）。
	BesideExe Origin = "beside-exe"
	// Created：可执行文件旁原本没有，这次建出来的（默认便携）。
	Created Origin = "created"
	// UserConfig：可执行文件旁不可写，退回用户配置目录。
	UserConfig Origin = "user-config"
	// Env：SMBSHARE_DATA 指定的位置。
	Env Origin = "env"
)

// envVar 直接指定数据目录，优先于一切判定。
const envVar = "SMBSHARE_DATA"

var (
	// 两个变量而不是直接调用，是为了让测试能站在任意目录上。
	executableDir = func() (string, error) {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		// 链接不是解压出来的位置：data 目录在真正的可执行文件旁，
		// 和它一起被打包的那些文件在一起。
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		return filepath.Dir(exe), nil
	}
	userConfigDir = os.UserConfigDir

	once      sync.Once
	dir       string
	origin    Origin
	chooseErr error
)

// Dir 返回配置文件所在目录，必要时创建它。
func Dir() (string, error) {
	// 环境变量每次现读：测试与脚本会在同一个进程里换目录。
	if env := os.Getenv(envVar); env != "" {
		if err := os.MkdirAll(env, 0o755); err != nil {
			return "", fmt.Errorf("建 %s 指定的目录 %s：%w", envVar, env, err)
		}
		return env, nil
	}
	once.Do(choose)
	return dir, chooseErr
}

// Why 说明这个目录是怎么来的；在 Dir 之前调会先触发一次判定。
func Why() (Origin, error) {
	if os.Getenv(envVar) != "" {
		if _, err := Dir(); err != nil {
			return "", err
		}
		return Env, nil
	}
	once.Do(choose)
	return origin, chooseErr
}

// Portable 报告文件是不是跟在程序旁边。
func Portable() bool {
	o, err := Why()
	if err != nil {
		return false
	}
	return o == BesideExe || o == Created
}

// SettingsPath 是那份配置文件的完整路径。
func SettingsPath() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, appName+".json"), nil
}

// LogPath 是日志文件的完整路径：和配置放在同一个目录里。
//
// 放这儿而不是「可执行文件旁」：只读安装位置（/usr/bin、setcap 后的系统目录）
// 写不进去，而 paths.Dir 已经替我们想好了那种情况该退到哪。
func LogPath() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, appName+".log"), nil
}

// Explain 是一句话说明，直接进 diag 的输出。
func Explain() string {
	d, err := Dir()
	if err != nil {
		return "无法确定（" + err.Error() + "）"
	}
	o, _ := Why()
	switch o {
	case BesideExe:
		return d + "（可执行文件旁，便携）"
	case Created:
		return d + "（可执行文件旁，本次创建，便携）"
	case Env:
		return d + "（" + envVar + " 指定）"
	default:
		return d + "（用户配置目录；可执行文件旁不可写）"
	}
}

// choose 是一次性的三级判定。
func choose() {
	defer func() {
		if chooseErr != nil {
			dir = ""
		}
	}()
	exeDir, err := executableDir()
	if err == nil {
		beside := filepath.Join(exeDir, dataName)
		if isDir(beside) {
			dir, origin = beside, BesideExe
			return
		}
		// 建得出来就是可写；建不出来（只读安装位置、nosuid 之外的任何原因）
		// 不在这里区分，统一退回用户配置目录。
		if mkErr := os.MkdirAll(beside, 0o755); mkErr == nil {
			dir, origin = beside, Created
			return
		}
	}
	base, cerr := userConfigDir()
	if cerr != nil {
		chooseErr = errors.New("找不到可写目录：可执行文件旁不可写，" +
			"用户配置目录也取不到：" + cerr.Error())
		return
	}
	d := filepath.Join(base, appName)
	if mkErr := os.MkdirAll(d, 0o755); mkErr != nil {
		chooseErr = fmt.Errorf("建不了用户配置目录 %s：%w", d, mkErr)
		return
	}
	dir, origin = d, UserConfig
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
