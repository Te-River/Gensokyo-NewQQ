package webui

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// messages.go — WebUI 发送消息端点（架构契约 §4.6）：纯文本主动发送，复用既有 apiV2。
// 仅纯文本：CQ 码/markdown 不解析、原文直发；不支持回复/媒体/卡片。
// 无限速/无审计（cookie 鉴权管理操作、单实例）；发送成功/失败各记一行操作日志。

// maxWebuiMessageRunes 是内容长度保守上限：QQ 官方文本上限未精确公开（契约 §9 [M]）。
const maxWebuiMessageRunes = 2000

// HandleMessagesRequest POST /webui/api/{uin}/messages。
// apiV2 由 CombinedMiddleware 闭包既有形参传入（契约 §4.6 D3a），零新增注入 API。
func HandleMessagesRequest(c *gin.Context, apiV2 openapi.OpenAPI) {
	defer recoverJSON500(c)

	if apiV2 == nil {
		writeJSONError(c, http.StatusServiceUnavailable, "api not available")
		return
	}

	var body struct {
		TargetType string `json:"target_type"`
		Target     string `json:"target"`
		Content    string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeJSONError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	switch body.TargetType {
	case "c2c", "group":
	default:
		writeJSONError(c, http.StatusBadRequest, "target_type must be c2c or group")
		return
	}
	target := strings.TrimSpace(body.Target)
	if target == "" {
		writeJSONError(c, http.StatusBadRequest, "target is required")
		return
	}
	if body.Content == "" {
		writeJSONError(c, http.StatusBadRequest, "content is required")
		return
	}
	if utf8.RuneCountInString(body.Content) > maxWebuiMessageRunes {
		writeJSONError(c, http.StatusBadRequest, "content exceeds 2000 characters")
		return
	}

	// 目标解析：target 全为数字且反查成功 → 用返回 OpenID；否则直通当 OpenID
	//（虚拟 ID 与原始 OpenID 双兼容，无需前端区分）
	openid := target
	if isAllDigits(target) {
		if resolved, err := idmap.RetrieveRowByIDv2(target); err == nil && resolved != "" {
			openid = resolved
		}
	}

	msg := &dto.MessageToCreate{
		Content:   body.Content,
		MsgType:   0,
		Timestamp: time.Now().Unix(),
	}

	ctx := context.Background()
	var msgID string
	switch body.TargetType {
	case "c2c":
		resp, err := apiV2.PostC2CMessage(ctx, openid, msg)
		if err != nil {
			mylog.Printf("webui: c2c send failed target=%s: %v", openid, err)
			writeJSONError(c, http.StatusBadGateway, handlers.FormatQQError(err))
			return
		}
		if resp != nil && resp.Message != nil {
			msgID = resp.Message.ID
		}
		mylog.Printf("webui: c2c send ok target=%s msg_id=%s", openid, msgID)
	case "group":
		resp, err := apiV2.PostGroupMessage(ctx, openid, msg)
		if err != nil {
			mylog.Printf("webui: group send failed target=%s: %v", openid, err)
			writeJSONError(c, http.StatusBadGateway, handlers.FormatQQError(err))
			return
		}
		if resp != nil && resp.Message != nil {
			msgID = resp.Message.ID
		}
		mylog.Printf("webui: group send ok target=%s msg_id=%s", openid, msgID)
	}

	// 发送成功记入会话历史（out）；历史库写入失败不影响发送结果
	if err := RecordOutboundMessage(body.TargetType, openid, body.Content); err != nil {
		mylog.Printf("webui: record outbound history failed target=%s: %v", openid, err)
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    0,
		"message": "ok",
		"data":    gin.H{"msg_id": msgID},
	})
}

// isAllDigits 报告 s 是否全由数字字符组成（非空）。
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) == -1
}
