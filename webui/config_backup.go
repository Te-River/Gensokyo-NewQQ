package webui

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	configbootstrap "github.com/hoshinonyaruko/gensokyo/internal/infrastructure/config"
	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// config_backup.go — 配置备份 / 恢复 / 差异预览端点（复用 configbootstrap 的实现）：
//
//	GET  /webui/api/{uin}/config/backups  备份列表（新→旧）
//	POST /webui/api/{uin}/config/backups  为当前配置创建一份备份
//	POST /webui/api/{uin}/config/restore  从备份名恢复（恢复前校验 + 备份当前配置）
//	POST /webui/api/{uin}/config/preview  当前配置 vs 提交内容 的差异预览（只读）
//
// 全部端点走 webuiAPIGuard（鉴权 + CSRF + 请求体 1MiB 上限）并写审计。

// configBackupResponse 是备份列表项的统一输出形状。
type configBackupResponse struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

// HandleConfigBackupsList GET /webui/api/{uin}/config/backups
func HandleConfigBackupsList(c *gin.Context) {
	defer recoverJSON500(c)

	backups, err := configbootstrap.ListBackups(configFilePath)
	if err != nil {
		mylog.Printf("webui: list config backups failed: %v", err)
		writeJSONError(c, http.StatusInternalServerError, "failed to list backups")
		return
	}
	out := make([]configBackupResponse, 0, len(backups))
	for _, b := range backups {
		out = append(out, configBackupResponse{
			Name:    b.Name,
			Size:    b.Size,
			ModTime: b.ModTime.Format(time.RFC3339),
		})
	}
	c.JSON(http.StatusOK, gin.H{"backups": out})
}

// HandleConfigBackupCreate POST /webui/api/{uin}/config/backups
func HandleConfigBackupCreate(c *gin.Context) {
	defer recoverJSON500(c)

	ip := c.ClientIP()
	info, err := configbootstrap.BackupFile(configFilePath)
	if err != nil {
		Audit(ip, "config_backup", "config", "error")
		mylog.Printf("webui: create config backup failed: %v", err)
		writeJSONError(c, http.StatusInternalServerError, "failed to create backup")
		return
	}
	Audit(ip, "config_backup", info.Name, "ok")
	c.JSON(http.StatusOK, gin.H{
		"name": info.Name,
		"size": info.Size,
	})
}

// HandleConfigRestore POST /webui/api/{uin}/config/restore  body: {"name":"<备份名>"}
func HandleConfigRestore(c *gin.Context) {
	defer recoverJSON500(c)

	var body struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		if isBodyTooLarge(err) {
			writeJSONError(c, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeJSONError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeJSONError(c, http.StatusBadRequest, "backup name is required")
		return
	}

	ip := c.ClientIP()
	if err := configbootstrap.RestoreBackup(configFilePath, name); err != nil {
		status := http.StatusBadRequest
		var ce *configbootstrap.Error
		if errors.As(err, &ce) && ce.Kind == configbootstrap.KindIO {
			status = http.StatusInternalServerError
		}
		Audit(ip, "config_restore", truncateAuditField(name), "error")
		mylog.Printf("webui: restore config backup failed: %v", err)
		writeJSONError(c, status, "failed to restore backup")
		return
	}
	Audit(ip, "config_restore", truncateAuditField(name), "ok")
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "restored"})
}

// HandleConfigPreview POST /webui/api/{uin}/config/preview  body: {"content":"<YAML 文本>"}
func HandleConfigPreview(c *gin.Context) {
	defer recoverJSON500(c)

	var body struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		if isBodyTooLarge(err) {
			writeJSONError(c, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeJSONError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	current, err := os.ReadFile(configFilePath)
	if err != nil {
		mylog.Printf("webui: read current config failed: %v", err)
		writeJSONError(c, http.StatusInternalServerError, "failed to read current config")
		return
	}
	diff, err := configbootstrap.DiffConfig(current, []byte(body.Content))
	if err != nil {
		Audit(c.ClientIP(), "config_preview", "config", "error")
		writeJSONError(c, http.StatusBadRequest, "invalid config content")
		return
	}
	Audit(c.ClientIP(), "config_preview", "config", "ok")
	c.JSON(http.StatusOK, gin.H{"diff": diff})
}
