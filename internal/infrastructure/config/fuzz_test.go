package config

import (
	"testing"

	"github.com/hoshinonyaruko/gensokyo/template"
)

// fuzz_test.go — 配置解析/检查/迁移/快照整条内存管线的原生 fuzz 目标：
// 任意 bytes（含恶意 YAML）都不得 panic、不得挂死。
func FuzzConfigCheck(f *testing.F) {
	seeds := [][]byte{
		[]byte(template.ConfigTemplate),
		[]byte(""),
		[]byte("null"),
		[]byte("[]"),
		[]byte("version: 1\nsettings:\n  app_id: 1\n"),
		[]byte("version: 999\nsettings: {}\n"),
		[]byte("version: -3\nsettings: {}\n"),
		[]byte("version: 2\nsettings:\n  enabled: notabool\n"),
		[]byte("version: 2\nsettings:\n  record_sampleRate: 24000\n  unknown_key: 1\n"),
		[]byte("version: 1\nsettings:\n  record_sampleRate: 24000\n  whiteList:\n    - \"1\"\n  visual_prefixs:\n    - No_White_Response: true\n"),
		[]byte("version: 2\nsettings:\n\tbad: [\n"),
		[]byte("a: &x [*x]\n"),
		[]byte("settings: &a\n  x: *a\n"),
		[]byte("!!binary abc"),
		[]byte("version: 0\nsettings: {}\n"),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		report := Check(data)
		if report == nil {
			t.Fatal("Check 返回 nil 报告")
		}
		if report.OK() != (len(report.Problems) == 0) {
			t.Fatalf("Check 报告不自洽: OK()=%v, problems=%d", report.OK(), len(report.Problems))
		}
		for _, issue := range append(append([]CheckIssue(nil), report.Problems...), report.Warnings...) {
			if issue.Message == "" {
				t.Fatalf("Check 问题条目缺少 Message: %+v", issue)
			}
		}
		// 纯内存检查：同一输入两次结果必须一致（无隐藏全局状态/顺序依赖）。
		again := Check(data)
		if again.Version != report.Version || len(again.Problems) != len(report.Problems) ||
			len(again.Warnings) != len(report.Warnings) || len(again.Unknown) != len(report.Unknown) {
			t.Fatalf("Check 非确定性: first=%+v second=%+v", report, again)
		}

		_, _ = Parse(data)
		if root, err := ParseNode(data); err == nil {
			_ = MigrateTree(root)
		}
		_, _ = BuildSnapshot(data)
	})
}
