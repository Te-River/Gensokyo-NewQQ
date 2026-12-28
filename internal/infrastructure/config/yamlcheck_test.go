package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/template"
)

func TestCheckTemplateOK(t *testing.T) {
	report := Check([]byte(template.ConfigTemplate))
	if !report.OK() {
		t.Fatalf("模板配置检查失败: %+v", report.Problems)
	}
	if report.Version != CurrentSchemaVersion {
		t.Fatalf("Version = %d, want %d", report.Version, CurrentSchemaVersion)
	}
}

func TestCheckV2BasicOK(t *testing.T) {
	report := Check(readFixture(t, "v2-basic.yml"))
	if !report.OK() {
		t.Fatalf("v2-basic 检查失败: %+v", report.Problems)
	}
	if len(report.Warnings) != 0 {
		t.Fatalf("v2-basic 不应有警告: %+v", report.Warnings)
	}
}

func TestCheckUnknownFields(t *testing.T) {
	data := []byte(`version: 2
settings:
  app_id: 12345
  arch_mode: legacy
  visual_prefixs:
    - prefix: "p"
      white_list: ["x"]
      foo: bar
`)
	report := Check(data)
	if !report.OK() {
		t.Fatalf("未知键不应阻断检查: %+v", report.Problems)
	}
	want := map[string]bool{"arch_mode": true, "visual_prefixs.foo": true}
	for _, u := range report.Unknown {
		delete(want, u)
	}
	if len(want) != 0 {
		t.Fatalf("Unknown 缺少项 %v，实际 %v", want, report.Unknown)
	}
}

func TestCheckV1OldKeysNotUnknownAndWarnsMigrate(t *testing.T) {
	report := Check(readFixture(t, "v1-oldkeys.yml"))
	if !report.OK() {
		t.Fatalf("v1-oldkeys 检查失败: %+v", report.Problems)
	}
	if len(report.Unknown) != 0 {
		t.Fatalf("可迁移旧键不应计入 Unknown: %v", report.Unknown)
	}
	if len(report.Warnings) == 0 || !strings.Contains(report.Warnings[0].Message, "自动迁移") {
		t.Fatalf("低版本应警告将自动迁移: %+v", report.Warnings)
	}
}

func TestCheckFutureVersionWarnsOnly(t *testing.T) {
	data := []byte("version: 3\nsettings:\n  app_id: 12345\n")
	report := Check(data)
	if !report.OK() {
		t.Fatalf("高版本不应阻断: %+v", report.Problems)
	}
	if report.Version != 3 {
		t.Fatalf("Version = %d, want 3", report.Version)
	}
	if len(report.Warnings) == 0 || !strings.Contains(report.Warnings[0].Message, "高于") {
		t.Fatalf("高版本应产生警告: %+v", report.Warnings)
	}
}

func TestCheckSchemaValidationProblem(t *testing.T) {
	report := Check(readFixture(t, "invalid-port.yml"))
	if report.OK() {
		t.Fatal("invalid-port 应产生阻断问题")
	}
	found := false
	for _, p := range report.Problems {
		if strings.Contains(p.Message, "grpc_port") || strings.Contains(p.Path, "grpc_port") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 grpc_port 校验问题: %+v", report.Problems)
	}
}

func TestCheckDuplicateKey(t *testing.T) {
	data := []byte("version: 2\nsettings:\n  app_id: 12345\n  app_id: 67890\n")
	report := Check(data)
	if report.OK() {
		t.Fatal("重复键应产生阻断问题")
	}
	found := false
	for _, p := range report.Problems {
		if strings.Contains(p.Message, "重复键") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少重复键问题: %+v", report.Problems)
	}
}

// TestCheckMergeKeyExplicitOverride 显式键覆盖 merge 展开键符合 YAML merge 规范：
// 放行并记警告（不阻断）；只有 merge 源之间互相冲突才是阻断问题。
func TestCheckMergeKeyExplicitOverride(t *testing.T) {
	data := []byte(`version: 2
defaults: &defaults
  app_id: 12345
settings:
  <<: *defaults
  app_id: 67890
`)
	report := Check(data)
	if !report.OK() {
		t.Fatalf("显式键覆盖 merge 键应放行, problems=%+v", report.Problems)
	}
	found := false
	for _, w := range report.Warnings {
		if strings.Contains(w.Message, "merge") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 merge 覆盖警告: %+v", report.Warnings)
	}
}

func TestCheckMergeSourceConflict(t *testing.T) {
	data := []byte(`version: 2
a: &a
  app_id: 1
b: &b
  app_id: 2
settings:
  <<: [*a, *b]
`)
	report := Check(data)
	if report.OK() {
		t.Fatal("merge 源冲突应产生阻断问题")
	}
	found := false
	for _, p := range report.Problems {
		if strings.Contains(p.Message, "merge") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 merge 源冲突问题: %+v", report.Problems)
	}
}

func TestCheckNonStandardTag(t *testing.T) {
	cases := []string{
		"version: 2\nsettings:\n  app_id: 12345\n  token: !!binary aGVsbG8=\n",
		"version: 2\nsettings:\n  app_id: 12345\n  token: !foo bar\n",
	}
	for i, data := range cases {
		report := Check([]byte(data))
		if report.OK() {
			t.Fatalf("case %d: 非标准 tag 应被拒绝", i)
		}
		found := false
		for _, p := range report.Problems {
			if strings.Contains(p.Message, "tag") {
				found = true
			}
		}
		if !found {
			t.Fatalf("case %d: 缺少 tag 问题: %+v", i, report.Problems)
		}
	}
}

func TestCheckAliasCycle(t *testing.T) {
	data := []byte("version: 2\nsettings:\n  app_id: 12345\n  loop: &loop\n    self: *loop\n")
	report := Check(data)
	if report.OK() {
		t.Fatal("alias 环应被拒绝")
	}
	found := false
	for _, p := range report.Problems {
		if strings.Contains(p.Message, "alias 循环") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 alias 循环问题: %+v", report.Problems)
	}
}

func TestCheckAliasExpansionBudget(t *testing.T) {
	data := []byte(`version: 2
a: &a ["x","x","x","x","x","x","x","x","x","x"]
b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]
c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]
d: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]
settings:
  app_id: 12345
`)
	report := Check(data)
	if report.OK() {
		t.Fatal("alias 展开超限应被拒绝")
	}
	found := false
	for _, p := range report.Problems {
		if strings.Contains(p.Message, "alias 展开节点数超过上限") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 alias 预算问题: %+v", report.Problems)
	}
}

func TestCheckDepthLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("version: 2\nsettings:\n  app_id: 12345\n")
	indent := 2
	for i := 0; i < 70; i++ {
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteString("n")
		b.WriteString(strings.Repeat("x", i%3))
		b.WriteString(":\n")
		indent += 2
	}
	b.WriteString(strings.Repeat(" ", indent))
	b.WriteString("leaf: 1\n")
	report := Check([]byte(b.String()))
	if report.OK() {
		t.Fatal("嵌套深度超限应被拒绝")
	}
	found := false
	for _, p := range report.Problems {
		if strings.Contains(p.Message, "深度") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少深度问题: %+v", report.Problems)
	}
}

func TestCheckFileMissingAndValid(t *testing.T) {
	dir := t.TempDir()
	missing := CheckFile(filepath.Join(dir, "nope.yml"))
	if missing.OK() || len(missing.Problems) == 0 {
		t.Fatal("缺失文件应记录 Problems")
	}

	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, readFixture(t, "v2-basic.yml"), 0600); err != nil {
		t.Fatal(err)
	}
	if report := CheckFile(path); !report.OK() {
		t.Fatalf("合法文件检查失败: %+v", report.Problems)
	}
}
