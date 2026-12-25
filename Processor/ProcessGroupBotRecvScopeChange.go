// 处理收到的回调事件
package Processor

import (
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
)

// ProcessGroupBotRecvScopeChange 处理 GROUP_BOT_RECV_SCOPE_CHANGE 事件（官方 2026-12-11 新增，
// 替代已下线的 GROUP_MSG_RECEIVE/GROUP_MSG_REJECT；服务端实际停推旧事件的切换日未公布）。
// 迁移映射：旧「开/关」二分方向由前后 recv_msg_setting 值表达——RecvMsgSetting 为空按旧
// 「关闭」方向复用 ProcessGroupMsgReject，非空按旧「开启」方向复用 ProcessGroupMsgRecive，
// 保持现有 OneBot 上报形态不变；完整变更转场记入观测日志。
func (p *Processors) ProcessGroupBotRecvScopeChange(data *dto.GroupBotRecvScopeChangeEvent) error {
	mylog.Printf("[观测] GROUP_BOT_RECV_SCOPE_CHANGE: group=%s bot=%s op=%s setting %q->%q event_id=%s",
		data.GroupOpenID, data.BotOpenID, data.OpMemberOpenID,
		data.PreviousRecvMsgSetting, data.RecvMsgSetting, data.EventID)
	if data.GroupOpenID == "" {
		return nil
	}
	if data.RecvMsgSetting == "" {
		return p.ProcessGroupMsgReject(&dto.GroupMsgRejectEvent{
			EventID:        data.EventID,
			GroupOpenID:    data.GroupOpenID,
			OpMemberOpenID: data.OpMemberOpenID,
			Timestamp:      data.Timestamp,
		})
	}
	return p.ProcessGroupMsgRecive(&dto.GroupMsgReceiveEvent{
		EventID:        data.EventID,
		GroupOpenID:    data.GroupOpenID,
		OpMemberOpenID: data.OpMemberOpenID,
		Timestamp:      data.Timestamp,
	})
}
