package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// uploadpic_size_test.go — 上传端点请求体大小限制回归：超限 413，未超限走原逻辑（非法 base64 → 400）。

func postUploadForm(t *testing.T, handler gin.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/uploadpic", handler)
	req := httptest.NewRequest(http.MethodPost, "/uploadpic", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestUploadBase64ImageHandlerRejectsOversizedBody(t *testing.T) {
	handler := UploadBase64ImageHandler(NewRateLimiter())

	big := "base64Image=" + strings.Repeat("A", int(maxUploadFormBytes)+1024)
	if w := postUploadForm(t, handler, big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限上传 = %d, want 413 (body=%s)", w.Code, w.Body.String())
	}

	if w := postUploadForm(t, handler, "base64Image=not-base64!!"); w.Code != http.StatusBadRequest {
		t.Fatalf("未超限非法 base64 = %d, want 400 (body=%s)", w.Code, w.Body.String())
	}
}

func TestUploadBase64RecordHandlerRejectsOversizedBody(t *testing.T) {
	handler := UploadBase64RecordHandler(NewRateLimiter())
	big := "base64Record=" + strings.Repeat("A", int(maxUploadFormBytes)+1024)
	if w := postUploadForm(t, handler, big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限录音上传 = %d, want 413 (body=%s)", w.Code, w.Body.String())
	}
}
