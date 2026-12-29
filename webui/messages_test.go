package webui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// messages_test.go — webui 发送端点契约测试（架构契约 §4.6）。
// mock 仅覆盖 PostC2C/PostGroup（仿 handlers/send_group_msg_test.go 形状），避免构造完整 SDK 客户端。
// 虚拟 ID 解析成功路径需要真实 idmap 种子数据，归 tester 真机联调（§11）；
// 本文件覆盖解析失败直通（newDBLookup 自惰性开库，临时目录内安全）。

type mockMessagesOpenAPI struct {
	openapi.OpenAPI // 嵌入接口兜底，未覆盖的方法不会被调用
	c2cCalls        int
	groupCalls      int
	lastTarget      string
	lastMsg         dto.APIMessage
	err             error
	msgID           string
}

func (m *mockMessagesOpenAPI) PostC2CMessage(ctx context.Context, userID string, msg dto.APIMessage) (*dto.C2CMessageResponse, error) {
	m.c2cCalls++
	m.lastTarget = userID
	m.lastMsg = msg
	if m.err != nil {
		return nil, m.err
	}
	return &dto.C2CMessageResponse{Message: &dto.Message{ID: m.msgID}}, nil
}

func (m *mockMessagesOpenAPI) PostGroupMessage(ctx context.Context, groupID string, msg dto.APIMessage) (*dto.GroupMessageResponse, error) {
	m.groupCalls++
	m.lastTarget = groupID
	m.lastMsg = msg
	if m.err != nil {
		return nil, m.err
	}
	return &dto.GroupMessageResponse{Message: &dto.Message{ID: m.msgID}}, nil
}

func (m *mockMessagesOpenAPI) totalCalls() int { return m.c2cCalls + m.groupCalls }

func newMessageRequest(body string) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/webui/api/1/messages", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, w
}

// TestMessagesNilAPIV2 覆盖 §4.6 503：AppID 未配置/机器人详情获取失败时 apiV2 为 nil。
func TestMessagesNilAPIV2(t *testing.T) {
	gin.SetMode(gin.TestMode)

	c, w := newMessageRequest(`{"target_type":"c2c","target":"oUser","content":"hi"}`)
	HandleMessagesRequest(c, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["code"] != float64(503) || m["message"] != "api not available" {
		t.Errorf("503 错误体 = %v", m)
	}
}

// TestMessagesValidation400 覆盖 §4.6 全部分支：JSON 解析失败 / target_type 非法 / target 空 /
// content 空 / content 超 2000 runes；且校验失败不得触达发送。
func TestMessagesValidation400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	cases := []struct{ name, body string }{
		{"非法 JSON", `{`},
		{"target_type 非法", `{"target_type":"dm","target":"oUser","content":"hi"}`},
		{"target 空", `{"target_type":"c2c","target":"","content":"hi"}`},
		{"content 空", `{"target_type":"c2c","target":"oUser","content":""}`},
		{"content 超 2000 runes", `{"target_type":"c2c","target":"oUser","content":"` + strings.Repeat("a", 2001) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockMessagesOpenAPI{msgID: "mock-msg-id"}
			c, w := newMessageRequest(tc.body)
			HandleMessagesRequest(c, mock)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", w.Code, w.Body.String())
			}
			m := decodeJSONBody(t, w)
			if m["code"] != float64(400) {
				t.Errorf("400 错误体 code = %v, want 400", m["code"])
			}
			if msg, _ := m["message"].(string); msg == "" {
				t.Errorf("400 错误体 message 为空: %v", m)
			}
			if mock.totalCalls() != 0 {
				t.Errorf("校验失败仍触达发送：%d 次调用", mock.totalCalls())
			}
		})
	}
}

// TestMessagesC2CSuccess 覆盖 §4.6 200：c2c 成功 + 非数字 target 直通 OpenID + 消息形状。
func TestMessagesC2CSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	mock := &mockMessagesOpenAPI{msgID: "mock-msg-id"}
	c, w := newMessageRequest(`{"target_type":"c2c","target":"oUserOpenID123","content":"hello"}`)
	HandleMessagesRequest(c, mock)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["code"] != float64(0) || m["message"] != "ok" {
		t.Fatalf("200 体 = %v, want code=0 message=ok", m)
	}
	data, _ := m["data"].(map[string]any)
	if data == nil || data["msg_id"] != "mock-msg-id" {
		t.Errorf("data = %v, want msg_id=mock-msg-id", m["data"])
	}
	if mock.c2cCalls != 1 || mock.groupCalls != 0 {
		t.Errorf("c2c=%d group=%d, want 1/0", mock.c2cCalls, mock.groupCalls)
	}
	if mock.lastTarget != "oUserOpenID123" {
		t.Errorf("target 直通失败：%q", mock.lastTarget)
	}
	msg, ok := mock.lastMsg.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("消息类型 = %T, want *dto.MessageToCreate", mock.lastMsg)
	}
	if msg.Content != "hello" || msg.MsgType != 0 {
		t.Errorf("消息内容 = %+v, want Content=hello MsgType=0", msg)
	}
}

// TestMessagesGroupSuccess 覆盖 §4.6 200：group 成功路径。
func TestMessagesGroupSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	mock := &mockMessagesOpenAPI{msgID: "group-msg-id"}
	c, w := newMessageRequest(`{"target_type":"group","target":"groupOpenID456","content":"hi group"}`)
	HandleMessagesRequest(c, mock)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	if mock.groupCalls != 1 || mock.c2cCalls != 0 {
		t.Errorf("group=%d c2c=%d, want 1/0", mock.groupCalls, mock.c2cCalls)
	}
	if mock.lastTarget != "groupOpenID456" {
		t.Errorf("target 直通失败：%q", mock.lastTarget)
	}
}

// TestMessagesQQError502 覆盖 §4.6 502：QQ API 失败（含 22009 频控）→ FormatQQError 文案带上游错误码。
func TestMessagesQQError502(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	mock := &mockMessagesOpenAPI{err: errors.New(`PostC2CMessage failed: {"code":22009,"message":"触发频控"}`)}
	c, w := newMessageRequest(`{"target_type":"c2c","target":"oUser","content":"hi"}`)
	HandleMessagesRequest(c, mock)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["code"] != float64(502) {
		t.Errorf("502 错误体 code = %v, want 502", m["code"])
	}
	msg, _ := m["message"].(string)
	if !strings.Contains(msg, "22009") {
		t.Errorf("502 message 未带上游错误码 22009：%q", msg)
	}
}

// TestMessagesNumericTargetPassthrough 覆盖 §4.6 目标解析：纯数字虚拟 ID 反查失败（测试库无映射）
// → 直通当 OpenID 发送（虚拟 ID 与原始 OpenID 双兼容）。
func TestMessagesNumericTargetPassthrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	chdirIsolatedDir(t) // RetrieveRowByIDv2 → newDBLookup 自惰性开库，隔离且不自动清理（bbolt 锁）

	mock := &mockMessagesOpenAPI{msgID: "mock-msg-id"}
	c, w := newMessageRequest(`{"target_type":"c2c","target":"100001","content":"hi"}`)
	HandleMessagesRequest(c, mock)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	if mock.lastTarget != "100001" {
		t.Errorf("数字 target 反查失败应直通，得到 %q", mock.lastTarget)
	}
}

// TestMessagesPlainTextCQAtNotParsed 覆盖 §4.6 纯文本契约：复用出站链后
// [CQ:at,qq=all] 不得被渲染为 @全体 tag / 被剥离，正文其余部分原样保留。
func TestMessagesPlainTextCQAtNotParsed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	resetRateLimitersForTest()
	t.Cleanup(resetRateLimitersForTest)

	mock := &mockMessagesOpenAPI{msgID: "mock-msg-id"}
	c, w := newMessageRequest(`{"target_type":"group","target":"groupOpenID456","content":"[CQ:at,qq=all] [CQ:at,qq=123] hi"}`)
	HandleMessagesRequest(c, mock)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	msg, ok := mock.lastMsg.(*dto.MessageToCreate)
	if !ok {
		t.Fatalf("消息类型 = %T, want *dto.MessageToCreate", mock.lastMsg)
	}
	if strings.Contains(msg.Content, "<qqbot-at-everyone") || strings.Contains(msg.Content, "<@") || strings.Contains(msg.Content, "@") {
		t.Errorf("出站链把 CQ:at 解析成了提及: %q", msg.Content)
	}
	for _, want := range []string{"CQ:at,qq=all", "CQ:at,qq=123", "hi"} {
		if !strings.Contains(msg.Content, want) {
			t.Errorf("正文缺少 %q: %q", want, msg.Content)
		}
	}
}
