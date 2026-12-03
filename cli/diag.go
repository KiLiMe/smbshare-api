package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/KiLiMe/smbshare-api/share"
	"github.com/KiLiMe/smbshare-api/smoketest"
)

// Boundary: 两个不动界面的子命令。诊断只看参数，探测真起一次服务再自检。
// 渲染在 text.go。

// diag 检查参数与环境，不启动任何东西。
//
// 退出码就是结论：全过是 0，有失败项是 1。脚本和 AI 因此不必解析文本，
// 但文本仍然要能独立读懂——失败项自带原因，不用去查码表。
func diag(args []string, out, errOut io.Writer) Result {
	fs, f := newFlags("diag")
	if code, ok := f.parse(fs, args, errOut); !ok {
		return Result{Code: code}
	}
	f.adopt(errOut)
	r := share.New().Diagnose(f.options())

	if *f.json {
		if err := writeJSON(out, r); err != nil {
			fmt.Fprintf(errOut, "输出 JSON 失败：%v\n", err)
			return Result{Code: 1}
		}
	} else {
		writeReport(out, r)
	}
	if !r.Passed() {
		return Result{Code: 1}
	}
	return Result{}
}

// probe 起一次共享，用真客户端从外面验一遍，然后停掉。
//
// 「Start 返回 nil」只证明端口在监听。认证对不对、列目录通不通、只读是不是
// 真挡住了写入，只有客户端能回答——这正是这个子命令存在的理由。
func probe(args []string, out, errOut io.Writer) Result {
	fs, f := newFlags("probe")
	if code, ok := f.parse(fs, args, errOut); !ok {
		return Result{Code: code}
	}
	f.adopt(errOut)
	o := f.options()
	if o.Pass == "" {
		// 探测必须用真口令；回退成默认值会让「探测通过」变成一个假结论。
		fmt.Fprintln(errOut, "探测需要口令：用 SMBSHARE_PASS 传，别写在命令行上（会留在 ps 和历史里）。")
		return Result{Code: 2}
	}

	s := share.New()
	if err := s.Start(o); err != nil {
		fmt.Fprintln(errOut, err)
		return Result{Code: 1}
	}
	defer s.Stop()
	// 探测跑通的参数值得记住：它就是「上次能用」的那一组。
	f.remember(errOut)

	// 用 Report.Dial 而不是原始 -addr：通配地址（0.0.0.0、:445）不能直接连。
	r := s.Diagnose(o)
	res := smoketest.Run(smoketest.Config{
		Addr:     r.Dial,
		Share:    o.Share,
		User:     o.User,
		Pass:     o.Pass,
		ReadOnly: o.ReadOnly,
	})

	if *f.json {
		body := struct {
			Report share.Report     `json:"report"`
			Probe  smoketest.Result `json:"probe"`
		}{r, res}
		if err := writeJSON(out, body); err != nil {
			fmt.Fprintf(errOut, "输出 JSON 失败：%v\n", err)
			return Result{Code: 1}
		}
	} else {
		writeProbe(out, r, res)
	}

	if !res.OK || !r.Passed() {
		return Result{Code: 1}
	}
	return Result{}
}

// writeJSON 以缩进 JSON 输出，给脚本和 AI 读。
func writeJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}
