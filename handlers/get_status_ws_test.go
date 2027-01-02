package handlers

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
)

type statusFakeSession struct {
	info wsclient.SessionInfo
}

func (s *statusFakeSession) SessionView() wsclient.SessionInfo { return s.info }
func (s *statusFakeSession) Close() error                      { return nil }

type statusFakeClient struct {
	sent map[string]interface{}
}

func (c *statusFakeClient) SendMessage(message map[string]interface{}) error {
	c.sent = message
	return nil
}

func callGetStatus(t *testing.T) Statistics {
	t.Helper()
	client := &statusFakeClient{}
	out, err := GetStatus(client, nil, nil, callapi.ActionMessage{Action: "get_status", Echo: "e1"})
	if err != nil {
		t.Fatalf("GetStatus err: %v", err)
	}
	if client.sent == nil {
		t.Fatal("GetStatus 未向 client 回执")
	}
	var resp GetStatusResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("解析 GetStatus 响应失败: %v (out=%s)", err, out)
	}
	return resp.Data.Stat
}

func registerStatusSession(t *testing.T, info wsclient.SessionInfo) {
	t.Helper()
	s := &statusFakeSession{info: info}
	wsclient.Default.Register(s)
	t.Cleanup(func() { wsclient.Default.Unregister(s) })
}

func TestGetStatusAggregatesWSSessionStats(t *testing.T) {
	// 无会话时包/连接统计保持 0
	stat := callGetStatus(t)
	if stat.PacketReceived != 0 || stat.PacketSent != 0 || stat.PacketLost != 0 || stat.DisconnectTimes != 0 || stat.LostTimes != 0 {
		t.Fatalf("无会话时包/连接统计应为 0, got %+v", stat)
	}

	registerStatusSession(t, wsclient.SessionInfo{
		ID:    "rws-status-a",
		Stats: wsclient.Stats{Sent: 10, Received: 20, SendFailures: 3, Dropped: 4, ReconnectAttempts: 5},
	})
	registerStatusSession(t, wsclient.SessionInfo{
		ID:    "rws-status-b",
		Stats: wsclient.Stats{Sent: 1, Received: 2, SendFailures: 1, Dropped: 2, ReconnectAttempts: 3},
	})

	stat = callGetStatus(t)
	if stat.PacketReceived != 22 {
		t.Errorf("PacketReceived = %d, want 22", stat.PacketReceived)
	}
	if stat.PacketSent != 11 {
		t.Errorf("PacketSent = %d, want 11", stat.PacketSent)
	}
	if stat.PacketLost != 10 {
		t.Errorf("PacketLost = %d, want 10 (Dropped+SendFailures)", stat.PacketLost)
	}
	if stat.DisconnectTimes != 8 {
		t.Errorf("DisconnectTimes = %d, want 8 (ReconnectAttempts)", stat.DisconnectTimes)
	}
	if stat.LostTimes != 4 {
		t.Errorf("LostTimes = %d, want 4 (SendFailures)", stat.LostTimes)
	}
}

func TestGetStatusClampsUint32Stats(t *testing.T) {
	registerStatusSession(t, wsclient.SessionInfo{
		ID:    "rws-status-overflow",
		Stats: wsclient.Stats{Dropped: math.MaxUint32 + 5, SendFailures: 7, ReconnectAttempts: math.MaxUint32 + 1},
	})

	stat := callGetStatus(t)
	if stat.PacketLost != math.MaxUint32 {
		t.Errorf("PacketLost = %d, want 饱和值 %d", stat.PacketLost, uint32(math.MaxUint32))
	}
	if stat.DisconnectTimes != math.MaxUint32 {
		t.Errorf("DisconnectTimes = %d, want 饱和值 %d", stat.DisconnectTimes, uint32(math.MaxUint32))
	}
	if stat.LostTimes != 7 {
		t.Errorf("LostTimes = %d, want 7", stat.LostTimes)
	}
}
