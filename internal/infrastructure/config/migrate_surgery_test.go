package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// prettyV1Fixture 构造带手工格式的 v1 配置：空行、分节注释、对齐注释、
// 冒号前空格、尾随空格、嵌套 visual_prefixs 旧键——钉手术保留格式（账本 #80）。
func prettyV1Fixture() []byte {
	lines := []string{
		"version: 1   # schema 版本",
		"",
		"# ===== 基础设置 =====",
		"settings:",
		"  app_id: 12345",
		"  uin: 10001",
		"",
		"  record_sampleRate : 24000   # 采样率",
		"  t_COS_BUCKETNAME: \"test-bucket\"",
		"  enableChangeWord: true",
		"",
		"# ===== 二级指令 =====",
		"  visual_prefixs :",
		"    - prefix: \"工具\"",
		"      whiteList: [\"邀请机器人\"]",
		"      No_White_Response: \"二级指令白名单\"   ",
		"",
		"# ===== 完 =====",
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// TestMigrateFilePreservesPrettyFormat 钉手术保留格式：空行数不变、
// 变更行仅改名键行与版本行两种模式、对齐/尾随空格/注释原样保留。
func TestMigrateFilePreservesPrettyFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := prettyV1Fixture()
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}

	if blankCount(original) != blankCount(got) {
		t.Fatalf("空行数改变: %d -> %d", blankCount(original), blankCount(got))
	}

	origLines := strings.Split(string(original), "\n")
	gotLines := strings.Split(string(got), "\n")
	if len(origLines) != len(gotLines) {
		t.Fatalf("行数改变: %d -> %d", len(origLines), len(gotLines))
	}
	for i := range origLines {
		if origLines[i] == gotLines[i] {
			continue
		}
		if !isRenameLineChange(origLines[i], gotLines[i]) && !isVersionLineChange(origLines[i], gotLines[i]) {
			t.Fatalf("第 %d 行越界变更: %q -> %q", i+1, origLines[i], gotLines[i])
		}
	}

	// 抽查：仅键 token 被替换，冒号空格/注释/尾随空格原样保留（含嵌套 whiteList 改名）
	spots := []struct{ from, to string }{
		{"version: 1   # schema 版本", "version: 2   # schema 版本"},
		{"  record_sampleRate : 24000   # 采样率", "  record_sample_rate : 24000   # 采样率"},
		{"  t_COS_BUCKETNAME: \"test-bucket\"", "  t_cos_bucket_name: \"test-bucket\""},
		{"      whiteList: [\"邀请机器人\"]", "      white_list: [\"邀请机器人\"]"},
		{"      No_White_Response: \"二级指令白名单\"   ", "      no_white_response: \"二级指令白名单\"   "},
	}
	for _, s := range spots {
		if !bytes.Contains(original, []byte(s.from)) {
			t.Fatalf("夹具构造失败: %q 不在原文件中", s.from)
		}
		if !bytes.Contains(got, []byte(s.to)) {
			t.Fatalf("手术后行未按预期保留: %q -> %q", s.from, s.to)
		}
	}

	// 语义抽查：版本=2、改名键落位、嵌套 whiteList 值不变
	root, err := ParseNode(got)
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
		t.Fatalf("t_cos_bucket_name = %q", dto.Settings.TencentBucketName)
	}
	if dto.Settings.RecordSampleRate != 24000 {
		t.Fatalf("record_sample_rate = %d", dto.Settings.RecordSampleRate)
	}
	if len(dto.Settings.VisualPrefixs) != 1 || dto.Settings.VisualPrefixs[0].WhiteList[0] != "邀请机器人" {
		t.Fatalf("嵌套 visual_prefixs: %+v", dto.Settings.VisualPrefixs)
	}
}

// TestMigrateFileInsertsVersionForV0 钉 v0 语义：无版本行时首部插入模板风格
// `version: 2`，其余字节原样保留，旧键一并改名。
func TestMigrateFileInsertsVersionForV0(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("# 老配置\nsettings:\n  app_id: 12345\n  t_COS_BUCKETNAME: \"b\"\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	want := "version: 2\n" + strings.Replace(string(original), "t_COS_BUCKETNAME", "t_cos_bucket_name", 1)
	if string(got) != want {
		t.Fatalf("v0 手术输出不符:\ngot:\n%s\nwant:\n%s", got, want)
	}
	root, err := ParseNode(got)
	if err != nil {
		t.Fatalf("ParseNode(migrated): %v", err)
	}
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode(migrated): %v", err)
	}
	if dto.Version != CurrentSchemaVersion || dto.Settings.AppID != 12345 || dto.Settings.TencentBucketName != "b" {
		t.Fatalf("v0 迁移语义错误: %+v", dto)
	}
}

// surgeryMigrateWithOracle 按 MigrateFile 的实际用法跑手术：解析 → oracle 迁移 →
// surgeryTargets 收集白名单 → surgeryMigrate。
func surgeryMigrateWithOracle(t *testing.T, data []byte) []byte {
	t.Helper()
	root, err := ParseNode(data)
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree: %v", err)
	}
	renameLines, versionLine := surgeryTargets(root)
	return surgeryMigrate(data, renameLines, versionLine)
}

// TestSurgeryMigrateIdempotent 钉手术幂等：对术后文本再跑一次字节不变。
func TestSurgeryMigrateIdempotent(t *testing.T) {
	fixtures := [][]byte{
		prettyV1Fixture(),
		[]byte("# v0\nsettings:\n  app_id: 1\n  whiteList: [\"x\"]\n"),
		readFixture(t, "v1-oldkeys.yml"),
	}
	for i, f := range fixtures {
		once := surgeryMigrateWithOracle(t, f)
		twice := surgeryMigrateWithOracle(t, once)
		if !bytes.Equal(once, twice) {
			t.Fatalf("夹具 %d: 手术不幂等", i)
		}
	}
}

// TestSurgeryDiffGateRejectsUnexpectedChange 钉 diff 门：两种模式之外的
// 篡改变更（无关行改值、空行数变化、已有版本行仍插行）必须被拒绝。
func TestSurgeryDiffGateRejectsUnexpectedChange(t *testing.T) {
	orig := prettyV1Fixture()
	out := surgeryMigrateWithOracle(t, orig)
	if err := surgeryDiffGate(orig, out); err != nil {
		t.Fatalf("合法手术输出被 diff 门拒绝: %v", err)
	}

	tampered := bytes.Replace(out, []byte("  app_id: 12345"), []byte("  app_id: 99999"), 1)
	if err := surgeryDiffGate(orig, tampered); err == nil {
		t.Fatal("diff 门接受了被篡改的无关行")
	}

	noBlank := bytes.Replace(out, []byte("\n\n"), []byte("\n"), 1)
	if err := surgeryDiffGate(orig, noBlank); err == nil {
		t.Fatal("diff 门接受了空行数变化")
	}

	withInsert := append([]byte("version: 2\n"), orig...)
	if err := surgeryDiffGate(orig, withInsert); err == nil {
		t.Fatal("diff 门接受了已有版本行文件的插入行")
	}
}

// TestSurgeryGatesRejectsSemanticDrift 钉语义门：手术输出与 oracle 不等价
// （改名键被还原回旧名）必须被拒绝，合法输出全门通过。
func TestSurgeryGatesRejectsSemanticDrift(t *testing.T) {
	orig := prettyV1Fixture()
	out := surgeryMigrateWithOracle(t, orig)

	oracleRoot, err := ParseNode(orig)
	if err != nil {
		t.Fatalf("ParseNode(oracle): %v", err)
	}
	if err := MigrateTree(oracleRoot); err != nil {
		t.Fatalf("MigrateTree(oracle): %v", err)
	}
	var oracle ConfigDTO
	if err := oracleRoot.Decode(&oracle); err != nil {
		t.Fatalf("Decode(oracle): %v", err)
	}

	drift := bytes.Replace(out, []byte("t_cos_bucket_name"), []byte("t_COS_BUCKETNAME"), 1)
	if err := surgeryGates(orig, drift, &oracle); err == nil {
		t.Fatal("语义门接受了改名缺失的输出")
	}
	if err := surgeryGates(orig, out, &oracle); err != nil {
		t.Fatalf("合法手术输出被正确性门拒绝: %v", err)
	}
}

// TestMigrateFileKeepsBlockScalarContent 钉账本 #80 回归（核验侧最小复现）：
// 未知字段的块标量内容行首恰为「旧键+冒号」——手术不得把它当键行改写；
// 迁移成功且块标量内容逐字不变（MigrateFile 返回 nil 即四道门全过）。
func TestMigrateFileKeepsBlockScalarContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("version: 1\nsettings:\n  app_id: 1\n  note: |\n    whiteList: [\"x\"]\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	want := []byte("version: 2\nsettings:\n  app_id: 1\n  note: |\n    whiteList: [\"x\"]\n")
	if !bytes.Equal(got, want) {
		t.Fatalf("块标量内容被改写:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// TestMigrateFileKeepsQuotedScalarContinuation 钉多行引号标量续行（账本 #80 同根因——
// 词法正则无 YAML 上下文）：续行形似旧键或版本行时手术不得改写。修复前前者静默改写
// 标量内容（未知字段，语义门盲），后者吞掉闭引号误拒或带 # 注释时静默改值。
func TestMigrateFileKeepsQuotedScalarContinuation(t *testing.T) {
	cases := []struct {
		name     string
		original string
		want     string
	}{
		{
			name:     "续行形似旧键",
			original: "version: 1\nsettings:\n  app_id: 1\n  note: \"abc\n  whiteList: [\\\"x\\\"]\"\n",
			want:     "version: 2\nsettings:\n  app_id: 1\n  note: \"abc\n  whiteList: [\\\"x\\\"]\"\n",
		},
		{
			name:     "续行形似版本行",
			original: "version: 1\nsettings:\n  app_id: 1\n  note: \"abc\nversion: 999 # tail\"\n",
			want:     "version: 2\nsettings:\n  app_id: 1\n  note: \"abc\nversion: 999 # tail\"\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yml")
			if err := os.WriteFile(path, []byte(c.original), 0600); err != nil {
				t.Fatal(err)
			}
			if err := MigrateFile(path); err != nil {
				t.Fatalf("MigrateFile: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read migrated config: %v", err)
			}
			if !bytes.Equal(got, []byte(c.want)) {
				t.Fatalf("引号标量续行被改写:\ngot:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// TestMigrateFileRenameLineWhitelistBoundary 钉 oracle 行白名单边界（账本 #80 测试要求 4）：
// settings 内真实旧键（oracle 改名，Line 命中）正常改名；
// settings 外顶层同名单条目（oracle 不改名，Line 不命中）不动。
func TestMigrateFileRenameLineWhitelistBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("version: 1\nsettings:\n  app_id: 1\n  whiteList: [\"in-settings\"]\nwhiteList: [\"top-level\"]\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	want := []byte("version: 2\nsettings:\n  app_id: 1\n  white_list: [\"in-settings\"]\nwhiteList: [\"top-level\"]\n")
	if !bytes.Equal(got, want) {
		t.Fatalf("白名单边界错误:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// TestMigrateFileKeepsKnownFieldBlockScalar 钉已知字段块标量（账本 #80 测试要求 3；
// 行为变化见 FINDINGS）：修复前手术改写块内容 → token 值漂移 → 语义门拒绝（意外 fail-closed）；
// 修复后白名单豁免块内容行 → 无漂移 → 迁移成功且内容逐字保留。
func TestMigrateFileKeepsKnownFieldBlockScalar(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("version: 1\nsettings:\n  app_id: 1\n  token: |\n    whiteList: [\"x\"]\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	want := []byte("version: 2\nsettings:\n  app_id: 1\n  token: |\n    whiteList: [\"x\"]\n")
	if !bytes.Equal(got, want) {
		t.Fatalf("已知字段块标量内容被改写:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// TestMigrateFileRejectsFlowNestedOldKey 钉流式嵌套拒绝不变（账本 #80 测试要求 3）：
// 流式映射内的旧键 oracle 会改名，但手术按行首正则无法改行中键 →
// 语义门 DTO 漂移拒绝，不写盘不备份（修复前后行为一致）。
func TestMigrateFileRejectsFlowNestedOldKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("version: 1\nsettings:\n  app_id: 1\n  visual_prefixs: [{prefix: \"p\", whiteList: [\"y\"]}]\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateFile(path); err == nil {
		t.Fatal("流式嵌套旧键应被语义门拒绝")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatal("拒绝后文件被改动")
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yml.v1.bak")); !os.IsNotExist(err) {
		t.Fatal("拒绝后产生了备份")
	}
}
