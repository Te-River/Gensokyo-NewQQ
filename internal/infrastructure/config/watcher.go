package config

import (
	"context"
	"log"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher 监听配置文件变化，以 debounce 合并事件风暴后触发一次重载。
type Watcher struct {
	path     string
	debounce time.Duration
	reload   func() error
	w        *fsnotify.Watcher
}

// NewWatcher 创建监听器并立即开始监听（同步 Add，保证 Start 前事件不丢失）。
// 同时监听配置文件与其父目录（与旧链 setupConfigWatcher 同款）：文件监听覆盖手动原地编辑；
// 目录监听覆盖 rename-over 落盘（os.Rename 原子写）——Linux 上替换会使旧 inode 的监听死亡，
// 目录监听则存活；Windows 上文件监听本就是父目录监听+名称过滤，rename-over 事件只经目录掩码发出。
func NewWatcher(path string, debounce time.Duration, reload func() error) (*Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := w.Add(path); err != nil {
		w.Close()
		return nil, err
	}
	if err := w.Add(filepath.Dir(path)); err != nil {
		w.Close()
		return nil, err
	}
	return &Watcher{path: path, debounce: debounce, reload: reload, w: w}, nil
}

// Start 运行监听循环（阻塞），通常以 goroutine 运行；ctx 取消时停止。
func (wt *Watcher) Start(ctx context.Context) {
	var timer *time.Timer
	var tick <-chan time.Time

	fire := func() {
		tick = nil
		if wt.reload == nil {
			return
		}
		if err := wt.reload(); err != nil {
			log.Printf("config watcher: reload failed, keeping old snapshot: %v", err)
		}
	}

	for {
		select {
		case <-ctx.Done():
			wt.Close()
			return
		case event, ok := <-wt.w.Events:
			if !ok {
				return
			}
			if !wt.handleEvent(event) {
				continue
			}
			// debounce：每次事件重置计时器
			if timer == nil {
				timer = time.NewTimer(wt.debounce)
			} else {
				timer.Reset(wt.debounce)
			}
			tick = timer.C
		case <-tick:
			fire()
		case _, ok := <-wt.w.Errors:
			if !ok {
				return
			}
		}
	}
}

// handleEvent 处理单个事件：只关心配置文件自身（目录监听的事件名形如 "./config.yml"，
// 需 Clean 后比较）；Create 表示同名新文件落盘（rename-over 替换或重建），文件监听可能已死，
// 先 Remove+Add 重挂到新 inode，保证后续手动原地编辑仍可见。Write 与 Create 均喂 debounce 触发重载。
// 返回是否应触发一次 debounce 重载。
func (wt *Watcher) handleEvent(event fsnotify.Event) bool {
	if filepath.Clean(event.Name) != filepath.Clean(wt.path) {
		return false
	}
	if event.Op&fsnotify.Create != 0 {
		_ = wt.w.Remove(wt.path) // 清理旧监听记录；不存在时返回 ErrNonExistentWatch，可安全忽略
		if err := wt.w.Add(wt.path); err != nil {
			log.Printf("config watcher: 重挂文件监听失败: %v", err)
		}
	}
	return event.Op&fsnotify.Write != 0 || event.Op&fsnotify.Create != 0
}

// Close 关闭底层监听。
func (wt *Watcher) Close() { _ = wt.w.Close() }
