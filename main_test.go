package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/template"
)

// TestReloadConfigFileMigratesV1BeforeLoad 钉热重载分支语义（评审 Major 1）：
// 运行中把 v1 配置恢复回 config.yml（CHANGELOG_v017 的降级指导路径）时，
// 重载分支必须先迁移（与启动同源 MigrateFile）再加载，否则非严格 yaml
// 会静默丢失 18 个改名键。
func TestReloadConfigFileMigratesV1BeforeLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	// ① 模拟运行态：启动链已加载完整 v2 配置（instance 非 nil，fastload 对比分支依赖它）。
	// 必须用完整模板：LoadConfig(fastload=false) 走 ensureConfigComplete，
	// 检测到缺项会追加并触发 sys.RestartApplication（os.Exit），会杀死测试进程。
	full := []byte(template.ConfigTemplate)
	if err := os.WriteFile(path, full, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("prime LoadConfig: %v", err)
	}

	// ② 模拟运行中把 v1 备份恢复回 config.yml：版本降回 1 + 部分键改回旧名。
	restored := strings.Replace(string(full), "version: 2", "version: 1", 1)
	restored = strings.ReplaceAll(restored, "record_sample_rate", "record_sampleRate")
	restored = strings.ReplaceAll(restored, "t_cos_bucket_name", "t_COS_BUCKETNAME")
	restored = strings.ReplaceAll(restored, "no_white_response", "No_White_Response")
	if !strings.Contains(restored, "version: 1") {
		t.Fatal("fixture 构造失败：version 未降回 1，迁移断言将失去意义")
	}
	if err := os.WriteFile(path, []byte(restored), 0600); err != nil {
		t.Fatal(err)
	}

	// ③ 走重载分支：先迁移再加载。
	reloadConfigFile(path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, "version: 2") {
		t.Fatalf("重载分支未迁移版本:\n%s", got)
	}
	for _, key := range []string{"record_sample_rate", "t_cos_bucket_name", "no_white_response"} {
		if !strings.Contains(got, key) {
			t.Fatalf("迁移后缺少规范键 %s:\n%s", key, got)
		}
	}
	for _, old := range []string{"record_sampleRate", "t_COS_BUCKETNAME", "No_White_Response"} {
		if strings.Contains(got, old) {
			t.Fatalf("迁移后仍有旧键 %s:\n%s", old, got)
		}
	}
	// ④ 钉「先迁移再加载」的顺序：内存值必须来自迁移后的规范键（模板 record_sample_rate: 24000）。
	// 若两步对调（先加载 v1 再迁移），非严格 yaml 静默丢弃改名键，此断言必红。
	if v := config.GetRecordSampleRate(); v != 24000 {
		t.Fatalf("内存 RecordSampleRate = %d，want 24000（模板值）：重载并非先迁移再加载", v)
	}
	bak, err := os.ReadFile(filepath.Join(dir, "config.yml.v1.bak"))
	if err != nil {
		t.Fatalf("v1 备份缺失: %v", err)
	}
	if string(bak) != restored {
		t.Fatal("备份内容 != 恢复的 v1 配置")
	}
}
