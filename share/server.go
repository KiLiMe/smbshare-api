// Package share 管理一个由 servesmb 提供的 SMB 共享。
package share

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"

	smbserver "github.com/3xport/servesmb/pkg/server"

	"github.com/KiLiMe/smbshare-api/logbook"
)

// ErrRunning 表示已经有一个共享在运行（或正在启动）。
var ErrRunning = errors.New("共享已经在运行")

// Options 是启动一次共享需要的全部输入，与界面控件一一对应。
type Options struct {
	Dir      string // 要导出的本地目录
	Share    string // 共享名，客户端访问 \\主机\<Share>
	User     string // NTLM 用户名；空着不行——Win10/11 默认禁用来宾共享
	Pass     string // NTLM 口令
	Addr     string // 监听地址，例如 ":445"
	ReadOnly bool   // 只读共享：客户端不能写/删/改名/改时间戳
}

// Line 是一条带序号的日志。序号单调递增且不因缓冲裁剪而回退，
// 消费方拿 Seq 做游标就能增量读取（cmd/smbd 就是这么打印的）。
//
// Level 是结构化出来的级别：Text 里也写着那个级别词，但界面要靠它筛
// 「只看警告和错误」，去正文里找空格猜级别是自找麻烦。
type Line struct {
	Seq   uint64
	Level logbook.Level
	Text  string
}

// Status 是界面拿来渲染状态的一段快照。
type Status struct {
	Running  bool
	Starting bool
	Err      error  // 上一次异常退出的原因；nil 表示没出错
	Lines    []Line // 最近的日志行，旧在前
	LastSeq  uint64 // 已产生过的日志总条数
}

// Server 管理共享的生命周期。所有方法都可以从任意 goroutine 调用。
type Server struct {
	lifecycle sync.Mutex
	mu        sync.Mutex
	run       *runState
	starting  bool
	logs      []Line
	seq       uint64
	err       error
	sink      *logbook.Sink // 日志文件；没调 LogTo 时为 nil
}

type runState struct {
	backend  *smbserver.SMBServer
	root     *os.Root
	listener net.Listener
	done     chan struct{}
	stopping atomic.Bool // 正在 Stop：此时连接被我们自己掐断，不必逐个报错

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

// New 创建一个还没启动的服务。
func New() *Server { return &Server{} }

// Start 同步绑定端口，监听成功后才返回 nil。
func (s *Server) Start(o Options) error {
	if err := normalize(&o); err != nil {
		return err
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()

	s.mu.Lock()
	if s.run != nil {
		s.mu.Unlock()
		return ErrRunning
	}
	s.starting, s.err = true, nil
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.starting = false
		s.mu.Unlock()
	}()

	backend, root, err := s.newBackend(o)
	if err != nil {
		return fmt.Errorf("初始化 SMB 服务失败：%w", err)
	}
	listener, err := net.Listen("tcp", o.Addr)
	if err != nil {
		root.Close()
		return listenErr(o.Addr, err)
	}
	rs := &runState{
		backend: backend, root: root, listener: listener,
		done: make(chan struct{}), conns: make(map[net.Conn]struct{}),
	}
	s.mu.Lock()
	s.run = rs
	s.mu.Unlock()

	mode := "可写"
	if o.ReadOnly {
		mode = "只读"
	}
	s.logf(logbook.Info, "监听 %s，共享 %q → %s（NTLMv2，用户 %s，%s）",
		listener.Addr(), o.Share, o.Dir, o.User, mode)
	go s.serve(rs)
	return nil
}

func (s *Server) serve(rs *runState) {
	defer close(rs.done)
	for {
		conn, err := rs.listener.Accept()
		if err != nil {
			_ = rs.listener.Close()
			rs.closeSessions()
			_ = rs.root.Close()
			if errors.Is(err, net.ErrClosed) {
				err = nil
				s.logf(logbook.Info, "已停止")
			} else {
				s.logf(logbook.Error, "退出：%v", err)
			}
			s.mu.Lock()
			s.run, s.err = nil, err
			s.mu.Unlock()
			return
		}
		if mode := traceModeFromEnv(); mode != traceOff {
			// 认证过了之后的流程库不回调，逐条报文看它卡在哪。包在登记之前，
			// 让 conns 里存的就是这层包装：收尾时关它和关底层等价，也不会算错键。
			conn = tracedConn(conn, mode, func(line string) { s.logf(logbook.Debug, "%s", line) })
		}
		rs.mu.Lock()
		rs.conns[conn] = struct{}{}
		rs.mu.Unlock()
		// 「有没有客户端连上来」是排查挂载失败的第一问：库只在认证成功时回调，
		// 谈崩了什么都不说，日志里就只剩一行「监听中」。
		s.logf(logbook.Info, "客户端 %s 接入", conn.RemoteAddr())
		rs.wg.Go(func() {
			err := rs.backend.ServeConn(conn)
			rs.mu.Lock()
			delete(rs.conns, conn)
			rs.mu.Unlock()
			if err != nil && !rs.stopping.Load() {
				s.logConnErr(conn.RemoteAddr(), err)
			}
		})
	}
}

func (rs *runState) closeSessions() {
	rs.mu.Lock()
	for conn := range rs.conns {
		_ = conn.Close()
	}
	rs.mu.Unlock()
	rs.wg.Wait()
}

// Stop 释放监听端口，断开现有会话并等待收尾。
func (s *Server) Stop() {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	rs := s.run
	s.mu.Unlock()
	if rs != nil {
		rs.stopping.Store(true)
		_ = rs.listener.Close()
		<-rs.done
	}
}

// Status 返回当前状态的快照，供界面定时刷新。
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := make([]Line, len(s.logs))
	copy(lines, s.logs)
	return Status{
		Running:  s.run != nil,
		Starting: s.starting,
		Err:      s.err,
		Lines:    lines,
		LastSeq:  s.seq,
	}
}

// Since 返回序号大于 seen 的日志行，以及在这些行之前被裁掉的条数。
//
// 日志缓冲是定长的，旧行会从头部丢掉（也会被 ClearLogs 清掉）；消费方拿上一次
// 的 LastSeq 当游标，用 dropped 补一行「省略 N 行」就够，不必自己算边界。
// 计数以缓冲首行的序号为准（它前面那一号就是「已经不在缓冲里的最后一条」），
// 这样裁剪与清空走的是同一条路。
func (st Status) Since(seen uint64) (lines []Line, dropped int) {
	if len(st.Lines) > 0 {
		if first := st.Lines[0].Seq - 1; first > seen {
			dropped = int(first - seen)
		}
	} else if st.LastSeq > seen {
		dropped = int(st.LastSeq - seen)
	}
	for _, l := range st.Lines {
		if l.Seq > seen {
			lines = append(lines, l)
		}
	}
	return lines, dropped
}
