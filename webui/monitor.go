package webui

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/botstats"
	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// monitor.go — 监控后台采样环形缓冲与 /api/status 附加字段（架构契约 §4.5）。
// 双 build tag 共用：环形缓冲与附加字段装配在本文件；采样 goroutine 仅由
// monitor_real.go（!small）启动，small 桩的 StartMonitorSampler 为空实现、history 恒 []。

const (
	// monitorSampleInterval 为采样间隔；monitorHistoryCap × 间隔 = 5 分钟历史窗口。
	monitorSampleInterval = 5 * time.Second
	monitorHistoryCap     = 60
)

// MonitorSample 是单次监控采样：t=unix 秒；cpu/mem/disk=百分比；procRSS=字节；procCPUPercent=百分比。
type MonitorSample struct {
	T              int64   `json:"t"`
	CPU            float64 `json:"cpu"`
	Mem            float64 `json:"mem"`
	Disk           float64 `json:"disk"`
	ProcRSS        uint64  `json:"proc_rss"`
	ProcCPUPercent float64 `json:"proc_cpu"`
}

var (
	monitorRingMu sync.Mutex
	monitorRing   []MonitorSample
)

// appendMonitorSample 追加一条采样到环形缓冲，超出容量丢弃最旧（历史在服务端，切页不丢）。
func appendMonitorSample(s MonitorSample) {
	monitorRingMu.Lock()
	defer monitorRingMu.Unlock()
	monitorRing = append(monitorRing, s)
	if over := len(monitorRing) - monitorHistoryCap; over > 0 {
		monitorRing = monitorRing[over:]
	}
}

// getMonitorHistory 返回历史快照（旧→新）；采样器未启动时返回空切片（JSON []）。
func getMonitorHistory() []MonitorSample {
	monitorRingMu.Lock()
	defer monitorRingMu.Unlock()
	out := make([]MonitorSample, len(monitorRing))
	copy(out, monitorRing)
	return out
}

// statusExtras 装配 /api/status 的附加字段（§4.5，既有字段形状一字不改）：
// history（环形快照）、counters（mylog 原子计数）、uptime_seconds（进程启动至今）、
// last_message_time（botstats；DB 未初始化或读取失败时为 0）。
func statusExtras() gin.H {
	_, _, lastMessageTime, err := botstats.GetStats()
	if err != nil {
		lastMessageTime = 0
	}
	return gin.H{
		"history": getMonitorHistory(),
		"counters": gin.H{
			"received":    atomic.LoadUint64(&mylog.MetricMsgReceived),
			"sent":        atomic.LoadUint64(&mylog.MetricMsgSent),
			"errors":      atomic.LoadUint64(&mylog.MetricErrorCount),
			"slow_events": atomic.LoadUint64(&mylog.MetricSlowEvents),
		},
		"uptime_seconds":    time.Since(mylog.StartTime).Seconds(),
		"last_message_time": lastMessageTime,
	}
}
