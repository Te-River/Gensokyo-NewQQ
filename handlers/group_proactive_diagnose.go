package handlers

import (
	"context"
	"fmt"
	"time"

	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// isProactiveDenied 判断错误是否为群聊主动消息无权限（40034105）。
func isProactiveDenied(err error) bool {
	return err != nil && IsQQError(err, 40034105)
}

// proactiveDeniedHint 生成 40034105 的一行中文诊断。
func proactiveDeniedHint(state *dto.BotInGroupState, queryErr error) string {
	hint := "[40034105] 主动消息无权限"
	if state != nil {
		hint += fmt.Sprintf(": allow_proactive_msg=%v member_role=%s recv_msg_setting=%s", state.AllowProactiveMsg, state.MemberRole, state.RecvMsgSetting)
	}
	if queryErr != nil {
		hint += fmt.Sprintf("; bot_state 查询失败: %v", queryErr)
	}
	hint += "。群主需用最新版手机QQ在群机器人资料卡打开『机器人主动在群聊内发言』，可用 get_group_bot_state 复核"
	return hint
}

// diagnoseGroupProactiveDenied 在群聊主动消息失败（40034105）时补查 bot_state 并输出诊断。
// 由回执函数以 goroutine 调用，避免阻塞回执。
func diagnoseGroupProactiveDenied(apiv2 openapi.OpenAPI, groupID string, err error) {
	if err == nil || apiv2 == nil || groupID == "" || !isProactiveDenied(err) {
		return
	}
	openID := groupID
	if len(groupID) != 32 {
		realGroupID, queryErr := idmap.RetrieveRowByIDv2(groupID)
		if queryErr != nil || realGroupID == "" {
			mylog.Printf("[40034105] 反查 group_openid 失败,使用原值 %s: %v", groupID, queryErr)
		} else {
			openID = realGroupID
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state, queryErr := apiv2.BotInGroupState(ctx, openID)
	mylog.Printf("%s", proactiveDeniedHint(state, queryErr))
}
