package logbook

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// defaultLimit 是单个日志文件的上限，超过就把旧的滚成 .old（只留一代）。
	// 2MB 大约是几万行：够事后翻，又不至于让一份日志占满 U 盘。
	defaultLimit = 2 << 20
	// queueLen 是交给写协程的队列长度。
	queueLen = 512
	// stampLayout 是会话头和轮转标记里的时间，带日期：文件跨天也能分清先后。
	stampLayout = "2006-01-02 15:04:05"
)

// Sink 把日志行追加进一个文件，单协程写、队列满了就丢。
//
// 为什么不是每个调用点直接写盘：写日志的是 SMB 的连接协程，磁盘一慢（网络
// 挂载、U 盘、fsync 排队）整条连接就跟着卡，客户端那边表现成挂载超时——
// 为了留痕把主功能拖垮不划算。所以这里只入队，真正的写在一个协程里做，
// 队列满了丢的是文件里那几行，接口照样答。
type Sink struct {
	path      string
	limit     int64
	ch        chan string
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.RWMutex // 关的时候挡住并发的 Put（往关掉的 channel 发会 panic）
	closed    bool
	writeMu   sync.Mutex
	f         *os.File
	size      int64
	err       error // 第一次写失败的原因；再试也没用，留着给人看
}

// Open 打开（必要时创建）日志文件，写入一行会话头后开始收行。
//
// 目录不存在就建：默认便携的位置在可执行文件旁，`data/` 在第一次启动时才
// 出现，日志比它先来一步是常事。
func Open(path string) (*Sink, error) { return openFile(path, defaultLimit) }

// openFile 是 Open 的可定量版本：limit 让测试能把轮转压到几百字节。
func openFile(path string, limit int64) (*Sink, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("建日志目录：%w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开日志文件：%w", err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("读日志文件大小：%w", err)
	}
	s := &Sink{
		path: path, limit: limit,
		ch:   make(chan string, queueLen),
		done: make(chan struct{}),
		f:    f, size: st.Size(),
	}
	if limit <= 0 {
		s.limit = defaultLimit
	}
	// 会话头直接写：还没开写协程，不会有第二个写者。
	s.write("===== " + time.Now().Format(stampLayout) + " 会话开始 =====")
	go s.run()
	return s, nil
}

// Put 收下一行；队列满时丢，不阻塞调用方。
func (s *Sink) Put(line string) {
	if s == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return
	}
	select {
	case s.ch <- line:
	default: // 队列满：丢文件里这一行，不让连接协程等
	}
}

// Close 冲掉队列里的行并关文件。可以重复调用。
func (s *Sink) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock() // 挡住正在进行的 Put：往关掉的 channel 发会 panic
		s.closed = true
		close(s.ch)
		s.mu.Unlock()
		<-s.done // 等写协程把队列冲完
	})
	return s.Err()
}

// Err 是第一次写失败的原因；正常为 nil。
func (s *Sink) Err() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.err
}

// run 是唯一的写者：从队列取一行写一行，Close 之后把文件关掉。
func (s *Sink) run() {
	defer close(s.done)
	for line := range s.ch {
		s.write(line)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.f != nil {
		_ = s.f.Close()
		s.f = nil
	}
}

// write 追加一行，必要时先轮转。出过错的 sink 不再试：磁盘满、文件被删这类
// 原因不会因为多试几次就好，反复报也只会淹掉真正重要的行。
func (s *Sink) write(line string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.f == nil || s.err != nil {
		return
	}
	if s.size+int64(len(line))+1 > s.limit {
		s.rotate()
	}
	n, err := s.f.WriteString(line + "\n")
	s.size += int64(n)
	if err != nil {
		s.err = fmt.Errorf("写日志 %s：%w", s.path, err)
	}
}

// rotate 把当前文件改名成 .old（覆盖上一代），再开一个新的接着写。
func (s *Sink) rotate() {
	_ = s.f.Close()
	s.f = nil
	old := s.path + ".old"
	_ = os.Remove(old)
	if err := os.Rename(s.path, old); err != nil {
		s.err = fmt.Errorf("轮转日志 %s：%w", s.path, err)
		return
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		s.err = fmt.Errorf("轮转后重开日志 %s：%w", s.path, err)
		return
	}
	s.f, s.size = f, 0
	// 新文件开头要有个交代，否则翻到 .old 时看不出这里断过。
	header := "===== " + time.Now().Format(stampLayout) + " 轮转，前一段见 " + filepath.Base(old) + " ====="
	if n, err := f.WriteString(header + "\n"); err != nil {
		s.err = fmt.Errorf("写轮转标记：%w", err)
	} else {
		s.size = int64(n)
	}
}
