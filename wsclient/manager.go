package wsclient

import (
	"errors"
	"sort"
	"sync"
)

// ManagedSession 是可被 Manager 管理的会话（反向 WS / 正向 WS 客户端均实现）
type ManagedSession interface {
	SessionView() SessionInfo
	Close() error
}

var (
	// ErrSessionNotFound 表示指定 ID 的会话不存在
	ErrSessionNotFound = errors.New("session not found")
	// ErrNotReconnectable 表示该会话不支持手动重连（如正向 WS）
	ErrNotReconnectable = errors.New("session not reconnectable")
	// ErrSendQueueFull 表示写队列已满，消息被丢弃并计入 Dropped
	ErrSendQueueFull = errors.New("websocket send queue full")
)

// Manager 维护全部受管 WS 会话的注册表，供 WebUI 会话管理与手动断开/重连使用
type Manager struct {
	mu       sync.RWMutex
	sessions map[string]ManagedSession
}

// NewManager 创建一个空的会话管理器
func NewManager() *Manager {
	return &Manager{sessions: make(map[string]ManagedSession)}
}

// Default 是进程级默认会话管理器；反向/正向 WS 连接建立后自动注册于此
var Default = NewManager()

// Register 注册会话（同 ID 覆盖）
func (m *Manager) Register(s ManagedSession) {
	if s == nil {
		return
	}
	id := s.SessionView().ID
	if id == "" {
		return
	}
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
}

// Unregister 移除指定会话实例：仅当注册表中仍是同一实例时才删除。
// 同 ID 新会话（同 URL 重连 / 同地址重连正向 WS）已 Register 后，旧会话的 Close
// 不得把新会话从注册表里删掉。
func (m *Manager) Unregister(s ManagedSession) {
	if s == nil {
		return
	}
	id := s.SessionView().ID
	m.mu.Lock()
	if cur, ok := m.sessions[id]; ok && cur == s {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
}

// List 返回按 ID 稳定排序的会话快照
func (m *Manager) List() []SessionInfo {
	m.mu.RLock()
	sessions := make([]ManagedSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.RUnlock()

	out := make([]SessionInfo, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.SessionView())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) session(id string) (ManagedSession, bool) {
	m.mu.RLock()
	s, ok := m.sessions[id]
	m.mu.RUnlock()
	return s, ok
}

// Disconnect 断开会话：反向 WS 走 Disconnect（暂停自动重连），正向 WS 走 Close
func (m *Manager) Disconnect(id string) error {
	s, ok := m.session(id)
	if !ok {
		return ErrSessionNotFound
	}
	if d, ok := s.(interface{ Disconnect() error }); ok {
		return d.Disconnect()
	}
	return s.Close()
}

// Reconnect 手动恢复会话：反向 WS 走 ReconnectNow；不支持重连的会话返回 ErrNotReconnectable
func (m *Manager) Reconnect(id string) error {
	s, ok := m.session(id)
	if !ok {
		return ErrSessionNotFound
	}
	r, ok := s.(interface{ ReconnectNow() error })
	if !ok {
		return ErrNotReconnectable
	}
	return r.ReconnectNow()
}

// CloseAll 关闭并移除全部会话
func (m *Manager) CloseAll() {
	m.mu.Lock()
	sessions := make([]ManagedSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.sessions = make(map[string]ManagedSession)
	m.mu.Unlock()

	for _, s := range sessions {
		_ = s.Close()
	}
}
