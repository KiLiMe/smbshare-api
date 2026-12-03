//go:build linux

package priv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 这一条是补丁的锁：只写了 =p 的文件绑端口照样 EACCES，判成成功会让人
// 看到「已授权 → 重启 → 还是没权限」，比不报还糟。
func TestParseGetcapPartialIsNotEffective(t *testing.T) {
	for _, out := range []string{
		"/opt/smbshare/smbshare cap_net_bind_service=p",
		"/opt/smbshare/smbshare cap_net_bind_service=i",
		"/opt/smbshare/smbshare cap_net_bind_service=ip",
	} {
		if got := parseGetcap(out); got == capEffective {
			t.Errorf("%q 没有 effective 位，不能判成生效，got %v", out, got)
		}
		if got := parseGetcap(out); got != capPartial {
			t.Errorf("%q 应当判成「有名字但没生效」，got %v", out, got)
		}
	}
}

func TestParseGetcapEffective(t *testing.T) {
	for _, out := range []string{
		"/opt/smbshare/smbshare cap_net_bind_service=ep\n",
		"/opt/smbshare/smbshare cap_net_bind_service=eip\n",
		"/opt/smbshare/smbshare cap_net_bind_service=+ep\n", // 老写法，getcap 输出里也可能出现
		"/opt/smbshare/smbshare cap_chown,cap_net_bind_service=ep\n",
	} {
		if got := parseGetcap(out); got != capEffective {
			t.Errorf("%q 应当判成生效，got %v", out, got)
		}
	}
}

func TestParseGetcapNone(t *testing.T) {
	for _, out := range []string{
		"",
		"\n",
		"/opt/smbshare/smbshare\n", // 文件上没有能力时 getcap 什么都不打
		"/opt/smbshare/smbshare cap_chown=ep\n",
		"/opt/smbshare/smbshare cap_net_raw=ep\n",
	} {
		if got := parseGetcap(out); got != capNone {
			t.Errorf("%q 应当判成没有能力，got %v", out, got)
		}
	}
}

// 授权失败时的文案要能直接照做：带上手动命令，而不是只说「失败了」。
func TestGrantWithoutSetcapSaysHowToInstall(t *testing.T) {
	// 这张表要在 PATH 里没有 setcap 的机器上才可测；有 setcap 时跳过，
	// 免得测试把系统状态当输入。
	if _, err := exec.LookPath("setcap"); err == nil {
		t.Skip("这台机器装了 setcap，这条分支在这里走不到")
	}
	err := Grant("/nonexistent/smbshare")
	if err == nil {
		t.Fatal("没有 setcap 却报成功")
	}
	if !strings.Contains(err.Error(), "libcap2-bin") || !strings.Contains(err.Error(), "setcap cap_net_bind_service=+ep") {
		t.Errorf("错误里要说装什么包、以及手动怎么加：%v", err)
	}
}

func TestGrantEmptyExe(t *testing.T) {
	err := Grant("")
	if err == nil {
		t.Fatal("空路径却报成功")
	}
	if !strings.Contains(err.Error(), "<可执行文件绝对路径>") {
		t.Errorf("空路径时给占位符命令，got %v", err)
	}
}

// 授权只走 pkexec：图形界面里没有终端可输 sudo 密码，混进第二条路只会
// 在免密 sudo 的机器上悄悄绕过 polkit，两边的行为就不一致了。
func TestGrantUsesPkexecOnly(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "sudo-ran")
	writeExec(t, filepath.Join(dir, "sudo"), "#!/bin/sh\necho ran >> "+marker+"\nexit 1\n")
	writeExec(t, filepath.Join(dir, "pkexec"), "#!/bin/sh\nexit 0\n")
	writeExec(t, filepath.Join(dir, "setcap"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir) // 只剩这张假的 PATH：真 setcap/pkexec 一概不在

	if err := Grant("/nonexistent/smbshare"); err != nil {
		t.Fatalf("pkexec 这条路该走通：%v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("调用了 sudo：授权只该走 pkexec")
	}
}

// writeExec 写一个可执行脚本，冒充系统命令。
func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("写 %s 失败：%v", path, err)
	}
}
