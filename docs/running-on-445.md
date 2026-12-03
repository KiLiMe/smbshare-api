# 以 445 运行

WinPE 的 `net use` 只能连 445，而 Linux 上 <1024 的端口需要 `CAP_NET_BIND_SERVICE`。

## 图形界面：不用手动做

**启动之前就会提示**：程序开局读一次 `/proc/self/status` 的 `CapEff` 与
`/proc/sys/net/ipv4/ip_unprivileged_port_start`，发现「端口在下限之下、进程又没有
`CAP_NET_BIND_SERVICE`」就直接出提示条，不必先点一次「启动」看报错。把地址改到下限之上
提示条就消失。`smbd diag` 里有同一项检查（`privileged`）。

点「启动」若仍然没权限（能力在别处加上了却被 `nosuid` 吃掉、或 `ip_unprivileged_port_start`
被人临时改了回来），界面会整块变灰并在下面出提示条：

- **使用 pkexec 授权并重启**：程序自己跑 `pkexec setcap cap_net_bind_service=+ep <自身路径>`
  （与 PxeServer 同一套：`setcap` 只放这一位能力，认证框由 polkit 弹，不走 `sudo`——图形
  界面里没有终端可输密码）。成功后带着你填的目录/共享名/地址重启自己（口令经环境变量
  `SMBSHARE_PASS` 传给新进程，不进 `argv`）。
- **先不授权**：收起提示条，去改地址或干别的。

授权失败的原因会一并显示（含手抄命令）。会失败的情况：没有 `setcap`（缺 `libcap2-bin`）、
`pkexec` 没跑通、人在授权框上点了取消（退出码 126）或 polkit 拒了这次请求（127）、`setcap` 只写上了 `=p` 而没带 effective 位、可执行文件在 `nosuid` 挂载点上
（`/tmp`、部分容器的 overlay）。

文件上已经有生效的能力（`getcap` 的输出里带 `e`）时再点这个按钮不会重复弹授权框：
`priv` 先核对一遍就直接重启。

## 手动做

```bash
pkexec setcap cap_net_bind_service=+ep "$(readlink -f build/linux-amd64/smbshare)"   # 只放权给这个程序
sudo sysctl -w net.ipv4.ip_unprivileged_port_start=443                # 或整机放开下限（重启失效）
```

`setcap` 只影响**下次启动**，且**重新 `go build` 会清掉**（`Scripts/build.sh --install`
覆盖安装同样清掉——装完脚本会把该执行的那条命令打印出来，但不替你放权）。

两条都不做时，命令行可以临时用 `-addr :4450` 跑自测（界面不提供这个退路了）：WinPE 连不上。

## 客户端

```cmd
net use Z: \\192.168.1.152\pxe /user:pxe <口令>
dir Z:\
```

```bash
smbclient //192.168.1.152/pxe -U 'pxe%<口令>' -c 'ls; get install.wim'
smbclient //127.0.0.1/pxe -p 4450 -U 'pxe%<口令>' -c 'ls'
```
