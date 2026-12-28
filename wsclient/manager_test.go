package wsclient

// Manager 回归网：Register/List/Disconnect/Reconnect/Unregister/CloseAll
// 与 ErrSessionNotFound / ErrNotReconnectable；并校验真实反向客户端接入 Manager 的路径。

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// findSession 在 List 快照里按 ID 查会话（Manager 不暴露单条 Get）。
func findSession(m *Manager, id string) (SessionInfo, bool) {
	for _, info := range m.List() {
		if info.ID == id {
			return info, true
		}
	}
	return SessionInfo{}, false
}

type fakeManagedSession struct {
	info         SessionInfo
	closed       atomic.Bool
	disconnected atomic.Bool
	reconnected  atomic.Bool
}

func (f *fakeManagedSession) SessionView() SessionInfo { return f.info }
func (f *fakeManagedSession) Close() error             { f.closed.Store(true); return nil }

// fakeReconnectableSession 模拟反向 WS：支持 Disconnect / ReconnectNow
type fakeReconnectableSession struct {
	*fakeManagedSession
}

func (f *fakeReconnectableSession) Disconnect() error   { f.disconnected.Store(true); return nil }
func (f *fakeReconnectableSession) ReconnectNow() error { f.reconnected.Store(true); return nil }

func TestManagerLifecycle(t *testing.T) {
	m := NewManager()

	reverse := &fakeReconnectableSession{fakeManagedSession: &fakeManagedSession{info: SessionInfo{
		ID: "rws-b", Kind: "reverse_ws", State: StateConnected, Connected: true,
	}}}
	forward := &fakeManagedSession{info: SessionInfo{
		ID: "fws-a", Kind: "forward_ws", State: StateConnected, Connected: true,
	}}

	m.Register(reverse)
	m.Register(forward)
	m.Register(nil)
	m.Register(&fakeManagedSession{info: SessionInfo{}}) // 空 ID 忽略

	list := m.List()
	if len(list) != 2 || list[0].ID != "fws-a" || list[1].ID != "rws-b" {
		t.Fatalf("List = %+v, want 按 ID 排序 [fws-a rws-b]", list)
	}
	if got, ok := findSession(m, "rws-b"); !ok || got.ID != "rws-b" || got.Kind != "reverse_ws" {
		t.Fatalf("List 中 rws-b = %+v, %v", got, ok)
	}
	if _, ok := findSession(m, "missing"); ok {
		t.Fatal("missing 不应命中")
	}

	if err := m.Disconnect("missing"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("Disconnect(missing) = %v, want ErrSessionNotFound", err)
	}
	if err := m.Reconnect("missing"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("Reconnect(missing) = %v, want ErrSessionNotFound", err)
	}

	// 反向：Disconnect 走 Disconnect（暂停自动重连），Reconnect 走 ReconnectNow
	if err := m.Disconnect("rws-b"); err != nil {
		t.Fatalf("Disconnect(rws-b) 失败: %v", err)
	}
	if !reverse.disconnected.Load() || reverse.closed.Load() {
		t.Fatal("反向会话 Disconnect 应走 Disconnect 而非 Close")
	}
	if err := m.Reconnect("rws-b"); err != nil {
		t.Fatalf("Reconnect(rws-b) 失败: %v", err)
	}
	if !reverse.reconnected.Load() {
		t.Fatal("反向会话 Reconnect 应走 ReconnectNow")
	}

	// 正向：Disconnect 走 Close，Reconnect 不支持
	if err := m.Disconnect("fws-a"); err != nil {
		t.Fatalf("Disconnect(fws-a) 失败: %v", err)
	}
	if !forward.closed.Load() {
		t.Fatal("正向会话 Disconnect 应走 Close")
	}
	if err := m.Reconnect("fws-a"); !errors.Is(err, ErrNotReconnectable) {
		t.Fatalf("Reconnect(fws-a) = %v, want ErrNotReconnectable", err)
	}

	m.Unregister(reverse)
	if _, ok := findSession(m, "rws-b"); ok {
		t.Fatal("Unregister 后不应再查到")
	}
	m.Unregister(&fakeManagedSession{info: SessionInfo{ID: "never-existed"}}) // 不存在时不做任何事
	m.Unregister(nil)                                                         // nil 安全

	// 同 ID 新会话注册后，旧实例 Unregister 不得误删新会话
	oldID := &fakeManagedSession{info: SessionInfo{ID: "rws-dup", Kind: "reverse_ws"}}
	newID := &fakeManagedSession{info: SessionInfo{ID: "rws-dup", Kind: "reverse_ws"}}
	m.Register(oldID)
	m.Register(newID)
	m.Unregister(oldID)
	if got, ok := m.session("rws-dup"); !ok || got != ManagedSession(newID) {
		t.Fatal("旧实例 Unregister 不应删除同 ID 新会话")
	}
	m.Unregister(newID)
	if _, ok := findSession(m, "rws-dup"); ok {
		t.Fatal("新实例 Unregister 后应删除")
	}

	extra := &fakeManagedSession{info: SessionInfo{ID: "fws-z"}}
	m.Register(extra)
	m.CloseAll()
	if !extra.closed.Load() {
		t.Fatal("CloseAll 应关闭剩余会话")
	}
	if len(m.List()) != 0 {
		t.Fatalf("CloseAll 后列表应为空: %+v", m.List())
	}
}

// TestManagerWithRealReverseClient 真实 WebSocketClient 接入 Manager：Disconnect 暂停、Reconnect 恢复。
func TestManagerWithRealReverseClient(t *testing.T) {
	srv := newWSTestServer(t)
	client, err := NewWebSocketClient(srv.URL, 21, nil, nil, 2)
	if err != nil {
		t.Fatalf("连接本地 WS 失败: %v", err)
	}
	m := NewManager()
	m.Register(client)
	t.Cleanup(func() {
		m.Unregister(client)
		_ = client.Close()
	})
	_ = srv.nextConn(t, 2*time.Second)

	id := client.SessionView().ID
	if err := m.Disconnect(id); err != nil {
		t.Fatalf("Manager.Disconnect 失败: %v", err)
	}
	if got := client.State(); got != StateDisconnected {
		t.Fatalf("Manager.Disconnect 后 State = %q, want disconnected", got)
	}
	if err := m.Reconnect(id); err != nil {
		t.Fatalf("Manager.Reconnect 失败: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return client.State() == StateConnected }, "Manager.Reconnect 后应 connected")
}
