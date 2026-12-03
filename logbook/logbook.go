// Package logbook 给日志行定级，并负责把行落到文件里。
//
// 级别是枚举而不是字符串：界面要按级别筛（「只看警告和错误」）、终端要照级别
// 决定要不要突出显示、文件里要带上级别——三处读的是同一个值，任何一处拼错都
// 不该悄悄变成一行 INFO。
package logbook

// Level 是日志级别，数值越大越严重：筛选用 >= 比较，不必另维护一张顺序表。
//
// Debug 取 -1 而不是从 0 起，是为了让 Info 成为零值：忘了标注级别的行按「提示」
// 处理，至少还看得见；若零值是 Debug，那种行会被「警告以上」以外的默认筛选悄悄
// 吃掉，排查时最难发现的就是这种沉默。
type Level int

const (
	// Debug 是逐条报文的跟踪，只在 SMBSHARE_TRACE 打开时出现。
	Debug Level = iota - 1
	// Info 是「发生了什么」：起停、接入、登录。
	Info
	// Warn 是「不对劲但还能跑」：认证失败、客户端只会 SMB1。
	Warn
	// Error 是「退出了」。
	Error
)

// Tag 是日志正文里那个级别词。开关（SMBSHARE_TRACE）与终端里 grep 都按它认，
// 所以它是稳定的对外写法，改它就等于改日志格式。
func (l Level) Tag() string {
	switch l {
	case Debug:
		return "DEBUG"
	case Warn:
		return "WARN"
	case Error:
		return "ERROR"
	default:
		return "INFO"
	}
}
