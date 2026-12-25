package handlers

// Phase 2（官方 2026-12 撤回错误码）：40064009（被其他成员撤回）/40064010（已被本机器人撤回）
// 语义为「目标已不在」，按幂等成功处理（retcode 0），不再回 1500。
// 钉住：isRetractIdempotentSuccess 判定、delete_msg 群/C2C 撤回幂等回执、
// delete_group_msg 同样幂等、非幂等错误码（如 40064004 超时限）仍回 1500/failed。
//
// 注意：业务码经响应体 code 字段返回（HTTP 200 时 err=nil 不进撤回错误分支；
// 非 2xx 时 errs.New 携带响应体，ExtractQQErrorCode 从中提取），故 mock 以
// `RetractXxx failed: {"code":...}` 形态构造错误，与上游真实错误串一致。

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/openapi"
)

// TestIsRetractIdempotentSuccess 判定表：仅 40064009/40064010 幂等；nil/无码/其他码均 false。
func TestIsRetractIdempotentSuccess(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil 错误", nil, false},
		{"40064009 被其他成员撤回", errors.New(`RetractGroupMessage failed: {"code":40064009,"message":"消息已被其他成员撤回"}`), true},
		{"40064010 已被本机器人撤回", errors.New(`RetractGroupMessage failed: {"code":40064010,"message":"消息已被本机器人撤回"}`), true},
		{"40064004 超出撤回时限不幂等", errors.New(`RetractGroupMessage failed: {"code":40064004,"message":"已超出消息撤回时限"}`), false},
		{"50065001 撤回失败不幂等", errors.New(`RetractGroupMessage failed: {"code":50065001,"message":"消息撤回失败，请稍后重试"}`), false},
		{"无错误码不幂等", errors.New("network timeout"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetractIdempotentSuccess(tc.err); got != tc.want {
				t.Errorf("isRetractIdempotentSuccess(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestQQErrorCodesNewRetractCodesFormat 新增两码在错误码表中有官方描述与建议。
func TestQQErrorCodesNewRetractCodesFormat(t *testing.T) {
	cases := []struct {
		code        int
		description string
	}{
		{40064009, "消息已被其他成员撤回"},
		{40064010, "消息已被本机器人撤回"},
	}
	for _, tc := range cases {
		err := errors.New(`RetractGroupMessage failed: {"code":` + strconv.Itoa(tc.code) + `,"message":"mock"}`)
		got := FormatQQError(err)
		if !strings.Contains(got, tc.description) {
			t.Errorf("code %d: FormatQQError 缺少描述 %q: %s", tc.code, tc.description, got)
		}
		if !strings.Contains(got, "幂等") {
			t.Errorf("code %d: 排查建议应说明幂等语义: %s", tc.code, got)
		}
	}
}

// retractErrWithCode 构造携带官方业务码的上游错误串（与 errs.New 响应体形态一致）。
func retractErrWithCode(code int) error {
	return errors.New(`RetractGroupMessage failed: {"code":` + strconv.Itoa(code) + `,"message":"mock"}`)
}

// TestDeleteMsgGroupRetractGoneIsIdempotent 群撤回命中 40064009/40064010 → retcode 0 成功回执。
func TestDeleteMsgGroupRetractGoneIsIdempotent(t *testing.T) {
	for _, code := range []int{40064009, 40064010} {
		groupID := deleteMsgVirtualID(t, deleteMsgGroupOpenID)
		api := &deleteMsgTestAPI{err: retractErrWithCode(code)}
		client := &contractTestClient{}

		raw, err := DeleteMsg(client, api, nil, callapi.ActionMessage{
			Action: "delete_msg",
			Params: callapi.ParamsContent{GroupID: groupID, MessageID: deleteMsgMessageID(t, "ROBOT1.0_IDEMPOTENT_GROUP")},
			Echo:   "del-idem-group",
		})
		if err != nil {
			t.Fatalf("code %d: DeleteMsg: %v", code, err)
		}
		if api.groupCalls != 1 {
			t.Fatalf("code %d: 应调用一次群撤回: group=%d", code, api.groupCalls)
		}
		assertDeleteMsgOK(t, client, raw, "del-idem-group")
	}
}

// TestDeleteMsgC2CRetractGoneIsIdempotent C2C 撤回命中幂等码 → retcode 0 成功回执。
func TestDeleteMsgC2CRetractGoneIsIdempotent(t *testing.T) {
	for _, code := range []int{40064009, 40064010} {
		userID := deleteMsgVirtualID(t, deleteMsgUserOpenID)
		api := &deleteMsgTestAPI{err: retractErrWithCode(code)}
		client := &contractTestClient{}

		raw, err := DeleteMsg(client, api, nil, callapi.ActionMessage{
			Action: "delete_msg",
			Params: callapi.ParamsContent{UserID: userID, MessageID: deleteMsgMessageID(t, "ROBOT1.0_IDEMPOTENT_C2C")},
			Echo:   "del-idem-c2c",
		})
		if err != nil {
			t.Fatalf("code %d: DeleteMsg: %v", code, err)
		}
		if api.c2cCalls != 1 {
			t.Fatalf("code %d: 应调用一次 C2C 撤回: c2c=%d", code, api.c2cCalls)
		}
		assertDeleteMsgOK(t, client, raw, "del-idem-c2c")
	}
}

// TestDeleteMsgRetractTimeLimitStillFailed 40064004（超撤回时限）不是幂等码 → 仍 1500/failed。
func TestDeleteMsgRetractTimeLimitStillFailed(t *testing.T) {
	groupID := deleteMsgVirtualID(t, deleteMsgGroupOpenID)
	api := &deleteMsgTestAPI{err: retractErrWithCode(40064004)}
	client := &contractTestClient{}

	raw, err := DeleteMsg(client, api, nil, callapi.ActionMessage{
		Action: "delete_msg",
		Params: callapi.ParamsContent{GroupID: groupID, MessageID: deleteMsgMessageID(t, "ROBOT1.0_TIME_LIMIT")},
		Echo:   "del-time-limit",
	})
	if err != nil {
		t.Fatalf("DeleteMsg: %v", err)
	}
	assertFailedReceipt(t, client, raw, sendFailRetCode, "del-time-limit")
	if msg, _ := client.last["message"].(string); !strings.Contains(msg, "40064004") {
		t.Errorf("message 应带上游真实错误: %q", msg)
	}
}

// TestDeleteGroupMsgRetractGoneIsIdempotent delete_group_msg 撤回命中幂等码 → status ok / retcode 0。
func TestDeleteGroupMsgRetractGoneIsIdempotent(t *testing.T) {
	for _, code := range []int{40064009, 40064010} {
		restore := stubDeleteGroupMsgDependencies(t)
		deleteGroupMsgResolveOriginalID = func(value string) string {
			return map[string]string{"100": "GROUP-OPENID", "200": "USER-OPENID"}[value]
		}
		deleteGroupMsgGetLatestUser = func(groupOpenID, userOpenID string) (string, error) {
			return "USER-LAST-MESSAGE", nil
		}
		deleteGroupMsgRetract = func(api openapi.OpenAPI, groupOpenID, messageID string) error {
			return retractErrWithCode(code)
		}
		client := &deleteGroupMsgTestClient{}

		_, err := DeleteGroupMsg(client, nil, nil, callapi.ActionMessage{
			Action: "delete_group_msg",
			Params: callapi.ParamsContent{GroupID: "100", UserID: "200"},
			Echo:   "delgrp-idem",
		})
		restore()
		if err != nil {
			t.Fatalf("code %d: DeleteGroupMsg: %v", code, err)
		}
		if client.response == nil {
			t.Fatalf("code %d: 客户端未收到回执", code)
		}
		if client.response["status"] != "ok" || client.response["retcode"] != float64(0) {
			t.Errorf("code %d: 幂等成功回执应为 ok/0: %v", code, client.response)
		}
	}
}

// TestDeleteGroupMsgRetractTimeLimitStillFailed delete_group_msg 非幂等码（40064004）→ failed/1500。
func TestDeleteGroupMsgRetractTimeLimitStillFailed(t *testing.T) {
	restore := stubDeleteGroupMsgDependencies(t)
	deleteGroupMsgResolveOriginalID = func(value string) string {
		return map[string]string{"100": "GROUP-OPENID", "200": "USER-OPENID"}[value]
	}
	deleteGroupMsgGetLatestUser = func(groupOpenID, userOpenID string) (string, error) {
		return "USER-LAST-MESSAGE", nil
	}
	deleteGroupMsgRetract = func(api openapi.OpenAPI, groupOpenID, messageID string) error {
		return retractErrWithCode(40064004)
	}
	client := &deleteGroupMsgTestClient{}

	_, err := DeleteGroupMsg(client, nil, nil, callapi.ActionMessage{
		Action: "delete_group_msg",
		Params: callapi.ParamsContent{GroupID: "100", UserID: "200"},
		Echo:   "delgrp-time-limit",
	})
	restore()
	if err != nil {
		t.Fatalf("DeleteGroupMsg: %v", err)
	}
	if client.response == nil || client.response["status"] != "failed" || client.response["retcode"] != float64(1500) {
		t.Fatalf("非幂等错误应回 failed/1500: %v", client.response)
	}
}