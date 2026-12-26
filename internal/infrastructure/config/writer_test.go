package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAtomicWriteBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte("old-content"), 0600); err != nil {
		t.Fatal(err)
	}

	data := readFixture(t, "v1-basic.yml")
	if err := AtomicWrite(path, data); err != nil {
		t.Fatalf("AtomicWrite: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if string(got) != string(data) {
		t.Fatal("written content mismatch")
	}

	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(bak) != "old-content" {
		t.Fatalf("backup content = %q, want old-content", bak)
	}

	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("tmp file left behind after successful write")
	}
}

func TestAtomicWriteRefusesUnparsable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := "version: 1\nsettings:\n  app_id: 12345\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	bad := []byte("version: 1\nsettings: [broken")
	if err := AtomicWrite(path, bad); err == nil {
		t.Fatal("AtomicWrite accepted unparsable content")
	}

	got, _ := os.ReadFile(path)
	if string(got) != original {
		t.Fatalf("original config overwritten by bad write: %q", got)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("tmp file left behind after refused write")
	}
}

func TestAtomicWriteNoOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	data := readFixture(t, "v1-basic.yml")
	if err := AtomicWrite(path, data); err != nil {
		t.Fatalf("AtomicWrite: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if string(got) != string(data) {
		t.Fatal("content mismatch")
	}
	if !strings.Contains(string(got), "app_id: 12345") {
		t.Fatalf("written content missing app_id: %s", got)
	}
}

// TestSaveConfigContentMigratesOldShape 钉保存接口往返语义：
// 旧形状内容被转成新版落盘，字段值不变。
func TestSaveConfigContentMigratesOldShape(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	content := readFixture(t, "v1-oldkeys.yml")

	if err := SaveConfigContent(path, content); err != nil {
		t.Fatalf("SaveConfigContent: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	root, err := ParseNode(got)
	if err != nil {
		t.Fatalf("ParseNode(written): %v", err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		t.Fatalf("version = %d, want %d", v, CurrentSchemaVersion)
	}
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode(written): %v", err)
	}
	// 字段值往返不变
	if dto.Settings.TencentBucketName != "test-bucket" || dto.Settings.TencentSecretKey != "test-secret-key" {
		t.Fatalf("cloud credentials lost: %+v", dto.Settings)
	}
	if dto.Settings.EnableChangeWord != true || dto.Settings.DefaultChangeWord != "*" {
		t.Fatalf("change word settings lost: %+v", dto.Settings)
	}
	if len(dto.Settings.VisualPrefixs) != 1 || dto.Settings.VisualPrefixs[0].NoWhiteResponse != "二级指令白名单" {
		t.Fatalf("nested visual_prefixs lost: %+v", dto.Settings.VisualPrefixs)
	}
	if strings.Contains(string(got), "t_COS_BUCKETNAME") || strings.Contains(string(got), "whiteList") {
		t.Fatalf("old-shape keys written to disk: %s", got)
	}
}

// TestSaveConfigContentRejectsBadInput 钉保存接口拒绝语义：
// 损坏 / 版本不匹配 / 校验失败均回错误且不写盘。
func TestSaveConfigContentRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")

	cases := []struct {
		name    string
		content []byte
	}{
		{"corrupt", []byte("settings: [broken")},
		{"version too new", []byte("version: 3\nsettings:\n  app_id: 12345\n")},
		{"validation fails", []byte("version: 2\nsettings:\n  app_id: 0\n")},
	}
	for _, tc := range cases {
		if err := SaveConfigContent(path, tc.content); err == nil {
			t.Fatalf("%s: SaveConfigContent accepted bad content", tc.name)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s: bad content was written to disk", tc.name)
		}
	}
}
