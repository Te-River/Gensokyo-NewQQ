//go:build small

package webui

import (
	"time"

	"github.com/gin-gonic/gin"
)

// StartMonitorSampler 精简构建空实现：不启动采样器，history 恒 []（§4.5 small→history:[]）。
func StartMonitorSampler() {}

func handleSysInfo(c *gin.Context) {
	// 小型构建: 返回模拟数据，不依赖 gopsutil
	sysInfo := gin.H{
		"cpu_percent": 0.0,
		"memory": gin.H{
			"total":     0,
			"available": 0,
			"used":      0,
			"percent":   0.0,
		},
		"disk": gin.H{
			"total":   0,
			"free":    0,
			"percent": 0.0,
		},
		"boot_time": time.Now().Unix(),
		"process": gin.H{
			"pid":         0,
			"status":      "running",
			"memory_used": 0,
			"cpu_percent": 0.0,
			"start_time":  time.Now().Unix(),
		},
	}
	// §4.5 附加字段：history 恒 []，counters/uptime_seconds/last_message_time 为真值
	for k, v := range statusExtras() {
		sysInfo[k] = v
	}
	c.JSON(200, sysInfo)
}
