package server

// 正向 WS Origin 校验回归网：空 Origin 放行、同源放行、与配置 server_dir 的 host
// 精确相等放行；对 localhost.evil.com / evil-localhost 这类前缀伪造必须拒绝。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/template"
)

// loadOriginTestConfig 用真实配置模板生成临时配置，把 server_dir 设为给定值并载入全局配置。
func loadOriginTestConfig(t *testing.T, serverDir string) {
	t.Helper()
	yml := strings.Replace(template.ConfigTemplate, `server_dir: "<YOUR_SERVER_DIR>"`, `server_dir: "`+serverDir+`"`, 1)
	if yml == template.ConfigTemplate {
		t.Fatal("配置模板中未找到 server_dir 占位")
	}
	// 公网 server_dir + WebUI 启用要求强凭证（ValidateSemantic），测试夹具提供凭证以满足校验
	yml = strings.Replace(yml, `server_user_name: ""`, `server_user_name: "admin"`, 1)
	yml = strings.Replace(yml, `server_user_password: ""`, `server_user_password: "a-strong-password"`, 1)
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(yml), 0600); err != nil {
		t.Fatalf("写临时配置失败: %v", err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("载入临时配置失败: %v", err)
	}
	if got := config.GetServer_dir(); got != serverDir {
		t.Fatalf("server_dir = %q, want %q", got, serverDir)
	}
}

func newOriginRequest(host, origin string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://"+host+"/ws", nil)
	r.Host = host
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return r
}

func TestCheckWSOrigin(t *testing.T) {
	loadOriginTestConfig(t, "cdn.example.com")

	cases := []struct {
		name   string
		host   string
		origin string
		want   bool
	}{
		{"空 Origin 放行", "127.0.0.1:18080", "", true},
		{"同源放行", "127.0.0.1:18080", "http://127.0.0.1:18080", true},
		{"同源 HTTPS 放行", "ws.example.org:443", "https://ws.example.org:443", true},
		{"精确 server_dir 放行", "127.0.0.1:18080", "https://cdn.example.com", true},
		{"server_dir 子域不匹配拒绝", "127.0.0.1:18080", "https://sub.cdn.example.com", false},
		{"server_dir 后缀伪造拒绝", "127.0.0.1:18080", "https://cdn.example.com.evil.com", false},
		{"localhost 前缀伪造拒绝", "127.0.0.1:18080", "http://localhost.evil.com", false},
		{"evil-localhost 拒绝", "127.0.0.1:18080", "http://evil-localhost", false},
		{"同源但端口不同拒绝", "127.0.0.1:18080", "http://127.0.0.1:9999", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkWSOrigin(newOriginRequest(tc.host, tc.origin)); got != tc.want {
				t.Fatalf("checkWSOrigin(host=%q, origin=%q) = %v, want %v", tc.host, tc.origin, got, tc.want)
			}
		})
	}
}

func TestCheckWSOriginExactServerDirLocalhost(t *testing.T) {
	// server_dir 配 localhost 时：精确 host 放行，前缀/后缀伪造仍拒绝（旧实现用 HasPrefix 会误放行）
	loadOriginTestConfig(t, "localhost")

	cases := []struct {
		name   string
		host   string
		origin string
		want   bool
	}{
		{"空 Origin 放行", "127.0.0.1:18080", "", true},
		{"精确 server_dir localhost 放行", "127.0.0.1:18080", "http://localhost:3000", true},
		{"localhost 后缀伪造拒绝", "127.0.0.1:18080", "http://localhost.evil.com", false},
		{"evil-localhost 拒绝", "127.0.0.1:18080", "http://evil-localhost", false},
		{"localhost 嵌入路径拒绝", "127.0.0.1:18080", "http://evil.com/localhost", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkWSOrigin(newOriginRequest(tc.host, tc.origin)); got != tc.want {
				t.Fatalf("checkWSOrigin(host=%q, origin=%q) = %v, want %v", tc.host, tc.origin, got, tc.want)
			}
		})
	}
}
