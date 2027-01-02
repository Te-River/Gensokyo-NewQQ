package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/idmap"
)

// isolateIDMap 关闭上一测试持有的 idmap 句柄并切换到全新临时目录；
// 测试结束按 LIFO 先关闭 bbolt 句柄，再恢复工作目录并清理临时目录，
// 避免 Windows 文件锁导致 TempDir 清理失败或同进程状态污染。
func isolateIDMap(t *testing.T) {
	t.Helper()
	idmap.CloseDB()
	t.Chdir(t.TempDir())
	t.Cleanup(idmap.CloseDB)
}

// data_test.go — webui 数据页端点契约测试（架构契约 §4.2-4.4）。
// 注意：sessions_test.go 的 nil-config 前提依赖本文件不加载 config（config.instance 为包级全局），
// 故这里全部 handler 直驱（cookie 鉴权由中间件级测试覆盖），测试串行执行（禁用 t.Parallel）。
// idmap 真实数据下的非空分页与 q 过滤归 tester 冒烟（§11）。

func newDataRequest(method, target string) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, nil)
	return c, w
}

func decodeJSONBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (body=%s)", err, w.Body.String())
	}
	return m
}

// TestHandleDataIdmapPagination 覆盖 §4.1/§4.2：默认分页、400 分支、size clamp、超范围 page、空数据形状。
func TestHandleDataIdmapPagination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	isolateIDMap(t)

	cases := []struct {
		name       string
		query      string
		wantStatus int
		wantSize   float64 // 仅 200 形状断言用
	}{
		{"默认分页空数据", "", http.StatusOK, 50},
		{"size>200 静默 clamp", "?size=500", http.StatusOK, 200},
		{"超范围 page 空 items", "?page=99", http.StatusOK, 50},
		{"回绕 page 空 items", "?page=4611686018427387906&size=4", http.StatusOK, 4},
		{"page=0 → 400", "?page=0", http.StatusBadRequest, 0},
		{"size=abc → 400", "?size=abc", http.StatusBadRequest, 0},
		{"size=0 → 400", "?size=0", http.StatusBadRequest, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newDataRequest(http.MethodGet, "/webui/api/1/data/idmap"+tc.query)
			HandleDataIdmap(c)
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", w.Code, tc.wantStatus, w.Body.String())
			}
			m := decodeJSONBody(t, w)
			if tc.wantStatus != http.StatusOK {
				if m["code"] != float64(tc.wantStatus) || m["message"] != "invalid page or size" {
					t.Errorf("400 错误体 = %v, want {code:%d,message:invalid page or size}", m, tc.wantStatus)
				}
				return
			}
			if m["size"] != tc.wantSize || m["total"] != float64(0) {
				t.Errorf("200 形状 = %v, want size=%v total=0", m, tc.wantSize)
			}
			items, ok := m["items"].([]any)
			if !ok || len(items) != 0 {
				t.Errorf("items 应为空数组 []，得到 %T/%v", m["items"], m["items"])
			}
		})
	}
}

// TestHandleDataEchoValidation 覆盖 §4.3：未知类别 400、分页 400、合法类别空数据 200。
func TestHandleDataEchoValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name         string
		query        string
		wantStatus   int
		wantMessage  string
		wantCategory string
		wantEmpty    bool
	}{
		{"未知类别 → 400", "?category=bogus", http.StatusBadRequest, "unknown category", "", false},
		{"page=abc → 400", "?category=cache&page=abc", http.StatusBadRequest, "invalid page or size", "", false},
		{"size=0 → 400", "?category=cache&size=0", http.StatusBadRequest, "invalid page or size", "", false},
		{"cache 可读 → 200", "?category=cache", http.StatusOK, "", "cache", false},
		{"counter 可读 → 200", "?category=counter", http.StatusOK, "", "counter", false},
		{"echo q 无命中 → 200 空 items", "?category=cache&q=nosuch", http.StatusOK, "", "cache", true},
		{"echo 回绕 page → 200 空 items", "?category=cache&page=4611686018427387906&size=4", http.StatusOK, "", "cache", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newDataRequest(http.MethodGet, "/webui/api/1/data/echo"+tc.query)
			HandleDataEcho(c)
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", w.Code, tc.wantStatus, w.Body.String())
			}
			m := decodeJSONBody(t, w)
			if tc.wantStatus != http.StatusOK {
				if m["code"] != float64(tc.wantStatus) || m["message"] != tc.wantMessage {
					t.Errorf("错误体 = %v, want message %q", m, tc.wantMessage)
				}
				return
			}
			if m["category"] != tc.wantCategory {
				t.Errorf("200 形状 = %v, want category=%s", m, tc.wantCategory)
			}
			if tc.wantEmpty && m["total"] != float64(0) {
				t.Errorf("200 形状 = %v, want total=0", m)
			}
			if _, ok := m["items"].([]any); !ok {
				t.Errorf("items 应为数组，得到 %T", m["items"])
			}
		})
	}
}

// TestHandleDataBotstatsUnavailable 覆盖 §4.4 错误体：测试进程从未调用 botstats.InitializeDB →
// db nil → 503 统一错误体（本文件不初始化 botstats DB，该前提在 webui 包内始终成立）。
func TestHandleDataBotstatsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	c, w := newDataRequest(http.MethodGet, "/webui/api/1/data/botstats")
	HandleDataBotstats(c)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["code"] != float64(503) || m["message"] != "stats store unavailable" {
		t.Errorf("503 错误体 = %v", m)
	}
}
