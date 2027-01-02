// 处理收到的信息事件
package Processor

import (
	"fmt"
	"strconv"
	"time"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/websocket/client"
)

// ProcessC2CMessage 处理C2C消息 群私聊
func (p *Processors) ProcessC2CMessage(data *dto.WSC2CMessageData) error {
	// 打印data结构体
	PrintStructWithFieldNames(data)

	// 从私信中提取必要的信息 这是测试回复需要用到
	//recipientID := data.Author.ID
	//ChannelID := data.ChannelID
	//sourece是源头频道
	//GuildID := data.GuildID

	if data.Author == nil || data.Author.ID == "" {
		mylog.Printf("出现ID为空未知错误.%v\n", data)
		return nil
	}

	// 从事件 message_scene.ext[] 提取 msg_idx=REFIDX_* 存储，供出站 [CQ:reply] 引用时使用
	echo.StoreRefIdxFromScene(data.ID, data.MessageScene)

	//获取当前的s值 当前ws连接所收到的信息条数
	s := client.GetGlobalS()

	//转换appidstring
	AppIDString := strconv.FormatUint(p.Settings.AppID, 10)
		// 获取当前时间的13位毫秒级时间戳
		currentTimeMillis := time.Now().UnixNano() / 1e6
		// 构造echostr，包括AppID，原始的s变量和当前时间戳
		echostr := fmt.Sprintf("%s_%d_%d", AppIDString, s, currentTimeMillis)
		var userid64 int64
		var err error
		// 修 H2：string_ob11 模式与群消息对齐，跳过虚拟 ID 映射，上报真实 string ID
		if !config.GetStringOb11() {
			if config.GetIdmapPro() {
				//将真实id转为int userid64
				_, userid64, err = idmap.StoreIDv2Pro("group_private", data.Author.ID)
				if err != nil {
					mylog.Errorf("Error storing ID: %v", err)
				}
				//当参数不全
				_, _ = idmap.StoreIDv2(data.Author.ID)
				if !config.GetHashIDValue() {
					mylog.Errorf("避坑日志:你开启了高级id转换,请设置hash_id为true,并且删除idmaps并重启")
				}
				//补救措施
				idmap.SimplifiedStoreID(data.Author.ID)
				//补救措施
				echo.AddMsgIDv3(AppIDString, data.Author.ID, data.ID)
			} else {
				//将真实id转为int userid64
				userid64, err = idmap.StoreIDv2(data.Author.ID)
				if err != nil {
					mylog.Errorf("Error storing ID: %v", err)
				}
			}
		}
		mylog.Printf("[message] c2c id mapped: raw_user=%s vUser=%d", data.Author.ID, userid64)

		//收到私聊信息调用的具体还原步骤
		//1,idmap还原真实userid,
		//发信息使用的是userid
		var messageID int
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
			mylog.Printf("[message] c2c msg_id mapped: raw_msg=%s vMsg=%d", data.ID, messageID64)
		}
		if config.GetAutoBind() {
			if len(data.Attachments) > 0 && data.Attachments[0].URL != "" {
				p.Autobind(data)
			}
		}
		//转换at
		messageText := handlers.RevertTransformedText(data, "group_private", p.Api, p.Apiv2, userid64, userid64, config.GetWhiteEnable(5))
		if messageText == "" {
			mylog.Printf("信息被自定义黑白名单拦截")
			return nil
		}
		//框架内指令
		p.HandleFrameworkCommand(messageText, data, "group_private")
		// 如果在Array模式下, 则处理Message为Segment格式
		var segmentedMessages interface{} = messageText
		if config.GetArrayValue() {
			segmentedMessages = handlers.ConvertToSegmentedMessage(data)
		}
		var IsBindedUserId bool
		if !config.GetStringOb11() {
			if config.GetHashIDValue() {
				IsBindedUserId = idmap.CheckValue(data.Author.ID, userid64)
			} else {
				IsBindedUserId = idmap.CheckValuev2(userid64)
			}
		}

		var selfid64 int64
		if config.GetUseUin() {
			selfid64 = config.GetUinint64()
		} else {
			selfid64 = int64(p.Settings.AppID)
		}

		// 私聊无群名片概念：nickname 取 member_nickname || username，不上报 card
		privateNickname, _ := resolveNicknameAndCard(data.Author, "")
		// 修 H2：按 string_ob11 双分支构造上报结构
		var privateMsgMap map[string]interface{}
		if !config.GetStringOb11() {
			privateMsg := OnebotPrivateMessage{
				RawMessage:  messageText,
				Message:     segmentedMessages,
				MessageID:   messageID,
				MessageType: "private",
				PostType:    "message",
				SelfID:      selfid64,
				UserID:      userid64,
				Sender: PrivateSender{
					Nickname: privateNickname, // 2026-11-16 起官方事件带 member_nickname，取 member_nickname || username
					UserID:   userid64,
				},
				SubType: "friend",
				Time:    time.Now().Unix(),
			}
			// 额外字段
			if !config.GetNativeOb11() {
				privateMsg.RealMessageType = "group_private"
				privateMsg.IsBindedUserId = IsBindedUserId
				privateMsg.RealUserID = data.Author.ID
				privateMsg.Avatar, _ = GenerateAvatarURLV2(data.Author.ID)
				privateMsg.MsgIdx = echo.GetRefIdx(data.ID)
			}
			// 根据条件判断是否添加Echo字段
			if config.GetTwoWayEcho() {
				privateMsg.Echo = echostr
				//用向应用端(如果支持)发送echo,来确定客户端的send_msg对应的触发词原文
				echo.AddMsgIDv3(AppIDString, echostr, messageText)
			}
			// 将当前s和appid和message进行映射
			echo.AddMsgID(AppIDString, s, data.ID)
			echo.AddMsgType(AppIDString, s, "group_private")
			//其实不需要用AppIDString,因为gensokyo是单机器人框架
			//可以试着开发一个,会很棒的
			echo.AddMsgID(AppIDString, userid64, data.ID)

			//懒message_id池
			echo.AddLazyMessageId(strconv.FormatInt(userid64, 10), data.ID, time.Now())

			//储存类型
			echo.AddMsgType(AppIDString, userid64, "group_private")
			//储存当前群或频道号的类型
			idmap.WriteConfigv2(fmt.Sprint(userid64), "type", "group_private")

			// 调试
			PrintStructWithFieldNames(privateMsg)

			// Convert OnebotGroupMessage to map and send
			privateMsgMap = structToMap(privateMsg)
		} else {
			// string_ob11：message_id/user_id 为真实 string；M1-B：sender.user_id 为真实 OpenID 字符串而非 0
			privateMsgS := OnebotPrivateMessageS{
				RawMessage:  messageText,
				Message:     segmentedMessages,
				MessageID:   data.ID,
				MessageType: "private",
				PostType:    "message",
				SelfID:      selfid64,
				UserID:      data.Author.ID,
				Sender: PrivateSenderS{
					Nickname: privateNickname, // 2026-11-16 起官方事件带 member_nickname，取 member_nickname || username
					UserID:   data.Author.ID,
				},
				SubType: "friend",
				Time:    time.Now().Unix(),
			}
			// 额外字段
			if !config.GetNativeOb11() {
				privateMsgS.RealMessageType = "group_private"
				privateMsgS.RealUserID = data.Author.ID
				privateMsgS.Avatar, _ = GenerateAvatarURLV2(data.Author.ID)
				privateMsgS.MsgIdx = echo.GetRefIdx(data.ID)
			}
			// 根据条件判断是否添加Echo字段
			if config.GetTwoWayEcho() {
				privateMsgS.Echo = echostr
				//用向应用端(如果支持)发送echo,来确定客户端的send_msg对应的触发词原文
				echo.AddMsgIDv3(AppIDString, echostr, messageText)
			}
			// 将当前s和appid和message进行映射（真实 ID 维度）
			echo.AddMsgID(AppIDString, s, data.ID)
			echo.AddMsgType(AppIDString, s, "group_private")
			echo.AddMsgIDv3(AppIDString, data.Author.ID, data.ID)

			//懒message_id池（真实 user_id 维度）
			echo.AddLazyMessageId(data.Author.ID, data.ID, time.Now())

			//储存当前群或频道号的类型
			idmap.WriteConfigv2(data.Author.ID, "type", "group_private")

			// 调试
			PrintStructWithFieldNames(privateMsgS)

			privateMsgMap = structToMap(privateMsgS)
		}
		//消息台会话历史（收）：只读旁路
		recordInboundHistory("c2c", data.Author.ID, messageText)
		//上报信息到onebotv11应用端(正反ws)
		p.dispatchInbound(data, privateMsgMap, func() { go p.BroadcastMessageToAll(privateMsgMap, p.Apiv2, data) })
		//组合FriendData
		struserid := strconv.FormatInt(userid64, 10)
		if config.GetStringOb11() {
			struserid = data.Author.ID
		}
		userdata := structs.FriendData{
			Nickname: privateNickname,
			Remark:   "",
			UserID:   struserid,
		}
		//缓存私信好友列表
		idmap.StoreUserInfo(data.Author.ID, userdata)

	return nil
}
