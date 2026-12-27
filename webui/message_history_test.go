package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/tencent-connect/botgo/openapi"
)

// message_history_test.go — 消息台持久会话历史契约测试（写/读/裁剪/持久/鉴权）。
// 测试串行执行（禁用 t.Parallel）：historyDB 与 cookie.db 均为包级全局；
// 会话历史库每用例在独立临时目录打开并在清理时关闭，避免跨用例/跨目录串数据。

func newHistoryRequest(target string) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/webui/api/1/messages/history"+target, nil)
	return c, w
}

// historyItems 解包 200 体 data.items / data.total。
func historyItems(t *testing.T, m map[string]any) ([]map[string]any, int) {
	t.Helper()
	data, ok := m["data"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺 data 对象: %v", m)
	}
	raw, ok := data["items"].([]any)
	if !ok {
		t.Fatalf("data.items 不是数组: %v", data["items"])
	}
	items := make([]map[string]any, len(raw))
	for i, it := range raw {
		items[i], _ = it.(map[string]any)
	}
	total, _ := data["total"].(float64)
	return items, int(total)
}

// TestMessageHistoryWriteReadAndPersist 覆盖 写/读/持久：收发入环、字段形状、ts 升序、
// 联系人隔离、未知联系人空数组、关库重开后记录仍在。
func TestMessageHistoryWriteReadAndPersist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	InitializeMessageHistoryDB()
	closed := false
	defer func() {
		if !closed {
			CloseMessageHistoryDB()
		}
	}()

	if err := RecordInboundMessage("c2c", "oUserA", "hello", time.Now().UnixMilli()); err != nil {
		t.Fatalf("RecordInboundMessage: %v", err)
	}
	if err := RecordOutboundMessage("c2c", "oUserA", "world"); err != nil {
		t.Fatalf("RecordOutboundMessage: %v", err)
	}
	if err := RecordInboundMessage("group", "gGroupB", "group hi", time.Now().UnixMilli()); err != nil {
		t.Fatalf("RecordInboundMessage group: %v", err)
	}
	// 空内容不落库
	if err := RecordInboundMessage("c2c", "oUserA", "", time.Now().UnixMilli()); err != nil {
		t.Errorf("空内容应静默跳过: %v", err)
	}

	checkC2C := func() {
		t.Helper()
		c, w := newHistoryRequest("?target_type=c2c&target=oUserA")
		HandleMessageHistory(c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
		}
		m := decodeJSONBody(t, w)
		if m["code"] != float64(0) || m["message"] != "ok" {
			t.Fatalf("200 体 = %v, want code=0 message=ok", m)
		}
		items, total := historyItems(t, m)
		if total != 2 || len(items) != 2 {
			t.Fatalf("total=%d len=%d, want 2/2", total, len(items))
		}
		if items[0]["direction"] != "in" || items[0]["content"] != "hello" ||
			items[1]["direction"] != "out" || items[1]["content"] != "world" {
			t.Errorf("顺序/方向/内容不对: %v", items)
		}
		if items[0]["target_type"] != "c2c" || items[0]["target"] != "oUserA" ||
			items[1]["target_type"] != "c2c" || items[1]["target"] != "oUserA" {
			t.Errorf("target 字段不对: %v", items)
		}
		ts1, _ := items[0]["ts"].(float64)
		ts2, _ := items[1]["ts"].(float64)
		if ts1 <= 0 || ts2 < ts1 {
			t.Errorf("ts 应为毫秒级非降序: %v %v", ts1, ts2)
		}
		id1, _ := items[0]["id"].(float64)
		id2, _ := items[1]["id"].(float64)
		if id1 != 1 || id2 != 2 {
			t.Errorf("id 应自增 1,2: %v %v", id1, id2)
		}
	}
	checkC2C()

	// 群会话与私聊隔离
	c, w := newHistoryRequest("?target_type=group&target=gGroupB")
	HandleMessageHistory(c)
	m := decodeJSONBody(t, w)
	items, total := historyItems(t, m)
	if total != 1 || len(items) != 1 || items[0]["direction"] != "in" || items[0]["content"] != "group hi" {
		t.Errorf("group 会话 = total %d items %v", total, items)
	}

	// 未知联系人 → 200 空数组 + total 0
	c, w = newHistoryRequest("?target_type=c2c&target=oNobody")
	HandleMessageHistory(c)
	m = decodeJSONBody(t, w)
	items, total = historyItems(t, m)
	if total != 0 || len(items) != 0 {
		t.Errorf("空联系人形状 = total %d items %v, want 0/[]", total, items)
	}

	// 持久化：关库重开后记录仍在
	CloseMessageHistoryDB()
	closed = true
	InitializeMessageHistoryDB()
	closed = false
	checkC2C()
}

// TestMessageHistoryRingCapAndLimit 覆盖裁剪与 limit 契约：每联系人环 200 条（淘汰最旧）、
// 默认 limit 100、>200 静默 clamp、limit 取最近 N 条且 ts 升序、total 为环内总数。
func TestMessageHistoryRingCapAndLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	InitializeMessageHistoryDB()
	t.Cleanup(CloseMessageHistoryDB)

	const extra = 5
	for i := 0; i < messageHistoryRingCap+extra; i++ {
		if err := RecordOutboundMessage("c2c", "oRing", fmt.Sprintf("m%d", i)); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if err := RecordInboundMessage("c2c", "oOther", "other", time.Now().UnixMilli()); err != nil {
		t.Fatalf("record other: %v", err)
	}

	get := func(query string) ([]map[string]any, int) {
		t.Helper()
		c, w := newHistoryRequest(query)
		HandleMessageHistory(c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d (body=%s)", w.Code, w.Body.String())
		}
		return historyItems(t, decodeJSONBody(t, w))
	}

	// 裁剪：只剩最近 200 条 m5..m204，总数仍报环内总数 200
	items, total := get("?target_type=c2c&target=oRing&limit=200")
	if total != messageHistoryRingCap || len(items) != messageHistoryRingCap {
		t.Fatalf("裁剪后 total=%d len=%d, want %d", total, len(items), messageHistoryRingCap)
	}
	if items[0]["content"] != fmt.Sprintf("m%d", extra) ||
		items[len(items)-1]["content"] != fmt.Sprintf("m%d", messageHistoryRingCap+extra-1) {
		t.Errorf("裁剪边界 = %v .. %v", items[0]["content"], items[len(items)-1]["content"])
	}
	if items[0]["id"] != float64(extra+1) {
		t.Errorf("裁剪后首条 id = %v, want %d（自增序号随裁剪保持单调）", items[0]["id"], extra+1)
	}
	for i := 1; i < len(items); i++ {
		prev, _ := items[i-1]["ts"].(float64)
		cur, _ := items[i]["ts"].(float64)
		if cur < prev {
			t.Fatalf("items[%d].ts=%v 小于前一条 %v", i, cur, prev)
		}
	}

	// 默认 limit=100：返回最近 100 条，total 仍是环内总数
	items, total = get("?target_type=c2c&target=oRing")
	if total != messageHistoryRingCap || len(items) != messageHistoryDefaultLimit {
		t.Fatalf("默认 limit: total=%d len=%d, want %d/%d", total, len(items), messageHistoryRingCap, messageHistoryDefaultLimit)
	}
	if items[0]["content"] != fmt.Sprintf("m%d", messageHistoryRingCap+extra-messageHistoryDefaultLimit) {
		t.Errorf("默认 limit 首条 = %v", items[0]["content"])
	}

	// limit>200 静默 clamp 200
	items, _ = get("?target_type=c2c&target=oRing&limit=999")
	if len(items) != messageHistoryMaxLimit {
		t.Errorf("limit=999 应 clamp 200，实际 %d", len(items))
	}

	// limit=3 取最近 3 条，仍升序
	items, _ = get("?target_type=c2c&target=oRing&limit=3")
	if len(items) != 3 ||
		items[0]["content"] != fmt.Sprintf("m%d", messageHistoryRingCap+extra-3) ||
		items[2]["content"] != fmt.Sprintf("m%d", messageHistoryRingCap+extra-1) {
		t.Errorf("limit=3 = %v", items)
	}

	// 其他联系人不受裁剪影响
	items, total = get("?target_type=c2c&target=oOther")
	if total != 1 || len(items) != 1 || items[0]["content"] != "other" {
		t.Errorf("oOther = total %d items %v", total, items)
	}
}

// TestMessageHistoryValidationAndUnavailable 覆盖 400 校验分支与库未初始化 503。
func TestMessageHistoryValidationAndUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	InitializeMessageHistoryDB()
	t.Cleanup(CloseMessageHistoryDB)

	cases := []struct{ name, query string }{
		{"缺 target_type", "?target=oUser"},
		{"target_type 非法", "?target_type=dm&target=oUser"},
		{"缺 target", "?target_type=c2c"},
		{"target 空白", "?target_type=c2c&target=%20%20"},
		{"limit=0", "?target_type=c2c&target=oUser&limit=0"},
		{"limit=abc", "?target_type=c2c&target=oUser&limit=abc"},
		{"limit=-1", "?target_type=c2c&target=oUser&limit=-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newHistoryRequest(tc.query)
			HandleMessageHistory(c)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", w.Code, w.Body.String())
			}
			m := decodeJSONBody(t, w)
			if m["code"] != float64(400) {
				t.Errorf("400 错误体 = %v, want code=400", m)
			}
			if msg, _ := m["message"].(string); msg == "" {
				t.Errorf("400 错误体 message 为空: %v", m)
			}
		})
	}

	// 库未初始化 → 503 统一错误体；写入返回错误
	CloseMessageHistoryDB()
	c, w := newHistoryRequest("?target_type=c2c&target=oUser")
	HandleMessageHistory(c)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["code"] != float64(503) || m["message"] != "message history store unavailable" {
		t.Errorf("503 错误体 = %v", m)
	}
	if err := RecordInboundMessage("c2c", "oUser", "hi", time.Now().UnixMilli()); err == nil {
		t.Error("库未初始化时 RecordInboundMessage 应返回错误")
	}
	if err := RecordOutboundMessage("c2c", "oUser", "hi"); err == nil {
		t.Error("库未初始化时 RecordOutboundMessage 应返回错误")
	}
}

// TestMessageHistoryVirtualIDQuery 覆盖 target 虚拟 ID 兼容：记录按 OpenID 落键，
// 纯数字虚拟 ID 查询经 idmap 反查后命中同一会话（与 POST messages 同口径）。
func TestMessageHistoryVirtualIDQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	chdirIsolatedDir(t) // idmap 惰性开库 bbolt 锁持有至进程退出，不能用 t.TempDir 自动清理
	InitializeMessageHistoryDB()
	t.Cleanup(CloseMessageHistoryDB)

	const openid = "openid-history-virt-user"
	virtualID, err := idmap.StoreUserID(openid)
	if err != nil {
		t.Fatalf("seed idmap: %v", err)
	}
	t.Cleanup(func() {
		if _, err := idmap.ForceUnbindID(openid); err != nil {
			t.Errorf("cleanup idmap: %v", err)
		}
	})

	if err := RecordInboundMessage("c2c", openid, "from user", time.Now().UnixMilli()); err != nil {
		t.Fatalf("record: %v", err)
	}
	c, w := newHistoryRequest("?target_type=c2c&target=" + strconv.FormatInt(virtualID, 10))
	HandleMessageHistory(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (body=%s)", w.Code, w.Body.String())
	}
	items, total := historyItems(t, decodeJSONBody(t, w))
	if total != 1 || len(items) != 1 || items[0]["content"] != "from user" {
		t.Errorf("虚拟 ID 查询 = total %d items %v, want 1 条", total, items)
	}
}

// TestMessageHistoryAuth 覆盖鉴权：经 CombinedMiddleware 路由，无/非法 cookie → 401，
// 合法 cookie → 进入 HandleMessageHistory 回 200。
func TestMessageHistoryAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	InitializeMessageHistoryDB()
	t.Cleanup(CloseMessageHistoryDB)
	InitializeDB()
	t.Cleanup(func() {
		CloseDB()
		db = nil
	})

	cookie, err := GenerateCookie()
	if err != nil {
		t.Fatalf("GenerateCookie: %v", err)
	}

	r := gin.New()
	g := r.Group("/webui")
	g.GET("/*filepath", CombinedMiddleware(func() openapi.OpenAPI { return nil }))
	path := "/webui/api/" + config.GetAppIDStr() + "/messages/history?target_type=c2c&target=oAuth"

	// 无 cookie → 401
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无 cookie = %d, want 401", w.Code)
	}

	// 非法 cookie → 401
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "login_cookie", Value: "not-a-valid-cookie"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("非法 cookie = %d, want 401", w.Code)
	}

	// 合法 cookie → 200
	req = httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "login_cookie", Value: cookie})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("合法 cookie = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if body["code"] != float64(0) || body["message"] != "ok" {
		t.Errorf("200 体 = %v, want code=0 message=ok", body)
	}
}
