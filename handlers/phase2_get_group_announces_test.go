package handlers

// Phase 2（官方 2026-12 群公告接口）：get_group_announces 参数校验与分页透传。
// 钉住：group_id 必选（缺失回 1400 且不触碰上游）、limit 默认 10 / 上限 50 截断、
// cursor 原样透传、上游失败回 100 带真实错误、成功回执 data 携带 announces/next_cursor。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// mockAnnouncesOpenAPI 捕获 GetGroupAnnounces 入参；其余方法走嵌入接口兜底 panic
// （与 group_member_test.go / send_msg_md_gate_test.go 同款桩风格）。
type mockAnnouncesOpenAPI struct {
	openapi.OpenAPI

	calls       int
	lastGroupID string
	lastCursor  string
	lastLimit   int
	resp        *dto.GroupAnnouncementList
	err         error
}

func (m *mockAnnouncesOpenAPI) GetGroupAnnounces(_ context.Context, groupOpenID, cursor string, limit int) (*dto.GroupAnnouncementList, error) {
	m.calls++
	m.lastGroupID, m.lastCursor, m.lastLimit = groupOpenID, cursor, limit
	if m.err != nil {
		return nil, m.err
	}
	return m.resp, nil
}

// announceTestMessage 构造 get_group_announces 的 action 入参（原生 OpenID 群直通，不查 idmap）。
func announceTestMessage(groupID interface{}, cursor string, limit int) callapi.ActionMessage {
	return callapi.ActionMessage{
		Action: "get_group_announces",
		Params: callapi.ParamsContent{GroupID: groupID, Cursor: cursor, Limit: limit},
		Echo:   "announces-echo",
	}
}

// TestGetGroupAnnouncesMissingGroupID group_id 缺失 → 1400/failed，且不调用上游。
func TestGetGroupAnnouncesMissingGroupID(t *testing.T) {
	mock := &mockAnnouncesOpenAPI{}
	client := &contractTestClient{}

	raw, err := GetGroupAnnounces(client, nil, mock, announceTestMessage(nil, "", 0))
	if err != nil {
		t.Fatalf("GetGroupAnnounces: %v", err)
	}
	assertFailedReceipt(t, client, raw, sendParamRetCode, "announces-echo")
	if mock.calls != 0 {
		t.Errorf("缺 group_id 时不应调用上游: calls=%d", mock.calls)
	}
	if msg, _ := client.last["message"].(string); msg == "" {
		t.Errorf("失败回执应携带说明信息: %v", client.last)
	}
}

// TestGetGroupAnnouncesLimitBoundaries limit 默认 10 / 上限 50：<=0 用默认值，>50 截断，边界值直通。
func TestGetGroupAnnouncesLimitBoundaries(t *testing.T) {
	cases := []struct {
		name  string
		limit int
		want  int
	}{
		{"零值用默认10", 0, 10},
		{"负数用默认10", -5, 10},
		{"小于上限直通", 7, 7},
		{"恰为上限直通", 50, 50},
		{"超上限截断为50", 51, 50},
		{"远超上限截断为50", 100, 50},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockAnnouncesOpenAPI{resp: &dto.GroupAnnouncementList{}}
			client := &contractTestClient{}

			if _, err := GetGroupAnnounces(client, nil, mock, announceTestMessage(openID32('g'), "", tc.limit)); err != nil {
				t.Fatalf("GetGroupAnnounces: %v", err)
			}
			if mock.calls != 1 {
				t.Fatalf("应调用一次上游: calls=%d", mock.calls)
			}
			if mock.lastLimit != tc.want {
				t.Errorf("limit = %d, want %d", mock.lastLimit, tc.want)
			}
			if mock.lastGroupID != openID32('g') {
				t.Errorf("32 位原生 OpenID 应直通: got %q", mock.lastGroupID)
			}
		})
	}
}

// TestGetGroupAnnouncesCursorPassthrough cursor 原样透传（空串为首页）。
func TestGetGroupAnnouncesCursorPassthrough(t *testing.T) {
	cases := []struct {
		name   string
		cursor string
	}{
		{"空串首页", ""},
		{"官方游标透传", "1785767153250497"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockAnnouncesOpenAPI{resp: &dto.GroupAnnouncementList{}}
			client := &contractTestClient{}

			if _, err := GetGroupAnnounces(client, nil, mock, announceTestMessage(openID32('g'), tc.cursor, 0)); err != nil {
				t.Fatalf("GetGroupAnnounces: %v", err)
			}
			if mock.lastCursor != tc.cursor {
				t.Errorf("cursor = %q, want %q（必须原样透传，不得自行编造）", mock.lastCursor, tc.cursor)
			}
		})
	}
}

// TestGetGroupAnnouncesSuccessData 成功回执 retcode 0，data 携带 announces 列表与 next_cursor。
func TestGetGroupAnnouncesSuccessData(t *testing.T) {
	mock := &mockAnnouncesOpenAPI{resp: &dto.GroupAnnouncementList{
		Announces: []dto.GroupAnnouncement{
			{Content: "入群须知", Type: "instruction", PublisherName: "群主"},
			{Content: "群公告", Type: "announcement", PublisherName: "管理员"},
		},
		NextCursor: "cursor-next",
	}}
	client := &contractTestClient{}

	raw, err := GetGroupAnnounces(client, nil, mock, announceTestMessage(openID32('g'), "cursor-in", 20))
	if err != nil {
		t.Fatalf("GetGroupAnnounces: %v", err)
	}
	got := decodeActionReceipt(t, raw)
	if got["retcode"] != float64(0) || got["status"] != "ok" {
		t.Fatalf("成功回执应为 retcode 0 / status ok: %v", got)
	}
	data, ok := got["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("data 应为对象: %v", got["data"])
	}
	if data["next_cursor"] != "cursor-next" {
		t.Errorf("data.next_cursor = %v, want cursor-next", data["next_cursor"])
	}
	announces, ok := data["announces"].([]interface{})
	if !ok || len(announces) != 2 {
		t.Fatalf("data.announces 应为 2 项列表: %v", data["announces"])
	}
	first, _ := announces[0].(map[string]interface{})
	if first["content"] != "入群须知" || first["type"] != "instruction" {
		t.Errorf("首项公告字段丢失: %v", first)
	}
	// 客户端回执与返回体同一标准
	if client.last == nil || client.last["retcode"] != float64(0) {
		t.Errorf("客户端应收到 retcode 0 回执: %v", client.last)
	}
}

// TestGetGroupAnnouncesUpstreamError 上游失败 → 100/failed，message 带真实错误码。
// （历史 handler 沿用旧标准 100，见 set_group_add_request.go 回执码注释。）
func TestGetGroupAnnouncesUpstreamError(t *testing.T) {
	mock := &mockAnnouncesOpenAPI{err: errors.New(`GetGroupAnnounces failed: {"code":40062003,"message":"无操作权限"}`)}
	client := &contractTestClient{}

	raw, err := GetGroupAnnounces(client, nil, mock, announceTestMessage(openID32('g'), "", 0))
	if err != nil {
		t.Fatalf("GetGroupAnnounces: %v", err)
	}
	assertFailedReceipt(t, client, raw, 100, "announces-echo")
	if msg, _ := client.last["message"].(string); !strings.Contains(msg, "40062003") {
		t.Errorf("message 应带上游真实错误: %q", msg)
	}
}