package handlers

// Phase 2（官方 2026-12-18 自动建议）：suggest_prompt 扩展参数。
// 官方约束：单条消息最多 3 条、每条最多 20 个汉字（按 20 个 Unicode 码点校验）、非空/非纯空白。
// 钉住：mapSuggestPrompts 校验与映射边界，handler 级违规回 1400，合法 3 条映射进 dto.SuggestPrompts。

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/dto"
)

// TestMapSuggestPrompts 表驱动覆盖条数/码点/空白三类边界与合法映射。
func TestMapSuggestPrompts(t *testing.T) {
	cases := []struct {
		name    string
		items   []string
		wantErr bool
		want    []dto.SuggestPrompt
	}{
		{"空输入返回 nil", nil, false, nil},
		{"合法3条按序映射", []string{"今天天气如何", "明天下雨吗", "定个闹钟"}, false,
			[]dto.SuggestPrompt{{Text: "今天天气如何"}, {Text: "明天下雨吗"}, {Text: "定个闹钟"}}},
		{"4条拒绝", []string{"1", "2", "3", "4"}, true, nil},
		{"单条恰20码点通过", []string{strings.Repeat("漢", 20)}, false,
			[]dto.SuggestPrompt{{Text: strings.Repeat("漢", 20)}}},
		{"单条21码点拒绝", []string{strings.Repeat("漢", 21)}, true, nil},
		{"单条21个emoji码点拒绝", []string{strings.Repeat("\U0001F389", 21)}, true, nil},
		{"单条20个emoji码点通过", []string{strings.Repeat("\U0001F389", 20)}, false,
			[]dto.SuggestPrompt{{Text: strings.Repeat("\U0001F389", 20)}}},
		{"空字符串拒绝", []string{""}, true, nil},
		{"纯空白拒绝", []string{"   \t\n "}, true, nil},
		{"3条之一纯空白拒绝", []string{"a", " ", "c"}, true, nil},
		{"首尾空白合法但原样保留", []string{" 你好 "}, false,
			[]dto.SuggestPrompt{{Text: " 你好 "}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mapSuggestPrompts(tc.items)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("mapSuggestPrompts(%q) 应报错, got %+v", tc.items, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("mapSuggestPrompts(%q) 意外报错: %v", tc.items, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("mapSuggestPrompts(%q) = %+v, want %+v", tc.items, got, tc.want)
			}
		})
	}
}

// sendPrivateMsgWithPrompts 构造带 suggest_prompt 的 send_private_msg 入参。
func sendPrivateMsgWithPrompts(prompts []string) callapi.ActionMessage {
	return callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			UserID:         openID32('u'),
			Message:        "hello",
			SuggestPrompts: callapi.StringList(prompts),
		},
		Echo: "suggest-prompt",
	}
}

// TestSendPrivateMsgSuggestPromptsInvalidRepliesParam 违规 suggest_prompt → 1400/failed，不触碰上游。
func TestSendPrivateMsgSuggestPromptsInvalidRepliesParam(t *testing.T) {
	cases := []struct {
		name    string
		prompts []string
	}{
		{"4条超限", []string{"a", "b", "c", "d"}},
		{"单条21码点", []string{strings.Repeat("漢", 21)}},
		{"纯空白", []string{"   "}},
		{"空字符串项", []string{""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &phase2C2CMock{}
			client := &contractTestClient{}

			raw, err := HandleSendPrivateMsg(client, nil, mock, sendPrivateMsgWithPrompts(tc.prompts))
			assertParamErrorReceipt(t, client, raw, err)
			if len(mock.calls) != 0 {
				t.Errorf("校验失败不应发送消息: calls=%d", len(mock.calls))
			}
		})
	}
}

// TestSendPrivateMsgSuggestPromptsMappedToRequest 合法 3 条：映射进 MessageToCreate.SuggestPrompts 原样下发。
func TestSendPrivateMsgSuggestPromptsMappedToRequest(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}

	if _, err := HandleSendPrivateMsg(client, nil, mock, sendPrivateMsgWithPrompts([]string{"第一条", "第二条", "第三条"})); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	want := []dto.SuggestPrompt{{Text: "第一条"}, {Text: "第二条"}, {Text: "第三条"}}
	if !reflect.DeepEqual(mtc.SuggestPrompts, want) {
		t.Errorf("SuggestPrompts = %+v, want %+v", mtc.SuggestPrompts, want)
	}
}

// TestSendPrivateMsgNoSuggestPromptsFieldAbsent 未传 suggest_prompt：请求体不带该字段（零值不误填）。
func TestSendPrivateMsgNoSuggestPromptsFieldAbsent(t *testing.T) {
	mock := &phase2C2CMock{}
	client := &contractTestClient{}
	msg := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{UserID: openID32('u'), Message: "hello"},
		Echo:   "no-suggest",
	}

	if _, err := HandleSendPrivateMsg(client, nil, mock, msg); err != nil {
		t.Fatalf("HandleSendPrivateMsg: %v", err)
	}
	if len(mock.calls) != 1 {
		t.Fatalf("应恰好一次 PostC2CMessage, got %d", len(mock.calls))
	}
	mtc := phase2MessageToCreate(t, mock.calls[0])
	if len(mtc.SuggestPrompts) != 0 {
		t.Errorf("未传 suggest_prompt 时不应有值: %+v", mtc.SuggestPrompts)
	}
}