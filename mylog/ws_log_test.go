package mylog

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func newLogWSServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	handlerReturned := make(chan struct{}, 8)
	r := gin.New()
	r.GET("/logs", func(c *gin.Context) {
		WsHandlerWithDependencies(c)
		handlerReturned <- struct{}{}
	})
	srv := httptest.NewServer(r)
	t.Cleanup(func() {
		lock.Lock()
		clients := make([]*Client, 0, len(wsClients))
		for c := range wsClients {
			clients = append(clients, c)
		}
		lock.Unlock()
		for _, c := range clients {
			c.close()
		}
		srv.Close()
	})
	return srv, handlerReturned
}

func logWSURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/logs"
}

func logWSOrigin(srv *httptest.Server) string {
	u, err := url.Parse(srv.URL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func dialLogWS(t *testing.T, wsURL, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	var header http.Header
	if origin != "" {
		header = http.Header{"Origin": {origin}}
	}
	return websocket.DefaultDialer.Dial(wsURL, header)
}

func waitLogClients(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		lock.RLock()
		got := len(wsClients)
		lock.RUnlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("wsClients = %d, want %d", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func readLogUntil(t *testing.T, conn *websocket.Conn, marker string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		var entry EnhancedLogEntry
		if err := conn.ReadJSON(&entry); err != nil {
			t.Fatalf("读取日志帧失败（等待 %q）: %v", marker, err)
		}
		if entry.Message == marker {
			return
		}
	}
}

func TestLogBroadcastReachesAllClients(t *testing.T) {
	srv, handlerReturned := newLogWSServer(t)
	wsURL := logWSURL(srv)
	origin := logWSOrigin(srv)

	conn1, resp, err := dialLogWS(t, wsURL, origin)
	if err != nil {
		if resp != nil {
			t.Fatalf("客户端1 握手失败: %v (status=%d)", err, resp.StatusCode)
		}
		t.Fatalf("客户端1 握手失败: %v", err)
	}
	defer conn1.Close()
	conn2, resp, err := dialLogWS(t, wsURL, origin)
	if err != nil {
		if resp != nil {
			t.Fatalf("客户端2 握手失败: %v (status=%d)", err, resp.StatusCode)
		}
		t.Fatalf("客户端2 握手失败: %v", err)
	}
	defer conn2.Close()

	waitLogClients(t, 2)
	marker := "ws-log-broadcast-marker-0123456789"
	Printf("%s", marker)

	readLogUntil(t, conn1, marker)
	readLogUntil(t, conn2, marker)

	_ = conn1.Close()
	_ = conn2.Close()
	for i := 0; i < 2; i++ {
		select {
		case <-handlerReturned:
		case <-time.After(2 * time.Second):
			t.Fatalf("客户端断开后 handler 未返回（第 %d 个）", i+1)
		}
	}
	waitLogClients(t, 0)
}

func TestLogWSOriginCheck(t *testing.T) {
	srv, handlerReturned := newLogWSServer(t)
	wsURL := logWSURL(srv)
	sameOrigin := logWSOrigin(srv)

	// 跨源 Origin 必须拒绝升级
	conn, resp, err := dialLogWS(t, wsURL, "http://evil.example")
	if err == nil {
		_ = conn.Close()
		t.Fatal("跨源 Origin 不应握手成功")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("跨源握手状态 = %d, want 403 (err=%v)", code, err)
	}
	resp.Body.Close()

	// 同源 Origin 放行
	conn, resp, err = dialLogWS(t, wsURL, sameOrigin)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("同源 Origin 握手失败: %v (status=%d)", err, code)
	}
	_ = conn.Close()
	select {
	case <-handlerReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("同源连接断开后 handler 未返回")
	}

	// 空 Origin（非浏览器客户端）放行
	conn, resp, err = dialLogWS(t, wsURL, "")
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("空 Origin 握手失败: %v (status=%d)", err, code)
	}
	_ = conn.Close()
	select {
	case <-handlerReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("空 Origin 连接断开后 handler 未返回")
	}
	waitLogClients(t, 0)
}
