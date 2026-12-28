package wsclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hoshinonyaruko/gensokyo/botstats"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/openapi"
)

// errWebSocketClosed 表示客户端已关闭，写请求不会再有消费者
var errWebSocketClosed = errors.New("websocket client closed")

const (
	sendQueueSize          = 5000 // SendMessage 写队列容量
	pendingLimit           = 1024 // 待重发缓冲上限（条），超限丢最旧
	recvQueueSize          = 256  // 收包 worker 队列容量
	recvWorkerCount        = 8
	writeTimeout           = 10 * time.Second
	reconnectBackoffBase   = time.Second
	reconnectBackoffMax    = 30 * time.Second
	reconnectJitterRatio   = 0.2
	defaultHeartbeatSecond = 5
	closeWaitTimeout       = 5 * time.Second
)

// State 是反向 WebSocket 会话的生命周期状态。
type State string

const (
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateDisconnected State = "disconnected" // 手动 Disconnect 后暂停自动重连
	StateFailed       State = "failed"       // 重连次数耗尽，等待手动 ReconnectNow
	StateClosed       State = "closed"
)

// Stats 是反向 WebSocket 会话的统计快照。
type Stats struct {
	Sent, Received, SendFailures, Dropped, ReconnectAttempts, BytesSent, BytesReceived uint64
	HeartbeatFailures                                                                  uint64
	LastMessageAt                                                                      time.Time
	LastConnectedAt                                                                    time.Time
	LastHeartbeatAt                                                                    time.Time
}

// SessionInfo 是 WebSocketClient 面向会话管理的只读快照，不暴露连接内部。
type SessionInfo struct {
	ID           string // "rws-" + sha256(urlStr) 前 16 hex，跨重连稳定
	Kind         string // 反向 WS 固定 "reverse_ws"
	Endpoint     string // redactToken 脱敏后的 urlStr
	BotID        uint64
	State        State
	Connected    bool // == StateConnected
	Reconnecting bool // == StateReconnecting
	Stats        Stats
	LastError    string
}

type writeRequest struct {
	messageType int
	data        []byte
}

type WebSocketClient struct {
	urlStr           string
	botID            uint64
	api              openapi.OpenAPI
	apiv2            openapi.OpenAPI
	maxRetryAttempts int
	id               string

	mu            sync.Mutex
	conn          *websocket.Conn
	connGen       uint64
	connCancel    context.CancelFunc // 取消当前连接的读循环心跳
	state         State
	lastError     string
	stats         Stats
	pending       [][]byte // 受 mu 保护的待重发缓冲，元素是原始已序列化字节，仅写 Goroutine 追加/弹出
	reconnecting  bool
	reconnectStop chan struct{} // 关闭以立即取消当前重连循环（Disconnect/Close）

	writeCh chan writeRequest // 写请求通道
	flushCh chan struct{}     // 重连成功后唤醒写 Goroutine 补发 pending
	recvCh  chan []byte       // 收包队列（有界，交给 worker 池）
	closeCh chan struct{}     // 用于关闭的通道

	closed      atomic.Bool // Close 之后为 true
	closeOnce   sync.Once   // 保证 Close 幂等
	workersOnce sync.Once   // 保证收包 worker 池只启动一次
	wg          sync.WaitGroup
}

// SendMessage 发送消息，将写请求发送到写 Goroutine
func (client *WebSocketClient) SendMessage(message map[string]interface{}) error {
	// 关闭后写 Goroutine 已退出，writeCh 仍有缓冲空间，必须先短路
	if client.closed.Load() {
		return errWebSocketClosed
	}

	// 序列化消息：关闭 HTML 转义（& < > 原样输出），与 Rust 端逐字节一致
	msgBytes, err := callapi.MarshalNoEscape(message)
	if err != nil {
		log.Println("Error marshalling message:", err)
		return err
	}

	req := writeRequest{messageType: websocket.TextMessage, data: msgBytes}
	select {
	case <-client.closeCh:
		return errWebSocketClosed
	case client.writeCh <- req:
		// 入队瞬间可能已被关闭，入队后复查避免"假成功"
		if client.closed.Load() {
			return errWebSocketClosed
		}
		return nil
	default:
		if client.closed.Load() {
			return errWebSocketClosed
		}
		client.mu.Lock()
		client.stats.Dropped++
		client.mu.Unlock()
		return ErrSendQueueFull
	}
}

// Close 关闭 WebSocketClient，停止全部 Goroutine（可重复调用）
func (client *WebSocketClient) Close() error {
	client.closeOnce.Do(func() {
		client.closed.Store(true)
		client.mu.Lock()
		client.state = StateClosed
		client.reconnecting = false
		if client.reconnectStop != nil {
			close(client.reconnectStop)
			client.reconnectStop = nil
		}
		conn := client.conn
		client.conn = nil
		cancel := client.connCancel
		client.connCancel = nil
		// 残留待重发缓冲直接清空并计入 Dropped
		client.stats.Dropped += uint64(len(client.pending))
		client.pending = nil
		if client.closeCh != nil {
			// writeCh 不关闭：写 Goroutine 只靠 closeCh 退出，避免并发 SendMessage panic
			close(client.closeCh)
		}
		client.mu.Unlock()

		if cancel != nil {
			cancel()
		}
		if conn != nil {
			if err := conn.Close(); err != nil {
				log.Println("Error closing WebSocket connection:", err)
			}
		}
	})
	Default.Unregister(client)
	client.waitGoroutines()
	return nil
}

// waitGoroutines 等待全部后台 Goroutine 退出；超时兜底避免在自身 Goroutine 内调用 Close 时死锁
func (client *WebSocketClient) waitGoroutines() {
	done := make(chan struct{})
	go func() {
		client.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(closeWaitTimeout):
		mylog.Println("WebSocket close timed out waiting for goroutines to exit")
	}
}

// Disconnect 手动断开连接并暂停自动重连，之后可通过 ReconnectNow 恢复。
// 已处于 Disconnected 时幂等返回 nil；已 Close 返回 errWebSocketClosed。
func (client *WebSocketClient) Disconnect() error {
	client.mu.Lock()
	if client.closed.Load() {
		client.mu.Unlock()
		return errWebSocketClosed
	}
	if client.state == StateDisconnected {
		client.mu.Unlock()
		return nil
	}
	client.state = StateDisconnected
	client.reconnecting = false
	if client.reconnectStop != nil {
		close(client.reconnectStop)
		client.reconnectStop = nil
	}
	conn := client.conn
	client.conn = nil
	cancel := client.connCancel
	client.connCancel = nil
	client.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		if err := conn.Close(); err != nil {
			mylog.Printf("Error closing WebSocket connection: %v", err)
		}
	}
	return nil
}

// ReconnectNow 手动恢复连接：Disconnected/Failed 时重置重试计数并在后台发起连接；
// Connected/Connecting/Reconnecting 时无操作返回 nil；已 Close 返回 errWebSocketClosed。
func (client *WebSocketClient) ReconnectNow() error {
	client.mu.Lock()
	if client.closed.Load() {
		client.mu.Unlock()
		return errWebSocketClosed
	}
	if client.state != StateDisconnected && client.state != StateFailed {
		client.mu.Unlock()
		return nil
	}
	client.state = StateReconnecting
	client.reconnecting = true
	stop := make(chan struct{})
	client.reconnectStop = stop
	client.wg.Add(1)
	client.mu.Unlock()

	go func() {
		defer client.wg.Done()
		client.reconnectLoop(stop)
	}()
	return nil
}

// State 返回当前生命周期状态
func (client *WebSocketClient) State() State {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.state
}

// Stats 返回统计快照
func (client *WebSocketClient) Stats() Stats {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.stats
}

// Kind 返回会话类型
func (client *WebSocketClient) Kind() string {
	return "reverse_ws"
}

// SessionView 导出会话只读状态，供会话管理/WebUI 使用。
func (client *WebSocketClient) SessionView() SessionInfo {
	client.mu.Lock()
	state := client.state
	stats := client.stats
	lastErr := client.lastError
	client.mu.Unlock()

	id := client.id
	if id == "" {
		id = reverseSessionID(client.urlStr)
	}
	return SessionInfo{
		ID:           id,
		Kind:         client.Kind(),
		Endpoint:     redactToken(client.urlStr),
		BotID:        client.botID,
		State:        state,
		Connected:    state == StateConnected,
		Reconnecting: state == StateReconnecting,
		Stats:        stats,
		LastError:    lastErr,
	}
}

func reverseSessionID(urlStr string) string {
	sum := sha256.Sum256([]byte(urlStr))
	return "rws-" + hex.EncodeToString(sum[:])[:16]
}

// startWriter 唯一的写 Goroutine，存活于 client 整个生命周期
func (client *WebSocketClient) startWriter() {
	defer mylog.RecoverPanic("wsclient.writeLoop")
	for {
		// 已连接且有待重发缓冲时优先按 FIFO 补发
		if client.shouldFlush() {
			if !client.flushOnePending() {
				return
			}
			continue
		}
		select {
		case <-client.closeCh:
			return
		case <-client.flushCh:
		case req := <-client.writeCh:
			if client.closed.Load() {
				return
			}
			// 重连刚完成时先把旧消息按 FIFO 补发完，再写新消息，避免新消息挤掉队首旧消息
			for client.shouldFlush() {
				if !client.flushOnePending() {
					return
				}
			}
			client.writeFrame(req.data)
		}
	}
}

func (client *WebSocketClient) shouldFlush() bool {
	client.mu.Lock()
	defer client.mu.Unlock()
	return !client.closed.Load() && client.state == StateConnected && len(client.pending) > 0
}

// writeFrame 写一帧原始字节；连接不可用或已有待补发消息时排入待重发缓冲
func (client *WebSocketClient) writeFrame(data []byte) {
	client.mu.Lock()
	if client.closed.Load() {
		client.mu.Unlock()
		return
	}
	// 非已连接状态（空状态仅出现于测试夹具直接构造的实例）或已有待补发旧消息时，新消息排到队尾
	if client.state != "" && client.state != StateConnected {
		client.pushPendingLocked(data)
		client.mu.Unlock()
		return
	}
	if len(client.pending) > 0 {
		client.pushPendingLocked(data)
		client.mu.Unlock()
		return
	}
	conn := client.conn
	client.mu.Unlock()

	if conn == nil {
		client.enqueuePending(data)
		return
	}
	if err := writeFrameWithDeadline(conn, data); err != nil {
		client.handleWriteFailure(conn, data, err)
		return
	}
	client.mu.Lock()
	client.stats.Sent++
	client.stats.BytesSent += uint64(len(data))
	client.mu.Unlock()
}

// flushOnePending 补发队首一条待重发消息；写失败时保留在队首等待下次重连，保证 FIFO
func (client *WebSocketClient) flushOnePending() bool {
	client.mu.Lock()
	if client.closed.Load() {
		client.mu.Unlock()
		return false
	}
	if client.state != StateConnected || len(client.pending) == 0 || client.conn == nil {
		client.mu.Unlock()
		return true
	}
	data := client.pending[0]
	conn := client.conn
	client.mu.Unlock()

	if err := writeFrameWithDeadline(conn, data); err != nil {
		log.Println("Error sending message:", err)
		client.mu.Lock()
		client.stats.SendFailures++
		sameConn := client.conn == conn
		state := client.state
		client.mu.Unlock()
		if sameConn {
			_ = conn.Close()
			if state == StateConnected || state == StateConnecting {
				client.triggerReconnect()
			}
		}
		return true
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	if client.closed.Load() {
		return false
	}
	// 写成功后才弹出队首：期间 Close 可能已清空缓冲
	if len(client.pending) > 0 {
		client.pending = client.pending[1:]
	}
	client.stats.Sent++
	client.stats.BytesSent += uint64(len(data))
	return true
}

// handleWriteFailure 写失败：原始字节入待重发缓冲并触发重连
func (client *WebSocketClient) handleWriteFailure(conn *websocket.Conn, data []byte, err error) {
	log.Println("Error sending message:", err)
	client.mu.Lock()
	client.stats.SendFailures++
	if client.closed.Load() {
		client.stats.Dropped++
		client.mu.Unlock()
		return
	}
	client.pushPendingLocked(data)
	sameConn := client.conn == conn
	state := client.state
	client.mu.Unlock()

	if !sameConn {
		// 旧连接上的滞后失败：原始字节已入待重发，由当前连接补发
		return
	}
	_ = conn.Close()
	if state == StateConnected || state == StateConnecting {
		client.triggerReconnect()
	}
}

// enqueuePending 把原始字节追加到待重发缓冲（连接暂不可用时）
func (client *WebSocketClient) enqueuePending(data []byte) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.closed.Load() {
		client.stats.Dropped++
		return
	}
	client.pushPendingLocked(data)
}

// pushPendingLocked 追加待重发消息；超过上限丢弃最旧并计 Dropped。调用方须持有 mu。
func (client *WebSocketClient) pushPendingLocked(data []byte) {
	if len(client.pending) >= pendingLimit {
		drop := len(client.pending) - pendingLimit + 1
		client.pending = client.pending[drop:]
		client.stats.Dropped += uint64(drop)
	}
	client.pending = append(client.pending, data)
}

func writeFrameWithDeadline(conn *websocket.Conn, data []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return fmt.Errorf("set write deadline: %w", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return fmt.Errorf("write websocket message: %w", err)
	}
	return nil
}

// handleIncomingMessages 供测试夹具直接调用：对当前连接启动读循环
func (client *WebSocketClient) handleIncomingMessages(cancel context.CancelFunc) {
	client.mu.Lock()
	conn := client.conn
	gen := client.connGen
	client.mu.Unlock()
	if conn == nil {
		if cancel != nil {
			cancel()
		}
		return
	}
	readTimeout := time.Duration(client.heartbeatInterval())*time.Second*2 + 5*time.Second
	client.readLoop(conn, gen, cancel, readTimeout)
}

// readLoop 每连接一个读循环：读超时/错误视为断线并进入单飞重连
func (client *WebSocketClient) readLoop(conn *websocket.Conn, gen uint64, cancel context.CancelFunc, readTimeout time.Duration) {
	defer mylog.RecoverPanic("wsclient.readLoop")
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(readTimeout))
	})
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			mylog.Println("WebSocket connection closed:", err)
			client.onReadFailure(conn, gen, err, cancel)
			return
		}
		client.mu.Lock()
		client.stats.Received++
		client.stats.BytesReceived += uint64(len(msg))
		client.stats.LastMessageAt = time.Now()
		client.mu.Unlock()
		client.enqueueRecv(msg)
	}
}

func (client *WebSocketClient) onReadFailure(conn *websocket.Conn, gen uint64, err error, cancel context.CancelFunc) {
	if cancel != nil {
		cancel()
	}
	client.mu.Lock()
	if client.closed.Load() || client.conn != conn || client.connGen != gen {
		client.mu.Unlock()
		return
	}
	client.conn = nil
	state := client.state
	if isTimeoutError(err) {
		client.stats.HeartbeatFailures++
	}
	if state == "" || state == StateClosed || state == StateDisconnected || state == StateFailed {
		client.mu.Unlock()
		return
	}
	client.lastError = err.Error()
	client.mu.Unlock()

	_ = conn.Close()
	client.triggerReconnect()
}

func isTimeoutError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// enqueueRecv 把收到的原始报文交给有界 worker 池；队列满时反压并在 Close 时解除
func (client *WebSocketClient) enqueueRecv(msg []byte) {
	select {
	case client.recvCh <- msg:
	case <-client.closeCh:
	}
}

// ensureRecvWorkers 启动固定数量的收包 worker（有界队列，禁止每条消息无界建 Goroutine）
func (client *WebSocketClient) ensureRecvWorkers() {
	client.workersOnce.Do(func() {
		if client.recvCh == nil {
			client.recvCh = make(chan []byte, recvQueueSize)
		}
		client.wg.Add(recvWorkerCount)
		for i := 0; i < recvWorkerCount; i++ {
			go func() {
				defer client.wg.Done()
				client.recvWorker()
			}()
		}
	})
}

func (client *WebSocketClient) recvWorker() {
	for {
		select {
		case <-client.closeCh:
			return
		case msg := <-client.recvCh:
			if client.closed.Load() {
				return
			}
			client.recvMessage(msg)
		}
	}
}

// triggerReconnect 单飞进入重连循环：已在重连/已暂停/已关闭时直接返回
func (client *WebSocketClient) triggerReconnect() {
	client.mu.Lock()
	if client.closed.Load() {
		client.mu.Unlock()
		return
	}
	switch client.state {
	case StateConnected, StateConnecting, StateReconnecting:
	default:
		client.mu.Unlock()
		return
	}
	if client.reconnecting {
		client.mu.Unlock()
		return
	}
	client.reconnecting = true
	client.state = StateReconnecting
	stop := make(chan struct{})
	client.reconnectStop = stop
	client.wg.Add(1)
	client.mu.Unlock()

	go func() {
		defer client.wg.Done()
		client.reconnectLoop(stop)
	}()
}

// Reconnect 保留的导出阻塞式拨号循环；Close 后立即返回
func (client *WebSocketClient) Reconnect() {
	stop := make(chan struct{})
	client.mu.Lock()
	if client.closed.Load() || client.reconnecting {
		client.mu.Unlock()
		return
	}
	client.state = StateReconnecting
	client.reconnecting = true
	client.reconnectStop = stop
	client.wg.Add(1)
	client.mu.Unlock()

	defer client.wg.Done()
	client.reconnectLoop(stop)
}

// reconnectLoop 指数退避重连循环；次数耗尽后进入 StateFailed
func (client *WebSocketClient) reconnectLoop(stop chan struct{}) {
	defer mylog.RecoverPanic("wsclient.reconnect")
	// Close/Disconnect 立即取消在途拨号与退避等待
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-client.closeCh:
			cancel()
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()

	// 断线后的自动重连次数沿用 reconnect_times（旧语义）；构造参数 maxRetryAttempts
	// 只用于启动首连（launch_reconnect_times）。config 未加载或值 <=0 时回退构造参数。
	reconnectLimit := client.maxRetryAttempts
	if v := config.GetReconnecTimes(); v > 0 {
		reconnectLimit = v
	}
	if reconnectLimit < 0 {
		reconnectLimit = 0
	}
	maxAttempts := reconnectLimit + 1
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return
		}
		client.mu.Lock()
		client.stats.ReconnectAttempts++
		client.mu.Unlock()

		conn, err := client.dialOnce(ctx)
		if err == nil {
			client.finishReconnect(conn, stop)
			return
		}
		if ctx.Err() != nil {
			return
		}
		lastErr = err
		if attempt == maxAttempts {
			break
		}
		wait := reconnectDelay(attempt)
		mylog.Printf("Failed to connect to WebSocket[%v]: %v, retrying in %s...\n", client.urlStr, err, wait)
		timer := time.NewTimer(wait)
		select {
		case <-client.closeCh:
			timer.Stop()
			return
		case <-stop:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	client.failReconnect(stop, lastErr)
}

// finishReconnect 重连成功：在新连接上启用读写/心跳并触发待重发缓冲补发
func (client *WebSocketClient) finishReconnect(conn *websocket.Conn, stop chan struct{}) {
	if !client.activateConn(conn, stop) {
		return
	}
	mylog.Printf("Successfully reconnected to WebSocket.")
	client.sendLifecycle()
	client.signalFlush()
}

// failReconnect 重连次数耗尽：落到 StateFailed 并记录最后错误，不卡在 Reconnecting
func (client *WebSocketClient) failReconnect(stop chan struct{}, err error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.closed.Load() || client.reconnectStop != stop {
		return
	}
	client.reconnecting = false
	client.reconnectStop = nil
	if err != nil {
		client.lastError = err.Error()
	}
	if client.state == StateReconnecting {
		client.state = StateFailed
	}
	mylog.Printf("Exceeded maximum retry attempts for WebSocket[%v]: %v\n", client.urlStr, err)
}

// activateConn 把新连接设为当前连接并启动该连接的读循环与心跳；已关闭/已被取消返回 false
func (client *WebSocketClient) activateConn(conn *websocket.Conn, stop chan struct{}) bool {
	client.mu.Lock()
	if client.closed.Load() || (stop != nil && client.reconnectStop != stop) {
		client.mu.Unlock()
		_ = conn.Close()
		return false
	}
	client.conn = conn
	client.connGen++
	gen := client.connGen
	client.state = StateConnected
	client.reconnecting = false
	client.reconnectStop = nil
	client.lastError = ""
	client.stats.LastConnectedAt = time.Now()
	oldCancel := client.connCancel
	ctx, cancel := context.WithCancel(context.Background())
	client.connCancel = cancel
	interval := client.heartbeatInterval()
	readTimeout := time.Duration(interval)*time.Second*2 + 5*time.Second
	client.wg.Add(2)
	client.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	go func() {
		defer client.wg.Done()
		client.readLoop(conn, gen, cancel, readTimeout)
	}()
	go func() {
		defer client.wg.Done()
		client.heartbeatLoop(ctx, conn, gen, interval)
	}()
	return true
}

func (client *WebSocketClient) signalFlush() {
	select {
	case client.flushCh <- struct{}{}:
	default:
	}
}

func (client *WebSocketClient) sendLifecycle() {
	message := map[string]interface{}{
		"meta_event_type": "lifecycle",
		"post_type":       "meta_event",
		"self_id":         client.botID,
		"sub_type":        "connect",
		"time":            int(time.Now().Unix()),
	}
	if err := client.SendMessage(message); err != nil {
		mylog.Printf("Error sending message: %v\n", err)
	}
}

func (client *WebSocketClient) heartbeatInterval() int {
	if sec := config.GetHeartBeatInterval(); sec > 0 {
		return sec
	}
	return defaultHeartbeatSecond
}

// heartbeatLoop 按配置间隔发送心跳（ticker 驱动，随连接生命周期退出）
func (client *WebSocketClient) heartbeatLoop(ctx context.Context, conn *websocket.Conn, gen uint64, interval int) {
	defer mylog.RecoverPanic("wsclient.heartbeat")
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-client.closeCh:
			return
		case <-ticker.C:
			client.sendHeartbeat(conn, gen, interval)
		}
	}
}

// 发送心跳包
func (client *WebSocketClient) sendHeartbeat(conn *websocket.Conn, gen uint64, interval int) {
	stats := client.Stats()
	online := client.State() == StateConnected
	messageReceived, messageSent, lastMessageTime, err := botstats.GetStats()
	if err != nil {
		mylog.Printf("心跳错误,获取机器人发信状态错误:%v", err)
	}
	message := map[string]interface{}{
		"post_type":       "meta_event",
		"meta_event_type": "heartbeat",
		"time":            int(time.Now().Unix()),
		"self_id":         client.botID,
		"status": map[string]interface{}{
			"app_enabled":     true,
			"app_good":        true,
			"app_initialized": true,
			"good":            true,
			"online":          online,
			"plugins_good":    nil,
			"stat": map[string]int{
				"packet_received":   int(stats.Received),
				"packet_sent":       int(stats.Sent),
				"packet_lost":       int(stats.Dropped),
				"message_received":  messageReceived,
				"message_sent":      messageSent,
				"disconnect_times":  int(stats.ReconnectAttempts),
				"lost_times":        int(stats.SendFailures),
				"last_message_time": int(lastMessageTime),
			},
		},
		"interval": interval * 1000, // 以毫秒为单位，取真实配置间隔
	}
	client.mu.Lock()
	client.stats.LastHeartbeatAt = time.Now()
	client.mu.Unlock()
	if err := client.SendMessage(message); err != nil {
		mylog.Printf("Error sending heartbeat: %v\n", err)
	}
	// Ping 帧触发对端 Pong；Pong 会延长读 deadline，不回 Pong 时由读超时计心跳失败
	if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
		client.mu.Lock()
		sameConn := !client.closed.Load() && client.conn == conn && client.connGen == gen
		if sameConn {
			client.stats.HeartbeatFailures++
		}
		client.mu.Unlock()
		if sameConn {
			_ = conn.Close()
		}
	}
}

// 处理信息,调用腾讯api
func (client *WebSocketClient) recvMessage(msg []byte) {
	defer mylog.RecoverPanic("wsclient.recvMessage")
	var message callapi.ActionMessage
	err := json.Unmarshal(msg, &message)
	if err != nil {
		mylog.Printf("Error unmarshalling message: %v, Original message: %s", err, string(msg))
		// 解析失败也必须回执，否则客户端只能等到超时
		callapi.ReplyUnparseableMessage(client, msg, err)
		return
	}
	mylog.Println("Received from onebotv11 server:", TruncateMessage(message, 800))
	// 调用callapi
	go callapi.CallAPIFromDict(client, client.api, client.apiv2, message)
}

// 截断信息
func TruncateMessage(message callapi.ActionMessage, maxLength int) string {
	paramsStr, err := json.Marshal(message.Params)
	if err != nil {
		return "Error marshalling Params for truncation."
	}

	// Truncate Params if its length exceeds maxLength
	truncatedParams := string(paramsStr)
	if len(truncatedParams) > maxLength {
		truncatedParams = truncatedParams[:maxLength] + "..."
	}

	return fmt.Sprintf("Action: %s, Params: %s, Echo: %v", message.Action, truncatedParams, message.Echo)
}

// NewWebSocketClient 创建 WebSocketClient 实例，同步完成首连（最多 maxRetryAttempts 次重试）
func NewWebSocketClient(urlStr string, botID uint64, api openapi.OpenAPI, apiv2 openapi.OpenAPI, maxRetryAttempts int) (*WebSocketClient, error) {
	if maxRetryAttempts < 0 {
		maxRetryAttempts = 0
	}
	client := &WebSocketClient{
		urlStr:           urlStr,
		botID:            botID,
		api:              api,
		apiv2:            apiv2,
		maxRetryAttempts: maxRetryAttempts,
		id:               reverseSessionID(urlStr),
		state:            StateConnecting,
		writeCh:          make(chan writeRequest, sendQueueSize),
		flushCh:          make(chan struct{}, 1),
		recvCh:           make(chan []byte, recvQueueSize),
		closeCh:          make(chan struct{}),
	}

	mylog.Printf("准备使用token[%s]连接到[%s]\n", redactToken(client.resolveToken()), urlStr)
	conn, err := client.dialWithRetry(client.maxRetryAttempts+1, client.closeCh)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to websocket: %w", err)
	}

	client.ensureRecvWorkers()
	client.wg.Add(1)
	go func() {
		defer client.wg.Done()
		client.startWriter()
	}()
	if !client.activateConn(conn, nil) {
		return nil, errWebSocketClosed
	}

	mylog.Printf("Successfully connected to %s.\n", urlStr)
	client.sendLifecycle()
	Default.Register(client)
	return client, nil
}

// dialWithRetry 按次数上限拨号，失败后指数退避；closeCh/stop 关闭时立即返回
func (client *WebSocketClient) dialWithRetry(maxAttempts int, stop <-chan struct{}) (*websocket.Conn, error) {
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if client.closed.Load() {
			return nil, errWebSocketClosed
		}
		mylog.Println("Dialing URL:", client.urlStr)
		conn, err := client.dialOnce(context.Background())
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if attempt == maxAttempts {
			break
		}
		wait := reconnectDelay(attempt)
		mylog.Printf("Failed to connect to WebSocket[%v]: %v, retrying in %s...\n", client.urlStr, err, wait)
		timer := time.NewTimer(wait)
		select {
		case <-client.closeCh:
			timer.Stop()
			return nil, errWebSocketClosed
		case <-stop:
			timer.Stop()
			return nil, errWebSocketClosed
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func (client *WebSocketClient) dialOnce(ctx context.Context) (*websocket.Conn, error) {
	dialer := websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: 45 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, client.urlStr, client.dialHeaders())
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (client *WebSocketClient) resolveToken() string {
	addresses := config.GetWsAddress()
	tokens := config.GetWsToken()

	var token string
	for index, address := range addresses {
		if address == client.urlStr && index < len(tokens) {
			token = tokens[index]
			break
		}
	}

	// 检查URL中是否有access_token参数
	mp := getParamsFromURI(client.urlStr)
	if val, ok := mp["access_token"]; ok {
		token = val
	}
	return token
}

func (client *WebSocketClient) dialHeaders() http.Header {
	headers := http.Header{
		"User-Agent":    []string{"CQHttp/4.15.0"},
		"X-Client-Role": []string{"Universal"},
		"X-Self-ID":     []string{fmt.Sprintf("%d", client.botID)},
	}
	if token := client.resolveToken(); token != "" {
		headers["Authorization"] = []string{"Token " + token}
	}
	return headers
}

// reconnectDelay 指数退避 base 1s ×2 封顶 30s，±20% 随机抖动
func reconnectDelay(attempt int) time.Duration {
	backoff := reconnectBackoffBase
	for i := 1; i < attempt && backoff < reconnectBackoffMax; i++ {
		backoff *= 2
	}
	if backoff > reconnectBackoffMax {
		backoff = reconnectBackoffMax
	}
	jitter := 1 + (rand.Float64()*2-1)*reconnectJitterRatio
	return time.Duration(float64(backoff) * jitter)
}

// getParamsFromURI 解析给定URI中的查询参数，并返回一个映射（map）
func getParamsFromURI(uriStr string) map[string]string {
	params := make(map[string]string)

	u, err := url.Parse(uriStr)
	if err != nil {
		mylog.Printf("Error parsing the URL: %v\n", err)
		return params
	}

	// 遍历查询参数并将其添加到返回的映射中
	for key, values := range u.Query() {
		if len(values) > 0 {
			params[key] = values[0] // 如果一个参数有多个值，这里只选择第一个。可以根据需求进行调整。
		}
	}

	return params
}

// redactToken 对令牌进行脱敏，只显示前 4 位
func redactToken(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return s[:4] + "****"
}
