package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/adapter/onebot"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
	configbootstrap "github.com/hoshinonyaruko/gensokyo/internal/infrastructure/config"
	"github.com/hoshinonyaruko/gensokyo/url"
	"github.com/tencent-connect/botgo/openapi"
)

// contract_test.go — Go 侧契约断言：testdata/*.json 的每条样本都必须与当前 Go 实现一致。
//
// Rust 侧状态：JSON 样本为双侧共享格式，Rust 分支尚未接入同一份样本做测试（见 doc.go）；
// 其中 action_receipt_samples.json 的 success_action_result_with_data 标注 go_verified=false
// （来自 handlers 包内函数 sendActionResultWithData 的源码形状，Go 侧只能做结构断言，不能调用）。

// testdataDir 是 TestMain chdir 前定位的样本目录绝对路径。
var testdataDir string

// initArtifacts 是包 init 在进程启动（TestMain 之前）就落到 CWD 的运行时产物：
// url/shorturl.go:58 打开 gensokyo.db，acnode/acnode.go:22 读写敏感词/白名单文本。
var initArtifacts = []string{
	"gensokyo.db", "idmap-identity.db", "idmap-msg.db",
	"sensitive_words_in.txt", "sensitive_words_out.txt", "white.txt",
}

// TestMain 把进程 CWD 切到临时目录，避免测试运行期（含 idmap 惰性建库）污染工作区；
// 并在切走后清掉 init 阶段已在原 CWD 落盘的产物。
// 不用 t.TempDir（bbolt 文件锁会阻碍自动清理），临时目录交给系统回收（同 perf/bench_test.go）。
func TestMain(m *testing.M) {
	abs, err := filepath.Abs("testdata")
	if err != nil {
		fmt.Println("resolve testdata:", err)
		os.Exit(1)
	}
	testdataDir = abs
	wd, err := os.Getwd()
	if err != nil {
		fmt.Println("getwd:", err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "gensokyo-protocol-")
	if err != nil {
		fmt.Println("mkdtemp:", err)
		os.Exit(1)
	}
	if err := os.Chdir(dir); err != nil {
		fmt.Println("chdir:", err)
		os.Exit(1)
	}
	// url.init 打开的 gensokyo.db 句柄在 Windows 下锁文件，先关闭再删；本包测试不调用 url 功能。
	url.CloseDB()
	for _, name := range initArtifacts {
		if err := os.Remove(filepath.Join(wd, name)); err != nil && !os.IsNotExist(err) {
			fmt.Println("cleanup:", name, err)
		}
	}
	os.Exit(m.Run())
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testdataDir, name))
	if err != nil {
		t.Fatalf("读取样本失败: %v", err)
	}
	return data
}

// ---------- 1. CQ 字符串样本 ----------

type cqSample struct {
	Name         string `json:"name"`
	Input        string `json:"input"`
	ExpectString string `json:"expect_string"`
}

// TestCQSamples 断言 ParseOneBotString → SerializeString 的规范化输出与样本一致。
// 注意：SerializeString 对多参数段按 map 迭代序输出（非确定），样本只使用单参数段；
// 文本段不做 CQ 转义（cq_text_param_unescaped 钉死该行为）。
func TestCQSamples(t *testing.T) {
	var samples []cqSample
	if err := json.Unmarshal(readTestdata(t, "cq_samples.json"), &samples); err != nil {
		t.Fatalf("cq_samples.json 解析失败: %v", err)
	}
	if len(samples) < 20 {
		t.Fatalf("cq_samples.json 样本数 = %d，期望覆盖 ≥20 类输入", len(samples))
	}
	seen := map[string]bool{}
	for _, s := range samples {
		if s.Name == "" || seen[s.Name] {
			t.Fatalf("cq 样本名缺失或重复: %q", s.Name)
		}
		seen[s.Name] = true
		pm, err := message.ParseOneBotString(s.Input)
		if err != nil {
			t.Errorf("%s: ParseOneBotString(%q) 返回错误: %v", s.Name, s.Input, err)
			continue
		}
		if got := onebot.SerializeString(pm); got != s.ExpectString {
			t.Errorf("%s: input=%q\n got=%q\nwant=%q", s.Name, s.Input, got, s.ExpectString)
		}
	}
}

// ---------- 2. OneBot action 回执样本 ----------

// receiptExpect 是回执样本的期望对象；wire 里的 <err> 占位表示 Go 侧错误文案（跨 Go 版本不稳定），
// 这类样本只断言 message_prefix，其余字段逐一断言。
type receiptExpect struct {
	Status        string          `json:"status"`
	RetCode       int             `json:"retcode"`
	Data          json.RawMessage `json:"data"`
	EchoRaw       string          `json:"echo_raw"`
	Message       string          `json:"message"`
	MessagePrefix string          `json:"message_prefix"`
	Wire          string          `json:"wire"`
	GoVerified    bool            `json:"go_verified"`
}

type receiptSample struct {
	Name   string        `json:"name"`
	Input  string        `json:"input"`
	Expect receiptExpect `json:"expect"`
}

// wireReceipt 用 RawMessage 保留 data / echo 的原始字节（大整数不失真）。
type wireReceipt struct {
	Data    json.RawMessage `json:"data"`
	Message string          `json:"message"`
	RetCode int             `json:"retcode"`
	Status  string          `json:"status"`
	Echo    json.RawMessage `json:"echo"`
}

type contractClient struct{ sent []map[string]interface{} }

func (c *contractClient) SendMessage(m map[string]interface{}) error {
	c.sent = append(c.sent, m)
	return nil
}

func TestActionReceiptSamples(t *testing.T) {
	// 1500 样本需要注册一个固定返回错误的 handler（callapi.RegisterHandler 是公开入口）。
	callapi.RegisterHandler("test_contract_handler_error", func(callapi.Client, openapi.OpenAPI, openapi.OpenAPI, callapi.ActionMessage) (string, error) {
		return "", errors.New("boom")
	})

	var samples []receiptSample
	if err := json.Unmarshal(readTestdata(t, "action_receipt_samples.json"), &samples); err != nil {
		t.Fatalf("action_receipt_samples.json 解析失败: %v", err)
	}
	have := map[string]bool{}
	for _, s := range samples {
		have[s.Name] = true
		// 成功回执样本没有可公开调用的统一构造入口（见 TestReceiptSuccessShapes），此处只跑失败/解析失败路径。
		if strings.HasPrefix(s.Name, "success_") {
			continue
		}
		t.Run(s.Name, func(t *testing.T) {
			raw := []byte(s.Input)
			var wire string
			var msg callapi.ActionMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				// 整包反序列化失败 → 1400，echo 从原始报文二次提取
				got := callapi.ReplyUnparseableMessage(nil, raw, err)
				wire = got
				if s.Expect.RetCode != 1400 {
					t.Fatalf("样本期望 retcode=%d，但 input 无法反序列化为 ActionMessage（应走 1400 路径）", s.Expect.RetCode)
				}
			} else if s.Expect.RetCode == 1400 {
				t.Fatalf("样本期望 1400，但 input 反序列化为 ActionMessage 成功")
			} else {
				client := &contractClient{}
				wire = callapi.CallAPIFromDict(client, nil, nil, msg)
				if s.Expect.RetCode == 1404 && len(client.sent) != 1 {
					t.Fatalf("1404 回执应恰好下发 1 次，实际 %d", len(client.sent))
				}
			}
			assertReceiptWire(t, wire, s.Expect)
		})
	}
	for _, required := range []string{
		"success_outbound_minimal", "unparseable_1400_echo_string", "unparseable_1400_echo_bigint",
		"unknown_action_1404_echo_int", "unknown_action_1404_echo_bigint", "handler_error_1500",
	} {
		if !have[required] {
			t.Errorf("回执样本缺少必备项 %q", required)
		}
	}
}

// assertReceiptWire 断言一份回执线格式：字段值、data 为 null、echo 原始字节（大整数逐字节保留）。
func assertReceiptWire(t *testing.T, wire string, want receiptExpect) {
	t.Helper()
	var r wireReceipt
	if err := json.Unmarshal([]byte(wire), &r); err != nil {
		t.Fatalf("回执不是合法 JSON: %v (%s)", err, wire)
	}
	if r.Status != want.Status || r.RetCode != want.RetCode {
		t.Errorf("status/retcode = %q/%d, want %q/%d (%s)", r.Status, r.RetCode, want.Status, want.RetCode, wire)
	}
	if !sameJSON(t, r.Data, want.Data) {
		t.Errorf("data = %s, want %s (%s)", r.Data, want.Data, wire)
	}
	if want.EchoRaw != "" && string(r.Echo) != want.EchoRaw {
		t.Errorf("echo raw = %s, want %s（echo 不得被改写）", r.Echo, want.EchoRaw)
	}
	if want.MessagePrefix != "" {
		if !strings.HasPrefix(r.Message, want.MessagePrefix) {
			t.Errorf("message = %q, want 前缀 %q", r.Message, want.MessagePrefix)
		}
	} else if r.Message != want.Message {
		t.Errorf("message = %q, want %q", r.Message, want.Message)
	}
	// 无 <err> 占位的样本可以逐字节比对（MarshalNoEscape：& < > 不转义、键序固定）。
	if !strings.Contains(want.Wire, "<err>") && wire != want.Wire {
		t.Errorf("wire 字节不一致:\n got=%s\nwant=%s", wire, want.Wire)
	}
	// data=null 的样本必须真的输出 "null" 而不是省略键。
	if string(want.Data) == "null" && string(r.Data) != "null" {
		t.Errorf("data 应为 null 而非缺失/其他: %s", r.Data)
	}
}

// sameJSON 按语义比较两段 JSON（样本里的空白排版不参与比较）。
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var ca, cb bytes.Buffer
	if err := json.Compact(&ca, a); err != nil {
		t.Fatalf("非法 JSON 片段 %s: %v", a, err)
	}
	if err := json.Compact(&cb, b); err != nil {
		t.Fatalf("非法 JSON 片段 %s: %v", b, err)
	}
	return ca.String() == cb.String()
}

// TestReceiptSuccessShapes 成功回执（status ok / retcode 0）的两种实际线格式。
//   - success_outbound_minimal：handlers/outbound_bridge.go buildOutboundResponse（map + MarshalNoEscape，键按字典序）
//   - success_action_result_with_data：handlers/set_group_add_request.go sendActionResultWithData（struct 字段序；
//     包内函数，protocol 包无法直接调用，go_verified=false，这里按其源码字段顺序复现 struct 断言）
func TestReceiptSuccessShapes(t *testing.T) {
	var samples []receiptSample
	if err := json.Unmarshal(readTestdata(t, "action_receipt_samples.json"), &samples); err != nil {
		t.Fatalf("action_receipt_samples.json 解析失败: %v", err)
	}
	byName := map[string]receiptSample{}
	for _, s := range samples {
		byName[s.Name] = s
	}

	t.Run("success_outbound_minimal", func(t *testing.T) {
		s := byName["success_outbound_minimal"]
		b, err := callapi.MarshalNoEscape(map[string]interface{}{
			"status":  "ok",
			"retcode": 0,
			"data":    map[string]interface{}{"message_id": "MSGID-1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertReceiptWire(t, string(b), s.Expect)
		if !s.Expect.GoVerified {
			t.Errorf("success_outbound_minimal 已可通过公开函数复现，go_verified 应为 true")
		}
	})

	t.Run("success_action_result_with_data", func(t *testing.T) {
		s := byName["success_action_result_with_data"]
		if s.Expect.GoVerified {
			t.Errorf("该样本来自 handlers 包内函数，Go 侧不可直接调用，go_verified 应为 false")
		}
		// 字段顺序与 tags 逐字对齐 handlers/set_group_add_request.go:105-117
		resp := struct {
			Data    interface{} `json:"data"`
			Message string      `json:"message"`
			RetCode int         `json:"retcode"`
			Status  string      `json:"status"`
			Echo    interface{} `json:"echo,omitempty"`
		}{
			Data:    map[string]interface{}{"user_id": "20001"},
			Message: "",
			RetCode: 0,
			Status:  "ok",
			Echo:    "e-2",
		}
		b, err := callapi.MarshalNoEscape(resp)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != s.Expect.Wire {
			t.Errorf("成功回执形状漂移:\n got=%s\nwant=%s", b, s.Expect.Wire)
		}
		assertReceiptWire(t, string(b), s.Expect)
	})
}

// ---------- 3. v1→v2 配置键名规范化样本 ----------

type configSchemaV2 struct {
	SchemaVersion int `json:"schema_version"`
	Renames       []struct {
		Old string `json:"old"`
		New string `json:"new"`
	} `json:"renames"`
}

// TestConfigSchemaV2Renames 用真实迁移（ParseNode → MigrateTree）验证 18 组键名冻结映射：
// 构造含全部旧键的 v1 配置，迁移后每个旧键都必须变成新键且值不变，版本升到 v2。
func TestConfigSchemaV2Renames(t *testing.T) {
	var schema configSchemaV2
	if err := json.Unmarshal(readTestdata(t, "config_schema_v2.json"), &schema); err != nil {
		t.Fatalf("config_schema_v2.json 解析失败: %v", err)
	}
	if schema.SchemaVersion != 2 {
		t.Fatalf("schema_version = %d, want 2", schema.SchemaVersion)
	}
	if len(schema.Renames) != 18 {
		t.Fatalf("renames 数量 = %d, want 18（v2KeyRenames 冻结表）", len(schema.Renames))
	}
	seenOld, seenNew := map[string]bool{}, map[string]bool{}
	for _, r := range schema.Renames {
		if r.Old == "" || r.New == "" || r.Old == r.New {
			t.Fatalf("非法映射 %q → %q", r.Old, r.New)
		}
		if seenOld[r.Old] || seenNew[r.New] {
			t.Fatalf("映射重复: %q → %q", r.Old, r.New)
		}
		seenOld[r.Old], seenNew[r.New] = true, true
	}

	var doc strings.Builder
	doc.WriteString("version: 1\nsettings:\n")
	olds := make([]string, 0, len(schema.Renames))
	for _, r := range schema.Renames {
		olds = append(olds, r.Old)
	}
	sort.Strings(olds)
	for _, old := range olds {
		fmt.Fprintf(&doc, "  %s: \"v:%s\"\n", old, old)
	}

	root, err := configbootstrap.ParseNode([]byte(doc.String()))
	if err != nil {
		t.Fatalf("ParseNode: %v", err)
	}
	if err := configbootstrap.MigrateTree(root); err != nil {
		t.Fatalf("MigrateTree: %v", err)
	}
	decode := func() (int, map[string]string) {
		var out struct {
			Version  int               `yaml:"version"`
			Settings map[string]string `yaml:"settings"`
		}
		if err := root.Decode(&out); err != nil {
			t.Fatalf("迁移后节点树解码失败: %v", err)
		}
		return out.Version, out.Settings
	}
	version, settings := decode()
	if version != 2 {
		t.Errorf("迁移后 version = %d, want 2", version)
	}
	if len(settings) != len(schema.Renames) {
		t.Errorf("迁移后 settings 键数 = %d, want %d", len(settings), len(schema.Renames))
	}
	for _, r := range schema.Renames {
		if got, ok := settings[r.New]; !ok || got != "v:"+r.Old {
			t.Errorf("新键 %q = %q (存在=%v)，want \"v:%s\"", r.New, got, ok, r.Old)
		}
		if _, ok := settings[r.Old]; ok {
			t.Errorf("迁移后仍残留旧键 %q", r.Old)
		}
	}

	// 幂等：已在 v2 再迁一次不应改变任何键/值。
	if err := configbootstrap.MigrateTree(root); err != nil {
		t.Fatalf("二次 MigrateTree: %v", err)
	}
	version2, settings2 := decode()
	if version2 != version || len(settings2) != len(settings) {
		t.Errorf("二次迁移改变了结果: version %d→%d, keys %d→%d", version, version2, len(settings), len(settings2))
	}
	for k, v := range settings {
		if settings2[k] != v {
			t.Errorf("二次迁移改变了 %q: %q → %q", k, v, settings2[k])
		}
	}
}

// ---------- 4. QQ 错误码样本 ----------

type errorCodeSample struct {
	Code                 int    `json:"code"`
	Meaning              string `json:"meaning"`
	Suggestion           string `json:"suggestion"`
	Source               string `json:"source"`
	RecognizedByHandlers bool   `json:"recognized_by_handlers"`
}

// TestErrorCodeSamples 断言错误码样本与 handlers 实际识别行为一致：
//   - recognized_by_handlers=true：FormatQQError 的文案必须逐字等于
//     「[QQ API 错误码 N] <meaning>。排查建议：<suggestion>」（即 qqErrorCodes 表冻结样本）；
//   - false：ExtractQQErrorCode 仍能提取该码，但 FormatQQError 走「未识别错误码」分支。
func TestErrorCodeSamples(t *testing.T) {
	var file struct {
		Codes []errorCodeSample `json:"codes"`
	}
	if err := json.Unmarshal(readTestdata(t, "error_codes.json"), &file); err != nil {
		t.Fatalf("error_codes.json 解析失败: %v", err)
	}
	have := map[int]bool{}
	for _, c := range file.Codes {
		have[c.Code] = true
		t.Run(strconv.Itoa(c.Code), func(t *testing.T) {
			if c.Meaning == "" || c.Source == "" {
				t.Fatalf("样本缺少 meaning/source")
			}
			err := fmt.Errorf(`request failed: {"code":%d,"message":"x"}`, c.Code)
			if got := handlers.ExtractQQErrorCode(err.Error()); got != c.Code {
				t.Errorf("ExtractQQErrorCode = %d, want %d", got, c.Code)
			}
			got := handlers.FormatQQError(err)
			if c.RecognizedByHandlers {
				want := "[QQ API 错误码 " + strconv.Itoa(c.Code) + "] " + c.Meaning + "。排查建议：" + c.Suggestion
				if got != want {
					t.Errorf("FormatQQError 漂移:\n got=%s\nwant=%s", got, want)
				}
				return
			}
			if !strings.Contains(got, "未识别错误码") {
				t.Errorf("recognized_by_handlers=false 但 FormatQQError 命中映射表: %s", got)
			}
		})
	}
	for _, required := range []int{11253, 11243, 11245, 22009, 40034105, 40054005, 40061001} {
		if !have[required] {
			t.Errorf("error_codes.json 缺少必备错误码 %d", required)
		}
	}
}
