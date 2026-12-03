# AGENTS.md

本文件只写**约定**和**路径**。架构、踩坑、待办一律进 `docs/`。

本仓库是**服务层**：共享本身、无界面入口、配置与日志。图形界面在 `KiLiMe/smbshare-ui`，
它站在本仓库的公开包之上——所以这里不许出现任何界面库依赖，也不许为了界面方便而开后门。

本仓库是**公开仓库**（MIT）：注释、文档、测试里不写真实口令与本机路径，示例一律用 `pxe`。
界面仓是私有的，别把那里的东西贴进来。

## 约定

1. 代码按职责分层，干净、模块化。不因为「提了个需求」就往现有结构里硬塞功能；如果找不到自然的落点、必须重构才能干净实现，先停下来说明，别动手。
2. 根目录 `AGENTS.md` 只放约定和路径；其余文档进 `docs/`。
3. `README.md` 只保留五项：项目名称、一句话简介、快速启动三步命令、依赖环境版本、许可。不写宽泛表述（「强大」「高效」「易于扩展」之类）。
4. 上游库的实测行为、错误信息原文写进 `docs/findings.md`，不要散在注释和 README 里。
5. 口令只从环境变量 `SMBSHARE_PASS` 或配置文件外的手段取，绝不进命令行参数（会留在 `ps` 和 shell 历史里）；也绝不进 MCP 工具参数（会留在客户端日志和模型上下文里）。过 `secret-tool` 时只走 stdin/stdout。
6. 只读共享的修改请求要显式返回 `STATUS_ACCESS_DENIED`，文件系统层也要拒绝写入。
7. 平台差异用 build tag 分文件（`*_linux.go` / `*_other.go`），不写运行期 `runtime.GOOS` 分支。
8. 提交前 `gofmt -l .` 无输出、`go vet ./...` 与 `go test -race ./...` 通过，且 `GOOS=windows`、`GOOS=darwin` 交叉编译通过。
9. 本仓库不出安装包：`smbd` 是单文件二进制，`go build ./cmd/smbd` 就够。界面版由 `smbshare-ui` 的 `Scripts/build.sh` 用 mygo 打包，并把 `smbd` 编进同一目录。
10. 给依赖打补丁就走 `go.mod` 的 `replace` 指向 fork（`servesmb` 的补丁见 `docs/findings.md` 第 21、22、26 条），不在本仓里复制依赖源码。每个补丁都要有一条在本仓里的测试锁住它——摘掉 `replace` 该测试必红。
11. **本仓库不认识界面**：不 import `github.com/egoist/mygo`，也不为界面加「只给界面用」的导出。界面需要的面，就是服务层该公开的面；它不够用，说明服务层缺一个概念，在这里补。

## 路径

| 路径 | 职责 |
| --- | --- |
| `cmd/smbd/main.go` | 无界面入口：只把 `cli` 接到 stdin/stdout 与退出码 |
| `cli/cli.go` | 子命令分派（`serve`/`diag`/`probe`/`mcp`/`config`/`version`）与共享参数的唯一默认值、读改写配置文件 |
| `cli/diag.go` | `diag`/`probe` 两个子命令：诊断只读参数，探测真起一次服务再自检 |
| `cli/mcp.go` | `mcp` 子命令：把起停与诊断包成 MCP 工具，会话结束自停 |
| `cli/text.go` | 诊断与探测结果的终端渲染（JSON 那份在 `diag.go`，读同一份数据） |
| `cli/config.go` | `config` 子命令：配置文件在哪、怎么来的、里面是什么 |
| `paths/paths.go` | 文件放哪：默认便携（可执行文件旁 `data/`），只读安装位置才退回用户配置目录 |
| `settings/settings.go` | 那份配置文件的读写（不含口令），原子写、保留不认识的键 |
| `mcp/mcp.go` | MCP 协议层：JSON-RPC 2.0 按行收发、方法分派 |
| `mcp/handlers.go` | `initialize`/`tools`/`resources` 的处理函数 |
| `mcp/args.go` | 工具参数的读取与 schema 构造 |
| `smoketest/smoketest.go` | 用 `go-smb2` 客户端从外面验一遍共享；不依赖 `share` |
| `share/server.go` | 生命周期 `Start`/`Stop`/`Status`、监听与会话收尾 |
| `share/options.go` | 参数归一化与校验、bind 失败翻译、`ErrPrivilegedPort` |
| `share/backend.go` | 装配 `servesmb`、NTLMv2 账号和共享 |
| `share/filesystem.go` | 共享目录边界与只读路径的大小写回退 |
| `share/log.go` | SMB 事件、带级别的日志行与序号、日志文件（`LogTo`/`LogToDefault`/`ClearLogs`/`CloseLog`） |
| `logbook/logbook.go` | 日志级别（`Debug`/`Info`/`Warn`/`Error`）与 `Tag` |
| `logbook/sink.go` | 日志落盘：单协程写、2MB 轮转 `.old`、队列满丢副本不阻塞服务 |
| `priv/priv.go` | 与平台无关的两问：`NeedsCapability`（这个地址缺不缺能力）、`Executable` |
| `priv/priv_linux.go` | 能不能绑特权端口：`CapEff` + `ip_unprivileged_port_start`，`ManualCommand`（Linux） |
| `priv/elevate_linux.go` | 低端口授权（已有能力即返回 → `pkexec setcap`），nosuid 预检、`getcap` 核对生效位（Linux） |
| `priv/port.go` | 从 `host:port` 取端口号与端口原文（`Port`/`PortText`）；跨平台 |
| `priv/priv_other.go` | 非 Linux：恒为「不用管」，只给一句提示 |
| `deps_test.go` | 分层的机械校验：不许沾界面库、配置/路径/日志层不得反向依赖 `share`、非入口包不直接打印、平台文件成对 |
| `docs/architecture.md` | 分层、三个出口、关键时序、平台差异文件 |
| `docs/findings.md` | 上游库与系统行为的实测记录、fork 的补丁清单 |
| `docs/running-on-445.md` | 445 的授权路径与客户端命令 |
| `docs/config.md` | 配置文件的位置判定、存什么、三个入口怎么用它 |
| `docs/development.md` | 构建、运行、MCP、测试 |
| `docs/pxeserver-integration.md` | 接入 PxeServer 的待办 |
