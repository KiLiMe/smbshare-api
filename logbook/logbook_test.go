package logbook

import "testing"

// 零值必须是 Info：忘了标注级别的行按「提示」处理，至少还看得见。
// 若零值是 Debug，那种行会被界面的默认筛选悄悄吃掉——排查时最难发现的就是
// 这种沉默。
func TestZeroLevelIsInfo(t *testing.T) {
	var l Level
	if l != Info {
		t.Fatalf("Level 零值是 %v，应当是 Info", l)
	}
	if l.Tag() != "INFO" {
		t.Fatalf("零值的 Tag 是 %q，应当是 INFO", l.Tag())
	}
}

// 严重程度必须单调：界面的「警告以上」靠 >= 判，顺序错了就会漏掉错误行。
func TestLevelOrder(t *testing.T) {
	order := []Level{Debug, Info, Warn, Error}
	for i := 1; i < len(order); i++ {
		if !(order[i-1] < order[i]) {
			t.Fatalf("%v 应当比 %v 严重", order[i], order[i-1])
		}
	}
}

// Tag 是日志正文里那个词，也是 grep 与 SMBSHARE_TRACE 开关认的东西：
// 改了它就等于改了日志格式。
func TestTag(t *testing.T) {
	for _, c := range []struct {
		l    Level
		want string
	}{
		{Debug, "DEBUG"}, {Info, "INFO"}, {Warn, "WARN"}, {Error, "ERROR"},
		{Level(99), "INFO"}, // 越界的当 Info：宁可多显示一行，也别丢掉
	} {
		if got := c.l.Tag(); got != c.want {
			t.Errorf("Tag(%d) = %q，要的是 %q", c.l, got, c.want)
		}
	}
}
