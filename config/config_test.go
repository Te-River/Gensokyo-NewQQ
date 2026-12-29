package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/hoshinonyaruko/gensokyo/template"
)

// TestGetCQParseModeInvalidWarnsOnce 钉死 Minor 修复（2026-09-05 终审轮）：
// 首次命中非法 cq_parse_mode（含大小写错写）时输出一次警告（sync.Once 防刷屏），
// 值仍回退 legacy；合法值与空值不触发警告。
func TestGetCQParseModeInvalidWarnsOnce(t *testing.T) {
	// 保存并恢复单例，避免污染同包其他测试
	oldInstance := instance
	defer func() {
		mu.Lock()
		instance = oldInstance
		mu.Unlock()
	}()

	capture := func(fn func()) string {
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe 失败: %v", err)
		}
		os.Stdout = w
		done := make(chan string, 1)
		go func() {
			var buf bytes.Buffer
			_, _ = io.Copy(&buf, r)
			done <- buf.String()
		}()
		fn()
		_ = w.Close()
		os.Stdout = old
		return <-done
	}

	withMode := func(mode string) {
		mu.Lock()
		instance = &Config{Settings: structs.Settings{CQParseMode: mode}}
		mu.Unlock()
	}

	got := ""
	// 非法值（大小写错写）：回退 legacy + 恰好一次警告
	withMode("New")
	log1 := capture(func() {
		got = GetCQParseMode()
	})
	if got != "legacy" {
		t.Errorf("非法值应回退 legacy: got %q", got)
	}
	if !strings.Contains(log1, "cq_parse_mode") || !strings.Contains(log1, "回退 legacy") {
		t.Errorf("首次非法值应输出警告: got %q", log1)
	}

	// 第二次非法调用：不再警告（sync.Once 防刷屏）
	log2 := capture(func() {
		got = GetCQParseMode()
	})
	if got != "legacy" || strings.Contains(log2, "cq_parse_mode") {
		t.Errorf("第二次非法值不应重复警告: mode=%q log=%q", got, log2)
	}

	// 合法值：返回原值无警告
	withMode("shadow")
	log3 := capture(func() {
		got = GetCQParseMode()
	})
	if got != "shadow" || strings.Contains(log3, "cq_parse_mode") {
		t.Errorf("合法值不应警告: mode=%q log=%q", got, log3)
	}

	// 空值：静默回退 legacy 无警告
	withMode("")
	log4 := capture(func() {
		got = GetCQParseMode()
	})
	if got != "legacy" || strings.Contains(log4, "cq_parse_mode") {
		t.Errorf("空值应静默回退 legacy: mode=%q log=%q", got, log4)
	}
}

// TestLoadConfigIgnoresArchMode 钉死：arch_mode 配置项已删除（字段/访问器/模式分支全部移除）；
// 旧 config.yml 含 arch_mode 行时按非严格 yaml 正常解析——静默忽略、不报错。
func TestLoadConfigIgnoresArchMode(t *testing.T) {
	yml := strings.Replace(template.ConfigTemplate, "  cq_parse_mode: legacy", "  arch_mode: legacy\n  cq_parse_mode: legacy", 1)
	if !strings.Contains(yml, "arch_mode: legacy") {
		t.Fatal("测试配置注入 arch_mode 行失败")
	}
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(yml), 0600); err != nil {
		t.Fatalf("写入测试配置失败: %v", err)
	}
	if _, err := LoadConfig(path, false); err != nil {
		t.Fatalf("含 arch_mode 行的旧配置应正常解析: %v", err)
	}
}

// TestComposeWebUIURLLocalHost 钉本地控制台地址修复（账本 #84 追加）：
// 主机固定 127.0.0.1、不读 server_dir（占位 <YOUR_SERVER_DIR> 不得出现）；
// 端口与 443→https 逻辑保留；公网地址 ComposeWebUIURLv2 不受影响。
func TestComposeWebUIURLLocalHost(t *testing.T) {
	oldInstance := instance
	defer func() {
		mu.Lock()
		instance = oldInstance
		mu.Unlock()
	}()

	mu.Lock()
	instance = &Config{Settings: structs.Settings{
		Server_dir:  "<YOUR_SERVER_DIR>",
		Port:       "15630",
		BackupPort: "5200",
	}}
	mu.Unlock()

	if got := ComposeWebUIURL(false); got != "http://127.0.0.1:15630/webui" {
		t.Fatalf("ComposeWebUIURL(false) = %q, want http://127.0.0.1:15630/webui", got)
	}
	if got := ComposeWebUIURL(true); got != "http://127.0.0.1:5200/webui" {
		t.Fatalf("ComposeWebUIURL(true) = %q, want http://127.0.0.1:5200/webui", got)
	}
	if strings.Contains(ComposeWebUIURL(false), "<YOUR_SERVER_DIR>") {
		t.Fatal("本地地址含 server_dir 占位符")
	}

	// 443 → https
	mu.Lock()
	instance.Settings.Port = "443"
	mu.Unlock()
	if got := ComposeWebUIURL(false); got != "https://127.0.0.1:443/webui" {
		t.Fatalf("ComposeWebUIURL(443) = %q, want https://127.0.0.1:443/webui", got)
	}
}

// TestGetOssTypeNameQQOfficial oss_type=7 改判 QQ 官方图床：常量值 7、名称 qq_official，
// 且整个枚举不再产出 chatglm。
func TestGetOssTypeNameQQOfficial(t *testing.T) {
	if OssTypeQQOfficial != 7 {
		t.Fatalf("OssTypeQQOfficial = %d, want 7", OssTypeQQOfficial)
	}
	cases := map[int]string{
		OssTypeLocal:      "local",
		OssTypeTencent:    "tencent_cos",
		OssTypeBaidu:      "baidu_bos",
		OssTypeAliyun:     "aliyun_oss",
		OssTypeCOS:        "cos",
		OssTypeBilibili:   "bilibili",
		OssTypeQQChannel:  "qq_channel",
		OssTypeQQOfficial: "qq_official",
		OssTypeUkaka:      "ukaka",
		OssTypeXingye:     "xingye",
		OssTypeNature:     "nature",
	}
	for typ, want := range cases {
		if got := GetOssTypeName(typ); got != want {
			t.Errorf("GetOssTypeName(%d) = %q, want %q", typ, got, want)
		}
	}
	if got := GetOssTypeName(99); got != "unknown" {
		t.Errorf("GetOssTypeName(99) = %q, want unknown", got)
	}
	for typ := 0; typ <= 10; typ++ {
		if GetOssTypeName(typ) == "chatglm" {
			t.Errorf("GetOssTypeName(%d) 仍返回 chatglm", typ)
		}
	}
}
