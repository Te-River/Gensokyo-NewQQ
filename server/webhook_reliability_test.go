package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/internal/application/queue"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/event"
)

func initTestSigningKey(t *testing.T) {
	t.Helper()
	InitPrivateKey("testsecret")
}

func signedWebhookRequest(body []byte) *http.Request {
	timestamp := "1700000000"
	sig := ed25519.Sign(privateKey, append([]byte(timestamp), body...))
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
	req.Header.Set("X-Signature-Ed25519", hex.EncodeToString(sig))
	req.Header.Set("X-Signature-Timestamp", timestamp)
	return req
}

func postSignedWebhook(t *testing.T, router *gin.Engine, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, signedWebhookRequest(body))
	return rec
}

func webhookEventJSON(eventID, groupOpenID string) []byte {
	return []byte(fmt.Sprintf(
		`{"op":0,"id":%q,"s":1,"t":"TEST_RELIABILITY_EVENT","d":{"group_openid":%q,"content":"ping","author":{"id":"user-1"}}}`,
		eventID, groupOpenID))
}

func TestWebhookAckOrderQueueFullDuplicateAndClose(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initTestSigningKey(t)
	wh := NewWebhookHandler(1)
	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(wh))

	// 阻塞业务处理，确定性地占满队列（单 session → 单分区，容量 1）
	origPlain := event.DefaultHandlers.Plain
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	event.DefaultHandlers.Plain = func(*dto.WSPayload, []byte) error {
		started <- struct{}{}
		<-release
		return nil
	}
	t.Cleanup(func() {
		releaseAll()
		event.DefaultHandlers.Plain = origPlain
		wh.Close()
	})

	// 第一条：同步入队成功 → 200 {"op":12}，worker 取出后阻塞在处理中
	rec := postSignedWebhook(t, router, webhookEventJSON("evt-1", "session-1"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"op":12`) {
		t.Fatalf("first event: status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start processing first event")
	}

	// 第二条：填满该分区剩余缓冲（容量 1）
	rec = postSignedWebhook(t, router, webhookEventJSON("evt-2", "session-1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("second event: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 第三条：队列满 → 503，要求平台重试，不再丢弃后假 ACK
	rec = postSignedWebhook(t, router, webhookEventJSON("evt-3", "session-1"))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "event queue full") {
		t.Fatalf("third event: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 重复事件（evt-1 重投）：队列满时仍幂等 ACK 200，且不重复入队
	rec = postSignedWebhook(t, router, webhookEventJSON("evt-1", "session-1"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"op":12`) {
		t.Fatalf("duplicate event: status=%d body=%s", rec.Code, rec.Body.String())
	}

	stats := wh.Stats()
	if stats.Received != 4 || stats.Enqueued != 2 || stats.Rejected != 1 || stats.Duplicates != 1 {
		t.Fatalf("stats after enqueue = %+v", stats)
	}

	// 放行并关闭：Close 等待已入队任务排空，重复调用幂等
	releaseAll()
	wh.Close()
	wh.Close()

	stats = wh.Stats()
	if stats.Processed != 2 || stats.Failed != 0 || stats.QueueDepth != 0 || stats.DLQSize != 0 {
		t.Fatalf("stats after close = %+v", stats)
	}

	// Close 后请求 → 503 且不 panic
	rec = postSignedWebhook(t, router, webhookEventJSON("evt-4", "session-1"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("after close: status=%d body=%s", rec.Code, rec.Body.String())
	}
	stats = wh.Stats()
	if stats.Received != 5 || stats.Rejected != 2 || stats.Enqueued != 2 {
		t.Fatalf("stats after closed request = %+v", stats)
	}
}

func TestWebhookQueueFullConcurrentSameEventNoFalseAckAndRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initTestSigningKey(t)
	wh := NewWebhookHandler(1)
	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(wh))

	// 阻塞业务处理，确定性占满单 session 分区（容量 1）
	origPlain := event.DefaultHandlers.Plain
	started := make(chan string, 16)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	event.DefaultHandlers.Plain = func(p *dto.WSPayload, _ []byte) error {
		started <- p.ID
		<-release
		return nil
	}
	t.Cleanup(func() {
		releaseAll()
		event.DefaultHandlers.Plain = origPlain
		wh.Close()
	})

	if rec := postSignedWebhook(t, router, webhookEventJSON("evt-1", "session-x")); rec.Code != http.StatusOK {
		t.Fatalf("evt-1: status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case id := <-started:
		if id != "evt-1" {
			t.Fatalf("started id = %q, want evt-1", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start processing evt-1")
	}
	if rec := postSignedWebhook(t, router, webhookEventJSON("evt-2", "session-x")); rec.Code != http.StatusOK {
		t.Fatalf("evt-2: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 队列满时同一事件并发重投：全部必须 503，不得有请求被误判重复而假 ACK 200
	const retries = 8
	body := webhookEventJSON("evt-c", "session-x")
	statuses := make([]int, retries)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < retries; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, signedWebhookRequest(body))
			statuses[i] = rec.Code
		}(i)
	}
	close(start)
	wg.Wait()
	for i, code := range statuses {
		if code != http.StatusServiceUnavailable {
			t.Fatalf("retry %d status = %d, want 503", i, code)
		}
	}
	stats := wh.Stats()
	if stats.Received != 2+retries || stats.Enqueued != 2 || stats.Rejected != retries || stats.Duplicates != 0 {
		t.Fatalf("stats while full = %+v", stats)
	}

	// 队列恢复：放行 worker 排掉缓冲的 evt-2，再重投 evt-c 必须能入队并被处理
	releaseAll()
	select {
	case id := <-started:
		if id != "evt-2" {
			t.Fatalf("started id = %q, want evt-2", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not drain evt-2")
	}
	rec := postSignedWebhook(t, router, body)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"op":12`) {
		t.Fatalf("evt-c retry: status=%d body=%s", rec.Code, rec.Body.String())
	}
	wh.Close()

	stats = wh.Stats()
	if stats.Enqueued != 3 || stats.Duplicates != 0 || stats.Processed != 3 || stats.Failed != 0 || stats.DLQSize != 0 {
		t.Fatalf("stats after recovery = %+v", stats)
	}
	if dead := wh.DeadLetters(); len(dead) != 0 {
		t.Fatalf("unexpected dead letters: %+v", dead)
	}
}

func TestWebhookProcessFailureRecordsDeadLetter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initTestSigningKey(t)
	wh := NewWebhookHandler(8)
	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(wh))

	origPlain := event.DefaultHandlers.Plain
	longErr := errors.New(strings.Repeat("错", webhookDLQErrorLimit+50))
	event.DefaultHandlers.Plain = func(*dto.WSPayload, []byte) error { return longErr }
	t.Cleanup(func() {
		event.DefaultHandlers.Plain = origPlain
		wh.Close()
	})

	rec := postSignedWebhook(t, router, webhookEventJSON("evt-fail", "group-9"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	wh.Close()

	stats := wh.Stats()
	if stats.Enqueued != 1 || stats.Processed != 0 || stats.Failed != 1 || stats.DLQSize != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	dead := wh.DeadLetters()
	if len(dead) != 1 {
		t.Fatalf("len(DeadLetters) = %d, want 1", len(dead))
	}
	if dead[0].EventID != "evt-fail" || dead[0].Session != "group-9" {
		t.Fatalf("dead letter = %+v", dead[0])
	}
	if got := len([]rune(dead[0].Error)); got != webhookDLQErrorLimit {
		t.Fatalf("truncated error runes = %d, want %d", got, webhookDLQErrorLimit)
	}
	if dead[0].Time.IsZero() {
		t.Fatal("dead letter Time is zero")
	}
	// 返回副本：外部修改不影响内部状态
	dead[0].EventID = "mutated"
	if got := wh.DeadLetters()[0].EventID; got != "evt-fail" {
		t.Fatalf("DeadLetters not copied, got %q", got)
	}
}

func TestWebhookDeadLetterBounded(t *testing.T) {
	wh := NewWebhookHandler(8)
	defer wh.Close()
	for i := 0; i < webhookDLQMax+20; i++ {
		wh.fail(queue.Task{ID: fmt.Sprintf("e%d", i), Session: "s"}, errors.New("boom"))
	}
	dead := wh.DeadLetters()
	if len(dead) != webhookDLQMax {
		t.Fatalf("len(DeadLetters) = %d, want %d", len(dead), webhookDLQMax)
	}
	if dead[0].EventID != "e20" || dead[len(dead)-1].EventID != fmt.Sprintf("e%d", webhookDLQMax+19) {
		t.Fatalf("unexpected window: first=%s last=%s", dead[0].EventID, dead[len(dead)-1].EventID)
	}
	stats := wh.Stats()
	if stats.DLQSize != webhookDLQMax || stats.Failed != int64(webhookDLQMax+20) {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestWebhookEventIDAndSessionExtraction(t *testing.T) {
	raw := []byte(`{"op":0,"d":{}}`)
	id1 := webhookEventID(raw)
	if len(id1) != 16 {
		t.Fatalf("fallback event id = %q, want 16 hex chars", id1)
	}
	if id2 := webhookEventID(append([]byte(nil), raw...)); id2 != id1 {
		t.Fatalf("fallback event id not deterministic: %q vs %q", id1, id2)
	}
	if id := webhookEventID([]byte(`{"id":"evt-top","d":{"id":"evt-d"}}`)); id != "evt-top" {
		t.Fatalf("event id = %q, want evt-top", id)
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"group", `{"d":{"group_openid":"g1","author":{"id":"u1","user_openid":"ou1"}}}`, "g1"},
		{"author_id", `{"d":{"author":{"id":"u1","user_openid":"ou1"}}}`, "u1"},
		{"author_user_openid", `{"d":{"author":{"user_openid":"ou1"}}}`, "ou1"},
		{"global", `{"d":{"content":"hi"}}`, "global"},
		{"invalid", `not-json`, "global"},
	}
	for _, tc := range cases {
		if got := webhookSession([]byte(tc.raw)); got != tc.want {
			t.Fatalf("%s: webhookSession = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDedupCacheTTLAndEviction(t *testing.T) {
	d := newDedupCache(20*time.Millisecond, 2)
	okEnqueue := func() error { return nil }
	accept := func(id string) bool {
		t.Helper()
		dup, err := d.accept(id, okEnqueue)
		if err != nil {
			t.Fatalf("accept %s: unexpected err %v", id, err)
		}
		return dup
	}
	if accept("a") {
		t.Fatal("first accept of a should not be duplicate")
	}
	if !accept("a") {
		t.Fatal("second accept of a should be duplicate")
	}
	if accept("b") {
		t.Fatal("first accept of b should not be duplicate")
	}
	// 超限：淘汰最旧的 a
	if accept("c") {
		t.Fatal("first accept of c should not be duplicate")
	}
	if accept("a") {
		t.Fatal("evicted a should be accepted again")
	}
	// TTL 过期后可重新接收
	time.Sleep(30 * time.Millisecond)
	if accept("b") {
		t.Fatal("expired b should be accepted again")
	}
	// 入队失败不留下去重占位，重投可正常尝试入队
	fullErr := errors.New("queue full")
	if dup, err := d.accept("fail", func() error { return fullErr }); dup || !errors.Is(err, fullErr) {
		t.Fatalf("failed accept = (%v, %v), want (false, queue full)", dup, err)
	}
	if dup, err := d.accept("fail", okEnqueue); dup || err != nil {
		t.Fatalf("retry accept after failure = (%v, %v), want (false, nil)", dup, err)
	}
}

func TestDedupAcceptSerializesConcurrentRetryOnFull(t *testing.T) {
	d := newDedupCache(time.Minute, 10)
	fullErr := errors.New("queue full")
	aEntered := make(chan struct{})
	releaseA := make(chan struct{})
	var enqueueCalls atomic.Int64

	type result struct {
		dup bool
		err error
	}
	var resA, resB result
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		dup, err := d.accept("evt", func() error {
			enqueueCalls.Add(1)
			close(aEntered)
			<-releaseA
			return fullErr
		})
		resA = result{dup, err}
	}()
	<-aEntered

	bDone := make(chan struct{})
	go func() {
		defer wg.Done()
		defer close(bDone)
		dup, err := d.accept("evt", func() error {
			enqueueCalls.Add(1)
			return nil
		})
		resB = result{dup, err}
	}()

	// B 必须等待 A 的入队结果落定（在去重锁上串行），不能在 A 失败前返回重复 200
	select {
	case <-bDone:
		t.Fatal("B returned while A's enqueue was still in flight")
	case <-time.After(20 * time.Millisecond):
	}
	close(releaseA)
	wg.Wait()

	if resA.dup || !errors.Is(resA.err, fullErr) {
		t.Fatalf("A result = %+v, want (false, queue full)", resA)
	}
	if resB.dup || resB.err != nil {
		t.Fatalf("B result = %+v, want (false, nil)", resB)
	}
	if got := enqueueCalls.Load(); got != 2 {
		t.Fatalf("enqueue calls = %d, want 2 (A 失败 + B 重试)", got)
	}
	// 事件已由 B 成功入队：后续重投幂等，不再入队
	dup, err := d.accept("evt", func() error {
		t.Fatal("duplicate must not enqueue again")
		return nil
	})
	if !dup || err != nil {
		t.Fatalf("post-accept = (%v, %v), want (true, nil)", dup, err)
	}
}

func TestWebhookConcurrentSameEventSingleEnqueue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initTestSigningKey(t)
	wh := NewWebhookHandler(64)
	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(wh))

	origPlain := event.DefaultHandlers.Plain
	var plainCalls atomic.Int64
	event.DefaultHandlers.Plain = func(*dto.WSPayload, []byte) error {
		plainCalls.Add(1)
		return nil
	}
	t.Cleanup(func() {
		event.DefaultHandlers.Plain = origPlain
		wh.Close()
	})

	// 50 个同事件并发请求：只入队、只处理 1 次；其余 200（已入队后幂等）或 503，不得丢事件
	const total = 50
	body := webhookEventJSON("evt-same", "session-same")
	statuses := make([]int, total)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, signedWebhookRequest(body))
			statuses[i] = rec.Code
		}(i)
	}
	close(start)
	wg.Wait()
	wh.Close()

	stats := wh.Stats()
	if stats.Enqueued != 1 {
		t.Fatalf("Enqueued = %d, want 1 (%+v)", stats.Enqueued, stats)
	}
	if stats.Received != total || stats.Enqueued+stats.Duplicates+stats.Rejected != stats.Received {
		t.Fatalf("stats not conservative: %+v", stats)
	}
	if stats.Processed != 1 || stats.Failed != 0 || plainCalls.Load() != 1 {
		t.Fatalf("processed=%d failed=%d plainCalls=%d, want 1/0/1", stats.Processed, stats.Failed, plainCalls.Load())
	}
	okCount, unavailableCount := 0, 0
	for _, code := range statuses {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusServiceUnavailable:
			unavailableCount++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if okCount != int(stats.Enqueued+stats.Duplicates) || unavailableCount != int(stats.Rejected) {
		t.Fatalf("ok=%d unavailable=%d stats=%+v", okCount, unavailableCount, stats)
	}
	if stats.Duplicates != total-1 {
		t.Fatalf("Duplicates = %d, want %d", stats.Duplicates, total-1)
	}
}

func TestListenAndProcessMessagesReturnsAfterClose(t *testing.T) {
	wh := NewWebhookHandler(8)
	returned := make(chan struct{}, 2)
	go func() {
		wh.ListenAndProcessMessages()
		returned <- struct{}{}
	}()
	go func() {
		wh.ListenAndProcessMessages()
		returned <- struct{}{}
	}()
	wh.Close()
	for i := 0; i < 2; i++ {
		select {
		case <-returned:
		case <-time.After(2 * time.Second):
			t.Fatal("ListenAndProcessMessages did not return after Close")
		}
	}
}

func TestWebhookConcurrentEnqueueAndClose(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initTestSigningKey(t)
	wh := NewWebhookHandler(64)
	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(wh))

	origPlain := event.DefaultHandlers.Plain
	event.DefaultHandlers.Plain = func(*dto.WSPayload, []byte) error { return nil }
	t.Cleanup(func() {
		event.DefaultHandlers.Plain = origPlain
		wh.Close()
	})

	const workers = 8
	const perWorker = 25
	const total = workers * perWorker
	var statusOK, statusUnavailable atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				body := webhookEventJSON(fmt.Sprintf("evt-%d-%d", w, i), fmt.Sprintf("session-%d", w))
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, signedWebhookRequest(body))
				switch rec.Code {
				case http.StatusOK:
					statusOK.Add(1)
				case http.StatusServiceUnavailable:
					statusUnavailable.Add(1)
				default:
					t.Errorf("unexpected status %d body=%s", rec.Code, rec.Body.String())
				}
			}
		}(w)
	}
	// 与入队并发的 Close（两次调用验证幂等）
	go func() {
		time.Sleep(time.Millisecond)
		wh.Close()
		wh.Close()
	}()
	wg.Wait()
	wh.Close()

	stats := wh.Stats()
	if stats.Received != total {
		t.Fatalf("Received = %d, want %d", stats.Received, total)
	}
	if stats.Enqueued+stats.Rejected+stats.Duplicates != stats.Received {
		t.Fatalf("stats not conservative: %+v", stats)
	}
	if stats.Processed+stats.Failed != stats.Enqueued {
		t.Fatalf("enqueued tasks not all processed after Close: %+v", stats)
	}
	if stats.Duplicates != 0 {
		t.Fatalf("Duplicates = %d, want 0", stats.Duplicates)
	}
	if statusUnavailable.Load() != stats.Rejected {
		t.Fatalf("503 count = %d, Rejected = %d", statusUnavailable.Load(), stats.Rejected)
	}
	if statusOK.Load() != stats.Enqueued {
		t.Fatalf("200 count = %d, Enqueued = %d", statusOK.Load(), stats.Enqueued)
	}
}

func TestWebhookOp13ResponseUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initTestSigningKey(t)
	wh := NewWebhookHandler(1)
	defer wh.Close()
	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(wh))

	ts, token := "1700000001", "plain-token-x"
	body := []byte(fmt.Sprintf(`{"op":13,"d":{"plain_token":%q,"event_ts":%q}}`, token, ts))
	rec := postSignedWebhook(t, router, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		PlainToken string `json:"plain_token"`
		Signature  string `json:"signature"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode op13 response: %v", err)
	}
	wantSig := hex.EncodeToString(ed25519.Sign(privateKey, []byte(ts+token)))
	if resp.PlainToken != token || resp.Signature != wantSig {
		t.Fatalf("op13 response = %+v, want token=%q sig=%q", resp, token, wantSig)
	}
	if stats := wh.Stats(); stats.Received != 0 || stats.Enqueued != 0 {
		t.Fatalf("op13 should not be counted as event: %+v", stats)
	}
}
