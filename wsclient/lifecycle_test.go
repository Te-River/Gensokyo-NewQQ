package wsclient

// 反向 WS 生命周期回归网：重连状态机、失败消息原始字节补发、重连耗尽/ReconnectNow、
// Disconnect 暂停自动重连、心跳真实字段、有界待重发缓冲、Close 幂等与 Goroutine 不泄漏。
// 全部使用本地 httptest + gorilla/websocket，不依赖外网与真实 config 文件。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/template"
)

// wsTestServer 可控本地 WS 服务端：accept=false 时拒绝握手（模拟服务端不可用），
// holdUpgrade 可让握手停在 Upgrade 前（用于确定性地观察 Reconnecting 状态）。
type wsTestServer struct {
	URL    string
	http   *httptest.Server
	accept atomic.Bool
	conns  chan *websocket.Conn
	frames chan []byte
	pings  atomic.Int64

	gateMu sync.Mutex
	gate   chan struct{}
}

func newWSTestServer(t *testing.T) *wsTestServer {
	t.Helper()
	s := &wsTestServer{
		conns:  make(chan *websocket.Conn, 16),
		frames: make(chan []byte, 4096),
	}
	s.accept.Store(true)

	up := websocket.Upgrader{}
	s.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.accept.Load() {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		if gate := s.currentGate(); gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		c.SetPingHandler(func(appData string) error {
			s.pings.Add(1)
			_ = c.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
			return nil
		})
		select {
		case s.conns <- c:
		default:
		}
		defer c.Close()
		for {
			_, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			select {
			case s.frames <- data:
			default:
			}
		}
	}))
	s.URL = "ws" + strings.TrimPrefix(s.http.URL, "http")
	t.Cleanup(s.http.Close)
	return s
}

func (s *wsTestServer) holdUpgrade() chan struct{} {
	gate := make(chan struct{})
	s.gateMu.Lock()
	s.gate = gate
	s.gateMu.Unlock()
	return gate
}

func (s *wsTestServer) currentGate() chan struct{} {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	return s.gate
}

func (s *wsTestServer) nextConn(t *testing.T, timeout time.Duration) *websocket.Conn {
	t.Helper()
	select {
	case c := <-s.conns:
		return c
	case <-time.After(timeout):
		t.Fatal("等待服务端接受新连接超时")
		return nil
	}
}

func (s *wsTestServer) nextFrame(t *testing.T, timeout time.Duration, pred func([]byte) bool) []byte {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case data := <-s.frames:
			if pred == nil || pred(data) {
				return data
			}
		case <-deadline:
			t.Fatal("等待匹配的服务端收帧超时")
			return nil
		}
	}
}

// defaultHas 报告 Default 管理器当前列表里是否含指定会话 ID。
func defaultHas(id string) bool {
	for _, info := range Default.List() {
		if info.ID == id {
			return true
		}
	}
	return false
}

// waitFor 轮询直到条件成立或超时（测试用短间隔，避免依赖固定 sleep）
func waitFor(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待超时: %s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// loadWSClientTestConfig 用真实配置模板生成临时配置并载入，只改心跳间隔（秒）。
func loadWSClientTestConfig(t *testing.T, heartBeatSeconds int) {
	t.Helper()
	const hbKey = "heart_beat_interval: 5"
	if !strings.Contains(template.ConfigTemplate, hbKey) {
		t.Fatal("配置模板中未找到 heart_beat_interval")
	}
	yml := strings.Replace(template.ConfigTemplate, hbKey, fmt.Sprintf("heart_beat_interval: %d", heartBeatSeconds), 1)
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(yml), 0600); err != nil {
		t.Fatalf("写临时配置失败: %v", err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("载入临时配置失败: %v", err)
	}
}

// TestAutoReconnectStateMachine 服务端主动断开 → 自动重连成功，State 经过 Reconnecting→Connected，
// Stats.ReconnectAttempts==1，重连后重新发送 lifecycle connect 元事件。
func TestAutoReconnectStateMachine(t *testing.T) {
	srv := newWSTestServer(t)
	client, err := NewWebSocketClient(srv.URL, 42, nil, nil, 2)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	info := client.SessionView()
	if info.Kind != "reverse_ws" || client.Kind() != "reverse_ws" {
		t.Fatalf("Kind = %q/%q, want reverse_ws", info.Kind, client.Kind())
	}
	if !strings.HasPrefix(info.ID, "rws-") || len(info.ID) != len("rws-")+16 {
		t.Fatalf("会话 ID = %q, want rws-+16hex", info.ID)
	}
	if info.BotID != 42 || !info.Connected || info.State != StateConnected || info.Reconnecting {
		t.Fatalf("首连后会话快照异常: %+v", info)
	}
	if !defaultHas(info.ID) {
		t.Fatal("New 成功后应注册到 Default 管理器")
	}

	first := srv.nextConn(t, 2*time.Second)

	gate := srv.holdUpgrade()
	if err := first.Close(); err != nil {
		t.Fatalf("服务端主动断开失败: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool { return client.State() == StateReconnecting }, "State 应为 reconnecting")
	if view := client.SessionView(); view.Reconnecting != true || view.Connected != false || view.State != StateReconnecting {
		t.Fatalf("重连中会话快照异常: %+v", view)
	}
	close(gate)

	waitFor(t, 3*time.Second, func() bool { return client.State() == StateConnected }, "重连后 State 应为 connected")
	if got := client.Stats().ReconnectAttempts; got != 1 {
		t.Fatalf("ReconnectAttempts = %d, want 1", got)
	}
	if view := client.SessionView(); !view.Connected || view.Reconnecting {
		t.Fatalf("重连后会话快照异常: %+v", view)
	}
	_ = srv.nextConn(t, 2*time.Second)

	// 重连成功后再次发送 lifecycle connect 元事件
	srv.nextFrame(t, 3*time.Second, func(b []byte) bool {
		var m map[string]interface{}
		if json.Unmarshal(b, &m) != nil {
			return false
		}
		return m["post_type"] == "meta_event" && m["meta_event_type"] == "lifecycle" && m["sub_type"] == "connect"
	})
}

// TestResendPreservesRawProtocolBytes 写失败期间 SendMessage 的原始序列化字节在重连后
// 逐字节补发，不得被重新封装成 {"message": ...} 之类改变协议结构。
func TestResendPreservesRawProtocolBytes(t *testing.T) {
	srv := newWSTestServer(t)
	client, err := NewWebSocketClient(srv.URL, 7, nil, nil, 3)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	first := srv.nextConn(t, 2*time.Second)

	gate := srv.holdUpgrade()
	// 客户端侧连接失效（模拟链路中断），随后立即 SendMessage：写失败或落待重发缓冲
	client.mu.Lock()
	conn := client.conn
	client.mu.Unlock()
	if conn == nil {
		t.Fatal("已连接客户端 conn 不应为空")
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("关闭客户端连接失败: %v", err)
	}

	payload := map[string]interface{}{"post_type": "meta_event", "meta_event_type": "notice", "x": 1}
	want, err := callapi.MarshalNoEscape(payload)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if err := client.SendMessage(payload); err != nil {
		t.Fatalf("SendMessage 失败: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool {
		client.mu.Lock()
		defer client.mu.Unlock()
		for _, p := range client.pending {
			if bytes.Equal(p, want) {
				return true
			}
		}
		return false
	}, "原始序列化字节应进入待重发缓冲")

	close(gate)
	waitFor(t, 3*time.Second, func() bool { return client.State() == StateConnected }, "重连后应 connected")
	_ = srv.nextConn(t, 2*time.Second)

	got := srv.nextFrame(t, 4*time.Second, func(b []byte) bool { return bytes.Equal(b, want) })
	if !bytes.Equal(got, want) {
		t.Fatalf("补发帧 = %s, want %s", got, want)
	}
	if strings.Contains(string(got), `"message"`) {
		t.Fatalf("补发帧被重新封装: %s", got)
	}
	_ = first
}

// loadWSClientTestConfigWithReconnect 用真实模板生成临时配置并载入，改心跳间隔（秒）与
// reconnect_times（断线自动重连预算）；launch_reconnect_times 保持模板默认（首连专用）。
func loadWSClientTestConfigWithReconnect(t *testing.T, heartBeatSeconds, reconnectTimes int) {
	t.Helper()
	const hbKey = "heart_beat_interval: 5"
	const rcKey = "reconnect_times: 100"
	if !strings.Contains(template.ConfigTemplate, hbKey) || !strings.Contains(template.ConfigTemplate, rcKey) {
		t.Fatal("配置模板中未找到 heart_beat_interval / reconnect_times")
	}
	yml := strings.Replace(template.ConfigTemplate, hbKey, fmt.Sprintf("heart_beat_interval: %d", heartBeatSeconds), 1)
	yml = strings.Replace(yml, rcKey, fmt.Sprintf("reconnect_times: %d", reconnectTimes), 1)
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(yml), 0600); err != nil {
		t.Fatalf("写临时配置失败: %v", err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("载入临时配置失败: %v", err)
	}
}

// TestReconnectExhaustionStateFailedAndRecover 重连次数耗尽 → StateFailed（不是 Reconnecting），
// LastError 非空；ReconnectNow 重置计数并最终 Connected。
func TestReconnectExhaustionStateFailedAndRecover(t *testing.T) {
	srv := newWSTestServer(t)
	// reconnect_times=1 → 每次重连循环最多 2 次尝试（1 + 预算），中间退避约 1s
	loadWSClientTestConfigWithReconnect(t, 5, 1)
	// 首连 launch 次数故意传 0：重连预算必须来自 reconnect_times，而不是构造参数
	client, err := NewWebSocketClient(srv.URL, 9, nil, nil, 0)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	first := srv.nextConn(t, 2*time.Second)
	srv.accept.Store(false)
	if err := first.Close(); err != nil {
		t.Fatalf("服务端断开失败: %v", err)
	}

	waitFor(t, 8*time.Second, func() bool { return client.State() == StateFailed }, "重连耗尽后应为 failed")
	info := client.SessionView()
	if info.State != StateFailed || info.Reconnecting || info.Connected {
		t.Fatalf("耗尽后会话快照异常: %+v", info)
	}
	if info.LastError == "" {
		t.Fatal("StateFailed 时 LastError 应记录最后错误")
	}
	if got := client.Stats().ReconnectAttempts; got != 2 {
		t.Fatalf("ReconnectAttempts = %d, want 2", got)
	}

	srv.accept.Store(true)
	if err := client.ReconnectNow(); err != nil {
		t.Fatalf("ReconnectNow 失败: %v", err)
	}
	waitFor(t, 4*time.Second, func() bool { return client.State() == StateConnected }, "ReconnectNow 后应 connected")
	if got := client.Stats().ReconnectAttempts; got != 3 {
		t.Fatalf("ReconnectNow 后 ReconnectAttempts = %d, want 3", got)
	}
	if view := client.SessionView(); view.LastError != "" {
		t.Fatalf("重连成功后 LastError 应清空, got %q", view.LastError)
	}
	_ = srv.nextConn(t, 2*time.Second)
}

// TestReconnectUsesReconnectTimesBudgetNotLaunch 断线重连预算取 reconnect_times：
// launch=0（首连只试 1 次）时，断线后服务端短暂不可达仍能连续多次自动重试并最终恢复。
func TestReconnectUsesReconnectTimesBudgetNotLaunch(t *testing.T) {
	srv := newWSTestServer(t)
	loadWSClientTestConfigWithReconnect(t, 5, 3)

	client, err := NewWebSocketClient(srv.URL, 21, nil, nil, 0)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	first := srv.nextConn(t, 2*time.Second)
	srv.accept.Store(false)
	if err := first.Close(); err != nil {
		t.Fatalf("服务端断开失败: %v", err)
	}

	// 等待至少 2 次失败尝试（超过 launch 预算 1 次），证明预算来自 reconnect_times
	waitFor(t, 6*time.Second, func() bool { return client.Stats().ReconnectAttempts >= 2 }, "应连续尝试超过 launch 预算")

	srv.accept.Store(true)
	waitFor(t, 12*time.Second, func() bool { return client.State() == StateConnected }, "预算内服务端恢复后应自动连上")
	if got := client.Stats().ReconnectAttempts; got > 4 {
		t.Fatalf("ReconnectAttempts = %d, want <= 4 (reconnect_times=3 → 至多 4 次尝试)", got)
	}
	_ = srv.nextConn(t, 2*time.Second)
}

// TestDisconnectPausesAutoReconnectAndReconnectNowResumes Disconnect 手动断开并暂停自动重连，
// state=Disconnected；ReconnectNow 后恢复连接。
func TestDisconnectPausesAutoReconnectAndReconnectNowResumes(t *testing.T) {
	srv := newWSTestServer(t)
	client, err := NewWebSocketClient(srv.URL, 5, nil, nil, 3)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	_ = srv.nextConn(t, 2*time.Second)

	if err := client.Disconnect(); err != nil {
		t.Fatalf("Disconnect 失败: %v", err)
	}
	if err := client.Disconnect(); err != nil {
		t.Fatalf("重复 Disconnect 应幂等: %v", err)
	}
	if got := client.State(); got != StateDisconnected {
		t.Fatalf("Disconnect 后 State = %q, want disconnected", got)
	}
	if view := client.SessionView(); view.State != StateDisconnected || view.Connected || view.Reconnecting {
		t.Fatalf("Disconnect 后会话快照异常: %+v", view)
	}

	// 暂停自动重连：观察窗口内状态保持 disconnected，无自动重连尝试
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := client.State(); got != StateDisconnected {
			t.Fatalf("Disconnect 后不应自动离开 disconnected, got %q", got)
		}
		select {
		case <-srv.conns:
			t.Fatal("Disconnect 后不应自动重连")
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := client.Stats().ReconnectAttempts; got != 0 {
		t.Fatalf("Disconnect 后 ReconnectAttempts = %d, want 0", got)
	}

	if err := client.ReconnectNow(); err != nil {
		t.Fatalf("ReconnectNow 失败: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return client.State() == StateConnected }, "ReconnectNow 后应 connected")
	_ = srv.nextConn(t, 2*time.Second)
	if got := client.Stats().ReconnectAttempts; got != 1 {
		t.Fatalf("ReconnectNow 后 ReconnectAttempts = %d, want 1", got)
	}
}

// TestHeartbeatFieldsReflectRealStats 心跳 interval/online/stat 全部取真实配置与 Stats，
// 且心跳同时发送 Ping 帧并更新 LastHeartbeatAt。
func TestHeartbeatFieldsReflectRealStats(t *testing.T) {
	loadWSClientTestConfig(t, 1)
	t.Cleanup(func() { loadWSClientTestConfig(t, 5) })

	srv := newWSTestServer(t)
	client, err := NewWebSocketClient(srv.URL, 123, nil, nil, 0)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	conn := srv.nextConn(t, 2*time.Second)

	// 发 2 条业务消息（加首连 lifecycle 共 3 帧）
	for i := 0; i < 2; i++ {
		if err := client.SendMessage(map[string]interface{}{"post_type": "meta_event", "meta_event_type": "test", "seq": i}); err != nil {
			t.Fatalf("SendMessage 失败: %v", err)
		}
	}
	waitFor(t, 2*time.Second, func() bool { return client.Stats().Sent == 3 }, "发送计数应为 3")

	// 服务端下发 3 条
	for i := 0; i < 3; i++ {
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"post_type":"meta_event","meta_event_type":"test"}`)); err != nil {
			t.Fatalf("服务端投递消息失败: %v", err)
		}
	}
	waitFor(t, 2*time.Second, func() bool { return client.Stats().Received == 3 }, "接收计数应为 3")

	// 等入站消息的异步处理回执发完，取心跳快照前的发送基线
	var sentBefore uint64
	stableSince := time.Now()
	settleDeadline := time.Now().Add(2 * time.Second)
	for {
		cur := client.Stats().Sent
		if cur != sentBefore {
			sentBefore = cur
			stableSince = time.Now()
		} else if time.Since(stableSince) >= 200*time.Millisecond {
			break
		}
		if time.Now().After(settleDeadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	raw := srv.nextFrame(t, 5*time.Second, func(b []byte) bool {
		var m map[string]interface{}
		if json.Unmarshal(b, &m) != nil {
			return false
		}
		return m["meta_event_type"] == "heartbeat"
	})
	var hb struct {
		PostType      string `json:"post_type"`
		MetaEventType string `json:"meta_event_type"`
		SelfID        uint64 `json:"self_id"`
		Interval      int    `json:"interval"`
		Status        struct {
			Online bool           `json:"online"`
			Stat   map[string]int `json:"stat"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &hb); err != nil {
		t.Fatalf("心跳不是合法 JSON: %v (%s)", err, raw)
	}

	if hb.PostType != "meta_event" || hb.MetaEventType != "heartbeat" {
		t.Fatalf("心跳类型错误: %s", raw)
	}
	if hb.SelfID != 123 {
		t.Fatalf("心跳 self_id = %d, want 123", hb.SelfID)
	}
	if hb.Interval != 1000 {
		t.Fatalf("心跳 interval = %d, want 1000", hb.Interval)
	}
	if !hb.Status.Online {
		t.Fatal("心跳 status.online 应为 true")
	}
	if got := hb.Status.Stat["packet_received"]; got != 3 || client.Stats().Received != 3 {
		t.Fatalf("packet_received = %d, Stats.Received = %d, want 3", got, client.Stats().Received)
	}
	if got := hb.Status.Stat["packet_sent"]; uint64(got) != sentBefore || got < 3 {
		t.Fatalf("packet_sent = %d, want %d (心跳快照前的真实 Stats.Sent)", got, sentBefore)
	}
	if got := hb.Status.Stat["packet_lost"]; got != 0 {
		t.Fatalf("packet_lost = %d, want 0", got)
	}
	if got := hb.Status.Stat["disconnect_times"]; got != 0 {
		t.Fatalf("disconnect_times = %d, want 0", got)
	}
	if got := hb.Status.Stat["lost_times"]; got != 0 {
		t.Fatalf("lost_times = %d, want 0", got)
	}
	// 禁止旧实现的硬编码
	if hb.Status.Stat["packet_received"] == 34933 || hb.Status.Stat["packet_sent"] == 8513 {
		t.Fatalf("心跳 stat 仍含硬编码值: %s", raw)
	}

	waitFor(t, 2*time.Second, func() bool { return srv.pings.Load() >= 1 }, "心跳应发送 Ping 帧")
	stats := client.Stats()
	if stats.LastHeartbeatAt.IsZero() || stats.LastHeartbeatAt.After(time.Now()) {
		t.Fatalf("LastHeartbeatAt 未更新: %v", stats.LastHeartbeatAt)
	}
	if stats.LastMessageAt.IsZero() {
		t.Fatal("LastMessageAt 应更新")
	}
	if stats.LastConnectedAt.IsZero() {
		t.Fatal("LastConnectedAt 应更新")
	}
	if stats.HeartbeatFailures != 0 {
		t.Fatalf("HeartbeatFailures = %d, want 0", stats.HeartbeatFailures)
	}
}

// TestPendingBufferBoundedDropsOldest 待重发缓冲超过上限（1024）丢最旧并计 Dropped，
// 重连后按 FIFO 补发剩余消息。
func TestPendingBufferBoundedDropsOldest(t *testing.T) {
	srv := newWSTestServer(t)
	client, err := NewWebSocketClient(srv.URL, 11, nil, nil, 5)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	first := srv.nextConn(t, 2*time.Second)
	gate := srv.holdUpgrade()
	if err := first.Close(); err != nil {
		t.Fatalf("服务端断开失败: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return client.State() == StateReconnecting }, "应进入 reconnecting")

	const total = pendingLimit + 10
	for i := 0; i < total; i++ {
		if err := client.SendMessage(map[string]interface{}{"post_type": "meta_event", "seq": i}); err != nil {
			t.Fatalf("SendMessage(%d) 失败: %v", i, err)
		}
	}
	waitFor(t, 5*time.Second, func() bool {
		client.mu.Lock()
		defer client.mu.Unlock()
		return len(client.pending) == pendingLimit && client.stats.Dropped == 10
	}, "待重发缓冲应封顶 1024 并丢最旧 10 条")

	close(gate)
	waitFor(t, 3*time.Second, func() bool { return client.State() == StateConnected }, "重连后应 connected")
	_ = srv.nextConn(t, 2*time.Second)

	for i := 10; i < total; i++ {
		raw := srv.nextFrame(t, 5*time.Second, func(b []byte) bool {
			var m map[string]interface{}
			if json.Unmarshal(b, &m) != nil {
				return false
			}
			_, hasSeq := m["seq"]
			return hasSeq
		})
		var m struct {
			Seq int `json:"seq"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("补发帧不是合法 JSON: %v (%s)", err, raw)
		}
		if m.Seq != i {
			t.Fatalf("补发顺序错误: got seq %d, want %d", m.Seq, i)
		}
	}
}

// TestCloseIdempotentNoGoroutineLeak Close 幂等、状态 closed、注销 Default、Goroutine 回到基线。
func TestCloseIdempotentNoGoroutineLeak(t *testing.T) {
	srv := newWSTestServer(t)
	baseline := runtime.NumGoroutine()

	client, err := NewWebSocketClient(srv.URL, 13, nil, nil, 0)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	id := client.SessionView().ID
	if !defaultHas(id) {
		t.Fatal("New 后应注册到 Default 管理器")
	}
	_ = srv.nextConn(t, 2*time.Second)
	if err := client.SendMessage(map[string]interface{}{"post_type": "meta_event"}); err != nil {
		t.Fatalf("SendMessage 失败: %v", err)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("首次 Close 失败: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等返回 nil: %v", err)
	}

	info := client.SessionView()
	if info.State != StateClosed || info.Connected || info.Reconnecting {
		t.Fatalf("Close 后会话快照异常: %+v", info)
	}
	if err := client.SendMessage(map[string]interface{}{"post_type": "meta_event"}); !errors.Is(err, errWebSocketClosed) {
		t.Fatalf("关闭后 SendMessage = %v, want errWebSocketClosed", err)
	}
	if err := client.ReconnectNow(); !errors.Is(err, errWebSocketClosed) {
		t.Fatalf("关闭后 ReconnectNow = %v, want errWebSocketClosed", err)
	}
	if defaultHas(id) {
		t.Fatal("Close 后应从 Default 管理器注销")
	}

	waitFor(t, 5*time.Second, func() bool { return runtime.NumGoroutine() <= baseline }, "Close 后 Goroutine 应回到基线")
}

// TestSendMessageQueueFullReturnsErrSendQueueFull 写队列满时非阻塞返回 ErrSendQueueFull 并计 Dropped。
func TestSendMessageQueueFullReturnsErrSendQueueFull(t *testing.T) {
	client := &WebSocketClient{
		writeCh: make(chan writeRequest, 1),
		closeCh: make(chan struct{}),
	}
	if err := client.SendMessage(map[string]interface{}{"a": 1}); err != nil {
		t.Fatalf("首条 SendMessage 应成功入队: %v", err)
	}
	if err := client.SendMessage(map[string]interface{}{"a": 2}); !errors.Is(err, ErrSendQueueFull) {
		t.Fatalf("队列满时 SendMessage = %v, want ErrSendQueueFull", err)
	}
	if got := client.Stats().Dropped; got != 1 {
		t.Fatalf("Dropped = %d, want 1", got)
	}
}
