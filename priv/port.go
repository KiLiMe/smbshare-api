package priv

import (
	"strconv"
	"strings"
)

// Port 从 host:port 里取端口号。地址不合法时返回 false，判断交给调用方：
// 「地址写错了」和「端口要能力」是两件事，不该在这里混成一句。
func Port(addr string) (int, bool) {
	i := strings.LastIndexByte(addr, ':')
	if i < 0 || i == len(addr)-1 {
		return 0, false
	}
	n, err := strconv.Atoi(addr[i+1:])
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// PortText 是 addr 里端口那一段的原文，给人看的：区间写错时提示「:7869 该是
// :786」，被占用时说「1234 已被占用」，两者都只要这一段，不要整个地址。
// 取不出端口时返回整个地址——宁可笑一点，也别给个空串。
func PortText(addr string) string {
	if i := strings.LastIndexByte(addr, ':'); i >= 0 && i < len(addr)-1 {
		return addr[i+1:]
	}
	return addr
}
