package handlers

// Phase 2 修复环 M1：[CQ:stream] 终片 suggest_prompt 的 20/10 分支。
// streamCache 为未导出全局变量，外部测试包（handlers_test）不可达，
// 本文件是 package handlers 内部测试，直调 sendStream 钉住终片分支。
// mock 沿用 phase2C2CMock 手法：嵌入 openapi.OpenAPI 接口兜底，仅覆写
// PostC2CStreamMessage；返回 nil resp 使回执走 nil 分支（message_id=0），
// 避免触发缓存/idmap 写入副作用。

import (
	"context"
	"reflect"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// streamFinishMock 捕获每一次 PostC2CStreamMessage 调用（含次序），其余方法走嵌入接口兜底。
type streamFinishMock struct {
	openapi.OpenAPI
	streams []*dto.StreamChunk
}

func (m *streamFinishMock) PostC2CStreamMessage(_ context.Context, _ string, chunk *dto.StreamChunk) (*dto.C2CMessageResponse, error) {
	m.streams = append(m.streams, chunk)
	return nil, nil
}

// runStreamFinish 预置流式缓存（等价 start 片已成功发送、缓存 Index=2），
// 再以 type=finish 调 sendStream。每个用例使用独立 qq 键并经 t.Cleanup 清理，
// 避免全局 streamCache 跨用例串扰。返回捕获到的 mock。
func runStreamFinish(t *testing.T, qq string, prompts callapi.StringList, wakeup bool) *streamFinishMock {
	t.Helper()
	streamCache.Store(qq, &streamInfo{StreamMsgID: "stream-msg-finish", Index: 2})
	t.Cleanup(func() { streamCache.Delete(qq) })

	mock := &streamFinishMock{}
	client := &contractTestClient{}
	message := &callapi.ActionMessage{
		Action: "send_private_msg",
		Params: callapi.ParamsContent{UserID: "900001", SuggestPrompts: prompts},
		Echo:   "stream-finish",
	}
	found := map[string][]string{"stream": {`{"type":"finish","qq":"` + qq + `"}`}}
	if _, present := sendStream(client, message, "stream-msgid-1", "900001", "终片正文", found, mock, wakeup); !present {
		t.Fatal("存在 stream 项, sendStream 应返回 present=true")
	}
	if _, ok := found["stream"]; ok {
		t.Error("stream 项应被消费（从 foundItems 删除）")
	}
	return mock
}

// TestSendStreamFinishWithSuggestUsesInputState20 有合法 suggest（≤3 条）终片：
// InputState=20 携带 SuggestPrompts，且只发这一片——20 取代 10，不再另发 10。
func TestSendStreamFinishWithSuggestUsesInputState20(t *testing.T) {
	mock := runStreamFinish(t, "finish-suggest-with", callapi.StringList([]string{"第一条", "第二条", "第三条"}), false)
	if len(mock.streams) != 1 {
		t.Fatalf("有 suggest 终片应恰好一片（20 携带建议、不另发 10）, got %d", len(mock.streams))
	}
	chunk := mock.streams[0]
	if chunk.InputState != 20 {
		t.Errorf("InputState = %d, want 20（消息发送完成、携带 suggest）", chunk.InputState)
	}
	want := []dto.SuggestPrompt{{Text: "第一条"}, {Text: "第二条"}, {Text: "第三条"}}
	if !reflect.DeepEqual(chunk.SuggestPrompts, want) {
		t.Errorf("SuggestPrompts = %+v, want %+v", chunk.SuggestPrompts, want)
	}
	if chunk.StreamMsgID != "stream-msg-finish" {
		t.Errorf("StreamMsgID = %q, want %q（沿用缓存）", chunk.StreamMsgID, "stream-msg-finish")
	}
	if chunk.Index != 3 {
		t.Errorf("Index = %d, want 3（缓存 Index=2 递增 1）", chunk.Index)
	}
	if chunk.ContentRaw != "终片正文" {
		t.Errorf("ContentRaw = %q, want %q", chunk.ContentRaw, "终片正文")
	}
}

// TestSendStreamFinishWithoutSuggestKeepsInputState10 无 suggest 终片：
// 维持 InputState=10（生成结束），不携带 suggest 字段。
func TestSendStreamFinishWithoutSuggestKeepsInputState10(t *testing.T) {
	cases := []struct {
		name    string
		qq      string
		prompts callapi.StringList
	}{
		{"未传（nil）", "finish-no-suggest-nil", nil},
		{"空切片", "finish-no-suggest-empty", callapi.StringList([]string{})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := runStreamFinish(t, tc.qq, tc.prompts, false)
			if len(mock.streams) != 1 {
				t.Fatalf("终片应恰好一片, got %d", len(mock.streams))
			}
			chunk := mock.streams[0]
			if chunk.InputState != 10 {
				t.Errorf("InputState = %d, want 10（无 suggest 维持生成结束）", chunk.InputState)
			}
			if len(chunk.SuggestPrompts) != 0 {
				t.Errorf("无 suggest 不应携带: %+v", chunk.SuggestPrompts)
			}
		})
	}
}

// TestSendStreamFinishInvalidSuggestFallsBackToInputState10 非法 suggest（4 条超限）终片：
// 校验失败仅记日志跳过，终片仍以 InputState=10 发出、不携带 suggest（不阻断正文终片）。
func TestSendStreamFinishInvalidSuggestFallsBackToInputState10(t *testing.T) {
	mock := runStreamFinish(t, "finish-suggest-invalid", callapi.StringList([]string{"a", "b", "c", "d"}), false)
	if len(mock.streams) != 1 {
		t.Fatalf("非法 suggest 终片仍应恰好发一片, got %d", len(mock.streams))
	}
	chunk := mock.streams[0]
	if chunk.InputState != 10 {
		t.Errorf("InputState = %d, want 10（校验失败回退生成结束）", chunk.InputState)
	}
	if len(chunk.SuggestPrompts) != 0 {
		t.Errorf("校验失败不应携带 suggest: %+v", chunk.SuggestPrompts)
	}
}

// TestSendStreamFinishWakeupIgnoresSuggest wakeup（主动召回）终片：即使有合法 suggest
// 也不携带，维持 InputState=10（wakeup 不携带 suggest，与非流式出站桥的门控一致）。
func TestSendStreamFinishWakeupIgnoresSuggest(t *testing.T) {
	mock := runStreamFinish(t, "finish-wakeup-suggest", callapi.StringList([]string{"第一条", "第二条"}), true)
	if len(mock.streams) != 1 {
		t.Fatalf("wakeup 终片应恰好发一片, got %d", len(mock.streams))
	}
	chunk := mock.streams[0]
	if chunk.InputState != 10 {
		t.Errorf("InputState = %d, want 10（wakeup 不携带 suggest，维持生成结束）", chunk.InputState)
	}
	if len(chunk.SuggestPrompts) != 0 {
		t.Errorf("wakeup 不应携带 suggest: %+v", chunk.SuggestPrompts)
	}
}

// TestSendStreamFinishDeletesStreamCacheEntry 终片后该 qq 的流式缓存条目被删除（防泄漏）。
func TestSendStreamFinishDeletesStreamCacheEntry(t *testing.T) {
	qq := "finish-cache-cleanup"
	runStreamFinish(t, qq, nil, false)
	if _, ok := streamCache.Load(qq); ok {
		t.Error("终片后 streamCache 条目应被删除")
	}
}