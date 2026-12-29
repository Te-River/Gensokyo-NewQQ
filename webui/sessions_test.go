package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/template"
	"github.com/tencent-connect/botgo/openapi"
)

// sessions_test.go — webui 设备/会话端点契约测试（架构契约 §3/§8）。
//
// 注意：sessionProvider 与 config.instance 都是包级全局，本文件内测试按声明顺序
// 串行执行（禁用 t.Parallel），依赖 nil-config 先行、加载配置的链式测试殿后。

// fakeProvider 是 SessionProvider 的测试替身：Kill 语义贴近真实——
// 命中即移除（再次 Kill 同一 id 返回 false），并记录每次调用以断言「Close 恰一次」。
type fakeProvider struct {
	mu           sync.Mutex
	sessions     []SessionView
	known        map[string]bool
	kills        []string
	reconnects   []string
	reconnectErr error
	panicOn      string // 非空时 Sessions/Kill/Reconnect 对该方法名 panic
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{
		known: map[string]bool{
			"rws-0123456789abcdef": true,
			"rws-fedcba9876543210": true,
			"fws-abcdef0123456789": true,
		},
	}
}

// seed 铺 2 条反向 + 1 条正向会话（契约 §3.1 sessions 形状）。
func (f *fakeProvider) seed() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = []SessionView{
		{ID: "rws-0123456789abcdef", Kind: "reverse_ws", Endpoint: "ws://127.0.0.1:8080/?token=***", BotID: 123456, Connected: true, Reconnecting: false,
			State: "connected", LastError: "",
			Stats: SessionStats{Sent: 10, Received: 20, SendFailures: 1, Dropped: 2, ReconnectAttempts: 3,
				LastMessageAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}},
		{ID: "rws-fedcba9876543210", Kind: "reverse_ws", Endpoint: "wss://example.org/ws", BotID: 789, Connected: false, Reconnecting: true, State: "reconnecting"},
		{ID: "fws-abcdef0123456789", Kind: "forward_ws", RemoteAddr: "1.2.3.4:5678", Connected: true, State: "connected"},
	}
}

func (f *fakeProvider) Sessions() []SessionView {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicOn == "Sessions" {
		panic("boom-sessions")
	}
	out := make([]SessionView, len(f.sessions))
	copy(out, f.sessions)
	return out
}

func (f *fakeProvider) Kill(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicOn == "Kill" {
		panic("boom-kill")
	}
	f.kills = append(f.kills, id)
	if !f.known[id] {
		return false
	}
	delete(f.known, id)
	kept := f.sessions[:0]
	for _, s := range f.sessions {
		if s.ID != id {
			kept = append(kept, s)
		}
	}
	f.sessions = kept
	return true
}

func (f *fakeProvider) Reconnect(id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicOn == "Reconnect" {
		panic("boom-reconnect")
	}
	f.reconnects = append(f.reconnects, id)
	if !f.known[id] {
		return false, nil
	}
	return true, f.reconnectErr
}

func (f *fakeProvider) killCalls(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.kills {
		if k == id {
			n++
		}
	}
	return n
}

func (f *fakeProvider) reconnectCalls(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reconnects {
		if r == id {
			n++
		}
	}
	return n
}

type panickingProvider struct{}

func (panickingProvider) Sessions() []SessionView        { panic("boom") }
func (panickingProvider) Kill(string) bool               { panic("boom") }
func (panickingProvider) Reconnect(string) (bool, error) { panic("boom") }

// testCtx 构造一个只写响应的 gin 上下文，用于直接测 handler（绕开鉴权中间件）。
func testCtx() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/webui/api/x", nil)
	return c, w
}

// flush 模拟 gin engine 请求收尾时的 WriteHeaderNow：gin v1.9.1 的 c.Status(204)
// 只记入内存状态码（response_writer.go），无 body 时不会自动刷给底层 writer，
// 直接调 handler 的单元测试必须显式 flush 才能观察到真实状态码。
func flush(c *gin.Context) { c.Writer.WriteHeaderNow() }

func decodeJSON(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (body=%s)", err, body)
	}
	return m
}

// TestHandleDevicesRequestShape — devices 形状契约：单设备、字段齐备、类型正确、
// platform 固定；config 未加载（nil instance）时取零值默认。
func TestHandleDevicesRequestShape(t *testing.T) {
	c, w := testCtx()
	HandleDevicesRequest(c)
	flush(c)

	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200", w.Code)
	}
	m := decodeJSON(t, w.Body.Bytes())
	devices, ok := m["devices"].([]interface{})
	if !ok || len(devices) != 1 {
		t.Fatalf("devices 应为长度 1 的数组, got %v", m["devices"])
	}
	d, _ := devices[0].(map[string]interface{})

	for _, key := range []string{"uin", "appid", "bot_id", "use_uin", "platform", "version", "connections"} {
		if _, ok := d[key]; !ok {
			t.Errorf("devices[0] 缺少字段 %q", key)
		}
	}
	if d["platform"] != "qq-official-bot" {
		t.Errorf("platform = %v, 期望 qq-official-bot", d["platform"])
	}
	if _, ok := d["uin"].(float64); !ok {
		t.Errorf("uin 应为数字, got %T", d["uin"])
	}
	if _, ok := d["appid"].(string); !ok {
		t.Errorf("appid 应为字符串, got %T", d["appid"])
	}
	if _, ok := d["version"].(string); !ok {
		t.Errorf("version 应为字符串, got %T", d["version"])
	}

	conns, ok := d["connections"].(map[string]interface{})
	if !ok {
		t.Fatalf("connections 应为对象, got %T", d["connections"])
	}
	rws, ok := conns["reverse_ws"].(map[string]interface{})
	if !ok || rws["enabled"] != false || rws["count"] != float64(0) {
		t.Errorf("nil config 下 reverse_ws 应为 {enabled:false,count:0}, got %v", conns["reverse_ws"])
	}
	for _, key := range []string{"forward_ws", "http_api"} {
		sub, ok := conns[key].(map[string]interface{})
		if !ok {
			t.Errorf("connections.%s 应为对象, got %T", key, conns[key])
			continue
		}
		if sub["enabled"] != false {
			t.Errorf("nil config 下 connections.%s.enabled 应为 false, got %v", key, sub["enabled"])
		}
	}
	// nil config 时 GetFrpPort 兜底返回 "0"（config.go:1397-1400），
	// 故 webui.enabled = !GetDisableWebui()(false) && "0"=="0" = true
	if wbu := conns["webui"].(map[string]interface{}); wbu["enabled"] != true {
		t.Errorf("nil config 下 connections.webui.enabled 应为 true（GetFrpPort nil 兜底 \"0\"）, got %v", wbu["enabled"])
	}
}

// TestHandleSessionsRequestShapes — 表驱动：nil provider / 空列表 / 2 reverse+1 forward /
// panic 兜底，逐案核对契约 §3.1 的 JSON 形状（reverse 与 forward 字段集不同）。
func TestHandleSessionsRequestShapes(t *testing.T) {
	tests := []struct {
		name     string
		provider SessionProvider
		wantCode int
		check    func(t *testing.T, m map[string]interface{})
	}{
		{
			name:     "nil provider → 500 统一错误体",
			provider: nil,
			wantCode: http.StatusInternalServerError,
			check: func(t *testing.T, m map[string]interface{}) {
				if m["code"] != float64(500) || m["message"] != "session provider not available" {
					t.Errorf("错误体 = %v, 期望 {code:500,message:session provider not available}", m)
				}
			},
		},
		{
			name:     "provider panic → 500 兜底",
			provider: panickingProvider{},
			wantCode: http.StatusInternalServerError,
			check: func(t *testing.T, m map[string]interface{}) {
				if m["code"] != float64(500) || m["message"] != "internal server error" {
					t.Errorf("错误体 = %v, 期望 {code:500,message:internal server error}", m)
				}
			},
		},
		{
			name:     "空会话 → {\"sessions\":[]} 而非 null",
			provider: newFakeProvider(),
			wantCode: http.StatusOK,
			check: func(t *testing.T, m map[string]interface{}) {
				sessions, ok := m["sessions"].([]interface{})
				if !ok {
					t.Fatalf("sessions 应为数组（空时不得为 null）, got %T", m["sessions"])
				}
				if len(sessions) != 0 {
					t.Errorf("空 provider 应返回 0 条会话, got %d", len(sessions))
				}
			},
		},
		{
			name: "2 reverse + 1 forward → 字段集按 kind 区分",
			provider: func() SessionProvider {
				f := newFakeProvider()
				f.seed()
				return f
			}(),
			wantCode: http.StatusOK,
			check: func(t *testing.T, m map[string]interface{}) {
				sessions, ok := m["sessions"].([]interface{})
				if !ok || len(sessions) != 3 {
					t.Fatalf("sessions 应为 3 条, got %v", m["sessions"])
				}
				s0, _ := sessions[0].(map[string]interface{})
				s1, _ := sessions[1].(map[string]interface{})
				s2, _ := sessions[2].(map[string]interface{})

				// reverse：id/kind/endpoint/bot_id/connected/reconnecting，不得混入正向字段
				for _, s := range []map[string]interface{}{s0, s1} {
					if s["kind"] != "reverse_ws" {
						t.Errorf("kind = %v, 期望 reverse_ws", s["kind"])
					}
					for _, key := range []string{"id", "endpoint", "bot_id", "connected", "reconnecting"} {
						if _, ok := s[key]; !ok {
							t.Errorf("reverse 会话缺少字段 %q", key)
						}
					}
					for _, bad := range []string{"remote_addr"} {
						if _, ok := s[bad]; ok {
							t.Errorf("reverse 会话不应含 %q", bad)
						}
					}
				}
				if s0["id"] != "rws-0123456789abcdef" || s0["connected"] != true || s0["reconnecting"] != false {
					t.Errorf("reverse[0] = %v", s0)
				}
				if s1["connected"] != false || s1["reconnecting"] != true {
					t.Errorf("reverse[1] connected/reconnecting = %v/%v", s1["connected"], s1["reconnecting"])
				}

				// 新字段：state / last_error / stats（reverse 与 forward 均有）
				if s0["state"] != "connected" || s0["last_error"] != "" {
					t.Errorf("reverse[0] state/last_error = %v/%v", s0["state"], s0["last_error"])
				}
				if s1["state"] != "reconnecting" || s1["last_error"] != "" {
					t.Errorf("reverse[1] state/last_error = %v/%v", s1["state"], s1["last_error"])
				}
				st0, ok := s0["stats"].(map[string]interface{})
				if !ok {
					t.Fatalf("reverse[0] stats 应为对象, got %T", s0["stats"])
				}
				for key, want := range map[string]float64{
					"sent": 10, "received": 20, "send_failures": 1, "dropped": 2, "reconnect_attempts": 3,
				} {
					if st0[key] != want {
						t.Errorf("reverse[0] stats.%s = %v, 期望 %v", key, st0[key], want)
					}
				}
				if st0["last_message_at"] != "2026-01-02T03:04:05Z" {
					t.Errorf("reverse[0] stats.last_message_at = %v, 期望 RFC3339 2026-01-02T03:04:05Z", st0["last_message_at"])
				}
				st1, ok := s1["stats"].(map[string]interface{})
				if !ok {
					t.Fatalf("reverse[1] stats 应为对象, got %T", s1["stats"])
				}
				if st1["sent"] != float64(0) || st1["reconnect_attempts"] != float64(0) {
					t.Errorf("reverse[1] stats 零值 = %v", st1)
				}
				if _, has := st1["last_message_at"]; has {
					t.Errorf("零值 LastMessageAt 不应输出 last_message_at: %v", st1)
				}

				// forward：id/kind/remote_addr/connected，不得混入反向字段
				if s2["kind"] != "forward_ws" || s2["id"] != "fws-abcdef0123456789" ||
					s2["remote_addr"] != "1.2.3.4:5678" || s2["connected"] != true {
					t.Errorf("forward 会话 = %v", s2)
				}
				for _, bad := range []string{"endpoint", "bot_id", "reconnecting"} {
					if _, ok := s2[bad]; ok {
						t.Errorf("forward 会话不应含 %q", bad)
					}
				}
				for _, key := range []string{"state", "last_error", "stats"} {
					if _, ok := s2[key]; !ok {
						t.Errorf("forward 会话缺少字段 %q", key)
					}
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetSessionProvider(tt.provider)
			t.Cleanup(func() { SetSessionProvider(nil) })
			c, w := testCtx()
			HandleSessionsRequest(c)
			flush(c)
			if w.Code != tt.wantCode {
				t.Fatalf("状态码 = %d, 期望 %d (body=%s)", w.Code, tt.wantCode, w.Body.String())
			}
			m := decodeJSON(t, w.Body.Bytes())
			tt.check(t, m)
		})
	}
}

// TestHandleSessionDelete — 表驱动：已知 id → 204 空体 + Kill 恰一次；
// 重复删除 → 404 {"code":404,"message":"session not found"}；nil provider / panic → 500。
func TestHandleSessionDelete(t *testing.T) {
	tests := []struct {
		name     string
		provider SessionProvider
		id       string
		wantCode int
		wantBody string // "" = 期望空体
		wantMsg  string
		check    func(t *testing.T, f *fakeProvider)
	}{
		{
			name: "已知反向 id → 204 空体且 Close 恰一次",
			provider: func() SessionProvider {
				f := newFakeProvider()
				f.seed()
				return f
			}(),
			id:       "rws-0123456789abcdef",
			wantCode: http.StatusNoContent,
			check: func(t *testing.T, f *fakeProvider) {
				if n := f.killCalls("rws-0123456789abcdef"); n != 1 {
					t.Errorf("Kill 调用次数 = %d, 期望恰 1 次", n)
				}
			},
		},
		{
			name: "已知正向 id → 204 空体",
			provider: func() SessionProvider {
				f := newFakeProvider()
				f.seed()
				return f
			}(),
			id:       "fws-abcdef0123456789",
			wantCode: http.StatusNoContent,
			check: func(t *testing.T, f *fakeProvider) {
				if n := f.killCalls("fws-abcdef0123456789"); n != 1 {
					t.Errorf("Kill 调用次数 = %d, 期望恰 1 次", n)
				}
			},
		},
		{
			name:     "未知 id → 404 统一错误体",
			provider: newFakeProvider(),
			id:       "rws-ffffffffffffffff",
			wantCode: http.StatusNotFound,
			wantMsg:  "session not found",
		},
		{
			name:     "nil provider → 500",
			provider: nil,
			id:       "rws-0123456789abcdef",
			wantCode: http.StatusInternalServerError,
			wantMsg:  "session provider not available",
		},
		{
			name:     "Kill panic → 500 兜底",
			provider: panickingProvider{},
			id:       "anything",
			wantCode: http.StatusInternalServerError,
			wantMsg:  "internal server error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetSessionProvider(tt.provider)
			t.Cleanup(func() { SetSessionProvider(nil) })
			c, w := testCtx()
			HandleSessionDelete(c, tt.id)
			flush(c)

			if w.Code != tt.wantCode {
				t.Fatalf("状态码 = %d, 期望 %d (body=%s)", w.Code, tt.wantCode, w.Body.String())
			}
			if tt.wantCode == http.StatusNoContent {
				if w.Body.Len() != 0 {
					t.Errorf("204 应为空体, got %q", w.Body.String())
				}
				if f, ok := tt.provider.(*fakeProvider); ok && tt.check != nil {
					tt.check(t, f)
				}
				return
			}
			m := decodeJSON(t, w.Body.Bytes())
			if m["code"] != float64(tt.wantCode) || m["message"] != tt.wantMsg {
				t.Errorf("错误体 = %v, 期望 {code:%d,message:%s}", m, tt.wantCode, tt.wantMsg)
			}
		})
	}
}

// TestDeleteTwiceThenGone — 同一 id 连续删除两次：第一次 204，第二次 404
// （与真实 provider「断开后列表移除」语义一致，覆盖 API 冒烟的再删路径）。
func TestDeleteTwiceThenGone(t *testing.T) {
	f := newFakeProvider()
	f.seed()
	SetSessionProvider(f)
	t.Cleanup(func() { SetSessionProvider(nil) })

	id := "rws-fedcba9876543210"
	c1, w1 := testCtx()
	HandleSessionDelete(c1, id)
	flush(c1)
	if w1.Code != http.StatusNoContent {
		t.Fatalf("首次删除 = %d, 期望 204", w1.Code)
	}
	c2, w2 := testCtx()
	HandleSessionDelete(c2, id)
	flush(c2)
	if w2.Code != http.StatusNotFound {
		t.Fatalf("再次删除 = %d, 期望 404", w2.Code)
	}
	m := decodeJSON(t, w2.Body.Bytes())
	if m["code"] != float64(404) || m["message"] != "session not found" {
		t.Errorf("再删错误体 = %v", m)
	}
	if n := f.killCalls(id); n != 2 {
		t.Errorf("Kill 共调用 %d 次, 期望 2 次（各一次）", n)
	}
}

// TestHandleSessionReconnect — 表驱动：已知 id → 200 {"code":0,"message":"reconnecting"}；
// provider 返回错误 → 400；未知 id → 404；nil provider / panic → 500。
func TestHandleSessionReconnect(t *testing.T) {
	tests := []struct {
		name      string
		provider  SessionProvider
		id        string
		wantCode  int
		wantMsg   string
		wantCalls int
	}{
		{
			name:      "已知反向 id → 200 reconnecting 且 Reconnect 恰一次",
			provider:  newFakeProvider(),
			id:        "rws-fedcba9876543210",
			wantCode:  http.StatusOK,
			wantMsg:   "reconnecting",
			wantCalls: 1,
		},
		{
			name: "provider 返回错误 → 400",
			provider: func() SessionProvider {
				f := newFakeProvider()
				f.reconnectErr = errors.New("dial failed")
				return f
			}(),
			id:        "rws-fedcba9876543210",
			wantCode:  http.StatusBadRequest,
			wantMsg:   "session cannot be reconnected",
			wantCalls: 1,
		},
		{
			name:      "未知 id → 404 统一错误体",
			provider:  newFakeProvider(),
			id:        "rws-ffffffffffffffff",
			wantCode:  http.StatusNotFound,
			wantMsg:   "session not found",
			wantCalls: 1,
		},
		{
			name:     "nil provider → 500",
			provider: nil,
			id:       "rws-fedcba9876543210",
			wantCode: http.StatusInternalServerError,
			wantMsg:  "session provider not available",
		},
		{
			name:     "Reconnect panic → 500 兜底",
			provider: panickingProvider{},
			id:       "anything",
			wantCode: http.StatusInternalServerError,
			wantMsg:  "internal server error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetSessionProvider(tt.provider)
			t.Cleanup(func() { SetSessionProvider(nil) })
			c, w := testCtx()
			HandleSessionReconnect(c, tt.id)
			flush(c)

			if w.Code != tt.wantCode {
				t.Fatalf("状态码 = %d, 期望 %d (body=%s)", w.Code, tt.wantCode, w.Body.String())
			}
			m := decodeJSON(t, w.Body.Bytes())
			if tt.wantCode == http.StatusOK {
				if m["code"] != float64(0) || m["message"] != tt.wantMsg {
					t.Errorf("200 体 = %v, 期望 {code:0,message:%s}", m, tt.wantMsg)
				}
			} else if m["code"] != float64(tt.wantCode) || m["message"] != tt.wantMsg {
				t.Errorf("错误体 = %v, 期望 {code:%d,message:%s}", m, tt.wantCode, tt.wantMsg)
			}
			if f, ok := tt.provider.(*fakeProvider); ok && tt.wantCalls > 0 {
				if n := f.reconnectCalls(tt.id); n != tt.wantCalls {
					t.Errorf("Reconnect 调用 %d 次, 期望 %d 次", n, tt.wantCalls)
				}
			}
		})
	}
}

// TestFullApiChain — 全链路冒烟（§8）：临时目录起 cookie.db + 加载临时配置，
// 经完整 gin 路由（与 main.go 同构）走 login→cookie→devices→sessions→DELETE→204→再删→404，
// 外加 PATCH config 合法 200 / 非法 400 且文件未变。
func TestFullApiChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	InitializeDB()
	t.Cleanup(CloseDB)

	const (
		username = "tester"
		password = "S3cret-pass"
	)
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	// 以完整模板做底再改关键行：ensureConfigComplete 对缺字段的配置会追加字段并触发
	// RestartApplication()（os.Exit，config.go:403 → sys/restart_windows.go:44），
	// 测试进程必须用模板级完整的配置避开这条既有路径。
	cfg := template.ConfigTemplate
	for _, r := range []struct{ old, replacement string }{
		{`ws_address: ["ws://<YOUR_WS_ADDRESS>:<YOUR_WS_PORT>"]`, "ws_address: []"},
		{"app_id: 12345", "app_id: 987654"},
		{`server_user_name: ""`, `server_user_name: "tester"`},
		{`server_user_password: ""`, `server_user_password: "S3cret-pass"`},
		{"enable_ws_server: true", "enable_ws_server: false"},
	} {
		if !strings.Contains(cfg, r.old) {
			t.Fatalf("模板锚点缺失，模板已变？%q", r.old)
		}
		cfg = strings.Replace(cfg, r.old, r.replacement, 1)
	}
	if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadConfig(cfgPath, false); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	SetConfigPath(cfgPath)
	t.Cleanup(func() { SetConfigPath("config.yml") })

	f := newFakeProvider()
	f.seed()
	SetSessionProvider(f)
	t.Cleanup(func() { SetSessionProvider(nil) })

	r := gin.New()
	g := r.Group("/webui")
	apiV2Stub := func() openapi.OpenAPI { return nil }
	g.GET("/*filepath", CombinedMiddleware(apiV2Stub))
	g.POST("/*filepath", CombinedMiddleware(apiV2Stub))
	g.DELETE("/*filepath", CombinedMiddleware(apiV2Stub))
	g.PATCH("/*filepath", CombinedMiddleware(apiV2Stub))
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	do := func(method, path string, body []byte) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		// 非幂等请求附带 csrf_token cookie 对应的 X-CSRF-Token 头（CSRF 防护）
		if method != http.MethodGet {
			u, _ := url.Parse(srv.URL)
			for _, ck := range jar.Cookies(u) {
				if ck.Name == "csrf_token" {
					req.Header.Set("X-CSRF-Token", ck.Value)
				}
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	// 1. 错密码 → 401 {isLoggedIn:false}
	resp := do(http.MethodPost, "/webui/api/login", []byte(`{"username":"`+username+`","password":"wrong"}`))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错密码登录 = %d, 期望 401", resp.StatusCode)
	}
	if m := decodeJSON(t, readAll(t, resp.Body)); m["isLoggedIn"] != false {
		t.Errorf("错密码响应 = %v, 期望 isLoggedIn:false", m)
	}

	// 2. 正确凭据 → 200 + login_cookie
	resp = do(http.MethodPost, "/webui/api/login", []byte(`{"username":"`+username+`","password":"`+password+`"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("正确登录 = %d, 期望 200", resp.StatusCode)
	}
	var cookieVal string
	for _, ck := range resp.Cookies() {
		if ck.Name == "login_cookie" {
			cookieVal = ck.Value
		}
	}
	if cookieVal == "" {
		t.Fatal("登录响应未携带 login_cookie")
	}
	lm := decodeJSON(t, readAll(t, resp.Body))
	if lm["isLoggedIn"] != true {
		t.Errorf("登录响应 = %v, 期望 isLoggedIn:true", lm)
	}
	if _, leaked := lm["cookie"]; leaked {
		t.Error("登录响应体不得回传 cookie 值")
	}
	hasCSRF := false
	for _, ck := range resp.Cookies() {
		if ck.Name == "csrf_token" && ck.Value != "" && !ck.HttpOnly {
			hasCSRF = true
		}
	}
	if !hasCSRF {
		t.Fatal("登录响应未携带非 HttpOnly 的 csrf_token cookie")
	}

	// 3. 无 cookie 访问 devices → 401（既有 {"error"} 形状）
	noAuth := &http.Client{}
	respNo, err := noAuth.Get(srv.URL + "/webui/api/987654/devices")
	if err != nil {
		t.Fatal(err)
	}
	respNo.Body.Close()
	if respNo.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 cookie devices = %d, 期望 401", respNo.StatusCode)
	}

	// 4. devices 反映已加载配置（字段钉真实配置）
	resp = do(http.MethodGet, "/webui/api/987654/devices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("devices = %d, 期望 200", resp.StatusCode)
	}
	dm := decodeJSON(t, readAll(t, resp.Body))
	d0 := dm["devices"].([]interface{})[0].(map[string]interface{})
	// uin 取自 settings.uin（模板默认 0），与 appid 不再同值
	if d0["uin"] != float64(0) || d0["appid"] != "987654" {
		t.Errorf("devices uin/appid = %v/%v, 期望 0/987654", d0["uin"], d0["appid"])
	}
	conns := d0["connections"].(map[string]interface{})
	if rws := conns["reverse_ws"].(map[string]interface{}); rws["enabled"] != false || rws["count"] != float64(0) {
		t.Errorf("ws_address:[] 时 reverse_ws = %v, 期望 disabled/0", rws)
	}
	if fw := conns["forward_ws"].(map[string]interface{}); fw["enabled"] != false {
		t.Errorf("enable_ws_server:false 时 forward_ws.enabled = %v", fw["enabled"])
	}
	if wbu := conns["webui"].(map[string]interface{}); wbu["enabled"] != true {
		t.Errorf("frp_port=0 且 disable_webui=false 时 webui.enabled = %v, 期望 true", wbu["enabled"])
	}

	// 5. sessions 全列表
	resp = do(http.MethodGet, "/webui/api/987654/sessions", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sessions = %d, 期望 200", resp.StatusCode)
	}
	sm := decodeJSON(t, readAll(t, resp.Body))
	if sessions, ok := sm["sessions"].([]interface{}); !ok || len(sessions) != 3 {
		t.Fatalf("sessions 应为 3 条, got %v", sm["sessions"])
	}

	// 5b. POST reconnect 已知 id → 200 reconnecting；未知 id → 404
	resp = do(http.MethodPost, "/webui/api/987654/sessions/rws-fedcba9876543210/reconnect", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reconnect 已知 = %d, 期望 200 (body=%s)", resp.StatusCode, readAll(t, resp.Body))
	}
	rm := decodeJSON(t, readAll(t, resp.Body))
	if rm["code"] != float64(0) || rm["message"] != "reconnecting" {
		t.Errorf("reconnect 200 体 = %v, 期望 {code:0,message:reconnecting}", rm)
	}
	if n := f.reconnectCalls("rws-fedcba9876543210"); n != 1 {
		t.Errorf("Reconnect 调用 %d 次, 期望恰 1 次", n)
	}
	resp = do(http.MethodPost, "/webui/api/987654/sessions/rws-does-not-exist/reconnect", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reconnect 未知 = %d, 期望 404", resp.StatusCode)
	}

	// 6. DELETE 已知 id → 204 空体，Kill 恰一次
	resp = do(http.MethodDelete, "/webui/api/987654/sessions/rws-0123456789abcdef", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE 已知 = %d, 期望 204", resp.StatusCode)
	}
	if body := readAll(t, resp.Body); len(body) != 0 {
		t.Errorf("204 应为空体, got %q", body)
	}
	if n := f.killCalls("rws-0123456789abcdef"); n != 1 {
		t.Errorf("Kill 调用 %d 次, 期望恰 1 次", n)
	}

	// 7. 再删同一 id → 404 统一错误体
	resp = do(http.MethodDelete, "/webui/api/987654/sessions/rws-0123456789abcdef", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("再删 = %d, 期望 404", resp.StatusCode)
	}
	m := decodeJSON(t, readAll(t, resp.Body))
	if m["code"] != float64(404) || m["message"] != "session not found" {
		t.Errorf("再删错误体 = %v", m)
	}

	// 8. PATCH config 非法内容 → 400 且文件未变
	before, _ := os.ReadFile(cfgPath)
	resp = do(http.MethodPatch, "/webui/api/987654/config", []byte(`{"content":"version: 2\nsettings:\n  app_id: 0\n"}`))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 PATCH = %d, 期望 400", resp.StatusCode)
	}
	em := decodeJSON(t, readAll(t, resp.Body))
	if _, ok := em["error"].(string); !ok || em["error"] == "" {
		t.Errorf("400 应为 {error:<非空原文>}, got %v", em)
	}
	after, _ := os.ReadFile(cfgPath)
	if !bytes.Equal(before, after) {
		t.Error("PATCH 400 后配置文件不应被改写")
	}

	// 9. PATCH config 合法内容 → 200 {message}
	resp = do(http.MethodPatch, "/webui/api/987654/config", []byte(`{"content":`+jsonString(string(before))+`}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("合法 PATCH = %d, 期望 200 (body=%s)", resp.StatusCode, readAll(t, resp.Body))
	}
	pvm := decodeJSON(t, readAll(t, resp.Body))
	if pvm["message"] != "Config updated successfully" {
		t.Errorf("200 响应 = %v", pvm)
	}
}

func readAll(t *testing.T, r io.Reader) []byte {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
