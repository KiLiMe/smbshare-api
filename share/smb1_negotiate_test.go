package share_test

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/KiLiMe/smbshare-api/share"
)

// smb1NegotiateFrame 造那个首帧。头部字节照 192.168.5.3 那台 PE 的实测首包
// （flags2=0x5318、TID=0xFFFF、PID=0xFFFE）。
//
// 方言清单**不是** WORD 数组，而是一串「<BufferFormat 0x02><名字><NUL>」：
// 那台 PE 发的是 PC NETWORK PROGRAM 1.0 / LANMAN1.0 / … / SMB 2.002 / SMB 2.???。
// 早先按 WORD 读，结果把 "PC" 读成了方言号 0x4350，通配符根本没被认出来。
func smb1NegotiateFrame(cmd byte, dialects []string) []byte {
	msg := make([]byte, 32)
	copy(msg[0:4], "\xffSMB")
	msg[4] = cmd // 0x72 = NEGOTIATE
	msg[10], msg[11] = 0x18, 0x53
	msg[24], msg[25] = 0xFF, 0xFF
	msg[26], msg[27] = 0xFF, 0xFE

	list := []byte{}
	for _, d := range dialects {
		list = append(list, 0x02)
		list = append(list, d...)
		list = append(list, 0)
	}
	body := []byte{0} // WordCount = 0
	body = binary.LittleEndian.AppendUint16(body, uint16(len(list)))
	body = append(body, list...)
	return frameBytes(append(msg, body...))
}

// peDialects 是 WinPE 首帧声明的多协议方言清单。
var peDialects = []string{
	"PC NETWORK PROGRAM 1.0", "LANMAN1.0", "Windows for Workgroups 3.1a",
	"LM1.2X002", "LANMAN2.1", "NT LM 0.12", "SMB 2.002", "SMB 2.???",
}

// smb2NegotiateFrame 是对照组：同一条方言阶梯的正常 SMB2 协商请求。
func smb2NegotiateFrame(dialects ...uint16) []byte {
	req := make([]byte, 64+36+2*len(dialects))
	copy(req[0:4], "\xfeSMB")
	binary.LittleEndian.PutUint16(req[4:], 64) // StructureSize
	binary.LittleEndian.PutUint16(req[6:], 1)  // CreditCharge
	binary.LittleEndian.PutUint16(req[14:], 1) // CreditRequest
	body := req[64:]
	binary.LittleEndian.PutUint16(body[0:], 36)                    // StructureSize
	binary.LittleEndian.PutUint16(body[2:], uint16(len(dialects))) // DialectCount
	binary.LittleEndian.PutUint16(body[4:], 1)                     // SecurityMode
	for i, d := range dialects {
		binary.LittleEndian.PutUint16(body[36+2*i:], d)
	}
	return frameBytes(req)
}

func frameBytes(payload []byte) []byte {
	out := make([]byte, 4, 4+len(payload))
	out[1] = byte(len(payload) >> 16)
	out[2] = byte(len(payload) >> 8)
	out[3] = byte(len(payload))
	return append(out, payload...)
}

// exchange 连上去、发一帧、读回一帧的 payload。
func exchange(t *testing.T, conn net.Conn, payload []byte) []byte {
	t.Helper()
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("写：%v", err)
	}

	hdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		t.Fatalf("读长度头：%v", err)
	}
	resp := make([]byte, int(hdr[1])<<16|int(hdr[2])<<8|int(hdr[3]))
	if _, err := io.ReadFull(conn, resp); err != nil {
		t.Fatalf("读响应体：%v", err)
	}
	return resp
}

func TestSMB1NegotiateUpgradesToSMB2(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pub", User: "u", Pass: "p"})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	// 多协议协商返回通配方言，客户端随后在同一条连接上发正式协商。
	first := exchange(t, conn, smb1NegotiateFrame(0x72, peDialects))
	checkNegotiate(t, first, 0x02ff)
	second := exchange(t, conn, smb2NegotiateFrame(0x0202, 0x0210))
	checkNegotiate(t, second, 0x0210)
}

func checkNegotiate(t *testing.T, response []byte, dialect uint16) {
	t.Helper()
	if len(response) < 70 || string(response[:4]) != "\xfeSMB" {
		t.Fatalf("无效的 SMB2 协商响应（%d 字节）", len(response))
	}
	if status := binary.LittleEndian.Uint32(response[8:]); status != 0 {
		t.Fatalf("Status = %#08x，想要 0", status)
	}
	if cmd := binary.LittleEndian.Uint16(response[12:]); cmd != 0 {
		t.Fatalf("Command = %d，想要 0（NEGOTIATE）", cmd)
	}
	if got := binary.LittleEndian.Uint16(response[68:]); got != dialect {
		t.Fatalf("方言 = %#04x，想要 %#04x", got, dialect)
	}
}

// 只换协商帧：真正只说 SMB1 的客户端（首帧是 SMB1 SESSION_SETUP）不该被假装成 SMB2。
// 库对这种帧的既有行为是不回应、把连接晾着，这里就照这个行为锁住。
func TestSMB1NonNegotiateGetsNoResponse(t *testing.T) {
	addr := start(t, share.Options{Dir: prepare(t), Share: "pub", User: "u", Pass: "p"})

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("连接：%v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(600 * time.Millisecond))

	if _, err := conn.Write(smb1NegotiateFrame(0x73, peDialects)); err != nil { // SESSION_SETUP
		t.Fatalf("写：%v", err)
	}
	n, err := conn.Read(make([]byte, 64))
	if n != 0 {
		t.Errorf("不该有响应，却读到 %d 字节", n)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		return // 预期：库不认这一帧，什么也不回
	}
	t.Logf("读回错误 %v（也算拒绝）", err)
}
