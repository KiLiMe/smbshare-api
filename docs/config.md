# 配置文件

只有一份，存上一次**真的跑通**的那组参数。口令不在里面。

## 位置：默认便携

参考了 wt-go 的 ADR-83，但把默认反了过来——wt-go 要显式 `-portable`，这里默认就是便携。

| 判定顺序 | 落点 | `smbd config` 里显示 |
| --- | --- | --- |
| 1. 环境变量 `SMBSHARE_DATA` | 指定的目录 | `（SMBSHARE_DATA 指定）` |
| 2. 可执行文件旁已有 `data/` 目录 | 该目录 | `（可执行文件旁，便携）` |
| 3. 可执行文件旁能建出 `data/` | 建出来用它 | `（可执行文件旁，本次创建，便携）` |
| 4. 上面都不行（装到 `/usr/bin` 这类） | `$XDG_CONFIG_HOME/smbshare`（`os.UserConfigDir`） | `（用户配置目录；可执行文件旁不可写）` |

文件名固定 `smbshare.json`，权限 `0644`。判定结果在进程内缓存一次——第 3 条要真去建目录才算数，
不能每次问都再试一遍。

第 1 条是给测试和 CI 用的：`go test` 里 `t.Setenv("SMBSHARE_DATA", t.TempDir())`
就站在临时目录上，不碰开发机上真实的那份。

`main.go` 里那个 `data/` 目录（`//go:embed build/appicon.png` 的来源）与配置的 `data/`
**不是一回事**：前者是构建产物，后者在可执行文件旁边。名字撞了，别混。

## 日志文件也在这一处

`smbshare.log` 与配置文件同目录（`paths.LogPath()`），界面与 `smbd serve` 写的是同一份：

- 每次启动写一行会话头 `===== 2025-11-30 10:33:21 会话开始 =====`（带日期，跨天的日志才排得出先后）。
- 超过 2 MB 滚成 `smbshare.log.old`，只留一代，新文件开头留一行「轮转，前一段见 …」。
- 界面上的「清空」只清面板，文件里的记录保留——留痕与看板是两件事。
- 写盘走 `logbook` 的单协程队列，队列满就丢文件副本，绝不阻塞服务线程。
- 打不开日志不算错：共享是主功能，日志是留痕，只在 stderr 说一句就照常起。

## 里面存什么

```json
{
  "addr": ":4451",
  "dir": "/srv/pxe",
  "share": "boot",
  "user": "pxe",
  "rememberPass": true
}
```

- 只有 `dir`/`share`/`user`/`addr`/`writable`/`rememberPass` 六项（最后一项是钥匙串那一节的事）。
- 空值不写：`writable: false` 是默认值，不会出现在文件里；`rememberPass: false` 同理。
- 一项都没有时**删掉文件**，不留一个 `{}` 让人猜。
- 不认识的键原样留着（主项目 PxeServer 将来可能往同一个文件里加东西）。
- 原子写：`os.CreateTemp` + `os.Rename`，写到一半断电不会留下半个 JSON。
- 读坏文件不会让程序起不来：照常用内置默认值，只提示一句。

## 三个入口怎么用它

命令行（`serve`/`diag`/`probe`/`mcp` 都一样）：

1. 命令行上**写了**的 flag 说了算；没写的用配置文件里的值；配置文件里也没有才用内置默认。
   实现是 `cli/cli.go` 的 `flags.adopt`，靠 `fs.Visit` 知道哪几个是「真写了」。
2. 命令跑成功之后 `flags.remember` 把生效的那组写回去。`serve` 在 `Start` 成功后、
   `probe` 在探测开跑前、`mcp` 在第一次 `smbd_start` 成功之后。
3. `-no-config` 两头都关掉：不读、不写，行为回到引入配置文件之前。
   排查「为什么默认值和上次不一样」时先加它。

图形界面（`main.go`）：同样先 `flag.Visit`，没写的项用配置里的值；成功启动后由
`ui.OnStarted` 回调交给 `main` 存。界面不认识 `settings`——`ui` 只知道
「起来了」这件事发生了。

**只有成功才记**：启动失败（比如 445 没权限）不写文件。否则下次双击就又撞同一堵墙，
而且没有任何提示说明为什么。

## 两个刻意的取舍

- **口令永远不落盘。** 只从 `SMBSHARE_PASS`、界面输入框或系统钥匙串取（AGENTS.md 约定 5）。
  写进配置文件等于交给任何能读这个文件的人，而且以后会有人把它 commit 上去。
  界面上的「记住口令」存的是钥匙串，不是这个文件（见下一节）。
- **相对路径按原样存。** `smbd probe -dir share1` 存的就是 `share1`，下次在别的目录
  下运行会指向别的地方。界面每次存的是绝对路径（它的初值来自 `os.Getwd`），所以只有
  命令行会出现这种情况。要跨目录复现就把 `-dir` 写成绝对路径。

## 记住口令（系统钥匙串）

界面口令框下面那个「记住口令」复选框管的是钥匙串，不是这份 JSON：`rememberPass` 只记
「勾没勾」，口令本身在 Secret Service 里（`secret`）。

| 项 | 值 |
| --- | --- |
| 实现 | Linux 调 `secret-tool`（要装 `libsecret-tools`）；Windows 的 DPAPI、macOS 的 keychain 未做 |
| 检索属性 | `service smbshare account <NTLM 用户名>` |
| 什么时候写 | 只在 `Start` 成功之后（跟参数一样，失败不存） |
| 什么时候删 | 取消勾选后再成功启动一次；口令框清空也一样 |
| 什么时候读 | 开窗时若勾着且口令框是空的，后台读一次回填 |

没装 `libsecret-tools` 或没有会话总线的机器上不画这个复选框——不假装支持。
口令只经 `stdin`/`stdout` 过手，命令行参数里（`ps` 看得见的地方）从不出现。

要确认存进去了、或要清掉：

```bash
secret-tool search service smbshare      # 列出属性，不打印口令
secret-tool lookup service smbshare account mk   # 打印口令（自己看就行，别贴进 issue）
secret-tool clear  service smbshare account mk
```

## 会不会被清掉

便携位置的好处是「拷到哪配置跟到哪」，代价是它跟产物住在同一个目录里：

- **本地反复构建不丢配置。** mygo 每次都会重写整个 `build/<os>-<arch>/`，所以脚本在编译前把
  `data/` 挪到 `build/.data-keep.*`，编完（成功、失败、Ctrl-C 都算）再挪回去，`trap` 保证的。
  `--clean` 也只清产物，不清 `data/`。
- **把产物目录整体盖到别的机器会丢。** `rsync --delete`、整目录解压覆盖都能把 `data/` 一起盖掉，
  脚本管不到这一步。要留就三选一：拷的时候 `--exclude 'data/'`；装到不可写位置（`/usr/bin`，
  走第 4 条判定，配置落 `~/.config/smbshare/smbshare.json`，升级重装都不动）；
  或者 service 里给一个 `SMBSHARE_DATA=/var/lib/smbshare`。
- 丢的只有那几项参数，口令本来就不在文件里（钥匙串里的那份不跟着产物目录走）。

## 看一眼

```bash
smbd config          # 路径、来历、内容
smbd config -json    # 给脚本和 AI 读：path/origin/portable/exists/settings
```

`smbd config` 不启动任何东西，也不写任何东西。
