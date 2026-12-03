package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/KiLiMe/smbshare-api/share"
	"github.com/KiLiMe/smbshare-api/smoketest"
)

// Boundary: 把 Report 和探测结果写成给人读的几行。JSON 那份在 diag.go，
// 两者读的是同一份数据，所以不会说出互相矛盾的话。

// writeReport 打印诊断：失败项逐条列出，全过就只报一个总数。
func writeReport(w io.Writer, r share.Report) {
	line := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	line("smbd 诊断")
	line("dir:      %s", or(r.Dir, "（未填）"))
	line("share:    %s", or(r.Share, "（未填）"))
	line("user:     %s", or(r.User, "（未填）"))
	line("addr:     %s", r.Addr)
	if r.Dial != r.Addr {
		line("          客户端连 %s", r.Dial)
	}
	line("readonly: %s", yesNo(r.ReadOnly))
	line("state:    %s", stateOf(r))

	if failed := r.Failed(); len(failed) > 0 {
		for _, c := range failed {
			writeCheck(w, c)
		}
		return
	}
	line("checks:   全部 %d 项通过", len(r.Checks))
}

// writeCheck 打一条失败项。说明可能是多行的（listenErr 的解法就是一整段），
// 首行跟名字对齐，其余缩进续在后面，免得把列表拆成看不出归属的散行。
func writeCheck(w io.Writer, c share.Check) {
	first, rest, _ := strings.Cut(c.Detail, "\n")
	fmt.Fprintf(w, "FAILED    %-8s %s\n", c.Name, first)
	if rest == "" {
		return
	}
	for _, l := range strings.Split(rest, "\n") {
		if l == "" {
			fmt.Fprintln(w)
			continue
		}
		fmt.Fprintf(w, "          %s\n", l)
	}
}

// writeProbe 打印探测：先报参数上过不去的项（那些会让探测本身没意义），
// 再逐项列出客户端实际验出来的结果。
func writeProbe(w io.Writer, r share.Report, res smoketest.Result) {
	fmt.Fprintf(w, "探测 %s 上的共享 %s\n", r.Dial, r.Share)
	for _, c := range r.Failed() {
		fmt.Fprintf(w, "  参数 失败  %-9s %s\n", c.Name, c.Detail)
	}
	for _, c := range res.Checks {
		fmt.Fprintf(w, "  %s %-9s %s\n", verdict(c.OK), c.Name, c.Detail)
	}
	fmt.Fprintf(w, "结论：%s\n", res.String())
}

// stateOf 是服务当前处在哪一步，人话版本。
func stateOf(r share.Report) string {
	switch {
	case r.Starting:
		return "正在启动，还没监听"
	case r.Running:
		return "正在服务"
	case r.Err != "":
		return "上次异常退出：" + r.Err
	default:
		return "没有在运行"
	}
}

// verdict 是探测项的通过标记。
func verdict(ok bool) string {
	if ok {
		return "通过"
	}
	return "失败"
}

func yesNo(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

// or 给空字段一个占位，免得终端上出现 "dir:      " 这种看不懂的行。
func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
