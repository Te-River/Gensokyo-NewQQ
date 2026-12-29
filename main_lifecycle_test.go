package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/Processor"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/server"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/hoshinonyaruko/gensokyo/template"
	"github.com/hoshinonyaruko/gensokyo/webui"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
	"github.com/tencent-connect/botgo/openapi"
)

// loadLifecycleConfig 用完整模板写临时配置并加载到 config 单例（替换 app_id）。
func loadLifecycleConfig(t *testing.T, appID int) {
	t.Helper()
	data := strings.Replace(string(template.ConfigTemplate), "app_id: 12345", fmt.Sprintf("app_id: %d", appID), 1)
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
}

// restoreLifecycleConfig 恢复模板默认配置（AppID 12345），避免污染其他测试。
func restoreLifecycleConfig(t *testing.T) {
	t.Helper()
	loadLifecycleConfig(t, 12345)
}

func writeCheckFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunConfigCheck(t *testing.T) {
	t.Run("valid template", func(t *testing.T) {
		path := writeCheckFixture(t, template.ConfigTemplate)
		var buf strings.Builder
		if code := runConfigCheck(path, &buf); code != 0 {
			t.Fatalf("code = %d, want 0; out=%s", code, buf.String())
		}
		if !strings.Contains(buf.String(), "config check: OK") {
			t.Fatalf("输出缺少 OK: %s", buf.String())
		}
	})

	t.Run("broken yaml", func(t *testing.T) {
		path := writeCheckFixture(t, "version: 2\nsettings:\n  app_id: [unclosed\n")
		var buf strings.Builder
		if code := runConfigCheck(path, &buf); code == 0 {
			t.Fatalf("损坏 YAML 应返回非 0; out=%s", buf.String())
		}
		if !strings.Contains(buf.String(), "ERROR") {
			t.Fatalf("输出缺少 ERROR: %s", buf.String())
		}
	})

	t.Run("duplicate key", func(t *testing.T) {
		path := writeCheckFixture(t, "version: 2\nsettings:\n  app_id: 12345\n  app_id: 67890\n")
		var buf strings.Builder
		if code := runConfigCheck(path, &buf); code == 0 {
			t.Fatalf("重复键应返回非 0; out=%s", buf.String())
		}
		out := buf.String()
		if !strings.Contains(out, "ERROR") || !strings.Contains(out, "重复键") {
			t.Fatalf("输出缺少重复键 ERROR: %s", out)
		}
		if !strings.Contains(out, "config check: FAILED") {
			t.Fatalf("输出缺少 FAILED: %s", out)
		}
	})

	t.Run("unknown key warns", func(t *testing.T) {
		path := writeCheckFixture(t, "version: 2\nsettings:\n  app_id: 12345\n  arch_mode: legacy\n")
		var buf strings.Builder
		if code := runConfigCheck(path, &buf); code != 0 {
			t.Fatalf("未知键不应阻断: code=%d; out=%s", code, buf.String())
		}
		if !strings.Contains(buf.String(), "WARN unknown key: arch_mode") {
			t.Fatalf("输出缺少未知键告警: %s", buf.String())
		}
	})
}

// dummyAPI 嵌合 nil 接口以满足 openapi.OpenAPI 类型，仅用于让 runtimeState.ApiV2() 非 nil。
type dummyAPI struct{ openapi.OpenAPI }

func serveReadyz(t *testing.T, st *runtimeState) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/readyz", st.ReadyzHandler)
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v; body=%s", err, w.Body.String())
	}
	return body
}

func bodyReasons(body map[string]interface{}) []string {
	raw, _ := body["reasons"].([]interface{})
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestReadyzAndHealthzSemantics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreLifecycleConfig(t)
	t.Cleanup(func() { restoreLifecycleConfig(t) })

	// ① 初始 not ready → 503
	st := &runtimeState{}
	w := serveReadyz(t, st)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("初始状态 code = %d, want 503", w.Code)
	}
	body := decodeBody(t, w)
	if body["ready"] != false {
		t.Fatalf("初始 ready = %v, want false", body["ready"])
	}
	if !containsString(bodyReasons(body), "startup_not_complete") {
		t.Fatalf("初始 reasons 缺少 startup_not_complete: %v", body["reasons"])
	}

	// ② MarkReady 且未配置 QQ（AppID 12345）→ 200 ready=true qq_configured=false
	st.MarkReady()
	w = serveReadyz(t, st)
	if w.Code != http.StatusOK {
		t.Fatalf("首跑模板 code = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	body = decodeBody(t, w)
	if body["ready"] != true || body["qq_configured"] != false {
		t.Fatalf("首跑模板响应错误: %v", body)
	}

	// ③ 已配置 QQ 但 apiV2/processor 均 nil → 503 且 reasons 含两项
	loadLifecycleConfig(t, 10001)
	st2 := &runtimeState{}
	st2.MarkReady()
	w = serveReadyz(t, st2)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("已配置 QQ 未就绪 code = %d, want 503", w.Code)
	}
	body = decodeBody(t, w)
	if body["qq_configured"] != true {
		t.Fatalf("qq_configured = %v, want true", body["qq_configured"])
	}
	reasons := bodyReasons(body)
	if !containsString(reasons, "qq_api_not_ready") || !containsString(reasons, "processor_not_ready") {
		t.Fatalf("reasons = %v, 应包含 qq_api_not_ready/processor_not_ready", reasons)
	}

	// 注入 apiV2 与 processor 后 → 200
	st2.SetApi(nil, dummyAPI{})
	st2.Set(nil, Processor.NewProcessorV2(nil, nil, &structs.Settings{}))
	w = serveReadyz(t, st2)
	if w.Code != http.StatusOK {
		t.Fatalf("依赖齐备 code = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if decodeBody(t, w)["ready"] != true {
		t.Fatalf("依赖齐备 ready 应为 true")
	}

	// ④ MarkShuttingDown → 503 shutting_down（优先于就绪判定）
	st2.MarkShuttingDown()
	w = serveReadyz(t, st2)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("shutting_down code = %d, want 503", w.Code)
	}
	body = decodeBody(t, w)
	if body["ready"] != false || body["reason"] != "shutting_down" {
		t.Fatalf("shutting_down 响应错误: %v", body)
	}

	// ⑤ HealthzHandler 始终 200（即使已进入 shutting_down）
	r := gin.New()
	r.GET("/healthz", HealthzHandler)
	hw := httptest.NewRecorder()
	r.ServeHTTP(hw, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hw.Code != http.StatusOK {
		t.Fatalf("healthz code = %d, want 200", hw.Code)
	}
	if decodeBody(t, hw)["status"] != "ok" {
		t.Fatalf("healthz status != ok: %s", hw.Body.String())
	}
}

func serveGuard(handler gin.HandlerFunc, method, target string, body *strings.Reader) *httptest.ResponseRecorder {
	r := gin.New()
	r.Handle(method, target, handler)
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, body)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRouteReadyGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreLifecycleConfig(t)
	t.Cleanup(func() { restoreLifecycleConfig(t) })

	oldRuntime := appRuntime
	appRuntime = &runtimeState{}
	t.Cleanup(func() { appRuntime = oldRuntime })

	wh := server.NewWebhookHandler(16)
	t.Cleanup(wh.Close)
	webhookRoute := webhookRouteHandler(UnionFanout(server.CreateHandleValidationSafe(wh)))
	wsRoute := forwardWSRouteHandler()

	// processor 为 nil：webhook 回 503 not ready
	w := serveGuard(webhookRoute, http.MethodPost, "/webhook", strings.NewReader("{}"))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("webhook(nil processor) code = %d, want 503", w.Code)
	}
	if decodeBody(t, w)["error"] != "not ready" {
		t.Fatalf("webhook(nil processor) body = %s", w.Body.String())
	}

	// processor 为 nil：正向 WS 回 503 processor not ready
	w = serveGuard(wsRoute, http.MethodGet, "/ws", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("ws(nil processor) code = %d, want 503", w.Code)
	}
	if decodeBody(t, w)["error"] != "processor not ready" {
		t.Fatalf("ws(nil processor) body = %s", w.Body.String())
	}

	// 注入 dummy processor：webhook 进入验签分支（无签名 → 401 而非 503）
	appRuntime.Set(nil, Processor.NewProcessorV2(nil, nil, &structs.Settings{}))
	w = serveGuard(webhookRoute, http.MethodPost, "/webhook", strings.NewReader("{}"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("webhook(dummy processor, no signature) code = %d, want 401; body=%s", w.Code, w.Body.String())
	}

	// 注入 dummy processor：正向 WS 进入 wsHandler，非 websocket 升级请求不再回 503
	w = serveGuard(wsRoute, http.MethodGet, "/ws", nil)
	if w.Code == http.StatusServiceUnavailable {
		t.Fatalf("ws(dummy processor) 不应回 503; body=%s", w.Body.String())
	}
}

type fakeManagedSession struct {
	info          wsclient.SessionInfo
	disconnectErr error
	reconnectErr  error
	disconnects   int
	reconnects    int
	closes        int
}

func (f *fakeManagedSession) SessionView() wsclient.SessionInfo { return f.info }
func (f *fakeManagedSession) Close() error                      { f.closes++; return nil }
func (f *fakeManagedSession) Disconnect() error                 { f.disconnects++; return f.disconnectErr }
func (f *fakeManagedSession) ReconnectNow() error               { f.reconnects++; return f.reconnectErr }

// closeOnlySession 不实现 ReconnectNow：Manager.Reconnect 应返回 ErrNotReconnectable。
type closeOnlySession struct {
	info   wsclient.SessionInfo
	closes int
}

func (c *closeOnlySession) SessionView() wsclient.SessionInfo { return c.info }
func (c *closeOnlySession) Close() error                      { c.closes++; return nil }

func TestWebuiSessionProviderMapsManager(t *testing.T) {
	provider := &webuiSessionProvider{}

	rev := &fakeManagedSession{info: wsclient.SessionInfo{
		ID:           "rws-lifecycle-test",
		Kind:         "reverse_ws",
		Endpoint:     "ws://127.0.0.1:1",
		BotID:        42,
		State:        wsclient.StateConnected,
		Connected:    true,
		Reconnecting: false,
		LastError:    "none",
		Stats: wsclient.Stats{
			Sent: 3, Received: 4, SendFailures: 1, Dropped: 2, ReconnectAttempts: 5,
			LastMessageAt: time.Unix(1700000000, 0),
		},
	}}
	wsclient.Default.Register(rev)
	t.Cleanup(func() { wsclient.Default.Unregister(rev) })

	fwd := &fakeManagedSession{info: wsclient.SessionInfo{
		ID:        "fws-lifecycle-test",
		Kind:      "forward_ws",
		Endpoint:  "10.0.0.1:5555",
		State:     wsclient.StateConnected,
		Connected: true,
	}}
	wsclient.Default.Register(fwd)
	t.Cleanup(func() { wsclient.Default.Unregister(fwd) })

	co := &closeOnlySession{info: wsclient.SessionInfo{ID: "co-lifecycle-test", Kind: "forward_ws", Endpoint: "10.0.0.2:6666"}}
	wsclient.Default.Register(co)
	t.Cleanup(func() { wsclient.Default.Unregister(co) })

	var revView, fwdView *webui.SessionView
	views := provider.Sessions()
	for i := range views {
		switch views[i].ID {
		case rev.info.ID:
			revView = &views[i]
		case fwd.info.ID:
			fwdView = &views[i]
		}
	}
	if revView == nil {
		t.Fatal("Sessions() 未包含反向 WS 会话")
	}
	if revView.Endpoint != "ws://127.0.0.1:1" || revView.RemoteAddr != "" || revView.Kind != "reverse_ws" || revView.BotID != 42 || !revView.Connected || revView.State != "connected" || revView.LastError != "none" {
		t.Fatalf("反向 WS 映射错误: %+v", *revView)
	}
	if revView.Stats.Sent != 3 || revView.Stats.Received != 4 || revView.Stats.SendFailures != 1 || revView.Stats.Dropped != 2 || revView.Stats.ReconnectAttempts != 5 || !revView.Stats.LastMessageAt.Equal(time.Unix(1700000000, 0)) {
		t.Fatalf("反向 WS Stats 映射错误: %+v", *revView)
	}
	if fwdView == nil {
		t.Fatal("Sessions() 未包含正向 WS 会话")
	}
	if fwdView.RemoteAddr != "10.0.0.1:5555" || fwdView.Endpoint != "" || fwdView.Kind != "forward_ws" {
		t.Fatalf("正向 WS 映射错误: %+v", *fwdView)
	}

	// Reconnect：未知 ID → (false, nil)
	if found, err := provider.Reconnect("no-such-session"); found || err != nil {
		t.Fatalf("Reconnect(unknown) = (%v, %v), want (false, nil)", found, err)
	}
	// Reconnect：反向 WS 成功 → (true, nil)
	if found, err := provider.Reconnect(rev.info.ID); !found || err != nil || rev.reconnects != 1 {
		t.Fatalf("Reconnect(rev) = (%v, %v), calls=%d", found, err, rev.reconnects)
	}
	// Reconnect：连接失败 → (true, err)
	rev.reconnectErr = errors.New("dial failed")
	if found, err := provider.Reconnect(rev.info.ID); !found || err == nil || !strings.Contains(err.Error(), "dial failed") {
		t.Fatalf("Reconnect(rev fail) = (%v, %v), want (true, dial failed)", found, err)
	}
	// Reconnect：不支持重连（正向）→ (true, ErrNotReconnectable)
	if found, err := provider.Reconnect(co.info.ID); !found || !errors.Is(err, wsclient.ErrNotReconnectable) {
		t.Fatalf("Reconnect(closeOnly) = (%v, %v), want (true, ErrNotReconnectable)", found, err)
	}

	// Kill：未知 ID → false
	if provider.Kill("no-such-session") {
		t.Fatal("Kill(unknown) = true, want false")
	}
	// Kill：反向 WS 成功 → true
	if !provider.Kill(rev.info.ID) {
		t.Fatal("Kill(rev) = false, want true")
	}
	if rev.disconnects != 1 {
		t.Fatalf("disconnects = %d, want 1", rev.disconnects)
	}
	// Kill：会话存在但断开失败 → 仍返回 true（已记日志）
	rev.disconnectErr = errors.New("disconnect failed")
	if !provider.Kill(rev.info.ID) {
		t.Fatal("Kill(rev fail) = false, want true")
	}
	if rev.disconnects != 2 {
		t.Fatalf("disconnects = %d, want 2", rev.disconnects)
	}
	// Kill：不支持 Disconnect 的会话回退 Close
	if !provider.Kill(co.info.ID) {
		t.Fatal("Kill(closeOnly) = false, want true")
	}
	if co.closes != 1 {
		t.Fatalf("closes = %d, want 1", co.closes)
	}
}

func TestProcessorReverseClientsConcurrentAccess(t *testing.T) {
	proc := Processor.NewProcessorV2(nil, nil, &structs.Settings{})
	proc.SetReverseClients(nil)
	if got := proc.WsClientsSnapshot(); len(got) != 0 {
		t.Fatalf("初始快照长度 = %d, want 0", len(got))
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				proc.SetReverseClients(make([]*wsclient.WebSocketClient, j%4))
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = len(proc.WsClientsSnapshot())
			}
		}()
	}
	wg.Wait()

	// 快照是副本：修改返回切片不影响内部字段
	proc.SetReverseClients(make([]*wsclient.WebSocketClient, 2))
	snap := proc.WsClientsSnapshot()
	if len(snap) != 2 {
		t.Fatalf("快照长度 = %d, want 2", len(snap))
	}
	if len(snap) > 0 {
		snap[0] = nil
	}
	if again := proc.WsClientsSnapshot(); len(again) != 2 {
		t.Fatalf("修改快照影响了内部字段: len=%d", len(again))
	}
}

func TestShutdownTriggerNonBlockingAndIdempotent(t *testing.T) {
	ch, trigger := newShutdownTrigger()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			trigger("first")
			trigger("later")
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("requestShutdown 阻塞调用方")
	}

	select {
	case got := <-ch:
		if got != "first" {
			t.Fatalf("reason = %q, want first", got)
		}
	default:
		t.Fatal("未投递 reason")
	}
	if len(ch) != 0 {
		t.Fatalf("只应保留首个 reason，通道残留 %d", len(ch))
	}
}

// ---------- QQ 初始化失败原因码（/readyz） ----------

func TestReadyzReportsQQInitFailureReasons(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreLifecycleConfig(t)
	t.Cleanup(func() { restoreLifecycleConfig(t) })
	loadLifecycleConfig(t, 10001)

	st := &runtimeState{}
	st.MarkReady()
	st.SetApi(nil, dummyAPI{})
	st.Set(nil, Processor.NewProcessorV2(nil, nil, &structs.Settings{}))

	// 依赖齐备但 QQ 初始化失败 → 503 + qq_init_failed
	st.SetQQInitError("token_init: boom")
	w := serveReadyz(t, st)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("qq_init_failed code = %d, want 503", w.Code)
	}
	if !containsString(bodyReasons(decodeBody(t, w)), "qq_init_failed") {
		t.Fatalf("reasons 缺少 qq_init_failed: %v", bodyReasons(decodeBody(t, w)))
	}

	// 登录失败（login: 前缀）→ qq_login_failed
	st.SetQQInitError("login: invalid token")
	w = serveReadyz(t, st)
	if !containsString(bodyReasons(decodeBody(t, w)), "qq_login_failed") {
		t.Fatalf("reasons 缺少 qq_login_failed: %v", bodyReasons(decodeBody(t, w)))
	}

	// 清除失败原因 → 200 ready
	st.SetQQInitError("")
	if w := serveReadyz(t, st); w.Code != http.StatusOK {
		t.Fatalf("清除初始化错误后 code = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

// ---------- gin 不信任 X-Forwarded-For（限流/审计 IP 不可伪造） ----------

func TestGinEngineTrustsNoForwardedHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	e := newGinEngine(false)
	var gotIP string
	e.GET("/ip", func(c *gin.Context) { gotIP = c.ClientIP() })

	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "203.0.113.9:12345"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	e.ServeHTTP(httptest.NewRecorder(), req)
	if gotIP != "203.0.113.9" {
		t.Fatalf("ClientIP = %q, want remote addr 203.0.113.9（X-Forwarded-For 不得被信任）", gotIP)
	}
}

// ---------- 配置备份/恢复/差异预览 CLI 助手 ----------

func TestConfigBackupRestoreDiffHelpers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := "version: 2\nsettings:\n  app_id: 12345\n  port: \"15630\"\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if code := runConfigBackup(path, &out); code != 0 {
		t.Fatalf("runConfigBackup = %d, out=%s", code, out.String())
	}
	if !strings.Contains(out.String(), "config backup:") {
		t.Fatalf("备份输出缺少备份名: %s", out.String())
	}
	backups := listBackupNames(t, dir)
	if len(backups) == 0 {
		t.Fatal("未找到备份文件")
	}
	backupName := backups[0]

	// 修改当前配置后用 -config-diff 预览差异
	proposedPath := filepath.Join(dir, "proposed.yml")
	proposed := "version: 2\nsettings:\n  app_id: 12345\n  port: \"15631\"\n"
	if err := os.WriteFile(proposedPath, []byte(proposed), 0600); err != nil {
		t.Fatal(err)
	}
	var diffOut strings.Builder
	if code := runConfigDiff(path, proposedPath, &diffOut); code != 0 {
		t.Fatalf("runConfigDiff = %d, out=%s", code, diffOut.String())
	}
	for _, want := range []string{"--- current", "+++ proposed", "15630", "15631"} {
		if !strings.Contains(diffOut.String(), want) {
			t.Fatalf("diff 缺 %q:\n%s", want, diffOut.String())
		}
	}

	// 破坏当前配置后从备份恢复
	if err := os.WriteFile(path, []byte("version: 2\nsettings: [broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var restoreOut strings.Builder
	if code := runConfigRestore(path, backupName, &restoreOut); code != 0 {
		t.Fatalf("runConfigRestore = %d, out=%s", code, restoreOut.String())
	}
	restored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != original {
		t.Fatalf("恢复后内容不符:\n got=%q\nwant=%q", restored, original)
	}

	// 非法备份名 → 非 0
	var badOut strings.Builder
	if code := runConfigRestore(path, "../evil.bak", &badOut); code == 0 {
		t.Fatal("非法备份名应返回失败")
	}
}

// listBackupNames 列出目录下配置备份文件名（新→旧按名排序的简化版：直接返回全部 .bak 文件）。
func listBackupNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.Contains(e.Name(), ".bak") {
			names = append(names, e.Name())
		}
	}
	return names
}
