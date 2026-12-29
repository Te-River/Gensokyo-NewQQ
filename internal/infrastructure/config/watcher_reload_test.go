package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatcherReloadErrorKeepsOldSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, readFixture(t, "v2-basic.yml"), 0600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(path)
	if err := m.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	attempts := make(chan error, 8)
	w, err := NewWatcher(path, 150*time.Millisecond, func() error {
		err := m.Reload()
		attempts <- err
		return err
	})
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Start(ctx)

	waitAttempt := func() error {
		t.Helper()
		select {
		case err := <-attempts:
			return err
		case <-time.After(3 * time.Second):
			t.Fatal("等待 watcher 重载回调超时")
			return nil
		}
	}

	// 写入损坏配置：重载失败，旧快照不变
	if err := os.WriteFile(path, []byte("version: 2\nsettings: [broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := waitAttempt(); err == nil {
		t.Fatal("损坏配置的重载应返回错误")
	}
	if got := m.Snapshot().Config().QQ.AppID; got != 12345 {
		t.Fatalf("失败重载后旧快照丢失: app_id = %d", got)
	}

	// 写回合法配置：重载成功（app_id 改为 67890）
	fixed := []byte("version: 2\nsettings:\n  app_id: 67890\n")
	if err := os.WriteFile(path, fixed, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := waitAttempt(); err == nil {
			if got := m.Snapshot().Config().QQ.AppID; got == 67890 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("修复配置后重载未生效")
		}
	}
}
