// Package mcp 是一个小的 Model Context Protocol 服务端：JSON-RPC 2.0 走一条
// 流（默认 stdin/stdout），支持 tools 与 resources 两个能力。
//
// 只依赖标准库，所以可执行文件还是单文件；它自己不碰任何文件——碰文件的是
// 调用方传进来的那些工具。
//
// 与 wt-go 的 mcp 同源（那边 374 行，结构一致）。两边都刻意不依赖
// 各自项目，将来若要合并成共享模块，搬的只是这三个文件。
package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Boundary: 传输与分派——一行进、一条消息出，以及把方法路由到处理函数。
// 处理函数在 handlers.go，工具收什么参数在 args.go。

// ProtocolVersion 是本服务端说的协议版本。客户端在 initialize 里报它自己的，
// 我们回自己的（规范允许）。
const ProtocolVersion = "2025-06-18"

// maxLine 是单条消息的上限。超过它就不是在说这个协议；照读不误等于让一个
// 请求决定进程占多少内存。
const maxLine = 1 << 20

// JSON-RPC 错误码。
const (
	CodeParse     = -32700
	CodeInvalid   = -32600
	CodeNoMethod  = -32601
	CodeBadParams = -32602
	CodeInternal  = -32603
)

// RPCError 是一个失败请求的错误对象。
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return e.Message }

// Tool 是一个可调用的工具。Schema 是 inputSchema 对象：一份 type 为 "object"
// 的 JSON Schema。Run 返回客户端要显示的文本；出错时按 MCP 的要求作为工具错误
// 返回，而不是协议错误。
type Tool struct {
	Name        string
	Title       string
	Description string
	Schema      map[string]any
	Run         func(args map[string]any) (string, error)
}

// Resource 是一个可按 URI 读取的资源。
type Resource struct {
	URI         string
	Name        string
	Description string
	MimeType    string
	Read        func() (string, error)
}

// Server 从 In 读请求、往 Out 写响应。
type Server struct {
	Name         string
	Version      string
	Instructions string
	Tools        []Tool
	Resources    []Resource
	In           io.Reader
	Out          io.Writer
	// Logf 收协议层的提示（坏输入之类）。它绝不能写 Out：stdout 只走协议。
	Logf func(format string, a ...any)
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// ErrNoStream 是 In 或 Out 缺一个时的返回值。
var ErrNoStream = errors.New("mcp: In 和 Out 都要给")

// Serve 一直读消息，直到流结束。
//
// 按行读而不是在流上挂一个 json.Decoder：解码器失败时流已经停在半截消息里，
// 后面的每条请求都会读错；而一行本身就是边界，分帧这件事流已经做好了。
func (s *Server) Serve() error {
	if s.In == nil || s.Out == nil {
		return ErrNoStream
	}
	sc := bufio.NewScanner(bufio.NewReaderSize(s.In, 64<<10))
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	enc := json.NewEncoder(s.Out)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			// 一行坏掉不能结束整个会话：下一行仍然是一条消息，而且要让客户端
			// 知道它写错了哪一条。
			s.logf("坏消息：%v", err)
			if err := enc.Encode(&response{
				JSONRPC: "2.0",
				Error:   &RPCError{Code: CodeParse, Message: "parse error: " + err.Error()},
			}); err != nil {
				return err
			}
			continue
		}
		// 通知（没有 id）不回答，无论对错：协议里没有地方放这个回答。
		if len(req.ID) == 0 {
			if req.JSONRPC != "2.0" {
				s.logf("坏消息：jsonrpc = %q", req.JSONRPC)
			}
			continue
		}
		if err := enc.Encode(s.handle(&req)); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil && err != io.EOF {
		// 超过 maxLine 说明客户端那条消息根本没被读完：说清楚并结束，
		// 因为流里剩下的只是它的一半。
		s.logf("读：%v", err)
		return err
	}
	return nil
}

func (s *Server) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
	}
}

func (s *Server) handle(req *request) *response {
	res := &response{JSONRPC: "2.0", ID: req.ID}
	// 规范要求每条消息都写明版本；写法不同的请求没法有把握地回答。
	if req.JSONRPC != "2.0" {
		res.Error = &RPCError{Code: CodeInvalid, Message: fmt.Sprintf("invalid request: jsonrpc = %q, want \"2.0\"", req.JSONRPC)}
		return res
	}
	result, rerr := s.dispatch(req)
	if rerr != nil {
		res.Error = rerr
		return res
	}
	res.Result = result
	return res
}

func (s *Server) dispatch(req *request) (any, *RPCError) {
	switch req.Method {
	case "initialize":
		return s.initialize(req.Params), nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return s.listTools(), nil
	case "tools/call":
		return s.callTool(req.Params)
	case "resources/list":
		return s.listResources(), nil
	case "resources/read":
		return s.readResource(req.Params)
	case "shutdown":
		return map[string]any{}, nil
	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil
	}
	return nil, &RPCError{Code: CodeNoMethod, Message: "unknown method: " + req.Method}
}
