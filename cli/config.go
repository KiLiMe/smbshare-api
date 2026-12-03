package cli

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/KiLiMe/smbshare-api/paths"
	"github.com/KiLiMe/smbshare-api/settings"
)

// Boundary: `smbd config` —— 回答「配置存在哪、里面是什么」。
//
// 单独一个子命令而不是塞进 diag：diag 讲的是「这组参数能不能跑」，位置是
// 环境事实，两者混在一个退出码里就没法分别判断了。

// configCmd 打印配置文件的路径、来历和内容。
func configCmd(args []string, out, errOut io.Writer) Result {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	jsonOut := fs.Bool("json", false, "以 JSON 输出")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			fmt.Fprint(errOut, usage)
			return Result{Code: 2}
		}
		fmt.Fprintf(errOut, "%v\n", err)
		return Result{Code: 2}
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "多余的参数：%v\n", fs.Args())
		return Result{Code: 2}
	}

	path, err := settings.Path()
	if err != nil {
		fmt.Fprintln(errOut, "找不到配置位置：", err)
		return Result{Code: 1}
	}
	s, loadErr := settings.Load()
	origin, _ := paths.Why()

	if *jsonOut {
		info := struct {
			Path     string            `json:"path"`
			Origin   string            `json:"origin"`
			Portable bool              `json:"portable"`
			Exists   bool              `json:"exists"`
			Settings settings.Settings `json:"settings"`
		}{path, string(origin), paths.Portable(), loadErr == nil && exists(path), s}
		if err := writeJSON(out, info); err != nil {
			fmt.Fprintf(errOut, "输出 JSON 失败：%v\n", err)
			return Result{Code: 1}
		}
	} else {
		fmt.Fprintf(out, "配置文件：%s\n", paths.Explain())
		if loadErr != nil {
			fmt.Fprintf(out, "状态：    读不出来（%v）\n", loadErr)
		} else if exists(path) {
			fmt.Fprintln(out, "状态：    已写入")
		} else {
			fmt.Fprintln(out, "状态：    还没写过；成功启动一次共享后就会写上")
		}
		fmt.Fprintf(out, "dir:      %s\n", or(s.Dir, "（未存）"))
		fmt.Fprintf(out, "share:    %s\n", or(s.Share, "（未存）"))
		fmt.Fprintf(out, "user:     %s\n", or(s.User, "（未存）"))
		fmt.Fprintf(out, "addr:     %s\n", or(s.Addr, "（未存）"))
		fmt.Fprintf(out, "writable: %s\n", yesNo(s.Writable))
		fmt.Fprintln(out, "口令不在这里：只从 SMBSHARE_PASS 或界面输入取。")
	}
	if loadErr != nil {
		return Result{Code: 1}
	}
	return Result{}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
