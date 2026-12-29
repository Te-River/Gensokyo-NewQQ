package message_test

import (
	"encoding/json"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/adapter/onebot"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
)

// fuzz_test.go — CQ 字符串 / 消息段数组解析的原生 fuzz 目标。
// 外部测试包（message_test）：需要调用 adapter/onebot.SerializeString 做完整链路，
// 而 adapter/onebot 反向依赖 message，包内测试会构成 import cycle。

// FuzzParseOneBotString：任意字符串 → ParseOneBotString → Canonicalize → ToLegacyFoundItems
// → SerializeString（经 Public 接口的完整消息链路），任何输入都不得 panic。
func FuzzParseOneBotString(f *testing.F) {
	seeds := []string{
		"",
		"hello world",
		"你好 [CQ:at,qq=123456] 看这个 [CQ:image,file=https://example.com/a.png] 结束",
		"[CQ:reply,id=998877][CQ:face,id=14]",
		"[CQ:markdown,data=base64://eyJjb250ZW50IjoiIyDmoIfpopgiLCJtc2dfdHlwZSI6Mn0=]",
		"a &amp; b &#91; c &#93; d",
		"[CQ:at,qq=1&amp;2][CQ:image,file=a&#44;b.png]",
		"[CQ:text,text=a&amp;b&#91;1&#93;]",
		"[CQ:at,qq=123",
		"[CQ:]",
		"[CQ:foo,bar=1][CQ:shake]",
		"[CQ:record,file=x][CQ:video,file=y][CQ:file,file=z,name=n][CQ:keyboard,data=k][CQ:music,id=1]",
		"prefix [CQ:at,qq=] suffix ",
		"[CQ:image,file=data:image/png;base64,iVBORw0KGgo=]",
		"[CQ:at,qq=a]b]c",
		"]]][[[",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		pm, err := message.ParseOneBotString(s)
		if err != nil {
			return
		}
		_ = message.Canonicalize(pm)
		_, _ = pm.ToLegacyFoundItems()
		_ = onebot.SerializeString(pm)
	})
}

// FuzzParseOneBotSegments：任意 bytes 先 json.Unmarshal 成 []Segment，成功解析的段数组
// 走 ParseOneBotSegments 后的兼容桥/序列化链路，不得 panic。
func FuzzParseOneBotSegments(f *testing.F) {
	seeds := [][]byte{
		[]byte(`[]`),
		[]byte(`null`),
		[]byte(`[{"type":"text","data":{"text":"hi"}}]`),
		[]byte(`[{"type":"at","data":{"qq":"123"}},{"type":"image","data":{"file":"https://example.com/a.png"}}]`),
		[]byte(`[{"type":"reply","data":{"id":"1"}},{"type":"markdown","data":{"data":"x"}}]`),
		[]byte(`[{"type":"file","data":{"file":"a","name":"b"}}]`),
		[]byte(`[{"type":"record","data":{"file":"a.amr"}},{"type":"video","data":{"file":"a.mp4"}}]`),
		[]byte(`[{"type":"keyboard","data":{"data":"k"}},{"type":"qqmusic","data":{"id":"9"}}]`),
		[]byte(`[{"type":"unknown_type","data":{"k":"v"}}]`),
		[]byte(`[{"type":"","data":{}}]`),
		[]byte(`[{"type":"at"}]`),
		[]byte(`[{"type":"text","data":null}]`),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var segs []message.Segment
		if err := json.Unmarshal(data, &segs); err != nil {
			return
		}
		pm, err := message.ParseOneBotSegments(segs)
		if err != nil {
			return
		}
		_ = message.Canonicalize(pm)
		_, _ = pm.ToLegacyFoundItems()
	})
}
