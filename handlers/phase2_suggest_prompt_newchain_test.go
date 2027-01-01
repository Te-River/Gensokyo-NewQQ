package handlers_test

// Phase 2 修复 M2/M4（new 链）：suggest_prompt 经 outbound 命令透传到 Adapter 文本路径；
// 文本+[CQ:card] 转 MsgType=8 后不得携带（与 legacy 同契约）。
// 外部测试包避免 handlers→adapter/qq→handlers 导入环（同 zzzzzz_arch_adapter_test.go）。

import (
	"reflect"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/adapter/qq"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/internal/application/outbound"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/identity"
	"github.com/tencent-connect/botgo/dto"
)

// TestNewChainPrivateTextCarriesSuggestPrompts 钉死 new 链文本路径（M2）：
// Params.SuggestPrompts 经 TryOutbound → OutboundCommand → QQSender → dto.MessageToCreate 原样下发。
func TestNewChainPrivateTextCarriesSuggestPrompts(t *testing.T) {
	adapterLoadConfig(t)
	mock := &adapterRecordingOpenAPI{}
	handlers.SetOutboundService(outbound.NewService(qq.NewQQSender(nil, mock, qq.LegacySenderFuncs{Group: handlers.SendFoundItemsGroup, Private: handlers.SendFoundItemsPrivate, Parts: handlers.PartsToFoundItems}), outbound.RetryPolicy{}))
	defer handlers.SetOutboundService(nil)

	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{UserID: "42", SuggestPrompts: callapi.StringList{"第一条", "第二条"}},
		Echo:   "e-suggest-new",
	}
	handled, _ := handlers.TryOutbound(&adapterTestClient{}, nil, mock, msg, "hi", map[string][]string{}, identity.TargetPrivate, false)
	if !handled {
		t.Fatal("new 私聊应 handled")
	}
	if len(mock.c2c) != 1 {
		t.Fatalf("应恰好一条 C2C: got %d", len(mock.c2c))
	}
	gm, ok := mock.c2c[0].(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("类型异常: %#v", mock.c2c[0])
	}
	want := []dto.SuggestPrompt{{Text: "第一条"}, {Text: "第二条"}}
	if !reflect.DeepEqual(gm.SuggestPrompts, want) {
		t.Errorf("SuggestPrompts = %+v, want %+v", gm.SuggestPrompts, want)
	}
}

// TestNewChainPrivateCardDropsSuggestPrompts 钉死 new 链卡片契约（M4 对称点）：
// 文本+[CQ:card] 转 MsgType=8 后 suggest_prompt 不得携带（markdown 场景不受卡片转换影响，
// applyGroupCard 对 MsgType=2 直接跳过，同一代码块携带）。
func TestNewChainPrivateCardDropsSuggestPrompts(t *testing.T) {
	adapterLoadConfig(t)
	mock := &adapterRecordingOpenAPI{}
	handlers.SetOutboundService(outbound.NewService(qq.NewQQSender(nil, mock, qq.LegacySenderFuncs{Group: handlers.SendFoundItemsGroup, Private: handlers.SendFoundItemsPrivate, Parts: handlers.PartsToFoundItems}), outbound.RetryPolicy{}))
	defer handlers.SetOutboundService(nil)

	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{UserID: "42", SuggestPrompts: callapi.StringList{"第一条"}},
		Echo:   "e-card-suggest",
	}
	found := map[string][]string{"card": {`{"pic":"https://example.com/pic.png","url":"https://example.com","title":"t","desc":"d"}`}}
	handled, _ := handlers.TryOutbound(&adapterTestClient{}, nil, mock, msg, "hi", found, identity.TargetPrivate, false)
	if !handled {
		t.Fatal("new 私聊卡片应 handled")
	}
	if len(mock.c2c) != 1 {
		t.Fatalf("文本+卡片应合并为一条: got %d", len(mock.c2c))
	}
	gm, ok := mock.c2c[0].(*dto.MessageToCreate)
	if !ok || gm.MsgType != 8 {
		t.Fatalf("应为 MsgType=8 卡片: %#v", mock.c2c[0])
	}
	if len(gm.SuggestPrompts) != 0 {
		t.Errorf("MsgType=8 不得携带 suggest_prompt: %+v", gm.SuggestPrompts)
	}
}
