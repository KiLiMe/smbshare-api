package share

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/3xport/servesmb/pkg/hooks"

	"github.com/KiLiMe/smbshare-api/logbook"
	"github.com/KiLiMe/smbshare-api/paths"
)

const (
	maxLogs       = 200
	logTimeLayout = "15:04:05"
	// logFileLayout 是落到文件里的时间：文件会跨天，只有时分秒分不清先后。
	logFileLayout = "2006-01-02 15:04:05"
)

type eventLog struct {
	hooks.NoOpEventHooks
	server *Server
}

func (l *eventLog) OnLoginSuccess(conn hooks.ConnInfo, user, _, _ string) {
	if user != "" {
		l.server.logf(logbook.Info, "客户端 %s 登录，用户 %q，SMB 方言 %#04x", conn.ClientIP, user, conn.Dialect)
	}
}

func (l *eventLog) OnLoginFailure(conn hooks.ConnInfo, _, _, _ string, _ error) {
	l.server.logf(logbook.Warn, "客户端 %s 认证失败", conn.ClientIP)
}

// logConnErr 把一条连接的收尾原因写进日志。
//
// 库只在认证成功/失败时回调，协商阶段谈崩时它什么都不说、只把连接关掉；
// WinPE 那边看到的于是是「找不到网络路径」（错误 53）这种与真实原因无关的提示。
func (s *Server) logConnErr(addr net.Addr, err error) {
	var refusal refusalNamer
	if errors.As(err, &refusal) {
		dialects := "未声明方言"
		if names := refusal.DialectNames(); len(names) > 0 {
			dialects = strings.Join(names, "、")
		}
		s.logf(logbook.Warn, "客户端 %s 只会 SMB1（%s），本服务只开 SMB2/3：在客户端启用 SMB2/3 再试", addr, dialects)
		return
	}
	// 连上又一个字没发就走（端口探一下、或被自身参数检查劝退的客户端）：不算失败，别报 WARN。
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		s.logf(logbook.Info, "客户端 %s 连上就断开，没发数据", addr)
		return
	}
	s.logf(logbook.Warn, "客户端 %s 断开：%v", addr, err)
}

// refusalNamer 是「这条 SMB1 拒绝里带了哪些方言」的窄接口，由 go.mod replace 指向的
// fork（*server.SMB1DisabledError）实现。
//
// 这里只认接口、不引用 fork 的具体类型和哨兵错误：摘掉 replace 时本文件照样编译，
// smb1_refuse_test.go 会以「客户端没等到拒绝应答」的形式变红，而不是报一句 undefined。
type refusalNamer interface {
	DialectNames() []string
}

// logf 记一行日志：进内存缓冲（界面读），也进文件（事后翻）。
//
// 级别是枚举：界面按它筛、文件里按它写。正文里那个级别词由 Level 自己给出，
// 所以 `grep WARN` 这类既有的用法不受影响。
func (s *Server) logf(level logbook.Level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	now := time.Now()

	s.mu.Lock()
	s.seq++
	text := now.Format(logTimeLayout) + " " + level.Tag() + " " + msg
	s.logs = append(s.logs, Line{Seq: s.seq, Level: level, Text: text})
	if n := len(s.logs) - maxLogs; n > 0 {
		s.logs = s.logs[:copy(s.logs, s.logs[n:])]
	}
	sink := s.sink
	s.mu.Unlock()

	if sink != nil {
		// 在锁外入队：写盘由 logbook.Sink 自己的协程做，这里只投一个字符串。
		sink.Put(now.Format(logFileLayout) + " " + level.Tag() + " " + msg)
	}
}

// LogTo 让日志同时写进 path（可执行文件旁的 smbshare.log）。
//
// 打开失败不算启动失败：共享是主功能，日志是留痕——磁盘写不了不该让 PE 挂不上。
// 返回错误只用于让调用方转告一句「这次没留日志」。
func (s *Server) LogTo(path string) error {
	sink, err := logbook.Open(path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.sink
	s.sink = sink
	s.mu.Unlock()
	// 旧的先换下来再关：换之前写进去的行由它自己冲完，不会丢。
	if old != nil {
		_ = old.Close()
	}
	return nil
}

// LogToDefault 让日志写进默认位置（便携布局下就是配置旁的那份 smbshare.log）。
//
// 位置定不下来、文件打不开，都不算启动失败：共享是主功能，日志是留痕——磁盘
// 写不了不该让 PE 挂不上。返回的错误已经是可直接打印的一句，说明「这次没留日志」。
func (s *Server) LogToDefault() error {
	p, err := paths.LogPath()
	if err != nil {
		return fmt.Errorf("日志文件位置无法确定，这次不留日志：%w", err)
	}
	if err := s.LogTo(p); err != nil {
		return fmt.Errorf("日志文件 %s 打不开，这次不留日志：%w", p, err)
	}
	return nil
}

// ClearLogs 清空内存里的日志缓冲（界面上的「清空」按钮），文件里那份不动。
//
// 序号不回退：消费方拿 Seq 当游标，回退会让它们重读或漏读。清完补一行说明，
// 免得人以为服务刚刚才启动、或者以为日志丢了。
func (s *Server) ClearLogs() {
	s.mu.Lock()
	n := len(s.logs)
	if n == 0 {
		s.mu.Unlock()
		return
	}
	first, last := s.logs[0].Seq, s.logs[n-1].Seq
	s.logs = s.logs[:0]
	s.mu.Unlock()
	s.logf(logbook.Info, "已清空面板上第 %d–%d 行；文件里的记录保留", first, last)
}

// CloseLog 关掉日志文件；服务本身不受影响。
func (s *Server) CloseLog() error {
	s.mu.Lock()
	sink := s.sink
	s.sink = nil
	s.mu.Unlock()
	return sink.Close()
}
