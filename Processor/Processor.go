// 处理收到的信息事件
// 拆分后本文件保留：构造器与 WS 客户端登记、bind 绑定操作、Autobind、头像/Markdown 辅助及消息结构体；
// 框架命令系统见 commands.go，对外广播与消息发送见 sending.go。
package Processor

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/images"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/dto/keyboard"
	"github.com/tencent-connect/botgo/openapi"
)

// Processor 结构体用于处理消息
type Processors struct {
	Api             openapi.OpenAPI                   // API 类型
	Apiv2           openapi.OpenAPI                   //群的API
	Settings        *structs.Settings                 // 使用指针
	Wsclient        []*wsclient.WebSocketClient       // 指针的切片
	WsServerClients []callapi.WebSocketServerClienter //ws server被连接的客户端

	// wsServerMu 保护 WsServerClients：增删一律走 Add/RemoveWsServerClient（写侧加锁），
	// 遍历一律走 WsServerClientsSnapshot() 取快照，不得直接读写该字段。
	wsServerMu sync.RWMutex

	// wsClientMu 保护 Wsclient：dial 完成时经 SetReverseClients 整体替换（写侧加锁），
	// 遍历一律走 WsClientsSnapshot() 取快照，不得直接读写该字段。
	wsClientMu sync.RWMutex
}

// AddWsServerClient 注册正向 WS 客户端（写侧加锁）。
func (p *Processors) AddWsServerClient(client callapi.WebSocketServerClienter) {
	p.wsServerMu.Lock()
	p.WsServerClients = append(p.WsServerClients, client)
	p.wsServerMu.Unlock()
}

// RemoveWsServerClient 移除指定正向 WS 客户端；未找到时不做任何事。
func (p *Processors) RemoveWsServerClient(client callapi.WebSocketServerClienter) {
	p.wsServerMu.Lock()
	defer p.wsServerMu.Unlock()
	for i, wsClient := range p.WsServerClients {
		if wsClient == client {
			p.WsServerClients = append(p.WsServerClients[:i], p.WsServerClients[i+1:]...)
			return
		}
	}
}

// WsServerClientsSnapshot 返回正向 WS 客户端列表快照；遍历方迭代快照，
// 避免与连接增删的写侧产生读写竞争。
func (p *Processors) WsServerClientsSnapshot() []callapi.WebSocketServerClienter {
	p.wsServerMu.RLock()
	defer p.wsServerMu.RUnlock()
	snapshot := make([]callapi.WebSocketServerClienter, len(p.WsServerClients))
	copy(snapshot, p.WsServerClients)
	return snapshot
}

// SetReverseClients 整体替换反向 WS 客户端列表（写侧加锁）；main 在 dial 完成后更新单例 processor，不重建实例。
func (p *Processors) SetReverseClients(clients []*wsclient.WebSocketClient) {
	p.wsClientMu.Lock()
	p.Wsclient = clients
	p.wsClientMu.Unlock()
}

// WsClientsSnapshot 返回反向 WS 客户端列表快照；遍历方迭代快照，
// 避免与 SetReverseClients 的写侧产生读写竞争。
func (p *Processors) WsClientsSnapshot() []*wsclient.WebSocketClient {
	p.wsClientMu.RLock()
	defer p.wsClientMu.RUnlock()
	snapshot := make([]*wsclient.WebSocketClient, len(p.Wsclient))
	copy(snapshot, p.Wsclient)
	return snapshot
}

// cqAtCleanRe 清理正文中的 [CQ:at,qq=数字]（包级预编译，修 M7）
var cqAtCleanRe = regexp.MustCompile(`\[CQ:at,qq=\d+\]`)

// perfSelfAtRe 性能模式下剥离 @bot 的正则（包级预编译，修 M7）
var perfSelfAtRe = regexp.MustCompile(`<@!?([0-9A-Fa-f]+)>\s*`)

type Sender struct {
	Nickname string `json:"nickname"`
	TinyID   string `json:"tiny_id"`
	UserID   int64  `json:"user_id"`
	Role     string `json:"role,omitempty"`
	Card     string `json:"card,omitempty"`
	Sex      string `json:"sex,omitempty"`
	Age      int32  `json:"age,omitempty"`
	Area     string `json:"area,omitempty"`
	Level    string `json:"level,omitempty"`
	Title    string `json:"title,omitempty"`
}

// 群信息事件
type OnebotGroupMessage struct {
	RawMessage      string      `json:"raw_message"`
	MessageID       int         `json:"message_id"`
	MsgIdx          string      `json:"msg_idx,omitempty"`
	GroupID         int64       `json:"group_id"` // Can be either string or int depending on p.Settings.CompleteFields
	MessageType     string      `json:"message_type"`
	PostType        string      `json:"post_type"`
	SelfID          int64       `json:"self_id"` // Can be either string or int
	Sender          Sender      `json:"sender"`
	SubType         string      `json:"sub_type"`
	Time            int64       `json:"time"`
	Avatar          string      `json:"avatar,omitempty"`
	Echo            string      `json:"echo,omitempty"`
	Message         interface{} `json:"message"` // For array format
	MessageSeq      int         `json:"message_seq"`
	Font            int         `json:"font"`
	UserID          int64       `json:"user_id"`
		ToMe            bool        `json:"to_me,omitempty"`              //消息是否@了机器人
		RealMessageType string      `json:"real_message_type,omitempty"`  //当前信息的真实类型 group group_private guild guild_private
		RealUserID      string      `json:"real_user_id,omitempty"`       //当前真实uid
		RealGroupID     string      `json:"real_group_id,omitempty"`      //当前真实gid
		IsBindedGroupId bool        `json:"is_binded_group_id,omitempty"` //当前群号是否是binded后的
		   IsBindedUserId  bool        `json:"is_binded_user_id,omitempty"`  //当前用户号号是否是binded后的
		UnionGroupOpenID string     `json:"union_group_openid,omitempty"`  //跨应用群标识
		   IsFullGroupMessage bool    `json:"is_full_group_message,omitempty"` //消息是否来自全量（非@）群聊
		  }

		 type OnebotGroupMessageS struct {
		RawMessage      string      `json:"raw_message"`
		MessageID       string      `json:"message_id"`
		MsgIdx          string      `json:"msg_idx,omitempty"`
		GroupID         string      `json:"group_id"` // Can be either string or int depending on p.Settings.CompleteFields
		MessageType     string      `json:"message_type"`
		PostType        string      `json:"post_type"`
		SelfID          int64       `json:"self_id"` // Can be either string or int
		Sender          Sender      `json:"sender"`
		SubType         string      `json:"sub_type"`
		Time            int64       `json:"time"`
		Avatar          string      `json:"avatar,omitempty"`
		Echo            string      `json:"echo,omitempty"`
		Message         interface{} `json:"message"` // For array format
		MessageSeq      int         `json:"message_seq"`
		Font            int         `json:"font"`
		UserID          string      `json:"user_id"`
		ToMe            bool        `json:"to_me,omitempty"`              //消息是否@了机器人
		RealMessageType string      `json:"real_message_type,omitempty"`  //当前信息的真实类型 group group_private guild guild_private
		RealUserID      string      `json:"real_user_id,omitempty"`       //当前真实uid
		RealGroupID     string      `json:"real_group_id,omitempty"`      //当前真实gid
		IsBindedGroupId bool        `json:"is_binded_group_id,omitempty"` //当前群号是否是binded后的
		IsBindedUserId  bool        `json:"is_binded_user_id,omitempty"`  //当前用户号号是否是binded后的
		   Platform        string      `json:"platform"`                     //平台类型
		UnionGroupOpenID string     `json:"union_group_openid,omitempty"`  //跨应用群标识
		   IsFullGroupMessage bool    `json:"is_full_group_message,omitempty"` //消息是否来自全量（非@）群聊
		  }

// 私聊信息事件
type OnebotPrivateMessage struct {
		RawMessage      string        `json:"raw_message"`
		MessageID       int           `json:"message_id"` // Can be either string or int depending on logic
		MsgIdx          string      `json:"msg_idx,omitempty"`
		MessageType     string        `json:"message_type"`
	PostType        string        `json:"post_type"`
	SelfID          int64         `json:"self_id"` // Can be either string or int depending on logic
	Sender          PrivateSender `json:"sender"`
	SubType         string        `json:"sub_type"`
	Time            int64         `json:"time"`
	Avatar          string        `json:"avatar,omitempty"`
	Echo            string        `json:"echo,omitempty"`
	Message         interface{}   `json:"message"`                     // For array format
	MessageSeq      int           `json:"message_seq"`                 // Optional field
	Font            int           `json:"font"`                        // Optional field
	UserID          int64         `json:"user_id"`                     // Can be either string or int depending on logic
	RealMessageType string        `json:"real_message_type,omitempty"` //当前信息的真实类型 group group_private guild guild_private
	RealUserID      string        `json:"real_user_id,omitempty"`      //当前真实uid
	IsBindedUserId  bool          `json:"is_binded_user_id,omitempty"` //当前用户号号是否是binded后的
}

// 私聊信息事件（string_ob11 形态，修 H2：C2C 与群消息对齐真实 string ID 上报）
type OnebotPrivateMessageS struct {
	RawMessage      string         `json:"raw_message"`
	MessageID       string         `json:"message_id"` // 真实 string message_id
	MsgIdx          string      `json:"msg_idx,omitempty"`
	MessageType     string         `json:"message_type"`
	PostType        string         `json:"post_type"`
	SelfID          int64          `json:"self_id"`
	Sender          PrivateSenderS `json:"sender"`
	SubType         string         `json:"sub_type"`
	Time            int64          `json:"time"`
	Avatar          string         `json:"avatar,omitempty"`
	Echo            string         `json:"echo,omitempty"`
	Message         interface{}    `json:"message"`     // For array format
	MessageSeq      int            `json:"message_seq"` // Optional field
	Font            int            `json:"font"`        // Optional field
	UserID          string         `json:"user_id"`     // 真实 string user_id
	RealMessageType string         `json:"real_message_type,omitempty"`
	RealUserID      string         `json:"real_user_id,omitempty"`
	Platform        string         `json:"platform,omitempty"`
	IsBindedUserId  bool           `json:"is_binded_user_id,omitempty"`
}

// onebotv11标准扩展
type OnebotInteractionNotice struct {
	GroupID     int64                  `json:"group_id,omitempty"`
	NoticeType  string                 `json:"notice_type,omitempty"`
	PostType    string                 `json:"post_type,omitempty"`
	SelfID      int64                  `json:"self_id,omitempty"`
	SubType     string                 `json:"sub_type,omitempty"`
	Time        int64                  `json:"time,omitempty"`
	UserID      int64                  `json:"user_id,omitempty"`
	Data        *dto.WSInteractionData `json:"data,omitempty"`
	RealUserID  string                 `json:"real_user_id,omitempty"`  //当前真实uid
	RealGroupID string                 `json:"real_group_id,omitempty"` //当前真实gid
}

// onebotv11标准扩展
type OnebotGroupRejectNotice struct {
	GroupID    int64                    `json:"group_id,omitempty"`
	NoticeType string                   `json:"notice_type,omitempty"`
	PostType   string                   `json:"post_type,omitempty"`
	SelfID     int64                    `json:"self_id,omitempty"`
	SubType    string                   `json:"sub_type,omitempty"`
	Time       int64                    `json:"time,omitempty"`
	UserID     int64                    `json:"user_id,omitempty"`
	Data       *dto.GroupMsgRejectEvent `json:"data,omitempty"`
}

// onebotv11标准扩展
type OnebotGroupReceiveNotice struct {
	GroupID    int64                     `json:"group_id,omitempty"`
	NoticeType string                    `json:"notice_type,omitempty"`
	PostType   string                    `json:"post_type,omitempty"`
	SelfID     int64                     `json:"self_id,omitempty"`
	SubType    string                    `json:"sub_type,omitempty"`
	Time       int64                     `json:"time,omitempty"`
	UserID     int64                     `json:"user_id,omitempty"`
	Data       *dto.GroupMsgReceiveEvent `json:"data,omitempty"`
}

type PrivateSender struct {
	Nickname string `json:"nickname"`
	UserID   int64  `json:"user_id"` // Can be either string or int depending on logic
}

// PrivateSenderS 为 string_ob11 形态的私聊 sender（M1-B：sender.user_id 为真实 OpenID 字符串而非 0）
type PrivateSenderS struct {
	Nickname string `json:"nickname"`
	TinyID   string `json:"tiny_id"`
	UserID   string `json:"user_id"`
}

// 打印结构体的函数
func PrintStructWithFieldNames(v interface{}) {
	val := reflect.ValueOf(v)

	// 如果是指针，获取其指向的元素
	if val.Kind() == reflect.Ptr {
		val = val.Elem()
	}

	typ := val.Type()

	// 确保我们传入的是一个结构体
	if typ.Kind() != reflect.Struct {
		mylog.Println("Input is not a struct")
		return
	}

	// 迭代所有的字段并打印字段名和值
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		value := val.Field(i)
		mylog.Printf("%s: %v\n", field.Name, value.Interface())
	}
}

// 将结构体转换为 map[string]interface{}
func structToMap(obj interface{}) map[string]interface{} {
	out := make(map[string]interface{})
	j, _ := json.Marshal(obj)
	json.Unmarshal(j, &out)
	return out
}

func applyOpUserIDType(message map[string]interface{}) {
	mode := config.GetOpUserIDType()
	if mode == "vuin" {
		return
	}

	replace := func(field, realField string) {
		raw, ok := message[realField].(string)
		if !ok || raw == "" {
			return
		}
		if mode == "ruin" && !strings.HasPrefix(strings.ToLower(raw), "ruin-") {
			return
		}
		message[field] = raw
	}

	replace("user_id", "real_user_id")
	replace("group_id", "real_group_id")

	if sender, ok := message["sender"].(map[string]interface{}); ok {
		if userID, exists := message["user_id"]; exists {
			sender["user_id"] = userID
		}
	}
}

// 修改函数的返回类型为 *Processor
func NewProcessor(api openapi.OpenAPI, apiv2 openapi.OpenAPI, settings *structs.Settings, wsclient []*wsclient.WebSocketClient) *Processors {
	return &Processors{
		Api:      api,
		Apiv2:    apiv2,
		Settings: settings,
		Wsclient: wsclient,
	}
}

// 修改函数的返回类型为 *Processor
func NewProcessorV2(api openapi.OpenAPI, apiv2 openapi.OpenAPI, settings *structs.Settings) *Processors {
	return &Processors{
		Api:      api,
		Apiv2:    apiv2,
		Settings: settings,
	}
}

// 执行 bind 操作的逻辑
func performBindOperation(cleanedMessage string, data interface{}, Type string, p openapi.OpenAPI, p2 openapi.OpenAPI) error {
	// 分割指令以获取参数
	parts := strings.Fields(cleanedMessage)
	if len(parts) != 3 {
		mylog.Printf("bind指令参数错误\n正确的格式%s 当前虚拟值 新虚拟值", config.GetBindPrefix())
		return nil
	}

	// 将字符串转换为 int64
	oldRowValue, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return err
	}

	newRowValue, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return err
	}

	// 调用 UpdateVirtualValue
	err = idmap.UpdateVirtualValuev2(oldRowValue, newRowValue)
	if err != nil {
		SendMessage(err.Error(), data, Type, p, p2)
		return err
	}
	now, new, err := idmap.RetrieveRealValuev2(newRowValue)
	if err != nil {
		SendMessage(err.Error(), data, Type, p, p2)
	} else {
		SendMessage("绑定成功,目前状态:\n当前真实值 "+new+"\n当前虚拟值 "+now, data, Type, p, p2)
	}

	return nil
}

func performBindOperationV2(cleanedMessage string, data interface{}, Type string, p openapi.OpenAPI, p2 openapi.OpenAPI, GroupVir string) error {
	// 分割指令以获取参数
	parts := strings.Fields(cleanedMessage)

	// 检查参数数量
	if len(parts) < 3 || len(parts) > 5 {
		mylog.Printf("bind指令参数错误\n正确的格式: %s 当前虚拟值(用户) 新虚拟值(用户) [当前虚拟值(群) 新虚拟值(群)]", config.GetBindPrefix())
		return nil
	}

	// 当前虚拟值 用户
	oldVirtualValue1, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return err
	}
	//新的虚拟值 用户
	newVirtualValue1, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return err
	}

	// 设置默认值
	var oldRowValue, newRowValue int64

	// 如果提供了第3个和第4个参数，则解析它们
	if len(parts) > 3 {
		oldRowValue, err = parseOrDefault(parts[3], GroupVir)
		if err != nil {
			return err
		}

		newRowValue, err = parseOrDefault(parts[4], GroupVir)
		if err != nil {
			return err
		}
	} else {
		// 如果没有提供这些参数，则直接使用 GroupVir
		oldRowValue, err = strconv.ParseInt(GroupVir, 10, 64)
		if err != nil {
			return err
		}
		newRowValue = oldRowValue // 使用相同的值
	}
	// 调用 UpdateVirtualValue(兼顾老转换)
	err = idmap.UpdateVirtualValuev2(oldVirtualValue1, newVirtualValue1)
	if err != nil {
		SendMessage(err.Error(), data, Type, p, p2)
		return err
	}
	// 调用 UpdateVirtualValuev2Pro
	err = idmap.UpdateVirtualValuev2Pro(oldRowValue, newRowValue, oldVirtualValue1, newVirtualValue1)
	if err != nil {
		SendMessage(err.Error(), data, Type, p, p2)
		return err
	}

	now, new, err := idmap.RetrieveRealValuesv2Pro(newRowValue, newVirtualValue1)
	if err != nil {
		SendMessage(err.Error(), data, Type, p, p2)
	} else {
		newVirtualValue1Str := strconv.FormatInt(newRowValue, 10)
		newVirtualValue2Str := strconv.FormatInt(newVirtualValue1, 10)
		SendMessage("绑定成功,目前状态:\n当前真实值(群)"+now+"\n当前真实值(用户)"+new+"\n当前虚拟值(群)"+newVirtualValue1Str+"当前虚拟值(用户)"+newVirtualValue2Str, data, Type, p, p2)
	}

	return nil
}

// parseOrDefault 将字符串转换为int64，如果无法转换或为0，则使用默认值
func parseOrDefault(s string, defaultValue string) (int64, error) {
	value, err := strconv.ParseInt(s, 10, 64)
	if err == nil && value != 0 {
		return value, nil
	}

	return strconv.ParseInt(defaultValue, 10, 64)
}

// contains 检查数组中是否包含指定的字符串
func contains(slice []string, item string) bool {
	for _, a := range slice {
		if a == item {
			return true
		}
	}
	return false
}

// autobind 函数接受 interface{} 类型的数据
// commit by 紫夜 2023-11-19
func (p *Processors) Autobind(data interface{}) error {
	var realID string
	var groupID string
	var attachmentURL string

	// 群at
	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		realID = v.Author.ID
		groupID = v.GroupID
		attachmentURL = v.Attachments[0].URL
	case *dto.WSGroupMessageData:
		realID = v.Author.ID
		groupID = v.GroupID
		attachmentURL = v.Attachments[0].URL
		//群私聊
	case *dto.WSC2CMessageData:
		realID = v.Author.ID
		groupID = v.GroupID
		attachmentURL = v.Attachments[0].URL
	default:
		return fmt.Errorf("未知的数据类型")
	}

	// 从 URL 中提取 newRowValue (vuin)
	vuinRegex := regexp.MustCompile(`vuin=(\d+)`)
	vuinMatches := vuinRegex.FindStringSubmatch(attachmentURL)
	if len(vuinMatches) < 2 {
		mylog.Errorf("无法从 URL 中提取 vuin")
		return nil
	}
	vuinstr := vuinMatches[1]
	vuinValue, err := strconv.ParseInt(vuinMatches[1], 10, 64)
	if err != nil {
		return err
	}
	// 从 URL 中提取第二个 newRowValue (群号)
	idRegex := regexp.MustCompile(`gchatpic_new/(\d+)/`)
	idMatches := idRegex.FindStringSubmatch(attachmentURL)
	if len(idMatches) < 2 {
		mylog.Errorf("无法从 URL 中提取 ID")
		return nil
	}
	idValuestr := idMatches[1]
	idValue, err := strconv.ParseInt(idMatches[1], 10, 64)
	if err != nil {
		return err
	}
	var GroupID64, userid64 int64
	//获取虚拟值
	// 映射str的GroupID到int
	GroupID64, err = idmap.StoreIDv2(groupID)
	if err != nil {
		mylog.Errorf("failed to convert ChannelID to int: %v", err)
		return nil
	}
	// 映射str的userid到int
	userid64, err = idmap.StoreIDv2(realID)
	if err != nil {
		mylog.Printf("Error storing ID: %v", err)
		return nil
	}
	//覆盖赋值
	if config.GetIdmapPro() {
		//转换idmap-pro 虚拟值
		//将真实id转为int userid64
		GroupID64, userid64, err = idmap.StoreIDv2Pro(groupID, realID)
		if err != nil {
			mylog.Errorf("Error storing ID689: %v", err)
		}
	}
	// 单独检查vuin和gid的绑定状态
	vuinBound := strconv.FormatInt(userid64, 10) == vuinstr
	gidBound := strconv.FormatInt(GroupID64, 10) == idValuestr
	// 根据不同情况进行处理
	if !vuinBound && !gidBound {
		// 两者都未绑定，更新两个映射
		if err := updateMappings(userid64, vuinValue, GroupID64, idValue); err != nil {
			mylog.Printf("Error updateMappings for both: %v", err)
			//return err
		}
		// idmaps pro也更新
		err = idmap.UpdateVirtualValuev2Pro(GroupID64, idValue, userid64, vuinValue)
		if err != nil {
			mylog.Errorf("Error storing ID703: %v", err)
		}
	} else if !vuinBound {
		// 只有vuin未绑定，更新vuin映射
		if err := idmap.UpdateVirtualValuev2(userid64, vuinValue); err != nil {
			mylog.Printf("Error UpdateVirtualValuev2 for vuin: %v", err)
			//return err
		}
		// idmaps pro也更新,但只更新vuin
		idmap.UpdateVirtualValuev2Pro(GroupID64, idValue, userid64, vuinValue)
	} else if !gidBound {
		// 只有gid未绑定，更新gid映射
		if err := idmap.UpdateVirtualValuev2(GroupID64, idValue); err != nil {
			mylog.Printf("Error UpdateVirtualValuev2 for gid: %v", err)
			//return err
		}
		// idmaps pro也更新,但只更新gid
		idmap.UpdateVirtualValuev2Pro(GroupID64, idValue, userid64, vuinValue)
	} else {
		// 两者都已绑定，不执行任何操作
		mylog.Errorf("Both vuin and gid are already binded")
	}

	return nil
}

// 更新映射的辅助函数
func updateMappings(userid64, vuinValue, GroupID64, idValue int64) error {
	if err := idmap.UpdateVirtualValuev2(userid64, vuinValue); err != nil {
		mylog.Printf("Error UpdateVirtualValuev2 for vuin: %v", err)
		return err
	}
	if err := idmap.UpdateVirtualValuev2(GroupID64, idValue); err != nil {
		mylog.Printf("Error UpdateVirtualValuev2 for gid: %v", err)
		return err
	}
	return nil
}

// GenerateAvatarURL 生成根据给定 userID 和随机 q 值组合的 QQ 头像 URL
func GenerateAvatarURL(userID int64) (string, error) {
	// 使用 crypto/rand 生成更安全的随机数
	n, err := rand.Int(rand.Reader, big.NewInt(5))
	if err != nil {
		return "", err
	}
	qNumber := n.Int64() + 1 // 产生 1 到 5 的随机数

	// 构建并返回 URL
	return fmt.Sprintf("http://q%d.qlogo.cn/g?b=qq&nk=%d&s=640", qNumber, userID), nil
}

// GenerateAvatarURLV2 生成根据32位ID 和 Appid 组合的 新QQ 头像 URL
func GenerateAvatarURLV2(openid string) (string, error) {

	appidstr := config.GetAppIDStr()
	// 构建并返回 URL
	return fmt.Sprintf("https://q.qlogo.cn/qqapp/%s/%s/640", appidstr, openid), nil
}

// 生成link卡片
func generateMdByConfig() (md *dto.Markdown, kb *keyboard.MessageKeyboard) {
	//相关配置获取
	mdtext := config.GetLinkText()
	mdtext = "\r" + mdtext
	CustomTemplateID := config.GetCustomTemplateID()
	linkBots := config.GetLinkBots()
	imgURL := config.GetLinkPic()

	linknum := config.GetLinkNum()

	//超过n个时候随机显示
	if len(linkBots) > linknum {
		linkBots = getRandomSelection(linkBots, linknum)
	}

	var mdParams []*dto.MarkdownParams
	if !config.GetNativeMD() {
		//组合 mdParams
		if imgURL != "" {
			height, width, err := images.GetImageDimensions(imgURL)
			if err != nil {
				mylog.Printf("获取图片宽高出错")
			}
			imgDesc := fmt.Sprintf("图片 #%dpx #%dpx", width, height)
			// 创建 MarkdownParams 的实例
			mdParams = []*dto.MarkdownParams{
				{Key: "img_dec", Values: []string{imgDesc}},
				{Key: "img_url", Values: []string{imgURL}},
				{Key: "text_end", Values: []string{mdtext}},
			}
		} else {
			mdParams = []*dto.MarkdownParams{
				{Key: "text_end", Values: []string{mdtext}},
			}
		}

		// 组合模板 Markdown
		md = &dto.Markdown{
			CustomTemplateID: CustomTemplateID,
			Params:           mdParams,
		}
	} else {
		// 使用原生Markdown格式
		var content string
		if imgURL != "" {
			height, width, err := images.GetImageDimensions(imgURL)
			if err != nil {
				mylog.Printf("获取图片宽高出错")
			}
			imgDesc := fmt.Sprintf("图片 #%dpx #%dpx", width, height)
			content = fmt.Sprintf("![%s](%s)\n%s", imgDesc, imgURL, mdtext)
		} else {
			content = mdtext
		}

		// 原生 Markdown
		md = &dto.Markdown{
			Content: content,
		}
	}

	// 创建自定义键盘
	customKeyboard := &keyboard.CustomKeyboard{}
	var currentRow *keyboard.Row
	var buttonCount int

	for _, bot := range linkBots {
		parts := strings.SplitN(bot, "-", 3)
		if len(parts) != 3 && len(parts) != 2 {
			continue // 跳过无效的格式
		}
		var button *keyboard.Button
		if len(parts) == 3 {
			name := parts[2]
			botuin := parts[1]
			botappid := parts[0]
			boturl := handlers.BuildQQBotShareLink(botuin, botappid)

			button = &keyboard.Button{
				RenderData: &keyboard.RenderData{
					Label:        name,
					VisitedLabel: name,
					Style:        1, // 蓝色边缘
				},
				Action: &keyboard.Action{
					Type:          0,                             // 链接类型
					Permission:    &keyboard.Permission{Type: 2}, // 所有人可操作
					Data:          boturl,
					UnsupportTips: "请升级新版手机QQ",
				},
			}
		} else if len(parts) == 2 {
			boturl := parts[0]
			name := parts[1]

			button = &keyboard.Button{
				RenderData: &keyboard.RenderData{
					Label:        name,
					VisitedLabel: name,
					Style:        1, // 蓝色边缘
				},
				Action: &keyboard.Action{
					Type:          0,                             // 链接类型
					Permission:    &keyboard.Permission{Type: 2}, // 所有人可操作
					Data:          boturl,
					UnsupportTips: "请升级新版手机QQ",
				},
			}
		}

		lines := config.GetLinkLines()

		// 如果当前行为空或已满（lines个按钮），则创建一个新行
		if currentRow == nil || buttonCount == lines {
			currentRow = &keyboard.Row{}
			customKeyboard.Rows = append(customKeyboard.Rows, currentRow)
			buttonCount = 0
		}

		// 将按钮添加到当前行
		currentRow.Buttons = append(currentRow.Buttons, button)
		buttonCount++
	}

	// 创建 MessageKeyboard 并设置其 Content
	kb = &keyboard.MessageKeyboard{
		Content: customKeyboard,
	}

	return md, kb
}

// getRandomSelection 处理bots数组，分类选择随机bots
func getRandomSelection(bots []string, max int) []string {
	threePartBots := []string{}
	twoPartBots := []string{}

	// 分类
	for _, bot := range bots {
		parts := strings.SplitN(bot, "-", 3)
		if len(parts) == 3 {
			threePartBots = append(threePartBots, bot)
		} else if len(parts) == 2 {
			twoPartBots = append(twoPartBots, bot)
		}
	}

	// 对每个分类应用随机选择
	selectedThreePartBots := selectRandomItems(threePartBots, max)
	selectedTwoPartBots := selectRandomItems(twoPartBots, max)

	// 合并结果
	return append(selectedThreePartBots, selectedTwoPartBots...)
}

// selectRandomItems 从给定slice中随机选择最多max个元素
func selectRandomItems(slice []string, max int) []string {
	if len(slice) <= max {
		return slice
	}

	selected := make(map[int]bool)
	var result []string
	for len(result) < max {
		index, _ := rand.Int(rand.Reader, big.NewInt(int64(len(slice))))
		idx := int(index.Int64())
		if !selected[idx] {
			selected[idx] = true
			result = append(result, slice[idx])
		}
	}
	return result
}
