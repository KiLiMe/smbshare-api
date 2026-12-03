# 接入 PxeServer 时要补的

- 共享根复用 `TFTPRoot`，配置项进 `internal/config`，文案进 `internal/locales`；
- 防火墙放行 445（Windows 侧 `internal/firewall`）；
- 用真实 WinPE 验证一次 `net use` + `dism /apply-image`（目前只有 Linux 环境，尚未做）。
