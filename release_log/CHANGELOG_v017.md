# Changelog — Release017

> 自 Release016 以来的所有变更。

---

## ✨ 新功能 / 变更

### 消息台持久会话历史：收发记录 + history 端点（2026-12-27）

消息台不再「只发不收」：为每个联系人持久记录收发文本消息（bbolt，重启不丢），新增只读查询端点供前端 5s 轮询渲染对话流。

- **修改**：新增 `webui/message_history.go`（bbolt 文件 `message_history.db`，路径经 `dblocation.Resolve`；bucket `messages` 按 `target_type:target` 存 JSON 环、每联系人保留最近 200 条；记录 `{id,ts(ms),direction:"in"|"out",content,target_type,target}`，`target` 统一真实 OpenID；`InitializeMessageHistoryDB`/`CloseMessageHistoryDB`、`RecordInboundMessage`/`RecordOutboundMessage`、`HandleMessageHistory`）；`webui/messages.go` 发送成功后记一条 `out`（写历史失败只记日志不影响发送结果）；`webui/api.go` 新增 `GET /webui/api/{uin}/messages/history?target_type=&target=&limit=` 路由；`Processor/inbound_bridge.go` 新增 `recordInboundHistory` 只读旁路（异步落库、失败仅日志、不阻塞转发），`ProcessC2CMessage`/`ProcessGroupMessage`/`ProcessGroupNormalMessage` 三处 c2c/group 文本消息入口在文本就绪后调用记 `in`；`main.go` 启动时初始化/关闭会话历史库；`dblocation` 注册表登记 `message_history.db`（并同步 dblocation 迁移测试种子）
- **端点契约**：200 `{"code":0,"message":"ok","data":{"items":[...],"total":N}}`，`items` 为最近 `limit` 条（默认 100、上限 200，>200 静默 clamp，ts 升序旧→新），`total` 为该联系人环内总条数（≤200）；400 `{"code":400,"message":...}`（`target_type` 非法 / `target` 为空 / `limit` 解析失败或 <1）；503 `{"code":503,"message":"message history store unavailable"}`（库未初始化）；`target` 支持 OpenID 或纯数字虚拟 ID（`idmap.RetrieveRowByIDv2` 反查，与 `POST messages` 同口径）；cookie 鉴权沿用既有中间件
- **影响**：会话历史仅记录 webui 发送成功的出站消息与入站 c2c/group 文本消息（OneBot 入站 `messageText` 原样落库，CQ 码/图片不额外解析）；入站旁路为 goroutine 异步写，不改变既有入站转发与出站行为；`custom_db_enabled` 开启时 `message_history.db` 与 idmap 族一同迁移到 `custom_db_path`；前端实时性靠 5s 轮询该端点（无需 WS）
- **文档**：`AGENTS.md` WebUI REST 端点形状与 dblocation 目录说明、`docs/本版新增功能.md`「Web 控制台」新增小节 + custom_db 注册表清单、`readme.md` / `template/config_template.go` 的 `custom_db` 注释同步
- **测试**：新增 `webui/message_history_test.go`（写/读/字段形状/持久重开/联系人隔离、环 200 裁剪 + limit 默认 100 / clamp 200 / total、400 全分支 + 库未初始化 503、虚拟 ID 反查、CombinedMiddleware 鉴权 401/200）；`go build ./...`、`go build -tags=small ./...`、`go vet ./...`、`go test ./webui/ ./Processor/ -count=1`、`go test ./... -count=1` 全部通过

### ⚠️ oss_type=7 改判 QQ 官方图床，ChatGLM 图床整体移除（2026-12-27）

原 `oss_type=7` 的 ChatGLM 图床（含其短签名外链自取转传链）整体下线，7 号位改判「QQ 官方图床」，编号不挪不保留；`chatglm` 配置键与 `GetImageHostingChatGLM` 一并删除（旧配置残留键按非严格 yaml 静默忽略）。

- **修改**：`config/config.go` 删除 `OssTypeChatGLM`，新增 `OssTypeQQOfficial = 7`，`GetOssTypeName(7)` 返回 `qq_official`（无 `chatglm`）；删除 `GetImageHostingChatGLM`；`structs/structs.go` 删除 `ChatGLM ImageHostingSimple` 字段
- **修改**：`imagehosting` 删除 `chatglm.go`、`selffetch.go`（短签名外链自取/直链解析/SSRF 回调）及其测试；新增 `qq_official.go` provider：由 `main.go` 在 `appRuntime.SetApi` 后注入 `handlers.UploadQQOfficialImage`（复用既有素材管理链 prepare→PUT→complete，返回 `qqbot-media://` 引用，不新造官方 HTTP 调用），未注入时直接报错，不叠加通用 1s/2s 重试（素材链自带配额重试）
- **修改**：`handlers/media_asset.go` 的 `ossTypeShortLivedImage` 改为 `ossTypeQQOfficialImage`（判定 `oss_type == OssTypeQQOfficial`），导出 `UploadQQOfficialImage`；删除短签名外链升级/直链解析分支；`handlers/shortlived_image.go`、`handlers/message_parser.go` 与 `handlers/send_group_msg.go` 中自取转传消费点全部移除；`images/upload_api.go` 删除短签名外链解析与 `isPrivateOrLoopbackURL`，`oss_type=7` 走 `qq_official` provider，失败回退本地公网 URL 链
- **影响**：旧 `oss_type: 7` 配置启动后语义从 ChatGLM 变为 QQ 官方图床（Markdown/keyboard 本地图片产出 `qqbot-media://`，素材链失败或其余需公网 URL 的路径回退本地上传）；`qqbot-media://` 仅适用于 Markdown/keyboard，卡片 `pic_url`、`/uploadpic` 等路径拿到的引用以实际平台兼容为准；旧 `chatglm:` 配置段不再生效
- **文档**：`template/config_template.go`、`readme.md`、`imagehosting/README.md` 的 oss_type 注释与配置示例同步（7=QQ官方，无 ChatGLM）
- **测试**：`config/config_test.go` 新增名称映射用例（7→`qq_official`、无 `chatglm`）；`imagehosting/qq_official_test.go` 覆盖注入委托与未注入报错；`images/upload_api_stable_test.go` 改为 QQ官方 provider 名/回退本地上传用例；`handlers/media_asset_test.go` 适配 `ossTypeQQOfficialImage` 并删除短签名自取用例；全仓 `go vet` / `go test ./...` 通过（含 `-tags=small` 构建）

### WebUI R2：数据浏览/发送消息/监控历史序列/启动顺序重排/auto_open_webui（2026-12-27）

WebUI 后端新增 idmap/echo/botstats 三个只读数据端点与纯文本发送消息端点，`/api/status` 追加监控历史序列与真实计数器；webui/HTTP 服务、监控采样器、auto_open 与控制台横幅（字符图+控制台地址）整体前移至 token/QQ 连接与反向 WS dial 之前（首屏保障：首跑无连接器/坏 token 时用户先看到 GUI 地址而非重试/报错日志；横幅仅打印一次）；dial 重试仍不阻塞 webui；监控改 5s 后台采样环形缓冲；新增 `auto_open_webui` 配置项（默认 false）。

- **修改**：新增 `webui/data.go`（三数据端点 + 分页契约：page 从 1 起、size 默认 50 上限 200、400/clamp/超范围语义）、`webui/messages.go`（POST messages：c2c/group、虚拟 ID 自动反查、400/502/503 统一错误体、成功/失败各一行操作日志）、`webui/monitor.go`（5s×60 条环形缓冲 + `/api/status` 附加字段装配，双 build tag 共用）、`openbrowser.go`（自动打开浏览器：就绪轮询 200ms×5s deadline + 平台命令，Windows 先 rundll32 失败回退 `cmd /c start "" <url>`，失败日志含具体错误与所用命令）；`main.go` auto_open 门控通过记「将自动打开浏览器」、被拦下记原因日志（frp_port!=0 / disable_webui），仅在启动时判定修改需重启；`webui/monitor_real.go` 新增 `StartMonitorSampler`（启动立即首采 + 5s ticker，单次 panic 不杀死采样）与 `handleSysInfo` 追加 `history`/`counters`/`uptime_seconds`/`last_message_time`（既有字段形状一字不改），`webui/monitor_stub.go`（small：采样器空实现 + `history:[]` + 真值计数器）；`webui/api.go` 加 4 路由（messages 的 apiV2 改经 getter 按请求懒读——引擎注册先于 apiv2 创建，零新增注入 API）；`main.go` 启动序列重排（dial 块抽 `dialReverseWs` 后移、webui/HTTP 服务与横幅前移至 token/QQ 连接之前、`runtimeState` RWMutex 守护 apiv1/apiv2/wsClients/processor 且 apiv1/apiv2 创建成功后经 `SetApi` 发布、早期 processor 先入、正向 WS 路由改按请求动态 wrapper、会话 provider 注入前移、关闭路径读 runtime 快照）；`httpapi/httpapi.go` 与 `server/uploadpic.go` 的 api/apiV2 形参改经 getter 按请求懒读；新增 `echo/webui_snapshot.go`（`ListEchoCategory` 5 类别只读快照 + key 升序稳定分页）；`mylog/errlog.go` 接线 `IncrementErrorCount`（此前全仓零调用点，`/api/status` 错误计数恒假 0）；`structs`/`config`/`template` 增 `auto_open_webui`（默认 false，键名符合 v2 规范无需迁移条目）；`template/config_template.go` 修正 `launch_reconnect_times` 注释（启动连接不再阻塞 webui）
- **影响**：webui 可达与浏览器自动打开（`auto_open_webui` 开启时）发生在 token/QQ 连接与反向 WS dial 之前（首跑/坏 token 用户先见 GUI 地址；token 校验失败进程仍会退出，只是 GUI 先短暂可见），会话在 dial 完成后渐现（dial 期间会话页空态）；启动窗口期（apiv1/apiv2 发布前）webui messages 回 503 `api not available`，正向 HTTP/WS 与上传端点按既有未配置语义拿 nil apiv1/apiv2（正向 WS 窗口期接入的连接重连后归位）；`/api/status` 响应追加 4 字段（既有消费方不受影响）；错误计数口径 = 经 `ErrLogToFile` 路由的错误（现有调用点均在 handlers 发送失败路径 `save_error` 门控内），非进程全部错误；echo 数据全部为内存缓存重启清空、botstats 日计数惰性重置（UI 文案须写明）；发送端点无限速/无审计（cookie 持有者=管理员，单实例风险接受）；`small` 构建 `history` 恒 `[]`；正向 WS 在 dial 窗口期按早期 processor 服务，dial 完成更替 processor 后窗口期接入的正向客户端会话展示会脱管（socket 不断开，重连后归位）
- **测试**：新增 `webui/data_test.go`、`webui/messages_test.go`、`webui/monitor_test.go`、`echo/webui_snapshot_test.go`；`go build ./...`、`go vet ./...`、`go test ./... -count=1`（含 `-tags=small` 构建）全部通过；虚拟 ID 解析成功路径与真实发送归 tester 冒烟/维护者真机联调

### WebUI 重写（后端）：设备/会话端点、死路由清理、错误码对齐官方（2026-12-27）

WebUI 后端新增 devices/sessions 只读端点与会话断开能力，删除旧前端遗留的三条死/假路由；错误码表同步官方 20261225 变更；前端转零构建（vendored Vue3 ESM 直接入库 `webui/dist/`，`frontend/` Quasar 工程移除，CI 摘除 npm 步骤）。

- **修改**：新增 `webui/sessions.go`（`SessionView`/`SessionProvider`/`SetSessionProvider` + `HandleDevicesRequest`/`HandleSessionsRequest`/`HandleSessionDelete` + `writeJSONError` 统一新端点错误体 `{"code","message"}`）；`webui/api.go` 新增 `GET /webui/api/{uin}/devices`、`GET /webui/api/{uin}/sessions`、`DELETE /webui/api/{uin}/sessions/{id}` 三路由，删除 `PUT /api/{uin}`（回显）、`POST /api/{uin}/api?name=*`（恒 400）、`GET /api/{uin}/process/status`（硬编码假数据）三条死/假路由，`getContentType` 补 `.svg`/`.woff2`/`.json`/`.ico`；`wsclient/ws.go` 新增只读 `SessionView()`（会话 id = `rws-` + sha256(urlStr) 前 16 hex，端点经 `redactToken` 脱敏）；`main.go` 注入会话 provider（反向 `wsClients` + 正向 `p.WsServerClients`）；`handlers/qq_error_codes.go` 同步官方 changelog 20261225（新增 `40034122`/`40034142`/`40111003`，`40064010` 描述对齐官方措辞）；`.github/workflows/cross_compile.yml` 摘除 setup-node/npm ci/npm run build
- **影响**：反向 WS 会话经 `DELETE` 断开后不会自动重连（closed 守卫），需重启进程恢复——session 页确认对话框须写明此语义；既有端点错误体保持 `{"error"}` 形状不变；`DELETE /api/{uin}/process`（os.Exit）保留但新 UI 不暴露；正向 HTTP API 无会话实体、不枚举；空凭据（`server_user_name`/`server_user_password` 为空）默认可登录面板的风险仅记录未修；`.gitignore` 已同 PR 改为 `webui/dist` 全量入库，CI 摘除 npm 步骤的前提成立；网页保存与 v2 迁移会规范化 YAML 版式（空行/对齐/行内转块式，值与注释内容保留）
- **测试**：`go build ./...`、`go vet ./...`、`go test ./... -count=1` 全部通过（含 handlers/webui/wsclient/Processor）

### WebUI 前端零构建重写与配置美观、启动体验（2026-12-27）

前端转零构建并全页重写，配置模板/迁移美化，本地控制台地址与双击/旧壳启动体验修复。

- **修改**：`frontend/` Quasar 工程移除，`webui/dist/` 零构建入库（vendored Vue 3.5.48 + js-yaml 4.1.0，版本/sha256 记 `vendor/README.md`，go build 不碰 npm）；登录/状态/配置/日志/监控/设备/会话 7 页重写，配置页加「图形/源码」切换（图形表单限定 `settings:` 子树行级合并，保留块外注释与未知键）；主题改亮/暗两态、初始跟随系统；boot 先 `await loadUin()` 再放行路由修保护页骨架竞态；清理死图标；`template/config_template.go` 美化（`key: value` 单空格、注释对齐、一句话注释）；迁移改 `marshalNode` 规范化回写 + 白名单语义 diff 门；`config.ComposeWebUIURL` 本地主机固定 `127.0.0.1`（不再误用 `server_dir` 占位）；`sys/re.go` 双击改 chdir 到 exe 目录后正常启动（删弹窗/bat 生成死代码）；`build.ps1` 顶部守卫 PS<7 自动转发 pwsh7（bat/cmd 兼容、只建议不自动安装、免提权）
- **影响**：dist gzip≈117KB（≤200KB 预算）；双击不再弹「请勿双击」警告；本地控制台横幅地址可直接打开；图形配置编辑静默失效/根级垃圾键缺陷已修；正向 `WsServerClients` 改加锁注册表+快照遍历（修数据竞争）
- **测试**：`go build`/`go vet`/`go test ./...` 全绿；浏览器冒烟（登录/配置/日志/设备/会话、≥5 次新鲜加载无骨架卡死、图形配置注释保留、主题两态）；`Add/Remove/WsServerClientsSnapshot` 并发压力无 panic（`-race` 待 Linux CI，本机无 gcc）

### ⚠️ 破坏性变化：配置文件 schema v2——键名规范化与启动自动迁移（2026-12-26）

`config.yml` schema 升至版本 2：非下划线命名的旧键改为全小写下划线规范名（纯键名规范化，结构不变、不扁平化）；启动时自动原地迁移，任一步失败进程退出。

- **修改**：`internal/infrastructure/config/migrator.go` 新增 v1→v2 迁移器（`yaml.Node` 结构化改名，递归覆盖 `visual_prefixs` 等嵌套结构 + 根 `version: 2`，映射表 `v2KeyRenames` 冻结）与 `MigrateFile(path)` 入口（版本链 0→1→2；版本 ≥2 幂等跳过；原文件备份为同目录 `config.yml.v1.bak`——固定名、已存在则覆盖、权限 0600；临时文件 + rename 原子写）；`main.go` 在旧链 `LoadConfig` 与新链 `Bootstrap` 之前挂钩，失败 `log.Fatalf` 退出；`CurrentSchemaVersion` 1→2；`BuildSnapshot` 与保存管线改走链式 `MigrateTree`；`structs.Settings` / `VisualPrefixConfig` yaml 标签、`template/config_template.go`（含 `version: 2`）、webui 配置保存接口同步换新名
- **影响**：用户现有 `config.yml` 首次以新版本启动时被原地重写，原文件保留在 `config.yml.v1.bak`——**降级回旧版本必须先恢复备份**（旧程序读到新键名会静默丢值）；网页控制台保存改为 解析 → 迁移 → Validate 校验 → 原子写，版本不匹配 / 内容损坏 / 校验失败回 400 且不写盘，保存不再自动重启进程（热重载接管）；**Rust 重写分支暂不识别 v2 键名**（读新配置会静默丢改名键的值），兼容窗口内勿将 v2 配置交给重写分支
- **键名映射表**（18 项，冻结于 `v2KeyRenames`；`t_audit` / `b_audit` / `a_audit` / `uploadpicv2_b64` 等本已是小写下划线命名，不在表内）：

| 旧键 | 新键 |
|--------|--------|
| `record_sampleRate` | `record_sample_rate` |
| `record_bitRate` | `record_bit_rate` |
| `No_White_Response` | `no_white_response` |
| `AMsgRetryAsPMsg_Count` | `a_msg_retry_as_p_msg_count` |
| `enableChangeWord` | `enable_change_word` |
| `defaultChangeWord` | `default_change_word` |
| `t_COS_BUCKETNAME` | `t_cos_bucket_name` |
| `t_COS_REGION` | `t_cos_region` |
| `t_COS_SECRETID` | `t_cos_secret_id` |
| `t_COS_SECRETKEY` | `t_cos_secret_key` |
| `b_BOS_BUCKETNAME` | `b_bos_bucket_name` |
| `b_BCE_AK` | `b_bce_ak` |
| `b_BCE_SK` | `b_bce_sk` |
| `a_OSS_EndPoint` | `a_oss_endpoint` |
| `a_OSS_BucketName` | `a_oss_bucket_name` |
| `a_OSS_AccessKeyId` | `a_oss_access_key_id` |
| `a_OSS_AccessKeySecret` | `a_oss_access_key_secret` |
| `whiteList` | `white_list` |

- **文档**：`readme.md`（配置示例 + 迁移说明）、`docs/cq码/标准CQ码/标准cq码-cq-record.md`、`docs/cq码/标准CQ码/标准cq码-cq-text.md`、`docs/排障-主动消息-40034105.md`、`docs/本版新增功能.md`、`imagehosting/README.md`、`AGENTS.md` 键名同步
- **测试**：`internal/infrastructure/config` 新增迁移集成（旧形状 → 新配置 + 备份并存 + 逐字段等价 + 幂等）、版本语义（≥2 跳过 / =0 走链 / 高于当前跳过 / 损坏报错）、备份覆盖语义、保存接口往返与拒绝用例

### 群聊主动消息 40034105 失败自动诊断（2026-12-11）

群聊主动消息（`send_group_msg` 不带 `msg_id` / `event_id`）失败返回 `40034105` 时，自动补查机器人群内状态并输出一行诊断日志，便于区分「群主未打开主动消息开关」与「平台侧问题」：

- **修改**：新增 `handlers/group_proactive_diagnose.go`；`handlers/message_parser.go` 的 `SendResponse` / `SendResponseSB` 在函数入口以 goroutine 触发诊断（不阻塞回执）。诊断仅对 `40034105` 生效，虚拟群号自动经 `idmap.RetrieveRowByIDv2` 反查 Group OpenID，`BotInGroupState` 查询超时 3 秒
- **影响**：日志固定前缀 `[40034105]`，输出 `allow_proactive_msg` / `member_role` / `recv_msg_setting`；查询失败时输出 `bot_state 查询失败: <err>`；同一群 10 秒内重复失败只诊断一次；其他错误码与成功路径行为不变
- **测试**：`handlers/group_proactive_diagnose_test.go` 覆盖 40034105 / 22009 / 40034100 / nil 的错误码识别（含 botgo 真实错误形态 `code:400, text` 内含 40034105）、`shouldDiagnose` 的 10 秒 TTL 去重，以及开关关闭、开启、查询失败三态诊断文案

### ⚠️ 破坏性变化：`set_group_kick` / `[CQ:set_group,action=kick]` 的 `add_blacklist` 参数移除（2026-12-25）

官方现行踢人请求体仅 `member_openids`（≤20），无 `add_to_member_blacklist` 字段，本仓库同步移除该参数：

- **修改**：`callapi/callapi.go` 的 `Params.AddBlacklist` 字段移除；`handlers/set_group_kick.go` 不再传参与处理对应响应字段；CQ 路径（`[CQ:set_group,action=kick]`）与 API 直连路径（`set_group_kick`）传入 `add_blacklist` 均 warn 忽略（API 路径本次补同款 warn）；响应不再含 `add_to_member_blacklist_fail_openids`
- **影响**：「移出并拉黑」改为先 kick 再 `blacklist_add`（或 `/set_group_member_blacklist` 接口）；入群审批拉黑（`add_request` 的 `add_to_member_blacklist`）与 `member_blacklist` 接口本身未动；移除参数后官方行为待联调确认
- **文档**：`docs/本版新增功能.md`、`docs/cq码/扩展CQ码/扩展cq码-cq-set_group.md` 同步标注移除

### 群消息推送事件迁移：`GROUP_MSG_RECEIVE` / `GROUP_MSG_REJECT` 合并为 `GROUP_BOT_RECV_SCOPE_CHANGE`（P0，2026-12-25）

官方 2026-12-18 下线 `GROUP_MSG_RECEIVE` / `GROUP_MSG_REJECT`，合并为 `GROUP_BOT_RECV_SCOPE_CHANGE`：payload 增 `bot_openid` 与 `recv_msg_setting` / `previous_recv_msg_setting`（三态 `all` / `only_mention` / `mention_and_context`，方向由前后值表达）：

- **修改**：全链实现——`botgo/event/event.go` 事件常量 + intent 映射 → `botgo/dto`（`GroupBotRecvScopeChangeEvent`）→ `botgo/event/register.go` handler 类型与分发 → `Processor/ProcessGroupBotRecvScopeChange.go`（新增，存储 event_id + 观测日志）→ `main.go` 注册（`GroupBotRecvScopeChangeHandler`，经 `text_intent` 开关）
- **影响**：旧 `GroupMsgReceiveHandler` / `GroupMsgRejectHandler` 保留为兼容回退 + 观测日志（官方实际停推日未公布）；config 零新增字段（复用旧三字段语义，老 `config.yml` 零改动可跑）；新旧事件真实投递与双推观测待联调确认
- **测试**：`Processor/zzzzz_recv_scope_change_test.go`、`botgo/dto/websocket_event_new_group_events_test.go`

### 3 个新群事件（最小实现，2026-12-25）

`GROUP_BOT_PROACTIVE_MSG_CHANGE` / `GROUP_MEMBER_ROLE_CHANGE` / `GROUP_BOT_PERMISSION_CHANGE`（官方 2026-12-11 新增）：

- **修改**：`botgo/dto` 事件结构；`botgo/event/register.go` 三个 handler 类型与分发；`Processor/ProcessGroupBotProactiveMsgChange.go` / `ProcessGroupMemberRoleChange.go` / `ProcessGroupBotPermissionChange.go`（新增，解析 + 观测日志）；`main.go` 三个 handler 注册
- **影响**：最小实现——无 OneBot 形态不新造事件；需在 `text_intent` 手动开启；`template/config_template.go` 注释更新 4 个新 handler 名（`GroupBotRecvScopeChangeHandler` / `GroupBotProactiveMsgChangeHandler` / `GroupMemberRoleChangeHandler` / `GroupBotPermissionChangeHandler`）

### dto 补齐：群信息 / 机器人状态 / 好友添加 / mentions（P1，2026-12-25）

- **修改**：`GroupInfo` 增 `owner_openid` / `owner_union_openid`（`get_group_info` 响应暴露 +2 字段，`handlers/get_group_info.go`）；`BotInGroupState` 增 `admin_permissions`（`get_group_bot_state` 响应 +1 字段，固定 3 项 `remove_member` / `recall_others_message` / `at_all_members` 含群主授权状态，`handlers/get_group_bot_state.go`）；`FRIEND_ADD` 增 `short_code`（dto 已解析、应用端未上报——后续任务）；`mentions` 迁移为 `GroupMentionsUser` 值类型（8 字段：`id` / `username` / `bot` / `member_openid` / `member_role` / `is_you` / `scope` / `member_nickname`）
- **文件**：`botgo/dto/group.go`、`botgo/dto/group_member.go`、`botgo/dto/message.go`、`botgo/dto/message_create.go`、`botgo/dto/websocket_event.go`

### 群公告接口：`get_group_announces`（2026-12-25）

- **修改**：fork 新增 `GetGroupAnnounces`（官方 `GET /v2/groups/{group_openid}/announces`，30QPS，`cursor` / `limit` 默认 10 上限 50，错误码 `11253` 仅白名单；`botgo/openapi/v2/group.go` + v1 stub `botgo/openapi/v1/group.go` / `botgo/openapi/iface.go`）；OneBot 新 action `get_group_announces`（`handlers/get_group_announces.go`：`group_id` 必选，响应 `announces[]` + `next_cursor`，nil 统一转成 `[]`）
- **影响**：`GroupAnnouncement` 8 字段——`content` / `publish_time`（RFC3339）/ `pinned` / `publisher_openid` / `publisher_name` / `read_count` / `images` / `type`（`announcement` 公告 / `instruction` 入群须知，入群须知仅首页返回且排在最前）；官方响应结构与 cursor 格式待联调确认
- **文档**：新增 `docs/api/扩展api/扩展api-get_group_announces.md`

### `send_private_msg` 新可选参数 `suggest_prompt`（2026-12-25）

- **修改**：字符串数组参数（`callapi/callapi.go` `Params.SuggestPrompts`，wire 名 `suggest_prompt` 单数，经官方核验）；校验 ≤3 条、每条 ≤20 Unicode 码点、非空白，违规回 `retcode:1400` 回执（`handlers/send_private_msg.go` 的 `mapSuggestPrompts`）；适用文本 / Markdown / 流式路径；流式仅终片（`InputState=20`）携带且不再发 10（官方说法「仅 20 可携带」）；新链经 `internal/application/outbound/command.go` 的 `OutboundMessage.SuggestPrompts` 透传至 `adapter/qq/sender.go` → `SendFoundItemsPrivate`；`send_private_msg_wakeup` 路径不携带（范围外，Minor-1 清理后钉死）；文本 + `[CQ:card]` 转 `MsgType=8` 时不附（防官方 `40061001` 拒整条）
- **影响**：流式 20 片形态待联调抓包确认；新链端到端真实建议下发待联调确认；官方说法「20 汉字」vs 仓库实现 Unicode 码点差异待联调确认
- **测试**：`handlers/phase2_suggest_prompt_test.go`、`handlers/phase2_suggest_prompt_newchain_test.go`、`handlers/send_stream_finish_test.go`

### `[CQ:at,qq=all]` @全体渲染（官方 2026-12-11 新增，2026-12-25 接入）

- **修改**：`handlers/message_parser.go` 的 `cqAtAllRe` 将群聊出站（CQ 文本 + Markdown 全路径）渲染为 `<qqbot-at-everyone />`；C2C 路径剥离不产出（官方仅群聊场景有效）
- **影响**：QQ 侧约束（发送者需群管理员、每群每天 1 次）仓库不校验；真实渲染与限额待联调确认
- **测试**：`handlers/phase2_at_all_test.go`

### 单聊图文卡片（`msg_type=8`）支持（官方 2026-10-28，2026-12-25 接入）

- **修改**：`send_private_msg` / `send_private_msg_wakeup` 支持 `msg_type=8` 图文卡片，`[CQ:card]` 内联转换、纯卡片、wakeup 卡三路（`send_private_msg_wakeup` 原「丢弃 + warn」现支持）；`tuwen` 字段 `title`（1-50）/ `description`（1-200）/ `url`、`pic_url`（https，≤1024）经官方文档核验与群聊逐字段一致
- **影响**：卡片 `title` / `desc` 长度仓库不校验（与群聊既有标准一致，官方报错经回执可见）
- **测试**：`handlers/phase2_c2c_card_test.go`

### ⚠️ 破坏性变化：`arch_mode` 三模式开关删除，消息链路一律走新链（2026-12-26）

`arch_mode`（`legacy|shadow|new`）三模式开关删除，消息链路一律走 `internal/` + `adapter/` 新链：

- **修改**：`structs/structs.go` 的 `ArchMode` 字段与 `template/config_template.go` 的 `arch_mode` 配置行删除；`config.GetArchMode()` 与非法值警告去重状态移除；六个衔接处（出站/入站/action/state/config/media 桥）不再做模式判断与 legacy 回退；影子对比日志（出站 diff/入站标记/action dry-run）与 `ShadowDryRun`/`dryRun` 机制整段移除；`main.go` bootstrap 失败改为记录错误日志后退出进程（不再降级 legacy 语义）
- **影响**：旧 `config.yml` 含 `arch_mode` 行按非严格 yaml 正常解析、静默忽略；`shadow` 模式不可用；legacy 业务实现代码保留未删（不可达代码），待专项清理
- **测试**：`config/config_test.go` 新增旧配置含 `arch_mode` 行正常解析断言；各衔接处/parity 测试去模式注入并按一律新链改写；`go build ./...`、`go vet ./...`、`go test ./...` 通过

---

## 🐛 修复

### 主动消息频控日志的过期说法修正（2026-12-11）

`lazymessage_id` 模式的主动消息日志仍写「群聊每月 4 次机会」，与 QQ 官方现行频控不符：

- **修改**：`handlers/send_group_msg.go` 日志改为「群聊主动消息频控:认证60qpm/未认证30qpm、单群20qpm、1000条/群/天(官方现行口径)」（官方《消息收发概述》）
- **影响**：仅日志文案，发送行为不变
- **测试**：旧频控文案在代码与模板中 0 命中（rg 实测）；`go build ./...`、`go vet ./...`、`go test ./handlers/` 通过

### 撤回幂等：`40064009` / `40064010` 由失败变成功（2026-12-25）

- **修改**：`delete_msg` / `delete_group_msg` 撤回被他人已撤回（`40064009`）或已被本机器人撤回（`40064010`）的消息时，按幂等成功处理回 `retcode:0` 回执（原失败）；`handlers/qq_error_codes.go` 错误码表补两码释义（关联既有码 `40064004` 超时限 / `40062003` 无权限 / `50065001` 系统失败）
- **文件**：`handlers/delete_msg.go`、`handlers/delete_group_msg.go`、`handlers/qq_error_codes.go`（`isRetractIdempotentSuccess` 判断）
- **测试**：`handlers/phase2_retract_idempotent_test.go`；HTTP 200 时撤回业务码进响应体确认待联调确认

### 清理波修复：keyboard 深链守卫、-tidy 先迁移、配置路径单一真源、新链 watcher 双监听（2026-12-27）

- **keyboard 深链守卫**：`ResolveKeyboardImages` 两回调（Label/VisitedLabel）加 scheme 透传守卫，与 markdown 守卫同款（含 `://` 且非 `file://` → 原样保留、不本地读、无噪声日志）；`docs/待办与已知缺口.md` 条目 1 收口为「两侧均已修」
- **-tidy 先迁移**：`tidyConfig` 清理前先调 `MigrateFile`（幂等、与启动同源）；`-tidy` 分支补写失败报错退出（原忽略写错误仍打成功日志）
- **配置路径单一真源**：启动解析 configPath 经 `SetConfigPath` 注入网页控制台；保存与读取同源（`handlePatchConfig` / `AccountConfigReadHandler`），删除 exe 目录写入块——「网页保存的 = 主进程读的」
- **新链 watcher 双监听**：`internal/infrastructure/config/watcher.go` 套旧链模式（文件+父目录双监听、Create 事件重挂文件监听），补 Linux rename-over 可见性缺口；合成事件单测钉过滤/重挂/debounce
- **测试**：重载分支测试补内存值断言（对调先迁移/先加载顺序必红）；`tidy_config_test.go` 钉「v1 输入 → 清理后 v2 有值」
- **验证**：`go build` / `go vet` / `go test ./... -count=1` 全退出 0；核验侧与评审侧整波复跑 pass/approve（0 critical/major）

---

## 📝 工程与文档变更

### 40034105 排障文档（2026-12-11）

- 新增 [docs/排障-主动消息-40034105.md](../docs/排障-主动消息-40034105.md)：主动消息开关位置、`get_group_bot_state` 自检、频控与权限区分、被动回复与 SSM 兜底；并在 [docs/更多文档.md](../docs/更多文档.md) 增加「排障」索引

### 工程修复：botgo 循环变量捕获 + 孤儿测试删除（2026-12-25）

- **修改**：`botgo/websocket/client/client.go:271` 循环变量捕获修复（botgo `go.mod` 声明 `go 1.21.1`，旧语义，`go vet` 红→绿）；`botgo/event/register_test.go` 孤儿测试删除（引用 fork 已移除的 `Guild` / `Message` / `Audio` 类型，HEAD 即不可编译，两评审者核验）
- **测试**：本轮新增测试约 50 用例（`handlers/` 5 个 `phase2_*` 文件 + `send_stream_finish_test.go` + `botgo/dto` intent 映射测试 + `Processor/zzzzz_recv_scope_change_test.go`）

### Phase 2 文档同步（2026-12-25）

- **修改**：`docs/本版新增功能.md`（事件表 +2 行、API 表 4 行更新/新增、`[CQ:card]` 单聊、`suggest_prompt` / `@全体` 新小节、撤回幂等、mentions 迁移、event_id 表）、`AGENTS.md`（`MsgType=8` 单聊、`card` foundItems key 说明、`[CQ:at,qq=all]` 渲染行为、私聊循环行号引用）、`docs/cq码/扩展CQ码/扩展cq码-cq-set_group.md`（`add_blacklist` 移除 7 处）
- **新增**：`docs/api/扩展api/扩展api-get_group_announces.md`（action / 参数表 / 响应字段 / 错误码 / 示例）

---

## ✅ 提交记录

```
807d12a  feat: QQ 官方 API v2 2026-11~12 更新对接（P0 事件迁移 + P1 dto 补齐 + P2 新功能）
b1d2fb6  test: 40034105 诊断测试隔离并补 bot_state 反查失败用例
8e67208  refactor: 40034105 诊断按 review 收口（身份判断/反查/去重）
148df27  chore: 新增 Issue 模板，要求设备类型与 Release 版本
af523ad  fix: 群聊主动消息 40034105 自动诊断并修正过期频控口径
```
