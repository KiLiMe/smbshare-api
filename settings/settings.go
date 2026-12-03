// Package settings 读写那份唯一的配置文件：上一次能跑通的参数。
//
// 只管「存什么」，位置由 paths 定。口令不在这里——它只从
// SMBSHARE_PASS 或界面输入取（AGENTS.md 约定 5），落盘等于把它交给
// 任何能读这个文件的人。
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/KiLiMe/smbshare-api/paths"
)

// Settings 是记住的那几个值。零值等于「没存过」：每一项都该由调用方的
// 内置默认值接住，所以这里不给默认值，免得两处默认值各自漂移。
type Settings struct {
	Dir      string `json:"dir,omitempty"`
	Share    string `json:"share,omitempty"`
	User     string `json:"user,omitempty"`
	Addr     string `json:"addr,omitempty"`
	Writable bool   `json:"writable,omitempty"`

	// RememberPass 是界面上的「记住口令（系统钥匙串）」。它记的只是「勾没勾」，
	// 口令本人在钥匙串里（见 secret）。
	//
	// 用指针是因为还没勾过就岔开：nil 表示这次不动这一个键，false 表示明确关掉。
	// 无界面入口（smbd）不关心这个开关，不能因为跑了一次 CLI 就把界面的勾选抹了。
	RememberPass *bool `json:"rememberPass,omitempty"`
}

// Path 是配置文件的位置。
func Path() (string, error) { return paths.SettingsPath() }

// Load 读上次存下的设置。文件不存在不算错，返回零值——第一次运行就是这种情形。
//
// 文件坏了也不算致命：调用方拿到错误后照常用自己的默认值，只提示一句。
// 半个配置文件不该让人开不了程序。
func Load() (Settings, error) {
	p, err := Path()
	if err != nil {
		return Settings{}, err
	}
	return loadAt(p)
}

// Save 把设置写回去。
//
// 先读回现有内容再覆盖已知的几项：主项目 PxeServer 将来可能往同一个文件里
// 加自己的键，这里不认识的键要留着，不能被一次保存抹掉。
func Save(s Settings) error {
	p, err := Path()
	if err != nil {
		return err
	}
	return saveAt(p, s)
}

func loadAt(path string) (Settings, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	m, err := decodeObject(path, raw)
	if err != nil {
		return Settings{}, err
	}
	var s Settings
	if err := pick(m, path, "dir", &s.Dir); err != nil {
		return Settings{}, err
	}
	if err := pick(m, path, "share", &s.Share); err != nil {
		return Settings{}, err
	}
	if err := pick(m, path, "user", &s.User); err != nil {
		return Settings{}, err
	}
	if err := pick(m, path, "addr", &s.Addr); err != nil {
		return Settings{}, err
	}
	if err := pick(m, path, "writable", &s.Writable); err != nil {
		return Settings{}, err
	}
	if err := pick(m, path, "rememberPass", &s.RememberPass); err != nil {
		return Settings{}, err
	}
	return s, nil
}

func saveAt(path string, s Settings) error {
	m := map[string]json.RawMessage{}
	if raw, err := os.ReadFile(path); err == nil {
		// 坏文件就不继承了：反正内容已经读不出来，覆盖掉比继续报错有用。
		if kept, err := decodeObject(path, raw); err == nil {
			m = kept
		}
	}
	fields := map[string]any{
		"dir": s.Dir, "share": s.Share, "user": s.User,
		"addr": s.Addr, "writable": s.Writable,
	}
	for k, v := range fields {
		// 空值不写，省得文件里躺着一串 "" 让人以为程序想要空目录。
		if isZero(v) {
			delete(m, k)
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("编码 %s：%w", k, err)
		}
		m[k] = raw
	}
	// rememberPass 只在调用方表态时才动：无界面入口不管这个开关，
	// 它保存一次配置就把界面上的勾选删了，那就没人知道该不该读钥匙串。
	if s.RememberPass != nil {
		if *s.RememberPass {
			m["rememberPass"] = json.RawMessage("true")
		} else {
			delete(m, "rememberPass")
		}
	}
	if len(m) == 0 {
		// 没有任何设置要记：删掉文件本身，不留下一个 {} 让人猜。
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(data, '\n'))
}

// writeFile 先写临时文件再改名：写到一半断电不会留下半个 JSON。
func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建目录 %s：%w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // 改名成功后这里删不到东西，失败时才用得上
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func decodeObject(path string, raw []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s 不是有效的 JSON 对象：%w", path, err)
	}
	return m, nil
}

// pick 取一个键。类型不对就说清是哪个键、哪个文件——这种错必须能自己改好。
func pick(m map[string]json.RawMessage, path, key string, dst any) error {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%s 的 %s：%w", path, key, err)
	}
	return nil
}

func isZero(v any) bool {
	switch x := v.(type) {
	case string:
		return x == ""
	case bool:
		return !x
	}
	return false
}
