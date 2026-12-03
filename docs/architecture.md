# 分层与关键时序

本仓库是**服务层**：共享本身、无界面入口、配置与日志。图形界面在 `KiLiMe/smbshare-ui`，
它只经这里的公开包使用服务；`share` 反过来不认识任何界面库（`deps_test.go` 守着）。

## 分层

```
cmd/smbd/main.go       无界面入口：只把 cli 接到 stdin/stdout 与退出码
cli                    终端出口：子命令分派、诊断/探测的文本与 JSON 输出、MCP 工具
mcp                    MCP 协议层（JSON-RPC 2.0），只依赖标准库
smoketest              用 go-smb2 客户端从外面验共享，不依赖 share
settings               那份配置文件：读写上次能跑通的参数（不含口令）
paths                  文件放哪：默认便携（可执行文件旁 data/），装到只读位置才退回用户配置目录
logbook                日志级别与落盘
priv                   特权端口：缺不缺能力、怎么要、怎么核对
share                  共享本身：参数归一化、认证、只读包装、日志、生命周期、诊断
```

`paths` 与 `settings` 在最底下：`settings` 只认 `paths`，`paths` 谁也不认（只认标准库）。
`deps_test.go` 的 `TestImportDirection` 守着这条：配置层、路径层、日志层都不得反向依赖 `share`。

无界面入口只用 `cli`，`cli` 再用 `share` 与 `smoketest`。`mcp` 谁也不认识——它是一份可整体
搬走的协议实现，`TestMCPStaysStandardLibrary` 守着这条。

## 一份数据，三个出口

`share.Server.Diagnose(Options)` 返回 `share.Report`：参数、运行状态、逐项 `Check`。
同一份数据喂给三个出口，所以它们不会说出互相矛盾的话：

| 出口 | 形态 | 谁读 |
| --- | --- | --- |
| `smbd diag` | `cli/text.go` 的文本 | 人 |
| `smbd diag -json` | `Report` 本身 | 脚本 |
| `smbd_probe` / `smbd_status`（MCP） | `Report` + `smoketest.Result` | AI 客户端 |

`Report` 与 `Status` 的分工：`Status` 给界面渲染用（带日志正文、带 error 值），
`Report` 给机器读（日志只留游标 `last_seq`，错误只留文本）。

## share

| 文件 | 职责 |
| --- | --- |
| `options.go` | `normalize` 归一化并校验目录/共享名/用户名/地址；`listenErr` 把 bind 失败翻译成可用提示（含 `portBusyHint` 从 `ss -ltnp` 里认出占用者）；`ErrPrivilegedPort` + `privilegedPortError` 标记「特权端口无权限」 |
| `backend.go` | 装配 `servesmb`、NTLMv2 账号与共享，把只读模式传给协议层与文件系统层 |
| `filesystem.go` | 用 `os.Root` 把文件操作限制在共享目录内，给只读路径提供大小写回退 |
| `log.go` | 把登录事件转成日志行，按序号增量读取 |
| `server.go` | `Server.Start/Stop/Status`、TCP 监听与会话收尾。`Status.Since(seen)` 供界面和 CLI 增量读日志 |
| `report.go` | `Diagnose` 返回参数检查和端口探测结果 |
| `smb1_negotiate_test.go` | 验证 WinPE 可在同一连接上从 SMB1 多协议协商切入 SMB2 |

go.mod 通过 `replace` 固定 `servesmb` fork 的版本——**整个项目只有这一处 replace**。
实测结果与补丁范围见 [实测记录](findings.md)。

## cli

| 文件 | 职责 |
| --- | --- |
| `cli.go` | `Run` 分派 `diag`/`probe`/`mcp`/`version`/`help`，返回 `Result{Handled, Code}`；`newFlags` 是共享参数的**唯一默认值来源**（界面侧另有一份初值，两处该一起改） |
| `diag.go` | 两个不动界面的子命令：`diag` 只出 `Diagnose` 报告、不启动任何东西，`probe` 真起一次服务再跑 `smoketest`；两者都以退出码表意（全过 0） |
| `text.go` | `writeReport`/`writeProbe`：同一份数据给人看的那一面，JSON 那一面在 `diag.go` |
| `mcp.go` | `smbd mcp`：把起停与诊断暴露成 5 个工具 + 1 个资源；会话持有 `*share.Server`，`Serve` 返回即 `Stop` |

`cli` 是终端出口层，`fmt.Print*` 到 stdout/stderr 是它的职责——`deps_test.go` 的
`TestNoDirectPrint` 里为此跳过了 `cmd/`，别把打印挪回内层。

## mcp

| 文件 | 职责 |
| --- | --- |
| `mcp.go` | 行分隔 JSON-RPC 2.0 的读写循环、`initialize`、错误对象、`maxLine` 上限；**stdout 只走协议**，`Logf` 由调用方接到 stderr |
| `handlers.go` | `tools/list`、`tools/call`、`resources/list`、`resources/read`、`ping`；通知不回响应 |
| `args.go` | `ArgString`/`ArgInt`/`ArgBool`/`Prop`/`ObjectSchema`/`JSON`——夹取范围、挡 NaN/Inf，不引第三方 schema 库 |

## smoketest

| 文件 | 职责 |
| --- | --- |
| `smoketest.go` | `Run(Config)` 用 `go-smb2` 从外面验：连接、认证、挂载、列目录、读文件、写权限（只读共享验拒绝）、错误口令被拒。只认四个值（地址/共享名/用户名/口令），因此不依赖 `share` |

## 关键时序

- **启动**。`Start` 同步绑定监听端口，绑定失败直接返回原因，绑定成功后启动接收协程。
- **停止**。`Stop` 关闭监听器和现有连接，等会话收尾后释放共享目录句柄。之后可立即重新启动。
- **状态机**：调用方（界面或 CLI）只看到「未启动 / 启动中 / 运行中」三种；`Status` 是唯一
  真相，界面不在自己那边另存一份——服务被外部停掉时显示也不会走样。
- **提权后重启**：能力加在文件上、只在 `exec` 时生效，当前进程拿不到，只能重新拉起自己。
  这一段是**界面侧**的事（`relaunch.go`、`handOver`），服务层只提供 `priv.Grant` 与
  `priv.NeedsCapability` 两个判断。

## 平台差异

服务层只有 `priv` 有平台差异（`deps_test.go` 的 `TestPlatformFilePairs` 要求成对）：

| 文件 | 内容 |
| --- | --- |
| `priv/priv.go` | 跨平台的两问：`NeedsCapability`、`Executable` |
| `priv/port.go` | `Port`/`PortText`：从 `host:port` 取端口号与端口原文 |
| `priv/priv_linux.go` | `CanBindPrivilegedPorts`（`CapEff` 第 10 位）、`UnprivilegedStart`、`ManualCommand` |
| `priv/elevate_linux.go` | `Grant`：已有能力即返回 → `nosuid` 预检 → `pkexec setcap`，事后用 `parseGetcap` 核对 effective 位 |
| `priv/priv_other.go` / `elevate_other.go` | 非 Linux：恒为「不用管」，只留一句提示文本 |

`cli`、`mcp`、`smoketest`、`settings`、`paths`、`logbook` 无平台差异，交叉编译到
Windows/darwin 是同一份代码。
