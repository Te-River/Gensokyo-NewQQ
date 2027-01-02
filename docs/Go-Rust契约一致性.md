# Go 与 Rust 契约一致性说明

> 适用分支：Go 主线 `Pr-Edit`（本节改动）与并行重写分支 `Rust`（`origin/Rust`，纯 Rust 工程）。
> 原则：不要求两种语言内部实现相同，但**外部可观察行为**必须一致；未验证项必须明示，不得虚报兼容。

## 1. 共享协议契约样本（唯一真源）

样本位于 `protocol/testdata/`，Go 侧由 `protocol/contract_test.go` 逐条断言当前实现与样本一致：

| 样本文件 | 覆盖内容 | Go 侧验证 |
|---|---|---|
| `cq_samples.json` | CQ 字符串 → `ParseOneBotString` → `SerializeString` 规范化输出（≥20 类：文本/转义/at/image/reply/face/markdown/非法与未知 CQ 容错/空串等） | `TestCQSamples` |
| `action_receipt_samples.json` | OneBot action 回执线格式：成功 / `retcode 1400` 参数解析失败 / 1404 / 1500，`echo` 原始字节保留（大整数不被 float64 改写） | `TestActionReceiptSamples` |
| `config_schema_v2.json` | v1→v2 键名规范化 18 组 `{old,new}` | `TestConfigSchemaV2Samples`（走真实 `MigrateTree`） |
| `error_codes.json` | 仓库识别/处理的 QQ OpenAPI 错误码与来源注记（11243/11245/11253/22009/40034105/40054005/40061001 等，均带 file:line 出处） | `TestErrorCodeSamples`（校验样本结构/引用） |

Rust 分支可直接读取同一份 JSON 做等价测试，不应另抄一份期望值。**当前状态：Rust 分支尚未接入这组样本**（未在 `origin/Rust` 中检索到 `protocol/testdata` 引用），属于待办，不是已对齐。

## 2. 外部行为对齐现状（依据 `origin/Rust` 的 `docs/rust-handover.md` 与 `reports/refactor/17-go-rust-parity.md`，截至 Rust 分支 HEAD `e6c35a3`）

| 维度 | Go（Pr-Edit） | Rust（origin/Rust） | 判定 |
|---|---|---|---|
| 消息段 / CQ 编解码 | `internal/domain/message` + `adapter/onebot` | `gensokyo-protocol` / CQ 编解码 | Rust 侧自述已对齐（parity 报告）；本次以 `cq_samples.json` 作为后续双向校验基准 |
| 回执 / echo 语义 | `callapi` 统一回执（status/retcode/data/message/echo） | 回执 parity 已落地 | 样本已冻结（`action_receipt_samples.json`） |
| Action 注册表 | 55 个注册名（本次统计；含别名/async/raw 变体） | `KNOWN_ACTIONS` = 56（53 唯一名 + 素材 3） | 两侧统计口径不同（Rust 按唯一注册名计数）；以 Go 注册表为准，后续可由脚本对账 |
| 错误码 | 官方错误码透传 + 特定码专门处理（见 `error_codes.json`） | 官方 API 审计报告自述真缺口 0 | 样本已冻结 |
| 配置字段名 | `structs.Settings` yaml tag（v2 规范化后） | 共用同一配置语义（字段名不变） | 见 §3 的 v2 差异 |
| 身份映射 / 存储 | bbolt：`idmap-identity.db` / `idmap-msg.db`（旧 `idmap.db` 惰性迁移） | redb：`openid-map.redb` / `short-urls.redb` / `cookie.redb` | **存储文件不共用**；idmap/echo 依赖 Rust 侧 `legacy-export` JSONL 导入；短链无导入器（Rust 文档自述） |
| WebUI | 零构建前端（`webui/dist`）+ cookie.db（bbolt），本次新增 CSRF/限流/审计/会话撤销 | webui 路由子集 + `cookie.redb` | 本次新增的安全语义（CSRF 头、限流、审计）**Rust 侧未实现**，不虚报对齐 |

## 3. 配置 Schema V2 差异（未解决，必须明示）

- Go 主线在 Release017 引入配置 schema v2（18 个旧键 → 全小写下划线，启动自动迁移，映射表冻结于 `internal/infrastructure/config/migrator.go` 的 `v2KeyRenames`，样本见 `protocol/testdata/config_schema_v2.json`）。
- **Rust 分支当前不识别 v2 键名**（`release_log/CHANGELOG_v017.md` 已明确警示：读新配置会静默丢弃改名后的键值，兼容窗口内勿将 v2 配置交给 Rust 分支）。
- 建议（给 Rust 分支后续工作）：接入 `config_schema_v2.json` 样本，实现同映射的读取兼容或启动迁移，并加 Rust 侧合同测试；在此之前对外文档保持「不兼容」标注。

## 4. 本次 Go 改动对跨语言契约的影响

- 未修改任何 OneBot 线协议字段、CQ 语法、回执结构或错误码表（`protocol/testdata` 全部通过）。
- 新增/变化仅在 Go 进程内部与 WebUI 管理面：WS 心跳 `stat` 数值改为真实统计（键名与类型不变）；`/readyz` 语义独立；WebUI 管理 API 增加 CSRF 头要求与 `/api/logout`、`/api/sessions/revoke-all`、`/api/{uin}/audit`、`POST /api/{uin}/sessions/{id}/reconnect` 新端点。Rust 侧 WebUI 若需一致，需按其分支规则另行实现。
- 存储格式：`idmap` 的写路径优化（已存在映射走只读事务）**不改变** bbolt 文件格式与键布局，Rust 导入器不受影响。

## 5. 未验证项（如实记录）

- `cargo fmt --check`、`cargo clippy`、`cargo test --workspace`、`cargo build --release`：**本机未安装 Rust 工具链（`cargo`/`rustup` 不在 PATH）且内存不足，未执行**；Rust 分支代码本次未改动。
- Rust 侧对 `protocol/testdata/*.json` 的消费与通过情况：**未接入、未测试**。
- Go↔Rust 真实流量抓包对照（同输入同输出逐字节）：未做；由本仓库的双侧 parity 报告与共享样本逐步收敛。
