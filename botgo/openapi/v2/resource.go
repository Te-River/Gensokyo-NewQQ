package v2

import (
	"fmt"
)

const domain = "api.bot.qq.com"
const sandBoxDomain = "api.bot.qq.com" // 官方 api-call-guide 已统一为 api.bot.qq.com,不再单列 sandbox 域名

// PublicAPIEndpoint 对外暴露的 API 域名,直接引用 domain 保证两处永不失同步;
// 供主程序启动日志输出,便于用户确认当前构建使用的是新域名还是旧版固定 Token+旧域名构建
const PublicAPIEndpoint = domain

const scheme = "https"

type uri string

// 目前提供的接口的 uri
const (
	guildURI            uri = "/guilds/{guild_id}"
	guildMembersURI     uri = "/guilds/{guild_id}/members"
	guildMemberURI      uri = "/guilds/{guild_id}/members/{user_id}"
	guildRoleMemberURI  uri = "/guilds/{guild_id}/roles/{role_id}/members"
	guildMuteURI        uri = "/guilds/{guild_id}/mute"                   // 频道禁言
	guildMembersMuteURI uri = "/guilds/{guild_id}/members/{user_id}/mute" // 频道指定成员禁言

	channelsURI uri = "/guilds/{guild_id}/channels"
	channelURI  uri = "/channels/{channel_id}"

	channelPermissionsURI      uri = "/channels/{channel_id}/members/{user_id}/permissions"
	channelRolesPermissionsURI uri = "/channels/{channel_id}/roles/{role_id}/permissions"

	messagesURI       uri = "/channels/{channel_id}/messages"
	fourmMessagesURI  uri = "/channels/{channel_id}/threads"
	groupMessagesURI  uri = "/v2/groups/{group_id}/messages"
	groupRichMediaURI uri = "/v2/groups/{group_id}/files"

	// [新增] 群聊管理接口
	groupInfoURI            uri = "/v2/groups/{group_id}/info"
	groupBotStateURI        uri = "/v2/groups/{group_id}/bot_state"
	groupJoinRequestListURI uri = "/v2/groups/{group_id}/join_request_list"
	groupApprovalJoinReqURI uri = "/v2/groups/{group_id}/approval_join_request/{member_openid}"
	groupRestrictChatURI    uri = "/v2/groups/{group_id}/restrict_chat_setting"

	// [新增] 入群自动审批策略接口
	groupJoinApprovalStrategyURI      uri = "/v2/groups/join_approval_strategy"
	groupJoinApprovalStrategyItemURI  uri = "/v2/groups/join_approval_strategy/{strategy_id}"
	groupJoinApprovalStrategyExecURI  uri = "/v2/groups/join_approval_strategy/{strategy_id}/execute"
	groupJoinApprovalStrategyWhiteURI uri = "/v2/groups/join_approval_strategy/{strategy_id}/whitelist_users"

	// [新增] 群成员管理接口
	groupMembersURI            uri = "/v2/groups/{group_id}/members"
	groupMemberInfoURI         uri = "/v2/groups/{group_id}/members/{member_openid}"
	groupBatchRemoveMembersURI uri = "/v2/groups/{group_id}/batch_remove_members"
	groupMemberBlacklistURI    uri = "/v2/groups/{group_id}/member_blacklist"

	// [新增] 群公告接口（官方 2026-12-11 新增）
	groupAnnouncesURI uri = "/v2/groups/{group_id}/announces"

	// [新增] 自定义菜单接口
	menuURI uri = "/v2/menu"

	// [新增] 指令面板接口
	panelsURI      uri = "/v2/panels"
	panelURI       uri = "/v2/panels/{panel_id}"
	panelTargetURI uri = "/v2/panels/{panel_id}/target"

	c2cMessagesURI  uri = "/v2/users/{user_id}/messages"
	c2cRichMediaURI uri = "/v2/users/{user_id}/files"

	c2cStreamMessagesURI uri = "/v2/users/{user_id}/stream_messages"

	c2cUploadPrepareURI    uri = "/v2/users/{user_id}/upload_prepare"
	c2cUploadPartFinishURI uri = "/v2/users/{user_id}/upload_part_finish"

	groupUploadPrepareURI    uri = "/v2/groups/{group_id}/upload_prepare"
	groupUploadPartFinishURI uri = "/v2/groups/{group_id}/upload_part_finish"

	messageURI       uri = "/channels/{channel_id}/messages/{message_id}"
	groupMessagesURL uri = "/v2/groups/{group_id}/messages/{message_id}"

	// [新增] 获取机器人资料页分享链接
	generateURLLinkURI uri = "/v2/generate_url_link"

	userMeURI       uri = "/users/@me"
	userMeGuildsURI uri = "/users/@me/guilds"
	userMeDMURI     uri = "/users/@me/dms"

	// [新增] 用户基本信息（2026-11-16 官方新增）
	userInfoURI uri = "/v2/users/{user_id}/info"

	gatewayURI    uri = "/gateway" // nolint
	gatewayBotURI uri = "/gateway/bot"

	audioControlURI uri = "/channels/{channel_id}/audio"
	micURI          uri = "/channels/{channel_id}/mic"

	rolesURI uri = "/guilds/{guild_id}/roles"
	roleURI  uri = "/guilds/{guild_id}/roles/{role_id}"

	memberRoleURI uri = "/guilds/{guild_id}/members/{user_id}/roles/{role_id}"

	dmsURI        uri = "/dms/{guild_id}/messages"
	dmsMessageURI uri = "/dms/{guild_id}/messages/{message_id}"
	c2cMessageURI uri = "/v2/users/{user_id}/messages/{message_id}"

	channelAnnouncesURI = "/channels/{channel_id}/announces"
	channelAnnounceURI  = "/channels/{channel_id}/announces/{message_id}"

	guildAnnouncesURI = "/guilds/{guild_id}/announces"
	guildAnnounceURI  = "/guilds/{guild_id}/announces/{message_id}"

	schedulesURI uri = "/channels/{channel_id}/schedules"
	scheduleURI  uri = "/channels/{channel_id}/schedules/{schedule_id}"

	apiPermissionURI       uri = "/guilds/{guild_id}/api_permission"
	apiPermissionDemandURI uri = "/guilds/{guild_id}/api_permission/demand"

	pinsURI = "/channels/{channel_id}/pins"
	pinURI  = "/channels/{channel_id}/pins/{message_id}"

	messageReactionURI uri = "/channels/{channel_id}/messages/{message_id}/reactions/{emoji_type}/{emoji_id}"

	interactionsURI = "/interactions/{interaction_id}"

	httpSessionsURI uri = "/gateway/webhook/sessions"
	httpSessionURI  uri = "/gateway/webhook/sessions/{session_id}"

	messageSettingURI uri = "/guilds/{guild_id}/message/setting"

	voiceChannelMembersURI uri = "/channels/{channel_id}/voice/members"

	settingGuideURI   uri = "/channels/{channel_id}/settingguide"
	dmSettingGuideURI uri = "/dms/{guild_id}/settingguide"
)

// getURL 获取接口地址，会处理沙箱环境判断
func (o *openAPIv2) getURL(endpoint uri) string {
	d := domain
	if o.sandbox {
		d = sandBoxDomain
	}
	return fmt.Sprintf("%s://%s%s", scheme, d, endpoint)
}
