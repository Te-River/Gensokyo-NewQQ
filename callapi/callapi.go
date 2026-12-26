package callapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/internal/application/action"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/openapi"
)

// onebot发来的action调用信息
type ActionMessage struct {
	Action      string        `json:"action"`
	Params      ParamsContent `json:"params"`
	Echo        interface{}   `json:"echo,omitempty"`
	PostType    string        `json:"post_type,omitempty"`
	MessageType string        `json:"message_type,omitempty"`
	// ShadowDryRun 标记本次调用处于 shadow 的 new 对比执行（per-request，经 ctx 透传）：
	// 出站桥据此只 diff、不产生发送副作用，避免 legacy + new 双发。
	// json:"-" 保证 OneBot 线格式逐字节不变。
	ShadowDryRun bool `json:"-"`
}

func (a *ActionMessage) UnmarshalJSON(data []byte) error {
	type Alias ActionMessage

	var rawEcho json.RawMessage
	// post_type 在 Alias 中是 string，但客户端（含 NoneBot 生态）对 put_interaction 常传数字。
	// 先按 raw 取出、再决定是否放宽：只放宽 put_interaction，其它 action 仍按 string 严格解析，
	// 因此无需改动 Alias 的字段类型，其它路径的语义不受影响。
	var rawPostType json.RawMessage
	temp := &struct {
		*Alias
		Echo     *json.RawMessage `json:"echo,omitempty"`
		PostType *json.RawMessage `json:"post_type,omitempty"`
	}{
		Alias:    (*Alias)(a),
		Echo:     &rawEcho,
		PostType: &rawPostType,
	}

	if err := json.Unmarshal(data, &temp); err != nil {
		return err
	}

	if rawPostType != nil {
		var strValue string
		err := json.Unmarshal(rawPostType, &strValue)
		if err == nil {
			a.PostType = strValue
		} else if a.Action == "put_interaction" {
			// 数字与字符串等价：0 与 "0" 都统一转成 "0"，沿用 handler 的 case "0" 分支；
			// 其它类型（对象/布尔…）仍按解析失败返回，由收包层回 1400。
			var numValue json.Number
			if numErr := json.Unmarshal(rawPostType, &numValue); numErr != nil {
				return err
			}
			a.PostType = numValue.String()
		} else {
			return err
		}
	}

	if rawEcho != nil {
		var lastErr error

		var intValue int
		if lastErr = json.Unmarshal(rawEcho, &intValue); lastErr == nil {
			a.Echo = intValue
			return nil
		}

		var strValue string
		if lastErr = json.Unmarshal(rawEcho, &strValue); lastErr == nil {
			a.Echo = strValue
			return nil
		}

		var arrValue []interface{}
		if lastErr = json.Unmarshal(rawEcho, &arrValue); lastErr == nil {
			a.Echo = arrValue
			return nil
		}

		var objValue map[string]interface{}
		if lastErr = json.Unmarshal(rawEcho, &objValue); lastErr == nil {
			a.Echo = objValue
			return nil
		}

		return fmt.Errorf("unable to unmarshal echo: %v", lastErr)
	}

	return nil
}

// params类型
type ParamsContent struct {
	BotQQ     string      `json:"botqq,omitempty"`
	ChannelID interface{} `json:"channel_id,omitempty"`
	GuildID   interface{} `json:"guild_id,omitempty"`
	GroupID   interface{} `json:"group_id,omitempty"`   // 每一种onebotv11实现的字段类型都可能不同
	MessageID interface{} `json:"message_id,omitempty"` // 用于撤回信息
	Message   interface{} `json:"message,omitempty"`    // 这里使用interface{}因为它可能是多种类型
	Messages  interface{} `json:"messages,omitempty"`   // 坑爹转发信息
	UserID    interface{} `json:"user_id,omitempty"`    // 这里使用interface{}因为它可能是多种类型
	Duration  int         `json:"duration,omitempty"`   // 可选的整数
	Enable    bool        `json:"enable,omitempty"`     // 可选的布尔值
	// set_group_add_request 入群申请审批
	Approve              bool   `json:"approve,omitempty"`                 // 是否同意入群申请
	Flag                 string `json:"flag,omitempty"`                    // 申请标识(join_request_id)
	Reason               string `json:"reason,omitempty"`                  // 拒绝理由(扩展参数)
	AddToMemberBlacklist bool   `json:"add_to_member_blacklist,omitempty"` // 是否同时拉黑(扩展参数)
	// 群聊管理扩展 action 参数
	NextIndex      int      `json:"next_index,omitempty"`      // 入群申请列表分页游标(旧字段, 官方已改 cursor)
	Cursor         string   `json:"cursor,omitempty"`          // 分页游标(策略列表/入群申请列表)
	Limit          int      `json:"limit,omitempty"`           // 单页数量(策略列表/入群申请列表)
	StrategyID     string   `json:"strategy_id,omitempty"`     // 策略 ID
	GroupOpenIDs   StringList `json:"group_openids,omitempty"`   // 关联群 openid 列表
	GroupIDs       []uint64 `json:"group_ids,omitempty"`       // 关联 QQ 群号列表
	IsEnable       string   `json:"is_enable,omitempty"`       // 策略启用状态 on/off
	ExpireAt       string   `json:"expire_at,omitempty"`       // 策略过期时间(RFC3339)
	Remark         string   `json:"remark,omitempty"`          // 策略备注
	Op             string   `json:"op,omitempty"`              // 白名单/关联群操作 add/del
	WhitelistUsers []string `json:"whitelist_users,omitempty"` // 白名单 QQ 号码列表
	// C2C 发送扩展参数
	SuggestPrompts StringList `json:"suggest_prompt,omitempty"` // 自动建议(文本/Markdown/流式;≤3条,每条≤20字)
	// 菜单/面板与成员管理扩展 action 参数
	Scope       string      `json:"scope,omitempty"`        // 面板 scope (c2c/group/channel/dm)
	TargetType  string      `json:"target_type,omitempty"`  // 面板对象范围 all|specific(仅 c2c/group 支持 specific)
	PanelID     string      `json:"panel_id,omitempty"`     // 面板 ID
	UserIDs     StringList  `json:"user_ids,omitempty"`     // 批量踢人/拉黑成员列表(虚拟 ID 数组,≤20)
	UserOpenIDs StringList  `json:"user_openids,omitempty"` // 面板创建/关联对象列表(虚拟 ID 数组)
	Menu        interface{} `json:"menu,omitempty"`         // 菜单原始对象(handler 内 Marshal→Unmarshal 成 dto.Menu)
	Panel       interface{} `json:"panel,omitempty"`        // 面板原始对象(同上,透传官方校验)
	// handle quick operation
	Context      Context   `json:"context,omitempty"`       // context 字段
	Operation    Operation `json:"operation,omitempty"`     // operation 字段
	CallbackData string    `json:"callback_data,omitempty"` // 新增: 用于接收 GenerateURLLink 的参数
}

// StringList 柔性字符串数组:OneBot 客户端对 user_id 类字段习惯发数字数组(JSON 数值),
// 固定 []string 会在整请求 Unmarshal 阶段报错、消息被 wsclient 静默丢弃(客户端收不到任何回执)。
// 元素级统一转换:字符串直通、数字转十进制字符串、其他类型跳过。
type StringList []string

// UnmarshalJSON 兼容 ["123"] / [123] / 混合 / null 四种输入
func (s *StringList) UnmarshalJSON(b []byte) error {
	var raw []interface{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for _, v := range raw {
		switch x := v.(type) {
		case string:
			*s = append(*s, x)
		case float64:
			*s = append(*s, strconv.FormatFloat(x, 'f', -1, 64))
		}
	}
	return nil
}

// Context 结构体用于存储 context 字段相关信息
type Context struct {
	Avatar      string `json:"avatar,omitempty"`       // 用户头像链接
	Font        int    `json:"font,omitempty"`         // 字体（假设是整数类型）
	MessageID   int    `json:"message_id,omitempty"`   // 消息 ID
	MessageSeq  int    `json:"message_seq,omitempty"`  // 消息序列号
	MessageType string `json:"message_type,omitempty"` // 消息类型
	PostType    string `json:"post_type,omitempty"`    // 帖子类型
	SubType     string `json:"sub_type,omitempty"`     // 子类型
	Time        int64  `json:"time,omitempty"`         // 时间戳
	UserID      int    `json:"user_id,omitempty"`      // 用户 ID
	GroupID     int    `json:"group_id,omitempty"`     // 群号
}

// Operation 结构体用于存储 operation 字段相关信息
type Operation struct {
	Reply    string `json:"reply,omitempty"`     // 回复内容
	AtSender bool   `json:"at_sender,omitempty"` // 是否 @ 发送者
}

// 自定义一个ParamsContent的UnmarshalJSON 让GroupID同时兼容str和int
func (p *ParamsContent) UnmarshalJSON(data []byte) error {
	type Alias ParamsContent
	aux := &struct {
		GroupID   interface{} `json:"group_id"`
		UserID    interface{} `json:"user_id"`
		MessageID interface{} `json:"message_id"`
		ChannelID interface{} `json:"channel_id"`
		GuildID   interface{} `json:"guild_id"`
		*Alias
	}{
		Alias: (*Alias)(p),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	switch v := aux.GroupID.(type) {
	case nil: // 当GroupID不存在时
		p.GroupID = ""
	case float64: // JSON的数字默认被解码为float64
		p.GroupID = fmt.Sprintf("%.0f", v) // 将其转换为字符串，忽略小数点后的部分
	case string:
		p.GroupID = v
	default:
		return fmt.Errorf("GroupID has unsupported type")
	}

	switch v := aux.UserID.(type) {
	case nil: // 当UserID不存在时
		p.UserID = ""
	case float64: // JSON的数字默认被解码为float64
		p.UserID = fmt.Sprintf("%.0f", v) // 将其转换为字符串，忽略小数点后的部分
	case string:
		p.UserID = v
	default:
		return fmt.Errorf("UserID has unsupported type")
	}

	switch v := aux.MessageID.(type) {
	case nil: // 当UserID不存在时
		p.MessageID = ""
	case float64: // JSON的数字默认被解码为float64
		p.MessageID = fmt.Sprintf("%.0f", v) // 将其转换为字符串，忽略小数点后的部分
	case string:
		p.MessageID = v
	default:
		return fmt.Errorf("MessageID has unsupported type")
	}

	switch v := aux.ChannelID.(type) {
	case nil: // 当ChannelID不存在时
		p.ChannelID = ""
	case float64: // JSON的数字默认被解码为float64
		p.ChannelID = fmt.Sprintf("%.0f", v) // 将其转换为字符串，忽略小数点后的部分
	case string:
		p.ChannelID = v
	default:
		return fmt.Errorf("MessageID has unsupported type")
	}

	switch v := aux.GuildID.(type) {
	case nil: // 当GuildID不存在时
		p.GuildID = ""
	case float64: // JSON的数字默认被解码为float64
		p.GuildID = fmt.Sprintf("%.0f", v) // 将其转换为字符串，忽略小数点后的部分
	case string:
		p.GuildID = v
	default:
		return fmt.Errorf("MessageID has unsupported type")
	}

	return nil
}

// Message represents a standardized structure for the incoming messages.
type Message struct {
	Action string                 `json:"action"`
	Params map[string]interface{} `json:"params"`
	Echo   interface{}            `json:"echo,omitempty"`
}

// 这是一个接口,在wsclient传入client但不需要引用wsclient包,避免循环引用,复用wsserver和client逻辑
type Client interface {
	SendMessage(message map[string]interface{}) error
}

// 为了解决processor和server循环依赖设计的接口
type WebSocketServerClienter interface {
	SendMessage(message map[string]interface{}) error
	Close() error
}

// 根据action订阅handler处理api
type HandlerFunc func(client Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI, messgae ActionMessage) (string, error)

var handlers = make(map[string]HandlerFunc)

// RegisterHandler registers a new handler for a specific action.
func RegisterHandler(action string, handler HandlerFunc) {
	handlers[action] = handler
}

// CallAPIFromDict 处理信息 by calling the 对应的 handler.
// 按 config.GetArchMode() 切换：new 走 action.Dispatcher；shadow 以 legacy 产物为准并 diff；
// legacy（及默认）走原逻辑。OneBot 响应逐字节兼容。
func CallAPIFromDict(client Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI, message ActionMessage) (result string) {
	// 所有传输（反向ws/正向ws/http）的 action 都在此汇聚：panic 既不能杀进程，也不能让客户端空等到超时。
	// panic 在内层 legacy/new 已被各自接住，此处只兜分发层自身的 panic，因此不会与内层回执双发。
	defer func() {
		if r := recover(); r != nil {
			result = panicFailureReceipt(client, message, false, r)
		}
	}()

	switch config.GetArchMode() {
	case "new":
		return callAPIFromDictNew(client, api, apiv2, message, false)
	case "shadow":
		legacy := callAPIFromDictLegacy(client, api, apiv2, message)
		// new 对比执行：dry-run 经 ctx 透传（per-request），出站桥只 diff、不发送，避免与 legacy 双发。
		newResult := callAPIFromDictNew(client, api, apiv2, message, true)
		if newResult != legacy {
			mylog.Printf("arch shadow action=%s legacy=%q new=%q", message.Action, legacy, newResult)
		}
		return legacy
	default:
		return callAPIFromDictLegacy(client, api, apiv2, message)
	}
}

// callAPIFromDictLegacy 原逻辑：全局 handlers map 直调。
func callAPIFromDictLegacy(client Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI, message ActionMessage) (result string) {
	// handler panic 在此接住并回执：panic 不外泄，外层兜底不会被触发，回执只发一份。
	defer func() {
		if r := recover(); r != nil {
			result = panicFailureReceipt(client, message, false, r)
		}
	}()

	handler, ok := handlers[message.Action]
	if !ok {
		mylog.Println("Unsupported action:", message.Action)
		return actionFailureReceipt(client, message, 1404, "未知 action: "+message.Action, false)
	}

	jsonString, err := handler(client, api, apiv2, message)
	if err != nil {
		// 处理错误
		mylog.Println("Error handling action:", message.Action, "Error:", err)
		return actionFailureReceipt(client, message, 1500, err.Error(), false)
	}

	return jsonString
}

// callAPIFromDictNew 新路径：经 action.Dispatcher 分发（Registry 按 client 缓存）。
// Echo/PostType/MessageType 经 ctx 透传给桥接 handler，保证响应逐字节兼容；
// dryRun（shadow 的 new 对比执行）同样经 ctx 透传，避免进程级标志被并发请求串读。
func callAPIFromDictNew(client Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI, message ActionMessage, dryRun bool) (result string) {
	// handler panic 在此接住并回执（dryRun 时只构造不下发，与 1500 分支同一规则）。
	defer func() {
		if r := recover(); r != nil {
			result = panicFailureReceipt(client, message, dryRun, r)
		}
	}()

	raw, err := json.Marshal(message)
	if err != nil {
		mylog.Println("Error marshalling action:", message.Action, "Error:", err)
		return ""
	}

	ctx := context.Background()
	if message.Echo != nil {
		ctx = context.WithValue(ctx, ctxKeyEcho, message.Echo)
	}
	if message.PostType != "" {
		ctx = context.WithValue(ctx, ctxKeyPostType, message.PostType)
	}
	if message.MessageType != "" {
		ctx = context.WithValue(ctx, ctxKeyMessageType, message.MessageType)
	}
	if dryRun {
		ctx = context.WithValue(ctx, ctxKeyShadowDryRun, true)
	}

	res, err := action.NewDispatcher(registryFor(client, api, apiv2)).Dispatch(ctx, raw)
	if err != nil {
		if errors.Is(err, action.ErrUnknownAction) {
			mylog.Println("Unsupported action:", message.Action)
			return actionFailureReceipt(client, message, 1404, "未知 action: "+message.Action, dryRun)
		}
		mylog.Println("Error handling action:", message.Action, "Error:", err)
		return actionFailureReceipt(client, message, 1500, err.Error(), dryRun)
	}
	if s, ok := res.(string); ok {
		return s
	}
	return ""
}

// panicFailureReceipt 是 defer 中的 panic 兜底：先按原 mylog.RecoverPanic 的同一路径记录
// panic 值与完整堆栈（日志保留现场），再把一份失败回执发给客户端——否则 panic 后客户端只能等超时。
// message 只带 panic 值与 action 名，堆栈仅入日志、不回给客户端。
func panicFailureReceipt(client Client, message ActionMessage, dryRun bool, r interface{}) string {
	mylog.RecordPanic("callapi."+message.Action, r)
	return actionFailureReceipt(client, message, 1500,
		fmt.Sprintf("handler panic: %v (action: %s)", r, message.Action), dryRun)
}

// actionFailureReceipt 构造失败回执并（非 dryRun 时）经 client 下发，返回该 JSON 字符串：
// 未知 action → 1404，handler 异常 → 1500。字段与 handlers 的 sendActionResult 一致
// （data 恒为 null、echo 原样），WS 与 HTTP 两种传输的回执形状因此相同。
// dryRun 为 shadow 的 new 对比执行：只构造不发送，避免与 legacy 双发。
func actionFailureReceipt(client Client, message ActionMessage, retCode int, errMsg string, dryRun bool) string {
	response := struct {
		Data    interface{} `json:"data"`
		Message string      `json:"message"`
		RetCode int         `json:"retcode"`
		Status  string      `json:"status"`
		Echo    interface{} `json:"echo"`
	}{
		Message: errMsg,
		RetCode: retCode,
		Status:  "failed",
		Echo:    message.Echo,
	}
	if !dryRun && client != nil {
		if err := client.SendMessage(map[string]interface{}{
			"data":    nil,
			"message": errMsg,
			"retcode": retCode,
			"status":  "failed",
			"echo":    message.Echo,
		}); err != nil {
			mylog.Printf("actionFailureReceipt: 发送响应失败: %v", err)
		}
	}
	result, err := MarshalNoEscape(response)
	if err != nil {
		mylog.Printf("actionFailureReceipt: 序列化响应失败: %v", err)
		return ""
	}
	return string(result)
}

// ReplyUnparseableMessage 在整包反序列化失败时补一份失败回执（1400 / failed / data:null），
// 否则客户端只能等到超时。此时拿不到完整的 ActionMessage，echo 从原始报文里二次提取：
// 反序列化失败多半只是字段类型不符、JSON 语法本身合法，按 RawMessage 取回可原样回显
// （数字不会被 float64 改写）；取不到则 echo 为 null，回执照发。
// 回执构造复用 actionFailureReceipt，与 handlers 的 sendActionResult 同形状。
func ReplyUnparseableMessage(client Client, raw []byte, err error) string {
	var echo interface{}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		if e, ok := fields["echo"]; ok {
			echo = e
		}
	}
	return actionFailureReceipt(client, ActionMessage{Echo: echo}, 1400, "参数解析失败: "+err.Error(), false)
}
