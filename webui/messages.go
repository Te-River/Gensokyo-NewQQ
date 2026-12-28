package webui

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/openapi"
)

// messages.go — WebUI 发送消息端点（架构契约 §4.6）：纯文本主动发送，复用出站衔接层的 SendFoundItems*。
// 仅纯文本：markdown 不解析、不支持回复/媒体/卡片；[CQ:at,...] 做最小转义，避免出站链渲染为 @ 提及。
// 按 IP 令牌桶限流（每分钟 20 条、突发 5）并写审计（目标脱敏，不记正文）；
// 发送成功/失败各记一行操作日志。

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
		if isBodyTooLarge(err) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return
		}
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

	ip := c.ClientIP()
	auditTarget := body.TargetType + ":" + maskAuditTarget(target)
	if retryAfter, allowed := webuiMessageLimiter.Allow(ip); !allowed {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		Audit(ip, "message_rate_limited", auditTarget, "rate limited")
		mylog.Printf("webui: message rate limited ip=%s target_type=%s", ip, body.TargetType)
		writeJSONError(c, http.StatusTooManyRequests, "too many messages, retry later")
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

	ctx := context.Background()
	plainText := escapeCQAtForPlainText(body.Content)
	var msgID string
	var err error
	switch body.TargetType {
	case "c2c":
		msgID, err = handlers.SendFoundItemsPrivate(ctx, openid, plainText, nil, false, apiV2, nil)
	case "group":
		msgID, err = handlers.SendFoundItemsGroup(ctx, openid, plainText, nil, apiV2)
	}
	if err != nil {
		Audit(ip, "message_send", auditTarget, "error")
		mylog.Printf("webui: %s send failed target=%s: %v", body.TargetType, maskAuditTarget(openid), err)
		writeJSONError(c, http.StatusBadGateway, handlers.FormatQQError(err))
		return
	}
	mylog.Printf("webui: %s send ok target=%s msg_id=%s", body.TargetType, maskAuditTarget(openid), msgID)

	// 发送成功记入会话历史（out）；历史库写入失败不影响发送结果
	if err := RecordOutboundMessage(body.TargetType, openid, body.Content); err != nil {
		mylog.Printf("webui: record outbound history failed target=%s: %v", maskAuditTarget(openid), err)
	}
	Audit(ip, "message_send", auditTarget, "ok")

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

// cqAtTokenRe 匹配出站链（SendFoundItems* 的 resolvePlainTextAtMentions）会渲染为 @ 的 CQ 码。
var cqAtTokenRe = regexp.MustCompile(`\[CQ:at,qq=[^\]]*\]`)

// escapeCQAtForPlainText 对纯文本中的 [CQ:at,...] 做最小 CQ 转义，保持「CQ 码不解析」语义：
// 否则出站链会把 [CQ:at,qq=all] 渲染成 @全体、把 [CQ:at,qq=数字] 渲染成 @提及或直接删除。
func escapeCQAtForPlainText(s string) string {
	return cqAtTokenRe.ReplaceAllStringFunc(s, func(m string) string {
		return "&#91;" + m[1:len(m)-1] + "&#93;"
	})
}
