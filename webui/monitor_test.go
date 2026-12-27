package webui

import (
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

// monitor_test.go — 监控环形缓冲与 /api/status 附加字段测试（架构契约 §4.5）。
// 环形缓冲为包级全局：每个用例先行重置、结束再重置，避免污染包内其他测试（串行执行）。

func resetMonitorRing() {
	monitorRingMu.Lock()
	monitorRing = nil
	monitorRingMu.Unlock()
}

// TestMonitorRingCapAndOrder 覆盖：cap 60 溢出截断、旧→新顺序、最旧丢弃。
func TestMonitorRingCapAndOrder(t *testing.T) {
	resetMonitorRing()
	defer resetMonitorRing()

	total := monitorHistoryCap + 40
	for i := 0; i < total; i++ {
		appendMonitorSample(MonitorSample{T: int64(i), CPU: float64(i)})
	}

	history := getMonitorHistory()
	if len(history) != monitorHistoryCap {
		t.Fatalf("history 长度 = %d, want %d", len(history), monitorHistoryCap)
	}
	if history[0].T != 40 {
		t.Errorf("最旧采样 t = %d, want 40（前 40 条应被丢弃）", history[0].T)
	}
	if history[len(history)-1].T != int64(total-1) {
		t.Errorf("最新采样 t = %d, want %d", history[len(history)-1].T, total-1)
	}
	for i := 1; i < len(history); i++ {
		if history[i].T <= history[i-1].T {
			t.Fatalf("history 非旧→新顺序：%d 在 %d 之后", history[i].T, history[i-1].T)
		}
	}
}

// TestMonitorRingConcurrentAccess 覆盖：并发 append + 读取快照无竞态 panic，cap 仍成立。
func TestMonitorRingConcurrentAccess(t *testing.T) {
	resetMonitorRing()
	defer resetMonitorRing()

	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(2)
		go func(base int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				appendMonitorSample(MonitorSample{T: int64(base*1000 + i)})
			}
		}(w)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_ = getMonitorHistory()
			}
		}()
	}
	wg.Wait()

	if history := getMonitorHistory(); len(history) != monitorHistoryCap {
		t.Fatalf("history 长度 = %d, want %d", len(history), monitorHistoryCap)
	}
}

// TestStatusExtrasShape 覆盖 §4.5 附加字段形状：history/counters/uptime_seconds/last_message_time。
func TestStatusExtrasShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resetMonitorRing() // 本用例断言 history 为空，先行重置保证与执行顺序无关

	extras := statusExtras()

	history, ok := extras["history"].([]MonitorSample)
	if !ok || len(history) != 0 {
		t.Fatalf("history = %v (%T), want 空切片", extras["history"], extras["history"])
	}
	counters, ok := extras["counters"].(gin.H)
	if !ok {
		t.Fatalf("counters 形状错误: %T", extras["counters"])
	}
	for _, key := range []string{"received", "sent", "errors", "slow_events"} {
		if _, ok := counters[key]; !ok {
			t.Errorf("counters 缺少键 %s", key)
		}
	}
	if uptime, ok := extras["uptime_seconds"].(float64); !ok || uptime <= 0 {
		t.Errorf("uptime_seconds = %v, want > 0", extras["uptime_seconds"])
	}
	if _, ok := extras["last_message_time"].(int64); !ok {
		t.Errorf("last_message_time 形状错误: %T", extras["last_message_time"])
	}
}
