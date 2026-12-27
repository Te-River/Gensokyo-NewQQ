package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/template"
)

// TestTidyConfigMigratesV1BeforeCleanup 钉 -tidy 维护路径语义（账本 #74）：
// v1 配置必须先迁移（与启动同源 MigrateFile）再做结构体重写清理，
// 否则改名键与 v2 键名不匹配，会在重写后的配置里被清零。
// fixture 与 TestReloadConfigFileMigratesV1BeforeLoad 同款：完整模板降为 v1 + 部分键改回旧名。
func TestTidyConfigMigratesV1BeforeCleanup(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // tidy 两步均按 CWD 相对 config.yml 读写

	full := []byte(template.ConfigTemplate)
	restored := strings.Replace(string(full), "version: 2", "version: 1", 1)
	restored = strings.ReplaceAll(restored, "record_sample_rate", "record_sampleRate")
	restored = strings.ReplaceAll(restored, "t_cos_bucket_name", "t_COS_BUCKETNAME")
	restored = strings.ReplaceAll(restored, "no_white_response", "No_White_Response")
	if !strings.Contains(restored, "version: 1") || !strings.Contains(restored, "record_sampleRate") {
		t.Fatal("fixture 构造失败：version 未降回 1 或旧键未恢复，迁移断言将失去意义")
	}
	if err := os.WriteFile("config.yml", []byte(restored), 0600); err != nil {
		t.Fatal(err)
	}

	if err := tidyConfig(); err != nil {
		t.Fatalf("tidyConfig: %v", err)
	}

	// ① 迁移备份：v1 原文件（含旧键）保留为 config.yml.v1.bak。
	bak, err := os.ReadFile(filepath.Join(dir, "config.yml.v1.bak"))
	if err != nil {
		t.Fatalf("v1 迁移备份缺失: %v", err)
	}
	if !strings.Contains(string(bak), "record_sampleRate") {
		t.Fatal("迁移备份内容 != v1 原文件（含旧键）")
	}

	// ② tidy 自身备份语义不变：除 config.yml 外还有 config<日期>.yml，且内容是迁移后的 v2。
	backups, err := filepath.Glob(filepath.Join(dir, "config*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var tidyBackup string
	for _, b := range backups {
		if filepath.Base(b) != "config.yml" {
			tidyBackup = b
		}
	}
	if tidyBackup == "" {
		t.Fatalf("tidy 备份缺失: 未生成 config<日期>.yml（matches = %v）", backups)
	}
	tidyData, err := os.ReadFile(tidyBackup)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tidyData), "record_sample_rate") {
		t.Fatal("tidy 备份内容 != 迁移后的 v2 配置：清理未先迁移")
	}

	// ③ 最终 config.yml：改名键以规范形态保留、旧键消失（结构体重写不丢键）。
	data, err := os.ReadFile(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, key := range []string{"version: 2", "record_sample_rate", "t_cos_bucket_name", "no_white_response"} {
		if !strings.Contains(got, key) {
			t.Fatalf("tidy 后缺少规范键 %s:\n%s", key, got)
		}
	}
	for _, old := range []string{"record_sampleRate", "t_COS_BUCKETNAME", "No_White_Response"} {
		if strings.Contains(got, old) {
			t.Fatalf("tidy 后仍有旧键 %s:\n%s", old, got)
		}
	}
}