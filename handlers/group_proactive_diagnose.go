package handlers

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

const proactiveDiagTTL = 10 * time.Second

var (
	proactiveDiagMu   sync.Mutex
	proactiveDiagLast = make(map[string]time.Time)
)

// shouldDiagnose 按群做 10 秒 TTL 去重，避免同一 action 多段失败重复查询 bot_state；
// 顺带清理超过 1 分钟的旧条目，防止 map 无限增长。
func shouldDiagnose(groupID string, now time.Time) bool {
	proactiveDiagMu.Lock()
	defer proactiveDiagMu.Unlock()
	if last, ok := proactiveDiagLast[groupID]; ok && now.Sub(last) < proactiveDiagTTL {
		return false
	}
	proactiveDiagLast[groupID] = now
	for id, seen := range proactiveDiagLast {
		if now.Sub(seen) > time.Minute {
			delete(proactiveDiagLast, id)
		}
	}
	return true
}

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
		return hint
	}
	if state != nil && state.AllowProactiveMsg {
		return hint + "。群内主动开关已开，属平台侧问题：带 trace_id 联系 QQ 官方排查"
	}
	return hint + "。群主需用最新版手机QQ在群机器人资料卡打开『机器人主动在群聊内发言』，可用 get_group_bot_state 复核"
}

// diagnoseGroupProactiveDenied 在群聊主动消息失败（40034105）时补查 bot_state 并输出诊断。
// 由回执函数以 goroutine 调用，避免阻塞回执。
func diagnoseGroupProactiveDenied(apiv2 openapi.OpenAPI, groupID string, err error) {
	if err == nil || apiv2 == nil || groupID == "" || !isProactiveDenied(err) {
		return
	}
	openID, resolveErr := resolveGroupOpenID(groupID)
	if resolveErr != nil {
		mylog.Printf("[40034105] %v，跳过 bot_state 查询", resolveErr)
		return
	}
	if !shouldDiagnose(groupID, time.Now()) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state, queryErr := apiv2.BotInGroupState(ctx, openID)
	mylog.Printf("%s", proactiveDeniedHint(state, queryErr))
}
