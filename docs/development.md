# 构建、运行与测试

## 构建

```bash
go build -o smbd ./cmd/smbd
```

本仓库出的是单个二进制 `smbd`：无界面入口，给终端、脚本和 AI 用，也是本仓库的活体验收器。
带图标的安装包由 `KiLiMe/smbshare-ui` 打包，那边会把 `smbd` 编进同一目录（两个程序同目录才
共用可执行文件旁边那份 `data/` 配置）。

## 运行

```bash
SMBSHARE_PASS=pxe ./smbd -dir ~/share -addr :4450 -user pxe
SMBSHARE_PASS=pxe ./smbd -dir ~/share -writable    # 默认只读
```

不给子命令、直接写参数等价于 `serve`；下面几个子命令给终端、脚本和 AI 用：

```bash
./smbd help                  # 全部子命令
./smbd version

# 只检查参数与环境，不启动任何东西。退出码 0 = 全过，1 = 有失败项。
SMBSHARE_PASS=pxe ./smbd diag -dir ~/share -addr :4450
./smbd diag -dir ~/share -addr :4450 -json     # 同一份数据的 JSON 形态

# 真起一次服务，用 go-smb2 客户端从外面验：连接、认证、挂载、列目录、读文件、
# 写权限（只读共享验拒绝）、错误口令被拒。验完自停。
SMBSHARE_PASS=pxe ./smbd probe -dir ~/share -addr :4450
SMBSHARE_PASS=pxe ./smbd probe -dir ~/share -addr :4450 -writable

# 作为 MCP 服务端运行，供 AI 客户端接（JSON-RPC 走 stdin/stdout）。
SMBSHARE_PASS=pxe ./smbd mcp -dir ~/share -addr :4450

# 配置文件在哪、怎么定的、里面是什么（不跑任何东西）。
./smbd config
./smbd config -json
```

口令只从 `SMBSHARE_PASS` 取，不进 `argv`（会留在 `ps` 和 shell 历史里）。`-pass` 这个 flag
是给老脚本留的，新写的别用。

**默认便携**：可执行文件旁边建一个 `data/`，配置就存在那儿（`docs/config.md`）。
调参时想回到「不读也不写配置」的老行为，加 `-no-config`。测试和 CI 用
`SMBSHARE_DATA=$(mktemp -d)` 站在临时目录上，不去碰开发机上真实的那份。

**`diag` 与 `probe` 的分工**：`diag` 只答「按这组参数现在能不能起」，不产生副作用
（端口探测会短暂绑一下随即放开）；`probe` 会真起服务，因此能答「客户端到底能不能用」。
`Start` 返回 nil 只证明端口在监听，证明不了认证和只读拒绝——那正是 `probe` 存在的理由。

## AI 客户端接 MCP

`smbd mcp` 是一个 stdio MCP 服务端，工具如下：

| 工具 | 作用 |
| --- | --- |
| `smbd_status` | 状态 + 逐项自检（目录、共享名、用户名、地址、口令、端口）。先调它 |
| `smbd_start` | 启动共享；参数缺省时用启动本进程时的命令行取值 |
| `smbd_stop` | 停掉并释放端口；本来没跑也返回成功 |
| `smbd_probe` | 端到端探测；共享没在跑就自己起一个、验完停掉 |
| `smbd_logs` | 最近 N 行日志（缺省 40，范围 1..500） |

两条不能靠约定、只能靠实现的规矩：

- **口令不进工具参数**。只从启动本进程的 `SMBSHARE_PASS` 读；没有时 `smbd_start`
  失败并说清怎么补。工具参数会进客户端日志和模型上下文，那比 `argv` 更糟。
- **共享由 MCP 进程持有**，会话结束（stdin 关闭）就停。它不是一个常驻服务。

`smbd_probe` 在只读共享上会故意写一个探测文件，用来验「写入被拒」；可写共享上写完
立即删掉。目录里因此可能出现又消失的 `smoketest-probe.txt`。

MCP 客户端配置大致是：

```json
{
  "mcpServers": {
    "smbd": {
      "command": "/绝对路径/smbd",
      "args": ["mcp", "-dir", "/home/you/share", "-addr", ":4450"],
      "env": { "SMBSHARE_PASS": "pxe" }
    }
  }
}
```

## 测试

```bash
gofmt -l .                # 必须无输出
go vet ./...
go test -race ./...       # 真起服务 + go-smb2 客户端挂载
GOOS=windows go build -o /dev/null ./cmd/smbd
GOOS=darwin go build -o /dev/null ./cmd/smbd
```

`go test ./...` 里除了功能测试，还有 `deps_test.go` 的四条机械校验：包的 import 方向
（不许沾界面库、叶子层不得反向依赖 `share`）、非入口包不直接往控制台打印、平台差异文件
必须成对、`mcp` 只许用标准库。分层规则写在那里，改规则就改它，别只在 review 里靠眼力。

## 手工验证共享

```bash
smbclient //127.0.0.1/pxe -p 4450 -U 'pxe%pxe' -c 'ls; get hello.txt'
```
