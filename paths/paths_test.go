package paths

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// standAt 让进程看起来从 exeDir 运行，并把用户配置目录指到 configDir。
// 判定结果有缓存，所以每次都把 once 清回零值。
func standAt(t *testing.T, exeDir, configDir string) {
	t.Helper()
	oldExe, oldCfg := executableDir, userConfigDir
	executableDir = func() (string, error) { return exeDir, nil }
	userConfigDir = func() (string, error) { return configDir, nil }
	once, dir, origin, chooseErr = sync.Once{}, "", "", nil
	t.Cleanup(func() {
		executableDir, userConfigDir = oldExe, oldCfg
		once, dir, origin, chooseErr = sync.Once{}, "", "", nil
	})
}

// requireUnwritable 把 dir 改成不可写；改不成（root、容器里带 CAP_DAC_OVERRIDE）
// 就跳过——那种环境下「不可写」造不出来，硬跑只会得到错误结论。
func requireUnwritable(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Skip("这个文件系统不支持改权限：", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	probe := filepath.Join(dir, ".writable-probe")
	if err := os.WriteFile(probe, nil, 0o644); err == nil {
		os.Remove(probe)
		t.Skip("这个进程能往 0555 目录里写（root 或 CAP_DAC_OVERRIDE），造不出「不可写」")
	}
}

func mustDir(t *testing.T) string {
	t.Helper()
	d, err := Dir()
	if err != nil {
		t.Fatalf("Dir()：%v", err)
	}
	return d
}

// 发布包自带 data 目录：直接用它，不新建也不碰用户配置目录。
func TestPortableWhenDataExists(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, dataName)
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "cfg")
	standAt(t, root, cfg)

	if !Portable() {
		t.Error("Portable() = false，可执行文件旁有 data 目录")
	}
	if got := mustDir(t); got != data {
		t.Errorf("Dir() = %q，想要 %q", got, data)
	}
	if o, _ := Why(); o != BesideExe {
		t.Errorf("Why() = %q，想要 %q", o, BesideExe)
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Error("该走便携时不该碰用户配置目录")
	}
}

// 默认便携：可执行文件旁没有 data，但建得出来 —— 建出来用它。
func TestCreatesDataBesideExecutable(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "cfg")
	standAt(t, root, cfg)

	if got, want := mustDir(t), filepath.Join(root, dataName); got != want {
		t.Errorf("Dir() = %q，想要 %q", got, want)
	}
	if o, _ := Why(); o != Created {
		t.Errorf("Why() = %q，想要 %q", o, Created)
	}
	if !Portable() {
		t.Error("Portable() = false，但目录就在可执行文件旁")
	}
	if st, err := os.Stat(filepath.Join(root, dataName)); err != nil || !st.IsDir() {
		t.Errorf("data 目录没建出来：%v", err)
	}
	if _, err := os.Stat(filepath.Join(mustDir(t), appName+".json")); err == nil {
		t.Error("判定目录时就该建配置文件")
	}
}

// 装到不可写的位置：退回用户配置目录，并把目录建出来。
func TestFallsBackToUserConfig(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "cfg")
	requireUnwritable(t, root)
	standAt(t, root, cfg)

	want := filepath.Join(cfg, appName)
	if got := mustDir(t); got != want {
		t.Errorf("Dir() = %q，想要 %q", got, want)
	}
	if o, _ := Why(); o != UserConfig {
		t.Errorf("Why() = %q，想要 %q", o, UserConfig)
	}
	if Portable() {
		t.Error("Portable() = true，但用的是用户配置目录")
	}
	if st, err := os.Stat(want); err != nil || !st.IsDir() {
		t.Errorf("用户配置目录没建出来：%v", err)
	}
}

// data 是个同名文件时不算便携版：判定看的是目录，不是名字。
func TestDataFileIsNotPortable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, dataName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "cfg")
	standAt(t, root, cfg)

	o, _ := Why()
	if o == BesideExe || o == Created {
		t.Errorf("Why() = %q，data 是文件不是目录", o)
	}
	if Portable() {
		t.Error("Portable() = true，data 是文件")
	}
}

// 两处都拿不到，必须报错而不是静默用一个临时目录。
func TestNoWritablePlace(t *testing.T) {
	root := t.TempDir()
	requireUnwritable(t, root)
	oldExe, oldCfg := executableDir, userConfigDir
	executableDir = func() (string, error) { return root, nil }
	userConfigDir = func() (string, error) { return "", os.ErrNotExist }
	once, dir, origin, chooseErr = sync.Once{}, "", "", nil
	t.Cleanup(func() {
		executableDir, userConfigDir = oldExe, oldCfg
		once, dir, origin, chooseErr = sync.Once{}, "", "", nil
	})

	if _, err := Dir(); err == nil {
		t.Error("Dir() 没报错，两处都不可写")
	}
	if _, err := SettingsPath(); err == nil {
		t.Error("SettingsPath() 没报错")
	}
}

func TestSettingsPath(t *testing.T) {
	root := t.TempDir()
	standAt(t, root, filepath.Join(t.TempDir(), "cfg"))
	got, err := SettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, dataName, appName+".json")
	if got != want {
		t.Errorf("SettingsPath() = %q，想要 %q", got, want)
	}
}
