package handlers

import (
	"context"
	"encoding/base64"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// ---------- 包级正则表达式（避免重复编译） ----------

// record 码的 URL 捕获排除尾随参数：入站 messageEventCQText 会为语音附件追加
// ",asr=<转义值>"（值内 , 与 ] 已转义为 &#44; / &#93;），插件把入站原文回灌
// 出站时，URL 必须到 ,asr= 为止。只以已知参数名 asr 作切分点（而非任意逗号），
// 因此 URL 自身含逗号（如 https://x/a,b.wav）仍完整落入捕获组。
var (
	httpUrlImagePattern  = regexp.MustCompile(`\[CQ:image,file=http://(.+?)\]`)
	httpsUrlImagePattern = regexp.MustCompile(`\[CQ:image,file=https://(.+?)\]`)
	base64ImagePattern   = regexp.MustCompile(`\[CQ:image,file=base64://(.+?)\]`)
	base64RecordPattern  = regexp.MustCompile(`\[CQ:record,file=base64://(.+?)(?:,asr=[^\]]*)?\]`)
	httpUrlRecordPattern = regexp.MustCompile(`\[CQ:record,file=http://(.+?)(?:,asr=[^\]]*)?\]`)
	httpsUrlRecordPattern = regexp.MustCompile(`\[CQ:record,file=https://(.+?)(?:,asr=[^\]]*)?\]`)
	httpUrlVideoPattern  = regexp.MustCompile(`\[CQ:video,file=http://(.+?)\]`)
	httpsUrlVideoPattern = regexp.MustCompile(`\[CQ:video,file=https://(.+?)\]`)
	base64VideoPattern   = regexp.MustCompile(`\[CQ:video,file=base64://(.+?)\]`)
	mdPattern            = regexp.MustCompile(`\[CQ:markdown,data=base64://(.+?)\]`)
	mdJSONPattern        = regexp.MustCompile(`\[CQ:markdown,data=(\{.*\})\]`)
	qqMusicPattern       = regexp.MustCompile(`\[CQ:music,type=qq,id=(\d+)\]`)
	cardPattern          = regexp.MustCompile(`\[CQ:card[^\]]*\]`)
	inputNotifyPattern   = regexp.MustCompile(`\[CQ:input_notify,type=(\d+)(?:,second=(\d+))?\]`)
	streamPattern        = regexp.MustCompile(`\[CQ:stream,type:(\w+),qq:(\d+)\]`)
	keyboardPattern      = regexp.MustCompile(`\[CQ:keyboard,data=base64://(.+?)\]`)
	keyboardJSONPattern  = regexp.MustCompile(`\[CQ:keyboard,data=(\{.*\})\]`)
	replyRe              = regexp.MustCompile(`\[CQ:reply,id=(\d+)\]`)
	wakeupPattern        = regexp.MustCompile(`\[CQ:wakeup,userid=([^\]]+)\]`)
	localImagePattern    *regexp.Regexp
	localRecordPattern   *regexp.Regexp
	localVideoPattern    *regexp.Regexp
	compilePatternsOnce  sync.Once
)

// initPlatformPatterns 初始化平台相关的正则表达式（Windows vs Unix 路径前缀差异）
func initPlatformPatterns() {
	if runtime.GOOS == "windows" {
		localImagePattern = regexp.MustCompile(`\[CQ:image,file=file:///([^\]]+?)\]`)
		localRecordPattern = regexp.MustCompile(`\[CQ:record,file=file:///([^\]]+?)(?:,asr=[^\]]*)?\]`)
		localVideoPattern = regexp.MustCompile(`\[CQ:video,file=file:///([^\]]+?)\]`)
	} else {
		localImagePattern = regexp.MustCompile(`\[CQ:image,file=file://([^\]]+?)\]`)
		localRecordPattern = regexp.MustCompile(`\[CQ:record,file=file://([^\]]+?)(?:,asr=[^\]]*)?\]`)
		localVideoPattern = regexp.MustCompile(`\[CQ:video,file=file://([^\]]+?)\]`)
	}
}

// ProcessCQFile 解析 [CQ:file,file=xxx,file_name=yyy] 并移除
// file_name 为可选参数，不填时由后续处理自动从路径/URL 提取文件名
func ProcessCQFile(text string, foundItems map[string][]string) string {
	re := regexp.MustCompile(`\[CQ:file,([^\]]*)\]`)
	text = re.ReplaceAllStringFunc(text, func(match string) string {
		inner := match[len("[CQ:file,") : len(match)-1]
		var filePath, fileName string
		for _, part := range strings.Split(inner, ",") {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) == 2 {
				switch strings.TrimSpace(kv[0]) {
				case "file":
					filePath = strings.TrimSpace(kv[1])
				case "file_name":
					fileName = strings.TrimSpace(kv[1])
				}
			}
		}
		if filePath == "" {
			return match
		}
		// 根据 file 前缀确定类型
		var itemKey, cleanValue string
		switch {
		case strings.HasPrefix(filePath, "file://"):
			itemKey = "local_file"
			safePath, err := resolveLocalMedia(filePath)
			if err != nil {
				mylog.Printf("安全校验失败，跳过本地文件: %v", err)
				return match
			}
			cleanValue = safePath
		case strings.HasPrefix(filePath, "http://"):
			itemKey = "url_file"
			cleanValue = strings.TrimPrefix(filePath, "http://")
		case strings.HasPrefix(filePath, "https://"):
			itemKey = "url_files"
			cleanValue = strings.TrimPrefix(filePath, "https://")
		case strings.HasPrefix(filePath, "base64://"):
			itemKey = "base64_file"
			cleanValue = strings.TrimPrefix(filePath, "base64://")
		default:
			return match
		}
		foundItems[itemKey] = append(foundItems[itemKey], cleanValue)
		if fileName != "" {
			foundItems["file_name"] = append(foundItems["file_name"], fileName)
		}
		return ""
	})
	return text
}

// ProcessCQKeyboard 解析 [CQ:keyboard,data=base64://...] 或 [CQ:keyboard,data={json}] 并移除
// 与 [CQ:markdown] 保持一致：data 支持 base64 编码或原始 JSON 两种形式，
// 解码后的键盘 JSON（结构同 parseMDData 的 keyboard 字段）存入 foundItems["keyboard"]
func ProcessCQKeyboard(text string, foundItems map[string][]string) string {
	// 处理 base64 格式
	text = keyboardPattern.ReplaceAllStringFunc(text, func(match string) string {
		if submatch := keyboardPattern.FindStringSubmatch(match); len(submatch) > 1 {
			decoded, err := base64.StdEncoding.DecodeString(submatch[1])
			if err != nil {
				mylog.Printf("[CQ:keyboard] base64 解码失败: %v", err)
				return ""
			}
			foundItems["keyboard"] = append(foundItems["keyboard"], string(decoded))
		}
		return ""
	})
	// 处理原始 JSON 格式
	text = keyboardJSONPattern.ReplaceAllStringFunc(text, func(match string) string {
		if submatch := keyboardJSONPattern.FindStringSubmatch(match); len(submatch) > 1 {
			foundItems["keyboard"] = append(foundItems["keyboard"], submatch[1])
		}
		return ""
	})
	return text
}

// ProcessCQActive 解析 [CQ:active] 或 [CQ:active,type=xxx,sub_type=yyy] 并移除
func ProcessCQActive(text string, foundItems map[string][]string) string {
	// 先匹配带参数的 [CQ:active,type=xxx,sub_type=yyy]
	re := regexp.MustCompile(`\[CQ:active,([^\]]*)\]`)
	text = re.ReplaceAllStringFunc(text, func(match string) string {
		inner := match[1 : len(match)-1]
		if idx := strings.Index(inner, ","); idx >= 0 {
			paramsStr := inner[idx+1:]
			for _, part := range strings.Split(paramsStr, ",") {
				kv := strings.SplitN(part, "=", 2)
				if len(kv) == 2 {
					switch strings.TrimSpace(kv[0]) {
					case "type":
						foundItems["active_type"] = append(foundItems["active_type"], strings.TrimSpace(kv[1]))
					case "sub_type":
						foundItems["active_sub_type"] = append(foundItems["active_sub_type"], strings.TrimSpace(kv[1]))
					}
				}
			}
		}
		foundItems["active"] = []string{"true"}
		return ""
	})
	// 再匹配裸 [CQ:active]（无参数）
	bareRe := regexp.MustCompile(`\[CQ:active\]`)
	if bareRe.MatchString(text) {
		foundItems["active"] = []string{"true"}
	}
	text = bareRe.ReplaceAllString(text, "")
	return text
}

// ProcessCQWakeup 解析 [CQ:wakeup,userid=xxxxx] 并移除
// 目标用户（OpenID 或虚拟数字 ID）写入 foundItems["wakeup"]，
// 由 send_private_msg 消费并走 C2C 召回（is_wakeup）发送通道
func ProcessCQWakeup(text string, foundItems map[string][]string) string {
	return wakeupPattern.ReplaceAllStringFunc(text, func(match string) string {
		if submatch := wakeupPattern.FindStringSubmatch(match); len(submatch) > 1 {
			userID := strings.TrimSpace(submatch[1])
			if userID != "" {
				foundItems["wakeup"] = append(foundItems["wakeup"], userID)
			}
		}
		return ""
	})
}

// ---------- 入站专用 CQ 码的出站剥离 ----------

// 入站上报会产出 [CQ:ark,...]（卡片）与 [CQ:reply,msg_idx=...]（引用索引）两类
// 出站链路无消费点的码，插件把入站原文回传出站时它们会以字面量文本发给用户。
// ark 参数值内可能含 &#44; 等转义，故整段匹配到右括号，不按逗号切分；
// reply 仅剥离 msg_idx= 形态，[CQ:reply,id=数字] 是既有出站引用语义（由 replyRe 消费）。
var (
	arkCQPattern      = regexp.MustCompile(`\[CQ:ark[^\]]*\]`)
	replyMsgIdxPattern = regexp.MustCompile(`\[CQ:reply,msg_idx=[^\]]*\]`)
)

// ProcessCQInboundOnlyCodes 剥离出站无消费点的入站专用 CQ 码（ark / reply,msg_idx=）
func ProcessCQInboundOnlyCodes(text string) string {
	text = arkCQPattern.ReplaceAllString(text, "")
	return replyMsgIdxPattern.ReplaceAllString(text, "")
}

// ---------- 官方出站不支持的 CQ 码（剥离 + warn） ----------

// contact / poke / json / forward 在 QQ Bot API 中没有出站结构，无法转换：
//   - forward：官方无合并转发接口（botgo/openapi 只有单条 /v2/groups/{id}/messages；
//     docs/cq码/CQ码汇总.md 亦标注「暂不支持」）
//   - poke：官方无拍一拍接口（botgo 与 Processor 均无对应能力）
//   - contact：官方名片仅在入站 ark_data（ark_type=contact_card）可读，出站 ark 需模板 template_id+kv
//   - json：小程序/JSON 卡片原文无模板 id，官方群出站卡片只有 [CQ:card] 的 msg_type=8 图文卡片
// 硬造会让 QQ 侧拒绝或把码当字面量发给群成员，故整段剥离并记 warn。
// 参数值里的 ] 按 CQ 规范转义为 &#93;，故整段匹配到右括号即可（同 arkCQPattern）。
var unsupportedOutboundCQPatterns = []struct {
	code    string
	pattern *regexp.Regexp
}{
	{"contact", regexp.MustCompile(`\[CQ:contact[^\]]*\]`)},
	{"poke", regexp.MustCompile(`\[CQ:poke[^\]]*\]`)},
	{"json", regexp.MustCompile(`\[CQ:json[^\]]*\]`)},
	{"forward", regexp.MustCompile(`\[CQ:forward[^\]]*\]`)},
}

// ProcessCQUnsupportedCodes 剥离官方出站不支持的 CQ 码并记 warn（避免字面量泄漏给用户）。
func ProcessCQUnsupportedCodes(text string) string {
	for _, p := range unsupportedOutboundCQPatterns {
		if !p.pattern.MatchString(text) {
			continue
		}
		mylog.Printf("[CQ:%s] 官方出站无对应结构，已从正文剥离，不发送该码", p.code)
		text = p.pattern.ReplaceAllString(text, "")
	}
	return text
}

// ---------- 出站动作型 CQ 码（单次扫描 + 类型分发） ----------

// ProcessOutboundCQCodes 统一处理出站动作型 CQ 码。
// 单次正则扫描全文，按类型分发执行动作并从文本移除；
// 未知类型（at/image 等标准 CQ 码）原样保留。
// 返回 (清理后的文本, member 跨群路由的 realGroupID)。
func ProcessOutboundCQCodes(text, defaultGroupID string, eventID *string, apiv2 openapi.OpenAPI) (string, string) {
	out, realGroupID, _ := ProcessOutboundCQCodesWithEventFlag(text, defaultGroupID, eventID, apiv2)
	return out, realGroupID
}

// ProcessOutboundCQCodesWithEventFlag 与 ProcessOutboundCQCodes 同语义，额外返回
// 「CQ 是否显式决定过 eventID」（member add 命中写入 / member remove 显式清空为 true）。
// 出站 new 链据此跳过 messageID=="2000" 的缓存 event_id 回填，与 legacy 时序一致。
func ProcessOutboundCQCodesWithEventFlag(text, defaultGroupID string, eventID *string, apiv2 openapi.OpenAPI) (string, string, bool) {
	re := regexp.MustCompile(`\[CQ:([a-z_]+),([^\]]*)\]`)
	var realGroupID string
	var eventIDSet bool
	result := re.ReplaceAllStringFunc(text, func(match string) string {
		inner := match[len("[CQ:") : len(match)-1]
		idx := strings.Index(inner, ",")
		if idx < 0 {
			return match // 无参数形式（如 [CQ:at]），防御性保留
		}
		cqType := inner[:idx]
		paramsStr := inner[idx+1:]
		switch cqType {
		case "member":
			return cqMemberActionWithEventFlag(paramsStr, match, eventID, defaultGroupID, apiv2, &realGroupID, &eventIDSet)
		case "remove":
			return cqRemoveAction(paramsStr, match, defaultGroupID, apiv2)
		case "set_group":
			return cqSetGroupAction(paramsStr, match, defaultGroupID, apiv2)
		default:
			return match // 非动作 CQ 码原样保留
		}
	})
	return result, realGroupID, eventIDSet
}

// cqResolveGroupID 将默认群 ID 反查为真实 OpenID（32 位原生 OpenID 直接使用）
func cqResolveGroupID(groupID string) string {
	if len(groupID) != 32 {
		if realGroupID, err := idmap.RetrieveRowByIDv2(groupID); err == nil && realGroupID != "" {
			return realGroupID
		}
	}
	return groupID
}

// cqMemberAction 处理 [CQ:member,type=add/remove,group_id=虚拟群ID,user_id=虚拟用户ID]
// type=add: 使用存储的 event_id 进行被动回复；type=remove: 转为主动消息发送
func cqMemberAction(paramsStr, match string, eventID *string, defaultGroupID string, apiv2 openapi.OpenAPI, realGroupID *string) string {
	cqMemberActionWithEventFlag(paramsStr, match, eventID, defaultGroupID, apiv2, realGroupID, nil)
	return ""
}

// cqMemberActionWithEventFlag 是 cqMemberAction 的带标志变体：
// eventIDSet（可传 nil 表示不关心）标记「显式决定过 eventID」——
// type=add 命中缓存写入、type=remove 显式清空均为 true；add 未命中为 false（只覆盖语义）。
func cqMemberActionWithEventFlag(paramsStr, match string, eventID *string, defaultGroupID string, apiv2 openapi.OpenAPI, realGroupID *string, eventIDSet *bool) string {
	setEventIDSet := func(v bool) {
		if eventIDSet != nil {
			*eventIDSet = v
		}
	}
	var cqGroupID, cqUserID, memberType string
	for _, part := range strings.Split(paramsStr, ",") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.TrimSpace(kv[0]) {
		case "type":
			memberType = strings.TrimSpace(kv[1])
		case "group_id":
			cqGroupID = strings.TrimSpace(kv[1])
		case "user_id":
			cqUserID = strings.TrimSpace(kv[1])
		}
	}

	// 将虚拟 user_id 反向转换为 OpenID（用于日志）
	openID, err := idmap.RetrieveRowByIDv2(cqUserID)
	if err != nil || openID == "" {
		mylog.Printf("[CQ:member] user_id=%s 转换为 OpenID 失败: %v", cqUserID, err)
	} else {
		mylog.Printf("[CQ:member] user_id=%s → OpenID=%s", cqUserID, openID)
	}

	// 从 CQ 码中取 group_id，优先于入参
	if cqGroupID == "" {
		cqGroupID = defaultGroupID
	}

	// 将 CQ 码中的虚拟 group_id 转为真实 OpenID（作为目标群）
	realGroupOpenID, err := idmap.RetrieveRowByIDv2(cqGroupID)
	if err != nil || realGroupOpenID == "" {
		mylog.Printf("[CQ:member] groupID=%s 转换为 OpenID 失败: %v", cqGroupID, err)
		realGroupOpenID = cqGroupID
	} else {
		mylog.Printf("[CQ:member] groupID=%s → OpenID=%s", cqGroupID, realGroupOpenID)
	}
	*realGroupID = realGroupOpenID

	switch memberType {
	case "add":
		appID := config.GetAppIDStr()
		key := appID + "_" + realGroupOpenID
		storedEventID := echo.GetEventIDByKey(key)
		if storedEventID != "" {
			*eventID = storedEventID
			setEventIDSet(true)
			mylog.Printf("[CQ:member] 入群回复: 使用 event_id=%s (group->%s, user->%s)", storedEventID, realGroupOpenID, openID)
		} else {
			mylog.Printf("[CQ:member] 入群回复: 未找到 event_id (group=%s)", cqGroupID)
		}
	case "remove":
		*eventID = ""
		setEventIDSet(true)
		mylog.Printf("[CQ:member] 退群消息: 转为主动推送 (group_id=%s, user->%s)", cqGroupID, openID)
	}

	return ""
}

// cqRemoveAction 处理 [CQ:remove,user_id=虚拟ID,msg_id=虚拟msg_id]
// 通过 QQ API 撤回指定消息，并从 messageText 中移除 CQ 码
func cqRemoveAction(paramsStr, match, defaultGroupID string, apiv2 openapi.OpenAPI) string {
	groupID := cqResolveGroupID(defaultGroupID)
	var userID, msgID string
	for _, part := range strings.Split(paramsStr, ",") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) == 2 {
			switch strings.TrimSpace(kv[0]) {
			case "user_id":
				userID = strings.TrimSpace(kv[1])
			case "msg_id":
				msgID = strings.TrimSpace(kv[1])
			}
		}
	}
	if userID == "" || msgID == "" {
		if userID != "" && msgID == "" {
			// 缺 msg_id 时自动查该用户最新消息
			realUserID, err := idmap.RetrieveRowByIDv2(userID)
			if err != nil {
				mylog.Printf("[CQ:remove] 解析 user_id=%s 失败: %v", userID, err)
				return match
			}
			latestRealMsgID, err := idmap.GetLatestMsgID(groupID, realUserID)
			if err != nil {
				mylog.Printf("[CQ:remove] 获取用户 %s 最新消息失败: %v", userID, err)
				return match
			}
			mylog.Printf("[CQ:remove] 自动获取用户 %s 最新消息: %s", userID, latestRealMsgID)
			if err := apiv2.RetractGroupMessage(context.TODO(), groupID, latestRealMsgID); err != nil {
				if isRetractIdempotentSuccess(err) {
					mylog.Printf("[CQ:remove] 撤回目标已不在,按幂等成功处理 group=%s msg=%s: %v", groupID, latestRealMsgID, err)
				} else {
					mylog.Printf("[CQ:remove] 撤回消息失败 group=%s msg=%s: %v", groupID, latestRealMsgID, err)
				}
			} else {
				mylog.Printf("[CQ:remove] 已撤回消息 group=%s msg=%s", groupID, latestRealMsgID)
			}
			return ""
		}
		mylog.Printf("[CQ:remove] user_id 或 msg_id 为空: %s", match)
		return match
	}

	// 解析虚拟 user_id 为真实 OpenID（仅用于校验）
	_, err := idmap.RetrieveRowByIDv2(userID)
	if err != nil {
		mylog.Printf("[CQ:remove] 解析 user_id=%s 失败: %v", userID, err)
		return ""
	}

	// 解析虚拟 msg_id 为真实 message_id
	realMsgID, err := idmap.RetrieveRowByCachev2(msgID)
	if err != nil {
		mylog.Printf("[CQ:remove] 解析 msg_id=%s 失败: %v", msgID, err)
		return ""
	}
	// RetrieveRowByCachev2 返回格式 "groupID msgID"，取后半段
	parts := strings.Split(realMsgID, " ")
	realMsgID = parts[len(parts)-1]

	// 调用撤回 API
	if err := apiv2.RetractGroupMessage(context.TODO(), groupID, realMsgID); err != nil {
		if isRetractIdempotentSuccess(err) {
			mylog.Printf("[CQ:remove] 撤回目标已不在,按幂等成功处理 group=%s msg=%s: %v", groupID, realMsgID, err)
		} else {
			mylog.Printf("[CQ:remove] 撤回消息失败 group=%s msg=%s: %v", groupID, realMsgID, err)
		}
	} else {
		mylog.Printf("[CQ:remove] 已撤回消息 group=%s msg=%s", groupID, realMsgID)
	}

	return "" // 从 messageText 中移除 CQ 码，无论成败都不发送原文
}

// cqParseParams 顺序无关地解析 CQ 码参数（key=value, 逗号分隔）。
// 值中的 CQ 转义（&#44;=逗号, &#93;=右括号, &amp;=&）会被还原，
// 与 buildSetGroupCQCode 的转义互为逆操作。
func cqParseParams(paramsStr string) map[string]string {
	params := make(map[string]string)
	for _, part := range strings.Split(paramsStr, ",") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) == 2 {
			value := strings.TrimSpace(kv[1])
			// 反转义：先还原实体，再还原 & 本身（顺序不可颠倒）
			value = strings.ReplaceAll(value, "&#44;", ",")
			value = strings.ReplaceAll(value, "&#93;", "]")
			value = strings.ReplaceAll(value, "&amp;", "&")
			params[strings.TrimSpace(kv[0])] = value
		}
	}
	return params
}

// cqSetGroupAction 处理 [CQ:set_group,action=ban/whole_ban/add_request/strategy_execute/strategy_delete/kick/blacklist_add/blacklist_del,...]
// 统一分发 set_group 系列动作；未知 action 原样保留
func cqSetGroupAction(paramsStr, match, defaultGroupID string, apiv2 openapi.OpenAPI) string {
	params := cqParseParams(paramsStr)
	action := params["action"]
	switch action {
	case "ban":
		return cqSetGroupBanAction(params, match, defaultGroupID, apiv2)
	case "whole_ban":
		return cqSetGroupWholeBanAction(params, match, defaultGroupID, apiv2)
	case "add_request":
		return cqSetGroupAddRequestAction(params, match, defaultGroupID, apiv2)
	case "strategy_execute":
		return cqSetGroupStrategyAction(params, match, apiv2, true)
	case "strategy_delete":
		return cqSetGroupStrategyAction(params, match, apiv2, false)
	case "kick":
		return cqSetGroupKickAction(params, match, defaultGroupID, apiv2)
	case "blacklist_add", "blacklist_del":
		return cqSetGroupBlacklistAction(params, match, defaultGroupID, apiv2, action)
	default:
		mylog.Printf("[CQ:set_group] 未知 action=%s: %s", action, match)
		return match // 未知 action 原样保留
	}
}

// cqSetGroupBanAction 处理 [CQ:set_group,action=ban,group_id=虚拟群ID,user_id=虚拟用户ID,duration=秒]
// 设置成员禁言（duration=0 解除）
func cqSetGroupBanAction(params map[string]string, match, defaultGroupID string, apiv2 openapi.OpenAPI) string {
	userID := params["user_id"]
	groupID := params["group_id"]
	if groupID == "" {
		groupID = defaultGroupID
	}
	if groupID == "" || userID == "" {
		mylog.Printf("[CQ:set_group] ban: group_id 或 user_id 为空: %s", match)
		return match
	}
	duration, err := strconv.Atoi(params["duration"])
	if err != nil {
		duration = 0
	}
	// 反查真实 OpenID（32 位原生 OpenID 直接使用）
	groupOpenID, err := resolveGroupOpenID(groupID)
	if err != nil {
		mylog.Printf("[CQ:set_group] ban: 群 OpenID 反查失败: %v", err)
		return ""
	}
	memberOpenID, err := resolveMemberOpenID(userID)
	if err != nil {
		mylog.Printf("[CQ:set_group] ban: user_id=%s 反查失败: %v", userID, err)
		return ""
	}
	if err := applyRestrictChatSetting(apiv2, groupOpenID, memberOpenID, duration, nil); err != nil {
		mylog.Printf("[CQ:set_group] ban: 设置禁言失败: %v", err)
	} else {
		mylog.Printf("[CQ:set_group] ban: 已设置禁言 group=%s user=%s duration=%d", groupOpenID, memberOpenID, duration)
	}
	return "" // 无论成败都不发送原文
}

// cqSetGroupWholeBanAction 处理 [CQ:set_group,action=whole_ban,group_id=虚拟群ID,enable=true/false]
// 切换全员禁言：官方 POST /restrict_chat_setting 无全员禁言写入字段，共享底层固定返回失败（仅日志）
func cqSetGroupWholeBanAction(params map[string]string, match, defaultGroupID string, apiv2 openapi.OpenAPI) string {
	groupID := params["group_id"]
	if groupID == "" {
		groupID = defaultGroupID
	}
	if groupID == "" {
		mylog.Printf("[CQ:set_group] whole_ban: group_id 为空: %s", match)
		return match
	}
	enable, err := strconv.ParseBool(params["enable"])
	if err != nil {
		mylog.Printf("[CQ:set_group] whole_ban: enable 参数无效: %s", match)
		return match
	}
	groupOpenID, err := resolveGroupOpenID(groupID)
	if err != nil {
		mylog.Printf("[CQ:set_group] whole_ban: 群 OpenID 反查失败: %v", err)
		return ""
	}
	allMute := enable
	if err := applyRestrictChatSetting(apiv2, groupOpenID, "", 0, &allMute); err != nil {
		mylog.Printf("[CQ:set_group] whole_ban: 设置全员禁言失败: %v", err)
	}
	return ""
}

// cqSetGroupAddRequestAction 处理 [CQ:set_group,action=add_request,group_id=虚拟群ID,user_id=虚拟用户ID,flag=申请ID,approve=true/false]
// 审批入群申请（可带 reason / add_to_member_blacklist）
func cqSetGroupAddRequestAction(params map[string]string, match, defaultGroupID string, apiv2 openapi.OpenAPI) string {
	userID := params["user_id"]
	flag := params["flag"]
	groupID := params["group_id"]
	if groupID == "" {
		groupID = defaultGroupID
	}
	if groupID == "" || userID == "" || flag == "" {
		mylog.Printf("[CQ:set_group] add_request: group_id/user_id/flag 不能为空: %s", match)
		return match
	}
	approve := true // 省略时默认通过
	if params["approve"] != "" {
		parsed, err := strconv.ParseBool(params["approve"])
		if err != nil {
			mylog.Printf("[CQ:set_group] add_request: approve 参数无效: %s", match)
			return match
		}
		approve = parsed
	}
	groupOpenID, err := resolveGroupOpenID(groupID)
	if err != nil {
		mylog.Printf("[CQ:set_group] add_request: 群 OpenID 反查失败: %v", err)
		return ""
	}
	memberOpenID, err := resolveMemberOpenID(userID)
	if err != nil {
		mylog.Printf("[CQ:set_group] add_request: user_id=%s 反查失败: %v", userID, err)
		return ""
	}
	var blacklist *bool
	if b, err := strconv.ParseBool(params["add_to_member_blacklist"]); err == nil {
		blacklist = &b
	}
	if err := approveJoinRequest(apiv2, groupOpenID, memberOpenID, flag, approve, params["reason"], blacklist); err != nil {
		mylog.Printf("[CQ:set_group] add_request: 审批失败: %v", err)
	} else {
		op := "decline"
		if approve {
			op = "approve"
		}
		mylog.Printf("[CQ:set_group] add_request: 已审批 group=%s user=%s op=%s", groupOpenID, memberOpenID, op)
	}
	return ""
}

// cqSetGroupStrategyAction 处理 [CQ:set_group,action=strategy_execute/strategy_delete,strategy_id=策略ID]
// execute=true 执行入群自动审批策略（异步约10分钟）；execute=false 删除策略
func cqSetGroupStrategyAction(params map[string]string, match string, apiv2 openapi.OpenAPI, execute bool) string {
	strategyID := params["strategy_id"]
	if strategyID == "" {
		mylog.Printf("[CQ:set_group] strategy: strategy_id 为空: %s", match)
		return match
	}
	if execute {
		if err := apiv2.ExecuteJoinApprovalStrategy(context.TODO(), strategyID); err != nil {
			mylog.Printf("[CQ:set_group] strategy: 执行策略失败: %v", err)
		} else {
			mylog.Printf("[CQ:set_group] strategy: 已执行策略 %s（异步约10分钟）", strategyID)
		}
	} else {
		if err := apiv2.DeleteJoinApprovalStrategy(context.TODO(), strategyID); err != nil {
			mylog.Printf("[CQ:set_group] strategy: 删除策略失败: %v", err)
		} else {
			mylog.Printf("[CQ:set_group] strategy: 已删除策略 %s", strategyID)
		}
	}
	return ""
}

// cqSetGroupKickAction 处理 [CQ:set_group,action=kick,group_id=虚拟群ID,user_id=虚拟用户ID,user_ids=逗号分隔批量,add_blacklist=true/false]
// 单个/批量移出群成员（≤20，单个也走官方批量接口）；add_blacklist=true 移出同时拉黑
func cqSetGroupKickAction(params map[string]string, match, defaultGroupID string, apiv2 openapi.OpenAPI) string {
	groupID := params["group_id"]
	if groupID == "" {
		groupID = defaultGroupID
	}
	ids := cqSetGroupUserIDs(params, match)
	if groupID == "" || len(ids) == 0 {
		mylog.Printf("[CQ:set_group] kick: group_id 或 user_id/user_ids 为空: %s", match)
		return match
	}
	groupOpenID, err := resolveGroupOpenID(groupID)
	if err != nil {
		mylog.Printf("[CQ:set_group] kick: 群 OpenID 反查失败: %v", err)
		return ""
	}
	openIDs := cqSetGroupResolveMembers(ids, "kick")
	if len(openIDs) == 0 {
		return "" // 全部反查失败,无成员可操作
	}
	if params["add_blacklist"] != "" && params["add_blacklist"] != "false" {
		mylog.Printf("[CQ:set_group] kick: add_blacklist 参数已随官方接口移除,已忽略: %s", params["add_blacklist"])
	}
	req := &dto.BatchRemoveMembersRequest{
		MemberOpenIDs: openIDs,
	}
	resp, err := apiv2.BatchRemoveMembers(context.TODO(), groupOpenID, req)
	if err != nil {
		mylog.Printf("[CQ:set_group] kick: 批量移出失败: %v", err)
	} else {
		mylog.Printf("[CQ:set_group] kick: 已提交移出 group=%s 共 %d 人(result=%s)", groupOpenID, len(openIDs), resp.RemoveMembersResult)
	}
	return "" // 无论成败都不发送原文
}

// cqSetGroupBlacklistAction 处理 [CQ:set_group,action=blacklist_add/blacklist_del,group_id=虚拟群ID,user_id=虚拟用户ID|user_ids=逗号分隔批量]
// 群黑名单增删（≤20）；群内成员 add 会被官方拒绝，错误透传日志
func cqSetGroupBlacklistAction(params map[string]string, match, defaultGroupID string, apiv2 openapi.OpenAPI, action string) string {
	op := "add"
	if action == "blacklist_del" {
		op = "del"
	}
	groupID := params["group_id"]
	if groupID == "" {
		groupID = defaultGroupID
	}
	ids := cqSetGroupUserIDs(params, match)
	if groupID == "" || len(ids) == 0 {
		mylog.Printf("[CQ:set_group] %s: group_id 或 user_id/user_ids 为空: %s", action, match)
		return match
	}
	groupOpenID, err := resolveGroupOpenID(groupID)
	if err != nil {
		mylog.Printf("[CQ:set_group] %s: 群 OpenID 反查失败: %v", action, err)
		return ""
	}
	openIDs := cqSetGroupResolveMembers(ids, action)
	if len(openIDs) == 0 {
		return "" // 全部反查失败,无成员可操作
	}
	req := &dto.MemberBlacklistRequest{
		Op:            op,
		MemberOpenIDs: openIDs,
	}
	resp, err := apiv2.UpdateMemberBlacklist(context.TODO(), groupOpenID, req)
	if err != nil {
		mylog.Printf("[CQ:set_group] %s: 黑名单操作失败: %v", action, err)
	} else if len(resp.FailOpenids) > 0 {
		mylog.Printf("[CQ:set_group] %s: 部分失败 %d 人: %v", action, len(resp.FailOpenids), resp.FailOpenids)
	} else {
		mylog.Printf("[CQ:set_group] %s: 已提交黑名单 op=%s group=%s 共 %d 人", action, op, groupOpenID, len(openIDs))
	}
	return "" // 无论成败都不发送原文
}

// cqSetGroupUserIDs 解析 kick/blacklist 的 user_id 与 user_ids 参数：
// user_ids 按逗号切分；两者同时存在时合并后去重保序；空项过滤；超 20 截断并警告。
func cqSetGroupUserIDs(params map[string]string, match string) []string {
	var ids []string
	if v := strings.TrimSpace(params["user_id"]); v != "" {
		ids = append(ids, v)
	}
	if v := strings.TrimSpace(params["user_ids"]); v != "" {
		for _, part := range strings.Split(v, ",") {
			ids = append(ids, strings.TrimSpace(part))
		}
	}
	seen := make(map[string]struct{}, len(ids))
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	if len(result) > 20 {
		mylog.Printf("[CQ:set_group] user_ids 数量 %d 超过官方单批上限 20,已截断: %s", len(result), match)
		result = result[:20]
	}
	return result
}

// cqSetGroupResolveMembers 逐个反查成员 OpenID（32 位原生 OpenID 直接使用），
// 反查失败的跳过并日志、不中断整批。
func cqSetGroupResolveMembers(ids []string, action string) []string {
	openIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		openID, err := resolveMemberOpenID(id)
		if err != nil {
			mylog.Printf("[CQ:set_group] %s: user_id=%s 反查失败,已跳过: %v", action, id, err)
			continue
		}
		openIDs = append(openIDs, openID)
	}
	return openIDs
}
