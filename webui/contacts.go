package webui

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/idmap"
)

// contacts.go — QQ 式消息台联系人下拉/侧边栏（只读，不写库）。
// users = idmap.ListAllIdentities 全量导出（ids 身份桶群/用户共用，不做过滤）；
// groups = idmap.ListAllGroups 按 config 桶 <id>:type=group 标记解析（与 /get_group_list 同源）；
// 群名无本地缓存（官方 API 需逐群实时拉取），恒为空串。
// 数量上限保护：users/groups 各至多 contactsLimit 条，超出截断，真实总数经 *_total 上报。

// contactsLimit 是联系人端点单列表数量上限。
const contactsLimit = 500

// HandleContacts GET /webui/api/{uin}/contacts — 消息台联系人数据源。
func HandleContacts(c *gin.Context) {
	defer recoverJSON500(c)

	snapshot, err := idmap.ListAllIdentities()
	if err != nil {
		writeJSONError(c, http.StatusServiceUnavailable, "identity store unavailable")
		return
	}
	groups, err := idmap.ListAllGroups()
	if err != nil {
		writeJSONError(c, http.StatusServiceUnavailable, "group store unavailable")
		return
	}

	users := make([]gin.H, 0, contactsLimit)
	for i, m := range snapshot.Mappings {
		if i >= contactsLimit {
			break
		}
		users = append(users, gin.H{
			"virtual_id": m.VirtualID,
			"openid":     m.RealID,
			"name":       m.Username,
		})
	}
	groupItems := make([]gin.H, 0, contactsLimit)
	for i, g := range groups {
		if i >= contactsLimit {
			break
		}
		groupItems = append(groupItems, gin.H{
			"virtual_id": g.VirtualID,
			"openid":     g.OpenID,
			"name":       "",
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"users":        users,
		"users_total":  len(snapshot.Mappings),
		"groups":       groupItems,
		"groups_total": len(groups),
	})
}
