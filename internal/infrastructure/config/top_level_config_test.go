package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	legacyconfig "github.com/hoshinonyaruko/gensokyo/config"
)

func TestLoadConfigFastReloadKeepsOldOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	validOne := []byte("version: 2\nsettings:\n  app_id: 12345\n  downtime_message: \"one\"\n")
	if err := os.WriteFile(path, validOne, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyconfig.LoadConfig(path, true); err != nil {
		t.Fatalf("prime LoadConfig: %v", err)
	}
	if got := legacyconfig.GetAppID(); got != 12345 {
		t.Fatalf("prime app_id = %d", got)
	}

	// 损坏 YAML：返回错误，旧值保留
	if err := os.WriteFile(path, []byte("version: 2\nsettings: [broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyconfig.LoadConfig(path, true); err == nil {
		t.Fatal("损坏配置热重载应返回错误")
	}
	if got := legacyconfig.GetDowntimeMessage(); got != "one" {
		t.Fatalf("损坏重载后旧配置被覆盖: %q", got)
	}

	// 校验失败：返回错误，旧值保留
	if err := os.WriteFile(path, []byte("version: 2\nsettings:\n  app_id: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyconfig.LoadConfig(path, true); err == nil {
		t.Fatal("非法配置热重载应返回错误")
	}
	if got := legacyconfig.GetDowntimeMessage(); got != "one" {
		t.Fatalf("非法重载后旧配置被覆盖: %q", got)
	}

	// 写回合法配置：重载成功
	validTwo := []byte("version: 2\nsettings:\n  app_id: 12345\n  downtime_message: \"two\"\n")
	if err := os.WriteFile(path, validTwo, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyconfig.LoadConfig(path, true); err != nil {
		t.Fatalf("修复后热重载失败: %v", err)
	}
	if got := legacyconfig.GetDowntimeMessage(); got != "two" {
		t.Fatalf("修复后 downtime_message = %q, want two", got)
	}
}

func TestConfigPathDefaultAndSet(t *testing.T) {
	old := legacyconfig.ConfigPath()
	t.Cleanup(func() { legacyconfig.SetConfigPath(old) })
	if old != "config.yml" {
		t.Fatalf("默认 ConfigPath = %q, want config.yml", old)
	}
	custom := filepath.Join("tmp", "custom.yml")
	legacyconfig.SetConfigPath(custom)
	if got := legacyconfig.ConfigPath(); got != custom {
		t.Fatalf("ConfigPath = %q, want %q", got, custom)
	}
}

func TestDeleteConfigMissingFileErrors(t *testing.T) {
	old := legacyconfig.ConfigPath()
	t.Cleanup(func() { legacyconfig.SetConfigPath(old) })
	legacyconfig.SetConfigPath(filepath.Join(t.TempDir(), "missing.yml"))
	err := legacyconfig.DeleteConfig()
	if err == nil {
		t.Fatal("DeleteConfig 对缺失文件应返回错误")
	}
	if !strings.Contains(err.Error(), "删除配置文件失败") {
		t.Fatalf("错误信息不明确: %v", err)
	}
}
