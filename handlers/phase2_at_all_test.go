package handlers

// Phase 2（官方 2026-12-11 @全体）：[CQ:at,qq=all]。
// 钉住：群聊 markdown/纯文本两路渲染出 <qqbot-at-everyone />；
// C2C 文本/markdown/召回路径先行剥离，不产出 tag（官方仅群聊场景有效）。
// 每群每天 1 次限额由 QQ 侧强制，仓库不实现（见 cqAtAllRe 注释），不在本文件断言。

import (
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/dto"
)

const atEveryoneTag = "<qqbot-at-everyone />"

// TestResolveMarkdownAtMentionsRendersAtEveryone 群聊 markdown 路径：[CQ:at,qq=all] → @全体 tag。
func TestResolveMarkdownAtMentionsRendersAtEveryone(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"单独 tag", "[CQ:at,qq=all]", atEveryoneTag},
		{"前缀正文", "[CQ:at,qq=all]所有人注意", atEveryoneTag + "所有人注意"},
		{"多次出现全部替换", "a[CQ:at,qq=all]b[CQ:at,qq=all]c", "a" + atEveryoneTag + "b" + atEveryoneTag + "c"},
		{"无 at 不变", "### 普通 markdown", "### 普通 markdown"},
		{"大写 ALL 不匹配（官方语法为小写）", "[CQ:at,qq=ALL]", "[CQ:at,qq=ALL]"},
		{"数字 at 不受影响（无映射时走既有回退，此处只验证不误伤）", "x[CQ:at,qq=all]y", "x" + atEveryoneTag + "y"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveMarkdownAtMentions(tc.in); got != tc.want {
				t.Errorf("ResolveMarkdownAtMentions(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestResolvePlainTextAtMentionsRendersAtEveryone 群聊纯文本路径：[CQ:at,qq=all] → @全体 tag。
func TestResolvePlainTextAtMentionsRendersAtEveryone(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"单独 tag", "[CQ:at,qq=all]", atEveryoneTag},
		{"带正文", "[CQ:at,qq=all]大家好", atEveryoneTag + "大家好"},
		{"空串", "", ""},
		{"大写 ALL 不匹配", "[CQ:at,qq=ALL]", "[CQ:at,qq=ALL]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvePlainTextAtMentions(tc.in); got != tc.want {
				t.Errorf("resolvePlainTextAtMentions(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestSendGroupMsgMarkdownRendersAtEveryone 群聊 markdown 段端到端：tag 渲染进 Markdown.Content。
func TestSendGroupMsgMarkdownRendersAtEveryone(t *testing.T) {
	mock := &mockMDSendOpenAPI{}
	client := &mdGateTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_group_msg",
		Params: callapi.ParamsContent{
			GroupID: openID32('g'),
			UserID:  openID32('u'),
			Message: []interface{}{mdSegment("[CQ:at,qq=all]### 群公告")},
		},
		Echo: "at-all-group-md",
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
	if mtc.MsgType != 2 {
		t.Errorf("MsgType = %d, want 2", mtc.MsgType)
	}
	if mtc.Markdown == nil || mtc.Markdown.Content != atEveryoneTag+"### 群公告" {
		t.Errorf("Markdown.Content = %+v, want %q 开头渲染", mtc.Markdown, atEveryoneTag+"### 群公告")
	}
}

// TestSendGroupMsgTextRendersAtEveryone 群聊纯文本端到端：tag 渲染进 Content，CQ 原文不残留。
func TestSendGroupMsgTextRendersAtEveryone(t *testing.T) {
	mock := &mockMDSendOpenAPI{}
	client := &mdGateTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_group_msg",
		Params: callapi.ParamsContent{
			GroupID: openID32('g'),
			UserID:  openID32('u'),
			Message: "[CQ:at,qq=all]大家好",
		},
		Echo: "at-all-group-text",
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
	if !strings.Contains(mtc.Content, atEveryoneTag) {
		t.Errorf("Content 应渲染 @全体 tag: %q", mtc.Content)
	}
	if strings.Contains(mtc.Content, "[CQ:at,qq=all]") {
		t.Errorf("Content 不应残留 CQ 原文: %q", mtc.Content)
	}
}

// TestSendPrivateMsgStripsAtEveryoneText C2C 文本路径：剥离 [CQ:at,qq=all]，不产出 tag。
func TestSendPrivateMsgStripsAtEveryoneText(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: "[CQ:at,qq=all]hello",
		},
		Echo: "at-all-c2c-text",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	if strings.Contains(mtc.Content, atEveryoneTag) {
		t.Errorf("C2C 不应产出 @全体 tag: %q", mtc.Content)
	}
	if strings.Contains(mtc.Content, "[CQ:at,qq=all]") {
		t.Errorf("C2C 应剥离 CQ 原文: %q", mtc.Content)
	}
	if !strings.Contains(mtc.Content, "hello") {
		t.Errorf("正文其余部分应保留: %q", mtc.Content)
	}
}

// TestSendPrivateMsgStripsAtEveryoneMarkdown C2C markdown 路径：先剥离再渲染，不产出 tag。
func TestSendPrivateMsgStripsAtEveryoneMarkdown(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: []interface{}{mdSegment("[CQ:at,qq=all]### 检测结果")},
		},
		Echo: "at-all-c2c-md",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	if mtc.MsgType != 2 || mtc.Markdown == nil {
		t.Fatalf("应为 markdown 消息: MsgType=%d Markdown=%+v", mtc.MsgType, mtc.Markdown)
	}
	if strings.Contains(mtc.Markdown.Content, atEveryoneTag) || strings.Contains(mtc.Markdown.Content, "[CQ:at,qq=all]") {
		t.Errorf("C2C markdown 不应产出 tag 或残留 CQ: %q", mtc.Markdown.Content)
	}
	if mtc.Markdown.Content != "### 检测结果" {
		t.Errorf("Markdown.Content = %q, want 剥离后的原文", mtc.Markdown.Content)
	}
}

// TestSendPrivateMsgWakeupStripsAtEveryone 召回路径同样剥离 [CQ:at,qq=all]。
func TestSendPrivateMsgWakeupStripsAtEveryone(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg_wakeup",
		Params: callapi.ParamsContent{
			UserID:  openID32('u'),
			Message: "[CQ:at,qq=all]召回",
		},
		Echo: "at-all-wakeup",
	}

	if _, err := HandleSendPrivateMsgWakeup(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsgWakeup: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	if strings.Contains(mtc.Content, atEveryoneTag) || strings.Contains(mtc.Content, "[CQ:at,qq=all]") {
		t.Errorf("C2C 召回不应产出 tag 或残留 CQ: %q", mtc.Content)
	}
}