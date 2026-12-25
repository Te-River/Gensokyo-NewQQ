// 处理收到的回调事件
package Processor

import (
	"strconv"
	"strings"

	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
)

// ProcessGroupBotPermissionChange 处理 GROUP_BOT_PERMISSION_CHANGE 事件（官方 2026-12-11 新增，
// 机器人管理员权限 remove_member/recall_others_message/at_all_members 变更）。
// 业务最小实现：仅观测日志。现有 OneBot 事件无对应形态，不新造事件形态。
func (p *Processors) ProcessGroupBotPermissionChange(data *dto.GroupBotPermissionChangeEvent) error {
	changes := make([]string, 0, len(data.Changes))
	for _, c := range data.Changes {
		changes = append(changes, c.Permission+"="+strconv.FormatBool(c.Enabled))
	}
	mylog.Printf("[观测] GROUP_BOT_PERMISSION_CHANGE: group=%s bot=%s op=%s changes=[%s] event_id=%s",
		data.GroupOpenID, data.BotOpenID, data.OpMemberOpenID,
		strings.Join(changes, ","), data.EventID)
	return nil
}
