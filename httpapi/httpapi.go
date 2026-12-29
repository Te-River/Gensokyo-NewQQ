package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/structs"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/openapi"
)

// CombinedMiddleware 创建并返回带有依赖的中间件闭包；api/apiV2 经 getter 按请求读快照——
// 引擎注册先于 apiv1/apiv2 创建（首屏 GUI 保障），未就绪时为 nil（与既有未配置语义一致）。
func CombinedMiddleware(apiFn, apiV2Fn func() openapi.OpenAPI) gin.HandlerFunc {
	return func(c *gin.Context) {
		api, apiV2 := apiFn(), apiV2Fn() // 按请求读 runtimeState 快照
		accessToken := config.GetHTTPAccessToken()
		if accessToken != "" {
			tokenHeader := strings.Replace(c.GetHeader("Authorization"), "Bearer ", "", 1)
			tokenQuery, _ := c.GetQuery("access_token")
			if (tokenHeader == "" || tokenHeader != accessToken) && (tokenQuery == "" || tokenQuery != accessToken) {
				c.JSON(http.StatusForbidden, gin.H{"error": "鉴权失败"})
				return
			}
		}

		// 检查路径和处理对应的请求
		if c.Request.URL.Path == "/send_group_msg" {
			if config.GetStringOb11() {
				handleSendGroupMessageSP(c, api, apiV2)
			} else {
				handleSendGroupMessage(c, api, apiV2)
			}
			return
		}
		if c.Request.URL.Path == "/send_group_msg_raw" {
			handleSendGroupMessageRaw(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/send_private_msg" {
			if config.GetStringOb11() {
				handleSendPrivateMessageSP(c, api, apiV2)
			} else {
				handleSendPrivateMessage(c, api, apiV2)
			}
			return
		}
		if c.Request.URL.Path == "/send_private_msg_sse" {
			if config.GetStringOb11() {
				handleSendPrivateMessageSSESP(c, api, apiV2)
			} else {
				handleSendPrivateMessageSSE(c, api, apiV2)
			}
			return
		}
		if c.Request.URL.Path == "/get_group_list" {
			handleGetGroupList(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/get_friend_list" {
			handleGetFriendList(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/put_interaction" {
			handlePutInteraction(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/delete_msg" {
			handleDeleteMsg(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/delete_group_msg" {
			handleDeleteGroupMsg(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/get_avatar" {
			handleGetAvatar(c, api, apiV2)
			return
		}
		if c.Request.URL.Path == "/get_login_info" {
			handleGetLoginInfo(c, api, apiV2)
			return
		}

		// 通用分发：其余已注册 action 按路径名（/action）统一进 callapi 分发（与 WS 同一 Registry/回执形状）。
		// 修复此前仅上面 11 个硬编码 action 可用、其余（get_group_info / get_status / get_panel_list …）全 404 的缺口。
		actionName := strings.TrimPrefix(c.Request.URL.Path, "/")
		if actionName != "" && !strings.Contains(actionName, "/") && callapi.HasHandler(actionName) {
			handleGenericAction(c, api, apiV2, actionName)
			return
		}

		// 调用c.Next()以继续处理请求链
		c.Next()
	}
}

// httpAPIClient 通用分发的共享 Client（callapi.registryFor 按 Client 指针缓存 Registry，避免每请求重建）。
var httpAPIClient = &HttpAPIClient{}

// handleGenericAction 把 HTTP API 请求交给 callapi 统一分发（新链 action.Dispatcher），
// 返回 handler 产出的 OneBot 风格 JSON 回执；请求体解析失败回 400。
func handleGenericAction(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI, actionName string) {
	message, err := genericActionMessage(c, actionName)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	result := callapi.CallAPIFromDict(httpAPIClient, api, apiV2, message)
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, result)
}

// genericActionMessage 构造 HTTP API 通用分发的 ActionMessage：
//   - 信封形态 {"params":{...},"echo":...,"post_type":...} → 整包按 ActionMessage 解析（action 以路径为准）
//   - 平铺形态 {...params...,"echo":...} → 其余字段作为 params；echo/post_type 取顶层
//   - GET → query 参数作为 params（access_token 除外）
func genericActionMessage(c *gin.Context, actionName string) (callapi.ActionMessage, error) {
	msg := callapi.ActionMessage{Action: actionName}
	if c.Request.Method == http.MethodGet {
		flat := make(map[string]interface{})
		for k, vs := range c.Request.URL.Query() {
			if k == "access_token" || len(vs) == 0 {
				continue
			}
			flat[k] = vs[0]
		}
		raw, err := json.Marshal(flat)
		if err != nil {
			return msg, err
		}
		if err := json.Unmarshal(raw, &msg.Params); err != nil {
			return msg, err
		}
		if echo, ok := flat["echo"]; ok {
			msg.Echo = echo
		}
		return msg, nil
	}

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return msg, err
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return msg, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return msg, err
	}
	if _, ok := fields["params"]; ok {
		if err := json.Unmarshal(body, &msg); err != nil {
			return msg, err
		}
		msg.Action = actionName
		return msg, nil
	}
	if err := json.Unmarshal(body, &msg.Params); err != nil {
		return msg, err
	}
	if rawEcho, ok := fields["echo"]; ok {
		_ = json.Unmarshal(rawEcho, &msg.Echo)
	}
	if rawPostType, ok := fields["post_type"]; ok {
		var s string
		if json.Unmarshal(rawPostType, &s) == nil {
			msg.PostType = s
		} else {
			var n json.Number
			if json.Unmarshal(rawPostType, &n) == nil {
				msg.PostType = n.String()
			}
		}
	}
	return msg, nil
}

// handleSendGroupMessage 处理发送群聊消息的请求
func handleSendGroupMessage(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string
	var req struct {
		GroupID    int64  `json:"group_id" form:"group_id"`
		UserID     *int64 `json:"user_id,omitempty" form:"user_id"`
		Message    string `json:"message" form:"message"`
		AutoEscape bool   `json:"auto_escape" form:"auto_escape"`
	}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 使用解析后的参数处理请求
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "send_group_msg",
		Params: callapi.ParamsContent{
			GroupID: strconv.FormatInt(req.GroupID, 10), // 注意这里需要转换类型，因为 GroupID 是 int64
			Message: req.Message,
		},
	}
	// 如果 UserID 存在，则加入到参数中
	if req.UserID != nil {
		message.Params.UserID = strconv.FormatInt(*req.UserID, 10)
	}
	// 调用处理函数
	retmsg, err := handlers.HandleSendGroupMsg(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handleSendGroupMessage 处理发送群聊消息的请求
func handleSendGroupMessageSP(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string
	var req struct {
		GroupID    string  `json:"group_id" form:"group_id"`
		UserID     *string `json:"user_id,omitempty" form:"user_id"`
		Message    string  `json:"message" form:"message"`
		AutoEscape bool    `json:"auto_escape" form:"auto_escape"`
	}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 使用解析后的参数处理请求
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "send_group_msg",
		Params: callapi.ParamsContent{
			GroupID: req.GroupID, // 注意这里需要转换类型，因为 GroupID 是 int64
			Message: req.Message,
		},
	}
	// 如果 UserID 存在，则加入到参数中
	if req.UserID != nil {
		message.Params.UserID = *req.UserID
	}
	// 调用处理函数
	retmsg, err := handlers.HandleSendGroupMsg(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handleSendGroupMessageRaw 处理发送群聊消息的请求
func handleSendGroupMessageRaw(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string
	var req struct {
		GroupID    int64  `json:"group_id" form:"group_id"`
		MessageID  string `json:"message_id" form:"message_id"`
		UserID     *int64 `json:"user_id,omitempty" form:"user_id"`
		Message    string `json:"message" form:"message"`
		AutoEscape bool   `json:"auto_escape" form:"auto_escape"`
	}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 使用解析后的参数处理请求
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "send_group_msg_raw",
		Params: callapi.ParamsContent{
			GroupID:   strconv.FormatInt(req.GroupID, 10), // 注意这里需要转换类型，因为 GroupID 是 int64
			MessageID: req.MessageID,
			Message:   req.Message,
		},
	}
	// 如果 UserID 存在，则加入到参数中
	if req.UserID != nil {
		message.Params.UserID = strconv.FormatInt(*req.UserID, 10)
	}
	// 调用处理函数
	retmsg, err := handlers.HandleSendGroupMsgRaw(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handleSendPrivateMessage 处理发送私聊消息的请求
func handleSendPrivateMessage(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string
	var req struct {
		GroupID    int64  `json:"group_id" form:"group_id"`
		UserID     int64  `json:"user_id" form:"user_id"`
		Message    string `json:"message" form:"message"`
		AutoEscape bool   `json:"auto_escape" form:"auto_escape"`
	}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 使用解析后的参数处理请求
	// TODO: 添加请求处理逻辑
	// 例如：api.SendGroupMessage(req.GroupID, req.Message, req.AutoEscape)
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			GroupID: strconv.FormatInt(req.GroupID, 10), // 注意这里需要转换类型，因为 GroupID 是 int64
			UserID:  strconv.FormatInt(req.UserID, 10),
			Message: req.Message,
		},
	}
	// 调用处理函数
	retmsg, err := handlers.HandleSendPrivateMsg(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handleSendPrivateMessage 处理发送私聊消息的请求
func handleSendPrivateMessageSP(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string
	var req struct {
		GroupID    string `json:"group_id" form:"group_id"`
		UserID     string `json:"user_id" form:"user_id"`
		Message    string `json:"message" form:"message"`
		AutoEscape bool   `json:"auto_escape" form:"auto_escape"`
	}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 使用解析后的参数处理请求
	// TODO: 添加请求处理逻辑
	// 例如：api.SendGroupMessage(req.GroupID, req.Message, req.AutoEscape)
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{
			GroupID: req.GroupID,
			UserID:  req.UserID,
			Message: req.Message,
		},
	}
	// 调用处理函数
	retmsg, err := handlers.HandleSendPrivateMsg(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handleSendPrivateMessageSSE 处理发送私聊SSE消息的请求
func handleSendPrivateMessageSSESP(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		var req struct {
			GroupID    string `json:"group_id" form:"group_id"`
			UserID     string `json:"user_id" form:"user_id"`
			Message    string `json:"message" form:"message"`
			AutoEscape bool   `json:"auto_escape" form:"auto_escape"`
		}
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		var InterfaceBody structs.InterfaceBody
		if err := json.Unmarshal([]byte(req.Message), &InterfaceBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid message format"})
			return
		}

		client := &HttpAPIClient{}
		// 创建 ActionMessage 实例
		message := callapi.ActionMessage{
			Action: "send_private_msg_sse",
			Params: callapi.ParamsContent{
				GroupID: req.GroupID, // 注意这里需要转换类型，因为 GroupID 是 int64
				UserID:  req.UserID,
				Message: InterfaceBody,
			},
		}
		// 调用处理函数
		retmsg, err := handlers.HandleSendPrivateMsgSSE(client, api, apiV2, message)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// 返回处理结果
		c.Header("Content-Type", "application/json")
		c.String(http.StatusOK, retmsg)
	} else {
		var req struct {
			GroupID    string      `json:"group_id" form:"group_id"`
			UserID     string      `json:"user_id" form:"user_id"`
			Message    interface{} `json:"message" form:"message"`
			AutoEscape bool        `json:"auto_escape" form:"auto_escape"`
		}
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		client := &HttpAPIClient{}
		// 创建 ActionMessage 实例
		message := callapi.ActionMessage{
			Action: "send_private_msg_sse",
			Params: callapi.ParamsContent{
				GroupID: req.GroupID, // 注意这里需要转换类型，因为 GroupID 是 int64
				UserID:  req.UserID,
				Message: req.Message,
			},
		}
		// 调用处理函数
		retmsg, err := handlers.HandleSendPrivateMsgSSE(client, api, apiV2, message)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// 返回处理结果
		c.Header("Content-Type", "application/json")
		c.String(http.StatusOK, retmsg)
	}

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

// handleSendPrivateMessageSSE 处理发送私聊SSE消息的请求
func handleSendPrivateMessageSSE(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		var req struct {
			GroupID    int64  `json:"group_id" form:"group_id"`
			UserID     int64  `json:"user_id" form:"user_id"`
			Message    string `json:"message" form:"message"`
			AutoEscape bool   `json:"auto_escape" form:"auto_escape"`
		}
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		var InterfaceBody structs.InterfaceBody
		if err := json.Unmarshal([]byte(req.Message), &InterfaceBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid message format"})
			return
		}

		client := &HttpAPIClient{}
		// 创建 ActionMessage 实例
		message := callapi.ActionMessage{
			Action: "send_private_msg_sse",
			Params: callapi.ParamsContent{
				GroupID: strconv.FormatInt(req.GroupID, 10), // 注意这里需要转换类型，因为 GroupID 是 int64
				UserID:  strconv.FormatInt(req.UserID, 10),
				Message: InterfaceBody,
			},
		}
		// 调用处理函数
		retmsg, err := handlers.HandleSendPrivateMsgSSE(client, api, apiV2, message)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// 返回处理结果
		c.Header("Content-Type", "application/json")
		c.String(http.StatusOK, retmsg)
	} else {
		var req struct {
			GroupID    int64       `json:"group_id" form:"group_id"`
			UserID     int64       `json:"user_id" form:"user_id"`
			Message    interface{} `json:"message" form:"message"`
			AutoEscape bool        `json:"auto_escape" form:"auto_escape"`
		}
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		client := &HttpAPIClient{}
		// 创建 ActionMessage 实例
		message := callapi.ActionMessage{
			Action: "send_private_msg_sse",
			Params: callapi.ParamsContent{
				GroupID: strconv.FormatInt(req.GroupID, 10), // 注意这里需要转换类型，因为 GroupID 是 int64
				UserID:  strconv.FormatInt(req.UserID, 10),
				Message: req.Message,
			},
		}
		// 调用处理函数
		retmsg, err := handlers.HandleSendPrivateMsgSSE(client, api, apiV2, message)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// 返回处理结果
		c.Header("Content-Type", "application/json")
		c.String(http.StatusOK, retmsg)
	}

}

// handleGetGroupList 处理获取群列表
func handleGetGroupList(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string

	// 使用解析后的参数处理请求
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "get_group_list",
	}

	// 调用处理函数
	retmsg, err := handlers.GetGroupList(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handleGetFriendList 处理获取好友列表
func handleGetFriendList(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var retmsg string

	// 使用解析后的参数处理请求
	client := &HttpAPIClient{}
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "get_friend_list",
	}

	// 调用处理函数
	retmsg, err := handlers.HandleGetFriendList(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// handlePutInteraction 处理put_interaction的请求
func handlePutInteraction(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var req struct {
		Echo     string `json:"echo" form:"echo"`           // Echo值用于标识interaction
		PostType string `json:"post_type" form:"post_type"` // PostType用于设置code参数
	}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action:   "put_interaction",
		Echo:     req.Echo,
		PostType: req.PostType,
	}

	// 调用处理函数
	client := &HttpAPIClient{} // 假设HttpAPIClient实现了callapi.Client接口
	retmsg, err := handlers.HandlePutInteraction(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

// 类型转换函数，将interface{}转换为string
func convertToString(value interface{}) string {
	switch v := value.(type) {
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return v
	default:
		fmt.Println("Unexpected type:", reflect.TypeOf(value))
		return ""
	}
}

func handleDeleteMsg(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	// 根据请求方法解析参数 GET
	if c.Request.Method == http.MethodGet {
		var req struct {
			UserID    string `json:"user_id,omitempty" form:"user_id"`
			GroupID   string `json:"group_id,omitempty" form:"group_id"`
			ChannelID string `json:"channel_id,omitempty" form:"channel_id"`
			GuildID   string `json:"guild_id,omitempty" form:"guild_id"`
			MessageID string `json:"message_id" form:"message_id"`
		}
		// 从URL查询参数解析
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// 构造参数内容，只包括实际有值的字段
		params := callapi.ParamsContent{}

		if req.UserID != "" {
			params.UserID = req.UserID
		}
		if req.GroupID != "" {
			params.GroupID = req.GroupID
		}
		if req.ChannelID != "" {
			params.ChannelID = req.ChannelID
		}
		if req.GuildID != "" {
			params.GuildID = req.GuildID
		}
		if req.MessageID != "" {
			params.MessageID = req.MessageID
		}

		// 创建 ActionMessage 实例
		message := callapi.ActionMessage{
			Action: "delete_msg",
			Params: params,
		}

		// 调用处理函数，假设 handlers.DeleteMsg 已经实现并且适合处理消息删除的操作
		client := &HttpAPIClient{}
		retmsg, err := handlers.DeleteMsg(client, api, apiV2, message)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// 返回处理结果
		c.JSON(http.StatusOK, gin.H{"message": retmsg})
	} else {
		// 根据请求方法解析参数 POST
		// 使用interface{}以适应不同类型的输入，接受动态参数类型
		var req struct {
			UserID    interface{} `json:"user_id,omitempty" form:"user_id"`
			GroupID   interface{} `json:"group_id,omitempty" form:"group_id"`
			ChannelID interface{} `json:"channel_id,omitempty" form:"channel_id"`
			GuildID   interface{} `json:"guild_id,omitempty" form:"guild_id"`
			MessageID interface{} `json:"message_id" form:"message_id"`
		}
		// 从JSON或表单数据解析
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// 构造参数内容，只包括实际有值的字段
		params := callapi.ParamsContent{}

		if req.UserID != nil {
			params.UserID = convertToString(req.UserID)
		}
		if req.GroupID != nil {
			params.GroupID = convertToString(req.GroupID)
		}
		if req.ChannelID != nil {
			params.ChannelID = convertToString(req.ChannelID)
		}
		if req.GuildID != nil {
			params.GuildID = convertToString(req.GuildID)
		}
		if req.MessageID != nil {
			params.MessageID = convertToString(req.MessageID)
		}

		// 创建 ActionMessage 实例
		message := callapi.ActionMessage{
			Action: "delete_msg",
			Params: params,
		}

		// 调用处理函数，假设 handlers.DeleteMsg 已经实现并且适合处理消息删除的操作
		client := &HttpAPIClient{}
		retmsg, err := handlers.DeleteMsg(client, api, apiV2, message)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// 返回处理结果
		c.JSON(http.StatusOK, gin.H{"message": retmsg})
	}

}

func handleDeleteGroupMsg(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	var params callapi.ParamsContent
	var echoValue interface{}

	if c.Request.Method == http.MethodGet {
		var req struct {
			GroupID   string `json:"group_id" form:"group_id"`
			UserID    string `json:"user_id,omitempty" form:"user_id"`
			MessageID string `json:"message_id,omitempty" form:"message_id"`
			Echo      string `json:"echo,omitempty" form:"echo"`
		}
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		params.GroupID = req.GroupID
		params.UserID = req.UserID
		params.MessageID = req.MessageID
		echoValue = req.Echo
	} else {
		var req struct {
			GroupID   interface{} `json:"group_id" form:"group_id"`
			UserID    interface{} `json:"user_id,omitempty" form:"user_id"`
			MessageID interface{} `json:"message_id,omitempty" form:"message_id"`
			Echo      interface{} `json:"echo,omitempty" form:"echo"`
		}
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if req.GroupID != nil {
			params.GroupID = convertToString(req.GroupID)
		}
		if req.UserID != nil {
			params.UserID = convertToString(req.UserID)
		}
		if req.MessageID != nil {
			params.MessageID = convertToString(req.MessageID)
		}
		echoValue = req.Echo
	}

	message := callapi.ActionMessage{
		Action: "delete_group_msg",
		Params: params,
		Echo:   echoValue,
	}
	client := &HttpAPIClient{}
	result, err := handlers.DeleteGroupMsg(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(result))
}

// handleGetAvatar 处理get_avatar的请求
func handleGetAvatar(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	message := callapi.ActionMessage{Action: "get_avatar"}

	// 根据请求方法解析参数
	if c.Request.Method == http.MethodGet {
		// 从URL查询参数解析
		var req struct {
			Echo    string `json:"echo" form:"echo"`
			GroupID string `json:"group_id" form:"group_id"`
			UserID  string `json:"user_id" form:"user_id"`
		}
		if err := c.ShouldBindQuery(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		message.Echo = req.Echo
		message.Params.GroupID = req.GroupID
		message.Params.UserID = req.UserID
	} else {
		// 从JSON或表单数据解析（user_id/group_id 兼容数字与字符串；原 int64 绑定会拒收字符串 id 回 400）
		var req struct {
			Echo    interface{} `json:"echo" form:"echo"`
			GroupID interface{} `json:"group_id" form:"group_id"`
			UserID  interface{} `json:"user_id" form:"user_id"`
		}
		if err := c.ShouldBind(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		message.Echo = req.Echo
		if req.GroupID != nil {
			message.Params.GroupID = convertToString(req.GroupID)
		}
		if req.UserID != nil {
			message.Params.UserID = convertToString(req.UserID)
		}
	}

	// 调用处理函数
	client := &HttpAPIClient{} // 假设HttpAPIClient实现了callapi.Client接口
	retmsg, err := handlers.GetAvatar(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}

func handleGetLoginInfo(c *gin.Context, api openapi.OpenAPI, apiV2 openapi.OpenAPI) {
	// 创建 ActionMessage 实例
	message := callapi.ActionMessage{
		Action: "get_login_info",
	}

	// 调用处理函数
	client := &HttpAPIClient{} // 假设HttpAPIClient实现了callapi.Client接口
	retmsg, err := handlers.GetLoginInfo(client, api, apiV2, message)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 返回处理结果
	c.Header("Content-Type", "application/json")
	c.String(http.StatusOK, retmsg)
}
