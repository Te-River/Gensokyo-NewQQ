package handlers

// 回归（账本 #85）：markdown 路 [CQ:at] 反查失败时曾保留字面 CQ 码（return m），
// 导致 [CQ:at,qq=...] 原文漏进聊天；纯文本路反查失败是剔除整段。两路对齐为剔除语义。

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/tencent-connect/botgo/dto"
)

// unknownAtID 未在任何共享 idmap 中注册（下方前置检查保证），用于模拟反查失败。
const unknownAtID = "999999999"

// requireUnknownAtID 确认 unknownAtID 确实无映射：测试进程共享同一个 idmap 库，
// 若它已被其他用例写入，本测试的前提（反查必失败）就不成立。
func requireUnknownAtID(t *testing.T) {
	t.Helper()
	if mapped, err := idmap.RetrieveRowByIDv2(unknownAtID); err == nil {
		t.Fatalf("测试前提不成立：虚拟号 %s 已被映射为 %q，请更换 unknownAtID", unknownAtID, mapped)
	}
}

// TestResolveMarkdownAtMentionsDropsUnresolvedAt 反查失败时剔除整段 at：
// 无 [CQ:at 字面、无 <qqbot-at-user> 标签、无空 id 半成品标记。
func TestResolveMarkdownAtMentionsDropsUnresolvedAt(t *testing.T) {
	requireUnknownAtID(t)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"单独未知 at", "[CQ:at,qq=" + unknownAtID + "]", ""},
		{"混合内容保留其余文本", "前文[CQ:at,qq=" + unknownAtID + "]后文", "前文后文"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveMarkdownAtMentions(tc.in)
			if got != tc.want {
				t.Errorf("ResolveMarkdownAtMentions(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if strings.Contains(got, "[CQ:at") || strings.Contains(got, "qqbot-at-user") || strings.Contains(got, `id=""`) {
				t.Errorf("输出残留字面 CQ / @ 标签 / 半成品标记: %q", got)
			}
		})
	}
}

// TestSendGroupMsgMarkdownUnresolvedAtNotLeaked 端到端：markdown 载荷中的未知 [CQ:at]
// 不得以字面形式漏进出站 Markdown.Content，前后文本保留。
func TestSendGroupMsgMarkdownUnresolvedAtNotLeaked(t *testing.T) {
	requireUnknownAtID(t)
	encoded := base64.StdEncoding.EncodeToString([]byte(`{"markdown":{"content":"AT-LEAK-HEAD [CQ:at,qq=` + unknownAtID + `] AT-LEAK-TAIL"}}`))

	mock := &mdFailRecOpenAPI{}
	client := &mdGateTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_group_msg",
		Params: callapi.ParamsContent{
			GroupID: openID32('g'),
			UserID:  openID32('u'),
			Message: "PREFIX-ATLEAK [CQ:markdown,data=base64://" + encoded + "]",
		},
		Echo: "md-at-leak",
	}

	if _, err := HandleSendGroupMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendGroupMsg: %v", err)
	}
	if len(mock.msgs) != 1 {
		t.Fatalf("markdown 消息应只下发一条, got %d", len(mock.msgs))
	}
	mtc, ok := mock.msgs[0].(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("应为 MessageToCreate, got %T", mock.msgs[0])
	}
	if mtc.MsgType != 2 || mtc.Markdown == nil {
		t.Fatalf("markdown 未生效: MsgType=%d Markdown=%+v", mtc.MsgType, mtc.Markdown)
	}
	if strings.Contains(mtc.Markdown.Content, "[CQ:at") {
		t.Errorf("Markdown.Content 漏出 [CQ:at 字面: %q", mtc.Markdown.Content)
	}
	if strings.Contains(mtc.Markdown.Content, "qqbot-at-user") || strings.Contains(mtc.Markdown.Content, `id=""`) {
		t.Errorf("Markdown.Content 含半成品 @ 标签: %q", mtc.Markdown.Content)
	}
	if !strings.Contains(mtc.Markdown.Content, "AT-LEAK-HEAD") || !strings.Contains(mtc.Markdown.Content, "AT-LEAK-TAIL") {
		t.Errorf("前后文本未保留: %q", mtc.Markdown.Content)
	}
}
