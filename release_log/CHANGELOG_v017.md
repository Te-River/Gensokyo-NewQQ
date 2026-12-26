# Changelog — Release 017 Rust

> 自 Release 016 以来的所有变更。

---

## ✨ 新功能 / 变更

## 🐛 修复

### 卡片出站降级两处收敛修复：丢卡后的判空时机 + 卡片发送失败与媒体同族降级（parity P77-1/P77-2/P77-7，2026-11-29）

2026-11-28 22:12 与 2026-11-29 01:11 两条真机日志各暴露一处卡片出站缺陷：前者是**纯卡片消息**（无正文）的 `pic_url` 为 `qqbot-media://image/v1/…`（非 https），卡片按 Go 标准丢弃后计划里已无任何可发内容，Rust 却仍打了上游（请求体只剩 `{"msg_id":"…","msg_seq":1}`，上游回 `400 40034030 消息content字段不能为空`）；后者是**合法卡片**（四字段齐全、`pic_url` 为 https）组装并发出后，被上游回 `400 40034141 图片转存失败，请重试`。两处都把整条发送升格成 `1500 failed`，插件侧抛 `ActionFailed`——而 Go 在这两种形态下都回 `retcode 0`。

- **Go 取证（判空在处理之后）**：`handlers/send_group_msg.go:513` 是文本条入口判据（`messageText` / `msgPendings` / `foundItems["markdown"]` / `foundItems["keyboard"]` 任一非空才进），`:537-542` 是**处理之后**的判空（`strings.TrimSpace(messageText) == "" && len(foundItems) == 0` ⇒ `SendResponse(client, nil, …)` + `return`，不打上游）；纯卡片消息（无文本）不进文本条，走 `:725-767` 的独立分支，pic/url 为空时 `:729-731` 只打日志并 `delete(foundItems, "card")`，随后的发送循环 `:771-776` 只剩控制键被 `continue` ⇒ **全程零上游调用**，`:1027` 返回空 `retmsg`（分发器渲染成 `data.message_id 0`）。文本条内的卡片分支同标准（`:618-640`：`:621-623` 丢卡后 `Content` 不被清空、正文照发）；私聊侧对应入口判据 `handlers/send_private_msg.go:485`。SSM 补发（`:264-268`）本就早于这次判空，Rust 侧保持同一顺序
- **Go 取证（卡片发送失败不升格）**：卡片通过校验后组进 `groupMessage`（`MsgType=8`、`Content=""`，`:617-637`）并 `delete(foundItems, "card")`，随后与文本走**同一处** `resp, err = apiv2.PostGroupMessage(...)`（`:669`），错误分支只 `mylog.Printf("发送文本群组信息失败: %v")` + `SaveError`、**不改 retcode**（`:670-679`），`:705-722` 照常 `SendResponse(client, err, &message, resp, …)` ⇒ 线上 `retcode 0` / `status "ok"` / `data.message_id 0` / 错误文本进 `message`
- **修改**（`crates/gensokyo-runtime/src/deferred.rs`）：① `execute_inner` 在 compose 之后、`stamp_message` / @全员 占位 / 实际发送之前补一次**合成结果判空**——降级清单为空、首条与全部拆条都没有正文 / markdown / 卡片 / 键盘 / 媒体 / `input_notify` / 流式，且首条不带 reply 引用 ⇒ 直接回 `EMPTY_MESSAGE_ID`，不碰上游（只带 reply 引用、只带键盘 / markdown / 媒体 / `input_notify` 的形态都不判空）；② 新增 `is_card_only_body`（`msg_type=8` + 只有 `card`），把「卡片那一发失败」并入既有的 `degrade_kind` 分支——丢该条 + `ERROR` 日志 + 错误文本进降级清单，后续媒体条照发（原 `degrade_media` 只认纯媒体条）
- **影响**：非 https 卡片导致的丢卡不再变成 `1500`（回 `retcode 0` / `data.message_id 0`）；合法卡片被上游拒（含 `40034141` 图片转存失败）同样降级、错误文本进 `message`、不计入 `botstats` 发送成功数；有正文的卡片校验失败仍按 Go 照发正文那条（回真实 `message_id`，不写 `message`）；带正文 / markdown 的主条失败仍是真失败（`1500`）
- **文档**：`reports/refactor/17-go-rust-parity.md` §B4 的 P77-1 / P77-2 行各补「丢卡后判空时机」「卡片发送失败与校验失败同族降级」；`docs/本版新增功能.md`「出站失败降级与 CQ 字面量收敛修复」补判空时机与卡片发送失败两句；`crates/gensokyo-runtime/src/deferred.rs` 的模块文档「错误标准」同步
- **测试**：`card_dropped_with_nothing_left_acks_without_upstream`（群聊 / 私聊两态：纯卡片 + `qqbot-media://` pic，断言**零上游调用** + `message_id 0` + 无 `message` 文案；修复前该用例在上游发送点直接 panic「测试未配置 send 响应」）、`payload_only_forms_still_reach_upstream`（只有 keyboard / markdown / 媒体 / `input_notify` 四形态各打一次上游）、`card_send_failure_degrades_and_keeps_media`（上游 `40034141` + 卡片失败后媒体照发、回 `message_id 0` 且 `message` 含上游 code）、`pure_card_send_failure_degrades_to_empty_receipt`（纯卡片发送失败只打一次上游、回降级回执）；既有 `card_without_title_is_dropped_and_body_is_sent`（校验失败 + 有正文 ⇒ 正文照发、ok、无 `message`）与 `card_with_media_sends_card_then_media` 保持通过

### 自定义 scheme 引用不再被当本地图片读取：mqqapi:// 链接 WARN 刷屏消除（2026-12-25）

NoneBot 插件产生的帮助菜单消息带 `[text](mqqapi://aio/inlinecmd?…)` 链接时，Rust 侧 `resolve_url` 只认 `http(s)://` / `data:` / `qqbot-media://` 四种前缀，其余引用一律落入本地路径解析：`mqqapi://…` 被 `std::path::absolute` 相对 cwd 拼成 `…\mqqapi:\aio\…` 这类非法路径，`tokio::fs::read` 报 os error 123（文件名、目录名或卷标语法不正确），一条消息刷几十行 `本地图片读取失败，保留原引用` WARN（卡片 `pic_url` 同链）。

- **修改**（`crates/gensokyo-runtime/src/deferred.rs`）：`resolve_url` 早退守卫新增 URI scheme 判断——带 RFC 3986 scheme（ASCII 字母开头 + `[a-zA-Z0-9+.-]*` + `://`）的引用静默保留原样、不参与本地解析；`file://` 豁免、仍走现有本地链（百分号解码 → 拒 `..` → 绝对路径），盘符路径 / UNC / Unix 绝对路径都不含 `://`、不会被误拦。markdown 图片/链接与卡片 `pic_url` 两个调用方在该单点收敛；`resolve_url` / `resolve_markdown_images` doc 注释注明刻意差异
- **影响**：`mqqapi://` 等自定义 scheme 引用不再触发本地读取与 WARN，按原样保留在正文 / 卡片字段；`file://` 本地图片、普通本地路径与 http(s) / data / 素材库引用行为不变。Go 侧是否同标准未核验（Go parity 待查）

## 📝 工程与文档变更

## ✅ 提交记录

```
```
