package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nestedV1Fixture() []byte {
	return []byte("version: 1\nsettings:\n  app_id: 12345\n  visual_prefixs:\n    - prefix: p\n      whiteList: [\"x\"]\n")
}

// TestSemanticDiffGateRejectsNestedMappingLengthChange 钉嵌套 mapping 长度校验：
// visual_prefixs 子项及普通嵌套 mapping 增删键都必须被语义门拒绝（不 panic、静默通过）。
func TestSemanticDiffGateRejectsNestedMappingLengthChange(t *testing.T) {
	orig := nestedV1Fixture()
	out := beautifyWithOracle(t, orig)

	// 嵌套 visual_prefixs 子项多键
	outExtra := append(append([]byte{}, out...), []byte("      extra: 1\n")...)
	if err := semanticDiffGate(orig, outExtra); err == nil {
		t.Fatal("语义 diff 门接受了 visual_prefixs 子项多键")
	}
	// 嵌套 visual_prefixs 子项少键
	outMissing := bytes.Replace(out, []byte("      white_list: [\"x\"]\n"), []byte(""), 1)
	if bytes.Equal(outMissing, out) {
		t.Fatalf("测试夹具替换失败:\n%s", out)
	}
	if err := semanticDiffGate(orig, outMissing); err == nil {
		t.Fatal("语义 diff 门接受了 visual_prefixs 子项少键")
	}

	// 普通嵌套 mapping 增键
	orig2 := []byte("version: 1\nsettings:\n  app_id: 12345\n  nested:\n    a: 1\n")
	out2 := beautifyWithOracle(t, orig2)
	out2Extra := append(append([]byte{}, out2...), []byte("    b: 2\n")...)
	if err := semanticDiffGate(orig2, out2Extra); err == nil {
		t.Fatal("语义 diff 门接受了嵌套 mapping 多键")
	}
}

func TestSemanticDiffGateRejectsOutOfScopeRename(t *testing.T) {
	// 顶层（settings 外）同名单条目不得被改名
	orig := []byte("version: 1\nsettings:\n  app_id: 12345\nwhiteList: [\"top\"]\n")
	out := []byte("version: 2\nsettings:\n  app_id: 12345\nwhite_list: [\"top\"]\n")
	if err := semanticDiffGate(orig, out); err == nil {
		t.Fatal("语义 diff 门接受了 settings 外改名")
	}

	// settings 下未知嵌套 mapping 内的旧名不在改名范围
	orig2 := []byte("version: 1\nsettings:\n  app_id: 12345\n  nested:\n    whiteList: [\"deep\"]\n")
	out2 := []byte("version: 2\nsettings:\n  app_id: 12345\n  nested:\n    white_list: [\"deep\"]\n")
	if err := semanticDiffGate(orig2, out2); err == nil {
		t.Fatal("语义 diff 门接受了嵌套未知 mapping 越权改名")
	}
}

func TestSemanticDiffGateRejectsAbnormalNestedShape(t *testing.T) {
	orig := []byte("version: 1\nsettings:\n  app_id: 12345\n  visual_prefixs:\n    - prefix: p\n")
	outSeq := []byte("version: 2\nsettings:\n  app_id: 12345\n  visual_prefixs:\n    - [\"p\"]\n")
	if err := semanticDiffGate(orig, outSeq); err == nil {
		t.Fatal("语义 diff 门接受了 visual_prefixs 项变序列")
	}
	outScalar := []byte("version: 2\nsettings:\n  app_id: 12345\n  visual_prefixs: \"oops\"\n")
	if err := semanticDiffGate(orig, outScalar); err == nil {
		t.Fatal("语义 diff 门接受了 visual_prefixs 变标量")
	}
}

// TestMigrateFileRejectsAbnormalNestedShape 钉迁移前校验 fail-closed：
// visual_prefixs 项为标量/序列/别名或 visual_prefixs 非序列时报错退出、不写盘、不备份。
func TestMigrateFileRejectsAbnormalNestedShape(t *testing.T) {
	cases := map[string][]byte{
		"item scalar": []byte("version: 1\nsettings:\n  app_id: 12345\n  visual_prefixs: [\"oops\"]\n"),
		"item seq":    []byte("version: 1\nsettings:\n  app_id: 12345\n  visual_prefixs:\n    - [\"oops\"]\n"),
		"item alias":  []byte("version: 1\nsettings:\n  app_id: 12345\n  visual_prefixs:\n    - &vp\n      whiteList: [\"x\"]\n    - *vp\n"),
		"vp not seq":  []byte("version: 1\nsettings:\n  app_id: 12345\n  visual_prefixs:\n    prefix: p\n"),
	}
	for name, original := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yml")
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			if err := MigrateFile(path); err == nil {
				t.Fatalf("%s: MigrateFile 接受了异常嵌套形状", name)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, original) {
				t.Fatalf("%s: 失败迁移改写了原文件", name)
			}
			if _, err := os.Stat(filepath.Join(dir, v1BackupName)); !os.IsNotExist(err) {
				t.Fatalf("%s: 失败迁移产生了备份", name)
			}
		})
	}
}

// TestMigrateFileRenameOnlyInAllowedScopes 钉改名范围：settings 直接键与
// visual_prefixs 子项改名，settings 下未知嵌套 mapping 的旧名原样保留。
func TestMigrateFileRenameOnlyInAllowedScopes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("version: 1\nsettings:\n  app_id: 12345\n  whiteList: [\"top\"]\n  nested:\n    whiteList: [\"deep\"]\n  visual_prefixs:\n    - prefix: p\n      whiteList: [\"x\"]\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "  white_list: [\"top\"]") {
		t.Fatalf("settings 直接键未改名:\n%s", got)
	}
	if !strings.Contains(string(got), "  nested:\n    whiteList: [\"deep\"]") {
		t.Fatalf("嵌套未知 mapping 被越权改名:\n%s", got)
	}
	if !strings.Contains(string(got), "white_list: [\"x\"]") {
		t.Fatalf("visual_prefixs 子项未改名:\n%s", got)
	}
}
