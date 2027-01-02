package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/hoshinonyaruko/gensokyo/Processor"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
	"github.com/tencent-connect/botgo/openapi"
)

const (
	forwardWSWriteTimeout = 10 * time.Second
	forwardWSReadTimeout  = 60 * time.Second
	forwardWSPingInterval = 30 * time.Second
)

// errForwardWSClosed 表示正向 WS 客户端已关闭，写请求不会再有消费者
var errForwardWSClosed = errors.New("forward websocket client closed")

type WebSocketServerClient struct {
	Conn  *websocket.Conn
	API   openapi.OpenAPI
	APIv2 openapi.OpenAPI
	mu    sync.Mutex // 短锁：保护状态/统计/关闭标志（不用于阻塞写）
	// writeMu 串行化写帧（gorilla/websocket 只允许单写者）；Close 不等待它，
	// 直接关闭 Conn 打断最长 10s 的阻塞写，避免卡死客户端拖住关闭流程
	writeMu   sync.Mutex
	id        string
	botID     uint64
	state     wsclient.State
	stats     wsclient.Stats
	closed    bool
	closeOnce sync.Once
}

var upgrader = websocket.Upgrader{
	CheckOrigin: checkWSOrigin,
}

// checkWSOrigin 校验 Origin：空 Origin 放行（非浏览器客户端）；有 Origin 时
// 必须与请求 Host 同源，或 host 与配置 server_dir 的 host 精确相等。
func checkWSOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // 无 Origin 头时放行（兼容非浏览器客户端）
	}
	originURL, err := url.Parse(origin)
	if err == nil && originURL.Host != "" {
		// 同源：与请求 Host 精确相等
		if strings.EqualFold(originURL.Host, r.Host) {
			return true
		}
		// 配置的 server_dir：只比较 Hostname，不做前缀/包含匹配
		if dirHost := serverDirHostname(config.GetServer_dir()); dirHost != "" && strings.EqualFold(originURL.Hostname(), dirHost) {
			return true
		}
		// 本机回环反代改写 Host（Nginx 默认 proxy_set_header Host $proxy_host）时，
		// 接受 X-Forwarded-Host（第一个值）做精确同源比较；非回环来源不信任该头。
		remHost, _, splitErr := net.SplitHostPort(r.RemoteAddr)
		if splitErr != nil {
			remHost = r.RemoteAddr
		}
		if ip := net.ParseIP(strings.TrimSpace(remHost)); ip != nil && ip.IsLoopback() {
			if xf := strings.TrimSpace(strings.SplitN(r.Header.Get("X-Forwarded-Host"), ",", 2)[0]); xf != "" && strings.EqualFold(originURL.Host, xf) {
				return true
			}
		}
	}
	mylog.Printf("WebSocket Origin 校验失败: %s", origin)
	return false
}

// serverDirHostname 从 server_dir 提取 host（兼容纯域名、host:port、带 scheme 的 URL）
func serverDirHostname(serverDir string) string {
	serverDir = strings.TrimSpace(serverDir)
	if serverDir == "" {
		return ""
	}
	candidate := serverDir
	if !strings.Contains(candidate, "://") {
		candidate = "//" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// 确保WebSocketServerClient实现了interfaces.WebSocketServerClienter与会话管理接口
var _ callapi.WebSocketServerClienter = &WebSocketServerClient{}
var _ wsclient.ManagedSession = &WebSocketServerClient{}

// 使用闭包结构 因为gin需要c *gin.Context固定签名
func WsHandlerWithDependencies(api openapi.OpenAPI, apiV2 openapi.OpenAPI, p *Processor.Processors) gin.HandlerFunc {
	return func(c *gin.Context) {
		wsHandler(api, apiV2, p, c)
	}
}

// 处理正向ws客户端的连接
func wsHandler(api openapi.OpenAPI, apiV2 openapi.OpenAPI, p *Processor.Processors, c *gin.Context) {
	// 连接生命周期兜底：读循环里的 panic 不能杀进程，也不能只留在 stderr
	defer mylog.RecoverPanic("server.wsHandler")
	// 先从请求头中尝试获取token
	tokenFromHeader := c.Request.Header.Get("Authorization")
	token := ""
	if tokenFromHeader != "" {
		if strings.HasPrefix(tokenFromHeader, "Token ") {
			// 从 "Token " 后面提取真正的token值
			token = strings.TrimPrefix(tokenFromHeader, "Token ")
		} else if strings.HasPrefix(tokenFromHeader, "Bearer ") {
			// 从 "Bearer " 后面提取真正的token值
			token = strings.TrimPrefix(tokenFromHeader, "Bearer ")
		} else {
			// 直接使用token值
			token = tokenFromHeader
		}
	} else {
		// 如果请求头中没有token，则从URL参数中获取
		token = c.Query("access_token")
	}

	// 获取配置中的有效 token
	validToken := config.GetWsServerToken()

	// 如果配置的 token 不为空，但提供的 token 为空或不匹配
	if validToken != "" && (token == "" || token != validToken) {
		if token == "" {
			mylog.Printf("Connection failed due to missing token.")
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Missing token"})
		} else {
			mylog.Printf("Connection failed due to incorrect token. Provided token: %s", redactToken(token))
			c.JSON(http.StatusForbidden, gin.H{"error": "Incorrect token"})
		}
		return
	}

	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		mylog.Printf("Failed to set websocket upgrade: %+v", err)
		return
	}

	var botID uint64
	if config.GetUseUin() {
		botID = uint64(config.GetUinint64())
	} else {
		botID = config.GetAppID()
	}

	// 创建WebSocketServerClient实例
	client := newWebSocketServerClient(conn, api, apiV2, botID)
	mylog.Printf("WebSocket client connected. IP: %s", c.ClientIP())

	// 将此客户端注册到Processor的正向WS客户端列表（写侧加锁）与会话管理器
	p.AddWsServerClient(client)
	wsclient.Default.Register(client)
	defer func() {
		// 移除客户端从正向WS客户端列表与会话管理器（写侧加锁）
		p.RemoveWsServerClient(client)
		wsclient.Default.Unregister(client)
		_ = client.Close()
	}()

	// ping/pong 保活：读 deadline 到期（对端不回 Pong）即断开，禁止无截止的 ReadMessage 永久挂起
	_ = conn.SetReadDeadline(time.Now().Add(forwardWSReadTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(forwardWSReadTimeout))
	})
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(forwardWSPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-ticker.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(forwardWSWriteTimeout)); err != nil {
					return
				}
			}
		}
	}()

	// 发送连接成功的消息
	message := map[string]interface{}{
		"meta_event_type": "lifecycle",
		"post_type":       "meta_event",
		"self_id":         botID,
		"sub_type":        "connect",
		"time":            int(time.Now().Unix()),
	}
	err = client.SendMessage(message)
	if err != nil {
		mylog.Printf("Error sending connection success message: %v\n", err)
	}

	for {
		messageType, msg, err := conn.ReadMessage()
		if err != nil {
			mylog.Printf("Error reading message: %v", err)
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(forwardWSReadTimeout))
		client.recordReceived(len(msg))

		if messageType == websocket.TextMessage {
			processWSMessage(client, msg)
		}
	}
}

func processWSMessage(client *WebSocketServerClient, msg []byte) {
	var message callapi.ActionMessage
	err := json.Unmarshal(msg, &message)
	if err != nil {
		mylog.Printf("Error unmarshalling message: %v, Original message: %s", err, string(msg))
		// 解析失败也必须回执，否则客户端只能等到超时
		callapi.ReplyUnparseableMessage(client, msg, err)
		return
	}

	mylog.Println("Received from WebSocket onebotv11 client:", wsclient.TruncateMessage(message, 500))
	// 有界并发处理 action：满时对读循环施加背压（阻塞等待槽位），不再每条消息无界建 goroutine
	forwardWSActionSlots <- struct{}{}
	go func() {
		defer func() { <-forwardWSActionSlots }()
		defer mylog.RecoverPanic("server.wsAction")
		callapi.CallAPIFromDict(client, client.API, client.APIv2, message)
	}()
}

// forwardWSActionSlots 限制正向 WS 同时处理的 action 数（背压信号量）。
var forwardWSActionSlots = make(chan struct{}, 32)

// SendMessage 发信息给client
func (c *WebSocketServerClient) SendMessage(message map[string]interface{}) error {
	// 关闭 HTML 转义（& < > 原样输出），与 Rust 端逐字节一致
	msgBytes, err := callapi.MarshalNoEscape(message)
	if err != nil {
		mylog.Println("Error marshalling message:", err)
		return err
	}

	// 状态检查只持短锁；真正的阻塞写由 writeMu 串行化，Close 不会被写锁拖住
	c.mu.Lock()
	if c.closed || c.Conn == nil {
		c.mu.Unlock()
		return errForwardWSClosed
	}
	conn := c.Conn
	c.mu.Unlock()

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := conn.SetWriteDeadline(time.Now().Add(forwardWSWriteTimeout)); err != nil {
		c.mu.Lock()
		c.stats.SendFailures++
		c.mu.Unlock()
		return fmt.Errorf("set write deadline: %w", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, msgBytes); err != nil {
		c.mu.Lock()
		c.stats.SendFailures++
		c.mu.Unlock()
		return fmt.Errorf("write forward websocket message: %w", err)
	}
	c.mu.Lock()
	c.stats.Sent++
	c.stats.BytesSent += uint64(len(msgBytes))
	c.mu.Unlock()
	return nil
}

// Close 关闭正向 WS 连接（幂等）
func (c *WebSocketServerClient) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.state = wsclient.StateClosed
		conn := c.Conn
		c.mu.Unlock()
		if conn != nil {
			if err := conn.Close(); err != nil {
				mylog.Printf("Error closing forward websocket connection: %v", err)
			}
		}
	})
	return nil
}

// recordReceived 记录收到的帧统计
func (c *WebSocketServerClient) recordReceived(n int) {
	c.mu.Lock()
	c.stats.Received++
	c.stats.BytesReceived += uint64(n)
	c.stats.LastMessageAt = time.Now()
	c.mu.Unlock()
}

// SessionView 导出正向 WS 会话只读快照，供会话管理/WebUI 使用
func (c *WebSocketServerClient) SessionView() wsclient.SessionInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	addr := c.remoteAddrLocked()
	state := c.state
	if state == "" {
		// 测试夹具直接构造的最小实例：按 Conn 是否存在推断
		if c.Conn != nil {
			state = wsclient.StateConnected
		} else {
			state = wsclient.StateDisconnected
		}
	}
	id := c.id
	if id == "" {
		id = forwardSessionID(addr)
	}
	return wsclient.SessionInfo{
		ID:           id,
		Kind:         "forward_ws",
		Endpoint:     addr,
		BotID:        c.botID,
		State:        state,
		Connected:    state == wsclient.StateConnected,
		Reconnecting: false,
		Stats:        c.stats,
	}
}

func (c *WebSocketServerClient) remoteAddrLocked() string {
	if c.Conn == nil {
		return ""
	}
	addr := c.Conn.RemoteAddr()
	if addr == nil {
		return ""
	}
	return addr.String()
}

func newWebSocketServerClient(conn *websocket.Conn, api openapi.OpenAPI, apiV2 openapi.OpenAPI, botID uint64) *WebSocketServerClient {
	addr := ""
	if conn != nil && conn.RemoteAddr() != nil {
		addr = conn.RemoteAddr().String()
	}
	return &WebSocketServerClient{
		Conn:  conn,
		API:   api,
		APIv2: apiV2,
		id:    forwardSessionID(addr),
		botID: botID,
		state: wsclient.StateConnected,
	}
}

// forwardSessionID 正向 WS 会话 ID："fws-" + sha256(remoteAddr) 前 16 hex
func forwardSessionID(remoteAddr string) string {
	sum := sha256.Sum256([]byte(remoteAddr))
	return "fws-" + hex.EncodeToString(sum[:])[:16]
}

// redactToken 对令牌进行脱敏，只显示前 4 位
func redactToken(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return s[:4] + "****"
}
