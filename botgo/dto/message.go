package dto

// Message 消息结构体定义
type Message struct {
	// 消息ID
	ID string `json:"id"`
	// 子频道ID
	ChannelID string `json:"channel_id"`
	// 频道ID
	GuildID string `json:"guild_id"`
	// 群ID
	GroupID string `json:"group_id"`
	// 跨应用群标识（官方 2026-11-16 群事件新增）
	UnionGroupOpenID string `json:"union_group_openid,omitempty"`

	// 内容
	Content string `json:"content"`
	// 发送时间
	Timestamp Timestamp `json:"timestamp"`
	// 消息编辑时间
	EditedTimestamp Timestamp `json:"edited_timestamp"`
	// 是否@all
	MentionEveryone bool `json:"mention_everyone"`
	// 消息发送方
	Author *User `json:"author"`
	// 附件
	Attachments []*MessageAttachment `json:"attachments"`
	// 结构化消息-embeds
	Embeds []*Embed `json:"embeds"`
	// 消息中的提醒信息(@)列表（官方 2026-12-11 起改为 GroupMentionsUser）
	Mentions []GroupMentionsUser `json:"mentions"`
	// ark 消息
	Ark *Ark `json:"ark"`
	// 引用的消息
	MessageReference *MessageReference `json:"message_reference,omitempty"`
	// 消息场景上下文（含 ext 里的 msg_idx/ref_msg_idx/auth_token）
	MessageScene *MessageScene `json:"message_scene,omitempty"`
	// 消息内容类型：0=普通文本 3=结构化卡片 101=并行消息 102=聊天记录 103=引用消息
	MessageType int `json:"message_type,omitempty"`
	// 结构化卡片消息数据（message_type=3 时有值）
	ArkData *ARKData `json:"ark_data,omitempty"`
	// 嵌套消息元素列表（引用消息等，递归结构）
	MsgElements []*MsgElement `json:"msg_elements,omitempty"`
	//返回的ret 超过主动限制会返回22009
	Ret int `json:"ret,omitempty"`
}

// GroupMentionsUser 群消息 @ 列表项（官方 2026-12-11 新增结构，替代 mentions 中的 User）
type GroupMentionsUser struct {
	ID             string `json:"id"` // OpenID
	Username       string `json:"username"`
	Bot            bool   `json:"bot"`
	MemberOpenID   string `json:"member_openid"`
	MemberRole     string `json:"member_role"` // member / admin / owner
	IsYou          bool   `json:"is_you"`      // 是否 @ 当前机器人
	Scope          string `json:"scope"`       // all=@全体 / single=指定成员
	MemberNickname string `json:"member_nickname"`
}

// MessageScene 消息场景上下文
type MessageScene struct {
	Source string   `json:"source"` // 场景来源。default=默认聊天窗口
	Ext    []string `json:"ext"`    // 扩展数据列表，key=value 格式: msg_idx=消息索引 ref_msg_idx=引用的消息索引 auth_token=鉴权令牌
}

// Forum 消息结构体定义
type Forum struct {
	// 消息ID
	TaskId string `json:"task_id"`
	// 发送时间 秒级时间戳
	CreateTime string `json:"create_time"`
}

// GroupAddBotEvent 表示群添加机器人事件的数据结构
type GroupAddBotEvent struct {
	ID             string      `json:"id"`
	EventID        string      `json:"event_id"`
	GroupOpenID    string      `json:"group_openid"`
	OpMemberOpenID string      `json:"op_member_openid"`
	Timestamp      interface{} `json:"timestamp"`
	// 跨应用群标识（官方 2026-11-16 群事件新增）
	UnionGroupOpenID string `json:"union_group_openid,omitempty"`
}

// GroupMemberEvent 表示群成员变动事件的数据结构（GROUP_MEMBER_ADD / GROUP_MEMBER_REMOVE）
type GroupMemberEvent struct {
	ID           string      `json:"id"`
	EventID      string      `json:"event_id"`
	GroupOpenID  string      `json:"group_openid"`
	MemberOpenID string      `json:"member_openid"`
	Timestamp    interface{} `json:"timestamp"`
	// 跨应用群标识（官方 2026-11-16 群事件新增）
	UnionGroupOpenID string `json:"union_group_openid,omitempty"`
}

type GroupMsgRejectEvent struct {
	EventID        string      `json:"event_id"`
	GroupOpenID    string      `json:"group_openid"`
	OpMemberOpenID string      `json:"op_member_openid"`
	Timestamp      interface{} `json:"timestamp"`
}

type GroupMsgReceiveEvent struct {
	EventID        string      `json:"event_id"`
	GroupOpenID    string      `json:"group_openid"`
	OpMemberOpenID string      `json:"op_member_openid"`
	Timestamp      interface{} `json:"timestamp"`
}

// GroupBotRecvScopeChangeEvent GROUP_BOT_RECV_SCOPE_CHANGE 事件数据（官方 2026-12-11 新增，
// 替代已下线的 GROUP_MSG_RECEIVE/GROUP_MSG_REJECT；方向由前后 recv_msg_setting 值表达）
type GroupBotRecvScopeChangeEvent struct {
	EventID                string      `json:"event_id"`
	GroupOpenID            string      `json:"group_openid"`
	BotOpenID              string      `json:"bot_openid"`
	OpMemberOpenID         string      `json:"op_member_openid"`
	RecvMsgSetting         string      `json:"recv_msg_setting"` // all / only_mention / mention_and_context
	PreviousRecvMsgSetting string      `json:"previous_recv_msg_setting"`
	Timestamp              interface{} `json:"timestamp"`
}

// GroupBotProactiveMsgChangeEvent GROUP_BOT_PROACTIVE_MSG_CHANGE 事件数据（官方 2026-12-11 新增）
type GroupBotProactiveMsgChangeEvent struct {
	EventID                   string      `json:"event_id"`
	GroupOpenID               string      `json:"group_openid"`
	BotOpenID                 string      `json:"bot_openid"`
	OpMemberOpenID            string      `json:"op_member_openid"`
	AllowProactiveMsg         bool        `json:"allow_proactive_msg"`
	PreviousAllowProactiveMsg bool        `json:"previous_allow_proactive_msg"`
	Timestamp                 interface{} `json:"timestamp"`
}

// GroupMemberRoleChangeEvent GROUP_MEMBER_ROLE_CHANGE 事件数据（官方 2026-12-11 新增）
type GroupMemberRoleChangeEvent struct {
	EventID            string            `json:"event_id"`
	GroupOpenID        string            `json:"group_openid"`
	MemberOpenID       string            `json:"member_openid"`
	OpMemberOpenID     string            `json:"op_member_openid"`
	MemberRole         string            `json:"member_role"` // member / admin / owner
	PreviousMemberRole string            `json:"previous_member_role"`
	AdminPermissions   []AdminPermission `json:"admin_permissions"`
	Timestamp          interface{}       `json:"timestamp"`
}

// GroupBotPermissionChangeEvent GROUP_BOT_PERMISSION_CHANGE 事件数据（官方 2026-12-11 新增）
type GroupBotPermissionChangeEvent struct {
	EventID        string                `json:"event_id"`
	GroupOpenID    string                `json:"group_openid"`
	BotOpenID      string                `json:"bot_openid"`
	OpMemberOpenID string                `json:"op_member_openid"`
	Changes        []BotPermissionChange `json:"changes"`
	Timestamp      interface{}           `json:"timestamp"`
}

// AdminPermission 群管理员权限项（GROUP_MEMBER_ROLE_CHANGE / bot_state 的 admin_permissions，
// 固定 3 项：remove_member / recall_others_message / at_all_members）
type AdminPermission struct {
	Permission      string `json:"permission"`
	GroupAuthorized bool   `json:"group_authorized"` // 群主授权状态
}

// BotPermissionChange 机器人管理员权限变更项（GROUP_BOT_PERMISSION_CHANGE 的 changes）
type BotPermissionChange struct {
	Permission string `json:"permission"` // remove_member / recall_others_message / at_all_members
	Enabled    bool   `json:"enabled"`
}

// WSFriendAddData 机器人被用户添加 (FRIEND_ADD)
type WSFriendAddData struct {
	EventID    string `json:"event_id,omitempty"` // 来自外层 Payload，解析时注入
	OpenID     string `json:"openid"`             // 用户 openid
	Timestamp  uint64 `json:"timestamp"`          // 添加时间戳
	Scene      int    `json:"scene"`              // [新增] 加好友场景值，详见定义
	SceneParam string `json:"scene_param"`        // [新增] 开发者自定义的回调数据（callbackData）
	// 分享链接短 code（通过分享链接添加好友时返回）
	ShortCode string `json:"short_code"`
	// 添加好友的作者信息
	Author *FriendAuthor `json:"author"`
}

// FriendAuthor FRIEND_ADD 事件作者信息
type FriendAuthor struct {
	UnionOpenID string `json:"union_openid"` // 用户统一 OpenID（跨应用标识）
}

// WSFriendDelData 机器人被用户删除 (FRIEND_DEL)
type WSFriendDelData struct {
	EventID   string `json:"event_id,omitempty"`
	OpenID    string `json:"openid"`    // 用户openid
	Timestamp uint64 `json:"timestamp"` // 删除时间戳
}

// WSC2CMsgRejectData 用户关闭机器人C2C消息推送 (C2C_MSG_REJECT)
type WSC2CMsgRejectData struct {
	EventID   string `json:"event_id,omitempty"`
	OpenID    string `json:"openid"`    // 用户 openid
	Timestamp uint64 `json:"timestamp"` // 操作时间戳
}

// WSC2CMsgReceiveData 用户开启机器人C2C消息推送 (C2C_MSG_RECEIVE)
type WSC2CMsgReceiveData struct {
	EventID   string `json:"event_id,omitempty"`
	OpenID    string `json:"openid"`    // 用户 openid
	Timestamp uint64 `json:"timestamp"` // 操作时间戳
}

type MediaResponse struct {
	//UUID
	FileUUID string `json:"file_uuid"`
	//file_info
	FileInfo string `json:"file_info"`
	TTL      int    `json:"ttl"`
	// 发送消息的唯一 ID，仅 srv_send_msg=true 时返回
	ID string `json:"id,omitempty"`
	// 文件下载链接（COS 预签名 GET URL），仅分片上传合并且 file_type 为图片/视频/语音时返回
	RawURL string `json:"raw_url,omitempty"`
	//返回的ret 超过主动限制会返回22009
	Ret int `json:"ret,omitempty"`
}

//群信息结构
type GroupMessageResponse struct {
	MediaResponse *MediaResponse
	Message       *Message
}

// C2CMessageResponse 用于包装 C2C 消息的响应
type C2CMessageResponse struct {
	Message       *Message       `json:"message,omitempty"`
	MediaResponse *MediaResponse `json:"media_response,omitempty"`
}

// Embed 结构
type Embed struct {
	Title       string                `json:"title,omitempty"`
	Description string                `json:"description,omitempty"`
	Prompt      string                `json:"prompt"` // 消息弹窗内容，消息列表摘要
	Thumbnail   MessageEmbedThumbnail `json:"thumbnail,omitempty"`
	Fields      []*EmbedField         `json:"fields,omitempty"`
}

// MessageEmbedThumbnail embed 消息的缩略图对象
type MessageEmbedThumbnail struct {
	URL string `json:"url"`
}

// EmbedField Embed字段描述
type EmbedField struct {
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

// MessageAttachment 附件定义
type MessageAttachment struct {
	URL         string `json:"url,omitempty"`
	FileName    string `json:"filename,omitempty"`
	Height      int    `json:"height,omitempty"`
	Size        int    `json:"size,omitempty"`
	Width       int    `json:"width,omitempty"`
	ContentType string `json:"content_type,omitempty"` // voice:语音, image/xxx: 图片 video/xxx: 视频
	// 语音消息 SILK 等转换后的 WAV 文件 URL
	VoiceWavURL string `json:"voice_wav_url,omitempty"`
	// 语音消息 ASR 参考结果
	ASRReferText string `json:"asr_refer_text,omitempty"`
}

// ARKData 结构化卡片消息数据（message_type=3 时有值）
type ARKData struct {
	// 卡片消息中的用户操作提示文本
	Prompt string `json:"prompt,omitempty"`
	// 卡片消息类型标识：tuwen/feed/miniapp/map/contact_card/video_share/music_together/picture
	ARKType string `json:"ark_type,omitempty"`
	// 卡片消息类型的中文名称，如"图文 H5"、"小程序"、"图文卡片"
	ARKName string `json:"ark_name,omitempty"`
	// 卡片消息字段，常见键名: tag/tags/title/desc/jump_url/preview/source/source_logo/tag_icon/nickname/avatar/address
	Fields map[string]interface{} `json:"fields,omitempty"`
}

// MsgElement 嵌套消息元素（msg_elements，递归结构）
type MsgElement struct {
	// 消息元素在列表中的引用消息索引
	MsgIdx string `json:"msg_idx,omitempty"`
	// 该元素对应的消息发送者
	Author *User `json:"author,omitempty"`
	// 消息内容类型：0=普通文本 3=结构化卡片 101=并行消息 102=聊天记录 103=引用消息
	MessageType int `json:"message_type,omitempty"`
	// 消息正文内容
	Content string `json:"content,omitempty"`
	// 该元素携带的附件
	Attachments []*MessageAttachment `json:"attachments,omitempty"`
	// 结构化卡片消息数据（message_type=3 时有值）
	ARKData *ARKData `json:"ark_data,omitempty"`
	// 嵌套消息元素列表（递归结构）
	MsgElements []*MsgElement `json:"msg_elements,omitempty"`
}

// MessageReactionUsers 消息表情表态用户列表
type MessageReactionUsers struct {
	Users  []*User `json:"users,omitempty"`
	Cookie string  `json:"cookie,omitempty"`
	IsEnd  bool    `json:"is_end,omitempty"`
}

// 在 dto 包中新增 (例如 dto/user.go 或 dto/message.go)

// GenerateURLLinkToCreate 获取机器人资料页分享链接请求结构
type GenerateURLLinkToCreate struct {
	// 官方字段名为 callback_data（20260916 changelog 修正）：添加好友时会回传该参数给到开发者，最大 32 字符
	CallbackData string `json:"callback_data,omitempty"`
}

// GenerateURLLink 获取机器人资料页分享链接响应结构
type GenerateURLLink struct {
	// 生成的分享链接
	URL string `json:"url"`
}
