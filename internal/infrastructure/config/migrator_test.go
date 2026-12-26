package config

import (
	"bytes"
	"strings"
	"testing"
)

func TestMigrateLegacyAddsVersion(t *testing.T) {
	root, err := ParseNode(readFixture(t, "legacy-basic.yml"))
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if v := detectVersion(root); v != 0 {
		t.Fatalf("detectVersion(legacy) = %d, want 0", v)
	}

	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree: %v", err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		t.Fatalf("version after migrate = %d, want %d", v, CurrentSchemaVersion)
	}

	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode after migrate: %v", err)
	}
	if dto.Version != CurrentSchemaVersion {
		t.Fatalf("dto.Version = %d, want %d", dto.Version, CurrentSchemaVersion)
	}
}

func TestMigrateExplicitVersionZero(t *testing.T) {
	// 显式 version: 0 与缺失等价，走完整 0→1→2 链
	root, err := ParseNode([]byte("version: 0\nsettings:\n  app_id: 12345\n"))
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree on version:0: %v", err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		t.Fatalf("version = %d, want %d", v, CurrentSchemaVersion)
	}
}

func TestMigrateV2Noop(t *testing.T) {
	root, err := ParseNode(readFixture(t, "v2-basic.yml"))
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	before, err := marshalNode(root)
	if err != nil {
		t.Fatalf("marshalNode: %v", err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree on v2 should be no-op: %v", err)
	}
	after, err := marshalNode(root)
	if err != nil {
		t.Fatalf("marshalNode: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("v2 config was modified by MigrateTree")
	}
}

func TestMigrateV1ToV2RenamesKeys(t *testing.T) {
	root, err := ParseNode(readFixture(t, "v1-oldkeys.yml"))
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree: %v", err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		t.Fatalf("version = %d, want %d", v, CurrentSchemaVersion)
	}

	// 逐字段等价：旧值 = 新值
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	s := dto.Settings
	checks := []struct {
		name string
		got  interface{}
		want interface{}
	}{
		{"record_sample_rate", s.RecordSampleRate, 24000},
		{"record_bit_rate", s.RecordBitRate, 32000},
		{"no_white_response", s.NoWhiteResponse, "没有这条指令"},
		{"a_msg_retry_as_p_msg_count", s.AtoPCount, 50},
		{"enable_change_word", s.EnableChangeWord, true},
		{"default_change_word", s.DefaultChangeWord, "*"},
		{"t_cos_bucket_name", s.TencentBucketName, "test-bucket"},
		{"t_cos_region", s.TencentBucketRegion, "ap-test"},
		{"t_cos_secret_id", s.TencentCosSecretid, "test-secret-id"},
		{"t_cos_secret_key", s.TencentSecretKey, "test-secret-key"},
		{"b_bos_bucket_name", s.BaiduBOSBucketName, "test.bcebos.com"},
		{"b_bce_ak", s.BaiduBCEAK, "test-ak"},
		{"b_bce_sk", s.BaiduBCESK, "test-sk"},
		{"a_oss_endpoint", s.AliyunEndpoint, "https://oss-test.aliyuncs.com"},
		{"a_oss_bucket_name", s.AliyunBucketName, "test-oss-bucket"},
		{"a_oss_access_key_id", s.AliyunAccessKeyId, "test-aki"},
		{"a_oss_access_key_secret", s.AliyunAccessKeySecret, "test-aks"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Fatalf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	// 嵌套 visual_prefixs 内的旧键同样改名且值不变
	if len(s.VisualPrefixs) != 1 {
		t.Fatalf("visual_prefixs len = %d, want 1", len(s.VisualPrefixs))
	}
	if s.VisualPrefixs[0].WhiteList[0] != "邀请机器人" {
		t.Fatalf("nested white_list = %v", s.VisualPrefixs[0].WhiteList)
	}
	if s.VisualPrefixs[0].NoWhiteResponse != "二级指令白名单" {
		t.Fatalf("nested no_white_response = %q", s.VisualPrefixs[0].NoWhiteResponse)
	}

	// 旧键名不得残留
	out, err := marshalNode(root)
	if err != nil {
		t.Fatalf("marshalNode: %v", err)
	}
	for oldKey := range v2KeyRenames {
		if strings.Contains(string(out), oldKey) {
			t.Fatalf("old key %q still present after migration", oldKey)
		}
	}
}

func TestMigrateLegacyFullKeepsFields(t *testing.T) {
	root, err := ParseNode(readFixture(t, "legacy-full.yml"))
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree: %v", err)
	}
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if dto.Settings.HttpAddress != "0.0.0.0:5700" {
		t.Fatalf("http_address lost during migration: %q", dto.Settings.HttpAddress)
	}
	if len(dto.Settings.WsAddress) != 2 {
		t.Fatalf("ws_address lost during migration: %v", dto.Settings.WsAddress)
	}
}
