package webui

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/tencent-connect/botgo/openapi"
)

// security_test.go — 认证安全与请求面加固测试：登录限流、cookie 属性、注销/撤销、
// 路径穿越、WS Origin、优雅关闭钩子、请求体上限、消息限流。
// 本文件不加载 config（包内 sessions_test.go 依赖先行的 nil-config 前提）。

func newWebuiTestRouter(apiV2 func() openapi.OpenAPI) *gin.Engine {
	gin.SetMode(gin.TestMode)
	if apiV2 == nil {
		apiV2 = func() openapi.OpenAPI { return nil }
	}
	r := gin.New()
	g := r.Group("/webui")
	mw := CombinedMiddleware(apiV2)
	g.GET("/*filepath", mw)
	g.POST("/*filepath", mw)
	g.PUT("/*filepath", mw)
	g.DELETE("/*filepath", mw)
	g.PATCH("/*filepath", mw)
	return r
}

func initCookieDBForTest(t *testing.T) {
	t.Helper()
	isolateIDMap(t)
	InitializeDB()
	t.Cleanup(func() {
		CloseDB()
		db = nil
	})
}

func loginCookie(value string) *http.Cookie { return &http.Cookie{Name: loginCookieName, Value: value} }
func csrfCookie(value string) *http.Cookie  { return &http.Cookie{Name: csrfCookieName, Value: value} }

func findSetCookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, ck := range w.Result().Cookies() {
		if ck.Name == name {
			return ck
		}
	}
	return nil
}

func serveTestRequest(r http.Handler, method, target, body string, cookies []*http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestLoginLimiterSlidingWindow 覆盖登录失败滑动窗口：5 次失败后拒绝并给出 Retry-After，
// 窗口滑出后解除，Reset 清零，其他 IP 不受影响。
func TestLoginLimiterSlidingWindow(t *testing.T) {
	resetRateLimitersForTest()
	t.Cleanup(resetRateLimitersForTest)

	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	now := base
	nowFunc = func() time.Time { return now }

	const ip = "198.51.100.1"
	if _, blocked := loginFailureLimiter.RetryAfter(ip); blocked {
		t.Fatal("初始不应被限流")
	}
	for i := 0; i < loginMaxFailures; i++ {
		loginFailureLimiter.RecordFailure(ip)
	}
	retry, blocked := loginFailureLimiter.RetryAfter(ip)
	if !blocked || retry != 300 {
		t.Fatalf("5 次失败后 RetryAfter = (%d,%v), 期望 (300,true)", retry, blocked)
	}
	if _, blocked := loginFailureLimiter.RetryAfter("198.51.100.2"); blocked {
		t.Error("不同 IP 不应被连坐")
	}

	now = base.Add(loginWindow - time.Second)
	if retry, blocked := loginFailureLimiter.RetryAfter(ip); !blocked || retry != 1 {
		t.Errorf("窗口到期前 1s RetryAfter = (%d,%v), 期望 (1,true)", retry, blocked)
	}

	// 窗口内新增一次失败：旧记录滑出后仍保留最近一条，不立即解除
	loginFailureLimiter.RecordFailure(ip)
	now = base.Add(loginWindow + time.Second)
	if _, blocked := loginFailureLimiter.RetryAfter(ip); blocked {
		t.Error("5 条旧失败全部滑出窗口后应解除限流")
	}
	if got := len(loginFailureLimiter.entries[ip]); got != 1 {
		t.Errorf("滑出窗口后剩余失败记录 = %d, 期望 1", got)
	}

	loginFailureLimiter.Reset("198.51.100.1")
	now = base
	for i := 0; i < loginMaxFailures; i++ {
		loginFailureLimiter.RecordFailure(ip)
	}
	loginFailureLimiter.Reset(ip)
	if _, blocked := loginFailureLimiter.RetryAfter(ip); blocked {
		t.Error("Reset 后应清零")
	}
}

// TestLoginLimiterBounded 覆盖内存上限：满 4096 IP 且无过期时不分配新状态（仍拒绝计入），
// 窗口滑过后惰性清理恢复可写入。
func TestLoginLimiterBounded(t *testing.T) {
	resetRateLimitersForTest()
	t.Cleanup(resetRateLimitersForTest)

	l := newLoginLimiter()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	now := base
	nowFunc = func() time.Time { return now }

	for i := 0; i < loginLimiterMaxIPs; i++ {
		l.RecordFailure(fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&255, i&255))
	}
	if len(l.entries) != loginLimiterMaxIPs {
		t.Fatalf("entries = %d, 期望 %d", len(l.entries), loginLimiterMaxIPs)
	}
	for i := 0; i < loginMaxFailures; i++ {
		l.RecordFailure("203.0.113.200")
	}
	if len(l.entries) != loginLimiterMaxIPs {
		t.Errorf("满额时 entries = %d, 期望保持 %d", len(l.entries), loginLimiterMaxIPs)
	}
	if _, blocked := l.RetryAfter("203.0.113.200"); blocked {
		t.Error("未分配状态的新 IP 不应被限流")
	}

	now = base.Add(loginWindow + time.Second)
	for i := 0; i < loginMaxFailures; i++ {
		l.RecordFailure("203.0.113.200")
	}
	if _, blocked := l.RetryAfter("203.0.113.200"); !blocked {
		t.Error("过期条目惰性清理后新 IP 应可记录并被限流")
	}
	if len(l.entries) != 1 || len(l.entries["203.0.113.200"]) != loginMaxFailures {
		t.Errorf("清理后状态 = %d 个 IP / 新 IP %d 次失败, 期望 1 个 IP / %d 次", len(l.entries), len(l.entries["203.0.113.200"]), loginMaxFailures)
	}
}

// TestLoginRateLimitHandler 经中间件路由覆盖：同 IP 连续 5 次失败 → 401，第 6 次 → 429
// + Retry-After + {"error":"too many login attempts"}；其他 IP 不受影响；审计不含密码。
func TestLoginRateLimitHandler(t *testing.T) {
	resetRateLimitersForTest()
	ResetAuditForTest()
	t.Cleanup(func() { resetRateLimitersForTest(); ResetAuditForTest() })

	r := newWebuiTestRouter(nil)
	const username, password = "someone", "wrong-password"
	doLogin := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/webui/api/login",
			strings.NewReader(`{"username":"`+username+`","password":"`+password+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip + ":4321"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	for i := 0; i < loginMaxFailures; i++ {
		w := doLogin("198.51.100.9")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次失败登录 = %d, 期望 401 (body=%s)", i+1, w.Code, w.Body.String())
		}
	}
	w := doLogin("198.51.100.9")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("第 6 次 = %d, 期望 429 (body=%s)", w.Code, w.Body.String())
	}
	if ra := w.Header().Get("Retry-After"); func() bool { n, err := strconv.Atoi(ra); return err != nil || n <= 0 }() {
		t.Errorf("Retry-After = %q, 期望正秒数", w.Header().Get("Retry-After"))
	}
	if m := decodeJSONBody(t, w); m["error"] != "too many login attempts" {
		t.Errorf("429 体 = %v, 期望 error=too many login attempts", m)
	}
	if w2 := doLogin("198.51.100.10"); w2.Code != http.StatusUnauthorized {
		t.Errorf("其他 IP 登录 = %d, 期望 401", w2.Code)
	}

	failedByIP := map[string]int{}
	limited := 0
	for _, e := range RecentAudit(auditRingCap) {
		switch e.Action {
		case "login_failed":
			failedByIP[e.IP]++
		case "login_rate_limited":
			limited++
		}
		// 登录审计的用户名必须脱敏（前 2 字符 + ***），不得落原始用户名
		if e.Target != "" && e.Target != maskLoginName(username) && e.Target != maskLoginName("user") {
			t.Errorf("审计 target 异常（应脱敏）: %+v", e)
		}
		if strings.Contains(e.Target, password) || strings.Contains(e.Result, password) {
			t.Errorf("审计泄露密码: %+v", e)
		}
	}
	// 被限流 IP 5 次失败（第 6 次被 429 拦截不再记失败）+ 另一 IP 1 次失败
	if failedByIP["198.51.100.9"] != 5 || failedByIP["198.51.100.10"] != 1 || limited != 1 {
		t.Errorf("审计 failedByIP=%v login_rate_limited=%d, 期望 198.51.100.9:5 / 198.51.100.10:1 / limited:1", failedByIP, limited)
	}
}

// TestCookieSecurityAttributes 覆盖 cookie 属性：HttpOnly/SameSite/Path/MaxAge/Secure
// （TLS 或 X-Forwarded-Proto: https 时 Secure），CSRF cookie 非 HttpOnly 且 64 hex。
func TestCookieSecurityAttributes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newCtx := func(req *http.Request) (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		return c, w
	}

	c, w := newCtx(httptest.NewRequest(http.MethodGet, "http://example.com/", nil))
	setAuthCookie(c, loginCookieName, "v1", true)
	ck := findSetCookie(w, loginCookieName)
	if ck == nil {
		t.Fatal("未写入 login_cookie")
	}
	if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" || ck.MaxAge != authCookieMaxAge || ck.Secure {
		t.Errorf("HTTP login_cookie 属性 = %+v", ck)
	}

	c2, w2 := newCtx(httptest.NewRequest(http.MethodGet, "http://example.com/", nil))
	c2.Request.Header.Set("X-Forwarded-Proto", "https")
	setAuthCookie(c2, loginCookieName, "v2", true)
	if ck := findSetCookie(w2, loginCookieName); ck == nil || !ck.Secure {
		t.Errorf("X-Forwarded-Proto=https 时 cookie 应 Secure: %+v", ck)
	}

	c3, w3 := newCtx(httptest.NewRequest(http.MethodGet, "https://example.com/", nil))
	setAuthCookie(c3, loginCookieName, "v3", true)
	if ck := findSetCookie(w3, loginCookieName); ck == nil || !ck.Secure {
		t.Errorf("直连 TLS 时 cookie 应 Secure: %+v", ck)
	}

	c4, w4 := newCtx(httptest.NewRequest(http.MethodGet, "http://example.com/", nil))
	if err := issueCSRFCookie(c4); err != nil {
		t.Fatalf("issueCSRFCookie: %v", err)
	}
	cc := findSetCookie(w4, csrfCookieName)
	if cc == nil {
		t.Fatal("未写入 csrf_token")
	}
	if cc.HttpOnly || cc.SameSite != http.SameSiteLaxMode || cc.Path != "/" || cc.MaxAge != authCookieMaxAge {
		t.Errorf("csrf_token 属性 = %+v", cc)
	}
	if len(cc.Value) != 64 {
		t.Errorf("csrf token 长度 = %d, 期望 64 hex 字符", len(cc.Value))
	}
	if _, err := hex.DecodeString(cc.Value); err != nil {
		t.Errorf("csrf token 非 hex: %v", err)
	}

	c5, w5 := newCtx(httptest.NewRequest(http.MethodGet, "http://example.com/", nil))
	clearAuthCookie(c5, loginCookieName, true)
	if ck := findSetCookie(w5, loginCookieName); ck == nil || ck.MaxAge != -1 || ck.Value != "" {
		t.Errorf("清理 cookie 属性 = %+v", ck)
	}
}

// TestLogoutRevokesCookie 覆盖注销：无 CSRF 403；正确 CSRF → 204 + Max-Age=-1；
// 旧 cookie 之后 401，其他会话不受影响；审计记 logout。
func TestLogoutRevokesCookie(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	r := newWebuiTestRouter(nil)
	ck1, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	ck2, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	const csrf = "csrf-token-for-logout"
	devicesPath := "/webui/api/" + config.GetAppIDStr() + "/devices"

	w := serveTestRequest(r, http.MethodPost, "/webui/api/logout", "", []*http.Cookie{loginCookie(ck1), csrfCookie(csrf)}, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("logout 缺 CSRF = %d, 期望 403", w.Code)
	}

	w = serveTestRequest(r, http.MethodPost, "/webui/api/logout", "", []*http.Cookie{loginCookie(ck1), csrfCookie(csrf)},
		map[string]string{csrfHeaderName: csrf})
	if w.Code != http.StatusNoContent {
		t.Fatalf("logout = %d, 期望 204 (body=%s)", w.Code, w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Errorf("204 应为空体, got %q", w.Body.String())
	}
	if set := findSetCookie(w, loginCookieName); set == nil || set.MaxAge != -1 {
		t.Errorf("logout 应下发 Max-Age=-1 的 login_cookie: %+v", set)
	}

	if w = serveTestRequest(r, http.MethodGet, devicesPath, "", []*http.Cookie{loginCookie(ck1)}, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("注销后旧 cookie = %d, 期望 401", w.Code)
	}
	if w = serveTestRequest(r, http.MethodGet, devicesPath, "", []*http.Cookie{loginCookie(ck2)}, nil); w.Code != http.StatusOK {
		t.Errorf("其他会话 = %d, 期望 200", w.Code)
	}
	active, err := ListActiveCookies()
	if err != nil || active != 1 {
		t.Errorf("ListActiveCookies = (%d,%v), 期望 (1,nil)", active, err)
	}

	found := false
	for _, e := range RecentAudit(20) {
		if e.Action == "logout" && e.Result == "ok" {
			found = true
		}
	}
	if !found {
		t.Error("缺少 logout 审计")
	}
}

// TestRevokeAllSessions 覆盖撤销全部会话：返回 {"revoked": n}，轮换 csrf_token，
// 所有旧 cookie 失效，ListActiveCookies 归零，审计记 revoke_all。
func TestRevokeAllSessions(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	r := newWebuiTestRouter(nil)
	var cookies []string
	for i := 0; i < 3; i++ {
		ck, err := GenerateCookie()
		if err != nil {
			t.Fatal(err)
		}
		cookies = append(cookies, ck)
	}
	const oldToken = "old-csrf-token"
	w := serveTestRequest(r, http.MethodPost, "/webui/api/sessions/revoke-all", "",
		[]*http.Cookie{loginCookie(cookies[0]), csrfCookie(oldToken)},
		map[string]string{csrfHeaderName: oldToken})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke-all = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["revoked"] != float64(3) {
		t.Errorf("revoked = %v, 期望 3", m["revoked"])
	}
	newCSRF := findSetCookie(w, csrfCookieName)
	if newCSRF == nil || newCSRF.Value == "" || newCSRF.Value == oldToken {
		t.Errorf("revoke-all 应轮换 csrf_token cookie: %+v", newCSRF)
	}
	devicesPath := "/webui/api/" + config.GetAppIDStr() + "/devices"
	for i, ck := range cookies {
		if w := serveTestRequest(r, http.MethodGet, devicesPath, "", []*http.Cookie{loginCookie(ck)}, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("撤销后 cookie[%d] = %d, 期望 401", i, w.Code)
		}
	}
	active, err := ListActiveCookies()
	if err != nil || active != 0 {
		t.Errorf("ListActiveCookies = (%d,%v), 期望 (0,nil)", active, err)
	}
	found := false
	for _, e := range RecentAudit(20) {
		if e.Action == "revoke_all" && e.Result == "ok" {
			found = true
		}
	}
	if !found {
		t.Error("缺少 revoke_all 审计")
	}
}

// TestShutdownHook 覆盖进程退出改为优雅关闭钩子：未注入 → 503；注入后 → 202 且钩子恰调用一次。
func TestShutdownHook(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	SetShutdownFunc(nil)
	t.Cleanup(func() {
		SetShutdownFunc(nil)
		ResetAuditForTest()
	})

	r := newWebuiTestRouter(nil)
	ck, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	const csrf = "csrf-shutdown"
	cookies := []*http.Cookie{loginCookie(ck), csrfCookie(csrf)}
	headers := map[string]string{csrfHeaderName: csrf}
	processPath := "/webui/api/" + config.GetAppIDStr() + "/process"

	w := serveTestRequest(r, http.MethodDelete, processPath, "", cookies, headers)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("未注入钩子 = %d, 期望 503 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["code"] != float64(503) || m["message"] != "shutdown hook not configured" {
		t.Errorf("503 体 = %v, 期望 {code:503,message:shutdown hook not configured}", m)
	}

	var calls int32
	var gotReason string
	SetShutdownFunc(func(reason string) {
		atomic.AddInt32(&calls, 1)
		gotReason = reason
	})
	w = serveTestRequest(r, http.MethodDelete, processPath, "", cookies, headers)
	if w.Code != http.StatusAccepted {
		t.Fatalf("注入钩子后 = %d, 期望 202 (body=%s)", w.Code, w.Body.String())
	}
	m = decodeJSONBody(t, w)
	if m["code"] != float64(0) || m["message"] != "shutdown initiated" {
		t.Errorf("202 体 = %v, 期望 {code:0,message:shutdown initiated}", m)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("钩子调用 %d 次, 期望恰 1 次", n)
	}
	if gotReason != "webui" {
		t.Errorf("reason = %q, 期望 webui", gotReason)
	}
	hasAudit := false
	for _, e := range RecentAudit(20) {
		if e.Action == "shutdown_request" && e.Result == "ok" {
			hasAudit = true
		}
	}
	if !hasAudit {
		t.Error("缺少 shutdown_request 审计")
	}
}

// TestBodyTooLargeRequest 覆盖请求体 1MiB 上限：声明的 Content-Length 超限由守卫直接 413；
// 未知长度（chunked）由 MaxBytesReader + JSON 绑定错误映射为 413。
func TestBodyTooLargeRequest(t *testing.T) {
	r := newWebuiTestRouter(nil)
	big := `{"username":"u","password":"` + strings.Repeat("a", maxAPIBodyBytes+16) + `"}`

	req := httptest.NewRequest(http.MethodPost, "/webui/api/login", strings.NewReader(big))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限 Content-Length = %d, 期望 413 (body=%s)", w.Code, w.Body.String())
	}
	if m := decodeJSONBody(t, w); m["error"] != "request body too large" {
		t.Errorf("413 体 = %v, 期望 error=request body too large", m)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/webui/api/login", io.NopCloser(strings.NewReader(big)))
	req2.ContentLength = -1
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("未知长度超限 = %d, 期望 413 (body=%s)", w2.Code, w2.Body.String())
	}
	if m := decodeJSONBody(t, w2); m["error"] != "request body too large" {
		t.Errorf("413 体 = %v, 期望 error=request body too large", m)
	}
}

// TestStaticPathTraversal 覆盖静态文件路径穿越：.. / 反斜杠 / NUL 一律 400；
// 正常文件 200，不存在文件 404。
func TestStaticPathTraversal(t *testing.T) {
	r := newWebuiTestRouter(nil)
	if w := serveTestRequest(r, http.MethodGet, "/webui/index.html", "", nil, nil); w.Code != http.StatusOK {
		t.Errorf("index.html = %d, 期望 200", w.Code)
	}
	if w := serveTestRequest(r, http.MethodGet, "/webui/", "", nil, nil); w.Code != http.StatusOK {
		t.Errorf("/webui/ = %d, 期望 200", w.Code)
	}
	if w := serveTestRequest(r, http.MethodGet, "/webui/no-such-file.js", "", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("不存在文件 = %d, 期望 404", w.Code)
	}
	for _, target := range []string{
		"/webui/../config.yml",
		"/webui/%2e%2e/config.yml",
		"/webui/js/../../config.yml",
		"/webui/..%5cconfig.yml",
		"/webui/js%5c..%5capi.js",
		"/webui/a%00b",
	} {
		if w := serveTestRequest(r, http.MethodGet, target, "", nil, nil); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, 期望 400", target, w.Code)
		}
	}
}

// TestWSPOriginGate 覆盖管理 WS 升级 Origin 校验：有 Origin 必须与请求 Host 同源（含端口），
// 否则 403 并记 ws_upgrade_denied；无 Origin 放行；同源放行到升级器（非 403）。
func TestWSPOriginGate(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	r := newWebuiTestRouter(nil)
	ck, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	processLogsPath := "/webui/api/" + config.GetAppIDStr() + "/process/logs"

	cases := []struct {
		name     string
		path     string
		origin   string
		host     string
		wantDeny bool
	}{
		{"跨源 Origin → 403", "/webui/api/logs", "http://evil.example", "example.com", true},
		{"端口不一致 → 403", "/webui/api/logs", "http://example.com:9090", "example.com:8080", true},
		{"Origin 缺省端口 vs Host 非缺省 → 403", "/webui/api/logs", "http://example.com", "example.com:8080", true},
		{"Origin null → 403", "/webui/api/logs", "null", "example.com", true},
		{"process/logs 跨源 → 403", processLogsPath, "http://evil.example", "example.com", true},
		{"同源（含端口）→ 放行", "/webui/api/logs", "http://example.com:8080", "example.com:8080", false},
		{"同源（缺省端口）→ 放行", "/webui/api/logs", "http://example.com", "example.com", false},
		{"无 Origin（非浏览器）→ 放行", "/webui/api/logs", "", "example.com", false},
		{"process/logs 同源 → 放行", processLogsPath, "http://example.com", "example.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(RecentAudit(auditRingCap))
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Connection", "Upgrade")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req.Host = tc.host
			req.AddCookie(loginCookie(ck))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if tc.wantDeny {
				if w.Code != http.StatusForbidden {
					t.Fatalf("状态码 = %d, 期望 403 (body=%s)", w.Code, w.Body.String())
				}
				after := RecentAudit(auditRingCap)
				if len(after) != before+1 || after[len(after)-1].Action != "ws_upgrade_denied" {
					t.Errorf("缺少 ws_upgrade_denied 审计: before=%d after=%+v", before, after)
				}
				return
			}
			if w.Code == http.StatusForbidden {
				t.Fatalf("同源/无 Origin 被误拒: %s", w.Body.String())
			}
			if len(RecentAudit(auditRingCap)) != before {
				t.Error("放行分支不应写 ws_upgrade_denied 审计")
			}
		})
	}
}

// TestMessageRateLimit 覆盖消息发送令牌桶：突发 5 条后第 6 条 429 + Retry-After；
// 限流后不触达发送；审计目标脱敏且不含正文；等待补充令牌后恢复。
func TestMessageRateLimit(t *testing.T) {
	resetRateLimitersForTest()
	ResetAuditForTest()
	t.Cleanup(func() {
		resetRateLimitersForTest()
		ResetAuditForTest()
	})

	base := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	now := base
	nowFunc = func() time.Time { return now }

	gin.SetMode(gin.TestMode)
	isolateIDMap(t)
	mock := &mockMessagesOpenAPI{msgID: "mock-id"}
	send := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/webui/api/1/messages",
			strings.NewReader(`{"target_type":"c2c","target":"oUserOpenID123","content":"secret-body"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.RemoteAddr = "198.51.100.20:5000"
		HandleMessagesRequest(c, mock)
		return w
	}

	for i := 0; i < int(messageBurst); i++ {
		w := send()
		if w.Code != http.StatusOK {
			t.Fatalf("第 %d 条 = %d, 期望 200 (body=%s)", i+1, w.Code, w.Body.String())
		}
	}
	if mock.totalCalls() != 5 {
		t.Fatalf("发送调用 = %d, 期望 5", mock.totalCalls())
	}
	w := send()
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("突发耗尽后 = %d, 期望 429 (body=%s)", w.Code, w.Body.String())
	}
	if ra := w.Header().Get("Retry-After"); func() bool { n, err := strconv.Atoi(ra); return err != nil || n <= 0 }() {
		t.Errorf("Retry-After = %q, 期望正秒数", w.Header().Get("Retry-After"))
	}
	if m := decodeJSONBody(t, w); m["code"] != float64(429) {
		t.Errorf("429 体 = %v, 期望 code=429", m)
	}
	if mock.totalCalls() != 5 {
		t.Errorf("限流后仍触达发送: %d 次", mock.totalCalls())
	}

	okSend, limited := 0, 0
	for _, e := range RecentAudit(auditRingCap) {
		if strings.Contains(e.Target, "oUserOpenID123") || strings.Contains(e.Target, "secret-body") ||
			strings.Contains(e.Result, "secret-body") {
			t.Errorf("审计泄露完整目标或正文: %+v", e)
		}
		switch e.Action {
		case "message_send":
			okSend++
			if e.Target != "c2c:oUse***" {
				t.Errorf("message_send target = %q, 期望 c2c:oUse***", e.Target)
			}
		case "message_rate_limited":
			limited++
		}
	}
	if okSend != 5 || limited != 1 {
		t.Errorf("审计 message_send=%d message_rate_limited=%d, 期望 5/1", okSend, limited)
	}

	now = base.Add(4 * time.Second)
	if w := send(); w.Code != http.StatusOK {
		t.Errorf("补充令牌后 = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
	}
}
