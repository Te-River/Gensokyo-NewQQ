package webui

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/buildinfo"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// sessions.go — WebUI 设备/会话视图聚合。
//
// 数据全部钉在真实后端状态上：devices 来自 config 访问器 + buildinfo，sessions 来自
// main 注入的 provider（反向 WS = wsclient.WebSocketClient，正向 WS = Processor.WsServerClients）。
// 新端点错误体统一 {"code","message"}；既有端点错误体保持 {"error":...} 不动。

// SessionView 是 provider 返回的单条会话只读快照。
// ID 由数据源自行计算（反向 sha256(urlStr)、正向 sha256(remoteAddr)，各取前 16 hex）。
type SessionView struct {
	ID           string
	Kind         string // reverse_ws / forward_ws
	Endpoint     string // 反向：脱敏后的端点
	RemoteAddr   string // 正向：对端地址
	BotID        uint64
	Connected    bool
	Reconnecting bool
}

// SessionProvider 聚合反向/正向 WS 会话状态，由 main 经 SetSessionProvider 注入。
type SessionProvider interface {
	Sessions() []SessionView
	// Kill 断开指定 ID 的会话，未知 ID 返回 false。
	// 反向 WS 断开后不会自动重连（closed 守卫），需重启进程恢复。
	Kill(id string) bool
}

var sessionProvider SessionProvider

// SetSessionProvider 注入会话 provider，启动时在服务可用前调用一次。
func SetSessionProvider(p SessionProvider) { sessionProvider = p }

// writeJSONError 是新端点的统一错误体。
func writeJSONError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"code": status, "message": message})
}

// recoverJSON500 是新端点的 500 兜底：panic 一律转 {"code":500,...}。
func recoverJSON500(c *gin.Context) {
	if r := recover(); r != nil {
		mylog.Printf("webui: handler panic: %v", r)
		writeJSONError(c, http.StatusInternalServerError, "internal server error")
	}
}

// HandleDevicesRequest GET /webui/api/{uin}/devices — 设备连接矩阵，全部字段来自真实配置与 buildinfo。
func HandleDevicesRequest(c *gin.Context) {
	defer recoverJSON500(c)

	botID := config.GetAppID()
	if config.GetUseUin() {
		botID = uint64(config.GetUinint64())
	}
	wsAddrs := config.GetWsAddress()

	c.JSON(http.StatusOK, gin.H{
		"devices": []gin.H{
			{
				"uin":      config.GetUinint64(),
				"appid":    config.GetAppIDStr(),
				"bot_id":   botID,
				"use_uin":  config.GetUseUin(),
				"platform": "qq-official-bot",
				"version":  buildinfo.Version(),
				"connections": gin.H{
					"reverse_ws": gin.H{"enabled": len(wsAddrs) > 0, "count": len(wsAddrs)},
					"forward_ws": gin.H{"enabled": config.GetEnableWsServer()},
					"http_api":   gin.H{"enabled": config.GetHttpAddress() != ""},
					"webui":      gin.H{"enabled": !config.GetDisableWebui() && config.GetFrpPort() == "0"},
				},
			},
		},
	})
}

// HandleSessionsRequest GET /webui/api/{uin}/sessions — 反向/正向 WS 会话列表，空列表返回 []。
// 正向 HTTP API 为无状态请求/响应、无会话实体，不枚举。
func HandleSessionsRequest(c *gin.Context) {
	defer recoverJSON500(c)

	if sessionProvider == nil {
		writeJSONError(c, http.StatusInternalServerError, "session provider not available")
		return
	}

	views := sessionProvider.Sessions()
	sessions := make([]gin.H, 0, len(views))
	for _, v := range views {
		if v.Kind == "forward_ws" {
			// 正向 WS 在列表即 connected（断开时自动移除），无重连概念
			sessions = append(sessions, gin.H{
				"id":          v.ID,
				"kind":        v.Kind,
				"remote_addr": v.RemoteAddr,
				"connected":   v.Connected,
			})
			continue
		}
		sessions = append(sessions, gin.H{
			"id":           v.ID,
			"kind":         v.Kind,
			"endpoint":     v.Endpoint,
			"bot_id":       v.BotID,
			"connected":    v.Connected,
			"reconnecting": v.Reconnecting,
		})
	}
	c.JSON(http.StatusOK, gin.H{"sessions": sessions})
}

// HandleSessionDelete DELETE /webui/api/{uin}/sessions/{id} — 断开会话。
// 反向 WS 断开后不会自动重连，需重启进程恢复；未知 ID 回 404。
func HandleSessionDelete(c *gin.Context, id string) {
	defer recoverJSON500(c)

	if sessionProvider == nil {
		writeJSONError(c, http.StatusInternalServerError, "session provider not available")
		return
	}
	if !sessionProvider.Kill(id) {
		writeJSONError(c, http.StatusNotFound, "session not found")
		return
	}
	c.Status(http.StatusNoContent)
}