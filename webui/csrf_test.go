package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/config"
)

// csrf_test.go — CSRF 中间件与同源校验：缺失/错误 403、正确通过、login 豁免、GET 豁免。

func TestCSRFMiddleware(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)
	r := newWebuiTestRouter(nil)

	ck, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	const token = "b0b1b2b3b4b5b6b7b8b9babbbcbdbebf"
	authCookies := []*http.Cookie{loginCookie(ck), csrfCookie(token)}
	devicesPath := "/webui/api/" + config.GetAppIDStr() + "/devices"
	revokePath := "/webui/api/sessions/revoke-all"
	configPath := "/webui/api/" + config.GetAppIDStr() + "/config"

	t.Run("GET 豁免 CSRF", func(t *testing.T) {
		w := serveTestRequest(r, http.MethodGet, devicesPath, "", []*http.Cookie{loginCookie(ck)}, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
		}
	})

	t.Run("POST 缺 X-CSRF-Token → 403", func(t *testing.T) {
		w := serveTestRequest(r, http.MethodPost, revokePath, "", authCookies, nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("缺头 = %d, 期望 403 (body=%s)", w.Code, w.Body.String())
		}
		if m := decodeJSONBody(t, w); m["error"] != "csrf token mismatch" {
			t.Errorf("403 体 = %v, 期望 error=csrf token mismatch", m)
		}
	})

	t.Run("POST 错误 X-CSRF-Token → 403", func(t *testing.T) {
		w := serveTestRequest(r, http.MethodPost, revokePath, "", authCookies, map[string]string{csrfHeaderName: token + "x"})
		if w.Code != http.StatusForbidden {
			t.Fatalf("错头 = %d, 期望 403", w.Code)
		}
		if m := decodeJSONBody(t, w); m["error"] != "csrf token mismatch" {
			t.Errorf("403 体 = %v", m)
		}
	})

	t.Run("POST 缺 csrf_token cookie → 403", func(t *testing.T) {
		w := serveTestRequest(r, http.MethodPost, revokePath, "", []*http.Cookie{loginCookie(ck)},
			map[string]string{csrfHeaderName: token})
		if w.Code != http.StatusForbidden {
			t.Fatalf("缺 cookie = %d, 期望 403", w.Code)
		}
	})

	t.Run("PATCH/DELETE/PUT 缺 CSRF → 403", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPut} {
			w := serveTestRequest(r, method, configPath, `{"content":""}`,
				[]*http.Cookie{loginCookie(ck), csrfCookie(token)}, nil)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s 缺 CSRF = %d, 期望 403", method, w.Code)
			}
		}
	})

	t.Run("POST 正确 X-CSRF-Token → 通过", func(t *testing.T) {
		w := serveTestRequest(r, http.MethodPost, revokePath, "", authCookies,
			map[string]string{csrfHeaderName: token})
		if w.Code != http.StatusOK {
			t.Fatalf("正确 CSRF = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
		}
	})

	t.Run("login POST 豁免 CSRF", func(t *testing.T) {
		// 不强求 200：关键在于未被 CSRF 403 拦截（nil-config 下凭据为空串 → 401）
		w := serveTestRequest(r, http.MethodPost, "/webui/api/login", `{"username":"x","password":"y"}`, nil, nil)
		if w.Code == http.StatusForbidden {
			t.Fatalf("login 被 CSRF 拦截: %s", w.Body.String())
		}
		if w.Code != http.StatusUnauthorized {
			t.Errorf("login nil-config = %d, 期望 401", w.Code)
		}
	})
}

func TestOriginCheck(t *testing.T) {
	initCookieDBForTest(t)
	r := newWebuiTestRouter(nil)
	ck, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdef"
	authCookies := []*http.Cookie{loginCookie(ck), csrfCookie(token)}

	// 跨源 POST（即使 CSRF 正确）→ 403
	w := serveTestRequest(r, http.MethodPost, "/webui/api/sessions/revoke-all", "", authCookies, map[string]string{
		csrfHeaderName: token,
		"Origin":       "http://evil.example",
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("跨源 POST = %d, 期望 403 (body=%s)", w.Code, w.Body.String())
	}
	if m := decodeJSONBody(t, w); m["error"] != "origin mismatch" {
		t.Errorf("403 体 = %v, 期望 error=origin mismatch", m)
	}

	// 跨源 GET 也拒绝（Origin 校验先于鉴权/CSRF）
	w = serveTestRequest(r, http.MethodGet, "/webui/api/"+config.GetAppIDStr()+"/devices", "",
		[]*http.Cookie{loginCookie(ck)}, map[string]string{"Origin": "http://evil.example"})
	if w.Code != http.StatusForbidden {
		t.Errorf("跨源 GET = %d, 期望 403", w.Code)
	}

	// 同源 POST（Host=example.com，Origin=http://example.com）→ 通过并撤销全部 cookie（放最后）
	req := httptest.NewRequest(http.MethodPost, "/webui/api/sessions/revoke-all", nil)
	for _, ck := range authCookies {
		req.AddCookie(ck)
	}
	req.Header.Set(csrfHeaderName, token)
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("同源 POST = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
	}
}
