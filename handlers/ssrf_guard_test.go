package handlers

import "testing"

// TestIsLocalUrl 覆盖出站 URL 的 SSRF 守卫：只允许 http/https、必须带主机，
// 且拒绝回环/私有/链路本地地址（公网 IP 不触发 DNS 解析即可判定）。
func TestIsLocalUrl(t *testing.T) {
	cases := []struct {
		rawURL string
		want   bool
	}{
		{"http://127.0.0.1/a.png", false},
		{"http://10.0.0.1/a.png", false},
		{"https://192.168.1.1/a.png", false},
		{"http://169.254.169.254/latest/meta-data/", false},
		{"https://[::1]/a.png", false},
		{"ftp://8.8.8.8/a.png", false},
		{"http://", false},
		{"://bad", false},
		{"https://8.8.8.8/a.png", true},
		{"http://1.1.1.1/a.png", true},
	}
	for _, tc := range cases {
		if got := isLocalUrl(tc.rawURL); got != tc.want {
			t.Errorf("isLocalUrl(%q) = %v, want %v", tc.rawURL, got, tc.want)
		}
	}
}

func TestNormalizeAndCheckSSRF(t *testing.T) {
	if _, blocked := normalizeAndCheckSSRF("127.0.0.1/a.png"); !blocked {
		t.Error("normalizeAndCheckSSRF 应阻止回环地址")
	}
	got, blocked := normalizeAndCheckSSRF("8.8.8.8/a.png")
	if blocked || got != "http://8.8.8.8/a.png" {
		t.Errorf("normalizeAndCheckSSRF 公网地址 = (%q, %v), want (http://8.8.8.8/a.png, false)", got, blocked)
	}
}
