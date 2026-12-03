package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 没存过：返回零值且不报错——第一次运行就是这种情形。
func TestLoadMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "none.json")
	s, err := loadAt(path)
	if err != nil {
		t.Fatalf("Load()：%v", err)
	}
	if s != (Settings{}) {
		t.Errorf("Load() = %+v，想要零值", s)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "smbshare.json")
	want := Settings{Dir: "/srv/pxe", Share: "boot", User: "pxe", Addr: ":4450", Writable: true}
	if err := saveAt(path, want); err != nil {
		t.Fatalf("Save()：%v", err)
	}
	got, err := loadAt(path)
	if err != nil {
		t.Fatalf("Load()：%v", err)
	}
	if got != want {
		t.Errorf("往返后 = %+v，想要 %+v", got, want)
	}
}

// 只读是默认值，不该在文件里写一行 "writable": false 让人以为存了什么。
func TestSaveOmitsZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	if err := saveAt(path, Settings{Dir: "/srv/pxe"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "writable") {
		t.Errorf("空值不该落盘：%s", text)
	}
	if !strings.Contains(text, `"dir": "/srv/pxe"`) {
		t.Errorf("该有 dir：%s", text)
	}
}

// 没有任何设置要记时不留空壳文件。
func TestSaveEmptyRemovesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	if err := saveAt(path, Settings{Dir: "/srv/pxe"}); err != nil {
		t.Fatal(err)
	}
	if err := saveAt(path, Settings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("应当删掉文件，实际 %v", err)
	}
}

// 不认识的键要留着：主项目将来可能往同一个文件里加东西。
func TestSaveKeepsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	original := `{"dir":"/old","dhcp":{"pool":"10.0.0.0/24"},"port":67}`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveAt(path, Settings{Dir: "/srv/pxe", Addr: ":4450"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"dhcp", "port"} {
		if _, ok := m[key]; !ok {
			t.Errorf("保存后丢了 %s：%s", key, raw)
		}
	}
	var dir string
	if err := json.Unmarshal(m["dir"], &dir); err != nil || dir != "/srv/pxe" {
		t.Errorf("dir = %q（%v），想要 /srv/pxe", dir, err)
	}
}

// 坏文件要报出文件名和位置，而不是只说一句 invalid character。
func TestLoadCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	if err := os.WriteFile(path, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAt(path); err == nil {
		t.Fatal("坏文件应当报错")
	} else if !strings.Contains(err.Error(), path) {
		t.Errorf("错误里要有文件名：%v", err)
	}
}

// 类型不对要说清是哪个键，否则用户只能一行行猜。
func TestLoadWrongType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	if err := os.WriteFile(path, []byte(`{"writable":"yes"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := loadAt(path)
	if err == nil {
		t.Fatal("类型不对应当报错")
	}
	if !strings.Contains(err.Error(), "writable") {
		t.Errorf("错误里要指出是哪个键：%v", err)
	}
}

// 「记住口令」的开关只是配置文件里的一个 key，口令本身不在这里。
func TestRememberPassRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	on := true
	if err := saveAt(path, Settings{Dir: "/srv/pxe", RememberPass: &on}); err != nil {
		t.Fatalf("Save()：%v", err)
	}
	got, err := loadAt(path)
	if err != nil {
		t.Fatalf("Load()：%v", err)
	}
	if got.RememberPass == nil || !*got.RememberPass {
		t.Errorf("rememberPass 没读回来：%+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "pass\":") || strings.Contains(string(raw), "s3cret") {
		t.Errorf("配置文件里不该出现口令：\n%s", raw)
	}
}

// 无界面入口（smbd）保存配置时不是这个开关的当事人：它压根没传 RememberPass，
// 那这一次就不该动这个键，否则界面的勾选被一次 CLI 调用悄悄抹掉。
func TestSaveWithoutRememberLeavesKeyAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	on := true
	if err := saveAt(path, Settings{Dir: "/srv/pxe", RememberPass: &on}); err != nil {
		t.Fatal(err)
	}
	if err := saveAt(path, Settings{Dir: "/srv/other"}); err != nil {
		t.Fatal(err)
	}
	got, err := loadAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.RememberPass == nil || !*got.RememberPass {
		t.Errorf("CLI 保存一次就把界面勾选抹了：%+v", got)
	}
	if got.Dir != "/srv/other" {
		t.Errorf("Dir = %q，想要 /srv/other", got.Dir)
	}
}

// 明确关掉时把这个键删掉，文件里不留 "rememberPass": false。
func TestSaveRememberFalseRemovesKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	on, off := true, false
	if err := saveAt(path, Settings{Dir: "/srv/pxe", RememberPass: &on}); err != nil {
		t.Fatal(err)
	}
	if err := saveAt(path, Settings{Dir: "/srv/pxe", RememberPass: &off}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "rememberPass") {
		t.Errorf("关掉后不该还留着这个键：\n%s", raw)
	}
}

// 没表态时连键都没有，读回来是 nil——界面据此用「上次没勾过」。
func TestRememberPassAbsentIsNil(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smbshare.json")
	if err := saveAt(path, Settings{Dir: "/srv/pxe"}); err != nil {
		t.Fatal(err)
	}
	got, err := loadAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.RememberPass != nil {
		t.Errorf("got %v，想要 nil", *got.RememberPass)
	}
}
