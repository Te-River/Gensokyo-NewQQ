package handlers

// 真机症状修复批（F1~F4）回归：
// F1 新链发送侧纯文本 @ 渲染（群 <@OpenID>/@全体 tag；私聊剥离 @all）；
// F2 坏卡片不得残留 foundItems 进媒体循环发空 POST（40011021）；
// F3 嵌套 markdown 沿 data 链下钻解包（三层 data 包裹）；
// F4 卡片 data={json} 嵌套形态合并为顶层四字段（扁平语法不变）。

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/dto"
)

// ---------- F1 纯文本 @ 渲染 ----------

// TestSendFoundItemsGroupPlainTextAtRendered 新链群纯文本路：
// [CQ:at,qq=虚拟号] → <@OpenID>，[CQ:at,qq=all] → @全体 tag，CQ 原文不残留。
func TestSendFoundItemsGroupPlainTextAtRendered(t *testing.T) {
	virtualID, openID := mdAtVirtualID(t, 'd')
	mock := &mockMDSendOpenAPI{}
	text := "你好 [CQ:at,qq=" + virtualID + "] [CQ:at,qq=all] 大家"

	if _, err := SendFoundItemsGroup(context.Background(), "group-openid", text, map[string][]string{}, mock); err != nil {
		t.Fatalf("SendFoundItemsGroup: %v", err)
	}
	if mock.groupCalls != 1 {
		t.Fatalf("应调用一次 PostGroupMessage, got %d", mock.groupCalls)
	}
	mtc, ok := mock.lastGroup.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("应发送 MessageToCreate, got %T", mock.lastGroup)
	}
	if mtc.MsgType != 0 {
		t.Errorf("MsgType = %d, want 0（纯文本路径）", mtc.MsgType)
	}
	if !strings.Contains(mtc.Content, "<@"+openID+">") {
		t.Errorf("数字 @ 未渲染为 <@OpenID>: %q", mtc.Content)
	}
	if !strings.Contains(mtc.Content, atEveryoneTag) {
		t.Errorf("@全体 未渲染为 tag: %q", mtc.Content)
	}
	if strings.Contains(mtc.Content, "[CQ:at") {
		t.Errorf("残留 CQ at 原文: %q", mtc.Content)
	}
}

// TestSendFoundItemsPrivateStripsAtAllRendersAt 新链私聊纯文本路：
// @all 剥离不产出 tag（官方仅群聊有效），数字 @ 仍渲染 <@OpenID>。
func TestSendFoundItemsPrivateStripsAtAllRendersAt(t *testing.T) {
	virtualID, openID := mdAtVirtualID(t, 'e')
	mock := &mockMDSendOpenAPI{}
	text := "[CQ:at,qq=all]hi [CQ:at,qq=" + virtualID + "]"

	if _, err := SendFoundItemsPrivate(context.Background(), "user-openid", text, map[string][]string{}, false, mock, nil); err != nil {
		t.Fatalf("SendFoundItemsPrivate: %v", err)
	}
	if mock.c2cCalls != 1 {
		t.Fatalf("应调用一次 PostC2CMessage, got %d", mock.c2cCalls)
	}
	mtc, ok := mock.lastC2C.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("应发送 MessageToCreate, got %T", mock.lastC2C)
	}
	if strings.Contains(mtc.Content, atEveryoneTag) {
		t.Errorf("C2C 不应产出 @全体 tag: %q", mtc.Content)
	}
	if strings.Contains(mtc.Content, "[CQ:at") {
		t.Errorf("C2C 应剥离 CQ at 原文: %q", mtc.Content)
	}
	if !strings.Contains(mtc.Content, "<@"+openID+">") {
		t.Errorf("数字 @ 未渲染为 <@OpenID>: %q", mtc.Content)
	}
	if !strings.Contains(mtc.Content, "hi") {
		t.Errorf("正文其余部分应保留: %q", mtc.Content)
	}
}

// ---------- F2 坏卡片鲁棒 ----------

// TestSendFoundItemsGroupBadCardNoEmptyPost 新链群纯卡片路：坏卡片（缺 pic/url / JSON 损坏）
// 不得发出任何 POST（空正文→40011021），且 card 键必须被删除、不得残留进媒体循环。
func TestSendFoundItemsGroupBadCardNoEmptyPost(t *testing.T) {
	cases := []struct{ name, card string }{
		{"缺 pic/url", `{"title":"t","desc":"d"}`},
		{"JSON 损坏", `{not-json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockMDSendOpenAPI{}
			found := map[string][]string{"card": {tc.card}}
			if _, err := SendFoundItemsGroup(context.Background(), "group-openid", "", found, mock); err != nil {
				t.Fatalf("SendFoundItemsGroup: %v", err)
			}
			if mock.groupCalls != 0 {
				t.Errorf("坏卡片不得发出任何 POST, got %d", mock.groupCalls)
			}
			if _, ok := found["card"]; ok {
				t.Errorf("card 键应被删除，不得残留进媒体循环")
			}
		})
	}
}

// TestSendFoundItemsPrivateBadCardNoEmptyPost 新链私聊纯卡片路：同群聊标准。
func TestSendFoundItemsPrivateBadCardNoEmptyPost(t *testing.T) {
	cases := []struct{ name, card string }{
		{"缺 pic/url", `{"title":"t","desc":"d"}`},
		{"JSON 损坏", `{not-json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockMDSendOpenAPI{}
			found := map[string][]string{"card": {tc.card}}
			if _, err := SendFoundItemsPrivate(context.Background(), "user-openid", "", found, false, mock, nil); err != nil {
				t.Fatalf("SendFoundItemsPrivate: %v", err)
			}
			if mock.c2cCalls != 0 {
				t.Errorf("坏卡片不得发出任何 POST, got %d", mock.c2cCalls)
			}
			if _, ok := found["card"]; ok {
				t.Errorf("card 键应被删除，不得残留进媒体循环")
			}
		})
	}
}

// ---------- F4 卡片 data={json} 嵌套形态 ----------

// nestedCardJSON 模拟 new 解析链 cqparse.resolveCard 对 [CQ:card,data={...}] 的产物。
const nestedCardJSON = `{"data":"{\"title\":\"嵌套卡片\",\"desc\":\"d\",\"pic\":\"https://example.com/p.png\",\"url\":\"https://example.com\"}"}`

func requireTuwenCard(t *testing.T, msg dto.APIMessage, title string) {
	t.Helper()
	mtc, ok := msg.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("应为 MessageToCreate, got %T", msg)
	}
	if mtc.MsgType != 8 || mtc.Card == nil || mtc.Card.Content == nil {
		t.Fatalf("应为 MsgType=8 卡片: %+v", mtc)
	}
	c := mtc.Card.Content
	if c.Title != title || c.Description != "d" || c.PicURL != "https://example.com/p.png" || c.URL != "https://example.com" {
		t.Errorf("卡片四字段不符: %+v", c)
	}
}

// TestSendFoundItemsGroupCardDataJSON 群聊 data={json} 嵌套卡片：纯卡片路与文本+卡片路
// （applyGroupCard）都应合并出顶层四字段并发出 MsgType=8。
func TestSendFoundItemsGroupCardDataJSON(t *testing.T) {
	t.Run("纯卡片路", func(t *testing.T) {
		mock := &mockMDSendOpenAPI{}
		found := map[string][]string{"card": {nestedCardJSON}}
		if _, err := SendFoundItemsGroup(context.Background(), "group-openid", "", found, mock); err != nil {
			t.Fatalf("SendFoundItemsGroup: %v", err)
		}
		if mock.groupCalls != 1 {
			t.Fatalf("应发出一次卡片 POST, got %d", mock.groupCalls)
		}
		requireTuwenCard(t, mock.lastGroup, "嵌套卡片")
		if _, ok := found["card"]; ok {
			t.Errorf("card 应被消费删除")
		}
	})
	t.Run("文本+卡片路", func(t *testing.T) {
		mock := &mockMDSendOpenAPI{}
		found := map[string][]string{"card": {nestedCardJSON}}
		if _, err := SendFoundItemsGroup(context.Background(), "group-openid", "hi", found, mock); err != nil {
			t.Fatalf("SendFoundItemsGroup: %v", err)
		}
		if mock.groupCalls != 1 {
			t.Fatalf("文本+卡片应合并为一条, got %d", mock.groupCalls)
		}
		mtc := mock.lastGroup.(*dto.MessageToCreate)
		requireTuwenCard(t, mock.lastGroup, "嵌套卡片")
		if mtc.Content != "" {
			t.Errorf("转卡片后 Content 应清空: %q", mtc.Content)
		}
	})
}

// TestSendFoundItemsPrivateCardDataJSON 私聊 data={json} 嵌套卡片：payload 与群聊 tuwen 等价。
func TestSendFoundItemsPrivateCardDataJSON(t *testing.T) {
	mock := &mockMDSendOpenAPI{}
	found := map[string][]string{"card": {nestedCardJSON}}
	if _, err := SendFoundItemsPrivate(context.Background(), "user-openid", "", found, false, mock, nil); err != nil {
		t.Fatalf("SendFoundItemsPrivate: %v", err)
	}
	if mock.c2cCalls != 1 {
		t.Fatalf("应发出一次卡片 POST, got %d", mock.c2cCalls)
	}
	requireTuwenCard(t, mock.lastC2C, "嵌套卡片")
}

// TestSendFoundItemsGroupFlatCardUnchanged 扁平语法（title=,desc=,pic=,url=）行为不回归。
func TestSendFoundItemsGroupFlatCardUnchanged(t *testing.T) {
	mock := &mockMDSendOpenAPI{}
	found := map[string][]string{"card": {`{"title":"t","desc":"d","pic":"https://example.com/p.png","url":"https://example.com"}`}}
	if _, err := SendFoundItemsGroup(context.Background(), "group-openid", "", found, mock); err != nil {
		t.Fatalf("SendFoundItemsGroup: %v", err)
	}
	if mock.groupCalls != 1 {
		t.Fatalf("应发出一次卡片 POST, got %d", mock.groupCalls)
	}
	requireTuwenCard(t, mock.lastGroup, "t")
}

// TestParseCardFieldsTopLevelWinsOverNested 嵌套合并时已有顶层键优先（扁平形态共存时的裁决）。
func TestParseCardFieldsTopLevelWinsOverNested(t *testing.T) {
	cardData, ok := parseCardFields(`{"title":"顶层","data":"{\"title\":\"嵌套\",\"pic\":\"p\",\"url\":\"u\"}"}`)
	if !ok {
		t.Fatal("parseCardFields 应成功")
	}
	if cardData["title"] != "顶层" {
		t.Errorf("title = %q, want 顶层（已有顶层键优先）", cardData["title"])
	}
	if cardData["pic"] != "p" || cardData["url"] != "u" {
		t.Errorf("嵌套字段应并入顶层: %+v", cardData)
	}
}

// ---------- F3 嵌套 markdown data 链 ----------

func TestUnwrapNestedMarkdownDataChain(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantContent string
		wantTpl     string
		wantOK      bool
	}{
		{"三层 data 包裹 markdown", `{"data":{"data":{"data":{"markdown":{"content":"DEEP-MD"}}}}}`, "DEEP-MD", "", true},
		{"data 链内 content 降级", `{"data":{"data":{"content":"WRAPPED"}}}`, "WRAPPED", "", true},
		{"单层 data 包裹", `{"data":{"markdown":{"content":"ONE"}}}`, "ONE", "", true},
		{"data 链内模板形态", `{"data":{"data":{"markdown":{"custom_template_id":"tpl_9"}}}}`, "", "tpl_9", true},
		{"五层 data 恰好达上限", strings.Repeat(`{"data":`, 5) + `{"markdown":{"content":"EDGE"}}` + strings.Repeat("}", 5), "EDGE", "", true},
		{"六层 data 超上限不下钻", strings.Repeat(`{"data":`, 6) + `{"markdown":{"content":"TOO-DEEP"}}` + strings.Repeat("}", 6), "", "", false},
		{"data 非对象不下钻", `{"data":"plain-string"}`, "", "", false},
		{"既有单层 markdown 保留", `{"markdown":{"content":"SINGLE"}}`, "SINGLE", "", true},
		{"既有双层 markdown 保留", `{"markdown":{"markdown":{"content":"DOUBLE"}}}`, "DOUBLE", "", true},
		{"既有顶层 content 保留", `{"content":"TOP"}`, "TOP", "", true},
		{"空对象不解包", `{}`, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := unwrapNestedMarkdown([]byte(tc.raw))
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if got.Content != tc.wantContent {
				t.Errorf("Content = %q, want %q", got.Content, tc.wantContent)
			}
			if tc.wantTpl != "" {
				if got.CustomTemplateID == nil || *got.CustomTemplateID != tc.wantTpl {
					t.Errorf("CustomTemplateID = %v, want %q", got.CustomTemplateID, tc.wantTpl)
				}
			}
		})
	}
}

// TestSendGroupMsgTripleDataMarkdownUnwrapped 端到端：base64 markdown 载荷为三层 data 包裹时，
// 经 parseMarkdownFromMessage → parseMDData → unwrapNestedMarkdown 解包出 content 并发 MsgType=2。
func TestSendGroupMsgTripleDataMarkdownUnwrapped(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(`{"data":{"data":{"data":{"markdown":{"content":"TRIPLE-DEEP"}}}}}`))
	mock := &mockMDSendOpenAPI{}
	client := &mdGateTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_group_msg",
		Params: callapi.ParamsContent{
			GroupID: openID32('g'),
			UserID:  openID32('u'),
			Message: "[CQ:markdown,data=base64://" + encoded + "]",
		},
		Echo: "triple-data-md",
	}

	if _, err := HandleSendGroupMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendGroupMsg: %v", err)
	}
	if mock.groupCalls != 1 {
		t.Fatalf("应调用一次 PostGroupMessage, got %d", mock.groupCalls)
	}
	mtc, ok := mock.lastGroup.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("应发送 MessageToCreate, got %T", mock.lastGroup)
	}
	if mtc.MsgType != 2 || mtc.Markdown == nil || mtc.Markdown.Content != "TRIPLE-DEEP" {
		t.Errorf("三层 data 包裹应解包出 content: MsgType=%d Markdown=%+v", mtc.MsgType, mtc.Markdown)
	}
}
