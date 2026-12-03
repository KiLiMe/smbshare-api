# smbshare-api

服务层：把一个本地目录通过 SMB2/3 共享出去，带 `smbd` 命令行入口（`serve`/`diag`/`probe`/`mcp`/`config`/`version`）。

## 快速启动

```bash
go build -o smbd ./cmd/smbd
SMBSHARE_PASS=pxe ./smbd -dir ~/share -addr :4450
```

图形界面在 [KiLiMe/smbshare-ui](https://github.com/KiLiMe/smbshare-ui)，它只经本仓库的公开包使用服务。

## 环境

Go 1.27+；Linux 上监听 1024 以下端口需要 `CAP_NET_BIND_SERVICE`。依赖 `github.com/3xport/servesmb`（经 `replace` 指向 fork `KiLiMe/servesmb`，见 `docs/findings.md`）。

## 许可

MIT（见 `LICENSE`）。上游 `servesmb` 与 fork 的补丁见 `docs/findings.md`。
