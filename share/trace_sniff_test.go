package share

import (
	"encoding/binary"
	"strings"
	"testing"
)

// smb2Header 拼一条 SMB2 头。body 会被接在后面。
func smb2Header(status uint32, cmd uint16, mid uint64, body []byte) []byte {
	h := make([]byte, 64, 64+len(body))
	copy(h, []byte{0xFE, 'S', 'M', 'B'})
	binary.LittleEndian.PutUint16(h[4:6], 64)
	binary.LittleEndian.PutUint32(h[8:12], status)
	binary.LittleEndian.PutUint16(h[12:14], cmd)
	binary.LittleEndian.PutUint64(h[24:32], mid)
	return append(h, body...)
}

// utf16le 把字符串按 SMB2 的路径编码。
func utf16le(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		out = binary.LittleEndian.AppendUint16(out, uint16(r))
	}
	return out
}

// frame 加 NetBIOS 会话头（4 字节，后 3 字节是长度）。
func frame(msg []byte) []byte {
	return append([]byte{0, byte(len(msg) >> 16), byte(len(msg) >> 8), byte(len(msg))}, msg...)
}

func TestDescribeTreeConnectRequestShowsPath(t *testing.T) {
	path := utf16le(`\\192.168.5.1\pxe`)
	body := make([]byte, 8, 8+len(path))
	binary.LittleEndian.PutUint16(body[0:2], 9)  // StructureSize
	binary.LittleEndian.PutUint16(body[4:6], 72) // PathOffset：相对 SMB2 头起点（64 头 + 8 本结构）
	binary.LittleEndian.PutUint16(body[6:8], uint16(len(path)))
	msg := smb2Header(0, cmdTreeConnect, 2, append(body, path...))

	got, ok := describe(dirIn, msg)
	if !ok {
		t.Fatal("应当认得出 TREE_CONNECT 请求")
	}
	want := `收到 请求 TREE_CONNECT mid=2 路径 "\\\\192.168.5.1\\pxe"`
	if got != want {
		t.Errorf("日志行\n got %s\nwant %s", got, want)
	}
}

func TestDescribeResponseCarriesStatus(t *testing.T) {
	got, ok := describe(dirOut, smb2Header(0xC00000CC, cmdTreeConnect, 2, nil))
	if !ok {
		t.Fatal("应当认得出 SMB2 应答")
	}
	if !strings.Contains(got, "STATUS_BAD_NETWORK_NAME") {
		t.Errorf("应答日志里要有人话状态码，got %s", got)
	}
	if !strings.Contains(got, "0xc00000cc") && !strings.Contains(got, "0xC00000CC") {
		t.Errorf("应答日志里要有十六进制状态码，got %s", got)
	}
}

func TestDescribeSMB1(t *testing.T) {
	got, ok := describe(dirIn, []byte{0xFF, 'S', 'M', 'B', 0x72, 0, 0, 0, 0, 0})
	if !ok {
		t.Fatal("应当认得出 SMB1")
	}
	if !strings.Contains(got, "SMB1 命令 0x72") {
		t.Errorf("got %s", got)
	}
}

// 一条报文跨两次 Read 到达时，只能记一行（说明切包逻辑按长度攒齐了再解析）。
func TestSnifferWaitsForWholeFramedMessage(t *testing.T) {
	var lines []string
	s := &sniffer{dir: dirIn, log: func(l string) { lines = append(lines, l) }}
	msg := frame(smb2Header(0, 0x0001, 7, nil)) // SESSION_SETUP

	s.feed(msg[:5])
	if len(lines) != 0 {
		t.Fatalf("半条报文不该产生日志，got %v", lines)
	}
	s.feed(msg[5:])
	if len(lines) != 1 || !strings.Contains(lines[0], "SESSION_SETUP mid=7") {
		t.Fatalf("got %v", lines)
	}
}

// 一次 Read 带来两条报文时，两条都要记。
func TestSnifferSplitsPipelinedMessages(t *testing.T) {
	var lines []string
	s := &sniffer{dir: dirIn, log: func(l string) { lines = append(lines, l) }}
	p := append(frame(smb2Header(0, 0x0001, 1, nil)), frame(smb2Header(0, 0x0005, 2, nil))...)
	s.feed(p)
	if len(lines) != 2 || !strings.Contains(lines[1], "CREATE mid=2") {
		t.Fatalf("got %v", lines)
	}
}

// 不是 SMB 的字节不该被当成报文（比如 SSH 撞上 445 端口）。
func TestDescribeRejectsGarbage(t *testing.T) {
	if _, ok := describe(dirIn, []byte("SSH-2.0-OpenSSH\r\n")); ok {
		t.Fatal("不该把非 SMB 字节认成报文")
	}
}

// trace=1 时要丢掉成功的 READ/WRITE：一次目录复制几十万条，缓冲只有 200 行，
// 留着它们等于把真正想看的那几条挤掉。
func TestSnifferDropsSuccessfulReadWriteInNotableMode(t *testing.T) {
	var lines []string
	s := &sniffer{dir: dirOut, mode: traceNotable, log: func(l string) { lines = append(lines, l) }}
	s.feed(frame(smb2Header(0, cmdRead, 1, nil)))          // 成功的 READ 应答
	s.feed(frame(smb2Header(0, cmdWrite, 2, nil)))         // 成功的 WRITE 应答
	s.feed(frame(smb2Header(0xC0000022, cmdRead, 3, nil))) // 读不动要留
	if len(lines) != 1 || !strings.Contains(lines[0], "STATUS_ACCESS_DENIED") {
		t.Fatalf("只该留下失败的 READ，got %v", lines)
	}
}

// READ/WRITE 的请求方向没有状态码可看，精简模式下一律不留，否则只剩一半的刷屏。
func TestSnifferDropsReadWriteRequestsInNotableMode(t *testing.T) {
	var lines []string
	s := &sniffer{dir: dirIn, mode: traceNotable, log: func(l string) { lines = append(lines, l) }}
	s.feed(frame(smb2Header(0, cmdRead, 1, nil)))
	s.feed(frame(smb2Header(0, 0x0005, 2, nil))) // CREATE 留着
	if len(lines) != 1 || !strings.Contains(lines[0], "CREATE mid=2") {
		t.Fatalf("不该留 READ 请求，got %v", lines)
	}
}

// =all 是不打折的全量：调试协议本身时不能被过滤器骗了。
func TestSnifferKeepsEverythingInAllMode(t *testing.T) {
	var lines []string
	s := &sniffer{dir: dirOut, mode: traceAll, log: func(l string) { lines = append(lines, l) }}
	s.feed(frame(smb2Header(0, cmdRead, 1, nil)))
	s.feed(frame(smb2Header(0, cmdWrite, 2, nil)))
	if len(lines) != 2 {
		t.Fatalf("=all 应当一条不落，got %v", lines)
	}
}

// 环境变量的三种取值，以及未设置时一条都不记。
func TestTraceModeFromEnv(t *testing.T) {
	cases := map[string]traceMode{
		"":     traceOff,
		"0":    traceOff,
		"1":    traceNotable,
		"yes":  traceNotable,
		"all":  traceAll,
		"FULL": traceAll,
		"乱七八糟": traceOff,
	}
	for value, want := range cases {
		t.Setenv(traceEnv, value)
		if got := traceModeFromEnv(); got != want {
			t.Errorf("SMBSHARE_TRACE=%q：got %v，want %v", value, got, want)
		}
	}
}
