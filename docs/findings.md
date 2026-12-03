# 上游库实测行为

都是实际踩出来的，改代码前先看这一页。

1. **一律 NTLMv2，不做来宾模式**。Win10 1709 起默认 `AllowInsecureGuestAuth=0`，匿名挂载在
   WinPE 里直接失败；`go-smb2` 客户端自己也拒绝匿名账号。
2. **认证不按域区分**。客户端带上来的域不可预测：可能是空、`WORKGROUP`，也可能就是服务端的
   NetBIOS 名（`go-smb2` 默认发后者）。按域查表会出现「密码明明对却登不上」，所以
   `credentials.LookupNTOWFv2` 忽略域、只比用户名，并用客户端用过的那个域重算 `NTOWFv2`
   —— 域参与哈希运算，重算时不能换。
3. **库没有只读开关**：`vfs` 里没有 `ReadOnly` 选项，只能自己包一层 `Backend`。且只「不实现」
   `Remover`/`Renamer`/`SetInfoer` 不够——库对没实现的接口是**静默跳过**（`dispatch.go` 的
   `handleClose` 是 `if ok` 才删），客户端会以为删成功了；这些方法必须显式返回 `ErrReadOnly`。
4. **没有就绪回调**：只有 bind 成功后的一条 `smb server listening` 日志。库改日志了就得退回
   端口探测（探测的可靠性差：可能连到占着这个端口的别人）。
5. **`Stop` 会等监听协程真正退出**（最多 `stopWait` = 3s，超时只在日志里留一句 WARN），
   所以紧接着 `Start` 不会撞 `EADDRINUSE`——早先不等的那版有这个坑，`TestStopThenStart`
   是它的回归用例。注意只有超时那条路会提前返回。
6. **445 是特权端口**（<1024 需 `CAP_NET_BIND_SERVICE`），普通用户 bind 得到
   `bind: permission denied`。见 `docs/running-on-445.md`。
7. **`setcap` 的三个坑**：对**文件**设、下次启动才生效；重新 `go build` 会清掉（写新文件再
   rename，xattr 不跟过去）；可执行文件在 `nosuid` 挂载点（`/tmp`、`go run` 的临时文件）上时
   能力被忽略，`setcap` 白设。
8. **带文件能力的进程对门户不可见**：`PR_GET_DUMPABLE` 变成 2，`/proc/<pid>/root` 同用户也读
   不到；`prctl(PR_SET_DUMPABLE, 1)` 能把标志位改回来，但 `cap_ptrace_access_check` 仍拦。
   门户因此回 `AccessDenied: Portal operation not allowed`。见 `docs/file-chooser.md`。
9. **`CapEff` 单独不够**：`net.ipv4.ip_unprivileged_port_start` 一旦被 sysctl 放开
   （`docs/running-on-445.md` 里的免 setcap 路线），`CapEff` 里没有 `CAP_NET_BIND_SERVICE`
   也照样能 bind 445。所以预判「这个端口要不要能力」要同时看两处：`CapEff` 第 10 位
   （`priv/priv_linux.go` 的 `CanBindPrivilegedPorts`，root 也走这条路——容器里
   `--cap-drop=NET_BIND_SERVICE` 的 root 会绑不上）加上 `/proc/sys/net/ipv4/ip_unprivileged_port_start`
   读到的下限（`UnprivilegedStart`，读不到按 1024）。授权链路的判据仍是「文件上有效果的能力
   （`getcap` 里带 `e`）+ 挂载点不带 nosuid」：后者用 `unix.Statfs` 的 `ST_NOSUID` 直接问内核，
   别再解析 `/proc/self/mountinfo`（转义、覆盖挂载都要自己处理）。
10. **`kdialog`/`zenity` 不是桌面标配**：KDE 桌面上 `kdialog` 也可能没装（本机就是），
   GNOME 一般自带 `zenity`。文件选择框的第二层因此要 `LookPath` 失败后静默退回 GTK 对话框。
11. **已验证**：`go test -race ./...`（真起服务 + `go-smb2` 客户端挂载、错误口令被拒、只读共享
   写/建/删/改名全被拒且磁盘内容不变、可写共享能写能删、重复启动/停止后再启动、端口冲突、
   日志序号）；`smbclient -p <port>` 实测 `ls`/`get`/`put`（只读时 `NT_STATUS_ACCESS_DENIED`）。
12. **便携判定没有「系统设置」可问**：`os.UserConfigDir()` 只答用户配置目录，能不能往
    可执行文件旁边写只能试。Linux 上装到只读挂载点时 `MkdirAll` 返回 `read-only file system`，
    装在 `/usr/bin` 而目录属于 root 时是 `permission denied`——两者都不必分别处理，统一当作
    「不可写」退回用户配置目录即可。
13. **`root`／`CAP_DAC_OVERRIDE` 下 `chmod 0555` 拦不住写**：`paths` 的「退回用户配置
    目录」分支在这类环境里根本造不出来，测试必须真去写一次探测文件再决定跳不跳，不能靠
    `os.Geteuid() != 0` 猜（能力位比 uid 复杂）。
14. **`os.Executable()` 给的是链接路径**：从 `PATH` 里以符号链接方式调用时，`data/` 会被建在
    链接所在目录而不是真正的可执行文件旁，所以要先 `filepath.EvalSymlinks` 再取 `Dir`。
15. **`os.Exit` 之前必须自己放单实例锁**：锁是在 `OnClosed` 里放的，而「授权后重启」走的是
    `os.Exit(0)`，那条路不执行。新进程启动第一件事就是 `flock(LOCK_NB)`，抢不到就打一行字
    `ErrAlreadyRunning` 然后退出——父亲的 stderr 早被 `detach` 掉，用户什么也看不到，只看到
    窗口消失、共享没了。「授权成功后重启不了」就是这个原因，不是 `setcap` 没生效。
    正确次序见 `ui/relaunch.go` 的 `handOver`：`Stop()` → 放锁 → 起进程 → 观察存活。
16. **重启后要看一眼新进程活没活**：`cmd.Start()` 返回 nil 只证明 fork/exec 成功，
    新进程可能立刻死（上面的锁、端口、库缺失都会）。`survived` 观察 `relaunchGrace`（1.5s）
    再交棒，早死就报出来并告诉用户手动重开——比「窗口自己消失」有用得多。
17. **未关 SMB1 的 Windows/WinPE 首帧是 SMB1 NEGOTIATE**：客户端先发 `\xFF SMB` + `0x72`
    的多协议协商包（方言表里夹带 `0x02FF`/`0xFFFF` 表示「我也会 SMB2/3」），真正的 Windows
    服务器会把它当 SMB2 协商来回答。库原来只认 `\xFE SMB`，`wire.Header.Parse` 判成
    `wire: bad protocol id (not an SMB2 packet)` 后**不回应、也不关连接**（`handleMessage`
    返回，读循环继续），客户端等到超时就是 `net use` 的「无法连接」/`系统错误 64`。
    实测首包（192.168.5.3 那台 PE）：`00 00 00 9b ff 53 4d 42 72 …`，flags2=`0x5318`、
    TID=`0xFFFF`、PID=`0xFFFE`。
    修法是 `smb/transport` 里加垫片：首帧是 SMB1 NEGOTIATE 就整帧换成一个等价的 SMB2
    NEGOTIATE 请求，交给库自己的协商流程（方言 2.0.2/2.1/3.0/3.0.2，`SecurityMode=0x0001`）。
    换帧时**必须解析 SMB1 body 里的方言表**：`WordCount=0` 后是 `ByteCount`（WORD），再往后是
    ASCII 方言名的**字符串数组**，不是 WORD 数组（`PC NETWORK PROGRAM 1.0`、`SMB 2.002`、
    `SMB 2.???`…）。一开始以为「方言表对结果没影响」，实测错——只声明到 2.1 的客户端收到
    `0x0302` 会直接掉头。通配符 `SMB 2.???` 只承诺到 2.1（Windows 7 也发它），不能据此报 3.x。
    同类实现：goshs `smbserver/server.go:412`（MIT）、macos-fuse-t/go-smb2
    `server/server.go:649`（AGPL，不可引）。
    上游只有 `v0.1.0`/`v0.2.0`，`main` 也没有这项修复，所以用 fork：
    `replace github.com/sonroyaalmerol/go-smb-server => github.com/KiLiMe/go-smb-server v0.2.1-smbtab.5`
    （`~/Sou/go-smb-server`，分支 `smb1-negotiate`）。`share/smb1_negotiate_test.go`
    锁住这条 replace：摘掉它，用例会在「读长度头」上超时 5 秒——正是 PE 的症状。
18. **库的协商响应不带 SPNEGO**：`handleNegotiate` 填 `NegotiateResponse` 时没设
    `SecurityBuffer`（只有会话建立阶段用 `result.OutputToken`），实测响应里
    `SecurityBufferLength = 0`。`smbclient` 照常接受（`\xFE SMB` 协商到 3.0.2 后正常认证），
    但 Windows 不容忍——已在 fork 里补 30 字节 `NegTokenInit`（`ntlmssp.MechListToken()`，
    只声明 NTLMSSP），tag `v0.2.1-smbtab.2`。
19. **会话建立的 challenge 被 Windows 静默拒绝**（未解决）：垫片 + SPNEGO 都补齐后，PE 会发
    SESSION_SETUP，我们回 `STATUS_MORE_PROCESSING_REQUIRED` + 合法的 SPNEGO `NegTokenResp`
    （`negState=accept-incomplete`、`supportedMech=NTLMSSP`、92 字节 challenge，
    `NegotiateFlags=0x60888235`，Samba 参考值 `0xE28A8235`），客户端**不再发第二帧**，
    60 秒后 RST，`net use` 报错误 53。嫌疑集中在 challenge 的 `TargetInfo`（只给了
    `MsvAvNbDomainName`，缺 `MsvAvNbComputerName`/`MsvAvTimestamp`）与客户端要求的
    NTLM `KEY_EXCH` 上。排查经过与下一步见 `docs/handoff-winpe.md`。
20. **`smbclient -m <方言>` 矩阵是定位协议细节最省力的手段**：修 2.x 支持时，2.0.2/2.1/3.0 全部
    `tree connect failed`，只有 3.0.2/3.1.1 能连；逐个方言跑一遍就把问题压到四条（
    `VALIDATE_NEGOTIATE_INFO` 响应必须正好 24 字节且用连接自己的方言、2.x 签名密钥直接用会话
    密钥 + HMAC-SHA256、验签要把签名字段当零）。这些错误本地复现不出来，只能靠真客户端。
21. **`servesmb` WinPE 挂载与嵌入验证**。上游提交 `7fe865e904fc14dbc57369a3758b9c0e773722ca`
    独立运行时，现场 WinPE 通过 SMB 3.1.1 完成认证并连接 `pxe`。多协议首包收到 `0x02FF`，
    下一帧的正式协商才确定方言。嵌入版用 `smbclient` 强制签名，验证了 SMB 2.1 与 3.1.1
    登录和列目录，再以 SMB 3.1.1 读取 WIM 文件及检查只读拒绝。
    上游的缓存文件句柄会跳过注册的文件系统，文件到尾后还会返回零字节成功。fork 补上由调用方
    管理监听器的 `ServeConn`、每连接独立的协议状态、只读拒绝、注册文件系统上的缓存句柄、
    EOF 响应及账号与 NTLM challenge 的处理。项目只启用 SMB2/3 文件服务，保留 SMB1 多协议协商。
22. **`servesmb` 对只讲 SMB1 的客户端不声不响地关连接**（本仓已改为明确拒绝）。`ServeConn`
    读到首帧 `\xFF SMB`（无 SMB2 方言标记）时直接 `return`，一个字节都不回；客户端只能等自己的
    超时，Windows/WinPE 那边表现为「找不到网络路径」/ 系统错误 53，与真实原因（协议版本对不上）
    毫无关系。用 `nc` 抓现场即可区分：连接建立后立刻 EOF 且本端收到 0 字节，就是这条路。
    fork 补丁 `v1.0.3-smb1refuse.1`（提交 `69f63aa`，基线 `8b7ba46`；`replace github.com/3xport/servesmb
    => github.com/KiLiMe/servesmb v1.0.3-smb1refuse.1`）：
    - `detectProtocol` 认出纯 SMB1 的 NEGOTIATE 后回一个 SMB1 应答：沿用请求头里的 flags，只补
      `SMB_FLAGS_SERVER_TO_REDIR`（实测字节 `0x98`），`Status=0xC00000BB`（`STATUS_NOT_SUPPORTED`），
      `WordCount=0`、`ByteCount=0`，然后才返回错误；
    - 新增 `SMB1DisabledError{Dialects []string}`（`Is(ErrSMB1Disabled)` 仍成立），把客户端声明的
      方言名带出来，调用方不必去解析错误文本；
    - `detectProtocol` 三处读错误从 `%v` 改成 `%w`：上层要能 `errors.Is(err, io.EOF)` 分辨
      「连上就断开」与真故障。
    本仓侧（`share/server.go`、`share/log.go`）：`accept` 成功后先记一行
    `INFO 客户端 <addr> 接入`（库只在认证成功/失败时回调，谈崩了什么都不说，没有这行就分不清
    「没连上来」和「连上了谈崩」），`ServeConn` 返回的拒绝再翻译成
    `WARN 客户端 <addr> 只会 SMB1（PC NETWORK PROGRAM 1.0、LANMAN1.0、NT LM 0.12），本服务只开 SMB2/3`。
    日志层只认窄接口 `DialectNames() []string`、不引用 fork 的具体类型和哨兵错误，所以摘掉
    `replace` 仍能编译；`share/smb1_refuse_test.go` 会以「读长度头得到 EOF」变红。
    `Stop` 期间用 `stopping` 标志吞掉这些 WARN，否则每次停止都刷一片「断开」。

23. **`uilite.TextArea` 不把外部对绑定值的修改画出来，日志面板因此一直是空的**。原来的日志
    面板是 `uilite.TextArea(c, &u.logs).Height(220)`，后台协程每 500ms 把 `Status()` 的日志拼成
    字符串写进 `u.logs`；实测值确实在变（打点确认 `Status()` 的 `LastSeq`、`Lines` 都在涨，
    `View` 也带着新行重建过），但面板始终停在启动那一刻的内容，看着像「服务端什么都没记」。
    换成 `uilite.Scroll(c).TrackScroll(&u.logScroll)` + 一列 `uilite.Text(...).Font("monospace")`
    后立刻正常（`build/linux-amd64` 实测：启动 → 客户端连上，面板自己长出三行）。代价是行文本
    不能框选复制，需要原文时用 `smbd_logs`（MCP）或终端里的诊断输出。
    轮询那一侧照 mygo 文档写：`mygo.RunOnMain(func(){ if u.Refresh() { win.Invalidate() } })`。
    `win.Update(func(){ u.Refresh() })` 也画得出来，但它每 500ms 整页重建一次（实测 40 秒建了
    79 次，改了上面那版是 5 次），且不等内容变化；`Refresh` 现在返回「有没有变」，没变不重画。

24. **认证成功之后库不再有回调，卡住时日志只有「登录」一行**。`servesmb` 的 `hooks.EventHooks`
    只覆盖登录成功/失败；`SESSION_SETUP` 之后（`TREE_CONNECT`、`CREATE`、`QUERY_DIRECTORY`…）
    无论谈成还是卡死，都一个字不记。WinPE 现场因此是：`接入` + `登录，普通用户 "mk"，方言 0x0311`
    之后什么都没有，客户端报「网络错误」。
    本仓加了只读旁路 `share/trace.go`：把 `Accept` 到的连接包一层，按 NetBIOS 会话头
    （4 字节，后 3 字节长度）切报文，只记录不改字节，用 `SMBSHARE_TRACE=1` 打开。日志形如
    ```
    11:20:02 DEBUG 收到 请求 TREE_CONNECT mid=2 路径 "\\192.168.5.1\pxe"
    11:20:02 DEBUG 发出 应答 TREE_CONNECT mid=2 0xc00000cc STATUS_BAD_NETWORK_NAME（共享名不存在）
    ```
    请求行带命令名、`mid`，`TREE_CONNECT` 额外解出 UNC 路径（UTF-16LE，偏移相对 SMB2 头）；
    应答行带状态码，常见的配一句人话。默认关闭。
    取值分两档：`=1` 精简（丢掉成功的 `READ`/`WRITE`，失败的仍留），`=all` 全量。实测 PE 侧
    复制一批镜像时 `=1` 也有 100 万行以上——缓冲只有 200 行，真正想看的那几条早被冲掉了，
    所以要过滤；`=all` 留给“协议本身对不对”这种问题。`trace_sniff_test.go` 锁切包、解码与
    两档过滤，`trace_wire_test.go` 锁「开了环境变量才出现、并且能看到 `TREE_CONNECT`/`CREATE`」。
    另：界面顶部那行计数曾写成「省略 N 行」，看着像丢数据，现已改成「只显示最近 N 行」——
    缓冲是定长的，`Since(0)` 算出的 `dropped` 是历史上总共滚出去多少条，不是本次丢了什么。

25. **`secret-tool` 是本机唯一不引依赖就能碰到的钥匙串入口，但它的接口有三处坑**。
    `libsecret-tools` 提供 `secret-tool`，实测（Ubuntu 22.04/GNOME，`secret-tool 0.20.5`）：
    - `secret-tool store --label L service smbshare account mk` **从 stdin 读口令**，argv 里只有属性；
      `secret-tool lookup service smbshare account mk` 把口令打到 stdout 并**补一个换行**（要 `TrimRight("\n")`）。
      这两点正好满足「口令不进 `ps`」。
    - 找不到条目时 `lookup` **以 1 退出、什么都不输出**（stderr 也是空的），所以「没有记录」和
      「真出错」只能靠退出码分；`clear` 删不存在的条目同样退 1，不能当失败。
    - 必须有会话总线：`DBUS_SESSION_BUS_ADDRESS`，或者 `$XDG_RUNTIME_DIR/bus` 这个 socket。
      `sudo`/`pkexec` 环境里这两样都没有，所以提权重启后要重存一次——`ui/relaunch.go`
      因此改成用 `SMBSHARE_PASS` 把表单里的口令带给新进程，而不是指望新进程去钥匙串里拿。
    - 钥匙串锁着时 `secret-tool` 会等人去解锁，不会自己退出；`secret` 给每次调用加了
      30 秒超时，超时按「没取到」处理（界面照旧让人手输），不阻塞启动。
    非 Linux 的两条路都有代价，所以暂时没做：Windows 走 DPAPI（`CryptProtectData`）要自己绑
    `crypt32` 并决定密文放哪；macOS 只有 `security add-generic-password -w <口令>`，口令必须写在
    argv 里，与 AGENTS.md 约定 5 直接冲突。

26. **`servesmb` 把文件名按字节偏移写成 UTF-16LE，中文名只显示第一个字**。现场表现：WinPE /
    `smbclient` 列共享，`中文文件.txt` 显示成 `中`。原因是 `pkg/smb2/handler.go` 里有五处
    手写编码：
    ```go
    b := make([]byte, len(s)*2)
    for i, r := range s { binary.LittleEndian.PutUint16(b[i*2:], uint16(r)) }
    ```
    `range` 给的是**字节**偏移（中文 3 字节/字符），被当成 UTF-16 单元下标，于是写出
    `中\x00\x00\x00文\x00\x00...`：每个非 ASCII 字符后面留一串 `0x0000`，客户端读名字遇到
    第一个 NUL 就截断。五处分别是 `QUERY_DIRECTORY` 的局部 `toUTF16`（0x25/0x02/0x12/0x11
    四个 infoClass 共用）、`FILE_NAME_INFORMATION`（0x09）、`FileNameInformation`（0x0B）、
    `FileFsVolumeInformation`、`FileFsAttributeInformation`。
    fork 补丁 `v1.0.3-smb1refuse.2`（提交 `2bb9cfa`）：统一走 `encodeUTF16LE`，并让它用
    `utf16.Encode([]rune(s))`（BMP 之外的字符编成代理对，以前 `uint16(r)` 会把 `𝄞` 截成
    `U+1D11E` 的低 16 位）。请求侧的解码本来就是按 `len/2` 取单元，没问题。
    实测（`smbclient -p 1446` 列 `/tmp/cnshare`）：补丁前 `中`/`简`，补丁后完整文件名。
    本仓的锁是 `share/uniname_test.go`：摘掉 `replace` 会拿到
    `"中\x00\x00文\x00\x00文\x00\x00件\x00\x00.txt"` 并变红。

27. **单流吞吐压在 AES-CMAC 上，不在 IO 上**。tmpfs 源、loopback、`smbclient get`
    300 MB 的实测：服务端 3.06 ms 用户 + 0.84 ms 内核 CPU / MiB，吞吐 337 MB/s，
    单核跑满。`pprof` 前三名是 `cmac.Write` 0.39s / `aes.encryptBlockAsm` 0.44s /
    `cmac.xor` 0.18s；一次签名 1 MiB 耗 1.75 ms。客户端在 `SESSION_SETUP` 里只把
    「支持签名」位置 1，上游就当成「要求」，于是**每条应答都签**——`smbclient` 收到
    未签名应答直接 `NT_STATUS_ACCESS_DENIED`（`smbclient -m 3.0` 复现），所以这个
    签名省不掉。
    另外一 MiB 数据在用户态被搬五遍：`make`（清零）→ `ReadAt` → `bytes.Buffer.Write`
    （增长再分配再拷）→ `Marshal` → compound 汇总 → `conn.Write`。
    fork 补丁 `v1.0.3-smb1refuse.3`（提交 `4fe7164` + `cc4fe5d`）：`cmac.Write` 改成
    直接扫入参、状态用定长数组、异或走两个 64 位字（1 MiB 输入 599 → 897 MB/s）；
    `SMB2Message` 加 `Prebuilt`/`Release`，READ 直接 `ReadAt` 进最终报文、头就地拼、
    签名签在同一块缓冲上、写完还池，单条应答不再经 `bytes.Buffer` 汇总。
    实测同一台机器：**吞吐 337 → 655 MB/s，服务端 CPU 3.90 → 1.40 ms/MiB**，sha256
    与源文件一致。零长度读仍走老路径（老路径回空数据应答，快路语义不同）。
    还剩的余量：`GOGC=off` 能到 501 MB/s（=再省掉 0.9 ms/MiB 的分配），说明池化还有
    空间；单核签名上限 ~900 MB/s，要喂满 10GbE 得把签名分到多核。
    本仓的锁是 `share/cmac_patch_test.go`：RFC 4493 四组向量 + 「签一个
    1 MiB 报文分配 < 64 KiB」；指向旧实现实测分配 1,050,722 字节，必红。
28. **`setcap =p` 不算生效**：文件上写的 `cap_net_bind_service=p` 只有 permitted 位，
    exec 时不带 effective，绑端口照样 `EACCES`。判别只能看 `getcap` 输出里的 flags 有没有
    `e`（`=ep`/`=eip`），不能只搜能力名——把 `=p` 报成成功，人就看到「已授权 → 重启 →
    还是没权限」，比不报更糟。另外 `getcap` 会把同组标志位的能力并成一段
    （`cap_chown,cap_net_bind_service=ep`），名字要按逗号拆开再比。
29. **`pkexec` 用退出码区分两种「没干成」**：`126` 是人在授权框上点了取消，`127` 是认证
    失败或策略拒绝（含「不是活跃会话」，polkit 的 `No session for cookie` 就落在这里）。
    两者都不该重试授权——再试只会再弹一次框，应当直接收手，把手抄的那条 `pkexec setcap` 给出去。
30. **`getcap` 不在默认安装里**（`libcap2-bin` 提供 `setcap`/`getcap`）。没有 `getcap` 就
    核对不了「能力到底生不生效」，只能信 `setcap` 的退出码——`priv` 里
    `fileCapState` 返回 `capUnknown` 的那条路就是这么走的。
31. **`uilite` 的 `Grow(1)` 要有「确定的高度」才长**：根节点不会自动撑满窗口，整页得
    自己 `.HeightPercent(100)`；否则表单下方的日志面板只会停在 `MinHeight`，窗口再高
    底下也空一片。**别为了防溢出在整页外面套 `Scroll`**：`Scroll` 的内容按自身高度布局，
    里面的 `Grow(1)` 完全失效（`MinHeightPercent(100)` 也不解析），面板就只剩最小高度。
    代价是窗口缩到比内容还矮时会切掉面板下半截——所以 `main.go` 的 `MinHeight` 要按
    「提示条出现时」的高度定（现在 700，默认 760）。
32. **能选中文本、能出右键菜单的是 `Selectable()`，不是 `Text()`**：`Text` 只负责把字画出来，
    每一行都是独立的标签，点一下、拖一下都不产生选区。要拖选、双击选词、右键出
    「复制 / 全选」、`Ctrl+C` 生效，得把**容器**（`Scroll`/`Column`/`Row`）标成
    `.Selectable()`——选区按容器算，里面的文本行自动参与，控件（按钮、输入框）不受影响。
    日志面板一开始只写了 `Text(...)`，看起来有字，其实一个字也选不中，是被指出才发现的。
    对照 PxeServer 时也不该照抄 `TextArea`：那是可编辑输入框，为空时会画出光标与占位态，
    换进只读日志面板就成了「像能编辑却编辑不了」。
33. **版式按 PxeServer 的「顶栏 + 选项卡 + 分节卡片」重排**，界面因此拆成外壳与页面文件
    （`ui.go` / `widget.go` / `home.go` / `logs.go` / `privilege.go`）。两条布局约束：
    参数页可以套 `Scroll`（内容比窗口高时能翻），**日志页不能套**——它靠 `Grow(1)` 撑满
    余下高度（第 31 条），套进 `Scroll` 就只剩 `MinHeight`。日志页改成外壳里直接切换：
    日志页自己占满高度，参数页包在 `Scroll` 里。
34. **`Window.CapturePage()` 出的是最小尺寸的图**：窗口写的是 `800x760`，`-capture`
    得到的一直是 `800x700`（= `MinHeight`）。所以版式要按 `MinHeight` 下的样子判断——截图
    看起来「底部卡片被切了」，实际是默认窗口比它高，切的是最小窗口下的样子。要确认默认
    高度，改 `MinHeight` 再看一眼即可。
