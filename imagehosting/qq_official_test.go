package imagehosting

import (
	"testing"
)

// TestUploadProviderQQOfficialDelegatesToInjectedUploader 注入的官方上传通道被调用并原样返回引用。
func TestUploadProviderQQOfficialDelegatesToInjectedUploader(t *testing.T) {
	old := qqOfficialUploader
	t.Cleanup(func() { qqOfficialUploader = old })
	var gotData []byte
	var gotName string
	SetQQOfficialUploader(func(data []byte, filename string) (string, error) {
		gotData = append([]byte(nil), data...)
		gotName = filename
		return "qqbot-media://image/v1/token-1", nil
	})

	got, err := UploadProvider("qq_official", []byte("img-bytes"), "image.png")
	if err != nil {
		t.Fatalf("qq_official 上传不应报错: %v", err)
	}
	if got != "qqbot-media://image/v1/token-1" {
		t.Fatalf("应返回注入通道的引用: got %q", got)
	}
	if string(gotData) != "img-bytes" || gotName != "image.png" {
		t.Fatalf("注入通道入参不符: data=%q name=%q", gotData, gotName)
	}
}

// TestUploadProviderQQOfficialUnregisteredFailsFast 未注入通道时直接报错，且不进入通用重试。
func TestUploadProviderQQOfficialUnregisteredFailsFast(t *testing.T) {
	old := qqOfficialUploader
	t.Cleanup(func() { qqOfficialUploader = old })
	SetQQOfficialUploader(nil)

	_, err := UploadProvider("qq_official", []byte("img-bytes"), "image.png")
	if err == nil {
		t.Fatal("未注入通道时必须报错")
	}
}
