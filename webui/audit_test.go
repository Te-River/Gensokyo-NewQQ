package webui

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hoshinonyaruko/gensokyo/config"
)

// audit_test.go — 管理操作审计环形缓冲（容量 500、最旧淘汰、旧→新顺序）与查询端点。

func TestAuditRingCapAndOrder(t *testing.T) {
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	total := auditRingCap + 50
	for i := 0; i < total; i++ {
		Audit("10.0.0.1", "config_save", fmt.Sprintf("t-%d", i), "ok")
	}

	all := RecentAudit(auditRingCap)
	if len(all) != auditRingCap {
		t.Fatalf("RecentAudit 长度 = %d, 期望 %d", len(all), auditRingCap)
	}
	if all[0].Target != "t-50" {
		t.Errorf("最旧条目 = %q, 期望 t-50（前 50 条应被淘汰）", all[0].Target)
	}
	if last := all[len(all)-1]; last.Target != fmt.Sprintf("t-%d", total-1) || last.Action != "config_save" || last.IP != "10.0.0.1" || last.Result != "ok" {
		t.Errorf("最新条目 = %+v", last)
	}
	for i := 1; i < len(all); i++ {
		if all[i].Time.Before(all[i-1].Time) {
			t.Fatalf("审计顺序非旧→新: %v 在 %v 之后", all[i].Time, all[i-1].Time)
		}
	}

	last10 := RecentAudit(10)
	if len(last10) != 10 || last10[0].Target != fmt.Sprintf("t-%d", total-10) || last10[9].Target != fmt.Sprintf("t-%d", total-1) {
		t.Errorf("RecentAudit(10) = %d 条, 首=%q 尾=%q", len(last10), last10[0].Target, last10[len(last10)-1].Target)
	}
	if got := RecentAudit(0); len(got) != 0 {
		t.Errorf("RecentAudit(0) = %d 条, 期望空", len(got))
	}
	if got := RecentAudit(-5); len(got) != 0 {
		t.Errorf("RecentAudit(-5) = %d 条, 期望空", len(got))
	}

	// 返回副本：调用方修改不应污染内部环形缓冲
	all[0].Target = "mutated"
	if RecentAudit(auditRingCap)[0].Target == "mutated" {
		t.Error("RecentAudit 应返回副本")
	}
}

func TestAuditEndpoint(t *testing.T) {
	initCookieDBForTest(t)
	ResetAuditForTest()
	t.Cleanup(ResetAuditForTest)

	r := newWebuiTestRouter(nil)
	for i := 0; i < 5; i++ {
		Audit("10.0.0.7", "login_failed", "user", "invalid credentials")
	}
	ck, err := GenerateCookie()
	if err != nil {
		t.Fatal(err)
	}
	path := "/webui/api/" + config.GetAppIDStr() + "/audit"

	if w := serveTestRequest(r, http.MethodGet, path, "", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 audit = %d, 期望 401", w.Code)
	}

	w := serveTestRequest(r, http.MethodGet, path+"?limit=2", "", []*http.Cookie{loginCookie(ck)}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("audit = %d, 期望 200 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	entries, ok := m["entries"].([]any)
	if !ok || len(entries) != 2 {
		t.Fatalf("entries = %v (%T), 期望 2 条", m["entries"], m["entries"])
	}
	e0, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatalf("entry 形状 = %T, 期望 object", entries[0])
	}
	for _, key := range []string{"time", "ip", "action", "target", "result"} {
		if _, ok := e0[key]; !ok {
			t.Errorf("审计条目缺少字段 %q", key)
		}
	}
	if e0["action"] != "login_failed" || e0["ip"] != "10.0.0.7" || e0["target"] != "user" || e0["result"] != "invalid credentials" {
		t.Errorf("审计条目 = %v", e0)
	}
	ts, _ := e0["time"].(string)
	if _, err := time.Parse(time.RFC3339, ts); err != nil {
		t.Errorf("time 非 RFC3339: %q (%v)", ts, err)
	}

	for _, q := range []string{"?limit=abc", "?limit=0", "?limit=-1"} {
		w := serveTestRequest(r, http.MethodGet, path+q, "", []*http.Cookie{loginCookie(ck)}, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, 期望 400", q, w.Code)
		}
		if m := decodeJSONBody(t, w); m["code"] != float64(400) || m["message"] != "invalid limit" {
			t.Errorf("%s 错误体 = %v", q, m)
		}
	}
}
