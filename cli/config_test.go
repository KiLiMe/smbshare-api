package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// atDataDir 把配置目录指到临时目录：测试不碰开发机上真实的那份。
func atDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SMBSHARE_DATA", dir)
	return dir
}

func writeConfig(t *testing.T, dir, body string) {
	t.Helper()
	path := filepath.Join(dir, "smbshare.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readConfig(t *testing.T, dir string) (map[string]any, error) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "smbshare.json"))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// run 跑一次子命令，返回 out/errOut 和退出码。
func run(args ...string) (stdout, stderr string, code int) {
	var o, e bytes.Buffer
	res := Run(args, strings.NewReader(""), &o, &e)
	return o.String(), e.String(), res.Code
}

func TestConfigReportsEmpty(t *testing.T) {
	dir := atDataDir(t)
	out, _, code := run("config", "-json")
	if code != 0 {
		t.Fatalf("退出码 %d：%s", code, out)
	}
	var got struct {
		Path     string         `json:"path"`
		Origin   string         `json:"origin"`
		Portable bool           `json:"portable"`
		Exists   bool           `json:"exists"`
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, out)
	}
	if want := filepath.Join(dir, "smbshare.json"); got.Path != want {
		t.Errorf("path = %q，想要 %q", got.Path, want)
	}
	if got.Origin != "env" {
		t.Errorf("origin = %q，想要 env", got.Origin)
	}
	if got.Portable {
		t.Error("SMBSHARE_DATA 指定时不算便携")
	}
	if got.Exists {
		t.Error("还没写过，exists 该是 false")
	}
}

// 没给子命令的 flag 用配置文件里的值：这是「上次能跑通的那组」的意义所在。
func TestAdoptFillsUnsetFlags(t *testing.T) {
	dir := atDataDir(t)
	writeConfig(t, dir, `{"dir":"/tmp/from-cfg","share":"cfgshare","addr":":4457","user":"cfguser"}`)

	// diag 不启动任何东西，正好用来看参数取到了哪些值。
	// 目录不存在，diag 会判失败；这里只看参数取到了哪些值。
	out, errOut, _ := run("diag", "-json")
	var got struct {
		Dir   string `json:"dir"`
		Share string `json:"share"`
		User  string `json:"user"`
		Addr  string `json:"addr"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, out)
	}
	if got.Dir != "/tmp/from-cfg" || got.Share != "cfgshare" ||
		got.User != "cfguser" || got.Addr != ":4457" {
		t.Errorf("没从配置文件取值：%+v\nstderr：%s", got, errOut)
	}
}

// 命令行上写了的要压过配置文件，不然「显式指定」会被上次的值悄悄盖掉。
func TestFlagBeatsConfig(t *testing.T) {
	dir := atDataDir(t)
	writeConfig(t, dir, `{"addr":":4457","share":"cfgshare"}`)

	out, _, _ := run("diag", "-json", "-addr", ":9999", "-share", "typed")
	var got struct {
		Share string `json:"share"`
		Addr  string `json:"addr"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, out)
	}
	if got.Addr != ":9999" || got.Share != "typed" {
		t.Errorf("命令行没压过配置文件：%+v", got)
	}
}

// -no-config 一个字节都不该读，也不该写。
func TestNoConfigIgnoresFile(t *testing.T) {
	dir := atDataDir(t)
	writeConfig(t, dir, `{"addr":":4457"}`)

	out, _, _ := run("diag", "-json", "-no-config")
	var got struct {
		Addr string `json:"addr"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, out)
	}
	if got.Addr != ":445" {
		t.Errorf("addr = %q，-no-config 时该用内置默认 :445", got.Addr)
	}
}

// probe 跑通后要把生效的参数记下来——下次不带参数就是这一组。
func TestProbeRemembers(t *testing.T) {
	dir := atDataDir(t)
	t.Setenv("SMBSHARE_PASS", "testpass")
	shareDir := filepath.Join(t.TempDir(), "share")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}

	_, errOut, code := run("probe", "-dir", shareDir, "-addr", freeAddr(t), "-share", "boot")
	if code != 0 {
		t.Fatalf("probe 失败（%d）：%s", code, errOut)
	}
	got, err := readConfig(t, dir)
	if err != nil {
		t.Fatalf("probe 之后没有配置文件：%v", err)
	}
	if got["share"] != "boot" || got["dir"] != shareDir {
		t.Errorf("记住的值不对：%v", got)
	}
	if _, ok := got["pass"]; ok {
		t.Error("口令不该落盘")
	}
}

// probe 也要先 adopt：它是最常被拿来「试一组参数」的命令。
func TestProbeAdoptsConfig(t *testing.T) {
	dir := atDataDir(t)
	t.Setenv("SMBSHARE_PASS", "testpass")
	shareDir := filepath.Join(t.TempDir(), "share")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	writeConfig(t, dir, `{"dir":"`+shareDir+`","share":"fromcfg","addr":"`+addr+`"}`)

	out, errOut, code := run("probe")
	if code != 0 {
		t.Fatalf("probe 没沿用配置文件（%d）：%s%s", code, out, errOut)
	}
	if !strings.Contains(out, addr) {
		t.Errorf("探测的不是配置里的端口 %s：%s", addr, out)
	}
	got, err := readConfig(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got["share"] != "fromcfg" {
		t.Errorf("share = %v，想要 fromcfg", got["share"])
	}
}

// freeAddr 拿一个刚释放的端口：探测要真绑定，不能和固定端口撞车。
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return ":" + port
}
