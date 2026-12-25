package handlers

// Phase 2（官方 2026-10-28 起单聊支持图文卡片）：C2C msg_type=8。
// 钉住：[CQ:card]+文本内联转换（整条转卡片、Content 置空）、纯卡片分支、
// wakeup 路径不再丢弃 card（旧实现明确 delete）、pic/url 缺失跳过卡片、
// markdown(MsgType=2)+card 时卡片作为独立消息补发（md 无法内联卡片）。

import (
	"context"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// phase2C2CMock 捕获每一次 PostC2CMessage 调用（含次序），其余方法走嵌入接口兜底。
type phase2C2CMock struct {
	openapi.OpenAPI
	calls []dto.APIMessage
	users []string
}

func (m *phase2C2CMock) PostC2CMessage(_ context.Context, userID string, msg dto.APIMessage) (*dto.C2CMessageResponse, error) {
	m.calls = append(m.calls, msg)
	m.users = append(m.users, userID)
	return &dto.C2CMessageResponse{Message: &dto.Message{ID: "mock-c2c-msg-id"}}, nil
}

// phase2CardSegment 构造下游常见的 card 段形态：{"type":"card","data":{title,desc,pic,url}}。
func phase2CardSegment(title, desc, pic, url string) map[string]interface{} {
	return map[string]interface{}{
		"type": "card",
		"data": map[string]interface{}{
			"title": title,
			"desc":  desc,
			"pic":   pic,
			"url":   url,
		},
	}
}

func phase2MessageToCreate(t *testing.T, msg dto.APIMessage) *dto.MessageToCreate {
	t.Helper()
	mtc, ok := msg.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("应发送 MessageToCreate, got %T", msg)
	}
	return mtc
}

func phase2AssertCard(t *testing.T, mtc *dto.MessageToCreate, wantTitle, wantDesc, wantPic, wantURL string) {
	t.Helper()
	if mtc.MsgType != 8 {
		t.Errorf("MsgType = %d, want 8（单聊图文卡片）", mtc.MsgType)
	}
	if mtc.Content != "" {
		t.Errorf("卡片消息 Content = %q, want 空串", mtc.Content)
	}
	if mtc.Card == nil {
		t.Fatal("Card 应非 nil")
	}
	if mtc.Card.Type != "tuwen" {
		t.Errorf("Card.Type = %q, want tuwen", mtc.Card.Type)
	}
	if mtc.Card.Content == nil {
		t.Fatal("Card.Content 应非 nil")
	}
	if mtc.Card.Content.Title != wantTitle || mtc.Card.Content.Description != wantDesc {
		t.Errorf("卡片标题/描述 = %q/%q, want %q/%q", mtc.Card.Content.Title, mtc.Card.Content.Description, wantTitle, wantDesc)
	}
	if mtc.Card.Content.PicURL != wantPic {
		t.Errorf("卡片 PicURL = %q, want %q", mtc.Card.Content.PicURL, wantPic)
	}
	if mtc.Card.Content.URL != wantURL {
		t.Errorf("卡片 URL = %q, want %q", mtc.Card.Content.URL, wantURL)
	}
}

// TestSendPrivateMsgInlineCard 文本+[CQ:card]：整条消息转为 msg_type=8 卡片，正文置空。
func TestSendPrivateMsgInlineCard(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID: openID32('u'),
			Message: []interface{}{
				textSegment("看看这个"),
				phase2CardSegment("标题", "描述", "https://cdn.example.com/p.png", "https://example.com/target"),
			},
		},
		Echo: "c2c-inline-card",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("内联卡片应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	if mock.users[0] != openID32('u') {
		t.Errorf("收件人 = %q, want %q", mock.users[0], openID32('u'))
	}
	phase2AssertCard(t, phase2MessageToCreate(t, mock.calls[0]), "标题", "描述", "https://cdn.example.com/p.png", "https://example.com/target")
}

// TestSendPrivateMsgPureCard 纯卡片（无文本）：独立发送 msg_type=8 卡片。
func TestSendPrivateMsgPureCard(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: []interface{}{phase2CardSegment("纯卡片", "无正文", "https://cdn.example.com/p2.png", "https://example.com/pure")},
		},
		Echo: "c2c-pure-card",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("纯卡片应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	phase2AssertCard(t, phase2MessageToCreate(t, mock.calls[0]), "纯卡片", "无正文", "https://cdn.example.com/p2.png", "https://example.com/pure")
}

// TestSendPrivateMsgCardMissingPicOrUrlPureSkipped 纯卡片 pic/url 任一为空 → 跳过卡片，不发送。
func TestSendPrivateMsgCardMissingPicOrUrlPureSkipped(t *testing.T) {
	cases := []struct {
		name         string
		pic, urlArg string
	}{
		{"pic 为空", "", "https://example.com/target"},
		{"url 为空", "https://cdn.example.com/p.png", ""},
		{"两者皆空", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &phase2C2CMock{}
			client := &contractTestClient{}
			msg := callapi.ActionMessage{
				Action: "send_private_msg",
				Params: callapi.ParamsContent{
					UserID:  openID32('u'),
					Message: []interface{}{phase2CardSegment("标题", "描述", tc.pic, tc.urlArg)},
				},
				Echo: "c2c-card-skip",
			}
			if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
				t.Fatalf("HandleSendPrivateMsg: %v", err)
			}
			if len(mock.calls) != 0 {
				t.Fatalf("pic/url 缺失时不应发送卡片, got %d 次调用", len(mock.calls))
			}
		})
	}
}

// TestSendPrivateMsgCardMissingPicInlineKeepsText 文本+卡片但 pic 为空：跳过卡片，正文仍按普通文本发送。
func TestSendPrivateMsgCardMissingPicInlineKeepsText(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: []interface{}{textSegment("正文保留"), phase2CardSegment("标题", "描述", "", "https://example.com/target")},
		},
		Echo: "c2c-card-inline-skip",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("正文应正常发送一次, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	if mtc.MsgType == 8 || mtc.Card != nil {
		t.Errorf("pic 缺失不应转卡片: MsgType=%d Card=%+v", mtc.MsgType, mtc.Card)
	}
}

// TestSendPrivateMsgMarkdownCardSentSeparately markdown(MsgType=2)+卡片：
// md 无法内联卡片，卡片作为独立 msg_type=8 消息补发（共两次 PostC2CMessage）。
// 该行为钉住当前实现；若官方语义要求合并或拒绝，此用例会先红。
func TestSendPrivateMsgMarkdownCardSentSeparately(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID: openID32('u'),
			Message: []interface{}{
				mdSegment("### 标题"),
				phase2CardSegment("卡片", "描述", "https://cdn.example.com/p.png", "https://example.com/target"),
			},
		},
		Echo: "c2c-md-card",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 2 {
		t.Fatalf("md+card 应发送两次（md 正文 + 独立卡片）, got %d", len(mock.calls))
	}
	mdMsg := phase2MessageToCreate(t, mock.calls[0])
	if mdMsg.MsgType != 2 || mdMsg.Markdown == nil {
		t.Errorf("第一条应为 markdown: MsgType=%d Markdown=%+v", mdMsg.MsgType, mdMsg.Markdown)
	}
	cardMsg := phase2MessageToCreate(t, mock.calls[1])
	phase2AssertCard(t, cardMsg, "卡片", "描述", "https://cdn.example.com/p.png", "https://example.com/target")
}

// TestSendPrivateMsgWakeupInlineCard wakeup 文本+卡片：不再丢弃 card，转为 msg_type=8 召回卡片。
// （旧实现遇 [CQ:card] 直接 delete 并 warn「私聊召回不支持」，本用例钉住新行为。）
func TestSendPrivateMsgWakeupInlineCard(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg_wakeup",
		Params: callapi.ParamsContent{
			UserID: openID32('u'),
			Message: []interface{}{
				textSegment("召回卡片"),
				phase2CardSegment("标题", "描述", "https://cdn.example.com/p.png", "https://example.com/target"),
			},
		},
		Echo: "wakeup-inline-card",
	}

	if _, err := HandleSendPrivateMsgWakeup(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsgWakeup: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("wakeup 内联卡片应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	phase2AssertCard(t, mtc, "标题", "描述", "https://cdn.example.com/p.png", "https://example.com/target")
	if !mtc.IsWakeup {
		t.Error("IsWakeup 应为 true（召回模式）")
	}
	if mtc.MsgID != "" || mtc.EventID != "" {
		t.Errorf("IsWakeup 与 MsgID/EventID 互斥: MsgID=%q EventID=%q", mtc.MsgID, mtc.EventID)
	}
}

// TestSendPrivateMsgWakeupPureCard wakeup 纯卡片（场景 B2）：独立发送 msg_type=8 召回卡片。
func TestSendPrivateMsgWakeupPureCard(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg_wakeup",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: []interface{}{phase2CardSegment("纯卡片召回", "描述", "https://cdn.example.com/p.png", "https://example.com/target")},
		},
		Echo: "wakeup-pure-card",
	}

	if _, err := HandleSendPrivateMsgWakeup(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsgWakeup: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("wakeup 纯卡片应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	phase2AssertCard(t, mtc, "纯卡片召回", "描述", "https://cdn.example.com/p.png", "https://example.com/target")
	if !mtc.IsWakeup {
		t.Error("IsWakeup 应为 true")
	}
	if mtc.MsgID != "" || mtc.EventID != "" {
		t.Errorf("IsWakeup 与 MsgID/EventID 互斥: MsgID=%q EventID=%q", mtc.MsgID, mtc.EventID)
	}
}

// TestSendPrivateMsgWakeupCardMissingPicFallsBackToPlaceholder wakeup 纯卡片 pic/url 缺失：
// 卡片被跳过（不发送），但 wakeup 语义保证「至少一条唤醒请求」——末尾占位召回
// （Content=" "、IsWakeup=true）仍会发出（send_private_msg_wakeup.go 既有语义，
// 与纯 [CQ:active] 无内容场景一致）。钉住：发出的是占位而非卡片。
func TestSendPrivateMsgWakeupCardMissingPicFallsBackToPlaceholder(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg_wakeup",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: []interface{}{phase2CardSegment("标题", "描述", "", "")},
		},
		Echo: "wakeup-card-skip",
	}

	if _, err := HandleSendPrivateMsgWakeup(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsgWakeup: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("占位召回应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	if mtc.Card != nil {
		t.Errorf("pic/url 缺失不应发送卡片: %+v", mtc.Card)
	}
	if !mtc.IsWakeup || mtc.Content != " " {
		t.Errorf("应发出占位唤醒（Content=%q IsWakeup=%v），want \" \"/true", mtc.Content, mtc.IsWakeup)
	}
}