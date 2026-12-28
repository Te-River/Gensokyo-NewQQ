package echo

import (
	"runtime"
	"testing"
	"time"
)

func TestCleanupRoutineStopExitsGoroutine(t *testing.T) {
	baseline := runtime.NumGoroutine()

	StartCleanupRoutine()
	StopCleanupRoutine()
	StopCleanupRoutine()

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseline {
		t.Fatalf("Stop 后清理协程未退出: goroutines=%d, baseline=%d", got, baseline)
	}

	// 重复 Start/Stop 安全，且 Stop 后可重新启动
	StartCleanupRoutine()
	StartCleanupRoutine()
	StopCleanupRoutine()
	StopCleanupRoutine()
}
