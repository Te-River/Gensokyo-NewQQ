package handlers

import (
	"regexp"
	"strconv"
)

// qq_error_codes.go — QQ OpenAPI 错误码 → 中文描述映射
//
// 数据来源（官方文档）：
//   - https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/api-call-guide.html#openapi-错误码
//   - https://bot.q.qq.com/wiki/develop/api-v2/autogen/api/v2_groups_group_openid_messages.post.html#错误码
//   - GET /v2/groups/{group_openid}/bot_state、GET /v2/groups/{group_openid}/info
//   - POST /v2/groups/{group_openid}/files、POST /v2/users/{user_openid}/files、POST /v2/groups/{group_openid}/upload_part_finish
//   - DELETE /v2/groups/{group_openid}/messages/{message_id}
//   - POST https://api.bot.qq.com/app/getAppAccessToken
//   - https://bot.q.qq.com/wiki/develop/api-v2/changelog.html（20261225 优化错误码描述）
//
// 用途：当 QQ API 调用返回错误时，在控制台向开发者输出该错误码对应的
// 中文描述和排查建议，方便定位问题。
//
// 设计原则：
//   1. 映射表集中维护，新增错误码只改本文件
//   2. 非侵入式接入：仅在现有 err != nil 分支追加一行日志，不改变错误处理流程
//   3. 未识别的错误码也会打印（提示"未识别错误码"），方便后续补充映射

// QQErrorCode 描述单个 QQ API 错误码
type QQErrorCode struct {
	Code        int
	Description string // 中文描述
	Suggestion  string // 排查建议
}

// qqErrorCodeRe 匹配 err.Error() 中的 "code":12345 或 "code":12345,
var qqErrorCodeRe = regexp.MustCompile(`"code":(\d+)`)

// qqErrorCodes 官方文档错误码映射表
//
// 键为错误码数值（int），值为描述 + 排查建议。
// 未列入此表的错误码会在 FormatQQError 中以"未识别错误码"提示。
var qqErrorCodes = map[int]QQErrorCode{
	// ===== 群聊消息接口特有错误码 =====
	22006:   {22006, "消息类型与内容不匹配", "请检查msg_type与content是否对应"},
	304004:  {304004, "无权限使用该ARK模板", "请先申请ARK模板权限"},
	304036:  {304036, "无Markdown模板权限", "请先申请Markdown模板权限"},
	304061:  {304061, "消息内容无效", "请检查消息格式是否符合要求"},
	304064:  {304064, "订阅消息未授权", "请先引导用户授权订阅消息"},
	304080:  {304080, "文件信息无效", "请检查文件信息格式是否正确"},
	304103:  {304103, "消息ID已过期，不能回复", "请在收到消息后尽快回复"},
	305007:  {305007, "键盘样式参数错误", "请检查keyboard参数"},
	340069:  {340069, "消息类型无效", "请检查msg_type取值"},
	40034004: {40034004, "富媒体信息转存失败", "请重试"},
	40034005: {40034005, "回复消息msg_id已过期", "请在收到消息后尽快回复"},
	40034006: {40034006, "消息内容违规", "请修改消息内容后重试"},
	40034008: {40034008, "markdown参数有空值", "请确保所有Markdown参数都有值"},
	40034009: {40034009, "markdown参数有换行符", "请移除Markdown参数中的换行符"},
	40034010: {40034010, "模版参数中不能含有markdown语法", "请使用纯文本参数，不要包含Markdown语法"},
	40034011: {40034011, "无效的markdown内容", "请检查Markdown语法是否正确"},
	40034024: {40034024, "请求参数msg_id无效或越权", "请检查msg_id是否正确"},
	40034025: {40034025, "请求参数event_id无效", "请检查event_id是否正确"},
	40034026: {40034026, "请求参数event_id已过期", "请在收到事件后尽快回复"},
	40034027: {40034027, "该事件不支持回复消息", "请确认事件类型是否支持回复"},
	40034029: {40034029, "内联键盘行/列超限", "请减少键盘按钮数量"},
	40034100: {40034100, "主动消息发送超过频控限制", "请降低发送频率或等待配额恢复"},
	40034101: {40034101, "机器人非群成员", "请先将机器人加入群聊"},
	40034105: {40034105, "主动消息发送失败，无权限", "请检查机器人权限设置"},
	40034106: {40034106, "消息不支持该指令类型", "请检查消息指令类型"},
	40034108: {40034108, "指令参数长度超限", "请缩短指令参数"},
	40034109: {40034109, "指令参数解析失败", "请检查指令参数格式"},
	40034122: {40034122, "消息发送失败，召回消息已达区间上限", "撤回操作达到时间区间内的次数上限，请稍后再试，避免频繁撤回"},
	40034124: {40034124, "markdown消息参数错误", "请检查Markdown参数格式"},
	40034127: {40034127, "无markdown模板权限", "请先申请Markdown模板权限"},
	40034128: {40034128, "被动回复时间或次数超限", "请在收到事件后尽快回复"},
	40034142: {40034142, "消息发送失败，@全体成员次数超限", "@全体成员每群每天有限额且发送者需为群管理员，请减少使用或等待次日恢复"},
	40054002: {40054002, "机器人被禁言", "请等待解禁后再发送"},
	40054003: {40054003, "机器人不是群成员", "请先将机器人加入群聊"},
	40054005: {40054005, "消息被去重", "请确保每次请求使用不同的msgseq值"},
	40054007: {40054007, "消息长度超限", "请缩短消息内容"},
	40054010: {40054010, "不允许发送URL", "请移除消息中的URL"},
	40054016: {40054016, "机器人已下线", "请检查机器人状态"},
	50055001: {50055001, "消息发送异常，请稍后重试", "请稍后重试"},
	50055006: {50055006, "ARK消息发送异常，请稍后重试", "请稍后重试"},

	// ===== 流式消息错误码（stream_messages）=====
	40111003: {40111003, "请求错误，参数不能为空", "请检查流式消息请求参数是否为空"},

	// ===== 公共错误码（所有接口通用）=====
	10001: {10001, "UnknownAccount 账号异常", "请检查账号状态"},
	10003: {10003, "UnknownChannel 子频道异常", "请检查子频道ID"},
	// 注意：10004 在不同接口语义不同 —— 此处为频道/Guild 语义；
	// POST https://api.bot.qq.com/app/getAppAccessToken 场景下官方定义为"机器人不存在"
	// （AppID 对应的机器人不存在，请确认 AppID 是否正确），由于环境不同不应覆盖既有语义。
	10004: {10004, "UnknownGuild 频道异常", "请检查频道ID"},
	11251: {11251, "ErrorWrongAppid 参数中的appid错误", "请检查token和appid"},
	11253: {11253, "ErrorCheckAppPrivilegeNotPass 应用无接口访问权限", "该接口仅白名单机器人可用，请联系平台运营申请权限"},
	11254: {11254, "ErrorInterfaceForbidden 应用接口被封禁", "该机器人虽然获得了该接口权限，但是被封禁了"},
	11262: {11262, "ErrorCheckRobot 当前接口不支持使用机器人Bot Token调用", "请使用正确的鉴权方式"},
	11265: {11265, "ErrorRobotHasBaned 机器人已经被封禁", "请检查机器人状态"},
	11281: {11281, "ErrorCheckAdminFailed 检查是否是管理员失败", "系统错误，一般重试一次会好，最多只能重试一次"},
	11282: {11282, "ErrorCheckAdminNotPass 检查是否是管理员未通过", "该接口需要管理员权限，但是用户在添加机器人的时候并未授予该权限，属于逻辑错误，可以提示用户进行授权"},
	12002: {12002, "RequestInvalid 请求体错误", "请检查请求体格式"},
	12003: {12003, "ResponseInvalid 回包错误", "请稍后重试"},
	50006: {50006, "CannotSendEmptyMessage 消息为空", "请确保消息内容非空"},
	50035: {50035, "InvalidFormbody form-data内容异常", "请检查form-data格式"},
	50037: {50037, "带有markdown消息只支持markdown或者keyboard组合", "请检查markdown和keyboard的组合"},
	50041: {50041, "markdown有空值", "请确保所有markdown参数都有值"},
	50042: {50042, "markdown列表长达最大值", "请减少markdown列表长度"},
	50055: {50055, "无效的markdown content", "请检查markdown内容"},
	50056: {50056, "不允许发送markdown content", "请检查markdown权限"},

	// ===== 撤回消息错误码（频道/旧接口）=====
	306001: {306001, "撤回消息参数错误", "请检查撤回消息参数"},
	306002: {306002, "msgid error 消息id错误", "请检查消息ID"},
	306003: {306003, "fail to get message 获取消息错误", "可重试"},
	306004: {306004, "no permission to delete message 没有撤回此消息的权限", "请检查机器人权限"},
	306005: {306005, "retract message error 消息撤回失败", "可重试"},

	// ===== 群聊 v2 撤回消息错误码（DELETE /v2/groups/{group_openid}/messages/{message_id}）=====
	40061001: {40061001, "请求参数无效", "请检查请求参数格式"},
	40062003: {40062003, "无操作权限", "请检查机器人是否有操作权限，机器人是否为群管理员或者发消息的用户是否为普通用户"},
	40064004: {40064004, "已超出消息撤回时限", "消息发送超过2分钟后不可撤回"},
	40064009: {40064009, "消息已被其他成员撤回", "目标消息已不存在，按幂等成功处理"},
	40064010: {40064010, "操作失败，消息已被本机器人撤回", "目标消息已不存在，按幂等成功处理"},
	50065001: {50065001, "消息撤回失败，请稍后重试", "请稍后重试"},

	// ===== 富媒体上传错误码（/v2/groups/{group_openid}/files、/v2/users/{user_openid}/files、upload_part_finish）=====
	10000:    {10000, "不支持的操作", "请检查请求参数"},
	850018:   {850018, "群被禁言或者机器人被禁言", "请检查机器人是否被禁言"},
	850019:   {850019, "不支持的文件格式", "请检查 file_type 是否正确"},
	850026:   {850026, "下载原始文件失败", "请检查 URL 是否可访问或重试"},
	850027:   {850027, "发送数据超时", "请稍后重试"},
	850031:   {850031, "上传文件超过大小限制", "请减小文件大小"},
	40093001: {40093001, "文件上传失败，请重试", "分片转存 BDH 通道异常，请重试"},
	40093002: {40093002, "超过今天发送文件容量上限", "请明天再试或减少文件大小"},

	// ===== 获取访问凭证错误码（app/getAppAccessToken）=====
	// 业务错误码经响应体 code 字段返回，此场景 HTTP 状态码仍为 200。
	// 注：10004 在本接口中表示"机器人不存在"，与"公共错误码"中的频道语义冲突，
	// 为避免 map 重复 key，沿用公共错误码区的 10004 条目（见上方注释）。
	100001: {100001, "Too many requests", "请求过于频繁，请降低调用频率后重试"},
	100007: {100007, "appid invalid", "AppID 无效，或机器人状态不正常（被封禁或已删除），请检查 AppID 是否正确以及机器人状态"},
	100016: {100016, "invalid appid or secret", "AppID 或 ClientSecret 不正确，请检查传入的 appId 和 clientSecret 是否与开放平台管理端一致"},

	// ===== 发消息错误（1000000~2999999）=====
	1100100: {1100100, "安全打击：消息被限频", "请降低发送频率"},
	1100101: {1100101, "安全打击：内容涉及敏感，请返回修改", "请修改消息内容"},
	1100102: {1100102, "安全打击：抱歉，暂未获得新功能体验资格", "请向平台申请资格"},
	1100103: {1100103, "安全打击", "请检查消息内容"},
	1100104: {1100104, "安全打击：该群已失效或当前群已不存在", "请检查群状态"},
	1100300: {1100300, "系统内部错误", "请稍后重试"},
	1100301: {1100301, "调用方不是群成员", "请先将机器人加入群聊"},
	1100302: {1100302, "获取指定频道名称失败", "请检查频道ID"},
	1100303: {1100303, "主页频道非管理员不允许发消息", "请检查管理员权限"},
	1100304: {1100304, "@次数鉴权失败", "请检查@次数限制"},
	1100305: {1100305, "TinyId 转换 Uin 失败", "请检查用户ID"},
	1100306: {1100306, "非私有频道成员", "请检查频道成员权限"},
	1100307: {1100307, "非白名单应用子频道", "请向平台申请白名单"},
	1100308: {1100308, "触发频道内限频", "请降低发送频率"},
	1100499: {1100499, "其他错误", "请联系平台客服"},
}

// ExtractQQErrorCode 从 err.Error() 中提取 QQ API 错误码
//
// 匹配模式："code":12345 或 "code":12345,
// 返回 0 表示未找到错误码。
//
// 示例输入：`PostGroupMessage failed: {"code":22009,"message":"频控"}`
// 返回：22009
func ExtractQQErrorCode(errMsg string) int {
	if errMsg == "" {
		return 0
	}
	m := qqErrorCodeRe.FindStringSubmatch(errMsg)
	if len(m) < 2 {
		return 0
	}
	code, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return code
}

// FormatQQError 将错误格式化为开发者可读的提示
//
// 输出格式：
//   已识别：[QQ API 错误码 xxxxx] 描述。排查建议：xxx
//   未识别：[QQ API 错误码 xxxxx] 未识别错误码，请查阅官方文档
//   无错误码：[QQ API] 未检测到错误码，原始错误：xxx
//
// 用法：
//   if err != nil {
//       mylog.Printf("发送失败: %v", err)
//       mylog.Printf("%s", FormatQQError(err))  // 追加这一行
//   }
func FormatQQError(err error) string {
	if err == nil {
		return ""
	}
	errMsg := err.Error()
	code := ExtractQQErrorCode(errMsg)
	if code == 0 {
		return "[QQ API] 未检测到错误码，原始错误：" + errMsg
	}
	ec, ok := qqErrorCodes[code]
	if !ok {
		return "[QQ API 错误码 " + strconv.Itoa(code) + "] 未识别错误码，请查阅官方文档：https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/api-call-guide.html#openapi-错误码"
	}
	return "[QQ API 错误码 " + strconv.Itoa(code) + "] " + ec.Description + "。排查建议：" + ec.Suggestion
}

// retractIdempotentCodes 撤回时「目标已不在」的错误码：语义为已被撤回，按幂等成功处理
var retractIdempotentCodes = map[int]bool{
	40064009: true, // 被其他成员撤回
	40064010: true, // 已被本机器人撤回
}

// isRetractIdempotentSuccess 判断撤回错误是否为「目标已不在」（40064009/40064010）。
// 业务码经响应体 code 字段返回（HTTP 200 时 err=nil 不进此分支；非 2xx 时
// errs.New 携带响应体，ExtractQQErrorCode 从中提取业务码）。
func isRetractIdempotentSuccess(err error) bool {
	if err == nil {
		return false
	}
	return retractIdempotentCodes[ExtractQQErrorCode(err.Error())]
}
