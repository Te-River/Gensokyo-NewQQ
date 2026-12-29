package onebot

import (
	"testing"

	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
)

// fuzz_test.go — OneBot 字符串序列化的往返幂等性 fuzz：
// 对解析成功的消息 SerializeString 后再 ParseOneBotString，再次 SerializeString 必须稳定（一次 == 两次）。
//
// 多参数 CQ 段（如 [CQ:foo,a=1,b=2]）由 adapter/onebot/serializer.go 按键字典序输出，
// 同一输入两次序列化结果确定一致。
func FuzzSerializeStringRoundTrip(f *testing.F) {
	seeds := []string{
		"",
		"hello world",
		"你好 [CQ:at,qq=123456] 看这个 [CQ:image,file=https://example.com/a.png] 结束",
		"[CQ:at,qq=123456]",
		"[CQ:image,file=https://example.com/a.png]",
		"[CQ:image,file=a&#44;b.png]",
		"[CQ:reply,id=998877]",
		"[CQ:face,id=14]",
		"[CQ:markdown,data=base64://eyJjb250ZW50IjoiIyDmoIfpopgiLCJtc2dfdHlwZSI6Mn0=]",
		"[CQ:keyboard,data=abc]",
		"[CQ:record,file=https://example.com/a.amr]",
		"[CQ:video,file=https://example.com/a.mp4]",
		"[CQ:file,file=/tmp/a.txt]",
		"[CQ:music,id=123]",
		"[CQ:at,qq=1&amp;2]",
		"[CQ:text,text=a&amp;b&#91;1&#93;]",
		"[CQ:at,qq=123",
		"[CQ:]",
		"[CQ:shake]",
		"a &amp; b &#91; c &#93; d",
		"[CQ:at,qq=111][CQ:at,qq=222] 尾巴",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		pm, err := message.ParseOneBotString(s)
		if err != nil {
			return
		}
		once := SerializeString(pm)
		pm2, err := message.ParseOneBotString(once)
		if err != nil {
			t.Fatalf("规范化输出无法再解析: input=%q once=%q err=%v", s, once, err)
		}
		if twice := SerializeString(pm2); twice != once {
			t.Fatalf("SerializeString 往返不稳定: input=%q\n once=%q\ntwice=%q", s, once, twice)
		}
	})
}
