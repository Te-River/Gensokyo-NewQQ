package config

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// prettyV1Fixture 构造带手工格式的 v1 配置：空行、分节注释、对齐注释、
// 冒号前空格、尾随空格、嵌套 visual_prefixs 旧键——
// 钉迁移输出的排版归一化与值/注释逐字保留（账本 #84）。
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

// spaceBeforeColonRe 匹配「冒号前有空格/制表符」——规范化排版后不应存在。
var spaceBeforeColonRe = regexp.MustCompile(`[ \t]:`)

// beautifyWithOracle 按 MigrateFile 的实际用法跑迁移输出：解析 → oracle 迁移 → marshalNode。
func beautifyWithOracle(t *testing.T, data []byte) []byte {
	t.Helper()
	root, err := ParseNode(data)
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree: %v", err)
	}
	out, err := marshalNode(root)
	if err != nil {
		t.Fatalf("marshalNode: %v", err)
	}
	return out
}

// TestMigrateFileBeautifiesLayout 钉美化输出（账本 #84 测试钉）：
// 排版归一化（冒号后单空格、冒号前无空白、缩进 2 的倍数、无尾随空白）、
// 注释内容逐字保留、值逐字不变、v2 键落位、备份仍在、重跑幂等。
func TestMigrateFileBeautifiesLayout(t *testing.T) {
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

	// 排版规范化
	for i, line := range strings.Split(string(got), "\n") {
		if spaceBeforeColonRe.MatchString(line) {
			t.Fatalf("第 %d 行冒号前仍有空白: %q", i+1, line)
		}
		if line != strings.TrimRight(line, " \t") {
			t.Fatalf("第 %d 行有尾随空白: %q", i+1, line)
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
		if strings.Contains(indent, "\t") || len(indent)%2 != 0 {
			t.Fatalf("第 %d 行缩进不是 2 空格倍数: %q", i+1, line)
		}
	}

	// 注释内容逐字保留
	for _, want := range []string{"# schema 版本", "# ===== 基础设置 =====", "# 采样率", "# ===== 二级指令 =====", "# ===== 完 ====="} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("注释丢失: %q\n输出:\n%s", want, got)
		}
	}

	// 值逐字不变 + v2 键落位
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
	if dto.Settings.RecordSampleRate != 24000 {
		t.Fatalf("record_sample_rate = %d, want 24000", dto.Settings.RecordSampleRate)
	}
	if dto.Settings.TencentBucketName != "test-bucket" {
		t.Fatalf("t_cos_bucket_name = %q, want test-bucket", dto.Settings.TencentBucketName)
	}
	if dto.Settings.EnableChangeWord != true {
		t.Fatalf("enable_change_word = %v", dto.Settings.EnableChangeWord)
	}
	if len(dto.Settings.VisualPrefixs) != 1 || dto.Settings.VisualPrefixs[0].WhiteList[0] != "邀请机器人" {
		t.Fatalf("嵌套 visual_prefixs: %+v", dto.Settings.VisualPrefixs)
	}
	if dto.Settings.VisualPrefixs[0].NoWhiteResponse != "二级指令白名单" {
		t.Fatalf("嵌套 no_white_response = %q", dto.Settings.VisualPrefixs[0].NoWhiteResponse)
	}
	// 旧键不残留
	for oldKey := range v2KeyRenames {
		if strings.Contains(string(got), oldKey) {
			t.Fatalf("旧键 %q 残留:\n%s", oldKey, got)
		}
	}

	// 备份仍在：config.yml.v1.bak = 原文件逐字
	bak, err := os.ReadFile(filepath.Join(dir, "config.yml.v1.bak"))
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if !bytes.Equal(bak, original) {
		t.Fatal("备份内容 != 原文件")
	}

	// 幂等：v2 重跑字节不变；输出再序列化字节不变
	if err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile second call: %v", err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config after second call: %v", err)
	}
	if !bytes.Equal(again, got) {
		t.Fatal("v2 配置重跑后字节改变")
	}
	outRoot, err := ParseNode(got)
	if err != nil {
		t.Fatalf("ParseNode(output): %v", err)
	}
	reserialized, err := marshalNode(outRoot)
	if err != nil {
		t.Fatalf("marshalNode(output): %v", err)
	}
	if !bytes.Equal(reserialized, got) {
		t.Fatal("输出再序列化字节改变（不幂等）")
	}
}

// TestSemanticDiffGateRejectsOutOfWhitelistChange 钉语义 diff 门（白名单语义门）：
// 合法迁移输出通过；白名单外改名、值篡改、删键均被拒绝。
func TestSemanticDiffGateRejectsOutOfWhitelistChange(t *testing.T) {
	orig := prettyV1Fixture()
	out := beautifyWithOracle(t, orig)
	if err := semanticDiffGate(orig, out); err != nil {
		t.Fatalf("合法迁移输出被语义 diff 门拒绝: %v", err)
	}

	outRename := bytes.Replace(out, []byte("app_id: 12345"), []byte("appid: 12345"), 1)
	if err := semanticDiffGate(orig, outRename); err == nil {
		t.Fatal("语义 diff 门接受了白名单外改名")
	}

	outValue := bytes.Replace(out, []byte("app_id: 12345"), []byte("app_id: 99999"), 1)
	if err := semanticDiffGate(orig, outValue); err == nil {
		t.Fatal("语义 diff 门接受了值篡改")
	}

	outDrop := bytes.Replace(out, []byte("  uin: 10001\n"), []byte(""), 1)
	if err := semanticDiffGate(orig, outDrop); err == nil {
		t.Fatal("语义 diff 门接受了删键")
	}
}

// TestMigrationGatesRejectsSemanticDrift 钉正确性门：改名键被还原回旧名
// （与 oracle 不等价）必须被拒绝，合法输出全门通过。
func TestMigrationGatesRejectsSemanticDrift(t *testing.T) {
	orig := prettyV1Fixture()
	out := beautifyWithOracle(t, orig)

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
	if err := migrationGates(orig, drift, &oracle); err == nil {
		t.Fatal("语义门接受了改名缺失的输出")
	}
	if err := migrationGates(orig, out, &oracle); err != nil {
		t.Fatalf("合法迁移输出被正确性门拒绝: %v", err)
	}
}

// TestMigrateOutputIdempotent 钉迁移输出幂等：对输出再跑一次迁移管线字节不变。
func TestMigrateOutputIdempotent(t *testing.T) {
	fixtures := [][]byte{
		prettyV1Fixture(),
		[]byte("# v0\nsettings:\n  app_id: 1\n  whiteList: [\"x\"]\n"),
		readFixture(t, "v1-oldkeys.yml"),
	}
	for i, f := range fixtures {
		once := beautifyWithOracle(t, f)
		twice := beautifyWithOracle(t, once)
		if !bytes.Equal(once, twice) {
			t.Fatalf("夹具 %d: 迁移输出不幂等", i)
		}
	}
}

// TestMigrateFileInsertsVersionForV0 钉 v0 语义：无版本行时输出首部补出版本键，
// 旧键一并改名，注释保留，值不变。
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
	if !strings.Contains(string(got), "# 老配置") {
		t.Fatalf("注释丢失:\n%s", got)
	}
	if strings.Contains(string(got), "t_COS_BUCKETNAME") {
		t.Fatalf("旧键残留:\n%s", got)
	}
}

// TestMigrateFileKeepsBlockScalarContent 钉块标量内容逐字保留（账本 #80 回归）：
// 未知字段的块标量内容行首恰为「旧键+冒号」——迁移不得把它当键行改写。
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

// TestMigrateFileKeepsKnownFieldBlockScalar 钉已知字段块标量（账本 #80 回归）：
// 白名单语义下块内容不参与改名，内容逐字保留。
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

// TestMigrateFileKeepsQuotedScalarValue 钉多行引号标量（账本 #80 同根因）：
// 续行形似旧键或版本行时值不得被改写；折行后的值逐字保留。
func TestMigrateFileKeepsQuotedScalarValue(t *testing.T) {
	cases := []struct {
		name     string
		original string
		wantNote string
	}{
		{
			name:     "续行形似旧键",
			original: "version: 1\nsettings:\n  app_id: 1\n  note: \"abc\n  whiteList: [\\\"x\\\"]\"\n",
			wantNote: "abc whiteList: [\"x\"]",
		},
		{
			name:     "续行形似版本行",
			original: "version: 1\nsettings:\n  app_id: 1\n  note: \"abc\nversion: 999 # tail\"\n",
			wantNote: "abc version: 999 # tail",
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
			var doc struct {
				Settings map[string]interface{} `yaml:"settings"`
			}
			if err := yaml.Unmarshal(got, &doc); err != nil {
				t.Fatalf("decode migrated: %v", err)
			}
			if doc.Settings["note"] != c.wantNote {
				t.Fatalf("note = %v, want %q\ngot:\n%s", doc.Settings["note"], c.wantNote, got)
			}
		})
	}
}

// TestMigrateFileRenameWhitelistBoundary 钉白名单边界（账本 #80 测试要求 4）：
// settings 内真实旧键改名；settings 外顶层同名单条目（oracle 不改）逐字保留。
func TestMigrateFileRenameWhitelistBoundary(t *testing.T) {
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
	if err := semanticDiffGate(original, got); err != nil {
		t.Fatalf("合法输出被语义 diff 门拒绝: %v", err)
	}
	// settings 内旧键改名为规范键；顶层同名单条目逐字保留
	if !strings.Contains(string(got), "white_list: [\"in-settings\"]") {
		t.Fatalf("settings 内 whiteList 未改名:\n%s", got)
	}
	if !strings.Contains(string(got), "whiteList: [\"top-level\"]") {
		t.Fatalf("顶层 whiteList 被越权改名:\n%s", got)
	}
}

// TestMigrateFileMigratesFlowNestedOldKey 钉流式嵌套旧键（账本 #80 行为变化）：
// 流式映射内的旧键由 oracle 改名、规范化序列化正确落位——
// 旧手术层按行首正则改不了行中键而 fail-closed 拒绝，账本 #84 起不再拒绝。
func TestMigrateFileMigratesFlowNestedOldKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	original := []byte("version: 1\nsettings:\n  app_id: 1\n  visual_prefixs: [{prefix: \"p\", whiteList: [\"y\"]}]\n")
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
	var dto ConfigDTO
	root, err := ParseNode(got)
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(dto.Settings.VisualPrefixs) != 1 || dto.Settings.VisualPrefixs[0].WhiteList[0] != "y" {
		t.Fatalf("流式嵌套旧键未正确迁移: %+v", dto.Settings.VisualPrefixs)
	}
	if strings.Contains(string(got), "whiteList") {
		t.Fatalf("旧键残留:\n%s", got)
	}
}
