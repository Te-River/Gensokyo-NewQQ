// 处理收到的回调事件
package Processor

import (
	"strconv"
	"strings"

	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
)

// ProcessGroupMemberRoleChange 处理 GROUP_MEMBER_ROLE_CHANGE 事件（官方 2026-12-11 新增，
// 群成员角色 member/admin/owner 变更）。
// 业务最小实现：仅观测日志。现有 OneBot 事件无对应形态，不新造事件形态；
// member_openid 为被变更成员（非 bot），角色转场与管理员权限快照记入日志。
func (p *Processors) ProcessGroupMemberRoleChange(data *dto.GroupMemberRoleChangeEvent) error {
	perms := make([]string, 0, len(data.AdminPermissions))
	for _, ap := range data.AdminPermissions {
		perms = append(perms, ap.Permission+"="+strconv.FormatBool(ap.GroupAuthorized))
	}
	mylog.Printf("[观测] GROUP_MEMBER_ROLE_CHANGE: group=%s member=%s op=%s role %s->%s admin_permissions=[%s] event_id=%s",
		data.GroupOpenID, data.MemberOpenID, data.OpMemberOpenID,
		data.PreviousMemberRole, data.MemberRole, strings.Join(perms, ","), data.EventID)
	return nil
}
