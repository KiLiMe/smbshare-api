// Package smoketest 用一个真客户端连上共享，把「能不能用」从头到尾验一遍。
//
// 它不依赖 share：只认 Addr/Share/User/Pass 四个值和 go-smb2，
// 所以既能验本程序的共享，也能在母项目里验任何 SMB 服务。
//
// 验的是客户端看到的结果，不是服务端的状态——「Start 返回 nil」只说明端口在
// 监听，说明不了认证、列目录、只读拒绝是否真的生效。
package smoketest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/hirochachacha/go-smb2"
)

// defaultTimeout 是一次探测整体能花的时间。超时按失败算：
// 挂住的探测比失败的探测更难排查。
const defaultTimeout = 10 * time.Second

// probeFile 是写测试用的文件名；只在可写共享上真的创建，用完删掉。
const probeFile = "smoketest-probe.txt"

// Config 是要验的共享。Addr 必须是能直接 dial 的地址（通配地址请先换成回环，
// share 的 Report.Dial 就是这个值）。
type Config struct {
	Addr     string
	Share    string
	User     string
	Pass     string
	ReadOnly bool // 只读共享要验「写入被拒」，可写共享要验「写入成功」
	Timeout  time.Duration
}

// Check 是一项探测结果。
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Result 是一次探测的全部结果。OK 是所有跑过的项都通过。
type Result struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
}

// Failed 是不通过的项。
func (r Result) Failed() []Check {
	out := make([]Check, 0, len(r.Checks))
	for _, c := range r.Checks {
		if !c.OK {
			out = append(out, c)
		}
	}
	return out
}

// Run 依次探测：连接、认证、挂载、列目录、读文件、写权限、错误口令被拒。
//
// 遇到让后续步骤失去意义就停下（连不上就别谈认证），并把已跑过的项留在
// Checks 里——调用方因此能说「前 3 项通过，第 4 项失败」，而不是只知道失败。
func Run(cfg Config) Result {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	r := Result{}
	pass := func(name, detail string) { r.Checks = append(r.Checks, Check{Name: name, OK: true, Detail: detail}) }
	fail := func(name string, err error) Result {
		r.Checks = append(r.Checks, Check{Name: name, Detail: err.Error()})
		return r
	}

	// 连接。
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", cfg.Addr)
	if err != nil {
		return fail("connect", err)
	}
	defer conn.Close()
	pass("connect", cfg.Addr)

	// 认证 + 挂载。分开报：认证失败（口令错）和挂载失败（共享名错）是两回事。
	d := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: cfg.User, Password: cfg.Pass}}
	sess, err := d.DialContext(ctx, conn)
	if err != nil {
		return fail("auth", err)
	}
	defer sess.Logoff()
	pass("auth", "用户 "+cfg.User)

	fs, err := sess.Mount(`\\127.0.0.1\` + cfg.Share)
	if err != nil {
		return fail("mount", err)
	}
	defer fs.Umount()
	pass("mount", cfg.Share)

	// 列目录。
	entries, err := fs.ReadDir("")
	if err != nil {
		return fail("readdir", err)
	}
	pass("readdir", fmt.Sprintf("%d 项", len(entries)))

	// 读文件：挑第一个普通文件，读得到才算数。
	name := firstFile(entries)
	if name == "" {
		pass("read", "目录里没有普通文件，跳过")
	} else {
		body, err := fs.ReadFile(name)
		if err != nil {
			return fail("read", err)
		}
		pass("read", fmt.Sprintf("%s，%d 字节", name, len(body)))
	}

	// 写权限：只读的要挡住，可写的要真能写。
	if cfg.ReadOnly {
		if err := probeWrite(fs); err == nil {
			r.Checks = append(r.Checks, Check{
				Name:   "readonly",
				Detail: "只读共享允许了写入",
			})
			return r
		}
		pass("readonly", "写入被拒")
	} else {
		if err := probeWrite(fs); err != nil {
			return fail("writable", err)
		}
		pass("writable", "写入成功")
	}

	// 错误口令必须被拒：认证一旦形同虚设，前面「通过」的项全都不作数。
	if err := probeWrongPass(ctx, cfg); err != nil {
		return fail("wrongpass", err)
	}
	pass("wrongpass", "错误口令被拒")

	r.OK = len(r.Failed()) == 0
	return r
}

// probeWrite 写一个探测文件再删掉，返回写操作的结果。
// 名字带前缀避免撞上共享目录里已有的文件；删除失败不影响判定。
func probeWrite(fs *smb2.Share) error {
	if err := fs.WriteFile(probeFile, []byte("smoketest\n"), 0o644); err != nil {
		return err
	}
	_ = fs.Remove(probeFile)
	return nil
}

// probeWrongPass 用一个确定错误的口令再连一次，要求被拒。
// 口令为空时也要有东西可错，所以固定加一个后缀而不是留空。
func probeWrongPass(ctx context.Context, cfg Config) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", cfg.Addr)
	if err != nil {
		return err
	}
	defer conn.Close()

	d := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: cfg.User, Password: cfg.Pass + "-definitely-wrong"}}
	sess, err := d.DialContext(ctx, conn)
	if err != nil {
		// 只关心「有没有放进来」：上一步的 connect 已经过了，这里失败就是认证
		// 被拒（NTSTATUS 的具体值 go-smb2 没有稳定的 errors.Is 目标，
		// 硬分辨反而会把拒绝误判成故障）。
		return nil
	}
	defer sess.Logoff()
	return errors.New("错误口令却认证成功：认证没生效，任何客户端都能连")
}

// firstFile 返回目录里第一个普通文件的名字，没有就返回空。
func firstFile(entries []os.FileInfo) string {
	for _, e := range entries {
		if e.Mode().IsRegular() {
			return e.Name()
		}
	}
	return ""
}

// String 把结果渲染成一行结论，供日志用。
func (r Result) String() string {
	if r.OK {
		return fmt.Sprintf("全部 %d 项通过", len(r.Checks))
	}
	var names []string
	for _, c := range r.Failed() {
		names = append(names, c.Name)
	}
	return fmt.Sprintf("%d 项里失败：%s", len(r.Checks), strings.Join(names, "、"))
}
