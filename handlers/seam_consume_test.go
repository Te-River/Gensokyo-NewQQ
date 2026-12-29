package handlers

// 本文件钉死 S4/S6 衔接处的"已消费"语义：
//   - 注入 MediaService 时 readLocalMedia 经 MediaService.Prepare；
//   - 注入 SequenceRepository 时 nextMappingSeq 经仓储；
//   - 未注入（测试）时两者走原逻辑（不触碰注入件）。

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	appmedia "github.com/hoshinonyaruko/gensokyo/internal/application/media"
	appstate "github.com/hoshinonyaruko/gensokyo/internal/application/state"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
	"github.com/hoshinonyaruko/gensokyo/template"
)

// seamLoadConfig 以完整模板为基底加载 config 单例。
func seamLoadConfig(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(template.ConfigTemplate), 0600); err != nil {
		t.Fatalf("写入测试配置失败: %v", err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("加载测试配置失败: %v", err)
	}
	t.Cleanup(config.ResetForTest)
}

// fakeMediaSvc 记录 Prepare 调用次数并返回固定产物。
type fakeMediaSvc struct {
	calls int
	data  []byte
}

func (f *fakeMediaSvc) Prepare(_ context.Context, _ message.MediaSource, _ appmedia.MediaPolicy) (*appmedia.PreparedMedia, error) {
	f.calls++
	return &appmedia.PreparedMedia{Data: f.data, MIME: "image/png", Size: int64(len(f.data))}, nil
}

// fakeSeqRepo 记录 Next 调用次数。
type fakeSeqRepo struct {
	calls int
	next  uint32
}

func (f *fakeSeqRepo) Next(_ context.Context, _ string) (uint32, error) {
	f.calls++
	return f.next, nil
}

// TestReadLocalMediaUsesMediaService 验证 S6：注入媒体服务时经 MediaService.Prepare。
func TestReadLocalMediaUsesMediaService(t *testing.T) {
	seamLoadConfig(t)
	f := &fakeMediaSvc{data: []byte("prepared")}
	SetMediaService(f, appmedia.MediaPolicy{})
	defer SetMediaService(nil, appmedia.MediaPolicy{})

	got, err := readLocalMedia("whatever.png")
	if err != nil {
		t.Fatalf("readLocalMedia 失败: %v", err)
	}
	if f.calls != 1 {
		t.Fatalf("new 路径应调用 MediaService.Prepare: calls=%d", f.calls)
	}
	if string(got) != "prepared" {
		t.Fatalf("应返回 Prepare 产物: got=%q", got)
	}
}

// TestReadLocalMediaWithoutServiceReadsFile 验证 S6：媒体服务未注入时直读文件，不经 Prepare。
func TestReadLocalMediaWithoutServiceReadsFile(t *testing.T) {
	seamLoadConfig(t)
	defer SetMediaService(nil, appmedia.MediaPolicy{})

	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, []byte("real"), 0600); err != nil {
		t.Fatalf("写入临时文件失败: %v", err)
	}
	got, err := readLocalMedia(path)
	if err != nil {
		t.Fatalf("readLocalMedia 失败: %v", err)
	}
	if string(got) != "real" {
		t.Fatalf("应读原文件: got=%q", got)
	}
}

// TestNextMappingSeqUsesRepository 验证 S4：注入仓储时经 SequenceRepository。
func TestNextMappingSeqUsesRepository(t *testing.T) {
	seamLoadConfig(t)
	f := &fakeSeqRepo{next: 42}
	SetStateRepositories(f, nil)
	defer SetStateRepositories(nil, nil)

	if got := nextMappingSeq("k"); got != 42 {
		t.Fatalf("new 路径应经仓储返回: got=%d", got)
	}
	if f.calls != 1 {
		t.Fatalf("new 路径应调用 SequenceRepository.Next: calls=%d", f.calls)
	}
}

// TestNextMappingSeqWithoutRepositoryDirectEcho 验证 S4：仓储未注入时直调 echo。
func TestNextMappingSeqWithoutRepositoryDirectEcho(t *testing.T) {
	seamLoadConfig(t)
	defer SetStateRepositories(nil, nil)

	got := nextMappingSeq("seam-legacy-key")
	// 两个 fresh key 直调 echo 均返回 1；证明未注入路径仍走 echo。
	if want := echo.IncrementMappingSeq("seam-legacy-key-2"); got != want {
		t.Fatalf("应与 echo.IncrementMappingSeq 一致: got=%d want=%d", got, want)
	}
}

var _ appstate.SequenceRepository = (*fakeSeqRepo)(nil)
