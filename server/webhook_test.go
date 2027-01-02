package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/hoshinonyaruko/gensokyo/Processor"
	"github.com/hoshinonyaruko/gensokyo/adapter/qq"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/internal/application/outbound"
	"github.com/hoshinonyaruko/gensokyo/template"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/event"
	"github.com/tencent-connect/botgo/openapi"
	botwebsocket "github.com/tencent-connect/botgo/websocket"
)

func TestCreateHandleValidationSafeRejectsOversizedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	webhookHandler := NewWebhookHandler(1)
	defer webhookHandler.Close()
	router.POST("/webhook", CreateHandleValidationSafe(webhookHandler))

	body := bytes.Repeat([]byte("x"), int(MaxWebhookBodyBytes)+1)
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestEntityTooLarge)
	}
}

type webhookTestOpenAPI struct {
	openapi.OpenAPI
	c2cCalls chan webhookTestC2CCall
}

type webhookTestC2CCall struct {
	userOpenID string
	message    dto.APIMessage
}

func (api *webhookTestOpenAPI) PostC2CMessage(_ context.Context, userOpenID string, msg dto.APIMessage) (*dto.C2CMessageResponse, error) {
	api.c2cCalls <- webhookTestC2CCall{userOpenID: userOpenID, message: msg}
	return &dto.C2CMessageResponse{Message: &dto.Message{ID: "c2c-test-response"}}, nil
}

func TestSignedWebhookDispatchesGroupAndC2CEventsToReverseOneBotWebSocket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	configPath := filepath.Join(t.TempDir(), "config.yml")
	configYAML := strings.ReplaceAll(template.ConfigTemplate, "app_id: 12345", "app_id: 123456789")
	configYAML = strings.ReplaceAll(configYAML, "disable_ws: false", "disable_ws: true")
	configYAML = strings.ReplaceAll(configYAML, "array: false", "array: true")
	configYAML = strings.ReplaceAll(configYAML, "lazy_message_id: false", "lazy_message_id: true")
	configYAML = strings.ReplaceAll(configYAML, `post_url: [""]`, "post_url: []")
	configYAML = strings.ReplaceAll(configYAML, "cq_parse_mode: legacy", "cq_parse_mode: new")
	configYAML = strings.ReplaceAll(configYAML, "enable_ws_server: true", "enable_ws_server: false")
	if err := os.WriteFile(configPath, []byte(configYAML), 0600); err != nil {
		t.Fatal(err)
	}
	conf, err := config.LoadConfig(configPath, false)
	if err != nil {
		t.Fatal(err)
	}
	if !conf.Settings.DisableWS || !conf.Settings.Array || conf.Settings.EnableWsServer {
		t.Fatalf("测试配置没有启用隔离的 array webhook 模式: disable_ws=%v array=%v enable_ws_server=%v",
			conf.Settings.DisableWS, conf.Settings.Array, conf.Settings.EnableWsServer)
	}

	idmap.InitializeDB()
	defer idmap.CloseDB()
	if _, err := config.LoadConfig(configPath, true); err != nil {
		t.Fatal(err)
	}

	const c2cMessageID = "c2c-test-inbound"
	const c2cUser = "ABCDEF0123456789ABCDEF0123456789"
	const c2cEcho = "c2c-webhook-test-reply"
	received := make(chan map[string]interface{}, 4)
	receipts := make(chan map[string]interface{}, 1)
	wsErrors := make(chan error, 1)
	api := &webhookTestOpenAPI{c2cCalls: make(chan webhookTestC2CCall, 1)}
	handlers.SetOutboundService(outbound.NewService(qq.NewQQSender(nil, api, qq.LegacySenderFuncs{Group: handlers.SendFoundItemsGroup, Private: handlers.SendFoundItemsPrivate, Parts: handlers.PartsToFoundItems}), outbound.RetryPolicy{}))
	defer handlers.SetOutboundService(nil)
	if !config.GetLazyMessageId() {
		t.Fatal("测试须启用 lazy_message_id")
	}
	upgrader := websocket.Upgrader{}
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, upgradeErr := upgrader.Upgrade(w, r, nil)
		if upgradeErr != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, readErr := conn.ReadMessage()
			if readErr != nil {
				return
			}
			var message map[string]interface{}
			if json.Unmarshal(data, &message) != nil {
				continue
			}
			if message["echo"] == c2cEcho {
				receipts <- message
				continue
			}
			if message["post_type"] != "message" {
				continue
			}
			select {
			case received <- message:
			default:
			}
			if message["message_type"] == "private" {
				err := conn.WriteJSON(map[string]interface{}{
					"action": "send_private_msg", "echo": c2cEcho,
					"params": map[string]interface{}{
						"user_id": message["user_id"], "message": "local test response",
					},
				})
				if err != nil {
					wsErrors <- err
					return
				}
			}
		}
	}))
	defer wsServer.Close()

	wsURL := "ws" + strings.TrimPrefix(wsServer.URL, "http")
	reverseClient, err := wsclient.NewWebSocketClient(wsURL, conf.Settings.AppID, nil, api, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reverseClient.Close()

	processor := Processor.NewProcessorV2(nil, api, &conf.Settings)
	processor.Wsclient = append(processor.Wsclient, reverseClient)
	Processor.SetInbound(processor)
	savedHandlers := event.DefaultHandlers
	t.Cleanup(func() { event.DefaultHandlers = savedHandlers })
	botwebsocket.RegisterHandlers(
		event.C2CMessageEventHandler(func(_ *dto.WSPayload, data *dto.WSC2CMessageData) error {
			return processor.ProcessC2CMessage(data)
		}),
		event.GroupMessageEventHandler(func(_ *dto.WSPayload, data *dto.WSGroupMessageData) error {
			return processor.ProcessGroupNormalMessage(data)
		}),
		event.GroupATMessageEventHandler(func(_ *dto.WSPayload, data *dto.WSGroupATMessageData) error {
			return processor.ProcessGroupMessage(data)
		}),
	)

	const testSecret = "isolated-webhook-test-secret"
	InitPrivateKey(testSecret)
	// The local test sender uses the configured webhook signing secret.
	repeated := strings.Repeat(testSecret, (ed25519.SeedSize+len(testSecret)-1)/len(testSecret))
	senderKey := ed25519.NewKeyFromSeed([]byte(repeated[:ed25519.SeedSize]))
	webhookHandler := NewWebhookHandler(4)
	go webhookHandler.ListenAndProcessMessages()
	defer webhookHandler.Close()

	router := gin.New()
	router.POST("/webhook", CreateHandleValidationSafe(webhookHandler))
	postSignedWith := func(body []byte, signingKey ed25519.PrivateKey) *httptest.ResponseRecorder {
		t.Helper()
		timestamp := fmt.Sprintf("%d", time.Now().Unix())
		signed := append([]byte(timestamp), body...)
		req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
		req.Header.Set("X-Signature-Timestamp", timestamp)
		req.Header.Set("X-Signature-Ed25519", hex.EncodeToString(ed25519.Sign(signingKey, signed)))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		return recorder
	}
	postSigned := func(body []byte) *httptest.ResponseRecorder {
		return postSignedWith(body, senderKey)
	}
	_, wrongPrivateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	invalid := postSignedWith([]byte(`{"op":0,"t":"GROUP_MESSAGE_CREATE","d":{}}`), wrongPrivateKey)
	if invalid.Code != http.StatusUnauthorized {
		t.Fatalf("无效 Ed25519 签名 status=%d, want %d", invalid.Code, http.StatusUnauthorized)
	}

	for index, eventType := range []string{"GROUP_MESSAGE_CREATE", "GROUP_AT_MESSAGE_CREATE"} {
		content := "普通群消息"
		mentions := []interface{}{}
		if eventType == "GROUP_AT_MESSAGE_CREATE" {
			content = "<@!bot_member_openid> hello"
			mentions = []interface{}{map[string]interface{}{
				"id": "bot_id", "bot": true, "is_you": true,
			}}
		}
		payload, marshalErr := json.Marshal(map[string]interface{}{
			"op": 0, "t": eventType, "id": fmt.Sprintf("event-%d", index+1), "s": index + 1,
			"d": map[string]interface{}{
				"id": fmt.Sprintf("message-%d", index+1), "group_id": "group_openid_test",
				"content": content, "mentions": mentions,
				"author": map[string]interface{}{"id": fmt.Sprintf("member_openid_%d", index+1), "username": "Test member"},
				"message_scene": map[string]interface{}{"ext": []string{
					fmt.Sprintf("msg_idx=REFIDX_message_%d", index+1), "auth_token=fixture-private",
				}},
			},
		})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if recorder := postSigned(payload); recorder.Code != http.StatusOK {
			t.Fatalf("%s webhook status=%d body=%s", eventType, recorder.Code, recorder.Body.String())
		}
	}

	c2cPayload, err := json.Marshal(map[string]interface{}{
		"op": 0, "t": "C2C_MESSAGE_CREATE", "id": "C2C_MESSAGE_CREATE:" + c2cMessageID,
		"d": map[string]interface{}{
			"id": c2cMessageID, "content": "local C2C test",
			"author": map[string]interface{}{"id": c2cUser, "user_openid": c2cUser},
			"message_scene": map[string]interface{}{"ext": []string{
				"msg_idx=REFIDX_private_fixture", "auth_token=fixture-private",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c2cACK := postSigned(c2cPayload)
	var ack struct {
		Op int `json:"op"`
	}
	if c2cACK.Code != http.StatusOK || json.Unmarshal(c2cACK.Body.Bytes(), &ack) != nil || ack.Op != 12 {
		t.Fatalf("C2C webhook did not return op=12, status=%d", c2cACK.Code)
	}

	seen := map[string]bool{}
	for index := 0; index < 3; index++ {
		select {
		case message := <-received:
			if _, ok := message["message"].([]interface{}); !ok {
				t.Fatalf("array=true 应上报数组消息段: %#v", message["message"])
			}
			segments := message["message"].([]interface{})
			if message["message_type"] == "private" {
				if message["msg_idx"] != "REFIDX_private_fixture" || strings.Contains(fmt.Sprint(message), "fixture-private") {
					t.Fatal("C2C OneBot 事件应只转发引用索引")
				}
				userID, ok := message["user_id"].(float64)
				if !ok || userID <= 0 || message["real_user_id"] != c2cUser {
					t.Fatalf("unexpected C2C identity: user_id=%v real_user_id=%v", message["user_id"], message["real_user_id"])
				}
				if len(segments) != 1 || segments[0].(map[string]interface{})["type"] != "text" || message["raw_message"] != "local C2C test" {
					t.Fatal("expected unchanged C2C text and a single text segment")
				}
				seen["C2C_MESSAGE_CREATE"] = true
				continue
			}
			if message["message_type"] != "group" {
				t.Fatalf("OneBot 消息类型错误: %#v", message)
			}
			if message["raw_message"] == "普通群消息" {
				if message["msg_idx"] != "REFIDX_message_1" || strings.Contains(fmt.Sprint(message), "fixture-private") {
					t.Fatal("群 OneBot 事件应只转发引用索引")
				}
				seen["GROUP_MESSAGE_CREATE"] = true
				continue
			}
			rawMessage := fmt.Sprint(message["raw_message"])
			if !strings.Contains(rawMessage, "hello") || strings.Contains(rawMessage, "bot_member_openid") || strings.Contains(rawMessage, "<@!") {
				t.Fatalf("GROUP_AT_MESSAGE_CREATE 泄露原始 OpenID 或正文丢失: %q", rawMessage)
			}
			foundBotAt := false
			for _, segment := range segments {
				row, ok := segment.(map[string]interface{})
				if ok && row["type"] == "at" {
					foundBotAt = true
				}
			}
			if !foundBotAt {
				t.Fatalf("官方机器人 @ 段没有转成 OneBot at: %#v", segments)
			}
			seen["GROUP_AT_MESSAGE_CREATE"] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("等待第 %d 条反向 OneBot WS 消息超时", index+1)
		}
	}
	if !seen["GROUP_MESSAGE_CREATE"] || !seen["GROUP_AT_MESSAGE_CREATE"] || !seen["C2C_MESSAGE_CREATE"] {
		t.Fatalf("Webhook 事件没有完整分发: %#v", seen)
	}
	if handlers.IsSelfAtID("bot_member_openid") {
		t.Fatal("从 Webhook 正文推断的 @ 别名不得进入全局缓存")
	}
	select {
	case err := <-wsErrors:
		t.Fatalf("sending reply action: %v", err)
	case call := <-api.c2cCalls:
		msg, ok := call.message.(*dto.MessageToCreate)
		if !ok || call.userOpenID != c2cUser || msg.MsgID != c2cMessageID || msg.Content != "local test response" {
			t.Fatal("C2C reply did not resolve the sender and cached inbound msg_id")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting for mocked C2C reply")
	}
	select {
	case receipt := <-receipts:
		data, _ := receipt["data"].(map[string]interface{})
		messageID, _ := data["message_id"].(float64)
		if receipt["retcode"] != float64(0) || messageID <= 0 {
			t.Fatalf("invalid C2C send_private_msg receipt: %#v", receipt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting for C2C OneBot reply receipt")
	}

}
