package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tencent-connect/botgo/openapi"
)

// newGenericDispatchRouter 构建只挂 CombinedMiddleware 的 NoRoute 路由（与 main.go 的 http_address 同形）。
func newGenericDispatchRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.NoRoute(CombinedMiddleware(
		func() openapi.OpenAPI { return nil },
		func() openapi.OpenAPI { return nil },
	))
	return r
}

func decodeReply(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var got map[string]interface{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("回执不是合法 JSON: %v (%s)", err, body)
	}
	return got
}

// TestGenericDispatchRegisteredAction 通用分发：原先 404 的已注册 action（如 get_group_announces）
// 现在经 callapi 分发并拿到 OneBot 风格回执（缺 group_id → 1400 校验回执，不触碰上游 API）。
func TestGenericDispatchRegisteredAction(t *testing.T) {
	r := newGenericDispatchRouter()
	req := httptest.NewRequest(http.MethodPost, "/get_group_announces", strings.NewReader(`{"echo":"e-flat"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	got := decodeReply(t, w.Body.Bytes())
	if got["retcode"] != float64(1400) {
		t.Fatalf("retcode = %v, want 1400 (%s)", got["retcode"], w.Body.String())
	}
	if got["status"] != "failed" {
		t.Fatalf("status = %v, want failed", got["status"])
	}
	if got["echo"] != "e-flat" {
		t.Fatalf("echo 应回显平铺请求体里的 echo: %v", got["echo"])
	}
}

// TestGenericDispatchEnvelopeForm 信封形态 {"params":{...},"echo":...} 也走通用分发。
func TestGenericDispatchEnvelopeForm(t *testing.T) {
	r := newGenericDispatchRouter()
	req := httptest.NewRequest(http.MethodPost, "/get_group_announces", strings.NewReader(`{"params":{},"echo":"e-env"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	got := decodeReply(t, w.Body.Bytes())
	if got["retcode"] != float64(1400) || got["echo"] != "e-env" {
		t.Fatalf("信封形态分发异常: %s", w.Body.String())
	}
}

// TestGenericDispatchGETQuery GET ?echo=... 走 query 参数路径。
func TestGenericDispatchGETQuery(t *testing.T) {
	r := newGenericDispatchRouter()
	req := httptest.NewRequest(http.MethodGet, "/get_group_announces?echo=g-query", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	got := decodeReply(t, w.Body.Bytes())
	if got["retcode"] != float64(1400) || got["echo"] != "g-query" {
		t.Fatalf("GET query 分发异常: %s", w.Body.String())
	}
}

// TestGenericDispatchUnknownActionKeeps404 未注册 action 保持原 404 语义。
func TestGenericDispatchUnknownActionKeeps404(t *testing.T) {
	r := newGenericDispatchRouter()
	req := httptest.NewRequest(http.MethodPost, "/definitely_not_an_action", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", w.Code, w.Body.String())
	}
}
