// 处理收到的回调事件
package Processor

import (
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
)

// ProcessGroupBotProactiveMsgChange 处理 GROUP_BOT_PROACTIVE_MSG_CHANGE 事件（官方 2026-12-11 新增，
// 群主动消息开关变更）。
// 业务最小实现：仅观测日志。现有 OneBot 事件无对应形态，不新造事件形态；
// 该事件与 40034105 主动消息诊断（handlers/group_proactive_diagnose.go）语义相关，联动留待后续评估。
func (p *Processors) ProcessGroupBotProactiveMsgChange(data *dto.GroupBotProactiveMsgChangeEvent) error {
	mylog.Printf("[观测] GROUP_BOT_PROACTIVE_MSG_CHANGE: group=%s bot=%s op=%s allow_proactive_msg %v->%v event_id=%s",
		data.GroupOpenID, data.BotOpenID, data.OpMemberOpenID,
		data.PreviousAllowProactiveMsg, data.AllowProactiveMsg, data.EventID)
	return nil
}
