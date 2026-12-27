package config

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestWatcherDebounce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	base := []byte("version: 1\nsettings:\n  app_id: 12345\n")
	if err := os.WriteFile(path, base, 0600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	count := 0
	w, err := NewWatcher(path, 300*time.Millisecond, func() error {
		mu.Lock()
		count++
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	defer w.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Start(ctx)

	// 事件风暴：短时间内连续写入，debounce 后应只触发 1 次
	for i := 0; i < 4; i++ {
		if err := os.WriteFile(path, base, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		c := count
		mu.Unlock()
		if c == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	mu.Lock()
	c := count
	mu.Unlock()
	if c != 1 {
		t.Fatalf("debounce failed: reload count = %d, want 1 (storm of 4 writes)", c)
	}
}

// TestWatcherHandleEvent 钉新链 watcher 事件处理语义（账本 #77）：只关心配置文件自身的事件
// （目录监听的噪声过滤掉）；Create（rename-over 替换/重建）先重挂文件监听再参与 debounce。
// fsnotify 事件投递层平台依赖（Linux inode / Windows 目录掩码），跟随旧链修复先例不写
// flaky 单测，此处直接构造事件验证处理逻辑；投递本身由「文件+父目录」双监听在生产保证。
func TestWatcherHandleEvent(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := "config.yml"
	if err := os.WriteFile(path, []byte("version: 2\nsettings:\n  app_id: 12345\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(path, 300*time.Millisecond, func() error { return nil })
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	defer w.Close()

	// 目录监听带来的其他文件事件不触发重载
	if w.handleEvent(fsnotify.Event{Name: filepath.Join(dir, "other.yml"), Op: fsnotify.Write}) {
		t.Fatal("其他文件事件不应触发重载")
	}
	// 配置文件原地写入触发重载
	if !w.handleEvent(fsnotify.Event{Name: path, Op: fsnotify.Write}) {
		t.Fatal("配置文件 Write 事件应触发重载")
	}
	// 目录监听的事件名形如 "./config.yml"，Clean 后应匹配
	if !w.handleEvent(fsnotify.Event{Name: "." + string(filepath.Separator) + "config.yml", Op: fsnotify.Write}) {
		t.Fatal("目录监听事件名 Clean 后应匹配")
	}
	// Create（rename-over 替换）：触发重载，且重挂文件监听不报错（文件存在）
	if !w.handleEvent(fsnotify.Event{Name: path, Op: fsnotify.Create}) {
		t.Fatal("配置文件 Create 事件应触发重载")
	}
}
