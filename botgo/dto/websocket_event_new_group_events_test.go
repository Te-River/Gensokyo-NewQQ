package dto

// 本文件是 tester 对官方 2026-12-11 新增的 4 个群事件 intent 映射的补充测试
// （websocket_event.go:80-81）：
//   - GROUP_BOT_RECV_SCOPE_CHANGE / GROUP_BOT_PROACTIVE_MSG_CHANGE /
//     GROUP_MEMBER_ROLE_CHANGE / GROUP_BOT_PERMISSION_CHANGE
//     应全部归属 IntentGroupMessages（1<<25），且不泄漏到其他 intent。

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// newGroupEvents 列出待钉住 intent 映射的 4 个新增群事件。
var newGroupEvents = []EventType{
	EventGroupBotRecvScopeChange,
	EventGroupBotProactiveMsgChange,
	EventGroupMemberRoleChange,
	EventGroupBotPermissionChange,
}

// TestIntentEventMapNewGroupEvents 钉住正向映射：每个新增事件都出现在
// intentEventMap[IntentGroupMessages] 事件表中，且 EventToIntent 反查恰好命中
// IntentGroupMessages（不叠加其他 intent 位）。
func TestIntentEventMapNewGroupEvents(t *testing.T) {
	for _, event := range newGroupEvents {
		t.Run(string(event), func(t *testing.T) {
			assert.Contains(t, intentEventMap[IntentGroupMessages], event,
				"新增事件 %s 应出现在 intentEventMap[IntentGroupMessages] 事件表中", event)
			assert.Equal(t, IntentGroupMessages, EventToIntent(event),
				"新增事件 %s 的 EventToIntent 应恰好命中 IntentGroupMessages", event)
		})
	}
}

// TestIntentGroupMessagesBitAndNoLeak 钉住 intent 位契约（1<<25），以及 4 个
// 新增事件合并反查仍等于 IntentGroupMessages（无位泄漏到其他 intent）。
func TestIntentGroupMessagesBitAndNoLeak(t *testing.T) {
	assert.Equal(t, Intent(1<<25), IntentGroupMessages, "IntentGroupMessages 应为 1<<25")

	combined := EventToIntent(newGroupEvents...)
	assert.Equal(t, IntentGroupMessages, combined,
		"4 个新增事件合并反查应仍等于 IntentGroupMessages（无位泄漏）")
}
