package priv

import "testing"

func TestPort(t *testing.T) {
	for _, c := range []struct {
		addr string
		port int
		ok   bool
	}{
		{":445", 445, true},
		{"0.0.0.0:4450", 4450, true},
		{"[::]:139", 139, true},
		{"127.0.0.1:0", 0, true},
		{"", 0, false},
		{":", 0, false},
		{"garbage", 0, false},
		{":abc", 0, false},
		{":-1", 0, false},
	} {
		port, ok := Port(c.addr)
		if port != c.port || ok != c.ok {
			t.Errorf("Port(%q) = %d,%v，要的是 %d,%v", c.addr, port, ok, c.port, c.ok)
		}
	}
}

// PortText 只给错误信息用，但它出现在「被占用」和「要特权」两处提示里：
// 写错了会变成「端口 :445 已被占用」这种看不出毛病的句子。
func TestPortText(t *testing.T) {
	for _, c := range []struct{ addr, want string }{
		{":445", "445"},
		{"0.0.0.0:4450", "4450"},
		{"[::]:139", "139"},
		{"garbage", "garbage"}, // 取不出端口就原样给出，别给空串
		{"", ""},
	} {
		if got := PortText(c.addr); got != c.want {
			t.Errorf("PortText(%q) = %q，要的是 %q", c.addr, got, c.want)
		}
	}
}
