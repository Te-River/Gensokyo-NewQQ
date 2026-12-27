package webui

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/idmap"
)

// contacts_test.go — 消息台联系人端点契约测试（users/groups 形状、数量上限截断）。
//
// 数据源口径：ids 身份桶群/用户共用，users 为 ListAllIdentities 全量导出（不过滤）；
// groups 由 ListAllGroups 按 config 桶 <id>:type=group 标记解析（WriteConfig 可播种标记，
// 与 /get_group_list 同键形）。idmap 库句柄进程级惰性开（newDBOnce）+ bbolt 锁持有至进程
// 退出，本文件测试按声明顺序串行执行（禁用 t.Parallel）；上限用例播种 501 条、断言后逐条
// 清理（ForceUnbindID/DeleteConfig，幂等）并复验空库，保证其后 data_test.go 的 total=0
// 断言不被污染。
// 503 分支在 webui 包内不可构造：idmap 句柄包私有、开库失败为进程级 fail-fast
// （mylog.Fatalf→os.Exit），仅 View 事务错误可触发——分支实现与 data.go 同款，靠评审覆盖。

func TestHandleContactsEmptyShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	chdirIsolatedDir(t) // 首次 idmap 调用在隔离目录触发惰性开库

	c, w := newDataRequest(http.MethodGet, "/webui/api/1/contacts")
	HandleContacts(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	if m["users_total"] != float64(0) || m["groups_total"] != float64(0) {
		t.Errorf("totals = %v/%v, want 0/0", m["users_total"], m["groups_total"])
	}
	users, okU := m["users"].([]any)
	groups, okG := m["groups"].([]any)
	if !okU || !okG || len(users) != 0 || len(groups) != 0 {
		t.Errorf("空形状 = users:%T(%v) groups:%T(%v), want 均为 []", m["users"], m["users"], m["groups"], m["groups"])
	}
}

func TestHandleContactsLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// 不 chdir：复用上一用例已开的库（同进程 newDBOnce）

	const total = contactsLimit + 1
	openIDs := make([]string, total)
	for i := range openIDs {
		openIDs[i] = fmt.Sprintf("cap-user-%04d", i)
		if _, err := idmap.StoreUserID(openIDs[i]); err != nil {
			t.Fatalf("seed identity %s: %v", openIDs[i], err)
		}
		if err := idmap.WriteConfig(openIDs[i], "type", "group"); err != nil {
			t.Fatalf("seed group marker %s: %v", openIDs[i], err)
		}
	}
	// 清理幂等（删除不存在的键不报错）：defer 兜底断言失败路径，正常路径在复验前内联执行
	cleanup := func() {
		for _, openID := range openIDs {
			if _, err := idmap.ForceUnbindID(openID); err != nil {
				t.Errorf("cleanup unbind %s: %v", openID, err)
			}
			if err := idmap.DeleteConfig(openID, "type"); err != nil {
				t.Errorf("cleanup marker %s: %v", openID, err)
			}
		}
	}
	defer cleanup()

	c, w := newDataRequest(http.MethodGet, "/webui/api/1/contacts")
	HandleContacts(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	m := decodeJSONBody(t, w)
	// 共用桶：播种的 501 个群同时出现在 users（不过滤口径）
	if m["users_total"] != float64(total) || m["groups_total"] != float64(total) {
		t.Errorf("totals = %v/%v, want %d/%d", m["users_total"], m["groups_total"], total, total)
	}
	users, _ := m["users"].([]any)
	groups, _ := m["groups"].([]any)
	if len(users) != contactsLimit || len(groups) != contactsLimit {
		t.Fatalf("截断 = users:%d groups:%d, want 各 %d", len(users), len(groups), contactsLimit)
	}
	// 单条形状：virtual_id 数字 / openid 字符串 / name 字符串（群名无本地缓存 → 空串）
	for name, item := range map[string]any{"users[0]": users[0], "groups[0]": groups[0]} {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("%s 形状 = %T, want object", name, item)
		}
		if _, ok := entry["virtual_id"].(float64); !ok {
			t.Errorf("%s virtual_id = %v (%T), want number", name, entry["virtual_id"], entry["virtual_id"])
		}
		if _, ok := entry["openid"].(string); !ok {
			t.Errorf("%s openid = %v (%T), want string", name, entry["openid"], entry["openid"])
		}
		if _, ok := entry["name"].(string); !ok {
			t.Errorf("%s name = %v (%T), want string", name, entry["name"], entry["name"])
		}
	}

	// 清理后库回空——保护 data_test.go 的 total=0 断言
	cleanup()
	c2, w2 := newDataRequest(http.MethodGet, "/webui/api/1/contacts")
	HandleContacts(c2)
	m2 := decodeJSONBody(t, w2)
	if m2["users_total"] != float64(0) || m2["groups_total"] != float64(0) {
		t.Errorf("清理后 totals = %v/%v, want 0/0（污染后续测试）", m2["users_total"], m2["groups_total"])
	}
}
