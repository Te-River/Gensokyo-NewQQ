package webui

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/botstats"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/idmap"
)

// data.go — WebUI 数据页只读端点（架构契约 §4.2-4.4）。
// 一律只读（bbolt View / sync.Map Range），无任何写入；错误体统一 {"code","message"}（writeJSONError）。
// 分页契约（§4.1）：page 从 1 起、size 默认 50，解析失败或 <1 → 400，>200 静默 clamp 200，
// page 超范围 → items:[] + 正确 total。

// parsePageSizer 解析 page/size 查询参数；非法时返回 ok=false（handler 转 400）。
func parsePageSizer(c *gin.Context) (page, size int, ok bool) {
	page, size = 1, 50
	if v := c.Query("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, 0, false
		}
		page = n
	}
	if v := c.Query("size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, 0, false
		}
		size = n
	}
	if size > 200 {
		size = 200
	}
	return page, size, true
}

// HandleDataIdmap GET /webui/api/{uin}/data/idmap — idmap 只读浏览。
// 双向语义：单行同时含 virtual_id 与 openid，q 两侧皆中；数据源 idmap.ListAllIdentities
// （bbolt View 只读），过滤/排序/分页在 handler 内完成（快照全量，§4.2）。
func HandleDataIdmap(c *gin.Context) {
	defer recoverJSON500(c)

	page, size, ok := parsePageSizer(c)
	if !ok {
		writeJSONError(c, http.StatusBadRequest, "invalid page or size")
		return
	}

	snapshot, err := idmap.ListAllIdentities()
	if err != nil {
		writeJSONError(c, http.StatusServiceUnavailable, "identity store unavailable")
		return
	}

	// q：对 openid / virtual_id 十进制串 / username 做不区分大小写子串匹配，空 q 不过滤
	mappings := snapshot.Mappings
	if q := strings.ToLower(strings.TrimSpace(c.Query("q"))); q != "" {
		filtered := mappings[:0]
		for _, m := range mappings {
			if strings.Contains(strings.ToLower(m.RealID), q) ||
				strings.Contains(strconv.FormatInt(m.VirtualID, 10), q) ||
				strings.Contains(strings.ToLower(m.Username), q) {
				filtered = append(filtered, m)
			}
		}
		mappings = filtered
	}

	// virtual_id 升序（稳定）
	sort.Slice(mappings, func(i, j int) bool { return mappings[i].VirtualID < mappings[j].VirtualID })

	// 分页：page 超范围 → 空 items + 正确 total；乘法前预检，防 (page-1)*size 溢出回绕落入有效区间
	total := len(mappings)
	var start int
	if page > total/size+1 {
		start = total
	} else {
		start = (page - 1) * size
	}
	end := start + size
	if end > total {
		end = total
	}

	items := make([]gin.H, 0, end-start)
	for _, m := range mappings[start:end] {
		items = append(items, gin.H{
			"virtual_id": m.VirtualID,
			"openid":     m.RealID,
			"username":   m.Username,
		})
	}
	c.JSON(http.StatusOK, gin.H{"total": total, "page": page, "size": size, "items": items})
}

// HandleDataEcho GET /webui/api/{uin}/data/echo — echo 内存缓存只读浏览（5 类别）。
// q：对 key/value 不区分大小写子串匹配，空 q 不过滤，total 为过滤后计数（同 idmap 端点语义）；
// 数据源 echo.ListEchoCategory（sync.Map Range 只读，key 升序稳定分页）；
// 全部为内存缓存，重启清空（§4.3，UI 文案须写明）。
func HandleDataEcho(c *gin.Context) {
	defer recoverJSON500(c)

	category := c.Query("category")
	switch category {
	case "cache", "lazy", "refidx", "counter", "routing":
	default:
		writeJSONError(c, http.StatusBadRequest, "unknown category")
		return
	}

	page, size, ok := parsePageSizer(c)
	if !ok {
		writeJSONError(c, http.StatusBadRequest, "invalid page or size")
		return
	}

	// q：对 key/value 不区分大小写子串匹配，空 q 不过滤
	q := strings.ToLower(strings.TrimSpace(c.Query("q")))
	rows, total, err := echo.ListEchoCategory(category, q, page, size)
	if err != nil {
		writeJSONError(c, http.StatusServiceUnavailable, "echo store unavailable")
		return
	}

	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, gin.H{
			"key":       r.Key,
			"value":     r.Value,
			"timestamp": r.Timestamp,
			"usage":     r.Usage,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"category": category,
		"total":    total,
		"page":     page,
		"size":     size,
		"items":    items,
	})
}

// HandleDataBotstats GET /webui/api/{uin}/data/botstats — 今日收发计数（日重置为惰性：
// 当天首条消息时才清零）+ 最后消息时间（unix 秒，0=无）（§4.4）。
func HandleDataBotstats(c *gin.Context) {
	defer recoverJSON500(c)

	received, sent, lastMessageTime, err := botstats.GetStats()
	if err != nil {
		writeJSONError(c, http.StatusServiceUnavailable, "stats store unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"received":          received,
		"sent":              sent,
		"last_message_time": lastMessageTime,
	})
}
