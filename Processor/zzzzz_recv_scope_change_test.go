package Processor

// 本文件是 tester 对 ProcessGroupBotRecvScopeChange 方向映射的补充测试
// （ProcessGroupBotRecvScopeChange.go:21-34）：
//   - RecvMsgSetting 为空 → 按旧「关闭」方向复用 ProcessGroupMsgReject（上报 group_reject）；
//   - RecvMsgSetting 非空（含枚举外值兜底）→ 按旧「开启」方向复用 ProcessGroupMsgRecive（上报 group_receive）；
//   - GroupOpenID 为空 → 直接返回 nil，不产生任何上报。
// 钉住的是当前实现行为；「空/非空」与官方「前后值」契约的语义裁决不在本测试范围。
//
// 文件名 zzzzzz 前缀：须在 processor_test.go（依赖 config 单例为 nil）之后运行
// （Go 按文件名字母序执行）；每个用例经 archLoadConfig 自行注入 config 单例，
// 不依赖其他测试文件的配置状态。

import (
	"testing"
	"time"

	"github.com/tencent-connect/botgo/dto"
)

// recvScopeCase 是方向映射的参数化用例。
type recvScopeCase struct {
	name           string
	setting        string // RecvMsgSetting 取值：空 / 已知枚举 / 枚举外值
	wantNoticeType string // 期望上报 payload 的 notice_type
}

// TestProcessGroupBotRecvScopeChangeDirection 钉住方向映射：RecvMsgSetting 空→
// reject 链（notice_type=group_reject），非空（含枚举外值）→receive 链
// （notice_type=group_receive），且 EventID/GroupOpenID/OpMemberOpenID 透传到
// 上报 payload 的 data 字段。
func TestProcessGroupBotRecvScopeChangeDirection(t *testing.T) {
	tests := []recvScopeCase{
		{name: "空setting走reject链", setting: "", wantNoticeType: "group_reject"},
		{name: "all走receive链", setting: "all", wantNoticeType: "group_receive"},
		{name: "only_mention走receive链", setting: "only_mention", wantNoticeType: "group_receive"},
		{name: "mention_and_context走receive链", setting: "mention_and_context", wantNoticeType: "group_receive"},
		{name: "枚举外值兜底走receive链", setting: "some_future_value", wantNoticeType: "group_receive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archLoadConfig(t)
			p, f := newArchProcessors()
			SetInbound(p)

			data := &dto.GroupBotRecvScopeChangeEvent{
				EventID:                "evt-1",
				GroupOpenID:            "group-openid-1",
				BotOpenID:              "bot-openid-1",
				OpMemberOpenID:         "op-openid-1",
				RecvMsgSetting:         tt.setting,
				PreviousRecvMsgSetting: "",
				Timestamp:              int64(1733000000000),
			}
			if err := p.ProcessGroupBotRecvScopeChange(data); err != nil {
				t.Fatalf("ProcessGroupBotRecvScopeChange 返回错误: %v", err)
			}

			select {
			case <-f.ch:
			case <-time.After(3 * time.Second):
				t.Fatalf("setting=%q 未产生广播上报（期望 notice_type=%s）", tt.setting, tt.wantNoticeType)
			}
			f.mu.Lock()
			got := f.msgs[0]
			f.mu.Unlock()

			if got["notice_type"] != tt.wantNoticeType {
				t.Fatalf("notice_type 不符: got %v want %s", got["notice_type"], tt.wantNoticeType)
			}
			// 字段透传：内层事件的 EventID/GroupOpenID/OpMemberOpenID 应进入上报 data。
			inner, ok := got["data"].(map[string]interface{})
			if !ok {
				t.Fatalf("上报 payload 应携带 data 字段: got %#v", got["data"])
			}
			if inner["event_id"] != "evt-1" || inner["group_openid"] != "group-openid-1" || inner["op_member_openid"] != "op-openid-1" {
				t.Fatalf("data 字段透传不符: got %#v", inner)
			}
		})
	}
}

// TestProcessGroupBotRecvScopeChangeEmptyGroupOpenID 钉住边界：GroupOpenID 为空时
// 直接返回 nil，且不产生任何广播上报。
func TestProcessGroupBotRecvScopeChangeEmptyGroupOpenID(t *testing.T) {
	archLoadConfig(t)
	p, f := newArchProcessors()
	SetInbound(p)

	data := &dto.GroupBotRecvScopeChangeEvent{
		EventID:        "evt-2",
		GroupOpenID:    "",
		BotOpenID:      "bot-openid-2",
		OpMemberOpenID: "op-openid-2",
		RecvMsgSetting: "all",
	}
	if err := p.ProcessGroupBotRecvScopeChange(data); err != nil {
		t.Fatalf("GroupOpenID 为空应返回 nil: got %v", err)
	}
	select {
	case <-f.ch:
		t.Fatal("GroupOpenID 为空不应产生任何广播")
	case <-time.After(500 * time.Millisecond):
		// 有界窗口内无广播 → 边界行为符合预期。
	}
}
