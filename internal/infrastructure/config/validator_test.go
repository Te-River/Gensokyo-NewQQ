package config

import (
	"errors"
	"strings"
	"testing"
)

// decodeFixture 解析并迁移 fixture 为 DTO（不做校验）。
func decodeFixture(t *testing.T, name string) ConfigDTO {
	t.Helper()
	root, err := ParseNode(readFixture(t, name))
	if err != nil {
		t.Fatalf("ParseNode(%s): %v", name, err)
	}
	if err := MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree(%s): %v", name, err)
	}
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		t.Fatalf("Decode(%s): %v", name, err)
	}
	return dto
}

func assertValidationError(t *testing.T, err error, wantPath string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected validation error with path %q", wantPath)
	}
	var ce *Error
	if !errors.As(err, &ce) || ce.Kind != KindValidation {
		t.Fatalf("err = %v, want KindValidation", err)
	}
	if !strings.Contains(err.Error(), wantPath) {
		t.Fatalf("error should contain path %q, got: %v", wantPath, err)
	}
}

func TestValidateSchemaRejectsInvalidPort(t *testing.T) {
	err := ValidateSchema(decodeFixture(t, "invalid-port.yml"))
	assertValidationError(t, err, "config.idmap.grpc_port")
}

func TestValidateSchemaRejectsInvalidURL(t *testing.T) {
	err := ValidateSchema(decodeFixture(t, "invalid-url.yml"))
	assertValidationError(t, err, "config.transport.post_url[0]")
}

func TestValidateAcceptsEmptyPostURL(t *testing.T) {
	// 模板默认值 post_url: [""]（为空代表不开启）必须通过 schema 与语义全链校验
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.PostUrl = []string{""}
	if err := Validate(dto); err != nil {
		t.Fatalf("empty post_url rejected: %v", err)
	}
}

func TestValidateSchemaAcceptsMixedPostURL(t *testing.T) {
	// 空串条目跳过，非空条目照常校验且原样保留在 DTO 中
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.PostUrl = []string{"", "http://127.0.0.1:5789"}
	if err := ValidateSchema(dto); err != nil {
		t.Fatalf("mixed post_url rejected: %v", err)
	}
	if len(dto.Settings.PostUrl) != 2 || dto.Settings.PostUrl[1] != "http://127.0.0.1:5789" {
		t.Fatalf("valid entries not preserved: %v", dto.Settings.PostUrl)
	}
}

func TestValidateSchemaAcceptsEmptyWsAddress(t *testing.T) {
	// 模板注释 ws_address 支持 ["","",""]，空串条目=不启用
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.WsAddress = []string{""}
	if err := ValidateSchema(dto); err != nil {
		t.Fatalf("empty ws_address rejected: %v", err)
	}
}

func TestValidateSchemaAcceptsBlankPostURL(t *testing.T) {
	// 纯空白条目与空串同视：跳过不校验
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.PostUrl = []string{" "}
	if err := ValidateSchema(dto); err != nil {
		t.Fatalf("blank post_url rejected: %v", err)
	}
}

func TestValidateUserShapedEmptyTransport(t *testing.T) {
	// 镜像用户实际配置形态（version:1 + post_url:[""] + post_secret:[""]），decode+validate 全链不得报错
	if err := Validate(decodeFixture(t, "empty-post-url.yml")); err != nil {
		t.Fatalf("user-shaped empty transport config rejected: %v", err)
	}
}

func TestValidateSchemaRejectsEmptyAppID(t *testing.T) {
	err := ValidateSchema(ConfigDTO{Version: CurrentSchemaVersion})
	assertValidationError(t, err, "config.qq.app_id")
}

func TestValidateSchemaRejectsInvalidOssType(t *testing.T) {
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.OssType = 99
	err := ValidateSchema(dto)
	assertValidationError(t, err, "config.media.oss_type")
}

func TestValidateSemanticRejectsMissingSecret(t *testing.T) {
	err := ValidateSemantic(decodeFixture(t, "missing-secret.yml"))
	assertValidationError(t, err, "config.media.image_provider")
}

func TestValidateSemanticRejectsTLSWithoutCert(t *testing.T) {
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.UseSelfCrt = true
	err := ValidateSemantic(dto)
	assertValidationError(t, err, "config.transport.tls")
}

func TestValidateSemanticRejectsLotusWithoutEndpoint(t *testing.T) {
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.Lotus = true
	err := ValidateSemantic(dto)
	assertValidationError(t, err, "config.lotus.endpoint")
}

func TestValidateValidConfig(t *testing.T) {
	if err := Validate(decodeFixture(t, "v1-basic.yml")); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

// ---------- 公网管理界面凭证强制（P1-4） ----------

func publicWebUIDTO(serverDir string) ConfigDTO {
	dto := ConfigDTO{Version: CurrentSchemaVersion}
	dto.Settings.AppID = 12345
	dto.Settings.Server_dir = serverDir
	dto.Settings.FrpPort = "0"
	return dto
}

func TestValidateSemanticRequiresCredentialsForPublicWebUI(t *testing.T) {
	dto := publicWebUIDTO("bot.example.com")
	err := ValidateSemantic(dto)
	assertValidationError(t, err, "config.webui.credentials")
}

func TestValidateSemanticRejectsWeakPublicWebUIPassword(t *testing.T) {
	dto := publicWebUIDTO("203.0.113.10")
	dto.Settings.Username = "admin"
	dto.Settings.Password = "short"
	err := ValidateSemantic(dto)
	assertValidationError(t, err, "config.webui.credentials")
}

func TestValidateSemanticAcceptsStrongPublicWebUICredentials(t *testing.T) {
	dto := publicWebUIDTO("bot.example.com")
	dto.Settings.Username = "admin"
	dto.Settings.Password = "a-strong-password"
	if err := ValidateSemantic(dto); err != nil {
		t.Fatalf("强凭证公网配置被拒: %v", err)
	}
}

func TestValidateSemanticPublicCredentialRuleSkipsNonPublicOrDisabled(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*ConfigDTO)
	}{
		{"private_ip", func(d *ConfigDTO) { d.Settings.Server_dir = "192.168.1.10" }},
		{"loopback", func(d *ConfigDTO) { d.Settings.Server_dir = "127.0.0.1:15630" }},
		{"localhost", func(d *ConfigDTO) { d.Settings.Server_dir = "http://localhost:15630" }},
		{"placeholder", func(d *ConfigDTO) { d.Settings.Server_dir = "<YOUR_SERVER_DIR>" }},
		{"webui_disabled", func(d *ConfigDTO) { d.Settings.Server_dir = "bot.example.com"; d.Settings.DisableWebui = true }},
		{"frp_enabled", func(d *ConfigDTO) { d.Settings.Server_dir = "bot.example.com"; d.Settings.FrpPort = "7000" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dto := publicWebUIDTO("bot.example.com")
			tc.mod(&dto)
			if err := ValidateSemantic(dto); err != nil {
				t.Fatalf("非公网/未启用 WebUI 场景不应要求凭证: %v", err)
			}
		})
	}
}
