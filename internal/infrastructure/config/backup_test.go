package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBackupFileContentAndMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	content := readFixture(t, "v2-basic.yml")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}

	info, err := BackupFile(path)
	if err != nil {
		t.Fatalf("BackupFile: %v", err)
	}
	if !strings.HasPrefix(info.Name, "config.yml.bak-") {
		t.Fatalf("备份名不符合约定: %q", info.Name)
	}
	if info.Path != filepath.Join(dir, info.Name) {
		t.Fatalf("备份路径 = %q", info.Path)
	}
	got, err := os.ReadFile(info.Path)
	if err != nil {
		t.Fatalf("读取备份: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("备份内容与当前配置不一致")
	}
	if info.Size != int64(len(content)) {
		t.Fatalf("Size = %d, want %d", info.Size, len(content))
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(info.Path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0600 {
			t.Fatalf("备份权限 = %o, want 600", perm)
		}
	}
}

func TestBackupFileSameSecondSequence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte("version: 2\nsettings:\n  app_id: 12345\n"), 0600); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for i := 0; i < 3; i++ {
		info, err := BackupFile(path)
		if err != nil {
			t.Fatalf("BackupFile #%d: %v", i, err)
		}
		if seen[info.Name] {
			t.Fatalf("备份名重复: %q", info.Name)
		}
		seen[info.Name] = true
	}
}

func TestBackupRetentionKeepsNewestTenAndV1(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte("version: 2\nsettings:\n  app_id: 12345\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v1Path := filepath.Join(dir, v1BackupName)
	if err := os.WriteFile(v1Path, []byte("version: 1\nsettings:\n  app_id: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var created []string
	for i := 0; i < maxAutoBackups+2; i++ {
		info, err := BackupFile(path)
		if err != nil {
			t.Fatalf("BackupFile #%d: %v", i, err)
		}
		created = append(created, info.Name)
	}
	backups, err := ListBackups(path)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	auto := 0
	hasV1 := false
	existing := make(map[string]bool)
	for _, b := range backups {
		existing[b.Name] = true
		if b.Name == v1BackupName {
			hasV1 = true
			continue
		}
		auto++
	}
	if !hasV1 {
		t.Fatal("保留清理误删了 v1 迁移备份")
	}
	if auto != maxAutoBackups {
		t.Fatalf("自动备份数量 = %d, want %d", auto, maxAutoBackups)
	}
	// 最旧的两个自动备份应被淘汰
	for _, name := range created[:2] {
		if existing[name] {
			t.Fatalf("最旧备份 %q 未被淘汰", name)
		}
	}
	if !existing[created[len(created)-1]] {
		t.Fatal("最新备份不在列表中")
	}
}

func TestListBackupsSortsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	older := filepath.Join(dir, "config.yml.bak-20240101-000000")
	newer := filepath.Join(dir, "config.yml.bak-20240102-000000")
	for _, p := range []string{older, newer} {
		if err := os.WriteFile(p, []byte("x: 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	backups, err := ListBackups(path)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if len(backups) != 2 {
		t.Fatalf("len = %d, want 2", len(backups))
	}
	if backups[0].Name != "config.yml.bak-20240102-000000" {
		t.Fatalf("排序错误: %v", []string{backups[0].Name, backups[1].Name})
	}
}

func TestRestoreBackupRejectsBadNames(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	current := readFixture(t, "v2-basic.yml")
	if err := os.WriteFile(path, current, 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "..", "../config.yml", "sub/config.yml", `sub\config.yml`, "config.yml"} {
		if err := RestoreBackup(path, bad); err == nil {
			t.Fatalf("RestoreBackup 接受了非法备份名 %q", bad)
		}
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, current) {
		t.Fatal("非法备份名修改了当前配置")
	}
}

func TestRestoreBackupRejectsInvalidContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	current := readFixture(t, "v2-basic.yml")
	if err := os.WriteFile(path, current, 0600); err != nil {
		t.Fatal(err)
	}
	badName := "config.yml.bak-20240101-000000"
	if err := os.WriteFile(filepath.Join(dir, badName), []byte("version: 2\nsettings:\n  app_id: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackup(path, badName); err == nil {
		t.Fatal("RestoreBackup 接受了校验失败的备份")
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, current) {
		t.Fatal("非法备份修改了当前配置")
	}
	bads := 0
	for _, name := range mustListBackups(t, path) {
		if strings.HasPrefix(name, "config.yml.bak-") {
			bads++
		}
	}
	if bads != 1 {
		t.Fatalf("校验失败后不应新增恢复前备份，实际自动备份数 %d", bads)
	}
}

func TestRestoreBackupSuccessKeepsPreRestoreBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	oldContent := readFixture(t, "v2-basic.yml")
	if err := os.WriteFile(path, oldContent, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := BackupFile(path)
	if err != nil {
		t.Fatal(err)
	}

	newContent := bytes.Replace(oldContent, []byte("app_id: 12345"), []byte("app_id: 67890"), 1)
	if err := os.WriteFile(path, newContent, 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackup(path, info.Name); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, oldContent) {
		t.Fatal("恢复内容与备份不一致")
	}

	// 恢复前自动备份了新内容
	foundNew := false
	for _, b := range mustListBackups(t, path) {
		if b == info.Name {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, b))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(data, newContent) {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatal("恢复前未备份当前配置")
	}
}

func TestRestoreBackupV1MigratesValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	current := readFixture(t, "v2-basic.yml")
	if err := os.WriteFile(path, current, 0600); err != nil {
		t.Fatal(err)
	}
	v1 := readFixture(t, "v1-oldkeys.yml")
	if err := os.WriteFile(filepath.Join(dir, v1BackupName), v1, 0600); err != nil {
		t.Fatal(err)
	}
	names := mustListBackups(t, path)
	if len(names) != 1 || names[0] != v1BackupName {
		t.Fatalf("ListBackups 未列出 v1 备份: %v", names)
	}
	if err := RestoreBackup(path, v1BackupName); err != nil {
		t.Fatalf("RestoreBackup(v1): %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, v1) {
		t.Fatal("v1 备份恢复后内容不一致")
	}
	if _, err := BuildSnapshot(got); err != nil {
		t.Fatalf("恢复后的 v1 内容不能通过迁移校验: %v", err)
	}
}

func mustListBackups(t *testing.T, path string) []string {
	t.Helper()
	backups, err := ListBackups(path)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	names := make([]string, len(backups))
	for i, b := range backups {
		names[i] = b.Name
	}
	return names
}

func TestBackupFileMissingSource(t *testing.T) {
	if _, err := BackupFile(filepath.Join(t.TempDir(), "missing.yml")); err == nil {
		t.Fatal("BackupFile 接受了不存在的配置文件")
	}
}
