# Changelog — Release017

> 自 Release016 以来的所有变更。

---

## ✨ 新功能 / 变更

### 群聊主动消息 40034105 失败自动诊断（2026-12-11）

群聊主动消息（`send_group_msg` 不带 `msg_id` / `event_id`）失败返回 `40034105` 时，自动补查机器人群内状态并输出一行诊断日志，便于区分「群主未打开主动消息开关」与「平台侧问题」：

- **修改**：新增 `handlers/group_proactive_diagnose.go`；`handlers/message_parser.go` 的 `SendResponse` / `SendResponseSB` 在函数入口以 goroutine 触发诊断（不阻塞回执）。诊断仅对 `40034105` 生效，虚拟群号自动经 `idmap.RetrieveRowByIDv2` 反查 Group OpenID，`BotInGroupState` 查询超时 3 秒
- **影响**：日志固定前缀 `[40034105]`，输出 `allow_proactive_msg` / `member_role` / `recv_msg_setting`；查询失败时输出 `bot_state 查询失败: <err>`；同一群 10 秒内重复失败只诊断一次；其他错误码与成功路径行为不变
- **测试**：`handlers/group_proactive_diagnose_test.go` 覆盖 40034105 / 22009 / 40034100 / nil 的错误码识别（含 botgo 真实错误形态 `code:400, text` 内含 40034105）、`shouldDiagnose` 的 10 秒 TTL 去重，以及开关关闭、开启、查询失败三态诊断文案

---

## 🐛 修复

### 主动消息频控日志口径修正（2026-12-11）

`lazymessage_id` 模式的主动消息日志仍写「群聊每月 4 次机会」，与 QQ 官方现行频控不符：

- **修改**：`handlers/send_group_msg.go` 日志改为「群聊主动消息频控:认证60qpm/未认证30qpm、单群20qpm、1000条/群/天(官方现行口径)」（官方《消息收发概述》）
- **影响**：仅日志文案，发送行为不变
- **测试**：旧频控文案在代码与模板中 0 命中（rg 实测）；`go build ./...`、`go vet ./...`、`go test ./handlers/` 通过

---

## 📝 工程与文档变更

### 40034105 排障文档（2026-12-11）

- 新增 [docs/排障-主动消息-40034105.md](../docs/排障-主动消息-40034105.md)：主动消息开关位置、`get_group_bot_state` 自检、频控与权限区分、被动回复与 SSM 兜底；并在 [docs/更多文档.md](../docs/更多文档.md) 增加「排障」索引

---

## ✅ 提交记录

```
```
