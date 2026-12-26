package handlers

import (
	"context"
	"os"

	appmedia "github.com/hoshinonyaruko/gensokyo/internal/application/media"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// 本文件是 A 包的媒体桥：把 handlers 的媒体分支接到 application/media 的
// MediaService；媒体服务未注入时返回 (nil,false)，由调用方继续原逻辑。

var (
	mediaSvc    appmedia.MediaService
	mediaPolicy appmedia.MediaPolicy
)

// SetMediaService 注入统一媒体服务与策略（main.go bootstrap 调用）。
func SetMediaService(s appmedia.MediaService, p appmedia.MediaPolicy) {
	mediaSvc = s
	mediaPolicy = p
}

// MediaService 返回当前注入的媒体服务（诊断/测试用）。
func MediaService() appmedia.MediaService { return mediaSvc }

// PrepareMedia 走统一媒体管线；媒体服务未注入时返回 (nil,false)，由调用方继续。
func PrepareMedia(ctx context.Context, source message.MediaSource) (*appmedia.PreparedMedia, bool) {
	if mediaSvc == nil {
		return nil, false
	}
	pm, err := mediaSvc.Prepare(ctx, source, mediaPolicy)
	if err != nil {
		mylog.Printf("[media] Prepare 失败: %v", err)
		return nil, false
	}
	return pm, true
}

// readLocalMedia 读取本地媒体字节：经 MediaService.Prepare，
// 媒体服务未注入（或 Prepare 失败时）回退 os.ReadFile。
func readLocalMedia(path string) ([]byte, error) {
	if pm, ok := PrepareMedia(context.Background(), message.MediaSource{Kind: message.MediaLocalFile, Path: path}); ok {
		defer pm.Close()
		if pm.TempPath != "" {
			return os.ReadFile(pm.TempPath)
		}
		return pm.Data, nil
	}
	return os.ReadFile(path)
}
