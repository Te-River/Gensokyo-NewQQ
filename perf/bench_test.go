// Package perf 是全链路性能基准（可复现、离线、本地 Mock）。
// 同一份基准同时用于优化前（基线 worktree）与优化后对照。
package perf

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/hoshinonyaruko/gensokyo/adapter/onebot"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/images"
	"github.com/hoshinonyaruko/gensokyo/internal/application/outbound"
	"github.com/hoshinonyaruko/gensokyo/internal/application/queue"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/event"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/identity"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
	configbootstrap "github.com/hoshinonyaruko/gensokyo/internal/infrastructure/config"
	"github.com/hoshinonyaruko/gensokyo/server"
	"github.com/hoshinonyaruko/gensokyo/template"
	"github.com/hoshinonyaruko/gensokyo/webui"
	"github.com/hoshinonyaruko/gensokyo/url"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
	"github.com/tencent-connect/botgo/openapi"
)

var tmpDir string

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	dir, err := os.MkdirTemp("", "gensokyo-perf-")
	if err != nil {
		fmt.Println("mkdtemp:", err)
		os.Exit(1)
	}
	tmpDir = dir
	wd, err := os.Getwd()
	if err != nil {
		fmt.Println("getwd:", err)
		os.Exit(1)
	}
	if err := os.Chdir(dir); err != nil {
		fmt.Println("chdir:", err)
		os.Exit(1)
	}
	// 包 init（url/shorturl.go:58 的 gensokyo.db、acnode/acnode.go:22 的敏感词/白名单文本）
	// 在 TestMain 之前已落到原 CWD；切走后就地清掉，避免基准运行污染仓库工作区。
	// url.init 打开的 gensokyo.db 句柄在 Windows 下锁文件，先关闭再删；基准不调用 url 功能。
	url.CloseDB()
	for _, name := range []string{
		"gensokyo.db", "idmap-identity.db", "idmap-msg.db",
		"sensitive_words_in.txt", "sensitive_words_out.txt", "white.txt",
	} {
		if err := os.Remove(wd + string(os.PathSeparator) + name); err != nil && !os.IsNotExist(err) {
			fmt.Println("cleanup:", name, err)
		}
	}
	// 模板配置是基准里 config 访问器（image_limit / hashid / idmap_isolation 等）的真源；
	// 不加载时每个访问器都会打印 "Warning: instance is nil ..." 噪声并干扰耗时。
	if err := os.WriteFile("config.yml", []byte(template.ConfigTemplate), 0600); err != nil {
		fmt.Println("write config.yml:", err)
		os.Exit(1)
	}
	if _, err := config.LoadConfig("config.yml", false); err != nil {
		fmt.Println("load config:", err)
		os.Exit(1)
	}
	code := m.Run()
	os.Exit(code)
}

// ---------- 1. CQ 码解析与转换 ----------

const cqSample = "你好 [CQ:at,qq=123456] 看这个 [CQ:image,file=https://example.com/a.png] " +
	"[CQ:face,id=14] 以及 [CQ:reply,id=998877] [CQ:text,text=普通文本&转义] 结尾"

func BenchmarkCQParseAndConvert(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		pm, err := message.ParseOneBotString(cqSample)
		if err != nil {
			b.Fatal(err)
		}
		segs := message.Canonicalize(pm)
		_ = segs
		_, _ = pm.ToLegacyFoundItems()
	}
}

func BenchmarkCQSerializeString(b *testing.B) {
	pm, err := message.ParseOneBotString(cqSample)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = onebot.SerializeString(pm)
	}
}

// BenchmarkMarkdownCQBuild 衡量 [CQ:markdown,...] 解析并产出 foundItems（Markdown 消息构建入口）。
func BenchmarkMarkdownCQBuild(b *testing.B) {
	md := `{"content":"# 标题\n图片 ![img](https://example.com/x.png) <qqbot-at-user id=\"123\"/>","msg_type":2}`
	b64 := strings.TrimRight(strings.ReplaceAll(strings.ReplaceAll(fmt.Sprintf("%s", encodeBase64([]byte(md))), "\n", ""), "\r", ""), "=")
	raw := "[CQ:markdown,data=base64://" + b64 + "]"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		pm, err := message.ParseOneBotString(raw)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = pm.ToLegacyFoundItems()
	}
}

func encodeBase64(b []byte) string {
	const table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out bytes.Buffer
	for i := 0; i < len(b); i += 3 {
		var n uint32
		rem := len(b) - i
		n = uint32(b[i]) << 16
		if rem > 1 {
			n |= uint32(b[i+1]) << 8
		}
		if rem > 2 {
			n |= uint32(b[i+2])
		}
		out.WriteByte(table[(n>>18)&63])
		out.WriteByte(table[(n>>12)&63])
		if rem > 1 {
			out.WriteByte(table[(n>>6)&63])
		} else {
			out.WriteByte('=')
		}
		if rem > 2 {
			out.WriteByte(table[n&63])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

// ---------- 2. 事件接收 → OneBot 上报 ----------

type fakeSender struct {
	count atomic.Int64
}

func (f *fakeSender) SendMessage(payload map[string]interface{}) error {
	f.count.Add(1)
	return nil
}

func sampleDomainEvent() event.DomainEvent {
	pm, _ := message.ParseOneBotString("hello [CQ:at,qq=10001] world")
	return event.DomainEvent{
		ID:      "evt-1",
		Time:    time.Unix(1700000000, 0),
		Source:  event.SourceGroupAtMessage,
		Message: pm,
	}
}

func BenchmarkEventToOneBotReport(b *testing.B) {
	sender := &fakeSender{}
	pub := onebot.NewPublisher(sender, false)
	ev := sampleDomainEvent()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := pub.Publish(ctx, ev); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEventToOneBotReportArray(b *testing.B) {
	sender := &fakeSender{}
	pub := onebot.NewPublisher(sender, true)
	ev := sampleDomainEvent()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := pub.Publish(ctx, ev); err != nil {
			b.Fatal(err)
		}
	}
}

// ---------- 3. OneBot 请求 → QQ API 出站服务 ----------

type fakeQQSender struct {
	count atomic.Int64
}

func (f *fakeQQSender) Send(ctx context.Context, target identity.ResolvedTarget, msg outbound.QQMessage) (outbound.QQSendResult, error) {
	f.count.Add(1)
	return outbound.QQSendResult{MessageID: "msg-1"}, nil
}

func BenchmarkOutboundServiceSend(b *testing.B) {
	sender := &fakeQQSender{}
	svc := outbound.NewService(sender, outbound.RetryPolicy{})
	gid := identity.VirtualGroupID("20001")
	cmd := outbound.OutboundCommand{
		Target: identity.ResolvedTarget{Kind: identity.TargetGroup, Group: &identity.ResolvedGroup{VirtualGroupID: gid}},
		Message: outbound.OutboundMessage{
			Parts: []message.MessagePart{
				message.TextPart{Text: "hello world"},
				message.ImagePart{Source: message.MediaSourceFromFile("https://example.com/a.png")},
			},
		},
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.Send(ctx, cmd); err != nil {
			b.Fatal(err)
		}
	}
}

// ---------- 4. OpenID ↔ 虚拟 ID 双向查询 ----------

func BenchmarkIDMapLookup(b *testing.B) {
	idmap.InitializeDB()
	defer idmap.CloseDB()
	const n = 2000
	openIDs := make([]string, n)
	virtuals := make([]string, n)
	for i := 0; i < n; i++ {
		openIDs[i] = fmt.Sprintf("OPENID-%032d", i)
		v, err := idmap.StoreUserID(openIDs[i])
		if err != nil {
			b.Fatal(err)
		}
		virtuals[i] = fmt.Sprintf("%d", v)
	}
	b.Run("virtual_to_openid", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := idmap.RetrieveUserID(virtuals[i%n]); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("openid_to_virtual", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := idmap.StoreUserID(openIDs[i%n]); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// ---------- 5. 图片读取与压缩 ----------

func samplePNG(b *testing.B) []byte {
	b.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		b.Fatal(err)
	}
	return buf.Bytes()
}

func BenchmarkImageCompress(b *testing.B) {
	pngBytes := samplePNG(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := images.CompressSingleImage(pngBytes); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkImageCompressPath 绕过 config 阈值开关，直接走真实压缩器（阈值 1KB 强制编码路径）。
func BenchmarkImageCompressPath(b *testing.B) {
	pngBytes := samplePNG(b)
	comp := images.NewCompressor(1, 10, 25, 75)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := comp.CompressImage(bytes.NewReader(pngBytes)); err != nil {
			b.Fatal(err)
		}
	}
}

// ---------- 6. 消息队列等待与消费 ----------

func BenchmarkQueueEnqueueConsume(b *testing.B) {
	var wg sync.WaitGroup
	done := make(chan struct{}, 1)
	q := queue.New(queue.Config{Capacity: 4096, Workers: 4, Backpressure: queue.BackpressureBlock}, func(ctx context.Context, task queue.Task) (bool, time.Duration) {
		wg.Done()
		select {
		case done <- struct{}{}:
		default:
		}
		return false, 0
	})
	defer q.Close()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wg.Add(1)
		if err := q.Enqueue(ctx, queue.Task{ID: fmt.Sprintf("t-%d", i), Session: fmt.Sprintf("s-%d", i%64), Payload: i}); err != nil {
			b.Fatal(err)
		}
	}
	wg.Wait()
	b.StopTimer()
}

// ---------- 7. WebSocket 序列化与发送（本地 Mock 服务端） ----------

func startMockWS(b *testing.B, handle func(conn *websocket.Conn)) (*httptest.Server, string) {
	b.Helper()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		handle(c)
	}))
	return srv, "ws" + strings.TrimPrefix(srv.URL, "http")
}

func BenchmarkWSSendRoundTrip(b *testing.B) {
	received := make(chan int, 1024)
	srv, wsURL := startMockWS(b, func(c *websocket.Conn) {
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
			select {
			case received <- 1:
			default:
			}
		}
	})
	defer srv.Close()

	client, err := wsclient.NewWebSocketClient(wsURL, 1, nil, nil, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer client.Close()

	payload := map[string]interface{}{
		"post_type":    "message",
		"message_type": "group",
		"group_id":     20001,
		"user_id":      10001,
		"message":      "hello [CQ:at,qq=10001]",
		"raw_message":  "hello [CQ:at,qq=10001]",
		"time":         time.Now().Unix(),
	}
	// 预热：等待首个 lifecycle 帧被读出
	time.Sleep(50 * time.Millisecond)
	for len(received) > 0 {
		<-received
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := client.SendMessage(payload); err != nil {
			b.Fatal(err)
		}
		<-received
	}
	b.StopTimer()
}

// ---------- 8. WebSocket 断线重连 ----------

func BenchmarkWSReconnect(b *testing.B) {
	for i := 0; i < b.N; i++ {
		var conns atomic.Int32
		firstDropped := make(chan struct{}, 1)
		reconnected := make(chan time.Time, 1)
		up := websocket.Upgrader{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			n := conns.Add(1)
			if n == 1 {
				// 稍微等客户端进入读循环后断开
				go func() {
					time.Sleep(150 * time.Millisecond)
					_ = c.Close()
					firstDropped <- struct{}{}
				}()
				return
			}
			if n == 2 {
				reconnected <- time.Now()
			}
			for {
				if _, _, err := c.ReadMessage(); err != nil {
					_ = c.Close()
					return
				}
			}
		}))
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		client, err := wsclient.NewWebSocketClient(wsURL, 1, nil, nil, 0)
		if err != nil {
			srv.Close()
			b.Fatal(err)
		}
		<-firstDropped
		select {
		case t := <-reconnected:
			_ = t
		case <-time.After(15 * time.Second):
			client.Close()
			srv.Close()
			b.Fatal("reconnect timeout 15s")
		}
		_ = client.Close()
		srv.Close()
	}
}

// BenchmarkWSReconnectAfterOutage 服务端断开后短暂不可达（200ms 后同端口恢复监听），
// 衡量「断线 → 自动重连成功」耗时：固定 5s 重试 vs 指数退避+抖动的差异由此体现。
func BenchmarkWSReconnectAfterOutage(b *testing.B) {
	for i := 0; i < b.N; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		addr := ln.Addr().String()
		wsURL := "ws://" + addr
		up := websocket.Upgrader{}
		var conns atomic.Int32
		firstDropped := make(chan struct{}, 1)
		reconnected := make(chan time.Time, 1)
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			n := conns.Add(1)
			if n == 1 {
				go func() {
					time.Sleep(50 * time.Millisecond)
					_ = c.Close()
					firstDropped <- struct{}{}
				}()
				return
			}
			reconnected <- time.Now()
			for {
				if _, _, err := c.ReadMessage(); err != nil {
					_ = c.Close()
					return
				}
			}
		})
		srv := &http.Server{Handler: mux}
		go func() { _ = srv.Serve(ln) }()

		client, err := wsclient.NewWebSocketClient(wsURL, 1, nil, nil, 3)
		if err != nil {
			_ = ln.Close()
			b.Fatal(err)
		}
		<-firstDropped
		// 模拟服务端短暂不可达：关闭监听 200ms 后在同端口恢复
		_ = ln.Close()
		_ = srv.Close()
		time.Sleep(200 * time.Millisecond)
		ln2, err := net.Listen("tcp", addr)
		if err != nil {
			_ = client.Close()
			b.Fatalf("re-listen %s: %v", addr, err)
		}
		srv2 := &http.Server{Handler: mux}
		go func() { _ = srv2.Serve(ln2) }()
		select {
		case <-reconnected:
		case <-time.After(15 * time.Second):
			_ = client.Close()
			_ = ln2.Close()
			b.Fatal("reconnect timeout 15s")
		}
		_ = client.Close()
		_ = ln2.Close()
		_ = srv2.Close()
	}
}

// ---------- 9. 配置加载 / 迁移 ----------

func BenchmarkConfigBuildSnapshot(b *testing.B) {
	data := []byte(template.ConfigTemplate)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := configbootstrap.BuildSnapshot(data); err != nil {
			b.Fatal(err)
		}
	}
}

// ---------- 10. Webhook 接收（签名校验 + 入队 ACK） ----------

func BenchmarkWebhookAck(b *testing.B) {
	// 与 server.InitPrivateKey 相同的种子派生，构造合法签名
	secret := "perfsecret"
	seed := secret
	for len(seed) < ed25519.SeedSize {
		seed = strings.Repeat(seed, 2)
	}
	seed = seed[:ed25519.SeedSize]
	pub, priv, err := ed25519.GenerateKey(strings.NewReader(seed))
	if err != nil {
		b.Fatal(err)
	}
	server.InitPrivateKey(secret)
	_ = pub

	// 队列满（BackpressureReject）会同步回 503 要求平台重试；基准只测签名校验 + 同步入队 ACK，
	// 消费由 NewWebhookHandler 自带的队列 worker 完成，给足容量避免落进拒绝分支。
	wh := server.NewWebhookHandler(1 << 16)
	if err := os.Setenv("GIN_MODE", gin.TestMode); err != nil {
		b.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/hook", server.CreateHandleValidationSafe(wh))

	ts := "1700000000"
	body := []byte(`{"op":0,"id":"evt-perf-0001","t":"GROUP_AT_MESSAGE_CREATE","d":{"id":"m1","content":"hi","group_openid":"GOPENID000000000000000000000001","author":{"id":"UOPENID000000000000000000000001"}}}`)
	sig := hex.EncodeToString(ed25519.Sign(priv, append([]byte(ts), body...)))
	_ = sig

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// 唯一 event id，避免去重影响 ACK 路径；签名每轮重算（真实路径也必须验签）
		b2 := []byte(fmt.Sprintf(`{"op":0,"id":"evt-perf-%d","t":"GROUP_AT_MESSAGE_CREATE","d":{"id":"m1","content":"hi","group_openid":"GOPENID000000000000000000000001","author":{"id":"UOPENID000000000000000000000001"}}}`, i))
		s2 := hex.EncodeToString(ed25519.Sign(priv, append([]byte(ts), b2...)))
		req := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(b2))
		req.Header.Set("X-Signature-Ed25519", s2)
		req.Header.Set("X-Signature-Timestamp", ts)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("unexpected status %d body=%s", w.Code, w.Body.String())
		}
	}
	b.StopTimer()
	wh.Close()
}

// ---------- 11. WebUI 首屏与 API ----------

func BenchmarkWebUIStaticIndex(b *testing.B) {
	gin.SetMode(gin.TestMode)
	webui.InitializeDB()
	defer webui.CloseDB()
	r := gin.New()
	r.GET("/webui/*filepath", webui.CombinedMiddleware(func() openapi.OpenAPI { return nil }))
	req := httptest.NewRequest(http.MethodGet, "/webui/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		b.Fatalf("index status=%d", w.Code)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/webui/", nil)
		r.ServeHTTP(w, req)
	}
}

func BenchmarkWebUIAPIAuthenticated(b *testing.B) {
	gin.SetMode(gin.TestMode)
	webui.InitializeDB()
	defer webui.CloseDB()
	cookie, err := webui.GenerateCookie()
	if err != nil {
		b.Fatal(err)
	}
	r := gin.New()
	r.GET("/webui/*filepath", webui.CombinedMiddleware(func() openapi.OpenAPI { return nil }))
	// 中间件守卫链路：同源校验（无 Origin 放行）→ login_cookie bbolt 校验 → GET 属安全方法免 CSRF。
	// 先断言带 cookie 的请求确实通过守卫（200 而非 401/403），基准测的才是鉴权后的 API 路径。
	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/webui/api/accounts", nil)
		req.AddCookie(&http.Cookie{Name: "login_cookie", Value: cookie})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := do(); w.Code != http.StatusOK {
		b.Fatalf("accounts status=%d body=%s", w.Code, w.Body.String())
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		do()
	}
}

// 保持 json 导入被使用（基准文件里用于 payload 校验辅助）
var _ = json.Marshal
