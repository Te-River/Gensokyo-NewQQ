package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hoshinonyaruko/gensokyo/config"
)

// security_extra_test.go — 返修补测：反代 Host 改写同源校验、审计截断、登录输入上限、
// 配置备份/恢复/差异预览端点。

func TestOriginForwardedHostTrustedOnlyFromLoopback(t *testing.T) {
	initCookieDBForTest(t)
	r := newWebuiTestRouter(nil)

	newReq := func(remoteAddr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:15630/webui/api/check-login-status", nil)
		req.Host = "127.0.0.1:15630"
		req.RemoteAddr = remoteAddr
		req.Header.Set("Origin", "https://bot.example.com")
		req.Header.Set("X-Forwarded-Host", "bot.example.com")
		req.Header.Set("X-Forwarded-Proto", "https") // 反代终止 TLS 时的标准头，用于缺省端口推断
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	if w := newReq("127.0.0.1:5555"); w.Code != http.StatusOK {
		t.Fatalf("回环代理 + X-Forwarded-Host 匹配 Origin 应放行, got %d (%s)", w.Code, w.Body.String())
	}
	if w := newReq("203.0.113.5:5555"); w.Code != http.StatusForbidden {
		t.Fatalf("非回环来源伪造 X-Forwarded-Host 应 403, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestAuditTruncatesLongFields(t *testing.T) {
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	longUser := strings.Repeat("u", 1<<20) // ~1MiB 攻击者可控 username
	Audit("127.0.0.1", "login_failed", longUser, strings.Repeat("r", 1000))

	entries := RecentAudit(10)
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(entries))
	}
	for name, v := range map[string]string{
		"ip": entries[0].IP, "action": entries[0].Action, "target": entries[0].Target, "result": entries[0].Result,
	} {
		if n := utf8.RuneCountInString(v); n > auditFieldMaxRunes {
			t.Fatalf("audit field %s 未截断: %d runes > %d", name, n, auditFieldMaxRunes)
		}
	}
}

func TestLoginRejectsOversizedCredentials(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	resetRateLimitersForTest()
	t.Cleanup(func() {
		ResetAuditForTest()
		resetRateLimitersForTest()
	})

	r := newWebuiTestRouter(nil)
	body, _ := json.Marshal(map[string]string{
		"username": strings.Repeat("a", 1024),
		"password": "x",
	})
	w := serveTestRequest(r, http.MethodPost, "/webui/api/login", string(body), nil, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超长 username 应 400, got %d (%s)", w.Code, w.Body.String())
	}
	for _, e := range RecentAudit(10) {
		if utf8.RuneCountInString(e.Target) > auditFieldMaxRunes {
			t.Fatalf("审计 target 未截断: %d runes", utf8.RuneCountInString(e.Target))
		}
	}
}

func TestConfigBackupPreviewRestoreEndpoints(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yml")
	original := "version: 2\nsettings:\n  app_id: 12345\n  port: \"15630\"\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	origPath := configFilePath
	SetConfigPath(cfgPath)
	t.Cleanup(func() { SetConfigPath(origPath) })

	r := newWebuiTestRouter(nil)
	login, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	const csrf = "csrf-extra-test"
	auth := []*http.Cookie{loginCookie(login), csrfCookie(csrf)}
	hdr := map[string]string{csrfHeaderName: csrf}
	base := "/webui/api/" + config.GetAppIDStr() + "/config"

	// 1) 初始备份列表为空
	w := serveTestRequest(r, http.MethodGet, base+"/backups", "", auth, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET backups = %d (%s)", w.Code, w.Body.String())
	}
	var listResp struct {
		Backups []configBackupResponse `json:"backups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Backups) != 0 {
		t.Fatalf("初始 backups 应为 []: %v %s", err, w.Body.String())
	}

	// 2) 创建备份（POST 非安全方法需 CSRF）
	if w := serveTestRequest(r, http.MethodPost, base+"/backups", "", auth, nil); w.Code != http.StatusForbidden {
		t.Fatalf("缺 CSRF 创建备份应 403, got %d", w.Code)
	}
	w = serveTestRequest(r, http.MethodPost, base+"/backups", "", auth, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("POST backups = %d (%s)", w.Code, w.Body.String())
	}
	var created struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Name == "" {
		t.Fatalf("创建备份响应异常: %v %s", err, w.Body.String())
	}
	w = serveTestRequest(r, http.MethodGet, base+"/backups", "", auth, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Backups) != 1 {
		t.Fatalf("创建后 backups 应 1 条: %v %s", err, w.Body.String())
	}

	// 3) 差异预览（只读）
	previewBody, _ := json.Marshal(map[string]string{
		"content": "version: 2\nsettings:\n  app_id: 12345\n  port: \"15631\"\n",
	})
	w = serveTestRequest(r, http.MethodPost, base+"/preview", string(previewBody), auth, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("POST preview = %d (%s)", w.Code, w.Body.String())
	}
	var preview struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || !strings.Contains(preview.Diff, "15631") {
		t.Fatalf("preview diff 异常: %v %s", err, w.Body.String())
	}
	if cur, _ := os.ReadFile(cfgPath); string(cur) != original {
		t.Fatal("preview 不应写盘")
	}

	// 4) 破坏配置后从备份恢复
	if err := os.WriteFile(cfgPath, []byte("version: 2\nsettings: [broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	restoreBody, _ := json.Marshal(map[string]string{"name": created.Name})
	w = serveTestRequest(r, http.MethodPost, base+"/restore", string(restoreBody), auth, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("POST restore = %d (%s)", w.Code, w.Body.String())
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != original {
		t.Fatalf("恢复后内容不符:\n got=%q", got)
	}

	// 5) 非法备份名 → 400
	badBody, _ := json.Marshal(map[string]string{"name": "../evil"})
	if w := serveTestRequest(r, http.MethodPost, base+"/restore", string(badBody), auth, hdr); w.Code != http.StatusBadRequest {
		t.Fatalf("非法备份名应 400, got %d (%s)", w.Code, w.Body.String())
	}
}
