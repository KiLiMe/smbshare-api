package share_test

import (
	"encoding/hex"
	"runtime"
	"testing"

	"github.com/3xport/servesmb/pkg/crypto/cmac"
)

// 上游 `pkg/crypto/cmac` 的 Write 原来先把整条报文 append 进缓冲、再从里面切片
// 逐块处理，每个 1 MiB 的 SMB 应答就多一份拷贝；每 16 字节还走一遍字节循环异或。
// 1 MiB 只跑得出 599 MB/s，而 SMB 的签名是每条应答都要算的——单流吞吐就压在它
// 身上（见 docs/findings.md 第 27 条）。
//
// 这两条用例锁住 go.mod 里 servesmb 的 replace：
//   - 向量那条保证 fork 的实现在改快之后没算错（RFC 4493 四组，7 字节分片喂入
//     顺带盖住跨 Write 的缓冲逻辑）；
//   - 分配那条保证「不再整条拷贝」这件事没被改回去——摘掉 replace 拿回上游实现，
//     签一个 1 MiB 报文会分配 1 MiB 以上，立刻变红。
func TestCMACMatchesRFC4493(t *testing.T) {
	key, err := hex.DecodeString("2b7e151628aed2a6abf7158809cf4f3c")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, msg, want string }{
		{"空报文", "", "bb1d6929e95937287fa37d129b756746"},
		{"一个块", "6bc1bee22e409f96e93d7e117393172a", "070a16b46b4d4144f79bdd9dd04a287c"},
		{"四十字节", "6bc1bee22e409f96e93d7e117393172aae2d8a571e03ac9c9eb76fac45af8e51" +
			"30c81c46a35ce411", "dfa66747de9ae63030ca32611497c827"},
		{"六十四字节", "6bc1bee22e409f96e93d7e117393172aae2d8a571e03ac9c9eb76fac45af8e51" +
			"30c81c46a35ce411e5fbc1191a0a52eff69f2445df4f9b17ad2b417be66c3710",
			"51f0bebf7e3b9d92fc49741779363cfe"},
	} {
		msg, err := hex.DecodeString(c.msg)
		if err != nil {
			t.Fatal(err)
		}
		got, err := cmac.Sum(key, msg)
		if err != nil {
			t.Fatalf("%s：%v", c.name, err)
		}
		if hex.EncodeToString(got) != c.want {
			t.Fatalf("%s：得到 %x，想要 %s", c.name, got, c.want)
		}
	}
}

func TestCMACDoesNotCopyTheWholeMessage(t *testing.T) {
	key := make([]byte, 16)
	data := make([]byte, 1<<20)                    // SMB 客户端一次读的上限，也是应答的典型大小
	if _, err := cmac.Sum(key, data); err != nil { // 预热：密钥扩展、栈增长先走一遍
		t.Fatal(err)
	}

	const rounds = 4
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := 0; i < rounds; i++ {
		if _, err := cmac.Sum(key, data); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&after)

	if per := (after.TotalAlloc - before.TotalAlloc) / rounds; per > 64<<10 {
		t.Fatalf("签一个 1 MiB 报文分配了 %d 字节（上限 64 KiB）：整条 append 的写法又回来了", per)
	}
}
