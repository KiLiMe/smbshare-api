// smbd 是无界面入口：起共享、打日志、自检，用来在终端里验证挂载，也给脚本和
// AI 用。参数解析与输出都在 cli，这里只接上标准输入输出和退出码。
package main

import (
	"os"

	"github.com/KiLiMe/smbshare-api/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr).Code)
}
