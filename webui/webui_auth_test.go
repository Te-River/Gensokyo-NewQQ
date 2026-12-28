package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/template"
)

// webui_auth_test.go — 需要已加载配置的认证集成测试。
// 文件名排序在 sessions_test.go 之后：sessions_test.go 前置用例依赖 nil-config 前提，
// 本文件自行加载临时配置，不影响其之前的用例。

func loadAuthTestConfig(t *testing.T, username, password string) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	cfg := template.ConfigTemplate
	for _, r := range []struct{ old, replacement string }{
		{`ws_address: ["ws://<YOUR_WS_ADDRESS>:<YOUR_WS_PORT>"]`, "ws_address: []"},
		{"app_id: 12345", "app_id: 987654"},
		{`server_user_name: ""`, `server_user_name: "` + username + `"`},
		{`server_user_password: ""`, `server_user_password: "` + password + `"`},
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
}

// TestCheckCredentialsConstantTimeSemantics 冒烟常量时间比较不改变语义：仅完全一致的
// 用户名与密码通过，大小写/前缀/超长/改变长度/Unicode 均拒绝。
func TestCheckCredentialsConstantTimeSemantics(t *testing.T) {
	loadAuthTestConfig(t, "tester", "S3cret-pass")
	cases := []struct {
		name, user, pass string
		want             bool
	}{
		{"正确凭据", "tester", "S3cret-pass", true},
		{"用户名大小写不同", "Tester", "S3cret-pass", false},
		{"密码大小写不同", "tester", "s3cret-pass", false},
		{"密码前缀", "tester", "S3cret", false},
		{"密码超长", "tester", "S3cret-pass-plus", false},
		{"用户名超长", "tester-x", "S3cret-pass", false},
		{"密码含 Unicode 且长度不同", "tester", "密码密码密码密码", false},
		{"空凭据", "", "", false},
		{"正确密码错用户名", "admin", "S3cret-pass", false},
	}
	for _, tc := range cases {
		if got := checkCredentials(tc.user, tc.pass); got != tc.want {
			t.Errorf("%s: checkCredentials(%q, %q) = %v, 期望 %v", tc.name, tc.user, tc.pass, got, tc.want)
		}
	}
}

// TestLoginSuccessCookieAndReset 覆盖登录全链路：失败 4 次后可成功登录；成功响应只含
// {"isLoggedIn":true}；login_cookie（HttpOnly/SameSite=Lax/MaxAge=24h）与 csrf_token
// （非 HttpOnly）属性齐全；成功清零失败计数；X-Forwarded-Proto:https 时 Secure。
func TestLoginSuccessCookieAndReset(t *testing.T) {
	const username, password = "tester", "S3cret-pass"
	loadAuthTestConfig(t, username, password)
	initCookieDBForTest(t)
	resetRateLimitersForTest()
	ResetAuditForTest()
	t.Cleanup(func() {
		resetRateLimitersForTest()
		ResetAuditForTest()
	})
	r := newWebuiTestRouter(nil)

	login := func(ip, user, pass string, headers map[string]string) *httptest.ResponseRecorder {
		body := `{"username":` + jsonString(user) + `,"password":` + jsonString(pass) + `}`
		req := httptest.NewRequest(http.MethodPost, "/webui/api/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip + ":40000"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	for i := 0; i < loginMaxFailures-1; i++ {
		w := login("203.0.113.5", username, "wrong-pass", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误密码 = %d, 期望 401", i+1, w.Code)
		}
		if m := decodeJSONBody(t, w); m["isLoggedIn"] != false {
			t.Errorf("401 体 = %v, 期望 isLoggedIn:false", m)
		}
	}

	w := login("203.0.113.5", username, password, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("正确登录 = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if len(m) != 1 || m["isLoggedIn"] != true {
		t.Errorf("登录响应 = %v, 期望仅 {isLoggedIn:true}", m)
	}
	lc := findSetCookie(w, loginCookieName)
	if lc == nil || lc.Value == "" {
		t.Fatal("缺少 login_cookie")
	}
	if !lc.HttpOnly || lc.SameSite != http.SameSiteLaxMode || lc.Path != "/" || lc.MaxAge != authCookieMaxAge || lc.Secure {
		t.Errorf("login_cookie 属性 = %+v", lc)
	}
	cc := findSetCookie(w, csrfCookieName)
	if cc == nil || cc.Value == "" || cc.HttpOnly || cc.SameSite != http.SameSiteLaxMode || cc.Path != "/" || cc.MaxAge != authCookieMaxAge {
		t.Errorf("csrf_token 属性 = %+v", cc)
	}

	foundSuccess := false
	for _, e := range RecentAudit(auditRingCap) {
		if e.Action == "login_success" && e.Target == maskLoginName(username) && e.Result == "ok" {
			foundSuccess = true
		}
		joined := e.IP + "|" + e.Action + "|" + e.Target + "|" + e.Result
		for _, secret := range []string{password, lc.Value, cc.Value} {
			if strings.Contains(joined, secret) {
				t.Errorf("审计泄露敏感信息: %+v", e)
			}
		}
	}
	if !foundSuccess {
		t.Error("缺少 login_success 审计")
	}

	// 成功清零计数：再失败 5 次仍 401，第 6 次才 429
	for i := 0; i < loginMaxFailures; i++ {
		w := login("203.0.113.5", username, "wrong-again", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("清零后第 %d 次失败 = %d, 期望 401", i+1, w.Code)
		}
	}
	if w := login("203.0.113.5", username, "wrong-again", nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("清零后再失败第 6 次 = %d, 期望 429", w.Code)
	}

	// X-Forwarded-Proto: https → 两个 cookie 均 Secure
	w = login("203.0.113.6", username, password, map[string]string{"X-Forwarded-Proto": "https"})
	if w.Code != http.StatusOK {
		t.Fatalf("https 登录 = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
	}
	for _, name := range []string{loginCookieName, csrfCookieName} {
		if ck := findSetCookie(w, name); ck == nil || !ck.Secure {
			t.Errorf("X-Forwarded-Proto=https 时 %s 应 Secure: %+v", name, ck)
		}
	}
}

// TestCheckLoginStatusIssuesCSRF 覆盖已登录但缺 csrf_token cookie 时补发 csrf_token；
// 已存在时不重发；补发 token 可用于非幂等请求（logout）。
func TestCheckLoginStatusIssuesCSRF(t *testing.T) {
	loadAuthTestConfig(t, "tester", "S3cret-pass")
	initCookieDBForTest(t)
	r := newWebuiTestRouter(nil)

	ck, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}

	w := serveTestRequest(r, http.MethodGet, "/webui/api/check-login-status", "", []*http.Cookie{loginCookie(ck)}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("check-login-status = %d, 期望 200", w.Code)
	}
	if m := decodeJSONBody(t, w); m["isLoggedIn"] != true {
		t.Errorf("体 = %v, 期望 isLoggedIn:true", m)
	}
	issued := findSetCookie(w, csrfCookieName)
	if issued == nil || len(issued.Value) != 64 || issued.HttpOnly || issued.SameSite != http.SameSiteLaxMode {
		t.Fatalf("未补发合法 csrf_token cookie: %+v", issued)
	}

	w = serveTestRequest(r, http.MethodGet, "/webui/api/check-login-status", "",
		[]*http.Cookie{loginCookie(ck), csrfCookie(issued.Value)}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("二次 check-login-status = %d, 期望 200", w.Code)
	}
	if again := findSetCookie(w, csrfCookieName); again != nil {
		t.Errorf("已有 csrf cookie 时不应重发: %+v", again)
	}

	w = serveTestRequest(r, http.MethodPost, "/webui/api/logout", "",
		[]*http.Cookie{loginCookie(ck), csrfCookie(issued.Value)},
		map[string]string{csrfHeaderName: issued.Value})
	if w.Code != http.StatusNoContent {
		t.Fatalf("用补发 token 注销 = %d, 期望 204 (body=%s)", w.Code, w.Body.String())
	}
}
