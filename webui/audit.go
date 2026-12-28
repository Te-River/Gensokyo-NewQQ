package webui

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// audit.go — 管理操作审计环形缓冲与只读查询端点。
// 只记录动作、脱敏目标与结果；不记录密码、cookie、CSRF token 或消息正文。

const (
	auditRingCap      = 500
	auditDefaultLimit = 100
	// auditFieldMaxRunes 限制单字段长度（runes）：防止未认证请求把攻击者可控的
	// 超长 username/路径写入环形缓冲造成内存放大（500 条 × 1MiB 级别）。
	auditFieldMaxRunes = 128
)

// truncateAuditField 按 UTF-8 rune 安全截断审计字段到 auditFieldMaxRunes。
func truncateAuditField(s string) string {
	r := []rune(s)
	if len(r) <= auditFieldMaxRunes {
		return s
	}
	return string(r[:auditFieldMaxRunes])
}

// maskLoginName 登录审计/日志用的用户名脱敏：保留前 2 个 rune，其余以 *** 代替（空串返回空）。
func maskLoginName(name string) string {
	r := []rune(name)
	if len(r) == 0 {
		return ""
	}
	if len(r) <= 2 {
		return string(r) + "***"
	}
	return string(r[:2]) + "***"
}

// AuditEntry 是单条管理操作审计记录。
type AuditEntry struct {
	Time   time.Time `json:"time"`
	IP     string    `json:"ip"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	Result string    `json:"result"`
}

var (
	auditMu   sync.Mutex
	auditRing []AuditEntry
)

// Audit 追加一条审计记录，超出容量丢弃最旧。
func Audit(ip, action, target, result string) {
	auditMu.Lock()
	defer auditMu.Unlock()
	auditRing = append(auditRing, AuditEntry{
		Time:   time.Now(),
		IP:     truncateAuditField(ip),
		Action: truncateAuditField(action),
		Target: truncateAuditField(target),
		Result: truncateAuditField(result),
	})
	if over := len(auditRing) - auditRingCap; over > 0 {
		auditRing = auditRing[over:]
	}
}

// RecentAudit 返回最近 limit 条审计（旧→新）；limit≤0 返回空切片。
func RecentAudit(limit int) []AuditEntry {
	auditMu.Lock()
	defer auditMu.Unlock()
	if limit <= 0 || len(auditRing) == 0 {
		return []AuditEntry{}
	}
	if limit > len(auditRing) {
		limit = len(auditRing)
	}
	out := make([]AuditEntry, limit)
	copy(out, auditRing[len(auditRing)-limit:])
	return out
}

// ResetAuditForTest 清空审计环形缓冲（测试隔离用）。
func ResetAuditForTest() {
	auditMu.Lock()
	auditRing = nil
	auditMu.Unlock()
}

// HandleAuditRequest GET /webui/api/{uin}/audit?limit=100 — 返回最近管理操作审计（时间 RFC3339）。
func HandleAuditRequest(c *gin.Context) {
	defer recoverJSON500(c)

	limit := auditDefaultLimit
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeJSONError(c, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = n
	}
	if limit > auditRingCap {
		limit = auditRingCap
	}
	c.JSON(http.StatusOK, gin.H{"entries": RecentAudit(limit)})
}
