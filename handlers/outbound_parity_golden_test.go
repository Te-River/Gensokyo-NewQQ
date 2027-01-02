package handlers

// P3 S0 黄金 parity 安全网：SendFoundItemsGroup/Private + 回执链的逐字节基线。
// 基线由重构前代码生成（-update），S1-S4 重构后本测试必须字节一致通过；
// 任何 diff 即行为变化（红灯）。
//
// 纪律：P3 重构期间禁止 -update regen；regen 仅当行为被有意改变时才允许。
//
// 已知缺口（设计板 §5，明示接受）：
//   - mylog 日志行不进 golden（日志非对外回执）；
//   - threads_ret_msg=true 异步回执路不进 golden（goroutine 回执不确定，全语料固定 false）；
//   - url_record / url_images(url_pic_transfer=true) 的下载成功路径需真实外网，
//     本网覆盖其 SSRF 拦截分支（127.0.0.1 → 拦截 → 不 POST）；
//   - qqmusic 用例用无效歌曲 id：在线（API 返回 song not found）与离线（连接错误）
//     均收敛为「解析失败、不 POST」，结果稳定（最坏受 30s 客户端超时上限约束）。

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/identity"
	"github.com/hoshinonyaruko/gensokyo/template"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// goldenUpdateFlag 重生成 golden 文件。P3 纪律：重构期间禁止 regen，
// regen 即行为已变 = 红灯，只有行为被有意改变时才允许。
var goldenUpdateFlag = flag.Bool("update", false, "重生成 testdata/outbound_golden 黄金文件（P3 重构期间禁止）")

// ---------- 记录桩 ----------

// goldenCallRecord 一次 QQ API 调用记录（方法 + 目标 + 请求 DTO）。
// DTO 在调用时刻快照为 JSON：40034025 回退会在首次 POST 之后就地清空 gm.EventID，
// 存指针会把已变更状态记进两次调用（快照才忠实于「发出时」的字节）。
type goldenCallRecord struct {
	Method string          `json:"method"`
	Target string          `json:"target"`
	DTO    json.RawMessage `json:"dto"`
}

// goldenSnapshotDTO 把发送载荷就地序列化为 JSON 快照（结构体字段序稳定，可逐字节比对）。
func goldenSnapshotDTO(msg interface{}) json.RawMessage {
	b, err := json.Marshal(msg)
	if err != nil {
		panic(fmt.Sprintf("golden: 发送载荷快照失败 %T: %v", msg, err))
	}
	return b
}

// goldenRecordingOpenAPI 按调用顺序记录 PostGroupMessage / PostC2CMessage
// （mockMDSendOpenAPI 同款桩风格，嵌入 openapi.OpenAPI 兜底）。
// MessageToCreate 正文与 RichMediaMessage 上传载荷都经这两个方法（botgo openapi
// 接口没有独立的 PostGroupRichMediaMessage 方法）。RichMediaMessage 恒返回固定
// FileInfo；MessageToCreate 按 sendErrs 脚本注入错误（正文发送次序 0 起索引，
// nil=成功；支持 22009→SSM 入队、40034025→event_id 清空重发）。
// 其余方法走嵌入接口兜底 panic：意外 API 面 = 测试立即失败。
type goldenRecordingOpenAPI struct {
	openapi.OpenAPI

	calls       []goldenCallRecord
	sendErrs    []error
	sendOrdinal int
	msgIDSeq    int
	fileInfoSeq int
}

func (m *goldenRecordingOpenAPI) PostGroupMessage(_ context.Context, groupID string, msg dto.APIMessage) (*dto.GroupMessageResponse, error) {
	m.calls = append(m.calls, goldenCallRecord{Method: "PostGroupMessage", Target: groupID, DTO: goldenSnapshotDTO(msg)})
	switch msg.(type) {
	case *dto.RichMediaMessage:
		m.fileInfoSeq++
		return &dto.GroupMessageResponse{
			MediaResponse: &dto.MediaResponse{FileInfo: fmt.Sprintf("golden-file-info-%d", m.fileInfoSeq)},
		}, nil
	case *dto.MessageToCreate:
		idx := m.sendOrdinal
		m.sendOrdinal++
		if idx < len(m.sendErrs) && m.sendErrs[idx] != nil {
			return nil, m.sendErrs[idx]
		}
		m.msgIDSeq++
		return &dto.GroupMessageResponse{Message: &dto.Message{ID: fmt.Sprintf("golden-group-msg-%d", m.msgIDSeq)}}, nil
	}
	panic(fmt.Sprintf("golden: 未预期的群发送载荷 %T", msg))
}

func (m *goldenRecordingOpenAPI) PostC2CMessage(_ context.Context, userID string, msg dto.APIMessage) (*dto.C2CMessageResponse, error) {
	m.calls = append(m.calls, goldenCallRecord{Method: "PostC2CMessage", Target: userID, DTO: goldenSnapshotDTO(msg)})
	switch msg.(type) {
	case *dto.RichMediaMessage:
		m.fileInfoSeq++
		return &dto.C2CMessageResponse{
			MediaResponse: &dto.MediaResponse{FileInfo: fmt.Sprintf("golden-file-info-%d", m.fileInfoSeq)},
		}, nil
	case *dto.MessageToCreate:
		idx := m.sendOrdinal
		m.sendOrdinal++
		if idx < len(m.sendErrs) && m.sendErrs[idx] != nil {
			return nil, m.sendErrs[idx]
		}
		m.msgIDSeq++
		return &dto.C2CMessageResponse{Message: &dto.Message{ID: fmt.Sprintf("golden-c2c-msg-%d", m.msgIDSeq)}}, nil
	}
	panic(fmt.Sprintf("golden: 未预期的私聊发送载荷 %T", msg))
}

// goldenReceiptClient 截获 callapi.Client.SendMessage 回执 payload（mdGateTestClient 风格）。
type goldenReceiptClient struct {
	payloads []map[string]interface{}
}

func (c *goldenReceiptClient) SendMessage(message map[string]interface{}) error {
	c.payloads = append(c.payloads, message)
	return nil
}

// ---------- golden 文档 ----------

// goldenDoc 一个用例的完整出站产物：QQ API 调用、SSM 入队、返回值、回执。
type goldenDoc struct {
	Case            string                   `json:"case"`
	Kind            string                   `json:"kind"`
	APICalls        []goldenCallRecord       `json:"api_calls"`
	SSM             []goldenCallRecord       `json:"ssm,omitempty"`
	ReturnedID      string                   `json:"returned_id"`
	ReturnedErr     string                   `json:"returned_err,omitempty"`
	ReceiptPayloads []map[string]interface{} `json:"receipt_payloads"`
	ReceiptRet      string                   `json:"receipt_ret"`
}

// goldenTimestampRe 洗除 dto.Timestamp（generate* 写 time.Now()，跨运行不可比）。
// MarshalIndent 在冒号后带空格，\s* 兼容紧凑/缩进两种形态。
var goldenTimestampRe = regexp.MustCompile(`"timestamp":\s*\d+`)

func goldenMarshalDoc(doc goldenDoc) ([]byte, error) {
	if doc.APICalls == nil {
		doc.APICalls = []goldenCallRecord{}
	}
	if doc.ReceiptPayloads == nil {
		doc.ReceiptPayloads = []map[string]interface{}{}
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	washed := goldenTimestampRe.ReplaceAll(b, []byte(`"timestamp": "<TS>"`))
	return append(washed, '\n'), nil
}

func goldenDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(1)
	if !ok {
		t.Fatal("获取测试文件路径失败")
	}
	return filepath.Join(filepath.Dir(thisFile), "testdata", "outbound_golden")
}

// ---------- 确定性设施 ----------

// goldenBaseConfig 全语料固定的配置基线（模板值为基底，逐键显式钉死防模板漂移）。
var goldenBaseConfig = map[string]string{
	"no_ret_msg":                  "false",
	"threads_ret_msg":             "false",
	"string_ob11":                 "false",
	"lazy_message_id":             "false",
	"app_id":                      "12345",
	"hash_id":                     "true",
	"memory_msgid":                "false",
	"url_pic_transfer":            "false",
	"force_verify_image_resource": "false",
}

// goldenLoadConfig 以模板为基底加载 config 单例并应用用例覆盖，t.Cleanup 恢复
// （config 为全局单例，跑完必须还原）。
func goldenLoadConfig(t *testing.T, c goldenCase) {
	t.Helper()
	overrides := maps.Clone(goldenBaseConfig)
	for k, v := range c.config {
		overrides[k] = v
	}
	lines := strings.Split(template.ConfigTemplate, "\n")
	for i := range lines {
		trimmed := strings.TrimSpace(lines[i])
		for k, v := range overrides {
			if strings.HasPrefix(trimmed, k+":") {
				indent := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
				lines[i] = indent + k + ": " + v
			}
		}
	}
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0600); err != nil {
		t.Fatalf("写入测试配置失败: %v", err)
	}
	if _, err := config.LoadConfig(path, false); err != nil {
		t.Fatalf("加载测试配置失败: %v", err)
	}
	t.Cleanup(config.ResetForTest)
}

// goldenHashMsgID 回执虚拟消息 ID 的确定值：替换 storeVirtualMessageID 注入缝
// （message_parser.go:301，注释明示供测试用例替换），使回执 data.message_id
// 不依赖 bbolt 分配计数器状态（否则随套件顺序/运行批次漂移，黄金网误报）。
func goldenHashMsgID(realID string) (int64, error) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(realID))
	return int64(h.Sum32()), nil
}

type goldenSSMEntry struct {
	pos  int
	pair echo.MessageGroupPair
}

// goldenSSMPeek 窥视全局 SSM 栈（PopGlobalStackMulti 只读不删，pos 即栈下标）。
func goldenSSMPeek() []goldenSSMEntry {
	pairs := echo.PopGlobalStackMulti(10000)
	out := make([]goldenSSMEntry, 0, len(pairs))
	for i, p := range pairs {
		out = append(out, goldenSSMEntry{pos: i, pair: p})
	}
	return out
}

// ---------- 用例 ----------

type goldenCase struct {
	name           string
	kind           string // group / private
	config         map[string]string
	messageText    string
	foundItems     map[string][]string
	wakeup         bool
	suggestPrompts []string
	sendErrs       []error
	eventID        string // outboundMsgCtx 注入：群 40034025 event_id 清空重发用例
	setup          func(t *testing.T, items map[string][]string)
}

// goldenReplySetup 建立真实→虚拟消息 ID 映射，reply_msg_id 经 RetrieveRowByCachev2 反查。
func goldenReplySetup(t *testing.T, items map[string][]string) {
	t.Helper()
	v, err := idmap.StoreCachev2("golden-real-grp golden-real-msg")
	if err != nil {
		t.Fatalf("StoreCachev2 失败: %v", err)
	}
	items["reply_msg_id"] = []string{strconv.FormatInt(v, 10)}
}

// goldenLocalRecordSetup 造 AMR 头本地语音文件（silk.IsAMRorSILK 直通，不触转码链）。
func goldenLocalRecordSetup(t *testing.T, items map[string][]string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "golden.amr")
	content := "#!AMR\n" + strings.Repeat("x", 64)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("写入本地语音文件失败: %v", err)
	}
	items["local_record"] = []string{path}
}

// goldenMarkdownB64 构造 base64 markdown 载荷（parseMDData 输入格式）。
// withKeyboard 内嵌自定义键盘（按钮 permission.type=0：私聊路应规范化为 2，群聊路保持 0）。
func goldenMarkdownB64(content string, withKeyboard bool) string {
	payload := map[string]interface{}{
		"markdown": map[string]interface{}{"content": content},
	}
	if withKeyboard {
		payload["keyboard"] = map[string]interface{}{
			"content": map[string]interface{}{
				"rows": []interface{}{
					map[string]interface{}{
						"buttons": []interface{}{
							map[string]interface{}{
								"render_data": map[string]interface{}{"label": "确认", "visited_label": "确认", "style": 1},
								"action": map[string]interface{}{
									"type":       2,
									"permission": map[string]interface{}{"type": 0, "specify_user_ids": []interface{}{"123456"}},
									"data":       "confirm",
								},
							},
						},
					},
				},
			},
		}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("golden: markdown 载荷序列化失败: %v", err))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func goldenCases() []goldenCase {
	const (
		cardFlat   = `{"title":"黄金标题","desc":"黄金描述","pic":"http://8.8.8.8/card.png","url":"http://8.8.8.8/target"}`
		cardNested = `{"data":"{\"title\":\"黄金标题\",\"desc\":\"黄金描述\",\"pic\":\"http://8.8.8.8/card.png\",\"url\":\"http://8.8.8.8/target\"}"}`
		cardBad    = `{"title":"broken`
	)
	err22009Group := fmt.Errorf(`PostGroupMessage failed: {"code":22009,"message":"触发了频率限制"}`)
	err40034025Group := fmt.Errorf(`PostGroupMessage failed: {"code":40034025,"message":"event_id 已失效"}`)
	err40034025C2C := fmt.Errorf(`PostC2CMessage failed: {"code":40034025,"message":"event_id 已失效"}`)
	mdKB := goldenMarkdownB64("### 黄金 markdown\n[CQ:at,qq=all]", true)

	return []goldenCase{
		// ---- 群聊 ----
		{name: "g_text", kind: "group", messageText: "你好 world"},
		{name: "g_text_at", kind: "group", messageText: "你好[CQ:at,qq=all]世界[CQ:at,qq=987654321]!"},
		{name: "g_markdown_keyboard", kind: "group", foundItems: map[string][]string{"markdown": {mdKB}}},
		{name: "g_card_flat", kind: "group", foundItems: map[string][]string{"card": {cardFlat}}},
		{name: "g_card_nested", kind: "group", foundItems: map[string][]string{"card": {cardNested}}},
		{name: "g_card_bad", kind: "group", foundItems: map[string][]string{"card": {cardBad}}},
		{name: "g_single_image_text", kind: "group", messageText: "看图说话", foundItems: map[string][]string{"url_image": {"8.8.8.8/golden.png"}}},
		{name: "g_multi_image", kind: "group", foundItems: map[string][]string{"url_images": {"8.8.8.8/a.png", "8.8.8.8/b.png"}}},
		{name: "g_local_record", kind: "group", setup: goldenLocalRecordSetup},
		{name: "g_url_video", kind: "group", foundItems: map[string][]string{"url_video": {"8.8.8.8/golden.mp4"}}},
		{name: "g_file_name", kind: "group", foundItems: map[string][]string{"url_file": {"8.8.8.8/golden.pdf"}, "file_name": {"golden.pdf"}}},
		{name: "g_unknown_image", kind: "group", foundItems: map[string][]string{"unknown_image": {"8.8.8.8/golden.png"}}},
		{name: "g_qqmusic", kind: "group", foundItems: map[string][]string{"qqmusic": {"0"}}},
		{name: "g_reply", kind: "group", messageText: "回复消息", setup: goldenReplySetup},
		{name: "g_active", kind: "group", messageText: "主动推送", foundItems: map[string][]string{"active": {"1"}}},
		{name: "g_22009", kind: "group", messageText: "频控消息", sendErrs: []error{err22009Group}},
		{name: "g_40034025", kind: "group", messageText: "事件过期消息", eventID: "golden-event-g", sendErrs: []error{err40034025Group}},
		{name: "g_string_ob11", kind: "group", messageText: "string_ob11 回执", config: map[string]string{"string_ob11": "true"}},
		{name: "g_no_ret_msg", kind: "group", messageText: "静默发送", config: map[string]string{"no_ret_msg": "true"}},
		// ---- 私聊 ----
		{name: "p_text", kind: "private", messageText: "你好 私聊"},
		{name: "p_markdown_keyboard", kind: "private", foundItems: map[string][]string{"markdown": {mdKB}}},
		{name: "p_card_nested", kind: "private", foundItems: map[string][]string{"card": {cardNested}}},
		{name: "p_single_image_text", kind: "private", messageText: "看图说话", foundItems: map[string][]string{"url_image": {"8.8.8.8/golden.png"}}},
		{name: "p_local_record", kind: "private", setup: goldenLocalRecordSetup},
		{name: "p_wakeup", kind: "private", messageText: "唤醒消息", wakeup: true},
		{name: "p_suggest_prompts", kind: "private", messageText: "你好", suggestPrompts: []string{"第一条建议", "第二条建议"}},
		{name: "p_40034025", kind: "private", messageText: "事件过期私聊", sendErrs: []error{err40034025C2C}},
	}
}

// ---------- 执行与比对 ----------

func goldenRunCase(t *testing.T, c goldenCase) {
	t.Helper()
	goldenLoadConfig(t, c)

	origSeam := storeVirtualMessageID
	storeVirtualMessageID = goldenHashMsgID
	t.Cleanup(func() { storeVirtualMessageID = origSeam })

	// msgseq 计数为进程级状态：跑前重置本用例键，保证 -count=2 与用例间一致；
	// active/wakeup 用例 messageID 为空，seq 键为 ""，一并重置。
	msgID := "golden-mid-" + c.name
	echo.AddMappingSeq(msgID, 0)
	echo.AddMappingSeq("", 0)

	// SendFoundItems* 会就地 delete foundItems 键：每轮跑用克隆，防 -count=2 串扰。
	items := maps.Clone(c.foundItems)
	if items == nil {
		items = map[string][]string{}
	}
	if c.setup != nil {
		c.setup(t, items)
	}

	mock := &goldenRecordingOpenAPI{sendErrs: c.sendErrs}
	client := &goldenReceiptClient{}
	ssmPre := goldenSSMPeek()
	preSet := map[*dto.MessageToCreate]bool{}
	for _, e := range ssmPre {
		if e.pair.GroupMessage != nil {
			preSet[e.pair.GroupMessage] = true
		}
	}

	msg := callapi.ActionMessage{Echo: "golden-echo-" + c.name}
	var target identity.ResolvedTarget
	var realID string
	var sendErr error
	switch c.kind {
	case "group":
		groupOpenID := openID32('a')
		msg.Action = "send_group_msg"
		msg.Params = callapi.ParamsContent{GroupID: "80001", UserID: "90001"}
		target = identity.ResolvedTarget{
			Kind:  identity.TargetGroup,
			Group: &identity.ResolvedGroup{OpenID: identity.OpenGroupID(groupOpenID), VirtualGroupID: identity.VirtualGroupID("80001")},
		}
		ctx := withOutboundMsgCtx(context.Background(), outboundMsgCtx{
			virtualUserID: "90001", eventID: c.eventID, hasExplicitMsgID: true, explicitMsgID: msgID,
		})
		realID, sendErr = SendFoundItemsGroup(ctx, groupOpenID, c.messageText, items, mock)
	case "private":
		userOpenID := openID32('u')
		msg.Action = "send_private_msg"
		msg.Params = callapi.ParamsContent{UserID: "80001"}
		target = identity.ResolvedTarget{
			Kind: identity.TargetPrivate,
			User: &identity.ResolvedUser{OpenID: identity.OpenID(userOpenID), VirtualUserID: identity.VirtualUserID("80001")},
		}
		ctx := withOutboundMsgCtx(context.Background(), outboundMsgCtx{
			virtualUserID: "80001", hasExplicitMsgID: true, explicitMsgID: msgID,
		})
		realID, sendErr = SendFoundItemsPrivate(ctx, userOpenID, c.messageText, items, c.wakeup, mock, c.suggestPrompts)
	default:
		t.Fatalf("未知 kind: %q", c.kind)
	}
	// 回执链与生产同路：TryOutboundWithCQ 末尾即 sendOutboundReceipt(client, api, apiv2, msg, target, id, err)。
	ret := sendOutboundReceipt(client, nil, mock, msg, target, realID, sendErr)

	// SSM 入队观测：指针差集定位本用例新增条目，记录后按下标降序移除（不污染其他用例/测试）。
	ssmRecords := []goldenCallRecord{}
	var added []goldenSSMEntry
	for _, e := range goldenSSMPeek() {
		if e.pair.GroupMessage != nil && !preSet[e.pair.GroupMessage] {
			added = append(added, e)
			ssmRecords = append(ssmRecords, goldenCallRecord{Method: "SSM", Target: e.pair.Group, DTO: goldenSnapshotDTO(e.pair.GroupMessage)})
		}
	}
	for i := len(added) - 1; i >= 0; i-- {
		echo.RemoveFromGlobalStack(added[i].pos)
	}

	errText := ""
	if sendErr != nil {
		errText = sendErr.Error()
	}
	doc := goldenDoc{
		Case:            c.name,
		Kind:            c.kind,
		APICalls:        mock.calls,
		SSM:             ssmRecords,
		ReturnedID:      realID,
		ReturnedErr:     errText,
		ReceiptPayloads: client.payloads,
		ReceiptRet:      ret,
	}
	got, err := goldenMarshalDoc(doc)
	if err != nil {
		t.Fatalf("golden 文档序列化失败: %v", err)
	}

	dir := goldenDir(t)
	path := filepath.Join(dir, c.name+".json")
	if *goldenUpdateFlag {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建 golden 目录失败: %v", err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("写入 golden 文件失败: %v", err)
		}
		t.Logf("golden 已更新: %s (%d bytes)", path, len(got))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden 文件缺失: %v（首次生成请运行 -update）", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("黄金 parity 不一致: %s\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// TestOutboundGoldenParity 黄金 parity 安全网：SendFoundItemsGroup/Private + 回执链
// 产物（QQ API 调用、SSM 入队、返回值、SendMessage 回执）与 testdata/outbound_golden
// 基线逐字节比对。基线由重构前代码生成；S1-S4 重构后任何 diff 即行为变化。
// 确定性保障：timestamp 洗除 <TS>、每用例 msgseq 重置、唯一 message_id、
// config 逐例显式设置并 t.Cleanup 恢复、回执 message_id 走注入缝、
// idmap 隔离空库（见下）。
func TestOutboundGoldenParity(t *testing.T) {
	// 回执 group_id 经 StoreIDv2→storeIdentity：共享 idmap 库里前序测试可能已按
	// 计数路径（config 缺 hash_id 时）写入本用例群 OpenID 的映射，快路径命中即
	// 返回污染值（-shuffle 红灯根因）。隔离空库后 hash_id=true 确定性分配基线
	// 哈希值，任意 shuffle 序与默认序一致。
	isolateHandlerIDMap(t)
	for _, c := range goldenCases() {
		t.Run(c.name, func(t *testing.T) {
			goldenRunCase(t, c)
		})
	}
}
