// 处理收到的信息事件
package Processor

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/unioncache"

	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/websocket/client"
)

// ProcessGroupMessage 处理群组消息
func (p *Processors) ProcessGroupMessage(data *dto.WSGroupATMessageData) error {
	// 获取s
	s := client.GetGlobalS()

	// 转换appid
	AppIDString := strconv.FormatUint(p.Settings.AppID, 10)

	// 获取当前时间的13位毫秒级时间戳
	currentTimeMillis := time.Now().UnixNano() / 1e6

	// 构造echostr，包括AppID，原始的s变量和当前时间戳
	echostr := fmt.Sprintf("%s_%d_%d", AppIDString, s, currentTimeMillis)

	var userid64 int64
	var GroupID64 int64
	var err error
	// GROUP_AT_MESSAGE_CREATE 必然是 @ 机器人的消息
	toMe := true

	if _, err := idmap.RecordQQGroupMessageReception(data.GroupID, data.ID, false); err != nil {
		mylog.Errorf("[idmap] 更新QQ群全量消息接收标志失败: group=%s message=%s event=GROUP_AT_MESSAGE_CREATE error=%v", data.GroupID, data.ID, err)
	}

	if data.Author == nil || data.Author.ID == "" {
		mylog.Printf("出现ID为空未知错误.%v\n", data)
		return nil
	}

	// 从事件 message_scene.ext[] 提取 msg_idx=REFIDX_* 存储，供出站 [CQ:reply] 引用时使用
	echo.StoreRefIdxFromScene(data.ID, data.MessageScene)

	// 改变之前先存
	if data.Author.UnionOpenID != "" && data.Author.ID != "" {
		unioncache.Store(data.Author.ID, data.Author.UnionOpenID)
	}

	var platform string
	if config.GetUnionID() {
		data.Author.ID = data.Author.UnionOpenID
		platform = "unionqq"
	} else {
		platform = "qq"
	}

	if !config.GetStringOb11() {
		if config.GetIdmapPro() {
			//将真实id转为int userid64
			GroupID64, userid64, err = idmap.StoreIDv2Pro(data.GroupID, data.Author.ID)
			if err != nil {
				mylog.Errorf("Error storing ID: %v", err)
			}
			//当参数不全
			_, _ = idmap.StoreIDv2(data.GroupID)
			_, _ = idmap.StoreIDv2(data.Author.ID)
			if !config.GetHashIDValue() {
				mylog.Errorf("避坑日志:你开启了高级id转换,请设置hash_id为true,并且删除idmaps并重启")
			}
			//补救措施
			idmap.SimplifiedStoreID(data.Author.ID)
			//补救措施
			idmap.SimplifiedStoreID(data.GroupID)
			//补救措施
			echo.AddMsgIDv3(AppIDString, data.GroupID, data.ID)
		} else {
			// 映射str的GroupID到int
			GroupID64, err = idmap.StoreIDv2(data.GroupID)
			if err != nil {
				mylog.Errorf("failed to convert GroupID64 to int: %v", err)
				return nil
			}
			// 映射str的userid到int
			userid64, err = idmap.StoreIDv2(data.Author.ID)
			if err != nil {
				mylog.Printf("Error storing ID: %v", err)
				return nil
			}
			// 缓存用户名，供出站 [CQ:at,qq=虚拟ID] 转换为 <@username>
			if data.Author.Username != "" {
				idmap.StoreUserName(strconv.FormatInt(userid64, 10), data.Author.Username)
			}
		}
	}

	// 联合 mentions 数组识别 @bot：GROUP_AT_MESSAGE_CREATE 的群内 OpenID 与
	// Ready 事件的 me.ID 格式不同，若不在此注册，RevertTransformedText 无法把
	// <@bot> 判定为自身，会落入 idmap 反查（反查失败时 <@bot> 裸文本残留或被误转换）。
	// is_you 字段在部分场景可能不准确，因此 bot:true 的 OpenID 也一并注册。
	for _, mention := range data.Mentions {
		if mention.IsYou || mention.Bot {
			handlers.RememberSelfAtID(mention.ID)
		}
	}
	data = handlers.NormalizeForwardedGroupATMention(data, p.Settings.DisableWS)

	var messageText string
	GetDisableErrorChan := config.GetDisableErrorChan()

	//当屏蔽错误通道时候=性能模式 不解析at 不解析图片
	if !GetDisableErrorChan {
		// 转换at
		messageText = handlers.RevertTransformedText(data, "group", p.Api, p.Apiv2, GroupID64, userid64, config.GetWhiteEnable(4))
		if messageText == "" {
			mylog.Printf("信息被自定义黑白名单拦截")
			return nil
		}

		//框架内指令
		if err := p.HandleFrameworkCommand(messageText, data, "group"); err != nil {
			mylog.Errorf("处理 GROUP_AT_MESSAGE_CREATE 框架指令失败: %v", err)
		}
	} else {
		// 减少无用的性能开支
		messageText = data.Content

		if messageText == "/ " {
			messageText = " "
		}

		if messageText == " / " {
			messageText = " "
		}
		messageText = strings.TrimSpace(messageText)

		// 检查是否需要移除前缀
		if config.GetRemovePrefixValue() {
			// 移除消息内容中第一次出现的 "/"
			if idx := strings.Index(messageText, "/"); idx != -1 {
				messageText = messageText[:idx] + messageText[idx+1:]
			}
		}

	}

	// 被动消息（GROUP_AT_MESSAGE_CREATE）中，消息本身已包含 @bot，
	// 不需要再添加 [CQ:at,qq=AppID]，否则会导致重复 @。
	// add_at_group 仅在全量群消息（GROUP_MESSAGE_CREATE）中生效，
	// 因为全量消息中的 @bot 始终被剥离，需要 add_at_group 补回。

	var messageID int
	//映射str的messageID到int
	if !config.GetStringOb11() {
		var messageID64 int64
		if config.GetMemoryMsgid() {
			messageID64, err = echo.StoreCacheInMemory(data.ID)
			if err != nil {
				mylog.Errorf("Error storing ID: %v", err)
				return nil
			}
		} else {
			messageID64, err = idmap.StoreCachev2(data.ID)
			if err != nil {
				mylog.Errorf("Error storing ID: %v", err)
				return nil
			}
		}
		messageID = safeMessageID(messageID64)
	}
	// 记录该群该用户最新一条消息的 real msg_id（用于 delete_group_msg 撤回）
	idmap.StoreLatestMsgID(data.GroupID, data.Author.ID, data.ID)

	if config.GetAutoBind() {
		if len(data.Attachments) > 0 && data.Attachments[0].URL != "" {
			p.Autobind(data)
		}
	}

	// 如果在Array模式下, 则处理Message为Segment格式
	var segmentedMessages interface{} = messageText
	if config.GetArrayValue() {
		segmentedMessages = handlers.ConvertToSegmentedMessage(data)
	}

	var IsBindedUserId, IsBindedGroupId bool
	if !config.GetStringOb11() {
		if config.GetHashIDValue() {
			IsBindedUserId = idmap.CheckValue(data.Author.ID, userid64)
			IsBindedGroupId = idmap.CheckValue(data.GroupID, GroupID64)
		} else {
			IsBindedUserId = idmap.CheckValuev2(userid64)
			IsBindedGroupId = idmap.CheckValuev2(GroupID64)
		}
	}

	var selfid64 int64
	if config.GetUseUin() {
		selfid64 = config.GetUinint64()
	} else {
		selfid64 = int64(p.Settings.AppID)
	}

	//mylog.Printf("回调测试-群:%v\n", segmentedMessages)
	var groupMsg OnebotGroupMessage
	var groupMsgS OnebotGroupMessageS
	var groupMsgMap map[string]interface{}

	// 是否使用string形式上报
	if !config.GetStringOb11() {
		groupMsg = OnebotGroupMessage{
			RawMessage:  messageText,
			Message:     segmentedMessages,
			MessageID:   messageID,
			GroupID:     GroupID64,
			MessageType: "group",
			PostType:    "message",
			SelfID:      selfid64,
			UserID:      userid64,
			Sender: Sender{
				UserID: userid64,
				Sex:    "0",
				Age:    0,
				Area:   "0",
				Level:  "0",
			},
			SubType: "normal",
			Time:    time.Now().Unix(),
			ToMe:    toMe,
		}
		//增强配置
		   if !config.GetNativeOb11() {
		    groupMsg.RealMessageType = "group"
		    groupMsg.IsBindedUserId = IsBindedUserId
		    groupMsg.IsBindedGroupId = IsBindedGroupId
		    groupMsg.RealGroupID = data.GroupID
		    groupMsg.RealUserID = data.Author.ID
		    groupMsg.Avatar, _ = GenerateAvatarURLV2(data.Author.ID)
		    groupMsg.MsgIdx = echo.GetRefIdx(data.ID)
		   }
		   groupMsg.IsFullGroupMessage = false
		groupMsg.UnionGroupOpenID = data.UnionGroupOpenID
		//根据条件判断是否增加nick和card（card_and_nick > member_nickname > username）
		groupMsg.Sender.Nickname, groupMsg.Sender.Card = resolveNicknameAndCard(data.Author, config.GetCardAndNick())
		// 根据条件判断是否添加Echo字段
		if config.GetTwoWayEcho() {
			groupMsg.Echo = echostr
			//用向应用端(如果支持)发送echo,来确定客户端的send_msg对应的触发词原文
			echo.AddMsgIDv3(AppIDString, echostr, messageText)
		}
		// 获取MasterID数组
		masterIDs := config.GetMasterID()

		// 判断userid64是否在masterIDs数组里
		isMaster := false
		for _, id := range masterIDs {
			if strconv.FormatInt(userid64, 10) == id {
				isMaster = true
				break
			}
		}

		// 优先使用 QQ API 返回的 member_role，兼容 OneBot V11
		if data.Author != nil && data.Author.MemberRole != "" {
			groupMsg.Sender.Role = data.Author.MemberRole
		} else if isMaster {
			groupMsg.Sender.Role = "owner"
		} else {
			groupMsg.Sender.Role = "member"
		}
		// 将当前s和appid和message进行映射
		echo.AddMsgID(AppIDString, s, data.ID)
		echo.AddMsgType(AppIDString, s, "group")
		//为不支持双向echo的ob服务端映射
		echo.AddMsgID(AppIDString, GroupID64, data.ID)
		//将当前的userid和groupid和msgid进行一个更稳妥的映射
		echo.AddMsgIDv2(AppIDString, GroupID64, userid64, data.ID)
		//储存当前群或频道号的类型
		idmap.WriteConfigv2(fmt.Sprint(GroupID64), "type", "group")
		//映射类型
		echo.AddMsgType(AppIDString, GroupID64, "group")
		//懒message_id池
		echo.AddLazyMessageId(strconv.FormatInt(GroupID64, 10), data.ID, time.Now())
		//懒message_id池
		echo.AddLazyMessageIdv2(strconv.FormatInt(GroupID64, 10), strconv.FormatInt(userid64, 10), data.ID, time.Now())
		// 如果要使用string参数action
		if config.GetStringAction() {
			//懒message_id池
			echo.AddLazyMessageId(data.GroupID, data.ID, time.Now())
			//懒message_id池
			echo.AddLazyMessageIdv2(data.GroupID, data.Author.ID, data.ID, time.Now())
		}
		// 调试
		PrintStructWithFieldNames(groupMsg)

		// Convert OnebotGroupMessage to map and send
		groupMsgMap = structToMap(groupMsg)
	} else {
		var imgurl string
		// 自用的地方,也有一点用,有图片的时候Sender.Area是图片url(这个字段本是废弃了)
		if len(data.Attachments) > 0 {
			imgurl = data.Attachments[0].URL
		}
		groupMsgS = OnebotGroupMessageS{
			RawMessage:  messageText,
			Message:     segmentedMessages,
			MessageID:   data.ID,
			GroupID:     data.GroupID,
			MessageType: "group",
			PostType:    "message",
			SelfID:      selfid64,
			UserID:      data.Author.ID,
			Sender: Sender{
				UserID: userid64,
				Sex:    "0",
				Age:    0,
				Area:   imgurl,
				Level:  "0",
			},
			SubType:  "normal",
			Time:     time.Now().Unix(),
			ToMe:     toMe,
			Platform: platform,
		}
		// 增强配置
		   if !config.GetNativeOb11() {
		    groupMsgS.RealMessageType = "group"
		    groupMsgS.RealGroupID = data.GroupID
		    groupMsgS.RealUserID = data.Author.ID
		    groupMsgS.Avatar, _ = GenerateAvatarURLV2(data.Author.ID)
		    groupMsgS.MsgIdx = echo.GetRefIdx(data.ID)
		   }
		   groupMsgS.IsFullGroupMessage = false
		groupMsgS.UnionGroupOpenID = data.UnionGroupOpenID
		//根据条件判断是否增加nick和card（card_and_nick > member_nickname > username）
		groupMsgS.Sender.Nickname, groupMsgS.Sender.Card = resolveNicknameAndCard(data.Author, config.GetCardAndNick())
		// 根据条件判断是否添加Echo字段
		if config.GetTwoWayEcho() {
			groupMsgS.Echo = echostr
			//用向应用端(如果支持)发送echo,来确定客户端的send_msg对应的触发词原文
			echo.AddMsgIDv3(AppIDString, echostr, messageText)
		}
		// 获取MasterID数组
		masterIDs := config.GetMasterID()

		// 判断userid64是否在masterIDs数组里
		isMaster := false
		for _, id := range masterIDs {
			if strconv.FormatInt(userid64, 10) == id {
				isMaster = true
				break
			}
		}
		// 优先使用 QQ API 返回的 member_role，兼容 OneBot V11
		if data.Author != nil && data.Author.MemberRole != "" {
			groupMsgS.Sender.Role = data.Author.MemberRole
		} else if isMaster {
			groupMsgS.Sender.Role = "owner"
		} else {
			groupMsgS.Sender.Role = "member"
		}
		// 将当前s和appid和message进行映射
		echo.AddMsgID(AppIDString, s, data.ID)
		echo.AddMsgType(AppIDString, s, "group")
		//储存当前群或频道号的类型
		go idmap.WriteConfigv2(data.GroupID, "type", "group")
		//懒message_id池
		echo.AddLazyMessageId(data.GroupID, data.ID, time.Now())
		//懒message_id池
		echo.AddLazyMessageIdv2(data.GroupID, data.Author.ID, data.ID, time.Now())
		// 调试
		PrintStructWithFieldNames(groupMsgS)
		// Convert OnebotGroupMessage to map and send
		groupMsgMap = structToMap(groupMsgS)
	}

	//消息台会话历史（收）：只读旁路
	recordInboundHistory("group", data.GroupID, messageText)

	// 如果不是性能模式
	if !GetDisableErrorChan {
		//上报信息到onebotv11应用端(正反ws) 并等待返回
		p.dispatchInbound(data, groupMsgMap, func() { go p.BroadcastMessageToAll(groupMsgMap, p.Apiv2, data) })
	} else {
		// FAF式
		p.dispatchInbound(data, groupMsgMap, func() { go p.BroadcastMessageToAllFAF(groupMsgMap, p.Apiv2, data) })
	}

	return nil
}
