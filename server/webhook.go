package server

import (
	"bytes"
	"container/list"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/internal/application/queue"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/event"
	"github.com/tencent-connect/botgo/websocket/client"
	"github.com/tidwall/gjson"
)

// Payload 定义请求载荷结构
type Payload struct {
	D  ValidationRequest `json:"d"`
	Op int               `json:"op"`
}

// ValidationRequest 定义鉴权请求结构
type ValidationRequest struct {
	PlainToken string `json:"plain_token"`
	EventTs    string `json:"event_ts"`
}

// WebhookPayload 定义Webhook消息结构
type WebhookPayload struct {
	PlainToken string `json:"plain_token"`
	EventTs    string `json:"event_ts"`
	RawMessage []byte // 保存原始消息内容
}

// DeadLetter 记录一条处理失败的事件，仅保留有限条数供排查。
type DeadLetter struct {
	EventID string
	Session string
	Error   string
	Time    time.Time
}

// WebhookStats Webhook 处理统计快照。
// Received 为已通过验签的非 op13 事件数，等于 Enqueued + Duplicates + Rejected；
// Processed 为成功处理数，Failed 为失败数（成功与失败互斥）。
type WebhookStats struct {
	Received   int64
	Enqueued   int64
	Duplicates int64
	Rejected   int64
	Processed  int64
	Failed     int64
	QueueDepth int
	DLQSize    int
}

const (
	webhookWorkers       = 8
	webhookDedupTTL      = 10 * time.Minute
	webhookDedupMax      = 10000
	webhookDLQMax        = 100
	webhookDLQErrorLimit = 200
	webhookDrainTimeout  = 5 * time.Second
)

// WebhookHandler 负责处理 Webhook 的接收和消息处理
type WebhookHandler struct {
	queue      queue.Queue
	dedup      *dedupCache
	closed     atomic.Bool
	closeOnce  sync.Once
	listenOnce sync.Once
	done       chan struct{}

	received   atomic.Int64
	enqueued   atomic.Int64
	duplicates atomic.Int64
	rejected   atomic.Int64
	processed  atomic.Int64
	failed     atomic.Int64

	dlqMu sync.Mutex
	dlq   []DeadLetter
}

// NewWebhookHandler 创建新的 WebhookHandler 实例
func NewWebhookHandler(queueSize int) *WebhookHandler {
	wh := &WebhookHandler{
		dedup: newDedupCache(webhookDedupTTL, webhookDedupMax),
		done:  make(chan struct{}),
	}
	wh.queue = queue.New(queue.Config{
		Capacity:     queueSize,
		Workers:      webhookWorkers,
		Backpressure: queue.BackpressureReject,
	}, wh.process)
	return wh
}

// 在启动时生成私钥
var privateKey ed25519.PrivateKey
var publicKey ed25519.PublicKey

func InitPrivateKey(botSecret string) {
	seed := botSecret
	for len(seed) < ed25519.SeedSize {
		seed = strings.Repeat(seed, 2)
	}
	seed = seed[:ed25519.SeedSize]
	reader := strings.NewReader(seed)

	pkey, key, err := ed25519.GenerateKey(reader)
	if err != nil {
		log.Fatalf("Failed to generate ed25519 private key: %v", err)
	}
	privateKey = key
	publicKey = pkey
}

func CreateHandleValidationSafe(wh *WebhookHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 在签名校验和入队前限制请求体，避免恶意 body 直接占满内存。
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxWebhookBodyBytes)
		httpBody, err := io.ReadAll(c.Request.Body)
		if err != nil {
			if _, ok := err.(*http.MaxBytesError); ok {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Request body too large"})
			} else {
				log.Println("Failed to read HTTP body:", err)
				c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to read request body"})
			}
			return
		}

		// 恢复 HTTP Body，确保多次读取
		c.Request.Body = io.NopCloser(bytes.NewReader(httpBody))

		// 签名校验
		if err := validateSignatureBody(c.Request, publicKey, httpBody); err != nil {
			log.Printf("Signature validation failed: %v", err)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid signature"})
			return
		}

		// 解析请求数据
		var payload Payload
		if err := json.Unmarshal(httpBody, &payload); err != nil {
			log.Println("Failed to parse HTTP payload:", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse payload"})
			return
		}

		// 判断 Op 类型
		switch payload.Op {
		case 13:
			// 处理签名验证请求
			var msg bytes.Buffer
			msg.WriteString(payload.D.EventTs)
			msg.WriteString(payload.D.PlainToken)
			signature := hex.EncodeToString(ed25519.Sign(privateKey, msg.Bytes()))

			// 返回签名验证响应
			c.JSON(http.StatusOK, gin.H{
				"plain_token": payload.D.PlainToken,
				"signature":   signature,
			})

		default:
			wh.received.Add(1)
			if wh.closed.Load() {
				wh.rejected.Add(1)
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "event queue closed"})
				return
			}

			// 按事件 ID 去重并在同一临界区内非阻塞入队：
			// 只有已成功入队的事件才会留下去重记录，重复请求幂等 ACK，入队失败不留占位
			eventID := webhookEventID(httpBody)
			duplicate, err := wh.dedup.accept(eventID, func() error {
				return wh.enqueue(eventID, webhookSession(httpBody), &WebhookPayload{
					PlainToken: payload.D.PlainToken,
					EventTs:    payload.D.EventTs,
					RawMessage: httpBody,
				})
			})
			if duplicate {
				wh.duplicates.Add(1)
				c.JSON(http.StatusOK, gin.H{"op": 12})
				return
			}
			// 先同步入队再 ACK：队列满或已关闭必须返回 503 让平台重试，不能丢弃后假 ACK
			if err != nil {
				wh.rejected.Add(1)
				if errors.Is(err, queue.ErrQueueFull) {
					c.JSON(http.StatusServiceUnavailable, gin.H{"error": "event queue full"})
				} else {
					c.JSON(http.StatusServiceUnavailable, gin.H{"error": "event queue closed"})
				}
				return
			}
			wh.enqueued.Add(1)
			mylog.Println("Message enqueued successfully")

			// 返回 HTTP Callback ACK 响应
			c.JSON(http.StatusOK, gin.H{
				"op": 12,
			})
		}
	}
}

func (wh *WebhookHandler) enqueue(eventID, session string, payload *WebhookPayload) error {
	return wh.queue.Enqueue(context.Background(), queue.Task{ID: eventID, Session: session, Payload: payload})
}

// webhookEventID 取事件顶层 id，缺失时回退原始 body 的 sha256 前 16 个 hex 字符。
func webhookEventID(raw []byte) string {
	if id := gjson.GetBytes(raw, "id").String(); id != "" {
		return id
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// webhookSession 提取同会话顺序所需的 session 键：群 → 作者 → global。
func webhookSession(raw []byte) string {
	if s := gjson.GetBytes(raw, "d.group_openid").String(); s != "" {
		return s
	}
	if s := gjson.GetBytes(raw, "d.author.id").String(); s != "" {
		return s
	}
	if s := gjson.GetBytes(raw, "d.author.user_openid").String(); s != "" {
		return s
	}
	return "global"
}

// process 在队列 worker 内同步处理一条事件（同 session 顺序由队列分区保证）。
// 失败不重试：入站事件可能含非幂等副作用，失败记录到死信表。
func (wh *WebhookHandler) process(_ context.Context, task queue.Task) (bool, time.Duration) {
	p, ok := task.Payload.(*WebhookPayload)
	if !ok || p == nil {
		wh.fail(task, errors.New("invalid webhook task payload"))
		return false, 0
	}
	defer func() {
		if r := recover(); r != nil {
			mylog.RecordPanic("webhook.event", r)
			wh.fail(task, fmt.Errorf("panic: %v", r))
		}
	}()
	mylog.Printf("Processing Webhook event with token: %s", redactToken(p.PlainToken))
	// 业务逻辑处理的地方
	payload := &dto.WSPayload{}
	if err := json.Unmarshal(p.RawMessage, payload); err != nil {
		wh.fail(task, fmt.Errorf("%s json failed: %w", p.EventTs, err))
		return false, 0
	}
	// 更新 global_s 的值
	atomic.StoreInt64(&client.Global_s, payload.S)

	payload.RawMessage = p.RawMessage
	mylog.Printf("%s receive %s message, %s", p.EventTs, dto.OPMeans(payload.OPCode), string(p.RawMessage))

	if err := event.ParseAndHandle(payload); err != nil {
		wh.fail(task, err)
		return false, 0
	}
	wh.processed.Add(1)
	return false, 0
}

func (wh *WebhookHandler) fail(task queue.Task, err error) {
	wh.failed.Add(1)
	dead := DeadLetter{
		EventID: task.ID,
		Session: task.Session,
		Error:   truncateDeadLetterError(err.Error()),
		Time:    time.Now(),
	}
	wh.dlqMu.Lock()
	if len(wh.dlq) >= webhookDLQMax {
		copy(wh.dlq, wh.dlq[1:])
		wh.dlq = wh.dlq[:len(wh.dlq)-1]
	}
	wh.dlq = append(wh.dlq, dead)
	wh.dlqMu.Unlock()
	log.Printf("Webhook event %s failed: %v", task.ID, err)
}

func truncateDeadLetterError(s string) string {
	r := []rune(s)
	if len(r) <= webhookDLQErrorLimit {
		return s
	}
	return string(r[:webhookDLQErrorLimit])
}

// Stats 返回当前处理统计快照。
func (wh *WebhookHandler) Stats() WebhookStats {
	wh.dlqMu.Lock()
	dlqSize := len(wh.dlq)
	wh.dlqMu.Unlock()
	return WebhookStats{
		Received:   wh.received.Load(),
		Enqueued:   wh.enqueued.Load(),
		Duplicates: wh.duplicates.Load(),
		Rejected:   wh.rejected.Load(),
		Processed:  wh.processed.Load(),
		Failed:     wh.failed.Load(),
		QueueDepth: wh.queue.Depth(),
		DLQSize:    dlqSize,
	}
}

// DeadLetters 返回死信表副本（按时间升序）。
func (wh *WebhookHandler) DeadLetters() []DeadLetter {
	wh.dlqMu.Lock()
	defer wh.dlqMu.Unlock()
	out := make([]DeadLetter, len(wh.dlq))
	copy(out, wh.dlq)
	return out
}

// 签名验证逻辑
func validateSignature(req *http.Request, publicKey ed25519.PublicKey) error {
	body, err := io.ReadAll(io.LimitReader(req.Body, MaxWebhookBodyBytes+1))
	if err != nil {
		return errors.New("failed to read HTTP body")
	}
	if int64(len(body)) > MaxWebhookBodyBytes {
		return errors.New("request body too large")
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	return validateSignatureBody(req, publicKey, body)
}

func validateSignatureBody(req *http.Request, publicKey ed25519.PublicKey, body []byte) error {
	// 获取 X-Signature-Ed25519 Header
	signature := req.Header.Get("X-Signature-Ed25519")
	if signature == "" {
		return errors.New("missing X-Signature-Ed25519 header")
	}

	// 解码 Signature
	sig, err := hex.DecodeString(signature)
	if err != nil {
		return errors.New("invalid hex encoding in signature")
	}
	if len(sig) != ed25519.SignatureSize || sig[63]&224 != 0 {
		return errors.New("invalid signature size or format")
	}

	// 获取 X-Signature-Timestamp Header
	timestamp := req.Header.Get("X-Signature-Timestamp")
	if timestamp == "" {
		return errors.New("missing X-Signature-Timestamp header")
	}

	// 组合签名体: timestamp + body
	var msg bytes.Buffer
	msg.WriteString(timestamp)
	msg.Write(body)

	// 使用 Ed25519 验证签名
	if !ed25519.Verify(publicKey, msg.Bytes(), sig) {
		return errors.New("signature verification failed")
	}

	return nil
}

// ListenAndProcessMessages 阻塞直到 Close() 完成排空后返回；重复调用安全。
// 消费由 NewWebhookHandler 创建的有界队列 worker 完成，不再有额外的 per-message goroutine。
func (wh *WebhookHandler) ListenAndProcessMessages() {
	wh.listenOnce.Do(func() {
		mylog.Println("Webhook worker pool is listening on bounded queue")
	})
	<-wh.done
	log.Println("Message queue is closed")
}

// Close 幂等关闭：拒绝新入队，关闭队列并在 5 秒超时内等待已入队任务排空。
func (wh *WebhookHandler) Close() {
	wh.closeOnce.Do(func() {
		wh.closed.Store(true)
		wh.queue.Close()
		drained := make(chan struct{})
		go func() {
			wh.queue.Wait()
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(webhookDrainTimeout):
			log.Println("Timed out waiting for webhook queue to drain")
		}
		close(wh.done)
	})
}

// dedupCache 是按事件 ID 去重的有界 TTL 缓存，超出上限时按插入顺序淘汰最旧条目。
type dedupCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	max   int
	items map[string]*list.Element
	order *list.List
}

type dedupItem struct {
	id      string
	expires time.Time
}

func newDedupCache(ttl time.Duration, max int) *dedupCache {
	return &dedupCache{
		ttl:   ttl,
		max:   max,
		items: make(map[string]*list.Element),
		order: list.New(),
	}
}

// accept 在去重锁内完成「查重 + 占位 + 非阻塞入队」：
// 已记录（且未过期）返回 duplicate=true 且不调用 enqueue；
// 否则调用 enqueue，仅在其成功后才写下去重记录，失败不留占位，并发重投同一事件时不会出现
// 「一个请求入队失败、另一个请求却被误判重复而 200」的窗口。enqueue 必须是非阻塞的。
func (d *dedupCache) accept(id string, enqueue func() error) (duplicate bool, err error) {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()

	// 插入顺序即到期顺序，从队首清理过期条目即可
	for front := d.order.Front(); front != nil; front = d.order.Front() {
		item := front.Value.(dedupItem)
		if item.expires.After(now) {
			break
		}
		d.order.Remove(front)
		delete(d.items, item.id)
	}
	if _, ok := d.items[id]; ok {
		return true, nil
	}
	if err := enqueue(); err != nil {
		return false, err
	}
	d.items[id] = d.order.PushBack(dedupItem{id: id, expires: now.Add(d.ttl)})
	for d.order.Len() > d.max {
		front := d.order.Front()
		item := front.Value.(dedupItem)
		d.order.Remove(front)
		delete(d.items, item.id)
	}
	return false, nil
}
