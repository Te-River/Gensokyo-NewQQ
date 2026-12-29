package config

import (
	"strings"
	"testing"
)

func TestDiffConfigAddDeleteModify(t *testing.T) {
	current := []byte("version: 2\nsettings:\n  app_id: 12345\n  uin: 10001\n")
	proposed := []byte("version: 2\nsettings:\n  app_id: 67890\n  token: \"t\"\n")

	out, err := DiffConfig(current, proposed)
	if err != nil {
		t.Fatalf("DiffConfig: %v", err)
	}
	for _, want := range []string{"--- current", "+++ proposed", "@@ -", "-  app_id: 12345", "+  app_id: 67890", "+  token: \"t\"", "-  uin: 10001", " version: 2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff 缺少 %q:\n%s", want, out)
		}
	}
}

func TestDiffConfigContextThreeLines(t *testing.T) {
	current := []byte("k1: 1\nk2: 2\nk3: 3\nk4: 4\nk5: 5\nk6: 6\nk7: 7\nk8: 8\nk9: 9\n")
	proposed := []byte("k1: 1\nk2: 2\nk3: 3\nk4: 4\nk5: 55\nk6: 6\nk7: 7\nk8: 8\nk9: 9\n")
	out, err := DiffConfig(current, proposed)
	if err != nil {
		t.Fatalf("DiffConfig: %v", err)
	}
	if strings.Contains(out, " k1: 1") || strings.Contains(out, " k9: 9") {
		t.Fatalf("上下文应只保留 3 行:\n%s", out)
	}
	for _, want := range []string{" k2: 2", " k3: 3", " k4: 4", "-k5: 5", "+k5: 55", " k6: 6", " k7: 7", " k8: 8"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff 缺少 %q:\n%s", want, out)
		}
	}
}

func TestDiffConfigIdentical(t *testing.T) {
	data := []byte("version: 2\nsettings:\n  app_id: 12345\n")
	out, err := DiffConfig(data, data)
	if err != nil {
		t.Fatalf("DiffConfig: %v", err)
	}
	if out != "--- current\n+++ proposed\n" {
		t.Fatalf("相同内容 diff = %q", out)
	}
}

func TestDiffConfigInvalidInput(t *testing.T) {
	if _, err := DiffConfig([]byte("settings: [broken"), []byte("version: 2\n")); err == nil {
		t.Fatal("DiffConfig 接受了非法 current")
	}
	if _, err := DiffConfig([]byte("version: 2\n"), []byte("settings: [broken")); err == nil {
		t.Fatal("DiffConfig 接受了非法 proposed")
	}
}

func TestDiffConfigRejectsOversizedInput(t *testing.T) {
	small := []byte("version: 2\nsettings:\n  app_id: 12345\n")
	big := make([]byte, (512<<10)+1)
	for i := range big {
		big[i] = ' '
	}
	copy(big, []byte("version: 2\n"))
	if _, err := DiffConfig(small, big); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("超限 proposed 应返回 too large 错误, got %v", err)
	}
	if _, err := DiffConfig(big, small); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("超限 current 应返回 too large 错误, got %v", err)
	}
}
