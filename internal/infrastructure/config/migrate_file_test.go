package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestMigrateFileMigratesV1InPlace 钉迁移集成语义：
// 旧形状配置 → 新配置与备份并存 → 逐字段等价 → 重复调用幂等。
func TestMigrateFileMigratesV1InPlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := readFixture(t, "v1-oldkeys.yml")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}

	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}

	// 新配置：版本 2 + 规范键名，字段值与旧值等价
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	root, err := ParseNode(data)
	if err != nil {
		t.Fatalf("ParseNode(migrated): %v", err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		t.Fatalf("version = %d, want %d", v, CurrentSchemaVersion)
	}
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode(migrated): %v", err)
	}
	if dto.Settings.TencentBucketName != "test-bucket" {
		t.Fatalf("t_cos_bucket_name = %q, want test-bucket", dto.Settings.TencentBucketName)
	}
	if dto.Settings.RecordSampleRate != 24000 {
		t.Fatalf("record_sample_rate = %d, want 24000", dto.Settings.RecordSampleRate)
	}
	if len(dto.Settings.VisualPrefixs) != 1 || dto.Settings.VisualPrefixs[0].WhiteList[0] != "邀请机器人" {
		t.Fatalf("nested visual_prefixs lost: %+v", dto.Settings.VisualPrefixs)
	}

	// 备份并存：固定名 config.yml.v1.bak，内容 = 原文件
	bak, err := os.ReadFile(filepath.Join(dir, "config.yml.v1.bak"))
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if !bytes.Equal(bak, original) {
		t.Fatal("backup content != original config")
	}

	// 幂等：重复调用不改配置、不动备份
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile second call: %v", err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config after second call: %v", err)
	}
	if !bytes.Equal(again, data) {
		t.Fatal("config changed on second MigrateFile call")
	}
	bakAgain, err := os.ReadFile(filepath.Join(dir, "config.yml.v1.bak"))
	if err != nil {
		t.Fatalf("read backup after second call: %v", err)
	}
	if !bytes.Equal(bakAgain, original) {
		t.Fatal("backup changed on second MigrateFile call")
	}
}

// TestMigrateFileBackupOverwritten 钉固定名语义：备份已存在则覆盖（不追加、不跳过）。
func TestMigrateFileBackupOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := readFixture(t, "v1-oldkeys.yml")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "config.yml.v1.bak")
	if err := os.WriteFile(stale, []byte("stale backup"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	bak, err := os.ReadFile(stale)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(bak) == "stale backup" {
		t.Fatal("existing backup was not overwritten")
	}
	if !bytes.Equal(bak, original) {
		t.Fatal("backup != original config after overwrite")
	}
}

// TestMigrateFileSkipsCurrentVersion 钉版本语义：≥2 跳过（不写盘、不备份）。
func TestMigrateFileSkipsCurrentVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := readFixture(t, "v2-basic.yml")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}

	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatal("already-current config was modified")
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yml.v1.bak")); !os.IsNotExist(err) {
		t.Fatal("backup created for already-current config")
	}
}

// TestMigrateFileErrors 钉报错语义（报错即退出的错误契约）：
// 缺文件 / 损坏文件 / 高于当前版本，均不得静默写坏配置。
func TestMigrateFileErrors(t *testing.T) {
	// 缺文件：KindIO 错误
	dir := t.TempDir()
	err := MigrateFile(filepath.Join(dir, "nope.yml"))
	if err == nil {
		t.Fatal("MigrateFile accepted missing file")
	}
	var ce *Error
	if !errors.As(err, &ce) || ce.Kind != KindIO {
		t.Fatalf("err = %v, want KindIO", err)
	}

	// 损坏文件：报错、原文件保留、不产生备份
	dir = t.TempDir()
	path := filepath.Join(dir, "config.yml")
	broken := []byte("version: 1\nsettings: [broken")
	if err := os.WriteFile(path, broken, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err == nil {
		t.Fatal("MigrateFile accepted broken config")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !bytes.Equal(got, broken) {
		t.Fatal("broken config was overwritten")
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yml.v1.bak")); !os.IsNotExist(err) {
		t.Fatal("backup created for failed migration")
	}

	// 高于当前版本：跳过（≥2 幂等语义覆盖），不写不备份
	dir = t.TempDir()
	path = filepath.Join(dir, "config.yml")
	future := []byte("version: 3\nsettings:\n  app_id: 12345\n")
	if err := os.WriteFile(path, future, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile on future version: %v", err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !bytes.Equal(got, future) {
		t.Fatal("future-version config was modified")
	}
}
