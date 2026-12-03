package share

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"unicode/utf16"
)

// traceEnv 打开逐条报文记录。排查「客户端登录成功之后卡住」这类问题，库的认证回调
// 只覆盖到会话建立，谈崩在哪一条请求上必须看报文——所以这里是只读旁路，改字节的
// 事一概不做。
const traceEnv = "SMBSHARE_TRACE"

// traceMode 决定记多少报文。
//
// 全量记录没法用来排查：一次目录复制就是几十万条 READ/WRITE，日志环形缓冲只有
// 200 行，真正想看的那几条早被冲掉了。所以 =1 默认只记「有信息量」的报文。
type traceMode int

const (
	traceOff traceMode = iota
	traceNotable
	traceAll
)

// traceModeFromEnv 每次现读环境变量：测试与脚本会在同一个进程里开关它。
//
// =1/true/on/yes 只记有信息量的报文，=all/full 一条不落，其余（含未设置）不记。
func traceModeFromEnv() traceMode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(traceEnv))) {
	case "all", "full":
		return traceAll
	case "1", "true", "on", "yes":
		return traceNotable
	}
	return traceOff
}

// wanted 判断这条报文值不值得记一行。
//
// 精简模式下丢掉成功的 READ/WRITE——它们只是数据在搬，没有可判断的内容；
// 失败的仍要留，客户端读不动、写不进去就靠这一行。
func (m traceMode) wanted(dir sniffDir, msg []byte) bool {
	if m == traceAll {
		return true
	}
	if len(msg) < 64 || msg[0] != 0xFE || msg[1] != 'S' {
		return true // SMB1 与认不出的短包都留着：那正是要看的现场
	}
	switch binary.LittleEndian.Uint16(msg[12:14]) {
	case cmdRead, cmdWrite:
	default:
		return true
	}
	return dir == dirOut && binary.LittleEndian.Uint32(msg[8:12]) != 0
}

// tracedConn 给连接套一层观察。Read/Write 原样透传，只在报文凑齐时记一行。
func tracedConn(c net.Conn, mode traceMode, log func(string)) net.Conn {
	return &traceConn{
		Conn: c,
		log:  log,
		in:   &sniffer{dir: dirIn, mode: mode, log: log},
		out:  &sniffer{dir: dirOut, mode: mode, log: log},
	}
}

type traceConn struct {
	net.Conn
	log func(string)
	in  *sniffer // 客户端发来的
	out *sniffer // 我们发出去的
}

func (c *traceConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.in.feed(p[:n])
	}
	return n, err
}

func (c *traceConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.out.feed(p[:n])
	}
	return n, err
}

type sniffDir int

const (
	dirIn sniffDir = iota
	dirOut
)

// sniffer 按 NetBIOS 会话头（4 字节，后 3 字节是长度）切报文。收不全就攒着。
type sniffer struct {
	mu   sync.Mutex
	dir  sniffDir
	mode traceMode
	log  func(string)
	buf  []byte
}

func (s *sniffer) feed(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	for len(s.buf) >= 4 {
		n := int(s.buf[1])<<16 | int(s.buf[2])<<8 | int(s.buf[3])
		if len(s.buf) < 4+n {
			return
		}
		if msg := s.buf[4 : 4+n]; s.mode.wanted(s.dir, msg) {
			if line, ok := describe(s.dir, msg); ok {
				s.log(line)
			}
		}
		s.buf = s.buf[4+n:]
	}
}

// describe 把一条报文说成一行。看不懂的就返回 false，别猜。
func describe(dir sniffDir, msg []byte) (string, bool) {
	if len(msg) < 8 {
		return "", false
	}
	toward := "收到"
	if dir == dirOut {
		toward = "发出"
	}
	switch {
	case msg[0] == 0xFF && msg[1] == 'S' && msg[2] == 'M' && msg[3] == 'B':
		return fmt.Sprintf("%s SMB1 命令 0x%02x", toward, msg[4]), true
	case msg[0] != 0xFE || msg[1] != 'S' || msg[2] != 'M' || msg[3] != 'B':
		return "", false
	case len(msg) < 64:
		return "", false
	}
	status := binary.LittleEndian.Uint32(msg[8:12])
	cmd := binary.LittleEndian.Uint16(msg[12:14])
	mid := binary.LittleEndian.Uint64(msg[24:32])
	name := cmdName(cmd)

	// 应答：只有状态码有意义，请求里的 status 字段是 0。
	if dir == dirOut {
		// 读应答的 DataLength 是“这条到底运了多少字节”，吞吐对不上时得看。
		if cmd == cmdRead && status == 0 && len(msg) >= 72 {
			return fmt.Sprintf("%s 应答 %s mid=%d 长度 %d", toward, name, mid,
				binary.LittleEndian.Uint32(msg[68:72])), true
		}
		return fmt.Sprintf("%s 应答 %s mid=%d %s", toward, name, mid, statusText(status)), true
	}
	if cmd == cmdTreeConnect {
		if path, ok := treePath(msg); ok {
			return fmt.Sprintf("%s 请求 %s mid=%d 路径 %q", toward, name, mid, path), true
		}
	}
	// 读写的字节数要带上：吞吐不对时第一个要看的就是客户端一次要多少。
	// REQUEST 的 Data[4:8] 是 Length/DataLength，就在 SMB2 头 64 字节之后第 4 个。
	if (cmd == cmdRead || cmd == cmdWrite) && len(msg) >= 72 {
		return fmt.Sprintf("%s %s mid=%d 长度 %d", toward, name, mid,
			binary.LittleEndian.Uint32(msg[68:72])), true
	}
	return fmt.Sprintf("%s 请求 %s mid=%d", toward, name, mid), true
}

const (
	cmdTreeConnect uint16 = 0x0003
	cmdRead        uint16 = 0x0008
	cmdWrite       uint16 = 0x0009
)

// treePath 取 TREE_CONNECT 请求里的 UNC 路径（UTF-16LE，偏移相对 SMB2 头）。
func treePath(msg []byte) (string, bool) {
	if len(msg) < 64+8 {
		return "", false
	}
	body := msg[64:]
	off := int(binary.LittleEndian.Uint16(body[4:6]))
	length := int(binary.LittleEndian.Uint16(body[6:8]))
	if off < 64 || length <= 0 || off+length > len(msg) {
		return "", false
	}
	raw := msg[off : off+length]
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(raw[i:i+2]))
	}
	return string(utf16.Decode(units)), true
}

func cmdName(cmd uint16) string {
	names := map[uint16]string{
		0x0000: "NEGOTIATE",
		0x0001: "SESSION_SETUP",
		0x0002: "LOGOFF",
		0x0003: "TREE_CONNECT",
		0x0004: "TREE_DISCONNECT",
		0x0005: "CREATE",
		0x0006: "CLOSE",
		0x0007: "FLUSH",
		0x0008: "READ",
		0x0009: "WRITE",
		0x000A: "LOCK",
		0x000B: "IOCTL",
		0x000C: "CANCEL",
		0x000D: "ECHO",
		0x000E: "QUERY_DIRECTORY",
		0x000F: "CHANGE_NOTIFY",
		0x0010: "QUERY_INFO",
		0x0011: "SET_INFO",
		0x0012: "OPLOCK_BREAK",
	}
	if name, ok := names[cmd]; ok {
		return name
	}
	return fmt.Sprintf("命令 0x%04x", cmd)
}

// statusText 给常见的 NT 状态配一句人话，其余只报十六进制。
func statusText(status uint32) string {
	if status == 0 {
		return "STATUS_SUCCESS"
	}
	known := map[uint32]string{
		0x80000006: "STATUS_NO_MORE_FILES（目录列完了，不是错）",
		0xC0000016: "STATUS_MORE_PROCESSING_REQUIRED（认证还有一轮）",
		0xC0000022: "STATUS_ACCESS_DENIED（没权限）",
		0xC000006D: "STATUS_LOGON_FAILURE（口令或用户名不对）",
		0xC00000BB: "STATUS_NOT_SUPPORTED（不支持）",
		0xC00000CC: "STATUS_BAD_NETWORK_NAME（共享名不存在）",
		0xC0000034: "STATUS_OBJECT_NAME_NOT_FOUND（路径不存在）",
		0xC0000120: "STATUS_CANCELLED（客户端取消了）",
		0xC0000205: "STATUS_INSUFF_SERVER_RESOURCES",
	}
	if text, ok := known[status]; ok {
		return fmt.Sprintf("%#08x %s", status, text)
	}
	return fmt.Sprintf("%#08x", status)
}
