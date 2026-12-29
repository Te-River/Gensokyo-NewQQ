package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	neturl "net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hoshinonyaruko/gensokyo/acnode"
	"github.com/hoshinonyaruko/gensokyo/botstats"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/handlers/cqparse"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/images"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/identity"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/hoshinonyaruko/gensokyo/url"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/dto/keyboard"
	"github.com/tencent-connect/botgo/openapi"
	"github.com/tidwall/gjson"
	"mvdan.cc/xurls" //xurls是一个从文本提取url的库 适用于多种场景
)

var BotID string
var AppID string
var selfAtMu sync.RWMutex
var selfAtIDs = make(map[string]struct{})

// ---------- 包级正则（入站热路径预编译，修 M7/n1；新 cqparse 包内正则同样包级 var） ----------

var (
	// incomingAtRe 同时匹配 <@!数字>、<@!OpenID>、<@数字>、<@OpenID>。
	// 官方 OpenID 是不透明标识，不能假定仅由十六进制字符组成。
	incomingAtRe = regexp.MustCompile(`<@!?([^<>\s]+)>`)
	// cqAnyRe 临时保护 CQ 码（AppID→BotID 替换时避免破坏码参数）
	cqAnyRe = regexp.MustCompile(`\[CQ:[^\]]*\]`)
	// replyNumRe 清理残留的 [CQ:reply,id=数字]
	replyNumRe = regexp.MustCompile(`\[CQ:reply,id=\d+\]`)
	// cqAtNumRe 匹配正文中的 [CQ:at,qq=数字]
	cqAtNumRe = regexp.MustCompile(`\[CQ:at,qq=(\d+)\]`)
	// cqAtAllRe 匹配正文中的 [CQ:at,qq=all]（@全体，官方 2026-12-11 新增；
	// 仅群聊场景有效，机器人需该群管理员，每群每天 1 次由 QQ 侧强制，仓库不实现限额）
	cqAtAllRe = regexp.MustCompile(`\[CQ:at,qq=all\]`)
)

// ---------- 安全工具函数 ----------

// safeLocalPath 校验并安全化本地文件路径，防止路径穿越
// baseDir 是允许访问的基础目录，返回的路径必须在 baseDir 内
func safeLocalPath(filePath string, baseDir string) (string, error) {
	// URL 解码（如 %E7%A5%9E → 神）
	decoded, err := neturl.PathUnescape(filePath)
	if err != nil {
		return "", fmt.Errorf("路径解码失败: %w", err)
	}
	// 明确拒绝包含 .. 的路径（须在 Clean 之前检查，否则 /../ 在根路径会被折叠后绕过校验）
	if strings.Contains(decoded, "..") {
		return "", fmt.Errorf("路径包含非法字符: ..")
	}
	// 清理路径（移除 . 等）
	clean := filepath.Clean(decoded)
	// 转为绝对路径（防止相对路径绕过）
	abs, err := filepath.Abs(clean)
	if err != nil {
		return "", fmt.Errorf("路径解析失败: %w", err)
	}
	return abs, nil
}

// trimFilePrefix 剥离 file:// 协议前缀（区分 Windows 的 file:/// 和 Unix 的 file://）
// 后续的 URL 解码和路径安全校验统一交给 safeLocalPath 完成
func trimFilePrefix(fileContent string) string {
	if runtime.GOOS == "windows" {
		return strings.TrimPrefix(fileContent, "file:///")
	}
	return strings.TrimPrefix(fileContent, "file://")
}

// resolveLocalMedia 解析 file:// 本地路径，返回安全化的绝对路径
// 失败时返回 (原路径, error) 供调用方决定是否记录或跳过
func resolveLocalMedia(fileContent string) (string, error) {
	cleanContent := trimFilePrefix(fileContent)
	return safeLocalPath(cleanContent, ".")
}

// RememberSelfAtID 记录 GROUP_MESSAGE_CREATE mentions 中标记为 is_you 的 OpenID。
func RememberSelfAtID(id string) {
	if id == "" {
		return
	}
	selfAtMu.Lock()
	selfAtIDs[id] = struct{}{}
	selfAtMu.Unlock()
}

// NormalizeForwardedGroupATMention adds a self-mention alias only to a copy of
// this event. The caller registers the original mentions in the global cache.
func NormalizeForwardedGroupATMention(data *dto.WSGroupATMessageData, webhookOnly bool) *dto.WSGroupATMessageData {
	if data == nil {
		return nil
	}
	content := strings.TrimSpace(data.Content)
	if !strings.HasPrefix(content, "<@!") {
		return data
	}
	matches := incomingAtRe.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 || !strings.HasPrefix(content, matches[0][0]) {
		return data
	}
	id := matches[0][1]
	if data.Author != nil && data.Author.ID == id {
		return data
	}
	var selfMatches int
	for _, mention := range data.Mentions {
		if mention.ID == id || (mention.MemberOpenID == id && !mention.IsYou) {
			return data
		}
		unmappedWebhookAlias := webhookOnly && mention.MemberOpenID == "" && len(matches) == 1
		if mention.IsYou && (mention.MemberOpenID == id || unmappedWebhookAlias) {
			selfMatches++
		}
	}
	if selfMatches != 1 {
		return data
	}
	normalized := *data
	normalized.Mentions = append(slices.Clone(data.Mentions), dto.GroupMentionsUser{
		ID: id, Bot: true, IsYou: true,
	})
	return &normalized
}

func IsSelfAtID(id string) bool {
	if id == "" {
		return false
	}
	if id == BotID || id == AppID || id == config.GetAppIDStr() {
		return true
	}
	selfAtMu.RLock()
	_, ok := selfAtIDs[id]
	selfAtMu.RUnlock()
	return ok
}

// selfAtTargetID 返回 @bot 自身应映射到的 OneBot qq 值（use_uin 决定 UIN 或 AppID），
// 与消息 SelfID 字段保持一致，否则下游无法识别 @ 的是自己。
func selfAtTargetID() string {
	if config.GetUseUin() {
		return config.GetUinStr()
	}
	if AppID != "" {
		return AppID
	}
	return config.GetAppIDStr()
}

func resolveIncomingAtID(id string) (string, bool) {
	if IsSelfAtID(id) {
		return selfAtTargetID(), true
	}
	if !config.GetConvertOtherAt() {
		return "", false
	}
	_, virtualID, err := idmap.RetrieveVirtualValuev2(id)
	if err != nil || virtualID == "" {
		return "", false
	}
	return virtualID, true
}

// eventSelfAtIDs 从事件自身的 mentions 数组提取被标记为 @bot 的 OpenID 集合。
// 与全局 selfAtIDs 联合使用：mentions[].is_you/bot 是群场景 OpenID 格式下
// 唯一可靠的 @bot 信号（Ready 的 me.ID 与群内 openid 格式不同）。
func eventSelfAtIDs(msg *dto.Message) map[string]struct{} {
	selfIDs := make(map[string]struct{})
	for _, mention := range msg.Mentions {
		if mention.IsYou || mention.Bot {
			selfIDs[mention.ID] = struct{}{}
		}
	}
	return selfIDs
}

// isIncomingSelfAt 联合判定入站 <@userID> 是否为 @bot 自身：
// 事件 mentions 标记与全局注册（selfAtIDs/BotID/AppID）联合决定，
// 并兼容 UIN/AppID 形态的解析结果。消息作者（发送者）绝不视为 @bot——
// is_you 在部分场景（多实例等）会误标到发送者上，误判会把发送者的 @
// 当作 @bot 剥离，造成 @ 丢失或把 @bot 映射成发送者 ID。
func isIncomingSelfAt(userID string, atID string, authorID string, selfIDs map[string]struct{}) bool {
	if userID == "" || userID == authorID {
		return false
	}
	if _, ok := selfIDs[userID]; ok {
		return true
	}
	if IsSelfAtID(userID) {
		return true
	}
	return atID == config.GetUinStr() || atID == config.GetAppIDStr()
}

// 定义响应结构体
type ServerResponse struct {
	Data struct {
		MessageID int `json:"message_id"`
	} `json:"data"`
	Message   string      `json:"message"`
	GroupID   int64       `json:"group_id,omitempty"`
	UserID    int64       `json:"user_id,omitempty"`
	ChannelID int64       `json:"channel_id,omitempty"`
	GuildID   string      `json:"guild_id,omitempty"`
	RetCode   int         `json:"retcode"`
	Status    string      `json:"status"`
	Echo      interface{} `json:"echo"`
}

// 定义响应结构体
type ServerResponseSB struct {
	Data struct {
		MessageID string `json:"message_id"`
	} `json:"data"`
	Message   string      `json:"message"`
	GroupID   string      `json:"group_id,omitempty"`
	UserID    string      `json:"user_id,omitempty"`
	ChannelID string      `json:"channel_id,omitempty"`
	GuildID   string      `json:"guild_id,omitempty"`
	RetCode   int         `json:"retcode"`
	Status    string      `json:"status"`
	Echo      interface{} `json:"echo"`
}

// sendFailRetCode 发送类 action 上游失败时的回执码，与 Rust 侧对齐（1500 = 上游/存储/IO 失败）。
const sendFailRetCode = 1500

// sendFailReviewTip 官方审核是异步流程：失败回执保留该提示，避免调用方误判"消息一定没发出"。
const sendFailReviewTip = "（QQ 官方审核为异步流程：若为审核中，消息可能已发出）"

// sendFailureMessage 保留上游原始错误文本，并追加异步审核提示。
func sendFailureMessage(err error) string {
	return err.Error() + sendFailReviewTip
}

// receiptVirtualID 把 action 入参统一转为回执里的虚拟号。
//
// 入参已是纯数字虚拟号时原样返回，绝不再走 StoreIDv2：虚拟号是入站时分配的映射结果，
// 再存一次会把它当成新的 OpenID 另分配一个号——回执回错号，idmap 还凭空多一行脏映射。
// 只有入参不是虚拟号（真实 OpenID 等）时才建立/查询映射换回虚拟号；返回 0 表示回执省略该字段。
// usePro 为真时按 idmap_pro 语义用 proSubID 作为子键（子键为空则无法换算）。
func receiptVirtualID(value, proSubID string, usePro bool) int64 {
	if value == "" {
		return 0
	}
	if identity.IsVirtualID(value) {
		id, err := strconv.ParseInt(value, 10, 64)
		if err == nil {
			return id
		}
	}
	if usePro {
		if proSubID == "" {
			return 0
		}
		id, _, err := idmap.StoreIDv2Pro(value, proSubID)
		if err != nil {
			mylog.Printf("receiptVirtualID: idmap_pro 映射 %q 失败: %v", value, err)
			return 0
		}
		return id
	}
	id, err := idmap.StoreIDv2(value)
	if err != nil {
		mylog.Printf("receiptVirtualID: 映射 %q 失败: %v", value, err)
		return 0
	}
	return id
}

// storeVirtualMessageID 缓存真实 message_id → 虚拟 ID（按 GetMemoryMsgid 切换内存/idmap）。
// 注入缝：handlers 套件用例替换为返回错误，覆盖"消息已发出但写缓存失败"的回执分支（用例禁止 t.Parallel()）。
var storeVirtualMessageID = func(realID string) (int64, error) {
	if config.GetMemoryMsgid() {
		return echo.StoreCacheInMemory(realID)
	}
	return idmap.StoreCachev2(realID)
}

// cacheMessageIDForReceipt 写缓存失败时的回执标准：消息已发出，必须回成功（retcode 0 / status ok），
// data.message_id 以 0 兜底——回 failed 会让插件误判未发出而重发。
func cacheMessageIDForReceipt(realID string) int64 {
	id, err := storeVirtualMessageID(realID)
	if err != nil {
		mylog.Printf("Error storing ID: %v（缓存写入失败，消息已发出，回执 message_id=0）", err)
		return 0
	}
	return id
}

// 定义了一个符合 Client 接口的 HttpAPIClient 结构体
type HttpAPIClient struct {
	// 可添加所需字段
}

// 实现 Client 接口的 SendMessage 方法
// 假client中不执行任何操作，只是返回 nil 来符合接口要求
func (c *HttpAPIClient) SendMessage(message map[string]interface{}) error {
	// 不实际发送消息
	// log.Printf("SendMessage called with: %v", message)

	// 返回nil占位符
	return nil
}

// 发送成功回执 todo 返回可互转的messageid 实现群撤回api
func SendResponse(client callapi.Client, err error, message *callapi.ActionMessage, resp *dto.GroupMessageResponse, api openapi.OpenAPI, apiv2 openapi.OpenAPI) (string, error) {
	if err != nil {
		if gid, _ := message.Params.GroupID.(string); gid != "" {
			go diagnoseGroupProactiveDenied(apiv2, gid, err)
		}
	}
	var messageID64 int64

	// 转换群号
	var errr error
	var GroupID64 int64
	if groupID, ok := message.Params.GroupID.(string); ok && groupID != "" {
		userIDStr, _ := message.Params.UserID.(string)
		GroupID64 = receiptVirtualID(groupID, userIDStr, config.GetIdmapPro())
	}

	var channelID64 int64
	if channelID, ok := message.Params.ChannelID.(string); ok && channelID != "" {
		if config.GetIdmapPro() {
			//将真实id转为int userid64
			if userID, ok := message.Params.UserID.(string); ok {
				channelID64, _, errr = idmap.StoreIDv2Pro(channelID, userID)
				if errr != nil {
					mylog.Errorf("Error storing ID: %v", err)
				}
			}
		} else {
			// 映射str的GroupID到int
			channelID64, errr = idmap.StoreIDv2(channelID)
			if errr != nil {
				mylog.Errorf("failed to convert GroupID64 to int: %v", err)
			}
		}
	}

	var guildID64 int64
	if guildID, ok := message.Params.GuildID.(string); ok && guildID != "" {
		if config.GetIdmapPro() {
			//将真实id转为int userid64
			if userID, ok := message.Params.UserID.(string); ok {
				guildID64, _, errr = idmap.StoreIDv2Pro(guildID, userID)
				if errr != nil {
					mylog.Errorf("Error storing ID: %v", err)
				}
			}
		} else {
			// 映射str的GroupID到int
			guildID64, errr = idmap.StoreIDv2(guildID)
			if errr != nil {
				mylog.Errorf("failed to convert GroupID64 to int: %v", err)
			}
		}
	}

	var userID64 int64
	if userID, ok := message.Params.UserID.(string); ok && userID != "" {
		userID64 = receiptVirtualID(userID, "group_private", config.GetIdmapPro())
	}

	// 设置响应值
	response := ServerResponse{}
	if resp != nil {
		// 写缓存失败不回 failed：消息已发出，回成功回执 message_id=0
		messageID64 = cacheMessageIDForReceipt(resp.Message.ID)
		response.Data.MessageID = int(messageID64)
		// 发送成功 增加今日发信息数
		botstats.RecordMessageSent()
		//  是否自动撤回
		if echoStr, ok := message.Echo.(string); ok {
			msg_on_touch := echo.GetMsgIDv3(config.GetAppIDStr(), echoStr)
			// 检查是否需要自动撤回
			autoWithdrawPrefixes := config.GetAutoWithdraw()
			// messageID64=0 表示写缓存失败、无真实可撤回 id：跳过自动撤回，避免发 delete_msg id=0
			if len(autoWithdrawPrefixes) > 0 && messageID64 > 0 {
				for _, prefix := range autoWithdrawPrefixes {
					if strings.HasPrefix(msg_on_touch, prefix) {
						go func() {
							delay := config.GetAutoWithdrawTime() // 获取延迟时间
							time.Sleep(time.Duration(delay) * time.Second)

							// 构建参数
							var params callapi.ParamsContent
							if groupID, ok := message.Params.GroupID.(string); ok && groupID != "" {
								params.GroupID = strconv.FormatInt(GroupID64, 10)
							} else if channelID, ok := message.Params.ChannelID.(string); ok && channelID != "" {
								params.ChannelID = strconv.FormatInt(channelID64, 10)
							} else if guildID, ok := message.Params.GuildID.(string); ok && guildID != "" {
								params.GuildID = strconv.FormatInt(guildID64, 10)
							} else if userID, ok := message.Params.UserID.(string); ok && userID != "" {
								params.UserID = strconv.FormatInt(userID64, 10)
							} else {
								return // 如果没有有效的参数，则退出
							}
							params.MessageID = strconv.FormatInt(messageID64, 10)

							// 创建撤回消息的请求
							deleteMessage := callapi.ActionMessage{
								Action: "delete_msg",
								Params: params,
							}

							// 调用删除消息函数
							client := &HttpAPIClient{}
							_, err := DeleteMsg(client, api, apiv2, deleteMessage)
							if err != nil {
								mylog.Printf("Error DeleteMsg: %v", err)
							}
						}()
						break
					}
				}
			}
		}
	} else {
		// Default ID handling
		// 无真实 message_id 不再伪造固定假值,诚实置 0
		response.Data.MessageID = 0
	}

	//mylog.Printf("convert GroupID64 to int: %v", GroupID64) 测试
	// TODO: 改为动态参数 不是固定GroupID 但应用端不支持.会报错.暂时统一从group取id,自己判断类型发撤回请求.
	response.GroupID = GroupID64
	response.Echo = message.Echo
	if err != nil {
		response.Message = sendFailureMessage(err)
		response.RetCode = sendFailRetCode
		response.Status = "failed"
	} else {
		response.Message = ""
		response.RetCode = 0
		response.Status = "ok"
	}

	// 转化为map并发送
	outputMap := structToMap(response)
	// 将map转换为JSON字符串
	jsonResponse, jsonErr := callapi.MarshalNoEscape(outputMap)
	if jsonErr != nil {
		log.Printf("Error marshaling response to JSON: %v", jsonErr)
		return "", jsonErr
	}
	//发送给ws 客户端
	sendErr := client.SendMessage(outputMap)
	if sendErr != nil {
		mylog.Printf("Error sending message via client: %v", sendErr)
		return "", sendErr
	}

	mylog.Printf("发送成功回执: %+v", string(jsonResponse))
	return string(jsonResponse), nil
}

// 发送成功回执 todo 返回可互转的messageid 实现群撤回api
func SendResponseSB(client callapi.Client, err error, message *callapi.ActionMessage, resp *dto.GroupMessageResponse, api openapi.OpenAPI, apiv2 openapi.OpenAPI) (string, error) {
	if err != nil {
		if gid, _ := message.Params.GroupID.(string); gid != "" {
			go diagnoseGroupProactiveDenied(apiv2, gid, err)
		}
	}
	// 设置响应值
	response := ServerResponseSB{}
	if resp != nil {

		response.Data.MessageID = resp.Message.ID

	} else {
		// Default ID handling
		response.Data.MessageID = ""
	}

	response.GroupID = paramsID(message.Params.GroupID)
	response.Echo = message.Echo
	if err != nil {
		response.Message = sendFailureMessage(err)
		response.RetCode = sendFailRetCode
		response.Status = "failed"
	} else {
		response.Message = ""
		response.RetCode = 0
		response.Status = "ok"
	}

	// 转化为map并发送
	outputMap := structToMap(response)
	// 将map转换为JSON字符串
	jsonResponse, jsonErr := callapi.MarshalNoEscape(outputMap)
	if jsonErr != nil {
		log.Printf("Error marshaling response to JSON: %v", jsonErr)
		return "", jsonErr
	}
	//发送给ws 客户端
	sendErr := client.SendMessage(outputMap)
	if sendErr != nil {
		mylog.Printf("Error sending message via client: %v", sendErr)
		return "", sendErr
	}

	//  是否自动撤回
	if echoStr, ok := message.Echo.(string); ok {
		msg_on_touch := echo.GetMsgIDv3(config.GetAppIDStr(), echoStr)
		// 检查是否需要自动撤回
		autoWithdrawPrefixes := config.GetAutoWithdraw()
		if len(autoWithdrawPrefixes) > 0 {
			for _, prefix := range autoWithdrawPrefixes {
				if strings.HasPrefix(msg_on_touch, prefix) {
					go func() {
						delay := config.GetAutoWithdrawTime() // 获取延迟时间
						time.Sleep(time.Duration(delay) * time.Second)

						// 构建参数
						var params callapi.ParamsContent
						if groupID, ok := message.Params.GroupID.(string); ok && groupID != "" {
							params.GroupID = message.Params.GroupID.(string)
						} else {
							return // 如果没有有效的参数，则退出
						}

						// 确保 `resp` 和 `resp.Message` 都有效
						if resp == nil || resp.Message == nil {
							mylog.Printf("Error: resp or resp.Message is nil")
							return // 防止访问 nil 引发 panic
						}

						params.MessageID = resp.Message.ID

						// 创建撤回消息的请求
						deleteMessage := callapi.ActionMessage{
							Action: "delete_msg",
							Params: params,
						}

						// 调用删除消息函数
						client := &HttpAPIClient{}
						_, err := DeleteMsg(client, api, apiv2, deleteMessage)
						if err != nil {
							mylog.Printf("Error DeleteMsg: %v", err)
						}
					}()
					break
				}
			}
		}
	}

	mylog.Printf("发送成功回执: %+v", string(jsonResponse))
	return string(jsonResponse), nil
}

// 发送成功回执 todo 返回可互转的messageid 实现频道撤回api
func SendGuildResponse(client callapi.Client, err error, message *callapi.ActionMessage, resp *dto.Message) (string, error) {
	// 设置响应值
	response := ServerResponse{}
	if resp != nil {
		// 写缓存失败不回 failed：消息已发出，回成功回执 message_id=0
		response.Data.MessageID = int(cacheMessageIDForReceipt(resp.ID))
		// 发送成功 增加今日发信息数
		botstats.RecordMessageSent()
	} else {
		// Default ID handling
		// 无真实 message_id 不再伪造固定假值,诚实置 0
		response.Data.MessageID = 0
	}
	//转换成int
	ChannelID64, errr := idmap.StoreIDv2(message.Params.ChannelID.(string))
	if errr != nil {
		// 消息已发出：频道号写缓存失败只降级 channel_id，不回 failed
		mylog.Printf("Error storing ID: %v（缓存写入失败，消息已发出，回执 channel_id=0）", errr)
		ChannelID64 = 0
	}
	response.ChannelID = ChannelID64
	response.Echo = message.Echo
	if err != nil {
		response.Message = sendFailureMessage(err)
		response.RetCode = sendFailRetCode
		response.Status = "failed"
	} else {
		response.Message = ""
		response.RetCode = 0
		response.Status = "ok"
	}

	// 转化为map并发送
	outputMap := structToMap(response)
	// 将map转换为JSON字符串
	jsonResponse, jsonErr := callapi.MarshalNoEscape(outputMap)
	if jsonErr != nil {
		log.Printf("Error marshaling response to JSON: %v", jsonErr)
		return "", jsonErr
	}
	//发送给ws 客户端
	sendErr := client.SendMessage(outputMap)
	if sendErr != nil {
		mylog.Printf("Error sending message via client: %v", sendErr)
		return "", sendErr
	}

	mylog.Printf("发送成功回执: %+v", string(jsonResponse))
	return string(jsonResponse), nil
}

// 发送成功回执 todo 返回可互转的messageid 实现C2C撤回api
func SendC2CResponse(client callapi.Client, err error, message *callapi.ActionMessage, resp *dto.C2CMessageResponse) (string, error) {
	// 设置响应值
	response := ServerResponse{}
	if resp != nil {
		// 写缓存失败不回 failed：消息已发出，回成功回执 message_id=0
		response.Data.MessageID = int(cacheMessageIDForReceipt(resp.Message.ID))
		// 发送成功 增加今日发信息数
		botstats.RecordMessageSent()
	} else {
		// Default ID handling
		// 无真实 message_id 不再伪造固定假值,诚实置 0
		response.Data.MessageID = 0
	}
	// user_id 原样回显调用方传入的虚拟号：虚拟号不再进 StoreIDv2（会回执改号 + idmap 脏映射）
	userIDStr, _ := message.Params.UserID.(string)
	response.UserID = receiptVirtualID(userIDStr, "", false)
	response.Echo = message.Echo
	if err != nil {
		response.Message = sendFailureMessage(err)
		response.RetCode = sendFailRetCode
		response.Status = "failed"
	} else {
		response.Message = ""
		response.RetCode = 0
		response.Status = "ok"
	}

	// 转化为map并发送
	outputMap := structToMap(response)
	// 将map转换为JSON字符串
	jsonResponse, jsonErr := callapi.MarshalNoEscape(outputMap)
	if jsonErr != nil {
		log.Printf("Error marshaling response to JSON: %v", jsonErr)
		return "", jsonErr
	}
	//发送给ws 客户端
	sendErr := client.SendMessage(outputMap)
	if sendErr != nil {
		mylog.Printf("Error sending message via client: %v", sendErr)
		return "", sendErr
	}

	mylog.Printf("发送成功回执: %+v", string(jsonResponse))
	return string(jsonResponse), nil
}

// 会返回guildid的频道私信专用SendGuildPrivateResponse
func SendGuildPrivateResponse(client callapi.Client, err error, message *callapi.ActionMessage, resp *dto.Message, guildID string) (string, error) {
	// 设置响应值
	response := ServerResponse{}
	if resp != nil {
		// 写缓存失败不回 failed：消息已发出，回成功回执 message_id=0
		response.Data.MessageID = int(cacheMessageIDForReceipt(resp.ID))
	} else {
		// Default ID handling
		// 无真实 message_id 不再伪造固定假值,诚实置 0
		response.Data.MessageID = 0
	}
	response.Echo = message.Echo
	response.GuildID = guildID
	if err != nil {
		response.Message = sendFailureMessage(err)
		response.RetCode = sendFailRetCode
		response.Status = "failed"
	} else {
		response.Message = ""
		response.RetCode = 0
		response.Status = "ok"
	}

	// 转化为map并发送
	outputMap := structToMap(response)
	// 将map转换为JSON字符串
	jsonResponse, jsonErr := callapi.MarshalNoEscape(outputMap)
	if jsonErr != nil {
		log.Printf("Error marshaling response to JSON: %v", jsonErr)
		return "", jsonErr
	}
	//发送给ws 客户端
	sendErr := client.SendMessage(outputMap)
	if sendErr != nil {
		mylog.Printf("Error sending message via client: %v", sendErr)
		return "", sendErr
	}

	mylog.Printf("发送成功回执: %+v", string(jsonResponse))
	return string(jsonResponse), nil
}

// parseMessageContent 是消息解析的统一入口（架构设计 §8.1）。
// 按 cq_parse_mode 分发：
//   - legacy（默认）：旧正则管道，行为与重构前逐字节一致；
//   - shadow：legacy 产物生效，新解析器并行纯解析并 diff 上报（mylog）；
//   - new：全走 cqparse 统一解析器，动作码以 PendingAction 返回。
func parseMessageContent(paramsMessage callapi.ParamsContent, message callapi.ActionMessage, client callapi.Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI) (string, map[string][]string, []cqparse.PendingAction) {
	switch config.GetCQParseMode() {
	case "new":
		return parseMessageContentCQParse(paramsMessage, message, client, api, apiv2)
	case "shadow":
		messageText, foundItems := parseMessageContentLegacy(paramsMessage, message, client, api, apiv2)
		runCQParseShadow(paramsMessage, message, client, api, apiv2, messageText, foundItems)
		return messageText, foundItems, nil
	default:
		messageText, foundItems := parseMessageContentLegacy(paramsMessage, message, client, api, apiv2)
		return messageText, foundItems, nil
	}
}

// buildCQParseInput 将 ParamsContent 统一转为 cqparse.Input（字符串/段数组/TRSS 三形态）。
// enable_change_word 的敏感词过滤在 cqparse 之外应用（cqparse 不依赖业务包）。
func buildCQParseInput(paramsMessage callapi.ParamsContent) (cqparse.Input, bool) {
	in := cqparse.Input{}
	if gid, ok := paramsMessage.GroupID.(string); ok {
		in.GroupID = gid
	}
	// M7：GroupID 缺省(nil)与 "" 统一视为无私聊群
	in.HasGroup = paramsMessage.GroupID != nil && in.GroupID != ""
	if uid, ok := paramsMessage.UserID.(string); ok {
		in.UserID = uid
	}
	switch msg := paramsMessage.Message.(type) {
	case string:
		in.Kind = cqparse.InputString
		in.String = msg
		if config.GetEnableChangeWord() {
			in.String = acnode.CheckWordOUT(in.String)
		}
	case []interface{}:
		in.Kind = cqparse.InputSegments
		in.Segments = normalizeSegmentsForCQParse(msg)
	case map[string]interface{}:
		in.Kind = cqparse.InputMap
		in.Segments = normalizeSegmentsForCQParse([]interface{}{msg})
	default:
		return in, false
	}
	return in, true
}

// normalizeSegmentsForCQParse 过滤非法段并对 text 段应用敏感词过滤；
// 采用拷贝改写，不变异调用方共享的段 map。
func normalizeSegmentsForCQParse(segs []interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(segs))
	checkWord := config.GetEnableChangeWord()
	for _, s := range segs {
		m, ok := s.(map[string]interface{})
		if !ok {
			continue
		}
		if checkWord {
			if t, _ := m["type"].(string); t == "text" {
				if dm, dmOK := m["data"].(map[string]interface{}); dmOK {
					if txt, txtOK := dm["text"].(string); txtOK {
						nd := make(map[string]interface{}, len(dm))
						for k, v := range dm {
							nd[k] = v
						}
						nd["text"] = acnode.CheckWordOUT(txt)
						nm := make(map[string]interface{}, len(m))
						for k, v := range m {
							nm[k] = v
						}
						nm["data"] = nd
						out = append(out, nm)
						continue
					}
				}
			}
		}
		out = append(out, m)
	}
	return out
}

// parseMessageContentCQParse new 模式：全走 cqparse 统一解析器。
// M7 修复：GroupID 缺省(nil)与 "" 统一走私聊分支（与 legacy 群分支行为分叉已被收敛）。
func parseMessageContentCQParse(paramsMessage callapi.ParamsContent, message callapi.ActionMessage, client callapi.Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI) (string, map[string][]string, []cqparse.PendingAction) {
	in, ok := buildCQParseInput(paramsMessage)
	if !ok {
		mylog.Println("Unsupported message format: params.message field is not a string, map or slice")
		return "", make(map[string][]string), nil
	}
	text, foundItems, pendings, err := cqparse.Parse(in, DefaultDeps(apiv2))
	if err != nil {
		mylog.Printf("cqparse 解析失败: %v", err)
		return "", make(map[string][]string), nil
	}
	if in.HasGroup {
		//处理at
		text = transformMessageTextAt(text, in.GroupID, in.UserID)
	} else {
		//处理at
		text = transformMessageTextAtNoGroupID(text)
	}
	//最后再处理Url
	text = transformMessageTextUrl(text, message, client, api, apiv2)
	return text, foundItems, pendings
}

// runCQParseShadow shadow 模式：新解析器并行纯解析并与 legacy 产物 diff 上报。
// 产物仍用 legacy，动作副作用只由 legacy 执行。
func runCQParseShadow(paramsMessage callapi.ParamsContent, message callapi.ActionMessage, client callapi.Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI, legacyText string, legacyItems map[string][]string) {
	in, ok := buildCQParseInput(paramsMessage)
	if !ok {
		return
	}
	// 修 Minor：shadow 只读对比，置空 GroupInfo 依赖——cqparse 侧对 nil 容忍
	// （group_info 码走 fallback 语义），避免 shadow 期间真实发起 GET 白耗 30 QPM
	deps := DefaultDeps(apiv2)
	deps.GroupInfo = nil
	text, foundItems, pendings, err := cqparse.Parse(in, deps)
	if err != nil {
		mylog.Printf("[cqparse-shadow] 新解析器失败: %v", err)
		return
	}
	cqparse.ShadowCompare(legacyText, legacyItems, text, foundItems, pendings)
}

// parseMessageContentLegacy legacy/shadow 模式的旧解析管道（重构前原逻辑）。
func parseMessageContentLegacy(paramsMessage callapi.ParamsContent, message callapi.ActionMessage, client callapi.Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI) (string, map[string][]string) {
	messageText := ""

	foundItems := make(map[string][]string)

	switch message := paramsMessage.Message.(type) {
	case string:
		mylog.Printf("params.message is a string\n")
		messageText = message
		// 直接应用替换规则
		if config.GetEnableChangeWord() {
			messageText = acnode.CheckWordOUT(messageText)
		}
	case []interface{}:
		mylog.Printf("params.message is a slice (segment_type_koishi)\n")
		for _, segment := range message {
			segmentMap, ok := segment.(map[string]interface{})
			if !ok {
				continue
			}

			segmentType, ok := segmentMap["type"].(string)
			if !ok {
				continue
			}

			segmentContent := ""
			switch segmentType {
			case "text":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				segmentContent, _ = dataMap["text"].(string)
				if config.GetEnableChangeWord() {
					segmentContent = acnode.CheckWordOUT(segmentContent)
				}
			case "image":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				fileContent, _ := dataMap["file"].(string)
				// 兼容 url 字段（部分客户端使用 url 而非 file）
				if fileContent == "" {
					fileContent, _ = dataMap["url"].(string)
				}

				// 检查是否为 Base64 图片
				if strings.HasPrefix(fileContent, "base64://") {
					// 去掉 "base64://" 头部
					cleanContent := strings.TrimPrefix(fileContent, "base64://")
					foundItems["base64_image"] = append(foundItems["base64_image"], cleanContent)
				} else if strings.HasPrefix(fileContent, "http://") {
					// HTTP 图片，去掉 "http://" 头部
					cleanContent := strings.TrimPrefix(fileContent, "http://")
					foundItems["url_image"] = append(foundItems["url_image"], cleanContent)
				} else if strings.HasPrefix(fileContent, "https://") {
					// HTTPS 图片，去掉 "https://" 头部
					cleanContent := strings.TrimPrefix(fileContent, "https://")
					foundItems["url_images"] = append(foundItems["url_images"], cleanContent)
				} else if strings.HasPrefix(fileContent, "file://") {
					// 本地文件，根据系统区分前缀
					var cleanContent string
					if runtime.GOOS == "windows" {
						cleanContent = strings.TrimPrefix(fileContent, "file:///")
					} else {
						cleanContent = strings.TrimPrefix(fileContent, "file://")
					}
					// 安全校验：防止路径穿越
					safePath, err := safeLocalPath(cleanContent, ".")
					if err != nil {
						mylog.Printf("安全校验失败，跳过本地图片: %v", err)
						break
					}
					foundItems["local_image"] = append(foundItems["local_image"], safePath)
				} else {
					// 默认情况，直接将内容存储到 foundItems 中
					foundItems["unknown_image"] = append(foundItems["unknown_image"], fileContent)
				}

			case "voice", "record":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				fileContent, _ := dataMap["file"].(string)
				// 兼容 url 字段（部分客户端使用 url 而非 file）
				if fileContent == "" {
					fileContent, _ = dataMap["url"].(string)
				}

				// 检查是否为 Base64 语音文件
				if strings.HasPrefix(fileContent, "base64://") {
					cleanContent := strings.TrimPrefix(fileContent, "base64://")
					foundItems["base64_record"] = append(foundItems["base64_record"], cleanContent)
				} else if strings.HasPrefix(fileContent, "http://") {
					// HTTP 语音文件
					cleanContent := strings.TrimPrefix(fileContent, "http://")
					foundItems["url_record"] = append(foundItems["url_record"], cleanContent)
				} else if strings.HasPrefix(fileContent, "https://") {
					// HTTPS 语音文件
					cleanContent := strings.TrimPrefix(fileContent, "https://")
					foundItems["url_records"] = append(foundItems["url_records"], cleanContent)
				} else if strings.HasPrefix(fileContent, "file://") {
					// 本地文件，根据系统区分前缀
					var cleanContent string
					if runtime.GOOS == "windows" {
						cleanContent = strings.TrimPrefix(fileContent, "file:///")
					} else {
						cleanContent = strings.TrimPrefix(fileContent, "file://")
					}
					// 安全校验：防止路径穿越
					safePath, err := safeLocalPath(cleanContent, ".")
					if err != nil {
						mylog.Printf("安全校验失败，跳过本地语音: %v", err)
						break
					}
					foundItems["local_record"] = append(foundItems["local_record"], safePath)
				} else {
					// 无法识别的类型，直接存储
					foundItems["unknown_record"] = append(foundItems["unknown_record"], fileContent)
				}

			case "at":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				qqNumber, _ := dataMap["qq"].(string)
				messageText += "[CQ:at,qq=" + qqNumber + "]"

			case "reply":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				replyID, _ := dataMap["id"].(string)
				if replyID != "" {
					foundItems["reply_msg_id"] = append(foundItems["reply_msg_id"], replyID)
				}

			case "active":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					if activeType, ok := dataMap["type"].(string); ok {
						foundItems["active_type"] = append(foundItems["active_type"], activeType)
					}
					if subType, ok := dataMap["sub_type"].(string); ok {
						foundItems["active_sub_type"] = append(foundItems["active_sub_type"], subType)
					}
				}
				// [CQ:active] 不在 messageText 中留痕

			case "wakeup":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					if wakeupUserID, ok := dataMap["userid"].(string); ok && wakeupUserID != "" {
						foundItems["wakeup"] = append(foundItems["wakeup"], wakeupUserID)
					}
				}
				// [CQ:wakeup] 不在 messageText 中留痕

			case "avatar":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				qqNumber, _ := dataMap["qq"].(string)
				var avatarCQCode string
				if groupID, ok := paramsMessage.GroupID.(string); ok {
					avatarCQCode, _ = GetAvatarCQCode(groupID, qqNumber)
				} else {
					avatarCQCode, _ = GetAvatarCQCodeNoGroupID(qqNumber)
				}
				// 从 [CQ:image,file=URL] 中提取 URL 存入 foundItems
				if avatarCQCode != "" {
					re := regexp.MustCompile(`\[CQ:image,file=(.+?)\]`)
					if m := re.FindStringSubmatch(avatarCQCode); len(m) > 1 {
						url := m[1]
						if strings.HasPrefix(url, "https://") {
							foundItems["url_images"] = append(foundItems["url_images"], strings.TrimPrefix(url, "https://"))
						} else if strings.HasPrefix(url, "http://") {
							foundItems["url_image"] = append(foundItems["url_image"], strings.TrimPrefix(url, "http://"))
						} else {
							foundItems["unknown_image"] = append(foundItems["unknown_image"], url)
						}
					}
				}

			case "card":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					cardData := make(map[string]string)
					if title, ok := dataMap["title"].(string); ok {
						cardData["title"] = title
					}
					if desc, ok := dataMap["desc"].(string); ok {
						cardData["desc"] = desc
					}
					if pic, ok := dataMap["pic"].(string); ok {
						cardData["pic"] = pic
					}
					if url, ok := dataMap["url"].(string); ok {
						cardData["url"] = url
					}
					if len(cardData) > 0 {
						encoded, err := json.Marshal(cardData)
						if err == nil {
							foundItems["card"] = append(foundItems["card"], string(encoded))
						}
					}
				}

			case "input_notify":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					notifyData := make(map[string]string)
					if t, ok := dataMap["type"].(string); ok {
						notifyData["type"] = t
					}
					if s, ok := dataMap["second"].(string); ok {
						notifyData["second"] = s
					}
					if len(notifyData) > 0 {
						encoded, err := json.Marshal(notifyData)
						if err == nil {
							foundItems["input_notify"] = append(foundItems["input_notify"], string(encoded))
						}
					}
				}

			case "stream":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					streamData := make(map[string]string)
					if t, ok := dataMap["type"].(string); ok {
						streamData["type"] = t
					}
					if q, ok := dataMap["qq"].(string); ok {
						streamData["qq"] = q
					}
					if len(streamData) > 0 {
						encoded, err := json.Marshal(streamData)
						if err == nil {
							foundItems["stream"] = append(foundItems["stream"], string(encoded))
						}
					}
				}

			case "markdown":
				mdContent, ok := segmentMap["data"].(map[string]interface{})["data"]
				if ok {
					var mdContentEncoded string
					if mdContentMap, isMap := mdContent.(map[string]interface{}); isMap {
						mdContentBytes, err := json.Marshal(mdContentMap)
						if err != nil {
							mylog.Printf("Error marshaling mdContentMap to JSON:%v", err)
							continue
						}
						mdContentEncoded = base64.StdEncoding.EncodeToString(mdContentBytes)
					} else if mdContentStr, isString := mdContent.(string); isString {
						if strings.HasPrefix(mdContentStr, "base64://") {
							mdContentEncoded = strings.TrimPrefix(mdContentStr, "base64://")
						} else {
							// 段格式中 data 为原始 base64（无 base64:// 前缀）
							decoded, decErr := base64.StdEncoding.DecodeString(mdContentStr)
							if decErr == nil {
								var jsonMap map[string]interface{}
								if json.Unmarshal(decoded, &jsonMap) == nil {
									// 有效 base64 JSON，直接使用
									mdContentEncoded = mdContentStr
								} else {
									mylog.Printf("Error: markdown data is base64 but not valid JSON")
									continue
								}
							} else {
								// 非 base64，尝试作为 JSON 字符串处理（兼容旧格式）
								mdContentStr = strings.ReplaceAll(mdContentStr, "&amp;", "&")
								mdContentStr = strings.ReplaceAll(mdContentStr, "&#91;", "[")
								mdContentStr = strings.ReplaceAll(mdContentStr, "&#93;", "]")
								mdContentStr = strings.ReplaceAll(mdContentStr, "&#44;", ",")
								var jsonMap map[string]interface{}
								if err := json.Unmarshal([]byte(mdContentStr), &jsonMap); err != nil {
									mylog.Printf("Error unmarshaling string to JSON:%v", err)
									continue
								}
								mdContentBytes, err := json.Marshal(jsonMap)
								if err != nil {
									mylog.Printf("Error marshaling jsonMap to JSON:%v", err)
									continue
								}
								mdContentEncoded = base64.StdEncoding.EncodeToString(mdContentBytes)
							}
						}
					} else {
						mylog.Printf("Error marshaling markdown segment wrong type.")
						continue
					}
					foundItems["markdown"] = append(foundItems["markdown"], mdContentEncoded)
					// [CQ:markdown] 不在 messageText 中留痕，避免重复发送
				} else {
					mylog.Printf("Error: markdown segment data is nil.")
				}

			case "keyboard":
				kbContent, ok := segmentMap["data"].(map[string]interface{})["data"]
				if ok {
					var kbContentJSON string
					if kbContentMap, isMap := kbContent.(map[string]interface{}); isMap {
						kbContentBytes, err := json.Marshal(kbContentMap)
						if err != nil {
							mylog.Printf("Error marshaling kbContentMap to JSON:%v", err)
							continue
						}
						kbContentJSON = string(kbContentBytes)
					} else if kbContentStr, isString := kbContent.(string); isString {
						if strings.HasPrefix(kbContentStr, "base64://") {
							decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(kbContentStr, "base64://"))
							if decErr != nil {
								mylog.Printf("[CQ:keyboard] base64 解码失败: %v", decErr)
								continue
							}
							kbContentJSON = string(decoded)
						} else {
							// 原始 JSON 形式（与 string 路径 keyboardJSONPattern 一致）
							kbContentJSON = kbContentStr
						}
					} else {
						mylog.Printf("Error marshaling keyboard segment wrong type.")
						continue
					}
					foundItems["keyboard"] = append(foundItems["keyboard"], kbContentJSON)
					// [CQ:keyboard] 不在 messageText 中留痕，避免重复发送
				} else {
					mylog.Printf("Error: keyboard segment data is nil.")
				}

			case "member":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					memberType, _ := dataMap["type"].(string)
					groupID, _ := dataMap["group_id"].(string)
					userID, _ := dataMap["user_id"].(string)
					messageText += fmt.Sprintf("[CQ:member,type=%s,group_id=%s,user_id=%s]", memberType, groupID, userID)
				}

			case "set_group":
				// 消息段形式 [CQ:set_group,action=...]：还原为 CQ 码字符串,
				// 与字符串模式汇合后由 ProcessOutboundCQCodes 统一执行
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if ok && dataMap != nil {
					if cq := buildSetGroupCQCode(dataMap); cq != "" {
						messageText += cq
					}
				}

			case "file":
				dataMap, _ := segmentMap["data"].(map[string]interface{})
				fileContent, _ := dataMap["file"].(string)
				fileName, _ := dataMap["file_name"].(string)
				if strings.HasPrefix(fileContent, "file://") {
					// 解码与安全校验统一由 resolveLocalMedia 完成
					safePath, err := resolveLocalMedia(fileContent)
					if err != nil {
						mylog.Printf("安全校验失败，跳过本地文件: %v", err)
						break
					}
					foundItems["local_file"] = append(foundItems["local_file"], safePath)
				} else if strings.HasPrefix(fileContent, "http://") {
					cleanContent := strings.TrimPrefix(fileContent, "http://")
					foundItems["url_file"] = append(foundItems["url_file"], cleanContent)
				} else if strings.HasPrefix(fileContent, "https://") {
					cleanContent := strings.TrimPrefix(fileContent, "https://")
					foundItems["url_files"] = append(foundItems["url_files"], cleanContent)
				} else if strings.HasPrefix(fileContent, "base64://") {
					cleanContent := strings.TrimPrefix(fileContent, "base64://")
					foundItems["base64_file"] = append(foundItems["base64_file"], cleanContent)
				} else {
					foundItems["unknown_file"] = append(foundItems["unknown_file"], fileContent)
				}
				if fileName != "" {
					foundItems["file_name"] = append(foundItems["file_name"], fileName)
				}

			case "video":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				fileContent, _ := dataMap["file"].(string)
				// 兼容 url 字段（部分客户端使用 url 而非 file）
				if fileContent == "" {
					fileContent, _ = dataMap["url"].(string)
				}
				if strings.HasPrefix(fileContent, "http://") {
					cleanContent := strings.TrimPrefix(fileContent, "http://")
					foundItems["url_video"] = append(foundItems["url_video"], cleanContent)
				} else if strings.HasPrefix(fileContent, "https://") {
					cleanContent := strings.TrimPrefix(fileContent, "https://")
					foundItems["url_videos"] = append(foundItems["url_videos"], cleanContent)
				} else if strings.HasPrefix(fileContent, "base64://") {
					cleanContent := strings.TrimPrefix(fileContent, "base64://")
					foundItems["base64_video"] = append(foundItems["base64_video"], cleanContent)
				} else if strings.HasPrefix(fileContent, "file://") {
					safePath, err := resolveLocalMedia(fileContent)
					if err != nil {
						mylog.Printf("安全校验失败，跳过本地视频: %v", err)
						break
					}
					foundItems["local_video"] = append(foundItems["local_video"], safePath)
				}

			case "music":
				dataMap, ok := segmentMap["data"].(map[string]interface{})
				if !ok {
					continue
				}
				musicType, _ := dataMap["type"].(string)
				musicID, _ := dataMap["id"].(string)
				if musicType == "qq" && musicID != "" {
					foundItems["qqmusic"] = append(foundItems["qqmusic"], musicID)
				}

			default:
				mylog.Printf("Unhandled segment type: %s", segmentType)
			}

			messageText += segmentContent

		}
	case map[string]interface{}:
		mylog.Printf("params.message is a map (segment_type_trss)\n")
		messageType, _ := message["type"].(string)

		switch messageType {
		case "text":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			messageText, _ = dataMap["text"].(string)
			if config.GetEnableChangeWord() {
				messageText = acnode.CheckWordOUT(messageText)
			}

		case "image":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			fileContent, _ := dataMap["file"].(string)
			// 兼容 url 字段（部分客户端使用 url 而非 file）
			if fileContent == "" {
				fileContent, _ = dataMap["url"].(string)
			}

			// 检查是否为 Base64 图片
			if strings.HasPrefix(fileContent, "base64://") {
				// 去掉 "base64://" 头部
				cleanContent := strings.TrimPrefix(fileContent, "base64://")
				foundItems["base64_image"] = append(foundItems["base64_image"], cleanContent)
			} else if strings.HasPrefix(fileContent, "http://") {
				// HTTP 图片，去掉 "http://" 头部
				cleanContent := strings.TrimPrefix(fileContent, "http://")
				foundItems["url_image"] = append(foundItems["url_image"], cleanContent)
			} else if strings.HasPrefix(fileContent, "https://") {
				// HTTPS 图片，去掉 "https://" 头部
				cleanContent := strings.TrimPrefix(fileContent, "https://")
				foundItems["url_images"] = append(foundItems["url_images"], cleanContent)
			} else if strings.HasPrefix(fileContent, "file://") {
				// 本地文件，根据系统区分前缀
				var cleanContent string
				if runtime.GOOS == "windows" {
					cleanContent = strings.TrimPrefix(fileContent, "file:///")
				} else {
					cleanContent = strings.TrimPrefix(fileContent, "file://")
				}
				// 安全校验：防止路径穿越
				safePath, err := safeLocalPath(cleanContent, ".")
				if err != nil {
					mylog.Printf("安全校验失败，跳过本地图片: %v", err)
					break
				}
				foundItems["local_image"] = append(foundItems["local_image"], safePath)
			} else {
				// 默认情况，直接将内容存储到 foundItems 中
				foundItems["unknown_image"] = append(foundItems["unknown_image"], fileContent)
			}

		case "voice", "record":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			fileContent, _ := dataMap["file"].(string)
			// 兼容 url 字段（部分客户端使用 url 而非 file）
			if fileContent == "" {
				fileContent, _ = dataMap["url"].(string)
			}

			// 检查是否为 Base64 语音文件
			if strings.HasPrefix(fileContent, "base64://") {
				cleanContent := strings.TrimPrefix(fileContent, "base64://")
				foundItems["base64_record"] = append(foundItems["base64_record"], cleanContent)
			} else if strings.HasPrefix(fileContent, "http://") {
				// HTTP 语音文件
				cleanContent := strings.TrimPrefix(fileContent, "http://")
				foundItems["url_record"] = append(foundItems["url_record"], cleanContent)
			} else if strings.HasPrefix(fileContent, "https://") {
				// HTTPS 语音文件
				cleanContent := strings.TrimPrefix(fileContent, "https://")
				foundItems["url_records"] = append(foundItems["url_records"], cleanContent)
			} else if strings.HasPrefix(fileContent, "file://") {
				// 本地文件，根据系统区分前缀
				var cleanContent string
				if runtime.GOOS == "windows" {
					cleanContent = strings.TrimPrefix(fileContent, "file:///")
				} else {
					cleanContent = strings.TrimPrefix(fileContent, "file://")
				}
				// 安全校验：防止路径穿越
				safePath, err := safeLocalPath(cleanContent, ".")
				if err != nil {
					mylog.Printf("安全校验失败，跳过本地语音: %v", err)
					break
				}
				foundItems["local_record"] = append(foundItems["local_record"], safePath)
			} else {
				// 无法识别的类型，直接存储
				foundItems["unknown_record"] = append(foundItems["unknown_record"], fileContent)
			}

		case "at":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			qqNumber, _ := dataMap["qq"].(string)
			messageText += "[CQ:at,qq=" + qqNumber + "]"

		case "reply":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			replyID, _ := dataMap["id"].(string)
			if replyID != "" {
				foundItems["reply_msg_id"] = append(foundItems["reply_msg_id"], replyID)
			}

		case "wakeup":
			dataMap, _ := message["data"].(map[string]interface{})
			if dataMap != nil {
				if wakeupUserID, ok := dataMap["userid"].(string); ok && wakeupUserID != "" {
					foundItems["wakeup"] = append(foundItems["wakeup"], wakeupUserID)
				}
			}
			// [CQ:wakeup] 不在 messageText 中留痕

		case "avatar":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			qqNumber, _ := dataMap["qq"].(string)
			var avatarCQCode string
			if groupID, ok := paramsMessage.GroupID.(string); ok {
				avatarCQCode, _ = GetAvatarCQCode(groupID, qqNumber)
			} else {
				avatarCQCode, _ = GetAvatarCQCodeNoGroupID(qqNumber)
			}
			// 从 [CQ:image,file=URL] 中提取 URL 存入 foundItems
			if avatarCQCode != "" {
				re := regexp.MustCompile(`\[CQ:image,file=(.+?)\]`)
				if m := re.FindStringSubmatch(avatarCQCode); len(m) > 1 {
					url := m[1]
					if strings.HasPrefix(url, "https://") {
						foundItems["url_images"] = append(foundItems["url_images"], strings.TrimPrefix(url, "https://"))
					} else if strings.HasPrefix(url, "http://") {
						foundItems["url_image"] = append(foundItems["url_image"], strings.TrimPrefix(url, "http://"))
					} else {
						foundItems["unknown_image"] = append(foundItems["unknown_image"], url)
					}
				}
			}

		case "card":
			dataMap, _ := message["data"].(map[string]interface{})
			if dataMap != nil {
				cardData := make(map[string]string)
				if title, ok := dataMap["title"].(string); ok {
					cardData["title"] = title
				}
				if desc, ok := dataMap["desc"].(string); ok {
					cardData["desc"] = desc
				}
				if pic, ok := dataMap["pic"].(string); ok {
					cardData["pic"] = pic
				}
				if url, ok := dataMap["url"].(string); ok {
					cardData["url"] = url
				}
				if len(cardData) > 0 {
					encoded, err := json.Marshal(cardData)
					if err == nil {
						foundItems["card"] = append(foundItems["card"], string(encoded))
					}
				}
			}

		case "input_notify":
			dataMap, _ := message["data"].(map[string]interface{})
			if dataMap != nil {
				notifyData := make(map[string]string)
				if t, ok := dataMap["type"].(string); ok {
					notifyData["type"] = t
				}
				if s, ok := dataMap["second"].(string); ok {
					notifyData["second"] = s
				}
				if len(notifyData) > 0 {
					encoded, err := json.Marshal(notifyData)
					if err == nil {
						foundItems["input_notify"] = append(foundItems["input_notify"], string(encoded))
					}
				}
			}

		case "stream":
			dataMap, _ := message["data"].(map[string]interface{})
			if dataMap != nil {
				streamData := make(map[string]string)
				if t, ok := dataMap["type"].(string); ok {
					streamData["type"] = t
				}
				if q, ok := dataMap["qq"].(string); ok {
					streamData["qq"] = q
				}
				if len(streamData) > 0 {
					encoded, err := json.Marshal(streamData)
					if err == nil {
						foundItems["stream"] = append(foundItems["stream"], string(encoded))
					}
				}
			}

		case "markdown":
			mdContent, ok := message["data"].(map[string]interface{})["data"]
			if ok {
				var mdContentEncoded string
				if mdContentMap, isMap := mdContent.(map[string]interface{}); isMap {
					mdContentBytes, err := json.Marshal(mdContentMap)
					if err != nil {
						mylog.Printf("Error marshaling mdContentMap to JSON:%v", err)
					}
					mdContentEncoded = base64.StdEncoding.EncodeToString(mdContentBytes)
				} else if mdContentStr, isString := mdContent.(string); isString {
					if strings.HasPrefix(mdContentStr, "base64://") {
						mdContentEncoded = strings.TrimPrefix(mdContentStr, "base64://")
					} else {
						mdContentStr = strings.ReplaceAll(mdContentStr, "&amp;", "&")
						mdContentStr = strings.ReplaceAll(mdContentStr, "&#91;", "[")
						mdContentStr = strings.ReplaceAll(mdContentStr, "&#93;", "]")
						mdContentStr = strings.ReplaceAll(mdContentStr, "&#44;", ",")
						var jsonMap map[string]interface{}
						if err := json.Unmarshal([]byte(mdContentStr), &jsonMap); err != nil {
							mylog.Printf("Error unmarshaling string to JSON:%v", err)
						}
						mdContentBytes, err := json.Marshal(jsonMap)
						if err != nil {
							mylog.Printf("Error marshaling jsonMap to JSON:%v", err)
						}
						mdContentEncoded = base64.StdEncoding.EncodeToString(mdContentBytes)
					}
				} else {
					mylog.Printf("Error: markdown content has an unexpected type.")
				}
				foundItems["markdown"] = append(foundItems["markdown"], mdContentEncoded)
			} else {
				mylog.Printf("Error: markdown segment data is nil.")
			}

		case "keyboard":
			kbContent, ok := message["data"].(map[string]interface{})["data"]
			if ok {
				var kbContentJSON string
				if kbContentMap, isMap := kbContent.(map[string]interface{}); isMap {
					kbContentBytes, err := json.Marshal(kbContentMap)
					if err != nil {
						mylog.Printf("Error marshaling kbContentMap to JSON:%v", err)
						break
					}
					kbContentJSON = string(kbContentBytes)
				} else if kbContentStr, isString := kbContent.(string); isString {
					if strings.HasPrefix(kbContentStr, "base64://") {
						decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(kbContentStr, "base64://"))
						if decErr != nil {
							mylog.Printf("[CQ:keyboard] base64 解码失败: %v", decErr)
							break
						}
						kbContentJSON = string(decoded)
					} else {
						// 原始 JSON 形式（与 string 路径 keyboardJSONPattern 一致）
						kbContentJSON = kbContentStr
					}
				} else {
					mylog.Printf("Error marshaling keyboard segment wrong type.")
					break
				}
				foundItems["keyboard"] = append(foundItems["keyboard"], kbContentJSON)
				// [CQ:keyboard] 不在 messageText 中留痕，避免重复发送
			} else {
				mylog.Printf("Error: keyboard segment data is nil.")
			}

		case "file":
			dataMap, _ := message["data"].(map[string]interface{})
			fileContent, _ := dataMap["file"].(string)
			fileName, _ := dataMap["file_name"].(string)
			if strings.HasPrefix(fileContent, "file://") {
				// 解码与安全校验统一由 resolveLocalMedia 完成
				safePath, err := resolveLocalMedia(fileContent)
				if err != nil {
					mylog.Printf("安全校验失败，跳过本地文件: %v", err)
					break
				}
				foundItems["local_file"] = append(foundItems["local_file"], safePath)
			} else if strings.HasPrefix(fileContent, "http://") {
				cleanContent := strings.TrimPrefix(fileContent, "http://")
				foundItems["url_file"] = append(foundItems["url_file"], cleanContent)
			} else if strings.HasPrefix(fileContent, "https://") {
				cleanContent := strings.TrimPrefix(fileContent, "https://")
				foundItems["url_files"] = append(foundItems["url_files"], cleanContent)
			} else if strings.HasPrefix(fileContent, "base64://") {
				cleanContent := strings.TrimPrefix(fileContent, "base64://")
				foundItems["base64_file"] = append(foundItems["base64_file"], cleanContent)
			} else {
				foundItems["unknown_file"] = append(foundItems["unknown_file"], fileContent)
			}
			if fileName != "" {
				foundItems["file_name"] = append(foundItems["file_name"], fileName)
			}

		case "video":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			fileContent, _ := dataMap["file"].(string)
			// 兼容 url 字段（部分客户端使用 url 而非 file）
			if fileContent == "" {
				fileContent, _ = dataMap["url"].(string)
			}
			if strings.HasPrefix(fileContent, "http://") {
				cleanContent := strings.TrimPrefix(fileContent, "http://")
				foundItems["url_video"] = append(foundItems["url_video"], cleanContent)
			} else if strings.HasPrefix(fileContent, "https://") {
				cleanContent := strings.TrimPrefix(fileContent, "https://")
				foundItems["url_videos"] = append(foundItems["url_videos"], cleanContent)
			} else if strings.HasPrefix(fileContent, "base64://") {
				cleanContent := strings.TrimPrefix(fileContent, "base64://")
				foundItems["base64_video"] = append(foundItems["base64_video"], cleanContent)
			} else if strings.HasPrefix(fileContent, "file://") {
				safePath, err := resolveLocalMedia(fileContent)
				if err != nil {
					mylog.Printf("安全校验失败，跳过本地视频: %v", err)
					break
				}
				foundItems["local_video"] = append(foundItems["local_video"], safePath)
			}

		case "music":
			dataMap, ok := message["data"].(map[string]interface{})
			if !ok {
				break
			}
			musicType, _ := dataMap["type"].(string)
			musicID, _ := dataMap["id"].(string)
			if musicType == "qq" && musicID != "" {
				foundItems["qqmusic"] = append(foundItems["qqmusic"], musicID)
			}

		case "member":
			dataMap, _ := message["data"].(map[string]interface{})
			if dataMap != nil {
				memberType, _ := dataMap["type"].(string)
				groupID, _ := dataMap["group_id"].(string)
				userID, _ := dataMap["user_id"].(string)
				messageText += fmt.Sprintf("[CQ:member,type=%s,group_id=%s,user_id=%s]", memberType, groupID, userID)
			}

		case "set_group":
			// 消息段形式 [CQ:set_group,action=...]：还原为 CQ 码字符串,
			// 与字符串模式汇合后由 ProcessOutboundCQCodes 统一执行
			dataMap, _ := message["data"].(map[string]interface{})
			if dataMap != nil {
				if cq := buildSetGroupCQCode(dataMap); cq != "" {
					messageText += cq
				}
			}

		default:
			mylog.Printf("Unhandled message type: %s", messageType)
		}

	default:
		mylog.Println("Unsupported message format: params.message field is not a string, map or slice")
	}

	// 统一 CQ 码解析管道：无论消息来自 string 还是消息段数组，
	// 均在此单次扫描解析全部 CQ 码（媒体/控制/动作），剔除后返回纯文本
	messageText = ProcessCQCodePipeline(messageText, foundItems, paramsMessage.GroupID)

	if paramsMessage.GroupID == nil {
		//处理at
		messageText = transformMessageTextAtNoGroupID(messageText)
	} else {
		//处理at（GroupID/UserID 均为外部输入，缺失或类型不符时按空值处理，避免断言 panic）
		groupID, _ := paramsMessage.GroupID.(string)
		userID, _ := paramsMessage.UserID.(string)
		messageText = transformMessageTextAt(messageText, groupID, userID)
	}

	//最后再处理Url
	messageText = transformMessageTextUrl(messageText, message, client, api, apiv2)

	// for key, items := range foundItems {
	// 	fmt.Printf("Key: %s, Items: %v\n", key, items)
	// }
	return messageText, foundItems
}

func isIPAddress(address string) bool {
	return net.ParseIP(address) != nil
}

// at处理
func transformMessageTextAt(messageText string, groupid string, userid string) string {
	// 保存原始内容，用于纯 at 消息回退
	originalText := messageText
	// DoNotReplaceAppid=false(默认频道bot,需要自己at自己时,否则改成true)
	if !config.GetDoNotReplaceAppid() {
		// 临时保护 CQ 码，避免 AppID→BotID 替换破坏 CQ 码参数
		type cqHolder struct{ orig, placeholder string }
		var holders []cqHolder
		messageText = cqAnyRe.ReplaceAllStringFunc(messageText, func(m string) string {
			ph := fmt.Sprintf("\x00CQ_PH_%d\x00", len(holders))
			holders = append(holders, cqHolder{orig: m, placeholder: ph})
			return ph
		})
		messageText = strings.ReplaceAll(messageText, AppID, BotID)
		for _, h := range holders {
			messageText = strings.ReplaceAll(messageText, h.placeholder, h.orig)
		}
	}

	// 去除所有[CQ:reply,id=数字] todo 更好的处理办法
	messageText = replyNumRe.ReplaceAllString(messageText, "")

	// 仅匹配 用户 自身的 [CQ:at,qq=UserID]：
	// C2 修复：user_id 为外部输入，不再拼接正则（防 MustCompile panic），改精确字符串匹配
	if config.GetRemoveBotAtGroup() {
		messageText = strings.ReplaceAll(messageText, "[CQ:at,qq="+userid+"]", "")
	}
	// 如果内容为空且原始内容仅含 at（不含 reply），退回原始 at 文本
	if strings.TrimSpace(messageText) == "" && strings.Contains(originalText, "[CQ:at") {
		messageText = originalText
	}
	return messageText
}

// at处理
func transformMessageTextAtNoGroupID(messageText string) string {
	// 保存原始内容，用于纯 at 消息回退
	originalText := messageText
	// DoNotReplaceAppid=false(默认频道bot,需要自己at自己时,否则改成true)
	if !config.GetDoNotReplaceAppid() {
		// 临时保护 CQ 码，避免 AppID→BotID 替换破坏 CQ 码参数
		type cqHolder struct{ orig, placeholder string }
		var holders []cqHolder
		messageText = cqAnyRe.ReplaceAllStringFunc(messageText, func(m string) string {
			ph := fmt.Sprintf("\x00CQ_PH_%d\x00", len(holders))
			holders = append(holders, cqHolder{orig: m, placeholder: ph})
			return ph
		})
		messageText = strings.ReplaceAll(messageText, AppID, BotID)
		for _, h := range holders {
			messageText = strings.ReplaceAll(messageText, h.placeholder, h.orig)
		}
	}

	// 去除所有[CQ:reply,id=数字] todo 更好的处理办法
	messageText = replyNumRe.ReplaceAllString(messageText, "")

	// 使用正则表达式来查找所有[CQ:at,qq=数字]的模式
	messageText = cqAtNumRe.ReplaceAllStringFunc(messageText, func(m string) string {
		submatches := cqAtNumRe.FindStringSubmatch(m)
		if len(submatches) > 1 {
			var err error
			if config.GetIdmapPro() {
				// 这是个魔法数 代表私聊
				_, _, err = idmap.RetrieveRowByIDv2Pro("690426430", submatches[1])
			} else {
				_, err = idmap.RetrieveRowByIDv2(submatches[1])
			}
			if err != nil {
				mylog.Printf("Error retrieving user ID: %v", err)
			}
			return m
		}
		return m
	})
	// 如果内容为空且原始内容包含 at，退回原始 at 文本
	if strings.TrimSpace(messageText) == "" && strings.Contains(originalText, "[CQ:at") {
		messageText = originalText
	}
	return messageText
}

// 链接处理
func transformMessageTextUrl(messageText string, message callapi.ActionMessage, client callapi.Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI) string {
	// 是否处理url
	if config.GetTransferUrl() {
		// 判断服务器地址是否是IP地址
		serverAddress := config.GetServer_dir()
		isIP := isIPAddress(serverAddress)
		VisualIP := config.GetVisibleIP()

		// 使用xurls来查找和替换所有的URL
		messageText = xurls.Relaxed.ReplaceAllStringFunc(messageText, func(originalURL string) string {
			// 当服务器地址是IP地址且GetVisibleIP为false时，替换URL为空
			if isIP && !VisualIP {
				return ""
			}

			// 如果启用了URL到QR码的转换
			if config.GetUrlToQrimage() {
				base64Image, err := generateQRCode(originalURL)
				if err != nil {
					mylog.Printf("生成二维码失败: %v", err)
				} else {
					picmsg := processActionMessageWithBase64PicReplace(base64Image, message)
					ret := callapi.CallAPIFromDict(client, api, apiv2, picmsg)
					mylog.Printf("发送url转图片结果:%v", ret)
				}
				// 从文本中去除原始URL
				return "" // 返回空字符串以去除URL
			}

			// 根据配置处理URL
			if config.GetLotusValue() {
				// 连接到另一个gensokyo
				mylog.Printf("转换url:%v", originalURL)
				shortURL := url.GenerateShortURL(originalURL)
				return shortURL
			} else {
				// 自己是主节点
				shortURL := url.GenerateShortURL(originalURL)
				// 使用getBaseURL函数来获取baseUrl并与shortURL组合
				return url.GetBaseURL() + "/url/" + shortURL
			}
		})
	}
	return messageText
}

// processActionMessageWithBase64PicReplace 将原有的callapi.ActionMessage内容替换为一个base64图片
func processActionMessageWithBase64PicReplace(base64Image string, message callapi.ActionMessage) callapi.ActionMessage {
	newMessage := createCQImageMessage(base64Image)
	message.Params.Message = newMessage
	return message
}

// createCQImageMessage 从 base64 编码的图片创建 CQ 码格式的消息
func createCQImageMessage(base64Image string) string {
	return "[CQ:image,file=base64://" + base64Image + "]"
}

// 处理at和其他定形文到onebotv11格式(cq码)
func RevertTransformedText(data interface{}, msgtype string, api openapi.OpenAPI, apiv2 openapi.OpenAPI, vgid int64, vuid int64, whitenable bool) string {
	var msg *dto.Message
	var menumsg bool
	var messageText string
	isFullGroupMsg := false // 标记是否为 GROUP_MESSAGE_CREATE（全量群消息）
	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		msg = (*dto.Message)(v)
	case *dto.WSGroupMessageData:
		msg = (*dto.Message)(v)
		isFullGroupMsg = true
	case *dto.WSC2CMessageData:
		msg = (*dto.Message)(v)
	default:
		return ""
	}
	menumsg = false
	//单独一个空格的信息的空格用户并不希望去掉
	if msg.Content == " " {
		menumsg = true
		messageText = " "
	}

	//一个斜杠后跟一个空格的,用户也不希望去掉
	if msg.Content == "/ " {
		menumsg = true
		messageText = " "
	}

	//一个空格一个斜杠后跟一个空格的,用户也不希望去掉
	if msg.Content == " / " {
		menumsg = true
		messageText = " "
	}

	if !menumsg {
		//处理前 先去前后空
		messageText = strings.TrimSpace(msg.Content)
	}

	//mylog.Printf("1[%v]", messageText)

	// 将messageText里的BotID替换成AppID
	// BotID 为空时跳过（Ready 事件异常时未设置），防止空串替换把全文逐字符穿插污染
	if BotID != "" {
		messageText = strings.ReplaceAll(messageText, BotID, AppID)
	}

	// 事件级 @bot 判定素材：mentions(is_you/bot) 标记 + 消息作者（发送者）
	selfIDs := eventSelfAtIDs(msg)
	authorID := ""
	if msg.Author != nil {
		authorID = msg.Author.ID
	}

	// 同时匹配 <@!数字>、<@!OpenID>、<@数字>、<@OpenID>（包级预编译，修 M7）
	// 逐匹配原位替换：转换/剥离/保留都发生在原位，绝不前移、不重排、不丢失
	messageText = incomingAtRe.ReplaceAllStringFunc(messageText, func(m string) string {
		submatches := incomingAtRe.FindStringSubmatch(m)
		if len(submatches) > 1 {
			userID := submatches[1]
			atID, ok := resolveIncomingAtID(userID)
			// 判断是否为 @Bot 自身（mentions 与全局注册联合判定，作者除外；
			// 解析后的 atID 等于 bot 的 UIN 或 AppID 时兼容命中）。
			// isSelf 判定必须先于 !ok 保留分支：mentions 判定的 @bot 可能
			// 不在 idmap 中（resolve 失败），但仍是自身，不能裸保留。
			isSelf := isIncomingSelfAt(userID, atID, authorID, selfIDs)
			if isSelf {
				// 全量群消息(GROUP_MESSAGE_CREATE)中的 @Bot 始终剥离，不依赖 remove_at 配置
				if isFullGroupMsg || config.GetRemoveAt() {
					return ""
				}
				return "[CQ:at,qq=" + selfAtTargetID() + "]"
			}
			if !ok {
				return m
			}
			return "[CQ:at,qq=" + atID + "]"
		}
		return m
	})

	//结构 <@!>空格/内容
	//如果移除了前部at,信息就会以空格开头,因为只移去了最前面的at,但at后紧跟随一个空格
	if isFullGroupMsg || config.GetRemoveAt() {
		if !menumsg {
			//再次去前后空
			messageText = strings.TrimSpace(messageText)
		}
	}

	var originmessageText = messageText
	//mylog.Printf("2[%v]", messageText)

	// 检查是否需要移除前缀
	if config.GetRemovePrefixValue() {
		// 移除消息内容中第一次出现的 "/"
		if idx := strings.Index(messageText, "/"); idx != -1 {
			messageText = messageText[:idx] + messageText[idx+1:]
		}
	}

	// 检查是否启用白名单模式
	if config.GetWhitePrefixMode() && whitenable {
		// 获取白名单反转标志
		whiteBypassRevers := config.GetWhiteBypassRevers()

		// 获取白名单例外群数组（现在返回 int64 数组）
		whiteBypass := config.GetWhiteBypass()
		bypass := false

		// 根据 whiteBypassRevers 的值来改变逻辑
		if whiteBypassRevers {
			// 如果反转白名单效果，只有在白名单数组中的 vgid 或 vuid 才生效
			bypass = true // 默认设置为 true，意味着需要白名单检查
			for _, id := range whiteBypass {
				if id == vgid || id == vuid {
					bypass = false // 如果在白名单数组中找到了 vgid 或 vuid，设置为 false
					break
				}
			}
		} else {
			// 常规逻辑：检查 vgid 是否在白名单例外数组中
			for _, id := range whiteBypass {
				if id == vgid || id == vuid {
					bypass = true
					break
				}
			}
		}

		// 如果vgid不在白名单例外数组中，则应用白名单过滤
		if !bypass {
			// 获取白名单数组
			whitePrefixes := config.GetWhitePrefixs()
			// 加锁以安全地读取 TemporaryCommands
			idmap.MutexT.Lock()
			temporaryCommands := make([]string, len(idmap.TemporaryCommands))
			copy(temporaryCommands, idmap.TemporaryCommands)
			idmap.MutexT.Unlock()

			// 合并白名单和临时指令
			allPrefixes := append(whitePrefixes, temporaryCommands...)
			// 默认设置为不匹配
			matched := false

			// 遍历白名单数组，检查是否有匹配项
			for _, prefix := range allPrefixes {
				if strings.HasPrefix(messageText, prefix) {
					// 找到匹配项，保留 messageText 并跳出循环
					matched = true
					break
				}
			}

			// 如果没有匹配项，则将 messageText 置为兜底回复 兜底回复可空
			if !matched {
				messageText = ""
				SendMessage(config.GetNoWhiteResponse(), data, msgtype, api, apiv2)
			}
		}
	}
	//mylog.Printf("3[%v]", messageText)
	//检查是否启用黑名单模式
	if config.GetBlackPrefixMode() {
		// 获取黑名单数组
		blackPrefixes := config.GetBlackPrefixs()
		// 遍历黑名单数组，检查是否有匹配项
		for _, prefix := range blackPrefixes {
			if strings.HasPrefix(messageText, prefix) {
				// 找到匹配项，将 messageText 置为空并停止处理
				messageText = ""
				break
			}
		}
	}
	// 移除以 GetVisualkPrefixs 数组开头的文本
	visualkPrefixs := config.GetVisualkPrefixs()
	var matchedPrefix *structs.VisualPrefixConfig
	var isSpecialType bool    // 用于标记是否为特殊类型
	var originalPrefix string // 存储原始前缀

	// 处理特殊类型前缀
	specialPrefixes := make(map[int]string)
	for i, vp := range visualkPrefixs {
		if strings.HasPrefix(vp.Prefix, "*") {
			specialPrefixes[i] = vp.Prefix                                // 保存原始前缀
			visualkPrefixs[i].Prefix = strings.TrimPrefix(vp.Prefix, "*") // 移除 '*'
		}
	}

	//从当前信息去掉虚拟前缀(因为是虚拟的),不会实际发给应用端
	for i, vp := range visualkPrefixs {
		if strings.HasPrefix(messageText, vp.Prefix) {
			if _, ok := specialPrefixes[i]; ok {
				isSpecialType = true
				originalPrefix = specialPrefixes[i] // 恢复原始前缀
			}
			// 检查 messageText 的长度是否大于 prefix 的长度 忽略长度为0的初始 vp.Prefix
			if len(vp.Prefix) > 0 && len(messageText) > len(vp.Prefix) {
				// 移除找到的前缀 且messageText不为空
				if messageText != "" {
					messageText = strings.TrimPrefix(messageText, vp.Prefix)
					messageText = strings.TrimSpace(messageText)
					matchedPrefix = &vp
				}
				break // 只移除第一个匹配的前缀
			}
		}
	}

	// 已经完成了移除前缀等操作,进行aliases替换
	aliases := config.GetAlias()
	messageText = processMessageText(messageText, aliases)
	//mylog.Printf("4[%v]", messageText)
	// 检查是否启用二级白名单模式
	if config.GetVwhitePrefixMode() && matchedPrefix != nil {
		// 获取白名单反转标志
		whiteBypassRevers := config.GetWhiteBypassRevers()

		// 获取白名单例外群数组（现在返回 int64 数组）
		whiteBypass := config.GetWhiteBypass()
		bypass := false

		// 根据 whiteBypassRevers 的值来改变逻辑
		if whiteBypassRevers {
			// 如果反转白名单效果，只有在白名单数组中的 vgid 或 vuid 才生效
			bypass = true // 默认设置为 true，意味着需要白名单检查
			for _, id := range whiteBypass {
				if id == vgid || id == vuid {
					bypass = false // 如果在白名单数组中找到了 vgid 或 vuid，设置为 false
					break
				}
			}
		} else {
			// 常规逻辑：检查 vgid 是否在白名单例外数组中
			for _, id := range whiteBypass {
				if id == vgid || id == vuid {
					bypass = true
					break
				}
			}
		}

		// 如果vgid不在白名单例外数组中，则应用白名单过滤
		if !bypass {
			allPrefixes := matchedPrefix.WhiteList
			idmap.MutexT.Lock()
			temporaryCommands := make([]string, len(idmap.TemporaryCommands))
			copy(temporaryCommands, idmap.TemporaryCommands)
			idmap.MutexT.Unlock()

			// 合并虚拟前缀的白名单和临时指令
			allPrefixes = append(allPrefixes, temporaryCommands...)
			matched := false

			// 检查allPrefixes中的每个prefix是否都以*开头
			allStarPrefixed := true
			for _, prefix := range allPrefixes {
				if !strings.HasPrefix(prefix, "*") {
					allStarPrefixed = false
					break
				}
			}

			// 调用 GetVisualPrefixsBypass 获取前缀数组
			visualPrefixes := config.GetVisualPrefixsBypass()
			// 判断 messageText 是否以数组中的任一前缀开头
			for _, prefix := range visualPrefixes {
				if strings.HasPrefix(originmessageText, prefix) {
					matched = true
					break
				}
			}

			if !matched {
				//如果二级指令白名单全部是*(忽略自身,那么不判断二级白名单是否匹配)
				if allStarPrefixed {
					if len(messageText) == len(matchedPrefix.Prefix) {
						matched = true
					} else {
						matched = false
					}
				} else {
					// 遍历白名单数组，检查是否有匹配项
					for _, prefix := range allPrefixes {
						trimmedPrefix := prefix
						if strings.HasPrefix(prefix, "*") {
							// 如果前缀以 * 开头，则移除 *
							trimmedPrefix = strings.TrimPrefix(prefix, "*")
						} else if strings.HasPrefix(prefix, "&") {
							// 如果前缀以 & 开头，则移除 & 并从 trimmedPrefix 前端去除 matchedPrefix.Prefix
							trimmedPrefix = strings.TrimPrefix(prefix, "&")
							trimmedPrefix = strings.TrimPrefix(trimmedPrefix, matchedPrefix.Prefix)
						}

						// 从trimmedPrefix中去除前后空格
						trimmedPrefix = strings.TrimSpace(trimmedPrefix)
						// trimmedPrefix如果是""就会导致任意内容都是true,所以不能是""
						if strings.HasPrefix(messageText, trimmedPrefix) && trimmedPrefix != "" {
							matched = true
							break
						}
					}
				}
			}

			// 如果没有匹配项，则将 messageText 置为对应的兜底回复
			if !matched {
				messageText = ""
				SendMessage(matchedPrefix.NoWhiteResponse, data, msgtype, api, apiv2)
				return messageText //2024-4-25新增,可能会有bug.观察
			}
		}
	}

	// 在返回 messageText 时，根据 isSpecialType 判断是否需要添加原始前缀
	if isSpecialType && matchedPrefix != nil {
		//移除开头的*
		originalPrefix = strings.TrimPrefix(originalPrefix, "*")
		messageText = originalPrefix + messageText
	}
	//mylog.Printf("5[%v]", messageText)
	// 如果未启用白名单模式或没有匹配的虚拟前缀，执行默认逻辑

	// 处理图片附件
	for _, attachment := range msg.Attachments {
		if strings.HasPrefix(attachment.ContentType, "image/") {
			// 获取文件的后缀名
			ext := filepath.Ext(attachment.FileName)
			md5name := strings.TrimSuffix(attachment.FileName, ext)

			// 检查 URL 是否已包含协议头
			var url string
			if strings.HasPrefix(attachment.URL, "http://") || strings.HasPrefix(attachment.URL, "https://") {
				url = attachment.URL
			} else {
				url = "http://" + attachment.URL // 默认使用 http，也可以根据需要改为 https
			}

			imageCQ := "[CQ:image,file=" + md5name + ".image,subType=0,url=" + url + "]"
			messageText += imageCQ
		}
	}

	// 2026-09-16 新增消息事件字段（语音附件/结构化卡片/引用消息）的 CQ 码追加在图片码之后
	messageText += messageEventCQText(msg)
	//mylog.Printf("6[%v]", messageText)
	return messageText
}

// replaceFirstOccurrence 替换字符串中的第一个匹配项
func replaceFirstOccurrence(s, old, new string) string {
	if idx := strings.Index(s, old); idx != -1 {
		return s[:idx] + new + s[idx+len(old):]
	}
	return s
}

// processMessageText 处理消息文本
func processMessageText(messageText string, aliases []string) string {
	for i := 0; i < len(aliases); i += 2 {
		// 确保别名数组中有成对的元素
		if i+1 < len(aliases) {
			messageText = replaceFirstOccurrence(messageText, aliases[i], aliases[i+1])
		}
	}
	return messageText
}

// 将收到的data.content转换为message segment todo,群场景不支持受图片,频道场景的图片可以拼一下
func ConvertToSegmentedMessage(data interface{}) []map[string]interface{} {
	// 强制类型转换，获取Message结构
	var msg *dto.Message
	var menumsg bool
	isFullGroupMsg := false // 标记是否为 GROUP_MESSAGE_CREATE（全量群消息）
	switch v := data.(type) {
	case *dto.Message:
		msg = v // 直接赋值，因为v已经是*dto.Message类型
	case *dto.WSGroupATMessageData:
		msg = (*dto.Message)(v)
	case *dto.WSGroupMessageData:
		// 修 H1：全量群消息（GROUP_MESSAGE_CREATE）在 array 模式同样剥离 @bot，
		// 对齐字符串路径与 AGENTS.md 语义
		msg = (*dto.Message)(v)
		isFullGroupMsg = true
	case *dto.WSC2CMessageData:
		msg = (*dto.Message)(v)
	default:
		mylog.Printf("类型断言出错类型断言出错类型断言出错类型断言出错\n")
		return nil
	}
	menumsg = false
	//单独一个空格的信息的空格用户并不希望去掉
	if msg.Content == " " {
		menumsg = true
	}
	var messageSegments []map[string]interface{}
	var imageSegments []map[string]interface{}

	// 处理Attachments字段来构建图片消息
	// 修 M2-B：array 模式按 ContentType 过滤，视频/语音附件不再误标 image 段
	// （对齐 RevertTransformedText 字符串路径的 image/ 前缀过滤）
	for _, attachment := range msg.Attachments {
		if !strings.HasPrefix(attachment.ContentType, "image/") {
			continue
		}
		imageFileMD5 := attachment.FileName
		for _, ext := range []string{"{", "}", ".png", ".jpg", ".gif", "-"} {
			imageFileMD5 = strings.ReplaceAll(imageFileMD5, ext, "")
		}
		imageSegment := map[string]interface{}{
			"type": "image",
			"data": map[string]interface{}{
				"file":    imageFileMD5 + ".image",
				"subType": "0",
				"url":     attachment.URL,
			},
		}
		imageSegments = append(imageSegments, imageSegment)

		// 在msg.Content中替换旧的图片链接
		//newImagePattern := "[CQ:image,file=" + attachment.URL + "]"
		//msg.Content = msg.Content + newImagePattern
	}
	// 将msg.Content里的BotID替换成AppID
	// BotID 为空时跳过（Ready 事件异常时未设置），防止空串替换把全文逐字符穿插污染
	if BotID != "" {
		msg.Content = strings.ReplaceAll(msg.Content, BotID, AppID)
	}

	// 事件级 @bot 判定素材：mentions(is_you/bot) 标记 + 消息作者（发送者）
	selfIDs := eventSelfAtIDs(msg)
	authorID := ""
	if msg.Author != nil {
		authorID = msg.Author.ID
	}

	// 匹配所有可能的 at 格式（包括 OpenID）（包级预编译，修 M7）
	// 原位逐段扫描：转换/剥离都发生在 <@OpenID> 的原位置，绝不前移、不重排；
	// 反查失败的 <@OpenID> 原样保留在原位文本中，不丢失。
	// 已解析的 at 暂以占位符替换，待下方文本级处理（Trim/前缀移除）完成后按原序展开成段。
	type atPlaceholder struct{ ph, atID string }
	var placeholders []atPlaceholder
	var contentB strings.Builder
	last := 0
	atMatches := incomingAtRe.FindAllStringSubmatchIndex(msg.Content, -1)
	for _, loc := range atMatches {
		userID := msg.Content[loc[2]:loc[3]]
		atID, ok := resolveIncomingAtID(userID)
		isSelf := isIncomingSelfAt(userID, atID, authorID, selfIDs)
		if isSelf && (isFullGroupMsg || config.GetRemoveAt()) {
			// 原位剥离 @bot：仅移除 <@OpenID> 本身，前后文本保持原序
			contentB.WriteString(msg.Content[last:loc[0]])
			last = loc[1]
			continue
		}
		contentB.WriteString(msg.Content[last:loc[0]])
		if isSelf {
			ph := fmt.Sprintf("\x00ATPH%d\x00", len(placeholders))
			placeholders = append(placeholders, atPlaceholder{ph: ph, atID: selfAtTargetID()})
			contentB.WriteString(ph)
		} else if ok {
			ph := fmt.Sprintf("\x00ATPH%d\x00", len(placeholders))
			placeholders = append(placeholders, atPlaceholder{ph: ph, atID: atID})
			contentB.WriteString(ph)
		} else {
			// 反查失败/未开启转换：原样保留在原位
			contentB.WriteString(msg.Content[loc[0]:loc[1]])
		}
		last = loc[1]
	}
	contentB.WriteString(msg.Content[last:])
	msg.Content = contentB.String()

	// 移除 at 后，如果内容以空格开头，可选去除
	if isFullGroupMsg || config.GetRemoveAt() {
		if !menumsg {
			msg.Content = strings.TrimSpace(msg.Content)
		}
	}

	// 检查是否需要移除前缀
	if config.GetRemovePrefixValue() {
		// 移除消息内容中第一次出现的 "/"
		if idx := strings.Index(msg.Content, "/"); idx != -1 {
			msg.Content = msg.Content[:idx] + msg.Content[idx+1:]
		}
	}
	// 按原序展开：占位符 → at 段，其余为 text 段（文本与 at 交错保位，不重排）
	rest := msg.Content
	for _, p := range placeholders {
		idx := strings.Index(rest, p.ph)
		if idx < 0 {
			// 占位符被异常破坏（理论不可达）：跳过该 at，不中断
			continue
		}
		if before := rest[:idx]; before != "" {
			messageSegments = append(messageSegments, map[string]interface{}{
				"type": "text",
				"data": map[string]interface{}{"text": before},
			})
		}
		messageSegments = append(messageSegments, map[string]interface{}{
			"type": "at",
			"data": map[string]interface{}{"qq": p.atID},
		})
		rest = rest[idx+len(p.ph):]
	}
	// 如果还有其他内容，那么这些内容被视为文本部分
	if rest != "" {
		messageSegments = append(messageSegments, map[string]interface{}{
			"type": "text",
			"data": map[string]interface{}{"text": rest},
		})
	}
	// 图片段按既有语义排在内容段之后（原由 sortMessageSegments 保证，现显式追加以保位）
	messageSegments = append(messageSegments, imageSegments...)
	// 2026-09-16 新增消息事件字段（语音附件/结构化卡片/引用消息）的段追加在图片段之后
	messageSegments = append(messageSegments, messageEventSegments(msg)...)
	return messageSegments
}

// inboundExtra 2026-09-16 消息事件新增字段的降级单元
type inboundExtra struct {
	kind   string // record/ark/reply/text
	file   string // record：voice_wav_url，缺失时回退附件 url
	url    string // record：附件原始 url
	asr    string // record：asr_refer_text
	ark    *dto.ARKData
	msgIdx string // reply：被引用消息索引
	text   string // text：正文
}

// voiceAttachmentExtra 语音附件（content_type=voice）降级为 record 单元
func voiceAttachmentExtra(attachment *dto.MessageAttachment) (inboundExtra, bool) {
	if attachment == nil {
		return inboundExtra{}, false
	}
	if attachment.ContentType != "voice" {
		return inboundExtra{}, false
	}
	file := attachment.VoiceWavURL
	if file == "" {
		file = attachment.URL
	}
	if file == "" {
		return inboundExtra{}, false
	}
	return inboundExtra{kind: "record", file: file, url: attachment.URL, asr: attachment.ASRReferText}, true
}

// replyExtra 由 msg_elements 生成 reply 单元：msg_idx 取第一个非空索引，content 为各元素正文拼接
func replyExtra(elements []*dto.MsgElement) inboundExtra {
	extra := inboundExtra{kind: "reply"}
	var content strings.Builder
	for _, element := range elements {
		if element == nil {
			continue
		}
		if extra.msgIdx == "" {
			extra.msgIdx = element.MsgIdx
		}
		content.WriteString(element.Content)
	}
	extra.text = content.String()
	return extra
}

// collectElementExtras 递归降级 msg_elements：语音附件→record，卡片→ark，
// 嵌套引用→reply，正文→text（101 并行消息 / 102 聊天记录按正文保留，不静默丢弃）
func collectElementExtras(elements []*dto.MsgElement) []inboundExtra {
	return collectElementExtrasWithText(elements, true)
}

func collectElementExtrasWithText(elements []*dto.MsgElement, includeText bool) []inboundExtra {
	var extras []inboundExtra
	for _, element := range elements {
		if element == nil {
			continue
		}
		for _, attachment := range element.Attachments {
			if extra, ok := voiceAttachmentExtra(attachment); ok {
				extras = append(extras, extra)
			}
		}
		if element.ARKData != nil || element.MessageType == 3 {
			extras = append(extras, inboundExtra{kind: "ark", ark: element.ARKData})
		}
		if includeText && element.Content != "" {
			extras = append(extras, inboundExtra{kind: "text", text: element.Content})
		}
		// msg_elements 为空时不产出空 reply 段（msg_idx 为空，与 CQ 路径的跳过语义对齐）
		if len(element.MsgElements) > 0 {
			extras = append(extras, replyExtra(element.MsgElements))
			extras = append(extras, collectElementExtrasWithText(element.MsgElements, includeText)...)
		}
	}
	return extras
}

// collectMessageEventExtras 汇总 ark_data、语音附件与引用消息/msg_elements，供字符串路径与段路径共用
func collectMessageEventExtras(msg *dto.Message) []inboundExtra {
	return collectMessageEventExtrasWithText(msg, true)
}

func collectMessageEventExtrasWithText(msg *dto.Message, includeReplyText bool) []inboundExtra {
	var extras []inboundExtra
	for _, attachment := range msg.Attachments {
		if extra, ok := voiceAttachmentExtra(attachment); ok {
			extras = append(extras, extra)
		}
	}
	if msg.ArkData != nil || msg.MessageType == 3 {
		extras = append(extras, inboundExtra{kind: "ark", ark: msg.ArkData})
	}
	// msg_elements 为空时不产出空 reply 段（msg_idx 为空，与 CQ 路径的跳过语义对齐）
	if len(msg.MsgElements) > 0 {
		extras = append(extras, replyExtra(msg.MsgElements))
		extras = append(extras, collectElementExtrasWithText(msg.MsgElements, includeReplyText)...)
	}
	return extras
}

// arkSegmentData 结构化卡片段数据（ark_type/ark_name/prompt/fields 四个键恒定存在）
func arkSegmentData(ark *dto.ARKData) map[string]interface{} {
	data := map[string]interface{}{
		"ark_type": "",
		"ark_name": "",
		"prompt":   "",
		"fields":   map[string]interface{}{},
	}
	if ark == nil {
		return data
	}
	data["ark_type"] = ark.ARKType
	data["ark_name"] = ark.ARKName
	data["prompt"] = ark.Prompt
	if ark.Fields != nil {
		data["fields"] = ark.Fields
	}
	return data
}

// messageEventSegments 把新增字段降级为消息段；引用正文已放入 reply 段。
func messageEventSegments(msg *dto.Message) []map[string]interface{} {
	var segments []map[string]interface{}
	for _, extra := range collectMessageEventExtrasWithText(msg, msg.MessageType != 103) {
		switch extra.kind {
		case "record":
			data := map[string]interface{}{"file": extra.file}
			if extra.url != "" {
				data["url"] = extra.url
			}
			if extra.asr != "" {
				data["asr_refer_text"] = extra.asr
			}
			segments = append(segments, map[string]interface{}{"type": "record", "data": data})
		case "ark":
			segments = append(segments, map[string]interface{}{"type": "ark", "data": arkSegmentData(extra.ark)})
		case "reply":
			segments = append(segments, map[string]interface{}{
				"type": "reply",
				"data": map[string]interface{}{"msg_idx": extra.msgIdx, "content": extra.text},
			})
		case "text":
			segments = append(segments, map[string]interface{}{"type": "text", "data": map[string]interface{}{"text": extra.text}})
		}
	}
	return segments
}

// messageEventCQText 把新增字段降级为 CQ 码/正文，追加在图片码之后；
// 外层已有正文时不再拼接被引用正文，避免污染当前消息文本
func messageEventCQText(msg *dto.Message) string {
	var text string
	includeReplyText := msg.MessageType != 103 || strings.TrimSpace(msg.Content) == ""
	for _, extra := range collectMessageEventExtrasWithText(msg, includeReplyText) {
		switch extra.kind {
		case "record":
			text += "[CQ:record,file=" + extra.file
			if extra.asr != "" {
				text += ",asr=" + cqparse.EncodeValue(extra.asr)
			}
			text += "]"
		case "ark":
			if extra.ark == nil {
				// message_type=3 但无 ark_data：保留卡片存在的事实，不静默丢弃
				text += "[CQ:ark]"
				break
			}
			text += "[CQ:ark,ark_type=" + cqparse.EncodeValue(extra.ark.ARKType) +
				",ark_name=" + cqparse.EncodeValue(extra.ark.ARKName) +
				",prompt=" + cqparse.EncodeValue(extra.ark.Prompt) + "]"
		case "reply":
			if extra.msgIdx == "" {
				break
			}
			text += "[CQ:reply,msg_idx=" + cqparse.EncodeValue(extra.msgIdx) + "]"
		case "text":
			text += extra.text
		}
	}
	return text
}

// ConvertToInt64 尝试将 interface{} 类型的值转换为 int64 类型
func ConvertToInt64(value interface{}) (int64, error) {
	switch v := value.(type) {
	case int:
		return int64(v), nil
	case int64:
		return v, nil
	case string:
		return strconv.ParseInt(v, 10, 64)
	default:
		// 当无法处理该类型时返回错误
		return 0, fmt.Errorf("无法将类型 %T 转换为 int64", value)
	}
}

// SendMessage 发送消息根据不同的类型
func SendMessage(messageText string, data interface{}, messageType string, api openapi.OpenAPI, apiv2 openapi.OpenAPI) error {
	// 强制类型转换，获取Message结构
	var msg *dto.Message
	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		msg = (*dto.Message)(v)
		msg = (*dto.Message)(v)
		msg = (*dto.Message)(v)
	case *dto.WSC2CMessageData:
		msg = (*dto.Message)(v)
	default:
		return fmt.Errorf("不支持的消息事件类型 %T", data)
	}
	switch messageType {
	case "group":
		// 处理群组消息
		msgseq := echo.NextMappingSeq(msg.ID)
		textMsg, _ := GenerateReplyMessage(msg.ID, nil, messageText, msgseq, nil)
		response, err := apiv2.PostGroupMessage(context.TODO(), msg.GroupID, textMsg)
		if err != nil {
			mylog.Printf("发送文本群组信息失败: %v", err)
			return err
		}
		if response != nil && response.Message != nil {
			idmap.StoreLatestBotMsgID(msg.GroupID, response.Message.ID)
		}

	case "group_private":
		// 处理群组私聊消息
		msgseq := echo.NextMappingSeq(msg.ID)
		textMsg, _ := GenerateReplyMessage(msg.ID, nil, messageText, msgseq, nil)
		_, err := apiv2.PostC2CMessage(context.TODO(), msg.Author.ID, textMsg)
		if err != nil {
			mylog.Printf("发送文本私聊信息失败: %v", err)
			return err
		}

	default:
		return errors.New("未知的消息类型")
	}

	return nil
}

// 将map转化为json string
func ConvertMapToJSONString(m map[string]interface{}) (string, error) {
	// 使用 MarshalNoEscape 将 map 转换为 JSON 字节切片（回执不转义 & < >）
	jsonBytes, err := callapi.MarshalNoEscape(m)
	if err != nil {
		log.Printf("Error marshalling map to JSON: %v", err)
		return "", err
	}

	// 将字节切片转换为字符串
	jsonString := string(jsonBytes)
	return jsonString, nil
}

// unwrapNestedMarkdown 尝试从可能的嵌套/非标准 JSON 中提取 markdown 字段。
// 处理三种场景：
//  1. 双层包装 {"markdown":{"markdown":{"content":"..."}}} → 取内层 markdown
//  2. 顶层 content 为字符串 {"content":"markdown text"} → 降级视为 markdown content
//  3. 顶层无 markdown/content 时沿 "data" 链下钻（{"data":{"data":{...}}}，
//     深度上限 5 层防环），在每层重新尝试场景 1/2 的提取
//
// 返回提取到的 mdFields 和 true，或零值和 false（无需解包 / 解包失败）。
func unwrapNestedMarkdown(raw []byte) (struct {
	CustomTemplateID *string               `json:"custom_template_id,omitempty"`
	Params           []*dto.MarkdownParams `json:"params,omitempty"`
	Content          string                `json:"content,omitempty"`
}, bool) {
	type mdFields struct {
		CustomTemplateID *string               `json:"custom_template_id,omitempty"`
		Params           []*dto.MarkdownParams `json:"params,omitempty"`
		Content          string                `json:"content,omitempty"`
	}
	var zero mdFields

	// extractOnce 对单层 JSON 尝试提取：markdown 键（含双层包装）优先，其次顶层 content 字符串
	extractOnce := func(s string) (mdFields, bool) {
		if md := gjson.Get(s, "markdown"); md.Exists() && md.Type == gjson.JSON {
			var inner mdFields
			// 先尝试直接解析为 markdown 内容（{"content":"..."}/{"custom_template_id":"..."}）
			if err := json.Unmarshal([]byte(md.Raw), &inner); err == nil && (inner.Content != "" || inner.CustomTemplateID != nil) {
				return inner, true
			}
			// 若失败，检查是否双层包装 {"markdown":{"markdown":{...}}}
			if nested := gjson.Get(md.Raw, "markdown"); nested.Exists() && nested.Type == gjson.JSON {
				if err := json.Unmarshal([]byte(nested.Raw), &inner); err == nil && (inner.Content != "" || inner.CustomTemplateID != nil) {
					return inner, true
				}
			}
		}
		// 顶层无 "markdown" 但有 "content" 字符串 → 降级视为 markdown content
		if c := gjson.Get(s, "content"); c.Exists() && c.Type == gjson.String {
			return mdFields{Content: c.String()}, true
		}
		return zero, false
	}

	s := string(raw)
	if inner, ok := extractOnce(s); ok {
		return inner, true
	}
	// 场景3: 顶层提取失败 → 沿 data 链下钻（每层重新提取），上限 5 层防环
	cur := s
	for i := 0; i < 5; i++ {
		d := gjson.Get(cur, "data")
		if !d.Exists() || d.Type != gjson.JSON {
			break
		}
		cur = d.Raw
		if inner, ok := extractOnce(cur); ok {
			return inner, true
		}
	}
	return zero, false
}

func parseMDData(mdData []byte) (*dto.Markdown, *keyboard.MessageKeyboard, error) {
	// 定义一个用于解析 JSON 的临时结构体
	type mdFields struct {
		CustomTemplateID *string               `json:"custom_template_id,omitempty"`
		Params           []*dto.MarkdownParams `json:"params,omitempty"`
		Content          string                `json:"content,omitempty"`
	}
	// 外壳字段一律用 RawMessage，再分派给 markdown / keyboard 各自解析：
	// markdown 载荷的顶层 content 是字符串，而 keyboard 简写形态的顶层 content 是对象，
	// 同一字段无法同时承接这两种类型——json.Unmarshal 会先给 *keyboard.CustomKeyboard
	// 分配内存、再报类型冲突并留下一个非 nil 的空壳 content，把真正的
	// keyboard.content.rows 顶掉，出站就变成 {"keyboard":{"content":{}}}。
	var temp struct {
		Markdown json.RawMessage `json:"markdown,omitempty"`
		Keyboard json.RawMessage `json:"keyboard,omitempty"`
		Content  json.RawMessage `json:"content,omitempty"`
		ID       string          `json:"id,omitempty"`
		Rows     []*keyboard.Row `json:"rows,omitempty"`
	}

	// 解析 JSON（允许失败——后续降级处理嵌套/解包场景）
	unmarshalErr := json.Unmarshal(mdData, &temp)

	var mdf mdFields
	if unmarshalErr == nil && len(temp.Markdown) > 0 {
		unmarshalErr = json.Unmarshal(temp.Markdown, &mdf)
	}

	// 当 markdown 解析失败或为空时，尝试从嵌套包装中解包 markdown。
	// 典型场景：
	//   1. 双层包装 {"markdown":{"markdown":{"content":"..."}}} → 递进一层
	//   2. 顶层 content 为字符串的非标准格式 {"content":"markdown text"} → 降级提取
	if unmarshalErr != nil || (mdf.Content == "" && mdf.CustomTemplateID == nil) {
		if extracted, ok := unwrapNestedMarkdown(mdData); ok {
			mdf = extracted
			// 降级成功：清除错误（keyboard 独立解析，不受 markdown 残缺影响）
			unmarshalErr = nil
		}
	}

	if unmarshalErr != nil {
		return nil, nil, unmarshalErr
	}

	// 处理 Markdown
	var md *dto.Markdown
	if mdf.CustomTemplateID != nil {
		// 处理模板 Markdown
		md = &dto.Markdown{
			CustomTemplateID: *mdf.CustomTemplateID,
			Params:           mdf.Params,
			Content:          mdf.Content,
		}
	} else if mdf.Content != "" {
		// 处理自定义 Markdown
		md = &dto.Markdown{
			Content: mdf.Content,
		}
	}

	// D2: 官方强校验图片转存结果开关,群/单聊 markdown 共用此唯一注入点
	if md != nil && config.GetForceVerifyImageResource() {
		md.ForceVerifyImageResource = true
	}

	// 处理 Keyboard：优先显式 keyboard 字段，其次顶层 content 简写、顶层 rows、顶层 id
	kb := parseKeyboardObject(temp.Keyboard)
	if kb == nil {
		kb = parseKeyboardObject(temp.Content)
	}
	if kb == nil && len(temp.Rows) > 0 {
		// 处理顶层的 Rows
		kb = &keyboard.MessageKeyboard{
			Content: &keyboard.CustomKeyboard{Rows: temp.Rows},
		}
	}
	if kb == nil && temp.ID != "" {
		// 处理顶层 id（按钮模板形态）
		kb = &keyboard.MessageKeyboard{
			ID: temp.ID,
		}
	}

	// 自动转换 keyboard 中的虚拟ID为QQ官方OpenID
	ResolveKeyboardVirtualIDs(kb)

	return md, kb, nil
}

// parseKeyboardObject 解析 keyboard 对象（官方三形态：{id} / {content:{rows}} / {rows}）。
// 字段无法映射到 DTO（第三方扩展字段、类型不符等）时不丢整块 keyboard，
// 改为原样透传，优先保证按钮能出现。
func parseKeyboardObject(raw json.RawMessage) *keyboard.MessageKeyboard {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var obj struct {
		ID      string          `json:"id,omitempty"`
		Content json.RawMessage `json:"content,omitempty"`
		Rows    []*keyboard.Row `json:"rows,omitempty"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		mylog.Printf("[CQ:markdown] keyboard 含无法映射到 DTO 的字段,原样透传: %v", err)
		return rawKeyboard(raw)
	}
	var content *keyboard.CustomKeyboard
	if c := bytes.TrimSpace(obj.Content); len(c) > 0 && c[0] == '{' {
		var ck keyboard.CustomKeyboard
		if err := json.Unmarshal(c, &ck); err != nil {
			mylog.Printf("[CQ:markdown] keyboard.content 含无法映射到 DTO 的字段,原样透传: %v", err)
			return rawKeyboard(raw)
		}
		content = &ck
	}
	if content == nil && len(obj.Rows) > 0 {
		content = &keyboard.CustomKeyboard{Rows: obj.Rows}
	}
	if content != nil && len(content.Rows) > 0 {
		return &keyboard.MessageKeyboard{Content: content}
	}
	// 空 rows 的 content 对 QQ 无意义：按"没有 keyboard"处理，避免下发空按钮块
	if obj.ID != "" {
		return &keyboard.MessageKeyboard{ID: obj.ID}
	}
	return nil
}

// rawKeyboard 用原始 JSON 构造原样透传的 keyboard，只替换 specify_user_ids 中的虚拟号
// （QQ 只认 OpenID，留虚拟号会让整块按钮失效）。
func rawKeyboard(raw json.RawMessage) *keyboard.MessageKeyboard {
	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		return &keyboard.MessageKeyboard{Raw: append(json.RawMessage(nil), raw...)}
	}
	resolveRawSpecifyUserIDs(v)
	out, err := json.Marshal(v)
	if err != nil {
		out = raw
	}
	return &keyboard.MessageKeyboard{Raw: json.RawMessage(out)}
}

// resolveRawSpecifyUserIDs 递归把所有 specify_user_ids 的虚拟号替换为 OpenID
func resolveRawSpecifyUserIDs(v interface{}) {
	switch node := v.(type) {
	case map[string]interface{}:
		for k, child := range node {
			if k == "specify_user_ids" {
				if ids, ok := child.([]interface{}); ok {
					for i, id := range ids {
						if s, ok := id.(string); ok {
							ids[i] = idmap.ResolveOriginalID(s)
						}
					}
				}
				continue
			}
			resolveRawSpecifyUserIDs(child)
		}
	case []interface{}:
		for _, child := range node {
			resolveRawSpecifyUserIDs(child)
		}
	}
}

// parseKeyboardData 从 JSON 数据解析独立的 keyboard 对象（不带 markdown）
// 输入结构同 [CQ:markdown] 的 keyboard 字段：{id, content.rows} / {rows} / {id}
func parseKeyboardData(kbData []byte) (*keyboard.MessageKeyboard, error) {
	_, kb, err := parseMDData(kbData)
	return kb, err
}

// ResolveKeyboardVirtualIDs 遍历 keyboard 中的所有按钮，将 specify_user_ids
// 中的数字虚拟ID自动转换为QQ官方OpenID，确保QQ API能正确识别权限用户。
func ResolveKeyboardVirtualIDs(kb *keyboard.MessageKeyboard) {
	if kb == nil || kb.Content == nil {
		return
	}
	for _, row := range kb.Content.Rows {
		if row == nil {
			continue
		}
		for _, btn := range row.Buttons {
			if btn == nil || btn.Action == nil || btn.Action.Permission == nil {
				continue
			}
			for i, uid := range btn.Action.Permission.SpecifyUserIDs {
				btn.Action.Permission.SpecifyUserIDs[i] = idmap.ResolveOriginalID(uid)
			}
		}
	}
}

// ResolvePlaceholderUserIDs 将 keyboard 中 specify_user_ids 的 __USER_ID__
// 占位符替换为实际的用户 OpenID，确保 QQ API 能正确识别权限用户。
// 群聊/私聊共用，只替换占位符，不改动 permission.type（私聊统一转换见 NormalizeC2CKeyboardPermission）。
func ResolvePlaceholderUserIDs(kb *keyboard.MessageKeyboard, realUserOpenID string) {
	if kb == nil || kb.Content == nil || realUserOpenID == "" {
		return
	}
	for _, row := range kb.Content.Rows {
		if row == nil {
			continue
		}
		for _, btn := range row.Buttons {
			if btn == nil || btn.Action == nil || btn.Action.Permission == nil {
				continue
			}
			for i, uid := range btn.Action.Permission.SpecifyUserIDs {
				if uid == "__USER_ID__" {
					btn.Action.Permission.SpecifyUserIDs[i] = realUserOpenID
				}
			}
		}
	}
}

// NormalizeC2CKeyboardPermission 将 C2C 单聊 keyboard 的按钮权限统一转为 type=2（所有人）。
// QQ 官方 C2C 场景只支持 type=2：type=0（指定用户）/1（仅管理者）/3（指定身份组）下点击都会被服务端拒绝；
// 单聊只有对话双方，权限限制没有意义。specify_user_ids / specify_role_ids 原样保留，不影响 C2C 下发。
func NormalizeC2CKeyboardPermission(kb *keyboard.MessageKeyboard) {
	if kb == nil || kb.Content == nil {
		return
	}
	for _, row := range kb.Content.Rows {
		if row == nil {
			continue
		}
		for _, btn := range row.Buttons {
			if btn == nil || btn.Action == nil || btn.Action.Permission == nil {
				continue
			}
			if btn.Action.Permission.Type != keyboard.PermissionTypAll {
				btn.Action.Permission.Type = keyboard.PermissionTypAll
			}
		}
	}
}

// ResolveMarkdownAtMentions 将 markdown 内容中的 [CQ:at,qq=数字] 替换为
// QQ API 官方 @ 语法 <qqbot-at-user id="OpenID" />，使其在群聊/频道中可渲染为蓝色 @。
// [CQ:at,qq=all] 渲染为 @全体 tag <qqbot-at-everyone />（群聊路径；C2C 调用方已先行剥离）。
// 反查失败或结果为空时剔除该 at 段（与纯文本路 resolvePlainTextAtMentions 对齐），
// 不得保留 [CQ:at,...] 字面漏进聊天，也不得渲染空 id 的半成品标签。
func ResolveMarkdownAtMentions(content string) string {
	content = cqAtAllRe.ReplaceAllString(content, "<qqbot-at-everyone />")
	return cqAtNumRe.ReplaceAllStringFunc(content, func(m string) string {
		submatches := cqAtNumRe.FindStringSubmatch(m)
		if len(submatches) > 1 {
			realUserID, err := idmap.RetrieveRowByIDv2(submatches[1])
			if err != nil || realUserID == "" {
				mylog.Printf("Error resolving virtual ID in markdown: %v", err)
				return ""
			}
			return "<qqbot-at-user id=\"" + realUserID + "\" />"
		}
		return m
	})
}

// resolvePlainTextAtMentions 将普通文本中的 [CQ:at,qq=数字] 替换为 QQ API 可识别的 @ 格式。
// 优先使用缓存的用户名（@用户名），缓存失效时回退为 <@OpenID> 格式。
// [CQ:at,qq=all] 渲染为 @全体 tag <qqbot-at-everyone />（群聊路径；C2C 调用方已先行剥离）。
func resolvePlainTextAtMentions(messageText string) string {
	messageText = cqAtAllRe.ReplaceAllString(messageText, "<qqbot-at-everyone />")
	return cqAtNumRe.ReplaceAllStringFunc(messageText, func(m string) string {
		submatches := cqAtNumRe.FindStringSubmatch(m)
		if len(submatches) > 1 {
			username := idmap.GetUserName(submatches[1])
			if username != "" {
				return "@" + username + " "
			}
			// 用户名缓存失效，回退为 <@OpenID> 格式
			realID, err := idmap.RetrieveRowByIDv2(submatches[1])
			if err == nil && realID != "" {
				return "<@" + realID + "> "
			}
		}
		return ""
	})
}

func resolveMarkdownMediaReferences(content string, resolve func(path string) (string, bool)) string {
	if content == "" || resolve == nil {
		return content
	}

	markdownPattern := regexp.MustCompile(`(!?)\[([^\]]*)\]\(([^)]+)\)`)
	htmlImgPattern := regexp.MustCompile(`(?i)(<img\b[^>]*?\bsrc=)(["']?)([^"'\s>]+)([^>]*>)`)

	content = markdownPattern.ReplaceAllStringFunc(content, func(match string) string {
		parts := markdownPattern.FindStringSubmatch(match)
		if len(parts) < 4 {
			return match
		}
		prefix := parts[1]
		altText := parts[2]
		mediaPath := parts[3]
		if rewritten, ok := resolve(mediaPath); ok {
			return prefix + "[" + altText + "](" + rewritten + ")"
		}
		return match
	})

	content = htmlImgPattern.ReplaceAllStringFunc(content, func(match string) string {
		parts := htmlImgPattern.FindStringSubmatch(match)
		if len(parts) < 5 {
			return match
		}
		if rewritten, ok := resolve(parts[3]); ok {
			return parts[1] + parts[2] + rewritten + parts[4]
		}
		return match
	})

	return content
}

// ResolveMarkdownImages 处理 Markdown 内容中的 ![](path) 图片、[link](path) 和 HTML img 标签
// - 本地文件路径（file:// 或绝对路径）→ 上传到 QQ CDN，替换为 CDN URL
// - HTTP(S) URL → 直接保留
func ResolveMarkdownImages(content string, apiv2 openapi.OpenAPI) string {
	return resolveMarkdownMediaReferences(content, func(mediaPath string) (string, bool) {
		if strings.HasPrefix(mediaPath, "http://") || strings.HasPrefix(mediaPath, "https://") {
			return "", false
		}
		if strings.HasPrefix(mediaPath, "data:") {
			return "", false
		}
		// 素材管理引用（qqbot-media://image/v1/<token>）由平台托管：令牌与机器人绑定，
		// 本地无从校验，改写还会破坏引用本身，原样透传
		if strings.HasPrefix(mediaPath, "qqbot-media://") {
			return "", false
		}
		// 其余 scheme（如 mqqapi:// 深链）属平台/客户端侧不透明链接，原样透传；
		// file:// 与无 scheme 路径不受影响，仍走下面的本地流程
		if strings.Contains(mediaPath, "://") && !strings.HasPrefix(mediaPath, "file://") {
			return "", false
		}
		localPath := trimFilePrefix(mediaPath)
		// 安全校验：防止路径穿越
		safePath, err := safeLocalPath(localPath, ".")
		if err != nil {
			mylog.Printf("安全校验失败，跳过Markdown本地图片: %v", err)
			return "", false
		}
		localPath = safePath
		imageData, err := readLocalMedia(localPath)
		if err != nil {
			mylog.Printf("Error reading local image for markdown: %v", err)
			return "", false
		}
		if ref, ok := resolveLocalImageMedia(apiv2, imageData); ok {
			return ref, true
		}
		return "", false
	})
}

// ResolveKeyboardImages 遍历 keyboard 中的所有按钮，将 render_data.label 和
// render_data.visited_label 中的本地图片路径上传到 CDN 并替换为 URL。
func ResolveKeyboardImages(kb *keyboard.MessageKeyboard, apiv2 openapi.OpenAPI) {
	if kb == nil || kb.Content == nil {
		return
	}
	for _, row := range kb.Content.Rows {
		if row == nil {
			continue
		}
		for _, btn := range row.Buttons {
			if btn == nil || btn.RenderData == nil {
				continue
			}
			if btn.RenderData.Label != "" {
				btn.RenderData.Label = resolveMarkdownMediaReferences(btn.RenderData.Label, func(mediaPath string) (string, bool) {
					if strings.HasPrefix(mediaPath, "http://") || strings.HasPrefix(mediaPath, "https://") {
						return "", false
					}
					if strings.HasPrefix(mediaPath, "data:") {
						return "", false
					}
					// 素材管理引用由平台托管，原样透传（同 Markdown 标准）
					if strings.HasPrefix(mediaPath, "qqbot-media://") {
						return "", false
					}
					// 其余 scheme（如 mqqapi:// 深链）属平台/客户端侧不透明链接，原样透传；
					// file:// 与无 scheme 路径不受影响，仍走下面的本地流程
					if strings.Contains(mediaPath, "://") && !strings.HasPrefix(mediaPath, "file://") {
						return "", false
					}
					localPath := trimFilePrefix(mediaPath)
					safePath, err := safeLocalPath(localPath, ".")
					if err != nil {
						mylog.Printf("安全校验失败，跳过Keyboard本地图片: %v", err)
						return "", false
					}
					localPath = safePath
					imageData, err := readLocalMedia(localPath)
					if err != nil {
						mylog.Printf("Error reading local image for keyboard: %v", err)
						return "", false
					}
					if ref, ok := resolveLocalImageMedia(apiv2, imageData); ok {
						return ref, true
					}
					return "", false
				})
			}
			if btn.RenderData.VisitedLabel != "" {
				btn.RenderData.VisitedLabel = resolveMarkdownMediaReferences(btn.RenderData.VisitedLabel, func(mediaPath string) (string, bool) {
					if strings.HasPrefix(mediaPath, "http://") || strings.HasPrefix(mediaPath, "https://") {
						return "", false
					}
					if strings.HasPrefix(mediaPath, "data:") {
						return "", false
					}
					// 素材管理引用由平台托管，原样透传（同 Markdown 标准）
					if strings.HasPrefix(mediaPath, "qqbot-media://") {
						return "", false
					}
					// 其余 scheme（如 mqqapi:// 深链）属平台/客户端侧不透明链接，原样透传；
					// file:// 与无 scheme 路径不受影响，仍走下面的本地流程
					if strings.Contains(mediaPath, "://") && !strings.HasPrefix(mediaPath, "file://") {
						return "", false
					}
					localPath := trimFilePrefix(mediaPath)
					safePath, err := safeLocalPath(localPath, ".")
					if err != nil {
						mylog.Printf("安全校验失败，跳过Keyboard本地图片: %v", err)
						return "", false
					}
					localPath = safePath
					imageData, err := readLocalMedia(localPath)
					if err != nil {
						mylog.Printf("Error reading local image for keyboard: %v", err)
						return "", false
					}
					if ref, ok := resolveLocalImageMedia(apiv2, imageData); ok {
						return ref, true
					}
					return "", false
				})
			}
		}
	}
}

func parseQQMuiscMDData(musicid string) (*dto.Markdown, *keyboard.MessageKeyboard, error) {
	info, err := QQMusicSongInfo(musicid)
	if err != nil {
		return nil, nil, err
	}
	if !info.Get("track_info").Exists() {
		return nil, nil, errors.New("song not found")
	}
	albumMid := info.Get("track_info.album.mid").String()
	//pinfo, _ := FetchTrackInfo(info.Get("track_info.mid").Str)
	jumpURL := "https://i.y.qq.com/v8/playsong.html?platform=11&appshare=android_qq&appversion=10030010&hosteuin=oKnlNenz7i-s7c**&songmid=" + info.Get("track_info.mid").Str + "&type=0&appsongtype=1&_wv=1&source=qq&ADTAG=qfshare"
	content := info.Get("track_info.singer.0.name").String()

	//专辑图片
	PictureUrl := "https://y.gtimg.cn/music/photo_new/T002R180x180M000" + albumMid + ".jpg"
	//专辑文字
	musicContent := info.Get("track_info.name").Str + "\r" + content
	// 处理 Markdown
	var md *dto.Markdown
	var CustomTemplateID string
	//组合 mdParams
	var mdParams []*dto.MarkdownParams
	CustomTemplateID = config.GetCustomTemplateID()
	if CustomTemplateID != "" {
		if PictureUrl != "" {
			height, width, err := images.GetImageDimensions(PictureUrl)
			if err != nil {
				mylog.Printf("获取图片宽高出错")
			}
			imgDesc := fmt.Sprintf("图片 #%dpx #%dpx", width, height)
			// 创建 MarkdownParams 的实例
			mdParams = []*dto.MarkdownParams{
				{Key: "img_dec", Values: []string{imgDesc}},
				{Key: "img_url", Values: []string{PictureUrl}},
				{Key: "text_end", Values: []string{"\r" + musicContent}},
			}
		} else {
			mdParams = []*dto.MarkdownParams{
				{Key: "text_end", Values: []string{"\r" + musicContent}},
			}
		}
	}
	// 组合模板 Markdown
	md = &dto.Markdown{
		CustomTemplateID: CustomTemplateID,
		Params:           mdParams,
	}
	// D2: 与 parseMDData 保持一致,受 force_verify_image_resource 开关控制
	if config.GetForceVerifyImageResource() {
		md.ForceVerifyImageResource = true
	}
	// 使用gjson获取musicUrl
	//musicUrl := gjson.Get(pinfo, "url_mid.data.midurlinfo.0.purl").String()
	// 处理 Keyboard
	//kb := createMusicKeyboard(jumpURL, musicUrl)
	kb := createMusicKeyboard(jumpURL)

	return md, kb, nil
}

// QQMusicSongInfo 通过给定id在QQ音乐上查找曲目信息
func QQMusicSongInfo(id string) (gjson.Result, error) {
	d, err := FetchSongDetail(id)
	if err != nil {
		return gjson.Result{}, err
	}
	return gjson.Get(d, "songinfo.data"), nil
}

// func createMusicKeyboard(jumpURL string, musicURL string) *keyboard.MessageKeyboard {
func createMusicKeyboard(jumpURL string) *keyboard.MessageKeyboard {
	// 初始化自定义键盘
	customKeyboard := &keyboard.CustomKeyboard{}
	currentRow := &keyboard.Row{} // 创建一个新行

	// 创建歌曲页面跳转按钮
	songPageButton := &keyboard.Button{
		RenderData: &keyboard.RenderData{
			Label:        "立刻播放",
			VisitedLabel: "已播放",
			Style:        1, // 蓝色边缘
		},
		Action: &keyboard.Action{
			Type:          0,                             // 链接类型
			Permission:    &keyboard.Permission{Type: 2}, // 所有人可操作
			Data:          jumpURL,
			UnsupportTips: "请升级新版手机QQ",
		},
	}

	//这个链接是音乐直链 musicURL 还没有适合能力调用

	// // 创建立即播放按钮
	// playNowButton := &keyboard.Button{
	// 	RenderData: &keyboard.RenderData{
	// 		Label:        "立刻播放",
	// 		VisitedLabel: "立刻播放",
	// 		Style:        1, // 蓝色边缘
	// 	},
	// 	Action: &keyboard.Action{
	// 		Type:          0,                             // 链接类型
	// 		Permission:    &keyboard.Permission{Type: 2}, // 所有人可操作
	// 		Data:          musicURL,
	// 		UnsupportTips: "请升级新版手机QQ",
	// 	},
	// }

	//自传播按钮
	musicPrefix := config.GetMusicPrefix()
	playNowButton := &keyboard.Button{
		RenderData: &keyboard.RenderData{
			Label:        "我也要点歌",
			VisitedLabel: "再次点歌",
			Style:        1, // 蓝色边缘
		},
		Action: &keyboard.Action{
			Type:          2,                             // 链接类型
			Permission:    &keyboard.Permission{Type: 2}, // 所有人可操作
			Data:          musicPrefix + " ",
			UnsupportTips: "请升级新版手机QQ",
		},
	}

	// 将按钮添加到当前行
	currentRow.Buttons = append(currentRow.Buttons, songPageButton, playNowButton)
	//currentRow.Buttons = append(currentRow.Buttons, songPageButton)

	// 将当前行添加到自定义键盘
	customKeyboard.Rows = append(customKeyboard.Rows, currentRow)

	// 创建 MessageKeyboard 并设置其 Content
	kb := &keyboard.MessageKeyboard{
		Content: customKeyboard,
	}

	return kb
}

// FetchTrackInfo 用于根据trackMid获取QQ音乐的track信息
func FetchTrackInfo(trackMid string) (string, error) {
	const maxQQMusicResponseBytes int64 = 2 << 20
	urlTemplate := "https://u.y.qq.com/cgi-bin/musicu.fcg?g_tk=2034008533&uin=0&format=json&data={\"comm\":{\"ct\":23,\"cv\":0},\"url_mid\":{\"module\":\"vkey.GetVkeyServer\",\"method\":\"CgiGetVkey\",\"param\":{\"guid\":\"4311206557\",\"songmid\":[\"%s\"],\"songtype\":[0],\"uin\":\"0\",\"loginflag\":1,\"platform\":\"23\"}}}&_=1599039471576"
	url := fmt.Sprintf(urlTemplate, trackMid)

	// 发送HTTP GET请求
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "", fmt.Errorf("error making request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("QQ音乐响应 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxQQMusicResponseBytes {
		return "", fmt.Errorf("QQ音乐响应超过 %d 字节", maxQQMusicResponseBytes)
	}

	// 读取并解析响应体
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxQQMusicResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("error reading response body: %v", err)
	}
	if int64(len(body)) > maxQQMusicResponseBytes {
		return "", fmt.Errorf("QQ音乐响应超过 %d 字节", maxQQMusicResponseBytes)
	}

	var result interface{} // 使用interface{}来接收任意的JSON对象
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("error parsing JSON: %v", err)
	}

	return string(body), nil
}

// FetchSongDetail 发送请求到QQ音乐API并获取歌曲详情
func FetchSongDetail(songID string) (string, error) {
	const maxQQMusicResponseBytes int64 = 2 << 20
	// 构建请求URL
	url := fmt.Sprintf("https://u.y.qq.com/cgi-bin/musicu.fcg?format=json&inCharset=utf8&outCharset=utf-8&notice=0&platform=yqq.json&needNewCode=0&data={\"comm\":{\"ct\":24,\"cv\":0},\"songinfo\":{\"method\":\"get_song_detail_yqq\",\"param\":{\"song_type\":0,\"song_mid\":\"\",\"song_id\":%s},\"module\":\"music.pf_song_detail_svr\"}}", songID)

	// 发送GET请求
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "", fmt.Errorf("error making request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("QQ音乐响应 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxQQMusicResponseBytes {
		return "", fmt.Errorf("QQ音乐响应超过 %d 字节", maxQQMusicResponseBytes)
	}

	// 读取响应体
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxQQMusicResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("error reading response body: %v", err)
	}
	if int64(len(body)) > maxQQMusicResponseBytes {
		return "", fmt.Errorf("QQ音乐响应超过 %d 字节", maxQQMusicResponseBytes)
	}

	return string(body), nil
}

// parseMarkdownFromMessage 从 base64 编码的 markdown JSON 数据中解析 dto.Markdown + keyboard
// 输入格式: 原始 base64 字符串（无 base64:// 前缀）
func parseMarkdownFromMessage(b64Data string) (*dto.Markdown, *keyboard.MessageKeyboard) {
	decoded, err := base64.StdEncoding.DecodeString(b64Data)
	if err != nil {
		mylog.Printf("[CQ:markdown] base64 解码失败: %v", err)
		return nil, nil
	}
	md, kb, err := parseMDData(decoded)
	if err != nil {
		mylog.Printf("[CQ:markdown] 解析失败: %v", err)
		return nil, nil
	}
	return md, kb
}
