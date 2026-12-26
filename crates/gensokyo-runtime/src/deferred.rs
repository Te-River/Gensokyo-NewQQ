//! deferred 计划的执行：`SendRequest` → `MessageToCreate` → QQ 上游。
//!
//! `gensokyo-actions` 的 `send_*` handler 只产出计划（`data.deferred == true`），本模块负责把
//! 计划变成真实发送：[`Dispatcher`](crate::dispatcher::Dispatcher) 识别出三种握手形状——单条
//! [`SendRequest`]（[`execute`]）、SSE 直发 [`SseRequest`]（[`execute_sse`]）、逐条重发
//! [`ForwardRequest`]（[`execute_forward`]）——收件人还原成上游 OpenID、消息合成
//! [`MessageToCreate`]、再按 target 分派到
//! [`QqApi::send_group_message`](gensokyo_actions::QqApi::send_group_message) /
//! [`QqApi::send_c2c_message`](gensokyo_actions::QqApi::send_c2c_message)。
//!
//! # 支持范围
//!
//! | 段 | 落到 | 说明 |
//! |----|------|------|
//! | 文本 | `content` | 按 CQ 重新分词，`[CQ:at,qq=数字]` 走 Go `resolvePlainTextAtMentions` 的三段式：用户名缓存命中 → `@用户名 `（尾空格），未命中但 idmap 可反查 → `<@openid> `，两者都拿不到 → 整段删除；`qq` 非纯数字的 at 段（缺 `qq` / 空值 / 32 位 openid / `[CQ:at,foo]`）原样透传；`at` 后与键值两侧允许空白（`[CQ:at , qq = 1]` 照常解析）；`auto_escape = true` 时原样发送、不解析 |
//! | `[CQ:at,qq=all]` / `[CQ:at,qq=everyone]` / 字面 `<qqbot-at-everyone />` | `<qqbot-at-everyone />` | 仅群聊，且受「每群每自然日 1 次」限制，见下节「@全员」 |
//! | `markdown` | `markdown` + `msg_type=2` | 只取 `content`：模板字段（`template_id` / `custom_template_id`）已废弃，出站不构造；文本被丢弃、`card` 让位；正文里的本地图片按 `oss_type` 换引用：`7` → `qqbot-media://` 素材库，`1~3` → 内置云 OSS 对象 URL，`4~6/8~10` → 图床 CDN URL（[`resolve_markdown_images`]）；与媒体同现时先发这一条，媒体另起 `msg_type=7` 条 |
//! | `card` | `card` + `msg_type=8` | 群聊与单聊同构；`{type:"tuwen", content:{title,description,url,pic_url}}`，四字段校验见 [`compose_card`]；`pic_url` 是本地路径时先上传成公网 URL（Go `resolveCardPic`，失败保留原值）；与媒体同现时卡片先发、媒体另起 `msg_type=7` 条 |
//! | 图片 / 语音 / 视频 / 文件 | `media` + `msg_type=7` | 见下节「媒体」 |
//! | `[CQ:avatar,qq=…]` | `media` + `msg_type=7` | 按 Go 段路径 / `cqparse` 标准发真图：`qq` 经 idmap 反查 openid → `https://q.qlogo.cn/qqapp/{app_id}/{openid}/640` → 走普通图片上传链；反查失败、`qq` 非数字/未绑定、或 `app_id` 未配置时**吞段 + `warn`**，不 `1400`（[`resolve_avatars`]）；无 `qq` 的形态由协议层留字面 |
//! | `[CQ:reply]` | `msg_id` | 虚拟号先经 idmap / echo 还原成真实消息 ID；**还原失败或归属会话与本次目标不一致时丢弃 `message_reference` 继续发**（只 WARN，Go `applyGroupReply` / `applyPrivateReply` 同标准） |
//! | `keyboard` | `keyboard` | markdown 内嵌键盘优先、独立 `[CQ:keyboard]` 兜底，与 text / markdown / card 同发，不改变 `msg_type`（Go `applyGroupMarkdownKeyboard` 标准）；`data` 必须是 JSON 对象，否则 `1400`；`specify_user_ids` 的数字虚拟号先转真实 OpenID（群聊 / C2C 一致，Go `ResolveKeyboardVirtualIDs`），`content.rows` / `keyboard.content.rows` / `keyboard.rows` / 顶层 `rows` 四种形态都覆盖；C2C 目标额外把 `permission.type` 统一转成 2、`__USER_ID__` 换成对方 OpenID（[`compose_keyboard`]） |
//! | `input_notify` | `input_notify` + `msg_type=6` | 仅单聊；与正文 / 媒体同条时**先发通知再发正文**（Go `send_private_msg.go:473-477` 的双发标准），回执取后发的正文条 |
//! | `stream` | `stream` + `msg_type=2` | 仅单聊；正文进 `markdown.content`，`stream.state` 取 1（start / mid）/ 10（finish），见 [`compose_stream`]；群聊目标**静默忽略**该码、正文照发（Go 群链没有 stream 消费者，见 [`resolve_group_stream`]）；未知阶段（`type` 缺省 / 非 start、mid、finish）与 `mid` / `finish` 缺 `stream_msg_id` 都是 WARN + 跳过（回执 `message_id 0`，Go `send_private_msg.go:124-175` 的 switch 无命中 / `:141-142`、`:159-160` 只打日志不发） |
//! | `[CQ:group_info]` | 正文原地展开 | 默认链 `arch_mode=new` 的 `field` 四枚举 `name` / `memo` / `member_count` / `all` 换成值；`group_id` 缺省回退当前群，反查 / 取数失败替换 `fallback`（默认空串），无效 `field` 保留原文（[`resolve_group_info`]，Go `handlers/cqparse/handlers_groupinfo.go`） |
//! | `music` / `qqmusic` | `markdown` + `keyboard` + `msg_type=2` | 取第一首：查 QQ 音乐歌曲详情（Go `FetchSongDetail`，走媒体下载 seam）→ 原生 markdown（封面 `T002R180x180M000{album_mid}.jpg` + 曲名 / 歌手）→ 键盘「立刻播放 / 我也要点歌」（第二个按钮的 `data` 是 `music_prefix` + 空格）；查询失败降级成分享文案并 `warn`（Go 直接丢整条消息） |
//! | `unknown` / `unknown_image` / `unknown_record` | 不支持 | `1400`（请求侧段类型），不静默丢 |
//! | `[CQ:member]` / `[CQ:set_group]` / `[CQ:remove]` | 管理动作（[`crate::cq_admin`]，P83） | `depth == 0` 时在判空之前执行：群聊全量（私聊 member / set_group 留字面、remove 走 C2C 撤回）；L1 解析期缺陷（已知 action 缺参 / `remove` 缺参 / `member`）在协议层就已吞码，正文为此变空时按纯动作消息回执；`cq_admin_actions=off` 整条 `1400`；L2 失败 `1400` / `1500`；纯动作消息执行后回 `EMPTY_MESSAGE_ID` |
//! | `active` / `wakeup` | 主动推送标记 | `send_private_msg_wakeup` 的
//!   召回语义由 [`SendRequest::wakeup`] 承载，[`execute`] 置 `is_wakeup` 并强制不带回复 ID；
//!   `[CQ:active]` 清 `msg_id` / `event_id` 后由 `[CQ:reply]` 后写覆盖（`params.message_id`
//!   那份在规划阶段丢弃），`msg_id` / `event_id` 二选一（见下节「被动回复身份」）；SSM
//!   （`code:22009` 入队补发）见下节「SSM 补发」 |
//!
//! ## 消息体拆分与优先级
//!
//! `msg_type` 只能取一个值，因此 markdown / card / rich media 互为排他：同时出现时按
//! markdown > card > media 取更高优先级的那个，**其余媒体各起一条**发送
//! （Go `handlers/send_group_msg.go:606-613` 先发 markdown 条、`:742-783` 卡片条、
//! `:787-802` 再把每个媒体段各发一条）：首条 `msg_type=2` / `8`（正文走 `markdown.content`
//! 或卡片，`content` 留空），随后每个媒体段一条 `msg_type=7`（单条消息仍只有一个 `media`
//! 槽）。纯多段媒体（无 markdown、无卡片）同样一段一条，首条带走正文 / 键盘。markdown 与
//! card 同现时 card 不参与校验（避免一张坏卡片拦住合法的 markdown），与 Go 的「markdown
//! 胜 card」一致。
//!
//! `keyboard` 是加性字段，不参与上面的优先级：文本 / markdown / card 谁胜出都照样挂上去；
//! 单聊目标的键盘挂载前还要按官方 C2C 标准统一转成（`permission.type` 非 2 → 2、`__USER_ID__`
//! → 对方 OpenID，见 [`compose_keyboard`]），群聊原样透传插件配置；
//! 拆条时只挂在首条，后续媒体条不带（Go 只在 markdown 那轮挂键盘，
//! `send_group_msg.go:831-843`）。`[CQ:reply]` 同样只落在首条（`:659-680`；循环里只在
//! `key == "markdown"` 时补 reply，`:815`、`send_private_msg.go:625`）。
//! `stream`（`msg_type=2` + `stream`）**独占**整条消息：它带不了正文 / 媒体，与其它内容同条
//! 出现一律 `1400`，而不是丢掉另一部分（Go 发完流式就 `return`，正文不发）。两个例外都在
//! [`execute_inner`] 的闸门里定夺：群聊目标的码按 Go 群链**静默忽略**（载荷剥掉、正文照发，
//! 见 [`resolve_group_stream`]）；未知阶段（`type` 缺省 / 非 start、mid、finish）与续片 / 终片
//! 缺 `stream_msg_id` 都是 Go 的「无事可做」——只 WARN + 空消息回执，正文也不发。
//! `input_notify`（`msg_type=6`）虽然同样带不了正文，但 Go 是**发两条**：先通知、再正文
//! （`send_private_msg.go:473-477`），本仓在 [`compose`] 里照样拆成「通知当首条 + 正文当
//! 后续条」，回执取后发的那条。
//! `music` 自成一条消息（Go 在 foundItems 循环里单独发 `qqmusic`）：与 markdown / card / 媒体
//! 同条出现时，主消息照旧按上面的优先级选，音乐另起一条跟在后面，不参与让位。只有音乐一条时
//! 它就是主消息；此时再带独立 `[CQ:keyboard]` 会与音乐自带键盘抢同一个字段（Go 另发一条），
//! Rust 侧 `1400` 而不是静默丢用户键盘。
//!
//! ## @全员 与 @用户
//!
//! 统一转成在 [`render_text`]（文本）与 [`compose_markdown`]（markdown 内容）各做一次，都走
//! [`at_everyone::normalize`]：`[CQ:at,qq=all]` 与 `[CQ:at,qq=everyone]` 产出官方标签
//! `<qqbot-at-everyone />`，字面标签原样保留；统一转成后重复的标签由
//! [`at_everyone::dedupe_tag`] 收敛成一个（字面标签与 CQ 写法可能同时出现）。文本与 markdown
//! 的 @用户 走两套标签：
//! 文本是 Go `resolvePlainTextAtMentions` 的三段式（入站群消息缓存的用户名 → `@用户名 `，
//! 否则 idmap 反查 → `<@openid> `，都拿不到 → 整段删除，见 [`text_at_mention`]）；markdown
//! 是官方 `<qqbot-at-user id="openid" />`（数字虚拟号必须经 idmap 反查，失败 `1400`）。两条路径
//! 都只认**纯数字** `qq`（Go `cqAtNumRe` 的 `(\d+)`）：非纯数字（缺 `qq` / 空值 / 32 位 openid）
//! 原样保留 CQ 码，既不反查也不删除；数字虚拟号反查失败只在 markdown `1400`，文本路径删掉该段
//! （Go 的 `return ""`）。发送前扫最终载荷：
//!
//! - 单聊出现标签 → `1400`（官方只允许群聊，静默丢弃不可接受）；
//! - 群聊出现标签 → 先占当天的名额（[`at_everyone::reserve`]，落 idmap config 的
//!   `at_everyone` section），**发送失败回滚**，超限 `1400`；
//! - 文本 + markdown 同现时整段文本前置进 markdown 正文（Go 步骤 2），标签随之保留；
//! - 卡片与 @全员 同现 → `1400`（`msg_type=8` 会清空正文，标签无处安放）；
//! - `enable_at_everyone_limit=false` 时既不拦也不计数；未装配 idmap 时只 `warn` 放行
//!   （没有计数载体，不能把消息卡死在这里）。
//!
//! ## 媒体
//!
//! `MediaRef` 的三种来源（`local_*` / `url_*` / `base64_*`）都会先经
//! [`gensokyo_media::Fetcher`] 取字节（见 [`MediaRuntime`](crate::media::MediaRuntime)），再调
//! [`QqApi::upload_group_file`](gensokyo_actions::QqApi::upload_group_file) /
//! [`QqApi::upload_c2c_file`](gensokyo_actions::QqApi::upload_c2c_file)
//! 换成 `file_info`，最后填进 [`MessageToCreate::media`]，并按 Go
//! `handlers/send_group_msg.go` 的标准把 `msg_type` 置为 [`msg_type::RICH_MEDIA`]（7）。
//!
//! 限制（细节见 [`crate::media`]）：
//! - **单条消息只有一个 `media` 槽**：多段媒体一段一条发送（见上节「消息体拆分与优先级」），
//!   既不丢段、也不塞进同一条；
//! - **`file_data` 直传上限 5MB**（[`MAX_MEDIA_BYTES`]）：超过改走分片上传——预上传 →
//!   逐片预签名 PUT + `upload_part_finish` → `files` 合并（Go `chunkedUpload`）。任一步失败
//!   按上游错误返回，**不**降级回 `file_data` 直传（Go 同）；下载硬上限 200MB
//!   （[`crate::media::MAX_UPLOAD_BYTES`]）；
//! - [`MediaRef::Unknown`] 视为「已经拿到上游 `file_info`」，直接透传、不再上传（Go 的
//!   `unknown_*` 回退标准）；**空值不会出现**：`OutboundPlan::from_segments` 统一转成点按 Go 的
//!   **臂标准**（`media_wire_value`：`image` / `video` / `record` / `voice` 取 `file` 空则兜
//!   `url`、皆空才算裸码；`file` 只读 `file`，`url` 从不参与取值，故 `[CQ:file,url=…]` 这类
//!   含 `url` 形态同样不出现空 `file_info`）判为空的段已原位放回正文字面（对齐 Go
//!   `Replacement: tok.Raw`，`handlers_media.go:56-59`、`:87-91`），不再产出 `Unknown("")`
//!   向下游发出空 `file_info`；
//! - **本地 / base64 来源**先做发送前处理（Go 条件，URL 来源原样）：图片按
//!   `image_sizelimit`（KB，`0` = 不压缩）压缩；语音不是 AMR / SILK 时经 `ffmpeg` + `pts`
//!   转码（本机缺 `ffmpeg` / `pts` 时该语音段走降级，见下条）；视频 / 文件不处理。
//! - **媒体段失败一律降级**：下载 / 压缩 / silk 转码 / 上传 / 富媒体发送任一步失败都**只丢该
//!   段**，ERROR 日志 + 错误文本进回执 `message`，正文照发（Go `send_group_msg.go:888-991`）。
//!   真发语音需要本机有 `ffmpeg` 与 `pts`（见 `docs/扩展CQ码-cq-record.md`）；没有时语音
//!   发不出去但不会再把整条消息打成失败。
//!
//! ## QQ 音乐
//!
//! `[CQ:music,type=qq,id=…]` / `qqmusic` 只取第一首（Go `foundItems["qqmusic"][0]`），先 GET
//! `u.y.qq.com` 的 `get_song_detail_yqq`（URL 与 Go `FetchSongDetail` 一致，响应上限 2MB），
//! 读 `songinfo.data.track_info` 的 `mid` / `name` / `singer[0].name` / `album.mid`。请求失败
//! 或曲目不存在只降级成「分享一首 QQ 音乐：{id}」正文并 `warn`：Go 在这里返回 nil、整条消息
//! 被丢掉，Rust 保留分享落点。模板消息（`custom_template_id` + `params`）已按出站标准废弃，
//! 音乐卡片改用等价的**原生 markdown**：封面图 + 曲名 / 歌手两行（对应 Go 的 `img_url` 与
//! `text_end`），封面尺寸取 CDN 固定的 180x180。
//!
//! ## 被动回复身份与 msg_seq
//!
//! 每条计划的 `msg_id` / `event_id` 由 [`resolve_passive`] 按 Go `send_group_msg.go:207-331`
//! / `send_private_msg.go:319-355` 的先后顺序一次性定好，主条与后续媒体条共用同一份
//! （`send_group_msg.go:801` 的媒体循环用同一个 `messageID`）：懒消息池（群有 `user_id`
//! 上下文查 v2、否则 v1；私聊只有 v1）→ 请求 `echo` 当键查 `msg_id` 表 → 收件人键查表 →
//! 群「无用户上下文」清空 → `[CQ:active]` 双清（`[CQ:reply]` 在 `compose` 里后写覆盖，
//! 显式 `message_id` 在规划阶段丢弃）→ `"2000"` 回填 `event_id`。`string_ob11`
//! 决定 `event_id` 查虚拟号键还是真实 OpenID 键（群；私聊恒用真实 OpenID）。未装配
//! [`EchoStore`] 时整段跳过，行为与接线前一致。
//!
//! 每条实际发出的消息再取一个 `msg_seq`：键就是解析出的 `msg_id`、用**递增**版
//! [`EchoStore::next_mapping_seq`]（Go `IncrementMappingSeq(messageID)`）。同一回复链的多段
//! 回复复用同一 `msg_id`，seq 连续递增才不会撞 `40054005` 去重（Issue #19）；`msg_id` 与
//! `event_id` 始终二选一（有 `msg_id` 就不带 `event_id`，`[CQ:reply]` 反查出的真实 ID 同样
//! 优先于被动 `msg_id`）。
//!
//! ## echo 回写
//!
//! 发送成功后把上游 `message_id` 写进 [`EchoStore::store_cache_in_memory`]（Go
//! `StoreCacheInMemory` 的行号双向映射），后续 `[CQ:reply,id=<虚拟号>]` 才能反查到它；
//! 回写失败只 `warn`，不改变本次发送结果。
//!
//! ## SSM 补发（`code:22009`）
//!
//! 群聊发送失败且上游 `code == 22009`（消息被频控）时，把本次要发的消息体序列化成 JSON
//! 放进 [`EchoStore::push_global_stack`]（Go `send_group_msg.go:483-490` 的
//! `IsQQError(err, 22009)` 分支）；私聊**不入队**（Go `send_private_msg.go` 只记日志）。
//!
//! 补发要求三件事同时成立：群聊、`lazy_message_id` 开启、懒消息池取到的值不是 `"2000"`
//! （主动推送不给补发机会，Go `send_group_msg.go:207-229`），且发生在**本条消息发送之前**
//! （`:284-288`）。条数取配置 `AMsgRetryAsPMsg_Count`（结构体零值 0，模板给 30），只补发与本次群
//! 相同的积压（`SendStackMessages`，`:2662-2697`）：每条覆盖 `msg_id`（懒池那个值）与
//! `msg_seq`（每次 `NextMappingSeq` 一个新值），**不动** `event_id`；成功从队列删除，失败留在
//! 队列里，再次 `22009` 会重新入队。删除按下标**倒序**做——Go 边遍历边正序删会跳过元素
//! （在册缺陷，不复刻）。
//!
//! ## 事件过期重发（`code:40034025`）
//!
//! 发送失败且上游 `code == 40034025`（`event_id` 无效）时，清空 `event_id` **重发一次**，
//! 群 / 私聊同构（Go `postGroupMessageWithEventIDFallback` / `postC2CMessageWithEventIDFallback`，
//! `outbound_bridge.go:896-916`；legacy `send_group_msg.go:491-504` / `send_private_msg.go:459-465`
//! 同语义）。重发结果就是最终结果：不再判第二次过期、不叠加超时重试、也不过限流桶；SSM 入队
//! 判定看的是重发之后的那个错误，入队载荷也就是清空 `event_id` 的那份消息体（Go push 的正是被
//! 就地改过的 `gm`）。`40034026` 在 Go 的分类标志位里同属 `EventExpired`，但没有任何活消费点，
//! 因此不移植（见 `is_event_expired` 的注释）。
//!
//! ## wakeup 终局回推
//!
//! 唤醒计划（`SendRequest::wakeup`）过了收件人还原之后的终局——成功，或合成 / 上传 /
//! 发送任一步失败——都经 [`EventHub`](crate::event_hub::EventHub) 回推一条
//! `notice_type = c2c_wakeup_resp` 事件（对齐 Go `send_private_msg_wakeup.go` 的
//! `sendWakeupNotice`：每个终局出口推一次，收件人还原失败的早退不推，Go 同点也不推）。
//! 一计划一 notice：Go 的逐条消息推送标准由计划切分承担（拆条只在有多个媒体段时发生，
//! wakeup 召回本身不带媒体，推送计数不受影响）。
//! JSON 逐字段对齐 Go `WakeupResponseNotice`，见 [`publish_wakeup_notice`]；总线未装配
//! 时静默跳过，回推不影响 API 回执。
//!
//! # 错误标准（与 Go 的降级语义）
//!
//! **降级吞错**（Go 记录日志后照常下发 `retcode 0` / `status "ok"` 回执、`data.message_id` 为
//! 0、上游错误文本进 `message`）：
//! - 媒体段（image / video / record / file / 富媒体 `msg_type=7`）准备或发送失败：丢该段、
//!   ERROR 日志、正文照发（[`compose_media_extras`] / [`execute_inner`]）；
//! - silk 转码不可用（本机无 `ffmpeg` / `pts`）同属媒体失败；
//! - 卡片字段非法：丢卡片、正文照发，只 WARN（不写 `message`）；卡片条本身（`msg_type=8`）
//!   发送失败与媒体段同族降级（丢该条、ERROR 日志、错误文本进 `message`，后续媒体条照发）；
//! - `[CQ:reply]` 目标不可解析或跨会话：丢 `message_reference` 继续发，只 WARN；
//! - 召回（`plan.wakeup`）不降级：Go `send_private_msg_wakeup.go:145-150` 仍回失败码。
//!
//! 真正的失败：请求侧问题（不支持的段、markdown 缺 `content`、单聊 @全员、单聊
//! `input_notify` 出现在群聊等）返回 [`Error::Protocol`] → `retcode 1400`；承载正文的那条
//! 发送失败、以及 storage / 网络错误（[`Error::Network`] / [`Error::Upstream`] /
//! [`Error::Storage`]）→ `1500`。映射在 [`crate::dispatcher`] 里完成。

use std::borrow::Cow;
use std::path::PathBuf;
use std::sync::Once;
use std::time::Duration;

use gensokyo_actions::{
    ActionContext, ForwardRequest, MessageOut, SendRequest, SendTarget, SseRequest,
    upload_bytes_to_media_store,
};
use gensokyo_core::{Error, Ob11Id, Result};
use gensokyo_media::source::FILE_PREFIX;
use gensokyo_media::{HostingKind, ImageKind, MediaSource, OssKind, sniff_image};

#[cfg(feature = "qr")]
use gensokyo_protocol::MessageContent;
use gensokyo_protocol::cqcode;
use gensokyo_protocol::event::NoticeEvent;
use gensokyo_protocol::outbound::{
    InputNotifyPayload, MarkdownPayload, StreamKind, StreamPayload, markdown_content,
};
use gensokyo_protocol::{Event, MediaRef, OutboundPlan, Segment};
use gensokyo_qq::dto::message::{MessageCard, MessageCardContent};
use gensokyo_qq::dto::{
    FileUpload, FileUploadMergeRequest, FileUploadPartFinishRequest, FileUploadPrepareRequest,
    GroupInfo, InputNotify, Markdown, Media, MessageReference, MessageResponse, MessageToCreate,
    StreamSse, file_type, msg_type,
};
use gensokyo_storage::echo::{DEFAULT_MESSAGE_ID, MessageGroupPair};
use gensokyo_storage::{EchoStore, UnionCache};
use serde_json::{Value, json};

use crate::at_everyone::{self, Reservation};
use crate::event_hub::EventHub;
use crate::hosting::HostingRuntime;
use crate::media::{MAX_MEDIA_BYTES, MediaRuntime};
use crate::queue;

/// handler 响应 `data` 里的 deferred 标记（与 `gensokyo_actions::DEFERRED_FIELD` 同值）。
pub const DEFERRED_FIELD: &str = gensokyo_actions::DEFERRED_FIELD;

/// `data` 是否是一份 deferred 计划（`{"deferred": true, …}`）。
#[must_use]
pub fn is_deferred(data: &Value) -> bool {
    data.get(DEFERRED_FIELD).and_then(Value::as_bool) == Some(true)
}

/// deferred 执行链的额外依赖（[`ActionContext`] 之外的运行时句柄）。
#[derive(Debug, Clone, Copy)]
pub struct DeferredDeps<'a> {
    /// 媒体下载器；生产用 [`MediaRuntime::default`]，单测注入假传输。
    pub media: &'a MediaRuntime,
    /// 上传出口（`oss_type` 1~3 内置云 OSS 与 4~6/8~10 图床的 markdown 本地图片）；生产用
    /// [`crate::hosting::shared`]，单测注入假传输。
    pub hosting: &'a HostingRuntime,
    /// echo 存储：发送成功后回写 `message_id`，`[CQ:reply]` 反查虚拟号也走它。
    pub echo: Option<&'a EchoStore>,
    /// 事件总线：wakeup 发送到达终局后回推 `c2c_wakeup_resp` notice（对齐 Go
    /// `sendWakeupNotice`）。未装配时静默跳过，不报错。
    pub hub: Option<&'a EventHub>,
    /// 合并转发逐条重发之间的间隔（Go 固定 500ms；生产走
    /// [`DEFAULT_FORWARD_SEND_INTERVAL`]，测试可注入 [`Duration::ZERO`] 免真睡，评审 ③）。
    pub forward_send_interval: Duration,
    /// 群消息发送前的令牌桶：生产走 [`queue::RateLimiter::shared`]（进程级 5qps / burst 10，
    /// Go `GetRateLimiter`），`None` 即不限速。
    ///
    /// 测试必须传 `None`：全量并行用例共享同一个进程级桶，突发额度打满后
    /// [`queue::WAIT_TIMEOUT`] 等不到令牌、按失败尝试走重试，而重试会重取 `msg_seq`，
    /// 把「首条消息」的序号推高。
    pub limiter: Option<&'a queue::RateLimiter>,
    /// 出站 URL 管线的短链 mint（P56-T4，[`crate::boot`] 按 `lotus` 装配）。`None` 即未
    /// 装配：[`crate::url_pipeline::transform`] 的短链分支走 Rust-only 防御路径（URL
    /// 原文保留不改写，整次变换最多一条告警），QR / IP 分支不受影响。
    pub url_mint: Option<&'a crate::url_pipeline::UrlMint>,
}

/// 一次 deferred 计划执行的终局。
///
/// 与直接返回 `String` 的差别只有一项：**降级吞错**（Go 的「媒体 / 扩展段失败只记日志、
/// 照常回执」）需要把上游错误文本带回回执的 `message` 字段，见 [`SendOutcome::message`]。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SendOutcome {
    /// 回执 `data.message_id` 的原始 ID（多条消息时取**最后一条**）。
    ///
    /// 降级时为 [`EMPTY_MESSAGE_ID`]（Go 那侧的 `resp` 为 nil ⇒ `message_id: 0`）。
    pub message_id: String,
    /// 降级吞错时的错误文本（Go 把上游错误塞进 `message` 字段）；`None` = 全成功。
    pub message: Option<String>,
}

impl SendOutcome {
    /// 全成功：`message_id` 正常、不带错误文本。
    fn ok(message_id: String) -> Self {
        Self {
            message_id,
            message: None,
        }
    }

    /// 降级：回执照 Go 回 `retcode 0` / `message_id 0`，错误文本进 `message`。
    fn degraded(details: Vec<String>) -> Self {
        Self {
            message_id: EMPTY_MESSAGE_ID.to_owned(),
            message: Some(details.join("；")),
        }
    }
}

/// 执行一条 deferred 计划，返回上游消息 ID。
///
/// 一条计划可能发出多条消息（markdown + 媒体拆条，见 [`compose`]）：每条都回写 echo，返回值
/// 取**最后一条**的结果（Go 的 `resp` / `err` 逐条覆盖，`send_group_msg.go:987-1005`）。
/// `plan.wakeup` 的终局（成功或失败）另经 `deps.hub` 回推一条 `c2c_wakeup_resp` notice（见
/// [`publish_wakeup_notice`]）。
///
/// 需要区分「成功」与「降级吞错」时用 [`execute_report`]。
///
/// # Errors
/// 收件人无法反查成 OpenID（[`ActionContext::resolve_send_target`]）、消息含不支持的媒体 /
/// 段、markdown 缺 `content` 或其中的 `[CQ:at,qq=数字]` 反查失败、卡片与 @全员 同现、
/// 单聊出现 @全员、同群同日第二次 @全员、正文（含卡片 / markdown）发送失败
/// （以上 [`Error::Protocol`] → `1400`，末项 → `1500`）。
///
/// 媒体 / 扩展段的准备与发送失败、reply 目标不可解析**不算错误**：按 Go 的降级标准记日志后
/// 照常回执（见 [`execute_report`]）。
pub async fn execute(
    context: &ActionContext,
    plan: &SendRequest,
    deps: &DeferredDeps<'_>,
) -> Result<String> {
    execute_report(context, plan, deps)
        .await
        .map(|outcome| outcome.message_id)
}

/// [`execute`] 的完整形态：除消息 ID 外还带回**降级吞错**的错误文本。
///
/// 降级面与 Go 逐条对应（Go 的 `mylog.Printf` + 照常 `SendResponse`）：
/// - 媒体段（image / video / record / file / `msg_type=7`）准备或发送失败：丢弃该段、正文照发，
///   `send_group_msg.go:888-991` / `send_private_msg.go:719-760`；
/// - 卡片字段非法：丢卡片发正文（`send_group_msg.go:620-623`）；
/// - `[CQ:reply]` 目标不可解析或跨会话：丢掉 `message_reference` 继续发（`outbound_bridge.go`
///   的 `applyGroupReply` / `applyPrivateReply`）。
///
/// `plan.wakeup`（召回）**不降级**：Go `send_private_msg_wakeup.go:145-150` 对媒体上传失败仍回
/// `sendFailRetCode` 并推 failed notice，本仓保持同一标准。
pub async fn execute_report(
    context: &ActionContext,
    plan: &SendRequest,
    deps: &DeferredDeps<'_>,
) -> Result<SendOutcome> {
    let openid = context.resolve_send_target(&plan.target)?;
    let result = execute_inner(context, plan, deps, openid.clone(), 0).await;
    // 唤醒终局回推（对齐 Go `sendWakeupNotice`）：合成 / 上传 / 发送任一步失败都推 failed；
    // 收件人还原失败的早退不推（Go 该早退同样不推，标准一致）。
    if plan.wakeup {
        publish_wakeup_notice(context, deps, &openid, &result);
    }
    result
}

/// [`execute`] 的落体：合成 → 占 @全员 名额 → 逐条发送 → echo 回写。
///
/// 拆条发送（markdown + 媒体）时单条失败不回滚已发、也不阻断后续：每条各自发送、失败逐条
/// 告警，回执取**最后一条**的结果（Go `send_group_msg.go:787-802` 每个 foundItems 项独立发送、
/// `:987-1005` 用最后一次的 `resp` / `err` 回执）。
async fn execute_inner(
    context: &ActionContext,
    plan: &SendRequest,
    deps: &DeferredDeps<'_>,
    openid: String,
    depth: usize,
) -> Result<SendOutcome> {
    // 纯码 / 纯动作消息被 CQ 管线吃空时的出口（Go `send_group_msg.go:557-562`）：
    // 正文 trim 后为空且没有任何 foundItems ⇒ 直接回执成功、不调 QQ API。
    // 放在合成之前（而非 compose 内）：compose 的产物就是一条要发的消息体，
    // 没东西可发时不该走媒体上传 / @全员 占位 / 被动身份盖章任何一步。
    // 覆盖面：群聊 / 私聊 / 主动消息都从这里过，合并转发逐 node 重入 `execute` 也走同一条
    // （Go 的转发同样是逐 node 重入发送 handler）；SSE 是独立入口（`execute_sse` 直接发
    // `message_sse`，正文由调用方给定）。
    //
    // 头像必须在判空**之前**折成图片：Go 在 parseMessageContent 里就把 avatar 段消费掉
    // （`handlers/cqparse/handlers_media.go:118-138`），反查失败时正文与 foundItems 同时为空
    // ⇒ 命中同一条空回执（`send_group_msg.go:557-562`）。放在这里同样早于任何 fetch / 上传 /
    // 限流取令牌，且解析本身不触网（只 mint URL）。
    let avatar_plan = resolve_avatars(context, plan);
    let plan = avatar_plan.as_ref().unwrap_or(plan);
    // `[CQ:group_info]` 展开（Go `handlers/cqparse/handlers_groupinfo.go`）：Go 默认链
    // （`arch_mode=new`）在解析期就把码换成值（Phase3 Splice），所以同样必须在判空之前——
    // 空 fallback 会让整条消息退化成空正文回执。
    let group_info_plan = resolve_group_info(
        context,
        plan,
        &openid,
        matches!(plan.target, SendTarget::Group(_)),
    )
    .await;
    let plan = group_info_plan.as_ref().unwrap_or(plan);
    // `[CQ:stream]` 的群聊目标：Go 群链不消费这个 foundItems 项（解析期 cqparse 已吞码
    // `handlers/cqparse/handlers_content.go:157-176`，群发送链 `handlers/outbound_bridge.go:484-630`
    // 没有 stream 分支）⇒ 码消失、正文照发、`retcode 0`。这里同样在判空之前剥掉载荷，
    // 纯码消息因此退化成空消息回执（与 Go 正文为空不打上游同形）。
    let stream_plan = resolve_group_stream(plan);
    let plan = stream_plan.as_ref().unwrap_or(plan);
    // P83：出站管理 CQ 码（member / set_group / remove）。depth==0 守门——url_transform_stage
    // 的 QR 子请求以 depth=1 重入本函数，不双执行（设计 §3.3-2）；必须在 is_empty 判定
    // 之前——纯动作消息先执行动作、再按空消息回执（§3.3-1）。失败（off / L2）整条
    // 1400 / 1500，先执行过的动作不回滚（Go 单趟不中断，首错为整体）。
    let admin = crate::cq_admin::stage(context, plan, deps, &openid, depth).await?;
    let plan = admin.request.as_ref().unwrap_or(plan);
    if is_empty_message(plan) {
        return Ok(SendOutcome::ok(EMPTY_MESSAGE_ID.to_owned()));
    }
    // `[CQ:stream]` 的剩余两个出口都在 compose 之前定夺（Go 默认链标准）：
    // - **未知阶段**（`type` 缺省 / 非 start|mid|finish，例如 `[CQ:stream,qq=123]`）：Go `sendStream`
    //   的 `switch streamType` 无 case 命中 ⇒ 既不打上游、也不回失败码，码照样被 Splice 移除
    //   （`send_private_msg.go:124-175`；函数仍返回 `present=true`，正文因此也不再发）；
    // - **续片 / 终片缺 `stream_msg_id`**：Go 只打日志跳过——`send_private_msg.go:141-142` / `:159-160`
    //   的「缺少 stream_msg_id，跳过」，同一条形状。
    // 两者同标准：WARN + 空消息回执（`message_id 0`），不再整条 `1400`——这是「无事可做」，不是请求
    // 参数错误。群聊目标不在此列：载荷在上面的 `resolve_group_stream` 已按 Go 群链剥掉。
    if let Some(stream) = &plan.message.plan.stream {
        let stage_known = matches!(
            stream.kind,
            StreamKind::Start | StreamKind::Mid | StreamKind::Finish
        );
        if !stage_known {
            tracing::warn!(
                kind = %stream.kind.as_str(),
                qq = %stream.qq,
                "[CQ:stream] 未知阶段，按 Go 口径吞码且不发送"
            );
            return Ok(SendOutcome::ok(EMPTY_MESSAGE_ID.to_owned()));
        }
        if !matches!(stream.kind, StreamKind::Start) && stream.id.is_none() {
            tracing::warn!(
                kind = %stream.kind.as_str(),
                qq = %stream.qq,
                "[CQ:stream] 续片 / 终片缺少 stream_msg_id，跳过"
            );
            return Ok(SendOutcome::ok(EMPTY_MESSAGE_ID.to_owned()));
        }
    }
    // 出站 URL 变换（Go `transformMessageTextUrl`，`message_parser.go:1749-1793`）：位置
    // 在 compose 之前，等价 Go 的 parseMessageContent 尾部（CQ 管线之后、文本最后）。
    // `transfer_url=false`（默认配置）时返回 None，plan 原样进 compose，出站行为零变化。
    // `execute_sse` 不挂：Go SSE 路径同样不过 parseMessageContent（登记，设计 §3.4）。
    let transformed = url_transform_stage(context, plan, deps, &openid, depth).await;
    let plan = transformed.as_ref().unwrap_or(plan);
    // 互动召回（Go `send_private_msg_wakeup.go`）：`is_wakeup` 与 `msg_id` / `event_id` 互斥，
    // 回复目标强制不带，正文合成完统一置标记。
    // 第三个返回值是 compose 阶段的降级清单（媒体准备失败 / 卡片被丢弃以外的降级项）；
    // 非空即本次回执按 Go 回 `message_id 0` + 错误文案。
    let (mut primary, mut extras, mut degraded) = if plan.wakeup {
        let mut cleared = plan.message.clone();
        cleared.plan.reply_msg_id = None;
        compose(context, &plan.target, &openid, &cleared, deps).await?
    } else {
        compose(context, &plan.target, &openid, &plan.message, deps).await?
    };
    if plan.wakeup {
        // 召回不降级：compose 阶段收集到的媒体失败（上传 / 转码 / 下载）在 Go
        // `send_private_msg_wakeup.go:145-150` 里是**失败终局**（回 `sendFailRetCode` 并推
        // failed notice），这里把这批降级项折回错误，别再当作成功回执。
        if !degraded.is_empty() {
            return Err(Error::Upstream {
                code: 0,
                message: degraded.join("；"),
            });
        }
        primary.is_wakeup = true;
        for extra in &mut extras {
            extra.is_wakeup = true;
        }
    }
    // 被动回复身份（`msg_id` / `event_id`）与逐条 `msg_seq`：Go 在发送前一次性定好，主条与
    // 后续媒体条共用同一份（`send_group_msg.go:801` 的媒体循环用同一个 messageID）。
    let mut passive = if plan.wakeup {
        Passive::default()
    } else {
        resolve_passive(context, plan, deps, &openid)
    };
    // P83：`[CQ:member]` 的身份覆盖（cq_admin::stage 产出）。add 命中 ⇒ 本条变该入群
    // 事件的被动回复（清 msg_id，二者互斥）；remove ⇒ 清空转主动推送。reply 仍优先：
    // compose 已把 reply 写进 msg_id，stamp_message 的「有 msg_id 就清 event_id」维持
    // Go `send_group_msg.go:419-421` 的二选一标准。
    if !plan.wakeup {
        match admin.passive_event_id {
            Some(Some(event_id)) => {
                passive = Passive {
                    msg_id: None,
                    event_id: Some(event_id),
                }
            }
            Some(None) => passive = Passive::default(),
            None => {}
        }
    }
    // SSM 补发（Go `send_group_msg.go:207-288`）：群聊、`lazy_message_id` 开启、且懒消息池取到
    // 的不是 `"2000"` 时，先把栈里积压的同群消息补发掉，再发本条。补发用懒池那个值当被动身份
    // ——Go 此时还没做后面那几步映射表兜底（`:291-331`）。
    if !plan.wakeup
        && let (SendTarget::Group(_), Some(echo)) = (&plan.target, deps.echo)
        && context.config().snapshot().get_lazy_message_id()
    {
        let lazy = lazy_message_id(echo, plan, plan.target.id(), &openid);
        if lazy != DEFAULT_MESSAGE_ID {
            send_stack_messages(context, echo, &openid, &lazy).await;
        }
    }
    // 合成之后、发送之前**再判一次空**：卡片 / 媒体段在 compose 内部被整体丢弃后，计划里原有
    // 的可发内容已经不存在，而开头那次 plan 级判空看不到这一步。Go 的判空正是在**处理之后**
    // ——`handlers/send_group_msg.go:537-542`「正文 trim 后为空且 `foundItems` 空 ⇒ 回执成功、
    // 不调 API」；纯卡片消息走 `:725-767` 的独立分支，pic/url 为空时 `:730-731` 只打日志并
    // `delete(foundItems, "card")`，随后的发送循环 `:771-776` 一个可发项都没有 ⇒ 零上游调用。
    // 少了这一步就会带着「只剩被动身份」的裸条打上游（只省略 content 字段），上游回
    // `40034030 消息content字段不能为空` ⇒ 1500 ⇒ 插件侧 ActionFailed。
    // 只带 reply 引用的条不算空（既有标准照发，见下面的 `skip_primary`）；已有降级项时留给
    // `SendOutcome::degraded`，别把错误文案吞掉。
    if degraded.is_empty()
        && !has_payload(&primary)
        && primary.message_reference.is_none()
        && extras.iter().all(|body| !has_payload(body))
    {
        return Ok(SendOutcome::ok(EMPTY_MESSAGE_ID.to_owned()));
    }
    stamp_message(&mut primary, &passive, deps.echo);
    for extra in &mut extras {
        stamp_message(extra, &passive, deps.echo);
    }
    // 先占当天的 @全员 名额再发送：并发两条 @全员 只有一条能占住。标签只可能在首条
    // （正文在 markdown 条），后续媒体条没有正文；`[CQ:input_notify]` 拆双发时首条是通知，
    // 正文落在后续条，所以这里扫描全部待发消息体。
    let mut reservation = reserve_at_everyone(
        context,
        &plan.target,
        &openid,
        std::iter::once(&primary).chain(extras.iter()),
    )?;
    // 纯媒体条（无正文 / markdown / 卡片）与纯卡片条（`msg_type=8`）发送失败都走 Go 的降级
    // 标准；带正文 / markdown 的那条失败仍是真失败（正文没送到不能回 ok），见 [`execute_report`]。
    let degrade_kind = if plan.wakeup {
        // 召回不降级（Go `send_private_msg_wakeup.go:145-150` 仍回失败码）
        None
    } else if is_card_only_body(&primary) {
        Some("卡片消息")
    } else if is_media_only_body(&primary) {
        Some("媒体消息")
    } else {
        None
    };
    // 媒体段被整体丢弃 / 卡片被丢弃后可能一条可发内容都不剩：Go 那边同样不调上游（回执
    // `message_id 0`）。只带 reply 身份的条不算「空」——既有标准照发（Go 也是 `foundItems`
    // 非空就不走空回执早退），只在本次已有降级时跳过，免得为一条空消息再报一次失败。
    let skip_primary = !has_payload(&primary) && (primary.msg_id.is_none() || !degraded.is_empty());
    let mut outcome = if skip_primary {
        Ok(EMPTY_MESSAGE_ID.to_owned())
    } else {
        match send_body(context, &plan.target, &openid, primary, deps).await {
            Ok(message_id) => Ok(message_id),
            Err(err) => match degrade_kind {
                Some(kind) => {
                    rollback_at_everyone(context, reservation.take());
                    report_degraded(kind, &err);
                    degraded.push(err.to_string());
                    Ok(EMPTY_MESSAGE_ID.to_owned())
                }
                None => {
                    // 发送失败要回滚，不能让一次失败吃掉当天的名额
                    rollback_at_everyone(context, reservation.take());
                    Err(err)
                }
            },
        }
    };
    for (offset, body) in extras.into_iter().enumerate() {
        // 首条占 1，媒体条从 2 起编号，日志里好对账
        let number = offset + 2;
        match send_body(context, &plan.target, &openid, body, deps).await {
            Ok(message_id) => outcome = Ok(message_id),
            // 召回不降级（Go `send_private_msg_wakeup.go:145-150` 仍回失败码）
            Err(err) if plan.wakeup => {
                tracing::warn!(message = number, error = %err, "deferred 拆条发送有一条失败，继续发后续");
                outcome = Err(err);
            }
            Err(err) => {
                // Go `send_group_msg.go:888-991`：富媒体 / 扩展条失败只记日志，回执照常
                tracing::warn!(message = number, error = %err, "deferred 拆条发送有一条失败，继续发后续");
                degraded.push(err.to_string());
            }
        }
    }
    match outcome {
        Ok(message_id) if degraded.is_empty() => Ok(SendOutcome::ok(message_id)),
        Ok(_) => Ok(SendOutcome::degraded(degraded)),
        Err(err) => Err(err),
    }
}

/// 待发消息体里还有没有可发内容（正文 / markdown / 卡片 / 媒体 / 键盘 / 通知 / 流式）。
///
/// `msg_id` / `event_id` 只是被动回复身份，不算内容（见 `skip_primary`）。
fn has_payload(body: &MessageToCreate) -> bool {
    !body.content.as_deref().unwrap_or_default().is_empty()
        || body.markdown.is_some()
        || body.card.is_some()
        || body.media.is_some()
        || body.keyboard.is_some()
        || body.input_notify.is_some()
        || body.stream.is_some()
}

/// 待发消息体是不是「纯媒体条」：`msg_type=7`、没有正文 / markdown / 卡片。
///
/// 只有这种条失败才按 Go 的降级标准吞错——它承载的全部内容就是那条媒体，丢掉等于空回执；
/// 带正文的条（`msg_type` 为 0 / 2）失败意味着正文没送到，必须如实回失败。
fn is_media_only_body(body: &MessageToCreate) -> bool {
    body.msg_type == Some(msg_type::RICH_MEDIA)
        && body.content.as_deref().unwrap_or_default().is_empty()
        && body.markdown.is_none()
        && body.card.is_none()
}

/// 待发消息体是不是「纯卡片条」：`msg_type=8`、只有 `card`、没有正文 / markdown。
///
/// 卡片条发送失败与媒体条**同族降级**：Go 把卡片塞进 `groupMessage` 后走与文本同一条
/// `resp, err = apiv2.PostGroupMessage(...)`（`handlers/send_group_msg.go:666-679`），错误分支
/// 只 `mylog.Printf` + `SaveError`，**不改 retcode**；随后照常 `SendResponse(client, err, &message,
/// resp, …)`（`:705-722`）⇒ 线上回执 `retcode 0` / `data.message_id 0` / 错误文本进 `message`。
/// 现场（2026-11-29 01:11）就是这一档：合法卡片被上游回 `40034141 图片转存失败`，Rust 此前
/// 回 `1500` ⇒ 插件侧 ActionFailed。
fn is_card_only_body(body: &MessageToCreate) -> bool {
    body.msg_type == Some(msg_type::CARD)
        && body.card.is_some()
        && body.content.as_deref().unwrap_or_default().is_empty()
        && body.markdown.is_none()
}

/// 降级吞错的 ERROR 日志（Go `mylog.Printf("发送 richMediaMessage 信息失败: %v", err)` +
/// `FormatQQError` 那一行；本仓错误自身的 Display 已带上游 `code` / `message`）。
fn report_degraded(what: &str, err: &Error) {
    tracing::error!(item = what, error = %err, "出站降级：{what}失败，丢弃该项后照常回执（Go 同口径）");
}

/// @全员 名额回滚（发送失败时调用，避免一次失败吃掉当天的额度）。
fn rollback_at_everyone(context: &ActionContext, reservation: Option<Reservation>) {
    if let (Some(reservation), Some(idmap)) = (reservation, context.idmap()) {
        reservation.rollback(idmap);
    }
}

/// 出站 URL 变换阶段（[`execute_inner`] 的 compose 前置段，P56-T4）。
///
/// 门控只有 `depth == 0` 与 `transfer_url`（lead 裁决 2026-11-13：Go handler 不消费
/// `auto_escape`，URL 路径在 Go 为死配置，Rust 同样不设该门控）。变换后的文本进 compose；
/// 每个收集到的 QR URL 生成 PNG base64，构造「单 CQ 图片」子请求**递归重入**
/// [`execute_inner`] 先行发送——Go `callapi.CallAPIFromDict`（`callapi.go:270-306`）重入
/// 同一 handler 的语义：子请求独立解析被动身份、发在主消息之前、API 响应仅日志不回推
/// OneBot 客户端（`message_parser.go:1770-1772`），而 `sendWakeupNotice` 照发（Go 重入
/// 的是完整 handler，`processActionMessageWithBase64PicReplace` 只换 Message、不改
/// action）。生成失败只告警，URL 仍已从文本删除
/// （Go :1766-1775：err 分支的删除已在 transform 收集时做完）。
///
/// `depth` 防递归：QR 子请求以 depth=1 重入本阶段直接跳过变换。Go 靠「base64 文本不含
/// 可被 xurls 命中的 URL」天然终止，这里加硬门防御病态 base64 恰含 URL 形态子串
/// （Rust-only，Go 无 depth 概念）。
///
/// 返回 `None` 表示未启用**或本次变换毫无变化**（文本与原文一致且没收集到 QR URL），
/// 两种都走零 clone 直通；`Some` 是仅正文文本被替换过的计划副本，target / wakeup /
/// echo_context 与来件一致。
async fn url_transform_stage(
    context: &ActionContext,
    plan: &SendRequest,
    deps: &DeferredDeps<'_>,
    openid: &str,
    depth: usize,
) -> Option<SendRequest> {
    // `qr` 关闭时没有二维码子发送，`openid` 只服务它的 wakeup notice。
    #[cfg(not(feature = "qr"))]
    let _ = openid;

    if depth > 0 {
        return None;
    }
    // 门控与取值共用同一份快照（评审 Minor-2）：两次 `snapshot()` 之间落到热重载会让
    // 门控读新值、QR 尺寸读旧值，同一阶段只 load_full 一次。
    let settings = context.config().snapshot();
    if !settings.get_transfer_url() {
        return None;
    }
    let transformed =
        crate::url_pipeline::transform(&plan.message.text, &settings, deps.url_mint).await;
    // Go `message_parser.go:1749-1793` 的 QR 阶段（`qr` 特性关闭时 `transform` 已保留
    // 原 URL，`qr_urls` 恒空，这里不编译）。
    #[cfg(feature = "qr")]
    for url in &transformed.qr_urls {
        match gensokyo_media::qr::qr_png_base64(url, settings.get_qr_size()) {
            Ok(base64_png) => {
                // Go `processActionMessageWithBase64PicReplace`（message_parser.go:1796-1805）：
                // 原请求只替换 Message 为单图 CQ，其余参数原样重入。图片上传链走 compose →
                // compose_single_media 既有路径（msg_type=7 富媒体条、无 reply——子计划
                // plan.reply_msg_id 由 from_content 解析单 image CQ 自然为空）。
                let sub = SendRequest {
                    target: plan.target.clone(),
                    message: MessageOut::from_content(
                        &MessageContent::Text(format!("[CQ:image,file=base64://{base64_png}]")),
                        false,
                    ),
                    wakeup: plan.wakeup,
                    echo_context: plan.echo_context.clone(),
                };
                // async fn 直接 await 自身递归没有有限 future 尺寸，必须装箱
                let outcome = Box::pin(execute_inner(
                    context,
                    &sub,
                    deps,
                    openid.to_owned(),
                    depth + 1,
                ))
                .await;
                // 子发送同样推 wakeup 终局 notice（评审 Minor-4，对齐 Go）：Go 重入的是
                // 完整 handler（`send_private_msg_wakeup` 的每个发送出口都调
                // `sendWakeupNotice`，`send_private_msg_wakeup.go:138/156/176/227/275/297`），
                // 二维码条与正文条各推一次。非召回计划照旧不推。
                if plan.wakeup {
                    publish_wakeup_notice(context, deps, openid, &outcome);
                }
                // 子发送失败可能是「二维码已发、正文失败」的残缺，标准升 warn（评审 Minor-5）。
                tracing::warn!(result = ?outcome, "发送url转图片结果");
            }
            Err(err) => tracing::warn!(error = %err, "生成二维码失败"),
        }
    }
    if transformed.text == plan.message.text && transformed.qr_urls.is_empty() {
        // 文本没变化、也没收集到 QR：返回 None 让 compose 零拷贝直通原计划。
        // `transfer_url=true` 而消息不含 URL 是常态，forward 逐 node 重入会放大这次 clone。
        return None;
    }
    Some(SendRequest {
        message: MessageOut {
            text: transformed.text,
            ..plan.message.clone()
        },
        ..plan.clone()
    })
}

/// 按 target 发出单条消息，成功后回写 echo；失败原样上抛，由调用方决定回滚还是继续。
///
/// 走 Go 的**活路径**（`messagequeue/queue.go` 的 worker 在 Go 里没有启动点，见 [`crate::queue`]
/// 模块文档）：
/// - 群消息每次尝试前先过 [`DeferredDeps::limiter`] 的令牌桶（生产 5qps / burst 10、最多等
///   [`queue::WAIT_TIMEOUT`]，Go `send_group_msg.go:3065`），私聊不过桶（Go
///   `postC2CMessageWithRetry` 同）；
/// - 投递超时最多尝试 [`queue::MAX_ATTEMPTS`] 次、线性退避 [`queue::backoff`]，每次重试前重取
///   `msg_seq`（Go `postGroupMessageWithRetry` 在循环里调 `echo.NextMappingSeq`）；
/// - 其余错误（频控 `22009` 等）**一次即返回**，群消息照旧落 SSM 队列
///   （见 [`enqueue_ssm`]）——重试与 SSM 是两条互不影响的路径；
/// - `40034025`（`event_id` 失效）走 Go 的「清空 `event_id` 重发一次」分支，见 [`is_event_expired`]。
async fn send_body(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    mut message: MessageToCreate,
    deps: &DeferredDeps<'_>,
) -> Result<String> {
    let echo = deps.echo;
    // 入队要用原始消息体，而发送会把它移走，所以群聊在发送前先序列化一份
    let mut payload = ssm_payload(target, &message);
    let mut attempt: u32 = 0;
    let mut sent = loop {
        let permitted = match (target, deps.limiter) {
            (SendTarget::Group(_), Some(limiter)) => {
                limiter.wait_with_timeout(queue::WAIT_TIMEOUT).await
            }
            _ => true,
        };
        let outcome = if permitted {
            dispatch_body(context, target, openid, message.clone()).await
        } else {
            // Go 在这里只记日志并 `continue`（耗尽后返回 nil 错误，调用方会踩空 resp）；
            // 这里按一次失败尝试处理，语义更明确
            Err(Error::Network("群消息发送等待限流超时".to_owned()))
        };
        match outcome {
            Ok(response) => break Ok(response),
            Err(err) if queue::should_retry(&err, attempt) => {
                attempt += 1;
                refresh_msg_seq(echo, &mut message);
                tokio::time::sleep(queue::backoff(attempt)).await;
            }
            Err(err) => break Err(err),
        }
    };

    // `40034025`（`event_id` 失效）：Go `postGroupMessageWithEventIDFallback`
    // （`outbound_bridge.go:898-905`，legacy `send_group_msg.go:491-504` 同语义）清空
    // `EventID` 后**只重发一次**，重发的结果就是最终结果——不再判第二次过期、也不叠加超时
    // 重试。重发既不过限流桶也不重取 `msg_seq`（Go 那边就是同一个 `PostGroupMessage` 再调一次）。
    if sent.as_ref().err().is_some_and(is_event_expired) {
        message.event_id = None;
        // Go 的入队判定发生在重发之后、push 的是已清空 `EventID` 的那份 gm
        // （`outbound_bridge.go:501-505`），所以载荷跟着重序列化一次。
        payload = ssm_payload(target, &message);
        sent = dispatch_body(context, target, openid, message.clone()).await;
    }

    let response = match sent {
        Ok(response) => response,
        Err(err) => {
            // 私聊不入队（Go `send_private_msg.go` 在该分支只记日志）
            if let (SendTarget::Group(_), Some(echo)) = (target, echo)
                && is_ssm_retry(&err)
            {
                enqueue_ssm(echo, openid, payload, &err);
            }
            return Err(err);
        }
    };
    record_sent_message(echo, &response.id);
    remember_latest_bot_group_message(context, target, openid, &response.id);
    Ok(response.id)
}

/// 单次上游发送（群 / 私聊各一个端点）。
async fn dispatch_body(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    message: MessageToCreate,
) -> Result<MessageResponse> {
    match target {
        SendTarget::Group(_) => {
            context
                .api()
                .send_group_message(openid.to_owned(), message)
                .await
        }
        SendTarget::Private(_) => {
            context
                .api()
                .send_c2c_message(openid.to_owned(), message)
                .await
        }
    }
}

/// 重试前重取 `msg_seq`（Go `postGroupMessageWithRetry` 每次尝试都 `echo.NextMappingSeq(MsgID)`）。
///
/// 只动 `msg_seq`：`msg_id` / `event_id` 沿用本次发送定好的被动身份，否则重试会换掉回复目标。
fn refresh_msg_seq(echo: Option<&EchoStore>, message: &mut MessageToCreate) {
    let Some(echo) = echo else {
        return;
    };
    let key = message.msg_id.clone().unwrap_or_default();
    message.msg_seq = Some(u32::try_from(echo.next_mapping_seq(&key)).unwrap_or_default());
}

/// 上游业务码是否是需要 SSM 补发的频控（Go `retry_policy.go` 的 `IsQQError(err, 22009)`）。
fn is_ssm_retry(err: &Error) -> bool {
    matches!(err, Error::Upstream { code: 22009, .. })
}

/// 上游业务码是否为「`event_id` 失效」（Go 活路径的 `IsQQError(err, 40034025)`）。
///
/// Go `ClassifyQQError`（`retry_policy.go:28`）把 `40034026` 也算进 `EventExpired` 标志位，
/// 但那个标志位在全仓没有任何生产消费点（只有 `retry_policy_test.go` /
/// `send_group_msg_test.go` 读它），真正触发重发的判定一律按 `40034025` 单码写——这里同标准。
///
/// 与 [`is_ssm_retry`] 一样按 [`Error::Upstream`] 的已统一转成码判定：`gensokyo-qq` 把 QQ 偶发的
/// 字符串形态 `"code":"40034025"` 也解析成数字（Go 侧 `"code":(\d+)` 只认数字形态，字符串码
/// 分类成 0 而不重发），标准与既有 22009 分支保持一致。
fn is_event_expired(err: &Error) -> bool {
    matches!(
        err,
        Error::Upstream {
            code: 40_034_025,
            ..
        }
    )
}

/// SSM 入队用的载荷：只有群聊需要（私聊那条路 Go 只记日志），见 [`enqueue_ssm`]。
fn ssm_payload(target: &SendTarget, message: &MessageToCreate) -> Option<String> {
    match target {
        SendTarget::Group(_) => serde_json::to_string(message).ok(),
        SendTarget::Private(_) => None,
    }
}

/// 把发送失败的群消息体放进 SSM 队列（Go `send_group_msg.go:483-490` 的入队分支）。
///
/// 队列元素只承载不解释的字符串载荷，这里存的就是 [`MessageToCreate`] 的 JSON——
/// 补发时反序列化回来，`msg_id` / `msg_seq` 再按当时那条被动回复重写。
fn enqueue_ssm(echo: &EchoStore, group_openid: &str, payload: Option<String>, err: &Error) {
    let Some(payload) = payload else {
        tracing::warn!(group = %group_openid, error = %err, "SSM 入队跳过：消息体无法序列化");
        return;
    };
    echo.push_global_stack(MessageGroupPair {
        payload: Some(payload),
        ..MessageGroupPair::new(group_openid)
    });
}

/// 补发 SSM 队列里积压的**本群**消息（Go `SendStackMessages`，`send_group_msg.go:2662-2697`）。
///
/// `count` 取配置 `AMsgRetryAsPMsg_Count`（结构体零值 0，模板给 30）；`pop` 只取副本，发送
/// 成功才删。每条覆盖 `msg_id` / `msg_seq`（每次 [`EchoStore::next_mapping_seq`] 一个新值），**不动** `event_id`
/// （Go 同；上游仍可能因此回报 40034025，是否刷新另议）。失败只告警留在队列里，再次 `22009`
/// 则重新入队（Go 同——`pop` 未删除，重入队等于多留一份副本，下次补发会再试一遍）。
///
/// 删除按下标**倒序**做：队列在遍历期间可能被重新入队追加（只会加在尾部，不影响前面的下标），
/// 倒序删则前面的元素下标始终有效；Go 的正序删除会跳过元素，是在册缺陷。
async fn send_stack_messages(
    context: &ActionContext,
    echo: &EchoStore,
    group_openid: &str,
    msg_id: &str,
) {
    let count = usize::try_from(context.config().snapshot().get_ato_p_count()).unwrap_or(0);
    let pairs = echo.pop_global_stack_multi(count);
    let mut sent = Vec::new();
    for (index, pair) in pairs.iter().enumerate() {
        // 别的群的积压留给它自己的被动回复补发
        if pair.group != group_openid {
            continue;
        }
        let Some(mut body) = pair
            .payload
            .as_deref()
            .and_then(|payload| serde_json::from_str::<MessageToCreate>(payload).ok())
        else {
            // 载荷是发送失败时自己写进去的，解不出来说明已损坏；留着只会每次补发都失败
            tracing::warn!(
                correlation_id = %pair.correlation_id,
                "SSM 消息体缺失或无法解析，丢弃该条"
            );
            sent.push(index);
            continue;
        };
        body.msg_seq = Some(u32::try_from(echo.next_mapping_seq(msg_id)).unwrap_or_default());
        // Go 直接赋 `MsgID = messageid`；空值时那边靠 `omitempty` 整键消失，这里同样落 `None`
        body.msg_id = (!msg_id.is_empty()).then(|| msg_id.to_owned());
        match context
            .api()
            .send_group_message(pair.group.clone(), body)
            .await
        {
            Ok(_) => sent.push(index),
            Err(err) => {
                tracing::warn!(
                    correlation_id = %pair.correlation_id,
                    error = %err,
                    "SSM 补发失败，留在队列里等下次被动回复"
                );
                if is_ssm_retry(&err) {
                    echo.push_global_stack(pair.clone());
                }
            }
        }
    }
    for index in sent.into_iter().rev() {
        echo.remove_from_global_stack(index);
    }
}

/// 唤醒终局回推的 `notice_type`（Go `WakeupResponseNotice.NoticeType`）。
const C2C_WAKEUP_RESP: &str = "c2c_wakeup_resp";

/// 把 wakeup 发送的终局结果回推事件总线（逐字段对齐 Go
/// `send_private_msg_wakeup.go:sendWakeupNotice`）。
///
/// JSON 与 Go `WakeupResponseNotice` 逐键一致：`post_type` / `notice_type` / `user_id`
/// （恒数字 0，防客户端 unmarshal 炸）/ `time` / `self_id` / `message_id`（成功且有真实
/// 上游 ID 时为字符串）走 [`NoticeEvent`] 原生字段；`real_user_id` / `status` /
/// `error_msg` 进 `extra`（flatten 后同为顶层键）。成功无 `error_msg`、失败无
/// `message_id`，对齐 Go 的 omitempty。`self_id` 取配置 `app_id`——Go 传的是
/// `config.GetAppID()`（不含 `use_uin` 分支）。总线未装配（`deps.hub` 为 `None`）时
/// 静默跳过；broadcast 发布不阻塞、无订阅者也不报错，不影响 API 回执（Go 推送失败仅
/// log 同标准）。
fn publish_wakeup_notice(
    context: &ActionContext,
    deps: &DeferredDeps<'_>,
    openid: &str,
    result: &Result<SendOutcome>,
) {
    let Some(hub) = deps.hub else {
        return;
    };
    let mut extra = serde_json::Map::new();
    let mut message_id = None;
    let mut status = "success";
    match result {
        // 成功但上游未返回 message_id（空串）：整键消失，对齐 Go `omitempty`
        Ok(outcome) if !outcome.message_id.is_empty() => {
            message_id = Some(Ob11Id::str(outcome.message_id.clone()));
        }
        Ok(_) => {}
        Err(err) => {
            status = "failed";
            extra.insert("error_msg".to_owned(), Value::String(err.to_string()));
        }
    }
    extra.insert("real_user_id".to_owned(), Value::String(openid.to_owned()));
    extra.insert("status".to_owned(), Value::String(status.to_owned()));
    hub.publish(Event::Notice(NoticeEvent {
        time: crate::inbound::now_unix(),
        self_id: Ob11Id::num(
            i64::try_from(context.config().snapshot().get_app_id()).unwrap_or(i64::MAX),
        ),
        notice_type: C2C_WAKEUP_RESP.to_owned(),
        sub_type: None,
        group_id: None,
        user_id: Some(Ob11Id::num(0)),
        operator_id: None,
        target_id: None,
        message_id,
        duration: None,
        file: None,
        card_new: None,
        card_old: None,
        honor_type: None,
        online: None,
        client: None,
        extra,
    }));
}

/// 执行一条 SSE 计划（`send_private_msg_sse`），返回上游消息 ID。
///
/// 载荷是规划侧拼好的 `MessageSSE` 形态体（`msg_type=2` + `stream`），与普通 C2C 同端点
/// 直发（Go `PostC2CMessageSSE` 就是 `POST /v2/users/{user_id}/messages`），不再走
/// [`compose`]——Go 的 SSE 分支也不做 CQ 解析，正文原样进 `markdown.content`。
///
/// # Errors
/// 收件人无法反查成 OpenID 或发送失败，标准同 [`execute`]。
pub async fn execute_sse(
    context: &ActionContext,
    request: &SseRequest,
    deps: &DeferredDeps<'_>,
) -> Result<String> {
    let openid = context.resolve_send_target(&request.target)?;
    let response = context
        .api()
        .send_c2c_message(openid, request.message_sse.clone())
        .await?;
    record_sent_message(deps.echo, &response.id);
    Ok(response.id)
}

/// Go `send_group_forward_msg.go:73`：逐条重发之间睡 500ms（上游速率保护）的生产默认值。
///
/// 实际间隔经 [`DeferredDeps::forward_send_interval`] 注入（评审 ③）：dispatcher 缺省用
/// 这个常量，测试传 `Duration::ZERO` 免真睡。
pub const DEFAULT_FORWARD_SEND_INTERVAL: Duration = Duration::from_millis(500);

/// 一条合并转发的执行结果：成功的消息 ID 与失败清单（`index` 是**原 node 序号**，供调用方
/// 回查具体是哪个 node 失败；计划下标与其不同——坏形状 / 空正文 node 会被跳过，评审 ①）。
#[derive(Debug, Clone, Default)]
pub struct ForwardOutcome {
    /// 发送成功的上游消息 ID（按发送顺序）。
    pub message_ids: Vec<String>,
    /// 失败清单：已发送的不回滚，失败的逐条列出（含规划层解析失败的 node）。
    pub failed: Vec<FailedSend>,
}

/// 一条失败的转发。
#[derive(Debug, Clone)]
pub struct FailedSend {
    /// 原 node 序号（`messages` 数组下标，非计划下标）。
    pub index: usize,
    /// 失败原因（上游错误文本，或规划层的消息段解析错误）。
    pub error: String,
}

/// 执行一条合并转发计划：逐 node 循环调用 [`execute`]（Go 同款「逐条重发」标准）。
///
/// 单条失败**不打断后续**、已发送的不回滚（Go 的 `HandleSendGroupMsg` 逐条独立处理，
/// 整体回执恒定 ok）；相邻两次发送之间按 [`DeferredDeps::forward_send_interval`] 限速。
/// 媒体 / 扩展段降级的 node 按「已处理」计入 `message_ids`（ID 为 `0`，同 [`execute_report`]
/// 的标准），不进 `failed` 清单——否则同一个降级会在回执里出现两次。
/// 规划层解析失败的 node（[`ForwardRequest::parse_failed`]）也并入同一份失败清单，
/// 回执按原 node 序号排序。
pub async fn execute_forward(
    context: &ActionContext,
    request: &ForwardRequest,
    deps: &DeferredDeps<'_>,
) -> ForwardOutcome {
    let mut outcome = ForwardOutcome {
        message_ids: Vec::new(),
        failed: request
            .parse_failed
            .iter()
            .map(|item| FailedSend {
                index: item.node_index,
                error: item.error.clone(),
            })
            .collect(),
    };
    for (position, plan) in request.forward.iter().enumerate() {
        if position > 0 {
            tokio::time::sleep(deps.forward_send_interval).await;
        }
        match execute(context, &plan.request, deps).await {
            Ok(message_id) => outcome.message_ids.push(message_id),
            Err(err) => outcome.failed.push(FailedSend {
                index: plan.node_index,
                error: err.to_string(),
            }),
        }
    }
    // 解析失败与发送失败分两路插入：统一按原 node 序号排，回执顺序稳定
    outcome.failed.sort_by_key(|item| item.index);
    outcome
}

/// 消息里是否带 @全员 标签（扫 `content` 与 `markdown.content`）。
fn has_at_everyone(message: &MessageToCreate) -> bool {
    message
        .content
        .as_deref()
        .is_some_and(at_everyone::contains_tag)
        || message
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.as_deref())
            .is_some_and(at_everyone::contains_tag)
}

/// 群聊带 @全员 时占当天名额；没有标签直接返回 `None`。
///
/// `bodies` 是本次要发的全部消息体（首条 + 拆条）：标签只可能在带正文的那条，但
/// `[CQ:input_notify]` 拆双发时首条是通知、正文在后续条，所以不能只扫首条。
///
/// # Errors
/// 单聊出现标签、同群同日第二次都返回 [`Error::Protocol`]（`1400`）；写 idmap 失败
/// 返回 [`Error::Storage`]（读失败按「未占用」放行，见 [`at_everyone::reserve`]）。
fn reserve_at_everyone<'a>(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    bodies: impl Iterator<Item = &'a MessageToCreate>,
) -> Result<Option<Reservation>> {
    if !bodies.into_iter().any(has_at_everyone) {
        return Ok(None);
    }
    if !matches!(target, SendTarget::Group(_)) {
        return Err(Error::Protocol(
            "@全员 只支持群聊：单聊消息不能包含 <qqbot-at-everyone />".to_owned(),
        ));
    }
    if !context.config().snapshot().get_enable_at_everyone_limit() {
        return Ok(None);
    }
    let Some(idmap) = context.idmap() else {
        tracing::warn!("@全员 限流未生效：未装配 idmap，无法写入每日计数");
        return Ok(None);
    };
    Ok(Some(at_everyone::reserve(idmap, openid)?))
}

/// 群发送成功后记录「机器人最新消息」（Go `rememberLatestBotGroupMessageInGroup`，
/// `delete_group_msg.go:211-223`；活路径调用点 `outbound_bridge.go:251-256` 与 legacy
/// `send_group_msg.go:488/704/757/866/971`、`send_group_msg_raw.go:314/375/422/480`）。
/// `delete_group_msg` 缺 `message_id` 时靠它定位撤回目标——没有这条记录，Go 会回
/// 「未找到机器人在群 … 发送的最后一条消息」而 Rust 只能永远报「缺少 message_id」。
///
/// 与 Go 同标准的三点：只在**群目标**且 message_id 非空时写；键用反查后的
/// `group_openid`（Go 在回执前把 GroupID 覆写成真实 OpenID）；写失败只告警，
/// 不改变发送结果（Go 的 `StoreLatestMsgID` 同样吞错）。
fn remember_latest_bot_group_message(
    context: &ActionContext,
    target: &SendTarget,
    group_openid: &str,
    message_id: &str,
) {
    if !matches!(target, SendTarget::Group(_)) || message_id.is_empty() {
        return;
    }
    let Some(idmap) = context.idmap() else {
        return;
    };
    if let Err(err) = idmap.store_latest_bot_msg_id(group_openid, message_id) {
        tracing::warn!(
            group = %group_openid,
            message_id = %message_id,
            error = %err,
            "记录机器人最新消息失败，delete_group_msg 缺参撤回可能定位不到目标"
        );
    }
}

/// 发送成功后的 echo 回写（Go `StoreCacheInMemory`）：失败只告警，不改变发送结果。
fn record_sent_message(echo: Option<&EchoStore>, message_id: &str) {
    let Some(echo) = echo else {
        return;
    };
    if message_id.is_empty() {
        tracing::warn!("deferred 发送成功但上游未返回 message_id，跳过 echo 回写");
        return;
    }
    if let Err(err) = echo.store_cache_in_memory(message_id) {
        tracing::warn!(
            message_id = %message_id,
            error = %err,
            "deferred 发送成功后写 echo 缓存失败"
        );
    }
}

/// 被动回复身份：Go `send_group_msg.go:207-331` / `send_private_msg.go:319-355` 解析出的
/// `messageID` / `eventID`，对同一次发送的每条消息生效。
#[derive(Debug, Clone, Default, PartialEq, Eq)]
struct Passive {
    /// 被动回复的 `msg_id`（懒消息池 / echo 映射表的命中值）；`None` 即主动推送。
    msg_id: Option<String>,
    /// 主动消息的 `event_id`；与 `msg_id` 互斥（有前者就不带后者）。
    event_id: Option<String>,
}

/// 计划里的 `[CQ:active]` 存在位（Go `foundItems["active"]`；只有 `active_type` /
/// `active_sub_type` 时不算）。
fn active_marker(plan: &OutboundPlan) -> bool {
    plan.active.as_ref().is_some_and(|active| active.active)
}

/// 按 Go 的先后顺序确定本次发送的 `msg_id` / `event_id`（语义见 [`Passive`]）。
///
/// 顺序（群 / 私聊同构，差异逐条标注）：
/// 1. 懒消息池：群有 `user_id` 上下文查 v2，否则 v1；私聊只有 v1（Go `GetLazyMessagesId*`）。
/// 2. 池里没命中 → 请求 `echo` 当键查 `msg_id` 表（Go `GetMsgIDByKey(echoStr)`）。
/// 3. 仍空 → 「群 × 用户」/ 收件人键查表（Go `GetMessageIDByUseridAndGroupid` /
///    `GetMessageIDByUseridOrGroupid`）。
/// 4. 群特例：没有 `user_id` 上下文（Rust 侧也没有 CQ 派生的 `event_id`）时，缓存里的
///    `msg_id` 已过期 → 清空走主动推送（Go `send_group_msg.go:308-312`）。
/// 5. `[CQ:active]` 标记：`msg_id` / `event_id` 双清（强制主动推送）；`[CQ:reply]` 的凭据
///    在 [`compose`] 里后写覆盖回来，`params.message_id` 的那份由规划阶段丢弃。
/// 6. 结果是 `"2000"`：`msg_id` 清空、回填可用的 `event_id`，尽量不消耗主动次数。
///
/// 未装配 echo（[`DeferredDeps::echo`] 为 `None`）时整段跳过，行为与接线前一致。
fn resolve_passive(
    context: &ActionContext,
    plan: &SendRequest,
    deps: &DeferredDeps<'_>,
    openid: &str,
) -> Passive {
    let Some(echo) = deps.echo else {
        return Passive::default();
    };
    let settings = context.config().snapshot();
    let app_id = settings.get_app_id().to_string();
    let given = plan.target.id();
    let user = plan.echo_context.user_id.as_deref();
    let group = matches!(plan.target, SendTarget::Group(_));

    let mut msg_id = String::new();
    if settings.get_lazy_message_id() {
        msg_id = lazy_message_id(echo, plan, given, openid);
    }
    if msg_id.is_empty()
        && let Some(key) = plan.echo_context.echo_key.as_deref()
    {
        msg_id = echo.get_msg_id_by_key(key);
    }
    if msg_id.is_empty() {
        msg_id = match (group, user) {
            // 群 × 用户：入站按虚拟号写键，客户端传的也正是它；原始 OpenID 兜底一次
            (true, Some(user)) => first_message_id(
                echo,
                &[
                    format!("{app_id}_{given}_{user}"),
                    format!("{app_id}_{openid}_{user}"),
                ],
            ),
            _ => first_message_id(
                echo,
                &[format!("{app_id}_{given}"), format!("{app_id}_{openid}")],
            ),
        };
    }
    if group && !msg_id.is_empty() && user.is_none() {
        msg_id.clear();
    }

    // `[CQ:active]`：强制主动推送。Go 私聊把这一步放在 "2000" 分支之后，但主动标记本来就会
    // 连 `event_id` 一起清空，先后顺序的最终结果相同。
    let active = active_marker(&plan.message.plan);
    let mut event_id = String::new();
    if active {
        msg_id.clear();
    } else if msg_id == DEFAULT_MESSAGE_ID {
        msg_id.clear();
        event_id = event_id_for(
            echo,
            &app_id,
            group,
            given,
            openid,
            settings.get_string_ob11(),
        );
    }

    Passive {
        msg_id: (!msg_id.is_empty()).then_some(msg_id),
        event_id: (!event_id.is_empty()).then_some(event_id),
    }
}

/// 按顺序取第一个非空的 `msg_id` 表值（键已含 `app_id` 前缀）。
fn first_message_id(echo: &EchoStore, keys: &[String]) -> String {
    keys.iter()
        .map(|key| echo.get_msg_id_by_key(key))
        .find(|id| !id.is_empty())
        .unwrap_or_default()
}

/// 懒消息池取值：群有 `user_id` 上下文查 v2、否则 v1；私聊只有 v1。
///
/// 池按客户端可见的 ID 写键（虚拟号；`string_action` 时再补原始 OpenID 键），所以先用调用方
/// 传来的原样 ID，没命中且它与真实 OpenID 不同时再试一次。
fn lazy_message_id(echo: &EchoStore, plan: &SendRequest, given: &str, openid: &str) -> String {
    let user = plan.echo_context.user_id.as_deref();
    let group = matches!(plan.target, SendTarget::Group(_));
    let lookup = |key: &str| match (group, user) {
        (true, Some(user)) => echo.get_lazy_messages_id_v2(key, user),
        _ => echo.get_lazy_messages_id(key),
    };
    let id = lookup(given);
    if id != DEFAULT_MESSAGE_ID || openid == given {
        return id;
    }
    lookup(openid)
}

/// Go `GetEventIDByUseridOrGroupid{,-v2}`：群按 `string_ob11` 选键（关闭时先虚拟号、再原始
/// OpenID 兜底），私聊一律用真实 OpenID（Go 那边已先把 `user_id` 反查成 OpenID，`IsOpenID`
/// 恒真，等价于 v2 分支）。
fn event_id_for(
    echo: &EchoStore,
    app_id: &str,
    group: bool,
    given: &str,
    openid: &str,
    string_ob11: bool,
) -> String {
    let mut keys = Vec::with_capacity(2);
    if group && !string_ob11 && given != openid {
        keys.push(format!("{app_id}_{given}"));
    }
    keys.push(format!("{app_id}_{openid}"));
    keys.iter()
        .map(|key| echo.get_event_id_by_key(key))
        .find(|id| !id.is_empty())
        .unwrap_or_default()
}

/// 把被动身份写到一条待发消息上，并给它分一个 `msg_seq`。
///
/// - `msg_id` 已存在（`[CQ:reply]` 反查出的真实消息 ID）时不覆盖，并清掉 `event_id`
///   （Go 的「二选一」：回复分支写 `MsgID` 后紧跟 `EventID = ""`）。
/// - `msg_seq` 用**递增**版（Go `IncrementMappingSeq(messageID)`），键就是解析出的 `msg_id`：
///   同一回复链的多段回复复用同一 `msg_id`，seq 连续递增才不会撞 40054005（Issue #19）。
///   自带 `msg_seq` 的形态（流式分片按自己的序号走）保持原值。
fn stamp_message(body: &mut MessageToCreate, passive: &Passive, echo: Option<&EchoStore>) {
    if body.msg_id.is_none() {
        body.msg_id.clone_from(&passive.msg_id);
    }
    if body.msg_id.is_some() {
        body.event_id = None;
    } else if body.event_id.is_none() {
        body.event_id.clone_from(&passive.event_id);
    }
    let Some(echo) = echo else {
        return;
    };
    if body.msg_seq.is_none() {
        let key = passive.msg_id.as_deref().unwrap_or_default();
        body.msg_seq = Some(u32::try_from(echo.next_mapping_seq(key)).unwrap_or_default());
    }
}

/// 把一条待发送消息合成 **一条或多条** [`MessageToCreate`]（文本 + reply + media + 键盘 /
/// 输入状态 / 流式）。
///
/// 返回 `(首条, 后续条, 降级清单)`：markdown / 卡片与媒体同现、或多段纯媒体时，首条带走
/// `msg_type` 与正文 / 键盘，其余每个媒体段各一条 `msg_type=7`（Go
/// `handlers/send_group_msg.go:606-613` 先发 markdown / card 条、`:787-802` 再把每个媒体段
/// 各发一条）；单段媒体只有首条、后续为空。`[CQ:input_notify]` 拆双发时首条是通知、
/// 后续条是正文。
///
/// 第三个返回值是**降级清单**：媒体段准备 / 上传失败时该段被丢弃、错误文本进清单
/// （Go 的「记录日志后照常下发 ok 回执」）。清单非空即本次回执要回
/// `message_id 0` + 错误文案（见 [`execute_report`]）；
/// 卡片非法与 reply 不可解析**不**进清单——那两项 Go 连 `message` 都不写，只留 WARN。
///
/// `openid` 由调用方从 `target` 还原：媒体上传要按群 / C2C 选端点，两者都要它。
///
/// # Errors
/// markdown 里的 `at` 虚拟号无法反查、单聊专属段（`input_notify` / `stream`）出现在群聊，
/// 或消息含本阶段仍不支持的段。
pub async fn compose(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    message: &MessageOut,
    deps: &DeferredDeps<'_>,
) -> Result<(MessageToCreate, Vec<MessageToCreate>, Vec<String>)> {
    if let Some(kind) = unsupported_segment(&message.plan) {
        return Err(Error::Protocol(format!(
            "deferred 发送暂不支持 {kind} 段：{message:?}"
        )));
    }
    let mut out = MessageToCreate::default();
    // Go：`[CQ:reply]` → `msg_id`（被动回复）。事件 ID 不在计划里，不必与 `event_id` 互斥。
    //
    // `[CQ:active]` 不在这里挡：Go 先清 `messageID` / `eventID`（`send_private_msg.go:360-365`、
    // `send_group_msg.go:314-316`），随后 `[CQ:reply]` 已经落进 `foundItems`，再**后写**覆盖回去
    // （私聊 `:447-449`，群聊 `:411-424` / `:662-675`）。计划里还剩 `reply_msg_id` 就说明凭据来自
    // `[CQ:reply]`；来自 `params.message_id` 的那份已在规划阶段按同一顺序丢弃
    // （`gensokyo_actions::send::apply_raw_message_id`）。
    // Go `applyGroupReply` / `applyPrivateReply`：反查不到、或虚拟号归属的会话与本次发送目标
    // 不一致（群消息 id 用到私聊会撞上游 40034138「引用消息越权」）时**丢弃 message_reference
    // 继续发**，只留 WARN——不再让 reply 把整条消息打成失败。
    if let Some(reply) = &message.plan.reply_msg_id
        && let Some(ref_id) = resolve_reply_for_send(context, deps.echo, target, openid, reply)
    {
        // Go `handlers/reply_helpers.go:21-26` + `send_group_msg.go:415-419`：被引用消息登记过
        // REFIDX 时 `message_reference.message_id` 用它（引用非机器人消息只认它），`msg_id`
        // 始终是真实消息 ID；查不到 REFIDX 时回退真实 ID。
        let ref_idx = deps
            .echo
            .map_or_else(String::new, |echo| echo.get_ref_idx(&ref_id));
        out.message_reference = Some(MessageReference {
            message_id: if ref_idx.is_empty() {
                ref_id.clone()
            } else {
                ref_idx
            },
            ignore_get_message_error: false,
        });
        out.msg_id = Some(ref_id);
    }

    // `[CQ:input_notify]`：Go 先发 `msg_type=6` 通知、正文再照常走文本路径
    // （`send_private_msg.go:473-477`）。这里同样拆成两条上游消息——通知当首条、正文与其余
    // 内容当后续条，回执取后发的那条（Go 的 `retmsg` 也被文本路径覆盖）。
    if let Some(notify) = &message.plan.input_notify {
        let body = compose_input_notify(target, notify, out.msg_id.clone())?;
        let mut rest_plan = message.plan.clone();
        rest_plan.input_notify = None;
        let rest = MessageOut {
            plan: rest_plan,
            ..message.clone()
        };
        if !has_sendable_content(&rest) {
            return Ok((body, Vec::new(), Vec::new()));
        }
        // async fn 直接 await 自身递归没有有限 future 尺寸，必须装箱
        let (primary, extras, degraded) =
            Box::pin(compose(context, target, openid, &rest, deps)).await?;
        let mut tail = Vec::with_capacity(extras.len() + 1);
        tail.push(primary);
        tail.extend(extras);
        return Ok((body, tail, degraded));
    }
    // 流式消息独占整条消息：msg_type=2 + stream 带不了正文与媒体，Go 发完流式就 return
    if let Some(stream) = &message.plan.stream {
        return compose_stream(context, target, &message.plan, stream, message, out.msg_id)
            .map(|body| (body, Vec::new(), Vec::new()));
    }

    // markdown 载荷存在就一定走 markdown 分支（正文让位），前缀整体按 markdown 语境渲染：
    // Go 也在拼前缀前对 messageText 跑一遍 `ResolveMarkdownAtMentions`（`send_group_msg.go:556`）
    let at_tag = if message.plan.markdown.is_empty() {
        AtTag::Text
    } else {
        AtTag::Markdown
    };
    let mut rendered = render_text(context, message, at_tag)?;
    // QQ 音乐：先查曲目再拼消息（Go `parseQQMuiscMDData`）。查询失败只降级成分享文案
    // （Go 那边返回 nil、整条消息被丢掉），并 `warn` 留下线索。
    let mut music = None;
    if let Some(id) = message.plan.qqmusic.first() {
        match compose_music(context, deps, id).await {
            Ok(body) => music = Some(body),
            Err(err) => {
                tracing::warn!(music = %id, error = %err, "QQ 音乐查询失败，降级为分享文案");
                rendered = music_share_text(&rendered, id);
            }
        }
    }
    if let Some(mut markdown) = compose_markdown(context, &message.plan, &rendered)? {
        // 正文里的本地图片换引用（Go `ResolveMarkdownImages`）；失败保留原引用
        if let Some(content) = markdown.content.take() {
            markdown.content = Some(resolve_markdown_images(context, deps.hosting, &content).await);
        }
        // markdown 胜 card，文本让位：msg_type=2 只认 markdown.content
        out.content = None;
        out.msg_type = Some(msg_type::MARKDOWN);
        out.markdown = Some(markdown);
        out.keyboard = compose_keyboard(context, target, openid, &message.plan)?;
        // 其余媒体各一条 msg_type=7：单条消息只有一个 media 槽，只能拆；音乐同样自成一条
        let (mut media_extras, degraded) =
            compose_media_extras(context, target, openid, &message.plan, deps).await;
        let mut extras: Vec<MessageToCreate> = music.into_iter().collect();
        extras.append(&mut media_extras);
        return Ok((out, extras, degraded));
    }
    // 卡片非法（缺 title / description / url / pic、非 https、超长、与 @全员 同现）按 Go
    // `send_group_msg.go:620-623`「pic 或 url 为空，跳过卡片消息发送」的降级标准处理：丢卡片、
    // 正文照常发、只留 WARN，不再整条回 1400。
    let card = match compose_card(context, deps.hosting, &message.plan, &rendered).await {
        Ok(card) => card,
        Err(err) => {
            tracing::warn!(error = %err, "[cq:card] 卡片字段非法，已丢弃卡片并继续发送正文（Go 同口径）");
            None
        }
    };
    if let Some(card) = card {
        // 卡片独占正文：官方要求 msg_type=8 时 content 为空
        out.content = None;
        out.msg_type = Some(msg_type::CARD);
        out.card = Some(card);
        out.keyboard = compose_keyboard(context, target, openid, &message.plan)?;
        // 卡片胜出只改本轮消息体：Go 的 card 分支（`send_group_msg.go:742-783`）之后
        // foundItems 循环照旧把每个媒体段各发一条（`:787-802`）
        let (mut media_extras, degraded) =
            compose_media_extras(context, target, openid, &message.plan, deps).await;
        let mut extras: Vec<MessageToCreate> = music.into_iter().collect();
        extras.append(&mut media_extras);
        return Ok((out, extras, degraded));
    }
    if !rendered.is_empty() {
        out.content = Some(rendered);
    }
    out.keyboard = compose_keyboard(context, target, openid, &message.plan)?;
    let mut music_bodies = Vec::new();
    if out.content.is_none() {
        // 只有音乐时它自己就是主消息（Go 的 qqmusic 分支：msg_type=2 + 自带键盘）。独立
        // `[CQ:keyboard]` 与音乐键盘抢同一个字段（Go 会另发一条），这里明确拒绝而不是静默丢
        if let Some(body) = music.take() {
            if !message.plan.keyboard.is_empty() {
                return Err(Error::Protocol(
                    "[CQ:music] 不能同时带 [CQ:keyboard]：音乐消息自带播放 / 点歌按钮".to_owned(),
                ));
            }
            out.msg_type = Some(msg_type::MARKDOWN);
            out.markdown = body.markdown;
            out.keyboard = body.keyboard;
        }
    } else {
        // 有正文时音乐另起一条（Go 先发文本条，再在 foundItems 循环里发音乐条）
        music_bodies.extend(music);
    }
    // 单条消息只有一个 media 槽：多段媒体一段一条（Go 的 foundItems 循环把每个 URL 单独
    // 塞进 `singleItem` 再发一条，`send_group_msg.go:787-802`）。首段留在本条（正文 / 键盘
    // 都挂在这里），其余各自成条；纯媒体时它就是主消息，音乐已占主消息时媒体全部另起
    let (mut bodies, degraded) =
        compose_media_extras(context, target, openid, &message.plan, deps).await;
    if !bodies.is_empty() && (out.content.is_some() || out.markdown.is_none()) {
        out.media = bodies.remove(0).media;
        out.msg_type = Some(msg_type::RICH_MEDIA);
    }
    music_bodies.extend(bodies);
    Ok((out, music_bodies, degraded))
}

/// 拆掉独占段后还剩可发内容（正文 / markdown / 卡片 / 键盘 / 音乐 / 回复 / 媒体 / 流式）。
///
/// `[CQ:input_notify]` 拆双发时用它判断「通知之外还有没有正文要发」。
fn has_sendable_content(message: &MessageOut) -> bool {
    let plan = &message.plan;
    !message.text.trim().is_empty()
        || !plan.markdown.is_empty()
        || !plan.card.is_empty()
        || !plan.keyboard.is_empty()
        || !plan.qqmusic.is_empty()
        || plan.reply_msg_id.is_some()
        || plan.stream.is_some()
        || has_media(plan)
}

/// 计划里是否有任何媒体段。
fn has_media(plan: &OutboundPlan) -> bool {
    !plan.images.is_empty()
        || !plan.records.is_empty()
        || !plan.videos.is_empty()
        || !plan.files.is_empty()
}

/// `plan.markdown` → markdown 消息体：**只取 `content`**。
///
/// `template_id` / `custom_template_id` 官方已标注废弃（出站不再构造）；载荷里带了也不读，
/// 缺 `content` 直接 `1400`。多份 markdown 取第一份（与 card 标准一致）。
///
/// `content` 的层级按 [`markdown_content`] 的顺序找（顶层 → `markdown` → `data.markdown` →
/// `data.data.markdown`），现场载荷的双层包装才能解出正文。
///
/// 组装顺序与 Go 一致：先反查 union、把正文里的 `[CQ:at,qq=数字]` 换成 `qqbot-at-user`
/// 标签（`ResolveMarkdownAtMentions`），**再**把整段文本前置到正文头部（步骤 2）。文本侧的
/// @ 也由 `ResolveMarkdownAtMentions` 处理（`send_group_msg.go:556`），本仓在 [`render_text`]
/// 的 `AtTag::Markdown` 分支里直接产出同一形态——两边先解析再拼，与 Go 同序且同标签。
fn compose_markdown(
    context: &ActionContext,
    plan: &OutboundPlan,
    rendered_text: &str,
) -> Result<Option<Markdown>> {
    let Some(payload) = plan.markdown.first() else {
        return Ok(None);
    };
    let value = payload.decode()?;
    let Some(content) = markdown_content(&value) else {
        return Err(Error::Protocol(
            "markdown 载荷缺少 content（已尝试 content / markdown.content / \
             data.markdown.content / data.data.markdown.content）：模板消息已废弃，\
             只支持原生 markdown 内容"
                .to_owned(),
        ));
    };
    // Go `send_group_msg.go:1531-1533`：`union_id` 打开时先把正文里的 union 反查回原始
    // OpenID，**再**走 `ResolveMarkdownAtMentions`——顺序不能反：`[CQ:at]` 生成的就是
    // 原始 OpenID，反查放在它后面等于对刚写好的值再做一次无意义查找。
    let content = if context.config().snapshot().get_union_id() {
        replace_union_at_user(&content)
    } else {
        content
    };
    let content = render_markdown(context, &content)?;
    // 步骤 2（`send_group_msg.go:557-562`）：整条文本前置到正文头部——官方 md 把整条消息按
    // md 语法渲染，前缀不并进来就随 `content` 清空一起丢失。文本为空（md-only）时跳过拼接，
    // 避免产出前导换行（Go :559）。
    let prefix = strip_markdown_codes(rendered_text);
    let content = if prefix.is_empty() {
        content
    } else {
        // 前缀与正文可能各带一个 @全员 标签：合并后收敛成一个（Go 会连发两个，本仓契约只留一个）
        at_everyone::dedupe_tag(&format!("{prefix}\n{content}"))
    };
    Ok(Some(Markdown::content(content)))
}

/// 正文里的 `<qqbot-at-user id="union" />` → 原始 OpenID
/// （Go `mdutil.ReplaceQQBotAtUserIDUnionToRaw`）。
///
/// `union_id` 模式下列给客户端的是 union，而 QQ 的 markdown @ 只认原始 OpenID。反查 miss
/// 原样保留（Go 同标准）：这张表只装"近期活跃的群成员"，冷启动或未入站的用户必然 miss，
/// 此时把 union 写进标签至少不会比改写前更差。
///
/// 单遍扫描，只动 `qqbot-at-user id="…"` 这一种标签，其余字节逐字保留（不重转义 `[` `]`，
/// 否则会破坏 `[文本](链接)`）；不完整的标签把剩余部分原样写回（与 Go 的 `break` 一致）。
fn replace_union_at_user(content: &str) -> String {
    const PREFIX: &str = "<qqbot-at-user id=\"";
    if !content.contains(PREFIX) {
        return content.to_owned();
    }
    let mut out = String::with_capacity(content.len());
    let mut from = 0;
    while let Some(offset) = content[from..].find(PREFIX) {
        let id_start = from + offset + PREFIX.len();
        let Some(len) = content[id_start..].find('"') else {
            // 不完整标签：剩余原样写回
            break;
        };
        let union = &content[id_start..id_start + len];
        out.push_str(&content[from..id_start]);
        match UnionCache::shared().id(union) {
            Some(raw) => out.push_str(&raw),
            None => out.push_str(union),
        }
        // 结束引号随下一轮的 `content[from..]` 一起写出
        from = id_start + len;
    }
    out.push_str(&content[from..]);
    out
}

/// 剔除文本里的 `[CQ:markdown,…]` 标记（Go 步骤 3 的正则 `\[CQ:markdown,[^\]]*\]`，
/// `send_group_msg.go:563-565`）。
///
/// 命中 markdown 槽位的码在解析期已从正文摘除，这里兜底的是仍留在文本里的残码：前置进
/// markdown 正文后会被当成字面 CQ 码渲染。未闭合的 `[CQ:markdown,` 不算标记（Go 正则也
/// 不匹配），原样保留。
fn strip_markdown_codes(text: &str) -> String {
    const OPEN: &str = "[CQ:markdown,";
    if !text.contains(OPEN) {
        return text.to_owned();
    }
    let mut out = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(start) = rest.find(OPEN) {
        out.push_str(&rest[..start]);
        let code = &rest[start..];
        let Some(close) = code.find(']') else {
            out.push_str(code);
            return out;
        };
        rest = &code[close + 1..];
    }
    out.push_str(rest);
    out
}

/// markdown 正文里的 `[CQ:at,qq=…]` → 官方 `qqbot-at-user` 标签（Go `ResolveMarkdownAtMentions`）。
///
/// markdown 只认 `<qqbot-at-user id="OpenID" />`，文本那套 `<@openid>` 在 markdown 里不会
/// 渲染成 @。数字虚拟号必须经 idmap 反查到真实 OpenID；反查失败直接 `1400`——Go 这里会原样
/// 留着 CQ 码（等于发一段不可渲染的文本），Rust 侧不静默。
/// 匹配范围与 Go `cqAtNumRe` 的 `(\d+)` 一致：`qq` 不是纯数字（空值 / 32 位 openid / 缺 `qq` /
/// `[CQ:at,foo]`）一律原样保留 CQ 码，不反查、不改写；`at` 后带空白但取值是纯数字的写法
/// （`[CQ:at ,qq=1]`）照常解析。
/// 文本路径相反，原样透传（见 [`render_text`]）。
///
/// 只替换 at 段，其余字节原样保留：不重新转义 `[` `]`，否则会破坏 `[文本](链接)` 语法。
fn render_markdown(context: &ActionContext, content: &str) -> Result<String> {
    // 统一转成后再去重：字面标签与 `[CQ:at,qq=all]` 统一转成后是同一个标签，留两个会重复 @
    let normalized = at_everyone::dedupe_tag(&at_everyone::normalize(content));
    let Some(first) = at_everyone::find_at_code(&normalized, 0) else {
        return Ok(normalized);
    };
    let mut out = String::with_capacity(normalized.len());
    out.push_str(&normalized[..first]);
    let mut from = first;
    loop {
        let Some(start) = at_everyone::find_at_code(&normalized, from) else {
            out.push_str(&normalized[from..]);
            return Ok(out);
        };
        out.push_str(&normalized[from..start]);
        let after = &normalized[start..];
        let Some(end) = after.find(']') else {
            // 未闭合的 at 段按原文保留（与 normalize 的 malformed 分支一致）
            out.push_str(after);
            return Ok(out);
        };
        let code = &after[..=end];
        // Go 只认 `qq=(\d+)`：非纯数字的 CQ 码原样留在正文里（不反查、不替换、不报错）
        let Some(id) = at_everyone::at_mention_id(code).filter(|id| is_numeric_qq(id)) else {
            out.push_str(code);
            from = start + end + 1;
            continue;
        };
        let openid = context.resolve_openid("qq", id, "user_openid")?;
        out.push_str(&qqbot_at_user(&openid));
        from = start + end + 1;
    }
}

/// 官方 markdown @ 标签（Go `ResolveMarkdownAtMentions` 的最终形态）。
fn qqbot_at_user(openid: &str) -> String {
    format!("<qqbot-at-user id=\"{openid}\" />")
}

/// `qq` 取值是否命中 Go `cqAtNumRe` 的 `(\d+)`：非空且全是 ASCII 数字。
///
/// 空值、负数、32 位 openid 都不算——这些形态在 Go 侧正则根本不匹配，CQ 码原样留在正文。
fn is_numeric_qq(id: &str) -> bool {
    !id.is_empty() && id.bytes().all(|b| b.is_ascii_digit())
}

/// Markdown 正文里的本地图片 → 可公网访问的引用（Go `ResolveMarkdownImages`）。
///
/// 只替换 **URL**：`![alt #480px #640px](path)` 的 alt 与尺寸语法、`[text](path)` 的链接
/// 文本、`<img>` 的其余属性都逐字节保留——与 Go 的两条正则同标准：
///
/// - `(!?)\[([^\]]*)\]\(([^)]+)\)`（`!?` 让普通 `[text](path)` 也参与转换）
/// - `(?i)(<img\b[^>]*?\bsrc=)(["']?)([^"'\s>]+)([^>]*>)`
///
/// 分流照 Go：`http(s)://` / `data:` / `qqbot-media://` 原样；其余当本地路径读字节、嗅探
/// 格式后按 `oss_type` 选上传链（见 [`resolve_url`]）。**任一步失败保留原引用**：一张坏
/// 图片不能拖死整条消息。刻意差异：`mqqapi://` 等自定义 scheme 同样原样保留、不参与本地
/// 解析（Go 侧是否同标准待查）。
///
/// 两遍扫描（先 markdown 链接、后 HTML img）与 Go 一致；workspace 没有 `regex` 依赖，
/// 为两条正则引入外部依赖不值得，这里用等价的手写扫描（见 [`markdown_link_urls`] /
/// [`html_img_urls`]）。
async fn resolve_markdown_images(
    context: &ActionContext,
    hosting: &HostingRuntime,
    content: &str,
) -> String {
    let content = rewrite_urls(content, markdown_link_urls(content), context, hosting).await;
    rewrite_urls(&content, html_img_urls(&content), context, hosting).await
}

/// 一处待改写的 URL 在原文里的字节区间（`[start, end)`）。
struct UrlSpan {
    start: usize,
    end: usize,
}

/// 按 `spans` 逐个改写 URL；[`resolve_url`] 返回 `None` 时保留原引用。
async fn rewrite_urls(
    content: &str,
    spans: Vec<UrlSpan>,
    context: &ActionContext,
    hosting: &HostingRuntime,
) -> String {
    let mut out = String::with_capacity(content.len());
    let mut cursor = 0;
    for span in spans {
        out.push_str(&content[cursor..span.start]);
        match resolve_url(context, hosting, &content[span.start..span.end]).await {
            Some(url) => out.push_str(&url),
            None => out.push_str(&content[span.start..span.end]),
        }
        cursor = span.end;
    }
    out.push_str(&content[cursor..]);
    out
}

/// Markdown 链接 / 图片里 URL 的位置：`(!?)\[([^\]]*)\]\(([^)]+)\)` 的等价扫描。
///
/// `!?` 只是可选前缀，不改变 URL 区间，因此扫描只看 `[…](…)`：alt 到第一个 `]` 为止
/// （字符类不含 `]`，正则无路可退），URL 从 `(` 之后到下一个 `)`，且至少一个字符。
fn markdown_link_urls(content: &str) -> Vec<UrlSpan> {
    let mut spans = Vec::new();
    let mut index = 0;
    while let Some(open) = content[index..].find('[').map(|offset| index + offset) {
        let Some(close) = content[open + 1..]
            .find(']')
            .map(|offset| open + 1 + offset)
        else {
            break;
        };
        // `](` 必须紧邻；否则正则从下一个字节重新尝试
        if !content[close + 1..].starts_with('(') {
            index = open + 1;
            continue;
        }
        let start = close + 2;
        let Some(end) = content[start..].find(')').map(|offset| start + offset) else {
            break;
        };
        if end == start {
            // `()` 空 URL 不满足 `[^)]+`
            index = open + 1;
            continue;
        }
        spans.push(UrlSpan { start, end });
        index = end + 1;
    }
    spans
}

/// HTML `<img … src=…>` 里 URL 的位置：
/// `(?i)(<img\b[^>]*?\bsrc=)(["']?)([^"'\s>]+)([^>]*>)` 的等价扫描。
fn html_img_urls(content: &str) -> Vec<UrlSpan> {
    let bytes = content.as_bytes();
    let mut spans = Vec::new();
    let mut index = 0;
    while let Some(open) = find_ascii_ci(content, b"<img", index) {
        // `<img\b`：后面紧跟单词字符（`<imgx`）不算标签
        let after = open + 4;
        if bytes.get(after).copied().is_some_and(is_word_byte) {
            index = open + 1;
            continue;
        }
        // `[^>]*?` 不跨 `>`：`src=` 只在当前标签内找，标签在第一个 `>` 处闭合
        let Some(tag_end) = content[after..].find('>').map(|offset| after + offset) else {
            break;
        };
        let Some(src) = find_src_attr(bytes, after, tag_end) else {
            index = open + 1;
            continue;
        };
        let mut start = src + 4;
        if bytes
            .get(start)
            .is_some_and(|byte| *byte == b'"' || *byte == b'\'')
        {
            start += 1;
        }
        let mut end = start;
        while let Some(byte) = bytes.get(end).copied() {
            if byte == b'"' || byte == b'\'' || byte == b'>' || byte.is_ascii_whitespace() {
                break;
            }
            end += 1;
        }
        if end == start {
            // `src=""` / `src=>`：`[^"'\s>]+` 不匹配空值
            index = open + 1;
            continue;
        }
        spans.push(UrlSpan { start, end });
        index = tag_end + 1;
    }
    spans
}

/// `[from, to)` 里第一个 `src=`（ASCII 大小写不敏感），要求前面是边界（`\b`）。
fn find_src_attr(bytes: &[u8], from: usize, to: usize) -> Option<usize> {
    // `[^>]*?` 至少要吃掉一个字符：`<imgsrc=` 里 `g` 与 `s` 之间没有边界
    let mut index = from + 1;
    while index + 4 <= to {
        if bytes[index..index + 4].eq_ignore_ascii_case(b"src=") && !is_word_byte(bytes[index - 1])
        {
            return Some(index);
        }
        index += 1;
    }
    None
}

/// ASCII 大小写不敏感查找（`(?i)`）。
fn find_ascii_ci(haystack: &str, needle: &[u8], from: usize) -> Option<usize> {
    let bytes = haystack.as_bytes();
    let last = bytes.len().checked_sub(needle.len())?;
    (from..=last).find(|&index| bytes[index..index + needle.len()].eq_ignore_ascii_case(needle))
}

/// 正则 `\b` / `\w` 的 ASCII 标准。
fn is_word_byte(byte: u8) -> bool {
    byte.is_ascii_alphanumeric() || byte == b'_'
}

/// 一处引用 → 本地路径（Go `trimFilePrefix` + `safeLocalPath`）。
///
/// 安全标准与 Go 一致，**不额外加根目录白名单**：拒绝含 `..` 的路径、统一转绝对路径；
/// 百分号解码只在 `file://` 形态下做（[`MediaSource::parse`] 已实现同一套校验，裸路径
/// 不解码也就不存在 `%2e%2e` 绕过）。
fn local_media_path(raw: &str) -> Option<PathBuf> {
    if raw.starts_with(FILE_PREFIX) {
        return match MediaSource::parse(raw) {
            Ok(MediaSource::File(path)) => Some(path),
            _ => None,
        };
    }
    if raw.is_empty() || raw.contains("..") {
        return None;
    }
    std::path::absolute(raw).ok()
}

/// 一处本地引用（markdown 图片 / 卡片 `pic_url`）→ 公网 URL；`None` 表示保留原引用。
///
/// 带 URI scheme 的引用不参与本地解析：`file://` 是合法本地引用，仍走下面的本地链；其余
/// 自定义 scheme（如 NoneBot 插件的 `mqqapi://…`）静默保留——喂进本地读取只会刷 WARN。
/// 刻意差异：Go 侧是否同标准待查。
///
/// 按 `oss_type` 选上传链（Go `resolveLocalImageMedia` → `images.UploadBase64ImageToServer`）：
/// - `7`（ChatGLM）：官方素材库，产出 `qqbot-media://` 引用；
/// - `4~6` / `8~10`：图床后端，产出 CDN URL（[`HostingRuntime::upload`]）；
/// - `1~3`：内置云 OSS（腾讯云 COS / 百度云 BOS / 阿里云 OSS），产出对象存储 URL
///   （[`HostingRuntime::upload_oss`]）；
/// - `0`：Go 走 `localUploadBehavior`——把图片 POST 给本机（或 lotus）的 `/uploadpic` 换公网
///   URL；Rust 侧没有这个端点，保留原引用并提示一次。
async fn resolve_url(
    context: &ActionContext,
    hosting: &HostingRuntime,
    raw: &str,
) -> Option<String> {
    // Go 同标准：远端地址、内联数据、已是素材引用的都原样保留（远端稳定化不在本阶段）
    if raw.starts_with("http://")
        || raw.starts_with("https://")
        || raw.starts_with("data:")
        || raw.starts_with(gensokyo_actions::MEDIA_REFERENCE_PREFIX)
    {
        return None;
    }
    // 自定义 scheme（如 NoneBot 插件的 `mqqapi://…`）不是本地路径：静默保留原引用，不进
    // 本地读取（Go 侧是否同标准待查）；`file://` 豁免、仍走下面的本地链。盘符路径 / UNC /
    // Unix 绝对路径都不含 `://`，不会被误拦。
    if let Some((scheme, _)) = raw.split_once("://") {
        let is_uri_scheme = scheme.starts_with(|c: char| c.is_ascii_alphabetic())
            && scheme
                .bytes()
                .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'+' | b'-' | b'.'));
        if is_uri_scheme && !scheme.eq_ignore_ascii_case("file") {
            return None;
        }
    }
    // 0（本地上传）与越界值两条链都不是：保留原引用
    let oss_type = context.config().snapshot().get_oss_type();
    let hosting_kind = HostingKind::from_oss_type(oss_type);
    let oss_kind = OssKind::from_oss_type(oss_type);
    if hosting_kind.is_none() && oss_kind.is_none() {
        if oss_type == 0 {
            warn_local_upload_unavailable();
        }
        return None;
    }
    let Some(path) = local_media_path(raw) else {
        tracing::warn!(url = %raw, "本地图片路径未通过安全校验，保留原引用");
        return None;
    };
    let bytes = match tokio::fs::read(&path).await {
        Ok(bytes) => bytes,
        Err(err) => {
            tracing::warn!(
                path = %path.display(),
                error = %err,
                "本地图片读取失败，保留原引用"
            );
            return None;
        }
    };
    // 1~3：内置云 OSS 直传。Go 这条分支不做格式嗅探（对象 key 写死 `.jpg`），这里也不做。
    if let Some(kind) = oss_kind {
        let config = crate::hosting::oss_config_from_settings(&context.config().snapshot());
        return match hosting.upload_oss(kind, &config, &bytes).await {
            Ok(url) => Some(url),
            Err(err) => {
                warn_oss_failure(kind, &path, &err);
                None
            }
        };
    }
    let Some(image) = sniff_image(&bytes) else {
        tracing::warn!(path = %path.display(), "本地图片格式无法识别，保留原引用");
        return None;
    };
    let extension = match image {
        ImageKind::Png => "png",
        ImageKind::Jpeg => "jpg",
        ImageKind::Gif => "gif",
        ImageKind::WebP => "webp",
        ImageKind::Bmp => "bmp",
    };
    // Go `uploadImageBytesToMediaStore` 的文件名是 `<source>.<ext>`，Markdown 侧 source = "markdown"
    let file_name = format!("markdown.{extension}");
    // 走到这里只可能是图床（1~3 已在上面返回）
    let kind = hosting_kind?;
    if kind == HostingKind::ChatGlm {
        // `validate_image_upload` 只收 png / jpeg / gif / webp（Go `sniffMediaImageFormat` 同）
        if image == ImageKind::Bmp {
            tracing::warn!(path = %path.display(), "本地图片是 BMP，素材库不收，保留原引用");
            return None;
        }
        return match upload_bytes_to_media_store(context.api(), &bytes, &file_name, image.mime())
            .await
        {
            Ok(uploaded) => Some(uploaded.url),
            Err(err) => {
                tracing::warn!(
                    path = %path.display(),
                    error = %err,
                    "本地图片上传素材库失败，保留原引用"
                );
                None
            }
        };
    }
    let config = crate::hosting::config_from_settings(&context.config().snapshot());
    match hosting.upload(kind, &config, &bytes, &file_name).await {
        Ok(url) => Some(url),
        Err(err) => {
            warn_hosting_failure(kind, &path, &err);
            None
        }
    }
}

/// 图床上传失败的告警：缺凭据（配置问题）只喊一次，其余错误逐图喊（带路径，便于排障）。
fn warn_hosting_failure(kind: HostingKind, path: &std::path::Path, err: &gensokyo_media::Error) {
    if matches!(err, gensokyo_media::Error::HostingConfig(_)) {
        static WARNED: Once = Once::new();
        WARNED.call_once(|| {
            tracing::warn!(
                provider = kind.provider_name(),
                error = %err,
                "图床缺少必要配置，markdown 本地图片保留原引用"
            );
        });
        return;
    }
    tracing::warn!(
        provider = kind.provider_name(),
        path = %path.display(),
        error = %err,
        "本地图片图床上传失败，保留原引用"
    );
}

/// 内置云 OSS 上传失败的告警：缺凭据 / 审核未实现（配置或能力问题）只喊一次，
/// 其余错误逐图喊（带路径，便于排障）。
fn warn_oss_failure(kind: OssKind, path: &std::path::Path, err: &gensokyo_media::Error) {
    if matches!(err, gensokyo_media::Error::HostingConfig(_)) {
        static WARNED: Once = Once::new();
        WARNED.call_once(|| {
            tracing::warn!(
                provider = kind.name(),
                error = %err,
                "内置云 OSS 不可用（配置缺失或能力未实现），markdown 本地图片保留原引用"
            );
        });
        return;
    }
    tracing::warn!(
        provider = kind.name(),
        path = %path.display(),
        error = %err,
        "本地图片内置云 OSS 上传失败，保留原引用"
    );
}

/// `oss_type=0`（Go `localUploadBehavior`）在 Rust 侧没有落地条件：Go 把 base64 图片 POST 给
/// 本机或 lotus 的 `/uploadpic` 换公网 URL，本仓既无该端点也没有 lotus 通道。
fn warn_local_upload_unavailable() {
    static WARNED: Once = Once::new();
    WARNED.call_once(|| {
        tracing::warn!(
            "oss_type=0（本地上传）在 Rust 侧未实现：缺少 /uploadpic 端点，markdown 本地图片保留原引用"
        );
    });
}

/// `plan.card` → 图文卡片：`{type:"tuwen", content:{title,description,url,pic_url}}`。
///
/// `pic_url` 按 Go `resolveCardPic` 处理：`http(s)` 原样保留；其余（本地路径）先走统一上传链
/// （[`resolve_url`]，按 `oss_type` 选内置 OSS / 图床 / 素材库）换成公网 URL，失败保留原值并
/// `warn`。四字段官方校验（title 1~50、description 1~200、url / pic_url https 且 ≤1024）在
/// [`MessageCardContent::validate`]；四项缺一或任一字段非法都 `1400`。
/// 多份 card 只发第一份（与 Go 的第一份语义一致）。
async fn compose_card(
    context: &ActionContext,
    hosting: &HostingRuntime,
    plan: &OutboundPlan,
    rendered_text: &str,
) -> Result<Option<MessageCard>> {
    let Some(payload) = plan.card.first() else {
        return Ok(None);
    };
    // 卡片独占正文（msg_type=8 时 content 必须为空）：@全员 标签无处安放，直接 1400，
    // 而不是清空正文后静默丢标签（还白占当天额度）
    if at_everyone::contains_tag(rendered_text) {
        return Err(Error::Protocol(
            "卡片消息不能同时 @全员：msg_type=8 的正文会被清空，标签无法投递".to_owned(),
        ));
    }
    let fields = payload.fields()?;
    // Go `resolveCardPic`：空串 / http(s) 原样；本地路径上传后换公网 URL；失败保留原值
    let pic = match fields.pic {
        Some(pic) => Some(resolve_url(context, hosting, &pic).await.unwrap_or(pic)),
        None => None,
    };
    let content = MessageCardContent {
        title: fields.title,
        description: fields.desc,
        url: fields.url,
        pic_url: pic,
    };
    content
        .validate()
        .map_err(|err| Error::Protocol(format!("卡片字段非法（retcode 1400）: {err}")))?;
    Ok(Some(MessageCard::tuwen(content)))
}

/// 输入状态通知的缺省持续秒数（Go `sendInputNotify` 里的 `inputSecond = 60`）。
const INPUT_NOTIFY_DEFAULT_SECONDS: i64 = 60;

/// 流式消息 `stream.state`：续写（`start` / `mid`）。
const STREAM_STATE_CONTINUE: i64 = 1;

/// 流式消息 `stream.state`：结束（`finish`）。
const STREAM_STATE_FINISH: i64 = 10;

/// `permission.type` 的「所有人」取值：C2C 单聊唯一受支持的按钮权限。
const KEYBOARD_PERMISSION_ALL: i64 = 2;

/// `specify_user_ids` 里的占位符：出站前换成对话对方的真实 OpenID。
const KEYBOARD_PLACEHOLDER_USER_ID: &str = "__USER_ID__";

/// markdown 内嵌键盘 / `[CQ:keyboard,data=…]` → `keyboard` 字段（与 text / markdown / card 同条发送）。
///
/// 取用顺序照 Go（`applyPrivateMarkdownKeyboard` / `applyGroupMarkdownKeyboard`）：markdown
/// 内嵌的 keyboard 优先，它缺省时才用独立 `[CQ:keyboard]`；两者都不动 `msg_type`（键盘是加性
/// 字段，不参与 msg_type 的优先级）。`foundItems["keyboard"]` 已是 JSON 串（协议层把对象 /
/// `base64://` 统一转成 JSON），多份只发第一份（与 markdown / card 同标准）。
/// 非 JSON / 非对象一律 `1400`：Go 那边是静默不挂键盘，Rust 侧不吞用户配置。
///
/// 挂上前先做两件统一转成：**虚拟号转 OpenID**（群聊 / C2C 都做，Go 在解析阶段
/// `ResolveKeyboardVirtualIDs` → `idmap.ResolveOriginalID`，见 [`resolve_keyboard_virtual_ids`]），
/// 再对 **C2C 目标** 统一转成（Go `NormalizeC2CKeyboardPermission` /
/// `ResolvePlaceholderUserIDs`）：`__USER_ID__` → 对方 OpenID，`permission.type` 非 2 一律
/// 置 2（0 指定用户 / 1 仅管理者 / 3 指定身份组在单聊都会被服务端拒绝，单聊只有对话双方，
/// 权限限制没有意义），`specify_user_ids` 等其余字段原样保留。群聊保留插件原始类型，
/// 占位符也不解析——与 Go 群侧标准一致（已登记的差异）。两步与 Go 同序（虚拟号早于占位符与
/// 类型统一转成），且互不覆盖：解析结果是 32 位 OpenID，非数字，占位符替换也碰不到它。
fn compose_keyboard(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    plan: &OutboundPlan,
) -> Result<Option<Value>> {
    let mut keyboard = match plan.markdown.first().and_then(MarkdownPayload::keyboard) {
        Some(embedded) if embedded.is_object() => embedded,
        _ => {
            let Some(payload) = plan.keyboard.first() else {
                return Ok(None);
            };
            let value: Value = serde_json::from_str(&payload.raw)
                .map_err(|error| Error::Protocol(format!("keyboard 载荷不是合法 JSON: {error}")))?;
            if !value.is_object() {
                return Err(Error::Protocol("keyboard 载荷不是 JSON 对象".to_owned()));
            }
            value
        }
    };
    resolve_keyboard_virtual_ids(context, &mut keyboard);
    if matches!(target, SendTarget::Private(_)) {
        replace_user_id_placeholder(&mut keyboard, openid);
        normalize_c2c_permission(&mut keyboard);
    }
    Ok(Some(keyboard))
}

/// 遍历 keyboard 里所有能承载按钮的位置：顶层 `content.rows`、`keyboard.content.rows`、
/// `keyboard.rows`、顶层 `rows`（Go `parseMDData` 的六种形态里除两种纯模板 `id` 形态外的全部）。
///
/// 上游请求体保持插件原样，所以这里不把形态改写成 `content.rows`，只把四处按钮都交给 `visit`。
/// 缺 `action.permission` 的按钮由调用方跳过。
fn for_each_keyboard_button(keyboard: &mut Value, mut visit: impl FnMut(&mut Value)) {
    const ROW_PATHS: [&str; 4] = [
        "/content/rows",
        "/keyboard/content/rows",
        "/keyboard/rows",
        "/rows",
    ];
    for path in ROW_PATHS {
        let Some(rows) = keyboard.pointer_mut(path).and_then(Value::as_array_mut) else {
            continue;
        };
        for row in rows.iter_mut() {
            let Some(buttons) = row.get_mut("buttons").and_then(Value::as_array_mut) else {
                continue;
            };
            for button in buttons.iter_mut() {
                visit(button);
            }
        }
    }
}

/// `specify_user_ids` 里的数字虚拟号 → 真实 OpenID（Go `ResolveKeyboardVirtualIDs` →
/// `idmap.ResolveOriginalID`）。
///
/// 逐个值：非数字（含已是 OpenID 的 32 位串、`__USER_ID__` 占位符）原样保留；数字经 idmap
/// 反查（[`IdMapStore::retrieve_row_by_id`](gensokyo_storage::IdMapStore::retrieve_row_by_id)，
/// 等价 Go `RetrieveRealValuev2` + identityDB 兜底扫描，两者 Rust 侧已合并在同一实现里）；
/// 未登记的数字同样原样保留——QQ 侧匹配不上只会拒绝点击，改坏插件的字面值更糟。未装配 idmap
/// 时整步跳过。覆盖 [`for_each_keyboard_button`] 列出的四种 `rows` 位置（Go 在解析阶段先统一转成
/// 形态再统一转换，Rust 不改写形态、直接遍历四处），模板形态（只有 `id`）没有客户端
/// `specify_user_ids`，与 Go 一致不处理。群聊 `permission.type=0` 要的正是真实 OpenID，所以
/// 两种目标都做（Go 在解析阶段做，早于任何类型统一转成）；解析结果非数字，与 `__USER_ID__` 替换 /
/// 类型统一转成叠加幂等。
fn resolve_keyboard_virtual_ids(context: &ActionContext, keyboard: &mut Value) {
    let Some(idmap) = context.idmap() else {
        return;
    };
    for_each_keyboard_button(keyboard, |button| {
        let Some(ids) = button
            .pointer_mut("/action/permission/specify_user_ids")
            .and_then(Value::as_array_mut)
        else {
            return;
        };
        for id in ids {
            let Some(text) = id.as_str() else {
                continue;
            };
            let Ok(vuin) = text.parse::<i64>() else {
                continue;
            };
            match idmap.retrieve_row_by_id(vuin) {
                Ok(openid) if !openid.is_empty() => *id = Value::String(openid),
                Ok(_) | Err(_) => {}
            }
        }
    });
}

/// `specify_user_ids` 里的 `__USER_ID__` → 对话对方的真实 OpenID（Go `ResolvePlaceholderUserIDs`）。
fn replace_user_id_placeholder(keyboard: &mut Value, openid: &str) {
    if openid.is_empty() {
        return;
    }
    for_each_keyboard_button(keyboard, |button| {
        let Some(ids) = button
            .pointer_mut("/action/permission/specify_user_ids")
            .and_then(Value::as_array_mut)
        else {
            return;
        };
        for id in ids {
            if id.as_str() == Some(KEYBOARD_PLACEHOLDER_USER_ID) {
                *id = Value::String(openid.to_owned());
            }
        }
    });
}

/// `permission.type` 非 2 一律置 2，其余字段原样保留（Go `NormalizeC2CKeyboardPermission`）。
fn normalize_c2c_permission(keyboard: &mut Value) {
    for_each_keyboard_button(keyboard, |button| {
        let Some(permission) = button
            .pointer_mut("/action/permission")
            .and_then(Value::as_object_mut)
        else {
            return;
        };
        // Go 的 `Permission.Type` 缺省即 0（指定用户），与显式 0 同样统一转成
        if permission.get("type").and_then(Value::as_i64) != Some(KEYBOARD_PERMISSION_ALL) {
            permission.insert("type".to_owned(), json!(KEYBOARD_PERMISSION_ALL));
        }
    });
}

/// `[CQ:input_notify]` → `msg_type=6` + `input_notify`（仅单聊）。
///
/// 官方只有 C2C 支持输入状态，群聊一律 `1400`。`msg_type` 只能取一个值，正文 / 媒体 /
/// markdown / 卡片 / 键盘都带不进去——所以 Go 的做法是**发两条**：先 `msg_type=6` 通知，
/// 再照常发正文（`send_private_msg.go:473-477`）。[`compose`] 同样把通知当首条、正文当后续条，
/// 一条回执（取后发的正文那条）。
fn compose_input_notify(
    target: &SendTarget,
    notify: &InputNotifyPayload,
    msg_id: Option<String>,
) -> Result<MessageToCreate> {
    if matches!(target, SendTarget::Group(_)) {
        return Err(Error::Protocol(
            "[CQ:input_notify] 只有单聊支持（官方 msg_type=6 仅 C2C）".to_owned(),
        ));
    }
    Ok(MessageToCreate {
        msg_type: Some(msg_type::INPUT_NOTIFY),
        input_notify: Some(InputNotify {
            input_type: notify.kind,
            input_second: notify.second.unwrap_or(INPUT_NOTIFY_DEFAULT_SECONDS),
        }),
        msg_id,
        ..MessageToCreate::default()
    })
}

/// `[CQ:stream]` → `msg_type=2` + `stream`（仅单聊的流式消息，Go `MessageSSE` 标准）。
///
/// Go 的 SSE 分支（`handlers/send_private_msg_sse.go`）把正文塞进 `markdown.content`、
/// 阶段写进 `stream.state`：`start` / `mid` 是 1（续写），`finish` 是 10（结束）。
/// `mid` / `finish` 缺 `id`（首片返回的 `stream_msg_id`）与**未知阶段**（`type` 缺省 / 非
/// start、mid、finish）在进本函数之前就被跳过（[`execute_inner`] 的 stream 闸门，Go
/// `send_private_msg.go:124-175` 的 switch 无命中 / `:141-142` 同标准）。
///
/// 群聊目标的载荷在 [`execute_inner`] 里已被 [`resolve_group_stream`] 剥掉（Go 群链没有 stream
/// 消费者），下面那条 `1400` 与 `StreamKind::Other` 的 `1400` 都是防御：本函数只被
/// [`compose`] 调用，正常路径到不了。
fn compose_stream(
    context: &ActionContext,
    target: &SendTarget,
    plan: &OutboundPlan,
    stream: &StreamPayload,
    message: &MessageOut,
    msg_id: Option<String>,
) -> Result<MessageToCreate> {
    if matches!(target, SendTarget::Group(_)) {
        return Err(Error::Protocol(
            "[CQ:stream] 只有单聊支持流式消息".to_owned(),
        ));
    }
    if !plan.markdown.is_empty()
        || !plan.card.is_empty()
        || !plan.keyboard.is_empty()
        || !plan.qqmusic.is_empty()
        || has_media(plan)
    {
        return Err(Error::Protocol(
            "[CQ:stream] 不能与 markdown / 卡片 / 键盘 / 音乐 / 媒体同条发送（流式消息自带正文与 msg_type=2）"
                .to_owned(),
        ));
    }
    let state = match &stream.kind {
        StreamKind::Start | StreamKind::Mid => STREAM_STATE_CONTINUE,
        StreamKind::Finish => STREAM_STATE_FINISH,
        StreamKind::Other(kind) => {
            return Err(Error::Protocol(format!(
                "[CQ:stream] 未知阶段 {kind}（只支持 start / mid / finish）"
            )));
        }
    };
    let mut out = MessageToCreate {
        msg_type: Some(msg_type::MARKDOWN),
        msg_id,
        ..MessageToCreate::default()
    };
    if !message.text.trim().is_empty() {
        // 流式正文走 markdown 通道：`[CQ:at]` 要转成 `<qqbot-at-user>` 才渲染
        let content = if message.auto_escape {
            message.text.clone()
        } else {
            render_markdown(context, &message.text)?
        };
        out.markdown = Some(Markdown::content(content));
    }
    out.stream = Some(StreamSse {
        state,
        index: stream.index.unwrap_or(0),
        id: stream.id.clone(),
    });
    Ok(out)
}

/// QQ 音乐歌曲详情响应上限：2MB（Go `maxQQMusicResponseBytes = 2 << 20`）。
const QQ_MUSIC_MAX_RESPONSE_BYTES: usize = 2 << 20;

/// 专辑封面 CDN 前缀（Go `parseQQMuiscMDData` 的 `T002R180x180M000` 拼接）。
const QQ_MUSIC_COVER_PREFIX: &str = "https://y.gtimg.cn/music/photo_new/T002R180x180M000";

/// 专辑封面尺寸：`T002R180x180M000` 这一档固定 180x180（Go 现查 `GetImageDimensions`，结果
/// 相同但多一次网络请求；这里直接取 CDN 固定的尺寸）。
const QQ_MUSIC_COVER_SIZE_PX: u32 = 180;

/// 播放页跳转前缀（Go `jumpURL`，中间拼 `track_info.mid`）。
const QQ_MUSIC_JUMP_PREFIX: &str = "https://i.y.qq.com/v8/playsong.html?platform=11&appshare=android_qq&appversion=10030010&hosteuin=oKnlNenz7i-s7c**&songmid=";

/// 播放页跳转后缀。
const QQ_MUSIC_JUMP_SUFFIX: &str = "&type=0&appsongtype=1&_wv=1&source=qq&ADTAG=qfshare";

/// `songinfo.data.track_info` 里出站要用的字段（Go 用 gjson 逐字段取，缺失按空串）。
struct MusicTrack {
    mid: String,
    name: String,
    singer: String,
    album_mid: String,
}

/// `[CQ:music,type=qq,id=…]` → `msg_type=2` 的 markdown + 键盘（Go `parseQQMuiscMDData`）。
///
/// 查询经 [`DeferredDeps::media`] 的下载 seam（生产是 `gensokyo_media::HttpTransport`，单测
/// 注入假传输），失败由调用方降级成分享文案。只取第一首，与 Go
/// `foundItems["qqmusic"][0]` 同标准。
async fn compose_music(
    context: &ActionContext,
    deps: &DeferredDeps<'_>,
    id: &str,
) -> Result<MessageToCreate> {
    let track = fetch_music_track(deps, id).await?;
    let settings = context.config().snapshot();
    Ok(MessageToCreate {
        msg_type: Some(msg_type::MARKDOWN),
        markdown: Some(Markdown::content(music_markdown(&track))),
        keyboard: Some(music_keyboard(&track.mid, settings.get_music_prefix())),
        ..MessageToCreate::default()
    })
}

/// 查 QQ 音乐歌曲详情（Go `FetchSongDetail` + `QQMusicSongInfo`）。
///
/// 字段缺失按空串（gjson 标准），只有 `track_info` 不存在才算「歌曲不存在」。
async fn fetch_music_track(deps: &DeferredDeps<'_>, id: &str) -> Result<MusicTrack> {
    let url = format!(
        "https://u.y.qq.com/cgi-bin/musicu.fcg?format=json&inCharset=utf8&outCharset=utf-8&notice=0&platform=yqq.json&needNewCode=0&data={{\"comm\":{{\"ct\":24,\"cv\":0}},\"songinfo\":{{\"method\":\"get_song_detail_yqq\",\"param\":{{\"song_type\":0,\"song_mid\":\"\",\"song_id\":{id}}},\"module\":\"music.pf_song_detail_svr\"}}}}"
    );
    let fetched = deps.media.fetch(&MediaRef::Url(url)).await?;
    if fetched.bytes.len() > QQ_MUSIC_MAX_RESPONSE_BYTES {
        return Err(Error::Network(format!(
            "QQ 音乐响应超过 {QQ_MUSIC_MAX_RESPONSE_BYTES} 字节"
        )));
    }
    let value: Value = serde_json::from_slice(&fetched.bytes)
        .map_err(|err| Error::Network(format!("QQ 音乐响应不是合法 JSON: {err}")))?;
    let Some(track) = value.pointer("/songinfo/data/track_info") else {
        return Err(Error::Network(
            "QQ 音乐没有返回 track_info（歌曲不存在）".to_owned(),
        ));
    };
    let field = |path: &str| {
        track
            .pointer(path)
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned()
    };
    Ok(MusicTrack {
        mid: field("/mid"),
        name: field("/name"),
        singer: field("/singer/0/name"),
        album_mid: field("/album/mid"),
    })
}

/// 曲目 → 原生 markdown：封面 + 曲名 / 歌手（对应 Go 模板的 `img_url` + `text_end`）。
fn music_markdown(track: &MusicTrack) -> String {
    let size = QQ_MUSIC_COVER_SIZE_PX;
    let cover = format!("{QQ_MUSIC_COVER_PREFIX}{}.jpg", track.album_mid);
    format!(
        "![图片 #{size}px #{size}px]({cover})\r{}\r{}",
        track.name, track.singer
    )
}

/// 音乐键盘（Go `createMusicKeyboard`）：两个按钮同处一行。
///
/// 按钮结构逐字段照 Go `keyboard.Button` 的序列化结果（`anchor` / `enter` / `reply` 是 Go
/// 结构的零值常量，照样带）；第二个按钮是指令类型，`data` = `music_prefix` + 空格，用户点一下
/// 就能接着输入歌名。
fn music_keyboard(mid: &str, music_prefix: &str) -> Value {
    let jump = format!("{QQ_MUSIC_JUMP_PREFIX}{mid}{QQ_MUSIC_JUMP_SUFFIX}");
    let button = |label: &str, visited: &str, kind: u32, data: &str| {
        json!({
            "render_data": {"label": label, "visited_label": visited, "style": 1},
            "action": {
                "type": kind,
                "permission": {"type": 2},
                "data": data,
                "unsupport_tips": "请升级新版手机QQ",
                "anchor": 0,
                "enter": false,
                "reply": false
            }
        })
    };
    json!({
        "content": {
            "rows": [{
                "buttons": [
                    button("立刻播放", "已播放", 0, &jump),
                    button("我也要点歌", "再次点歌", 2, &format!("{music_prefix} ")),
                ]
            }]
        }
    })
}

/// 查询失败时的降级正文：分享文案接在正文之后（Go 在这里整条丢弃）。
fn music_share_text(rendered: &str, id: &str) -> String {
    let share = format!("分享一首 QQ 音乐：{id}");
    if rendered.is_empty() {
        share
    } else {
        format!("{rendered}\n{share}")
    }
}

/// 正文里的 `AppID → BotID`（Go `transformMessageTextAt` / `transformMessageTextAtNoGroupID`，
/// `message_parser.go:1669-1683` / `:1704-1718`）。
///
/// OneBot 客户端用 `app_id` 认机器人，QQ 上游要的是真实 ID，所以正文里以 `app_id` 写的
/// 纯文本在发送前换成 BotID（频道 bot 需要「自己 at 自己」的场景靠它）。CQ 码区间整段跳过
/// （Go 用 `[CQ:[^\]]*]` 占位再还原），否则 `[CQ:at,qq=<app_id>]` 这类参数会被改写。
///
/// `do_not_replace_appid` 为真、BotID 未取到、或 BotID 与 AppID 相同时原样返回。`auto_escape`
/// 的正文不进这里（[`render_text`] 先返回），保持「原样发送」的既有标准。
fn replace_app_id<'a>(context: &ActionContext, text: &'a str) -> Cow<'a, str> {
    let settings = context.config().snapshot();
    if settings.get_do_not_replace_appid() {
        return Cow::Borrowed(text);
    }
    let app_id = settings.get_app_id().to_string();
    let Some(bot_id) = context
        .bot_id()
        .filter(|id| !id.is_empty() && *id != app_id.as_str())
    else {
        return Cow::Borrowed(text);
    };
    if !text.contains(&app_id) {
        return Cow::Borrowed(text);
    }
    Cow::Owned(replace_outside_cq_codes(text, &app_id, bot_id))
}

/// 只替换 CQ 码之外的 `needle`，CQ 码逐字节原样保留。
///
/// 等价 Go 的占位符方案（`cqAnyRe` = `\[CQ:[^\]]*\]`）：未闭合的 `[CQ:` 在 Go 里不算 CQ 码，
/// 这里同样按普通文本处理，不把其后整段当成码。
fn replace_outside_cq_codes(text: &str, needle: &str, replacement: &str) -> String {
    let mut out = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(start) = rest.find("[CQ:") {
        out.push_str(&rest[..start].replace(needle, replacement));
        let code = &rest[start..];
        let Some(close) = code.find(']') else {
            out.push_str(&code.replace(needle, replacement));
            return out;
        };
        out.push_str(&code[..=close]);
        rest = &code[close + 1..];
    }
    out.push_str(&rest.replace(needle, replacement));
    out
}

/// @ 段的最终形态：普通正文用 Go `resolvePlainTextAtMentions` 的三段式（`@用户名 ` /
/// `<@openid> ` / 空串），markdown 语境用官方 `<qqbot-at-user id="…" />`。
#[derive(Clone, Copy)]
enum AtTag {
    Text,
    Markdown,
}

/// 文本主体 → v2 `content`：`[CQ:at,qq=数字]` 转 `at_tag` 形态的 @ 标签，`qq=all` / `everyone`
/// 转 @全员标签，`qq` 非纯数字的 at 段与其余 CQ 码保持原样。
///
/// markdown 语境（文本与 `[CQ:markdown]` 同现，整段文本并进正文头部）必须产出
/// `<qqbot-at-user>`：Go 在拼前缀前对 messageText 跑一遍 `ResolveMarkdownAtMentions`
/// （`send_group_msg.go:556`），前缀与正文因此是同一套标签。
///
/// **只有纯数字 `qq` 才反查**（Go `cqAtNumRe` 的 `(\d+)`）：非纯数字（缺 `qq` / 空值 /
/// 32 位 openid / `[CQ:at,foo]`）原样透传，不报错也不删除（与 Go 两条渲染函数的
/// `return m` 一致）；`at` 后带空白但取值是纯数字的写法照常反查。数字虚拟号文本路径反查失败
/// **整段删除**（Go `resolvePlainTextAtMentions` 的 `return ""`），见 [`text_at_mention`]；
/// markdown 语境与 markdown **正文**相反，保留原文 / `1400`，见 [`render_markdown`]。
/// 这里按 at 段切原文再逐段渲染，而不是整条过一遍 `cqcode::parse`：解析器会丢掉
/// `[CQ:at,foo]` 里那个不成对的参数，重新序列化后就吐不出原文了。
fn render_text(context: &ActionContext, message: &MessageOut, at_tag: AtTag) -> Result<String> {
    if message.auto_escape {
        return Ok(message.text.clone());
    }

    let text = replace_app_id(context, &message.text);
    let text: &str = text.as_ref();
    let mut out = String::with_capacity(text.len());
    let mut from = 0;
    while let Some(start) = at_everyone::find_at_code(text, from) {
        let after = &text[start..];
        let Some(end) = after.find(']') else {
            // 未闭合的 at 段：剩余部分按原文处理（与 `normalize` 的 malformed 分支一致）
            out.push_str(&render_plain(&text[from..]));
            return Ok(at_everyone::dedupe_tag(&out));
        };
        let code = &after[..=end];
        out.push_str(&render_plain(&text[from..start]));
        match at_everyone::at_mention_id(code) {
            // @全员 是另一套标签，`all` / `everyone` 大小写不敏感（Go 同样认 `ALL`）
            Some(id) if at_everyone::is_everyone_id(id) => out.push_str(at_everyone::TAG),
            // 文本走 Go `resolvePlainTextAtMentions` 的三段式，markdown 只认官方标签
            // （Go `ResolveMarkdownAtMentions`，反查失败 `return m` 保留 CQ 原文）
            Some(id) if is_numeric_qq(id) => match at_tag {
                AtTag::Text => out.push_str(&text_at_mention(context, id)),
                AtTag::Markdown => match context.resolve_openid("qq", id, "user_openid") {
                    Ok(openid) => out.push_str(&qqbot_at_user(&openid)),
                    Err(err) => {
                        tracing::warn!(%id, error = %err, "markdown @ 反查失败，保留 CQ 原文");
                        out.push_str(code);
                    }
                },
            },
            // 非纯数字 `qq`（空值 / 32 位 openid）与缺 `qq`：原样透传——Go 的 `cqAtNumRe`
            // 只认 `qq=(\d+)`，其余形态它一个字节都不动
            _ => out.push_str(code),
        }
        from = start + end + 1;
    }
    out.push_str(&render_plain(&text[from..]));
    // 字面标签与 CQ 写法可能同时出现，收敛成一个
    Ok(at_everyone::dedupe_tag(&out))
}

/// 文本路径的一个 `[CQ:at,qq=数字]` → Go `resolvePlainTextAtMentions` 的三段式：
/// ① 用户名缓存（入站群消息写入，`IdMapStore` 的 10 分钟 TTL 表，键是虚拟用户号）命中 →
/// `@用户名 `；② 缓存未命中但 idmap 能反查到 OpenID → `<@openid> `；③ 两者都拿不到 →
/// 空串，整段删除（Go 的 `return ""`，不把不可渲染的 CQ 码发给上游）。
/// 两处都带尾空格，与 Go 的 `return "@" + username + " "` / `"<@" + realID + "> "` 逐字节一致。
fn text_at_mention(context: &ActionContext, id: &str) -> String {
    let name = id
        .parse::<i64>()
        .ok()
        .and_then(|vuin| context.idmap().and_then(|idmap| idmap.get_user_name(vuin)))
        .filter(|name| !name.is_empty());
    if let Some(name) = name {
        return format!("@{name} ");
    }
    match context.resolve_openid("qq", id, "user_openid") {
        Ok(openid) => format!("<@{openid}> "),
        Err(err) => {
            tracing::warn!(%id, error = %err, "文本 @ 反查失败，按 Go 口径删除该段");
            String::new()
        }
    }
}

/// 一段不含 at 段（或含不了 at 段）的文本：走一次 CQ 解析，文本段取原文，其余码段透传原文。
fn render_plain(text: &str) -> String {
    let mut out = String::with_capacity(text.len());
    for segment in cqcode::parse(text) {
        match segment.kind.as_str() {
            "text" => out.push_str(segment.text_content().unwrap_or_default()),
            // 非 at 段是纯透传：输出 parse 的原文切片（自产段回退规范化序列化）。
            // 走 to_cq() 的规范化形态会改写用户「段名后/键值两侧空白」等字节（Major 修复）
            _ => out.push_str(&segment.raw_or_cq()),
        }
    }
    out
}

/// `[CQ:reply]` 目标 → 上游真实消息 ID。
///
/// 字符串形态（32 位 OpenID / flag 型 ID）本身就是真实 ID，直接使用；数字形态是 OneBot
/// 虚拟消息编号，按两条来源依次反查：
/// 1. idmap（入站消息经 [`gensokyo_storage::IdMapStore::store_cache`] 登记，Go
///    `RetrieveRowByCachev2`），值为 `"<群号> <消息ID>"` 时取最后一段；
/// 2. echo 行号反表（本进程发送成功的消息经 [`EchoStore::store_cache_in_memory`] 登记）。
///
/// 都查不到说明引用的是别的进程 / 已过期的 ID——报错说明原因，由
/// [`resolve_reply_for_send`] 折成「丢弃引用继续发」。
pub(crate) fn resolve_reply(
    context: &ActionContext,
    echo: Option<&EchoStore>,
    reply: &Ob11Id,
) -> Result<String> {
    if let Some(raw) = reply.as_str() {
        if raw.trim().is_empty() {
            return Err(Error::Protocol("[CQ:reply] 的 id 为空".to_owned()));
        }
        return Ok(raw.to_owned());
    }
    let row = reply
        .as_i64()
        .ok_or_else(|| Error::Protocol(format!("[CQ:reply] 的 id 非法: {reply}")))?;

    if let Some(idmap) = context.idmap() {
        match idmap.retrieve_row_by_cache(row) {
            Ok(real) => {
                let real = last_token(&real);
                if !real.is_empty() {
                    return Ok(real);
                }
                tracing::debug!(row, "idmap 反查到空消息 ID，继续查 echo");
            }
            // 未登记 / 已过期都按「查不到」处理，继续走 echo
            Err(err) if err.is_not_found() => {}
            Err(err) => return Err(Error::Storage(format!("reply 反查 idmap 失败: {err}"))),
        }
    }

    if let Some(real) =
        echo.and_then(|echo| echo.get_cache_id_from_memory_by_row_id(&row.to_string()))
        && !real.trim().is_empty()
    {
        return Ok(real);
    }

    Err(Error::Protocol(format!(
        "[CQ:reply,id={row}] 无法还原成真实消息 ID（idmap / echo 均未命中）：\
         请改用真实消息 ID，或确认被引用的消息未被清理"
    )))
}

/// `[CQ:reply]` 的发送期标准：解析得到真实消息 ID 就用它，否则**丢弃引用继续发**。
///
/// 与 Go 的两处早退逐条对应（都只记日志、不设 `MessageReference`）：
/// - 私聊目标的**归属校验**（`handlers/send_private_msg.go:applyPrivateReply:787-802`）：虚拟
///   号反查出的归属身份必须等于本次私聊对方，否则上游会回 40034138「引用消息越权」——
///   群消息 id 用到私聊正是这条；归属反查失败与不一致都直接丢弃引用；
/// - 反查失败（`outbound_bridge.go:applyGroupReply:941-944` 的 `err != nil || realReplyID == ""`）：
///   只 warn，正文照发。
///
/// 返回值 `None` 表示「本条消息不带 reply」，不再让 [CQ:reply] 把整条消息打成失败。
fn resolve_reply_for_send(
    context: &ActionContext,
    echo: Option<&EchoStore>,
    target: &SendTarget,
    openid: &str,
    reply: &Ob11Id,
) -> Option<String> {
    // 只有数字虚拟号能做归属校验；32 位 / flag 形态本身就是真实 ID，Go 那边也不查归属
    if matches!(target, SendTarget::Private(_))
        && let Some(row) = reply.as_i64()
        && let Some(idmap) = context.idmap()
    {
        match idmap.retrieve_row_by_id(row) {
            Ok(owner) if owner == openid => {}
            Ok(owner) => {
                tracing::warn!(
                    row,
                    owner = %owner,
                    target = %openid,
                    "[CQ:reply] 跳过引用：归属与本次私聊目标不一致（跨会话引用，丢弃 message_reference）"
                );
                return None;
            }
            Err(err) => {
                tracing::warn!(
                    row,
                    error = %err,
                    "[CQ:reply] 归属反查失败，丢弃 message_reference 继续发送"
                );
                return None;
            }
        }
    }
    match resolve_reply(context, echo, reply) {
        Ok(real) => Some(real),
        Err(err) => {
            tracing::warn!(error = %err, "[CQ:reply] 引用目标无法还原，丢弃 message_reference 继续发送");
            None
        }
    }
}

/// idmap 里有的记录形如 `"<群号> <消息ID>"`（Go `StoreCachev2`），取最后一段。
fn last_token(raw: &str) -> String {
    raw.split_whitespace().last().unwrap_or_default().to_owned()
}

/// `MediaToCreate.media` 的段类型。
#[derive(Clone, Copy)]
enum MediaKind {
    /// 图片（`file_type=1`）。
    Image,
    /// 语音（`file_type=3`）。
    Record,
    /// 视频（`file_type=2`）。
    Video,
    /// 文件（`file_type=4`）。
    File,
}

impl MediaKind {
    /// 日志 / 降级文案里的段名（Go 按 foundItems 的 key 打印，如 `url_image`）。
    const fn name(self) -> &'static str {
        match self {
            Self::Image => "图片",
            Self::Record => "语音",
            Self::Video => "视频",
            Self::File => "文件",
        }
    }

    /// 上游 `file_type`。
    const fn file_type(self) -> u32 {
        match self {
            Self::Image => file_type::IMAGE,
            Self::Record => file_type::VOICE,
            Self::Video => file_type::VIDEO,
            Self::File => file_type::FILE,
        }
    }
}

/// 计划里的媒体段逐段展开成消息体：每个媒体段一条 `msg_type=7`。
///
/// 单条消息只有一个 `media` 槽，因此 markdown / 卡片与媒体同现、以及纯多段媒体，都靠
/// 这个函数把后面的段拆出来。Go 的 foundItems 循环把每个 URL 单独塞进 `singleItem` 再发
/// 一条（`handlers/send_group_msg.go:787-802`），私聊同构（`send_private_msg.go:596-611`）。
/// 拆出来的条不带正文 / reply / 键盘：Go 那三样只挂首条那轮（`:815` / `:831-843`）。
///
/// **单个媒体段失败不失败整条消息**：Go `send_group_msg.go:888-898` 在富媒体上传失败时只
/// `mylog.Printf`，随后照常回 `retcode 0` 的回执（`data.message_id 0` + 上游错误文案）。
/// 这里同标准：丢该段、ERROR 日志、错误文本进降级清单返回。
async fn compose_media_extras(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    plan: &OutboundPlan,
    deps: &DeferredDeps<'_>,
) -> (Vec<MessageToCreate>, Vec<String>) {
    let mut extras = Vec::new();
    let mut degraded = Vec::new();
    for (kind, reference, file_name) in media_candidates(plan) {
        match compose_single_media(context, target, openid, kind, reference, file_name, deps).await
        {
            Ok(media) => extras.push(MessageToCreate {
                msg_type: Some(msg_type::RICH_MEDIA),
                media: Some(media),
                ..MessageToCreate::default()
            }),
            Err(err) => {
                report_degraded(kind.name(), &err);
                degraded.push(err.to_string());
            }
        }
    }
    (extras, degraded)
}

/// 计划里的媒体段按段序展开成扁平清单：图片 → 语音 → 视频 → 文件。
///
/// Go 按 `foundItems` 的 map 顺序遍历（每次发送顺序随机）；这里固定成计划顺序，多图时
/// 发出的次序可复现。
fn media_candidates(plan: &OutboundPlan) -> Vec<(MediaKind, &MediaRef, Option<&str>)> {
    let mut candidates = Vec::new();
    candidates.extend(
        plan.images
            .iter()
            .map(|media| (MediaKind::Image, media, None)),
    );
    candidates.extend(
        plan.records
            .iter()
            .map(|media| (MediaKind::Record, media, None)),
    );
    candidates.extend(
        plan.videos
            .iter()
            .map(|media| (MediaKind::Video, media, None)),
    );
    candidates.extend(
        plan.files
            .iter()
            .map(|file| (MediaKind::File, &file.media, file.file_name.as_deref())),
    );
    candidates
}

/// 单个媒体段 → `MessageToCreate.media`（取字节 → 上传 → `file_info`）。
async fn compose_single_media(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    kind: MediaKind,
    reference: &MediaRef,
    file_name: Option<&str>,
    deps: &DeferredDeps<'_>,
) -> Result<Media> {
    // 已是上游 `file_info` 的形态（Go 的 `unknown_*` 回退）：直接透传，不再上传
    if let MediaRef::Unknown(file_info) = reference {
        return Ok(Media {
            file_info: file_info.clone(),
        });
    }

    let fetched = deps.media.fetch(reference).await?;
    // Go 的发送前处理：图片只压缩本地 / base64 来源（`local_image` / `base64_image`），
    // URL 图片原样；语音三种来源都先判 AMR/SILK 再转码。这里按同一标准处理。
    let local_or_inline = matches!(reference, MediaRef::Local(_) | MediaRef::Base64(_));
    let mut bytes = fetched.bytes;
    match kind {
        MediaKind::Image if local_or_inline => {
            let threshold_kb =
                u64::try_from(context.config().snapshot().get_image_size_limit()).unwrap_or(0);
            if threshold_kb > 0 {
                bytes = deps.media.prepare_image(bytes, threshold_kb).await?;
            }
        }
        MediaKind::Record => {
            let sample_rate =
                u32::try_from(context.config().snapshot().get_record_sample_rate()).unwrap_or(0);
            bytes = deps.media.prepare_record(bytes, sample_rate).await?;
        }
        MediaKind::Image | MediaKind::Video | MediaKind::File => {}
    }
    let file_name = file_name.map_or_else(|| fetched.file_name.clone(), str::to_owned);
    // 官方 `file_data` 直传上限 5MB；超过走分片链（Go `needsChunkedUpload` → `chunkedUpload`）
    if bytes.len() as u64 > MAX_MEDIA_BYTES {
        return upload_media_chunked(context, target, openid, kind, &bytes, &file_name).await;
    }
    let upload = FileUpload {
        file_type: kind.file_type(),
        file_data: Some(gensokyo_media::encode_base64(&bytes)),
        file_name: Some(file_name),
        ..FileUpload::default()
    };
    let uploaded = match target {
        SendTarget::Group(_) => context.api().upload_group_file(openid, upload).await?,
        SendTarget::Private(_) => context.api().upload_c2c_file(openid, upload).await?,
    };
    if uploaded.file_info.is_empty() {
        return Err(Error::Upstream {
            code: 0,
            message: "媒体上传成功但未返回 file_info".to_owned(),
        });
    }
    Ok(Media {
        file_info: uploaded.file_info,
    })
}

/// 分片上传默认分片大小：5MiB（Go `defaultBlockSize`），仅当服务端未下发 `block_size` 时使用。
const CHUNK_DEFAULT_BLOCK_SIZE: u64 = 5 * 1024 * 1024;

/// `md5_10m` 的取样上限：前 10002432 字节（Go `computeMD510m`）。
const CHUNK_MD5_10M_BYTES: usize = 10_002_432;

/// >5MB 媒体上传：预上传 → 逐片 PUT + 完成通知 → 合并（Go `chunkedUpload`）。
///
/// 分片按服务端下发的 `block_size` 切；每片起点 `index * block_size`（Go 同，忽略片自带的
/// `part.block_size`）。任一步失败都原样上抛，不降级回 `file_data` 直传（Go 同样直接返回错误）。
async fn upload_media_chunked(
    context: &ActionContext,
    target: &SendTarget,
    openid: &str,
    kind: MediaKind,
    bytes: &[u8],
    file_name: &str,
) -> Result<Media> {
    let is_group = matches!(target, SendTarget::Group(_));
    let file_size = bytes.len();
    let name = if file_name.is_empty() {
        format!("upload_{}", unix_timestamp())
    } else {
        file_name.to_owned()
    };
    let prepared = context
        .api()
        .prepare_file_upload(
            openid,
            is_group,
            FileUploadPrepareRequest {
                file_type: kind.file_type(),
                file_size: file_size.to_string(),
                file_name: name.clone(),
                md5: md5_hex(bytes),
                sha1: String::new(),
                md5_10m: md5_hex(&bytes[..file_size.min(CHUNK_MD5_10M_BYTES)]),
            },
        )
        .await?;
    if prepared.parts.is_empty() {
        return Err(Error::Upstream {
            code: 0,
            message: "分片上传预上传未返回任何分片".to_owned(),
        });
    }
    let block_size = prepared
        .block_size
        .parse::<u64>()
        .ok()
        .filter(|size| *size > 0)
        .unwrap_or(CHUNK_DEFAULT_BLOCK_SIZE);
    for part in &prepared.parts {
        let start = part
            .index
            .checked_mul(block_size)
            .and_then(|offset| usize::try_from(offset).ok())
            .filter(|offset| *offset < file_size)
            .ok_or_else(|| Error::Upstream {
                code: 0,
                message: format!(
                    "分片索引越界: part={} block_size={block_size} file_size={file_size}",
                    part.index
                ),
            })?;
        let end = part
            .index
            .saturating_add(1)
            .checked_mul(block_size)
            .and_then(|offset| usize::try_from(offset).ok())
            .map_or(file_size, |offset| offset.min(file_size));
        let chunk = &bytes[start..end];
        // 分片 PUT 与素材直传同为「预签名 URL、不带 Authorization」，复用同一出口
        context
            .api()
            .put_presigned_image(
                &part.presigned_url,
                "application/octet-stream",
                chunk.to_vec(),
            )
            .await?;
        context
            .api()
            .finish_file_upload_part(
                openid,
                is_group,
                FileUploadPartFinishRequest {
                    upload_id: prepared.upload_id.clone(),
                    part_index: part.index,
                    block_size: chunk.len().to_string(),
                    md5: md5_hex(chunk),
                },
            )
            .await?;
    }
    let merged = context
        .api()
        .merge_file_upload(
            openid,
            is_group,
            FileUploadMergeRequest {
                file_type: kind.file_type(),
                file_name: name,
                srv_send_msg: false,
                upload_id: prepared.upload_id,
            },
        )
        .await?;
    if merged.file_info.is_empty() {
        return Err(Error::Upstream {
            code: 0,
            message: "分片合并成功但未返回 file_info".to_owned(),
        });
    }
    Ok(Media {
        file_info: merged.file_info,
    })
}

/// 全文件 / 分片的 MD5（32 位小写十六进制；Go `computeMD5`）。
fn md5_hex(bytes: &[u8]) -> String {
    use std::fmt::Write as _;

    use md5::Digest as _;

    let digest = md5::Md5::digest(bytes);
    let mut hex = String::with_capacity(32);
    for byte in digest {
        let _ = write!(hex, "{byte:02x}");
    }
    hex
}

/// Unix 秒（Go `time.Now().Unix()`，仅用于缺省文件名）。
fn unix_timestamp() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |elapsed| elapsed.as_secs())
}

/// 纯码空消息的回执 ID：Go `SendResponse(client, nil, &message, nil, …)` 在没有真实
/// 消息 ID 时把 `data.message_id` 如实置 0（`handlers/message_parser.go:372-376`）。
///
/// 这里用字符串形态在内部传递，分发器回执时按 Go 的标准渲染成**数字** `0`（两种模式都一样，
/// 见 [`crate::dispatcher`] 的 `message_id_value`）。
pub(crate) const EMPTY_MESSAGE_ID: &str = "0";

/// 计划里没有任何要发的内容（正文 trim 后为空）——Go `send_group_msg.go:557-562` 的
/// `strings.TrimSpace(messageText) == "" && len(foundItems) == 0`。
///
/// `reply` / `active` 也算「有内容」：它们在 Go 侧会写成 `foundItems` 的键
/// （`reply_msg_id` / `active*`），命中该判定就不会进「不发送」分支，本仓同样照发。
/// `extra`（`member` / `set_group` / `remove`）不算空：那几类要交给 compose 回 `1400`，
/// 不能在这里被静默吞掉。
fn is_empty_message(request: &SendRequest) -> bool {
    request.message.text.trim().is_empty()
        && request.message.plan.is_empty()
        && request.message.plan.reply_msg_id.is_none()
        && request.message.plan.active.is_none()
}

/// 把 `plan.avatars` 折成 `plan.images`——Go 段路径 / `cqparse` 的头像标准。
///
/// 每个 `qq` 反查 openid 后拼 `https://q.qlogo.cn/qqapp/{app_id}/{openid}/640`
/// （`handlers/get_avatar.go:87-91`），以 [`MediaRef::Url`] **追加**在既有图片之后：图片链
/// （[`compose_media_extras`]）与 markdown / 卡片分支共用 `plan.images`，不必另接线。
///
/// 失败只 `warn` + 丢该段，绝不让整条消息失败：cqparse 的标准是「码移除 + 日志，不产出破损
/// URL」（`handlers/cqparse/handlers_media.go:129-132`），段路径是「什么都不 append」
/// （`handlers/message_parser.go:1004`）——头像属于降级丢内容，不是参数错误 ⇒ 不 `1400`，
/// 也不占用限流令牌。
///
/// 返回 `None` 表示计划里没有头像（零 clone 直通）。
fn resolve_avatars(context: &ActionContext, plan: &SendRequest) -> Option<SendRequest> {
    if plan.message.plan.avatars.is_empty() {
        return None;
    }
    let mut resolved = plan.clone();
    for qq in std::mem::take(&mut resolved.message.plan.avatars) {
        match avatar_url(context, &qq) {
            Ok(url) => resolved.message.plan.images.push(MediaRef::Url(url)),
            Err(err) => {
                tracing::warn!(qq = %qq, error = %err, "[CQ:avatar] 无法反查，已丢弃该段");
            }
        }
    }
    Some(resolved)
}

/// 群聊目标上的 `[CQ:stream]`：按 Go 群链标准**静默忽略**该码。
///
/// Go 默认链在解析期就把码吞掉（`handlers/cqparse/handlers_content.go:157-176` 的 resolveStream：
/// `type` 或 `qq` 任一非空即 `Replacement: ""`），产出的 `foundItems["stream"]` 又被群发送链原样
/// 带进 `SendFoundItemsGroup`（`handlers/outbound_bridge.go:484-630`）——那里没有 stream 分支，
/// 于是码消失、正文照发、回执 `retcode 0`。Rust 此前对群目标整条回 `1400`。
///
/// 返回 `None` 表示「目标是私聊 / 计划里没有 stream」（零 clone 直通）；剥掉载荷后的副本交给
/// 后续阶段当普通消息处理（正文照发，纯码消息退化成空消息回执，与 Go `outbound_bridge.go:542`
/// 的「正文为空就不打上游」同形）。
fn resolve_group_stream(plan: &SendRequest) -> Option<SendRequest> {
    let stream = plan.message.plan.stream.as_ref()?;
    if !matches!(plan.target, SendTarget::Group(_)) {
        return None;
    }
    tracing::warn!(
        kind = %stream.kind.as_str(),
        qq = %stream.qq,
        "[CQ:stream] 群聊不支持流式消息，按 Go 群链口径静默忽略该码（正文照发）"
    );
    let mut stripped = plan.clone();
    stripped.message.plan.stream = None;
    Some(stripped)
}

/// `[CQ:group_info]` 展开（Go `handlers/cqparse/handlers_groupinfo.go`，默认链
/// `arch_mode=new`）。
///
/// Go 在解析期把码换成值（`Phase3 Splice`），所以展开点同样在判空之前、正文原位置：
/// - `field` 四个枚举 `name` / `memo` / `member_count` / `all`；其余值**保留原文** + WARN
///   （参数错误，`handlers_groupinfo.go:48-55`）；
/// - `group_id` 缺省回退当前会话群；私聊且未指定群时替换 `fallback`（`fallback` 缺省为空串，
///   即整段消失，`:57-70`）；
/// - `group_id` 32 位 OpenID 直通、虚拟号经 idmap 反查，失败替换 `fallback`（`:72-79`）；
/// - 取数失败（官方错误 / 网络）替换 `fallback` + WARN（`:88-101`）；
/// - 同一目标群的多码只取数一次（Go `states` 去重，30 QPM 保护，`:81-93`）。
///
/// 返回 `None` 表示正文里没有 group_info 码（零 clone 直通）。
async fn resolve_group_info(
    context: &ActionContext,
    plan: &SendRequest,
    openid: &str,
    has_group: bool,
) -> Option<SendRequest> {
    let text = plan.message.text.as_str();
    // `auto_escape` 表示「整条按纯文本发」，Go 也不解析其中的 CQ 码 ⇒ 不展开
    if plan.message.auto_escape || !text.contains("[CQ:group_info") {
        return None;
    }
    let mut cache: std::collections::HashMap<String, Option<GroupInfo>> =
        std::collections::HashMap::new();
    let mut replacements: Vec<(usize, usize, String)> = Vec::new();
    let mut cursor = 0usize;
    for segment in &cqcode::parse(text) {
        if segment.kind != "group_info" {
            continue;
        }
        let raw = segment.raw_or_cq().into_owned();
        let Some(offset) = text[cursor..].find(raw.as_str()) else {
            continue;
        };
        let start = cursor + offset;
        cursor = start + raw.len();
        let expanded = expand_group_info(context, segment, openid, has_group, &mut cache).await;
        if expanded != raw {
            replacements.push((start, cursor, expanded));
        }
    }
    if replacements.is_empty() {
        return None;
    }
    let mut rewritten = String::with_capacity(text.len());
    let mut cursor = 0usize;
    for (start, end, value) in replacements {
        rewritten.push_str(&text[cursor..start]);
        rewritten.push_str(&value);
        cursor = end;
    }
    rewritten.push_str(&text[cursor..]);
    let mut resolved = plan.clone();
    resolved.message.text = rewritten;
    Some(resolved)
}

/// 单个 `[CQ:group_info]` 段的展开值；参数错误返回原文（Go `Replacement: tok.Raw`）。
async fn expand_group_info(
    context: &ActionContext,
    segment: &Segment,
    openid: &str,
    has_group: bool,
    cache: &mut std::collections::HashMap<String, Option<GroupInfo>>,
) -> String {
    let raw = segment.raw_or_cq().into_owned();
    let field = segment.get("field").map_or("", str::trim);
    if !matches!(field, "name" | "memo" | "member_count" | "all") {
        tracing::warn!(
            field = %field,
            raw_cq = %raw,
            "[CQ:group_info] 无效 field，未展开，保留码文本"
        );
        return raw;
    }
    let fallback = segment.get("fallback").unwrap_or_default().to_owned();
    let group = match segment
        .get("group_id")
        .map(str::trim)
        .filter(|value| !value.is_empty())
    {
        Some(raw_group) => match context.resolve_openid("group_id", raw_group, "group_openid") {
            Ok(resolved) => resolved,
            Err(err) => {
                tracing::warn!(
                    group = %raw_group,
                    field = %field,
                    error = %err,
                    "[CQ:group_info] group_id 反查失败，替换为 fallback"
                );
                return fallback;
            }
        },
        None if has_group => openid.to_owned(),
        None => {
            tracing::warn!(
                field = %field,
                "[CQ:group_info] 当前会话无群上下文，替换为 fallback"
            );
            return fallback;
        }
    };
    if !cache.contains_key(&group) {
        let fetched = context.api().get_group_info(&group).await.ok();
        cache.insert(group.clone(), fetched);
    }
    let Some(Some(info)) = cache.get(&group) else {
        tracing::warn!(
            field = %field,
            group = %group,
            "[CQ:group_info] 取数失败，替换为 fallback"
        );
        return fallback;
    };
    group_info_value(info, field)
}

/// 按字段取值；`all` 是 Go `map[string]string` 的诚实三字段 JSON（键按字母序）。
fn group_info_value(info: &GroupInfo, field: &str) -> String {
    match field {
        "name" => info.group_name.clone(),
        "memo" => info.group_finger_memo.clone(),
        "member_count" => info.group_member_num.to_string(),
        _ => {
            let mut all = std::collections::BTreeMap::new();
            all.insert("memo", info.group_finger_memo.clone());
            all.insert("member_count", info.group_member_num.to_string());
            all.insert("name", info.group_name.clone());
            serde_json::to_string(&all).unwrap_or_default()
        }
    }
}

/// `qq` → qlogo 头像地址（Go `handlers/get_avatar.go:87-91`）。
///
/// `app_id` 未配置（0）时**刻意偏离 Go**：Go 会拼出 `qqapp//<openid>/640` 的坏 URL 送去上游
/// 换 `1500`，这里直接失败，由 [`resolve_avatars`] 吞段 + 告警（分侧差异，parity B4）。
fn avatar_url(context: &ActionContext, qq: &str) -> Result<String> {
    let app_id = context.config().snapshot().get_app_id();
    if app_id == 0 {
        return Err(Error::Protocol("app_id 未配置，无法拼头像地址".to_owned()));
    }
    let openid = context.resolve_openid("qq", qq, "user_openid")?;
    Ok(format!("https://q.qlogo.cn/qqapp/{app_id}/{openid}/640"))
}

/// 本阶段仍不支持的消息段；返回第一个命中的段名。
///
/// `keyboard` / `music` / `stream` / `input_notify` 已按 Go 标准落地，不再走这里。
/// `avatar` 同样不在候选表：它在 [`execute_inner`] 判空之前就被 [`resolve_avatars`] 折成
/// 图片（失败则丢掉），不存在「整条拒发」的形态。
fn unsupported_segment(plan: &OutboundPlan) -> Option<&'static str> {
    let candidates: [(&'static str, bool); 3] = [
        ("unknown", !plan.extra.is_empty()),
        ("unknown_image", !plan.unknown_images.is_empty()),
        ("unknown_record", !plan.unknown_records.is_empty()),
    ];
    candidates
        .iter()
        .find(|(_, present)| *present)
        .map(|(kind, _)| *kind)
}

#[cfg(test)]
mod tests {
    use std::sync::{Arc, LazyLock, Mutex};
    use std::time::{Duration, SystemTime};

    use gensokyo_actions::{
        ActionContext, EchoContext, ForwardParseFailure, ForwardPlan, ForwardRequest, MessageOut,
        QqApi, QqFuture, SendRequest, SendTarget, SseRequest, plan_send_group_msg_raw,
        plan_send_private_msg,
    };
    use gensokyo_config::ConfigManager;
    use gensokyo_core::{Error, Ob11Id, Result};
    use gensokyo_media::silk::{ProcessOutput, ProcessRunner, SilkCodec};
    use gensokyo_media::{BoxFuture, FetchRequest, Fetcher, MediaTransport, TransportResponse};
    use gensokyo_media::{HostingTransport, UploadMethod, UploadRequest, UploadResponse};
    use gensokyo_protocol::cqcode;
    use gensokyo_protocol::outbound::{
        ActiveKind, CardFields, CardPayload, InputNotifyPayload, KeyboardPayload, MarkdownPayload,
        StreamKind, StreamPayload,
    };
    use gensokyo_protocol::{MediaRef, MessageContent, OutboundPlan};
    use gensokyo_qq::dto::media_image::{
        MediaImageCompleteRequest, MediaImageCompleteResponse, MediaImagePrepareRequest,
        MediaImagePrepareResponse,
    };
    use gensokyo_qq::dto::{
        BotInGroupState, FileUpload, FileUploadMergeRequest, FileUploadPart,
        FileUploadPartFinishRequest, FileUploadPrepareRequest, FileUploadPrepareResponse,
        GroupInfo, GroupMember, GroupMemberList, InputNotify, JoinRequestList, Markdown,
        MediaResponse, MessageResponse, MessageToCreate, StreamSse, file_type, msg_type,
    };
    use gensokyo_storage::echo::MessageGroupPair;
    use gensokyo_storage::{EchoStore, IdMapOptions, IdMapStore, UnionCache};
    use serde_json::Value;
    use serde_json::json;
    use tempfile::TempDir;

    use super::{
        DeferredDeps, EMPTY_MESSAGE_ID, compose, execute, execute_forward, execute_report,
        execute_sse, is_event_expired, is_ssm_retry, render_plain, resolve_markdown_images,
        send_body,
    };
    use crate::at_everyone::SECTION;
    use crate::event_hub::EventHub;
    use crate::hosting::HostingRuntime;
    use crate::media::{MAX_MEDIA_BYTES, MAX_UPLOAD_BYTES, MediaRuntime};

    /// 测试统一的 32 位 OpenID（`resolve_openid` 对 32 位直通，不需要 idmap）。
    const OPENID: &str = "0123456789ABCDEF0123456789ABCDEF";

    /// @用户 目标的 32 位 OpenID（与收件人区分，验证反查走的是 idmap 而不是直通）。
    const MEMBER_OPENID: &str = "FEDCBA9876543210FEDCBA9876543210";

    /// Major 回归用例：`render_plain` 透传臂输出 parse 原文切片——非 at 码段逐字节不变
    /// （段名后/键值两侧空白、JSON 值内逗号都保持用户原样）。
    #[test]
    fn render_plain_passthrough_keeps_cq_bytes_verbatim() {
        for raw in [
            "[CQ:image , file = a b.png]",
            "prefix[CQ:keyboard , data = {\"a\":1,2}]suffix",
        ] {
            assert_eq!(render_plain(raw), raw, "透传应逐字节一致: {raw}");
        }
        assert_eq!(render_plain("纯文本"), "纯文本");
    }

    // ---- 装置 ----

    fn manager() -> (TempDir, Arc<ConfigManager>) {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("config.yml");
        std::fs::write(&path, "version: 1\nsettings: {}\n").expect("写测试配置失败");
        let manager = Arc::new(ConfigManager::new(&path).expect("加载配置失败"));
        (dir, manager)
    }

    fn context(api: Arc<FakeQqApi>) -> (TempDir, ActionContext) {
        let (dir, manager) = manager();
        (dir, ActionContext::new(api, manager))
    }

    /// 记录入参、按槽位注入结果的 `QqApi` 替身（只覆盖 deferred 用到的四个方法）。
    #[derive(Debug, Default)]
    struct FakeQqApi {
        uploads: Mutex<Vec<FileUpload>>,
        sent: Mutex<Vec<MessageToCreate>>,
        upload_result: Mutex<Option<Result<MediaResponse>>>,
        /// 按顺序消费的发送结果；同一条用例可以排多个（成功 / 失败）。
        send_results: Mutex<Vec<Result<MessageResponse>>>,
        /// 素材链（prepare → PUT → complete）的注入结果：`Some(url)` = complete 返回该引用，
        /// `None` = complete 报上游错误。按调用顺序消费，多图用例逐个排队。
        media_results: Mutex<Vec<Option<String>>>,
        /// 预上传响应（每次 prepare 消费一次）；`None` = 测试未配置。
        chunked: Mutex<Option<Result<FileUploadPrepareResponse>>>,
        /// 合并响应（每次 merge 消费一次）。
        chunk_merge_results: Mutex<Option<Result<MediaResponse>>>,
        /// 预上传入参记录。
        prepares: Mutex<Vec<FileUploadPrepareRequest>>,
        /// 分片 PUT 记录（预签名 URL, 字节数）。
        chunk_puts: Mutex<Vec<(String, usize)>>,
        /// 分片完成通知记录。
        part_finishes: Mutex<Vec<FileUploadPartFinishRequest>>,
        /// 合并入参记录。
        merges: Mutex<Vec<FileUploadMergeRequest>>,
        /// 群信息槽（`[CQ:group_info]` 展开用）；`None` = 未提供（报 Unsupported）。
        group_info: Mutex<Option<Result<GroupInfo>>>,
        /// 群信息查询次数（去重用例断言「同群只取一次」）。
        group_info_calls: Mutex<usize>,
    }

    impl FakeQqApi {
        fn with_upload(file_info: &str) -> Self {
            Self {
                upload_result: Mutex::new(Some(Ok(MediaResponse {
                    file_info: file_info.to_owned(),
                    ..MediaResponse::default()
                }))),
                ..Self::default()
            }
        }

        fn with_upload_error(err: Error) -> Self {
            Self {
                upload_result: Mutex::new(Some(Err(err))),
                ..Self::default()
            }
        }

        /// 注入一次群信息查询结果（`[CQ:group_info]` 展开）。
        fn with_group_info(self, info: GroupInfo) -> Self {
            *self.group_info.lock().expect("群信息槽锁未中毒") = Some(Ok(info));
            self
        }

        fn group_info_calls(&self) -> usize {
            *self.group_info_calls.lock().expect("群信息计数锁未中毒")
        }

        fn with_send(self, message_id: &str) -> Self {
            self.push_send(Ok(MessageResponse {
                id: message_id.to_owned(),
                ..MessageResponse::default()
            }))
        }

        /// 排队一次成功的素材上传，complete 返回 `url`。
        fn with_media(self, url: &str) -> Self {
            self.media_results
                .lock()
                .expect("素材槽锁未中毒")
                .push(Some(url.to_owned()));
            self
        }

        /// 排队一次失败的素材上传（complete 报上游业务错误）。
        fn with_media_error(self) -> Self {
            self.media_results
                .lock()
                .expect("素材槽锁未中毒")
                .push(None);
            self
        }

        fn with_send_error(self, err: Error) -> Self {
            self.push_send(Err(err))
        }

        /// 配置分片上传：两片（首片 `MAX_MEDIA_BYTES` 字节、次片剩余），合并返回 `file_info`。
        fn with_chunked(self, file_info: &str) -> Self {
            *self.chunked.lock().expect("分片槽锁未中毒") = Some(Ok(FileUploadPrepareResponse {
                upload_id: "UP-1".to_owned(),
                block_size: MAX_MEDIA_BYTES.to_string(),
                parts: vec![
                    FileUploadPart {
                        index: 0,
                        presigned_url: "https://cos.example.com/part-0".to_owned(),
                        block_size: MAX_MEDIA_BYTES.to_string(),
                    },
                    FileUploadPart {
                        index: 1,
                        presigned_url: "https://cos.example.com/part-1".to_owned(),
                        block_size: "1".to_owned(),
                    },
                ],
            }));
            *self.chunk_merge_results.lock().expect("合并槽锁未中毒") = Some(Ok(MediaResponse {
                file_info: file_info.to_owned(),
                ..MediaResponse::default()
            }));
            self
        }

        /// 配置预上传失败（验证不降级回 `file_data` 直传）。
        fn with_chunked_prepare_error(self, err: Error) -> Self {
            *self.chunked.lock().expect("分片槽锁未中毒") = Some(Err(err));
            *self.chunk_merge_results.lock().expect("合并槽锁未中毒") = Some(Err(
                Error::Unsupported("预上传已失败，不应走到合并".to_owned()),
            ));
            self
        }

        fn prepares(&self) -> Vec<FileUploadPrepareRequest> {
            self.prepares.lock().expect("预上传记录锁未中毒").clone()
        }

        fn chunk_puts(&self) -> Vec<(String, usize)> {
            self.chunk_puts
                .lock()
                .expect("分片 PUT 记录锁未中毒")
                .clone()
        }

        fn part_finishes(&self) -> Vec<FileUploadPartFinishRequest> {
            self.part_finishes
                .lock()
                .expect("分片完成记录锁未中毒")
                .clone()
        }

        fn merges(&self) -> Vec<FileUploadMergeRequest> {
            self.merges.lock().expect("合并记录锁未中毒").clone()
        }

        fn push_send(self, result: Result<MessageResponse>) -> Self {
            self.send_results
                .lock()
                .expect("发送槽锁未中毒")
                .push(result);
            self
        }

        fn uploads(&self) -> Vec<FileUpload> {
            self.uploads.lock().expect("上传记录锁未中毒").clone()
        }

        fn sent(&self) -> Vec<MessageToCreate> {
            self.sent.lock().expect("发送记录锁未中毒").clone()
        }

        fn upload(&self, file: FileUpload) -> Result<MediaResponse> {
            self.uploads.lock().expect("上传记录锁未中毒").push(file);
            self.upload_result
                .lock()
                .expect("上传槽锁未中毒")
                .take()
                .expect("测试未配置 upload 响应")
        }

        fn send(&self, msg: MessageToCreate) -> Result<MessageResponse> {
            self.sent.lock().expect("发送记录锁未中毒").push(msg);
            let mut results = self.send_results.lock().expect("发送槽锁未中毒");
            assert!(!results.is_empty(), "测试未配置 send 响应");
            results.remove(0)
        }
    }

    impl QqApi for FakeQqApi {
        fn get_group_info(&self, _group_openid: &str) -> QqFuture<'_, GroupInfo> {
            Box::pin(async {
                *self.group_info_calls.lock().expect("群信息计数锁未中毒") += 1;
                self.group_info
                    .lock()
                    .expect("群信息槽锁未中毒")
                    .take()
                    .unwrap_or_else(|| Err(Error::Unsupported("未提供".to_owned())))
            })
        }

        fn get_group_member_info(
            &self,
            _group_openid: &str,
            _member_openid: &str,
        ) -> QqFuture<'_, GroupMember> {
            Box::pin(async { Err(Error::Unsupported("未提供".to_owned())) })
        }

        fn get_group_member_list(
            &self,
            _group_openid: &str,
            _limit: u32,
        ) -> QqFuture<'_, GroupMemberList> {
            Box::pin(async { Err(Error::Unsupported("未提供".to_owned())) })
        }

        fn set_group_ban(
            &self,
            _group_openid: &str,
            _member_openid: &str,
            _duration_secs: i64,
        ) -> QqFuture<'_, ()> {
            Box::pin(async { Err(Error::Unsupported("未提供".to_owned())) })
        }

        fn get_group_bot_state(&self, _group_openid: &str) -> QqFuture<'_, BotInGroupState> {
            Box::pin(async { Err(Error::Unsupported("未提供".to_owned())) })
        }

        fn get_group_join_request_list(
            &self,
            _group_openid: &str,
            _cursor: Option<&str>,
            _limit: Option<u32>,
        ) -> QqFuture<'_, JoinRequestList> {
            Box::pin(async { Err(Error::Unsupported("未提供".to_owned())) })
        }

        fn send_group_message(
            &self,
            _group_openid: String,
            msg: MessageToCreate,
        ) -> QqFuture<'_, MessageResponse> {
            Box::pin(async move { self.send(msg) })
        }

        fn send_c2c_message(
            &self,
            _user_openid: String,
            msg: MessageToCreate,
        ) -> QqFuture<'_, MessageResponse> {
            Box::pin(async move { self.send(msg) })
        }

        fn upload_group_file(
            &self,
            _group_openid: &str,
            file: FileUpload,
        ) -> QqFuture<'_, MediaResponse> {
            Box::pin(async move { self.upload(file) })
        }

        fn upload_c2c_file(
            &self,
            _user_openid: &str,
            file: FileUpload,
        ) -> QqFuture<'_, MediaResponse> {
            Box::pin(async move { self.upload(file) })
        }

        fn prepare_file_upload(
            &self,
            _id: &str,
            _is_group: bool,
            request: FileUploadPrepareRequest,
        ) -> QqFuture<'_, FileUploadPrepareResponse> {
            self.prepares
                .lock()
                .expect("预上传记录锁未中毒")
                .push(request);
            let mut prepared = self.chunked.lock().expect("分片槽锁未中毒");
            let prepared = prepared.take().expect("测试未配置分片上传脚本");
            Box::pin(async move { prepared })
        }

        fn finish_file_upload_part(
            &self,
            _id: &str,
            _is_group: bool,
            request: FileUploadPartFinishRequest,
        ) -> QqFuture<'_, ()> {
            self.part_finishes
                .lock()
                .expect("分片完成记录锁未中毒")
                .push(request);
            Box::pin(async { Ok(()) })
        }

        fn merge_file_upload(
            &self,
            _id: &str,
            _is_group: bool,
            request: FileUploadMergeRequest,
        ) -> QqFuture<'_, MediaResponse> {
            self.merges.lock().expect("合并记录锁未中毒").push(request);
            // 合并结果单独存放：prepare 已把整份分片脚本取走。
            let mut results = self.chunk_merge_results.lock().expect("合并槽锁未中毒");
            let result = results.take().expect("测试未配置分片合并结果");
            Box::pin(async move { result })
        }

        fn prepare_media_image(
            &self,
            _request: MediaImagePrepareRequest,
        ) -> QqFuture<'_, MediaImagePrepareResponse> {
            Box::pin(async {
                Ok(MediaImagePrepareResponse {
                    upload_id: "up-1".to_owned(),
                    presigned_url: "https://cos.example.com/up-1".to_owned(),
                    expires_in: 3600,
                })
            })
        }

        fn put_presigned_image(
            &self,
            presigned_url: &str,
            _content_type: &str,
            bytes: Vec<u8>,
        ) -> QqFuture<'_, String> {
            self.chunk_puts
                .lock()
                .expect("分片 PUT 记录锁未中毒")
                .push((presigned_url.to_owned(), bytes.len()));
            Box::pin(async move {
                assert!(!bytes.is_empty(), "直传字节不应为空");
                Ok("etag-md5".to_owned())
            })
        }

        fn complete_media_image(
            &self,
            _request: MediaImageCompleteRequest,
        ) -> QqFuture<'_, MediaImageCompleteResponse> {
            let mut results = self.media_results.lock().expect("素材槽锁未中毒");
            assert!(!results.is_empty(), "测试未配置素材链结果");
            let url = results.remove(0);
            Box::pin(async move {
                match url {
                    Some(url) => Ok(MediaImageCompleteResponse {
                        image_id: "img-1".to_owned(),
                        url,
                        ttl: 7_776_000,
                        preview_url: "https://cos.example.com/p".to_owned(),
                    }),
                    None => Err(Error::Upstream {
                        code: 40_035_007,
                        message: "图片素材库空间不足".to_owned(),
                    }),
                }
            })
        }
    }

    /// 假下载出口：固定响应体，记录每次请求。
    #[derive(Debug, Clone)]
    struct FakeTransport {
        body: Vec<u8>,
        requests: Arc<Mutex<Vec<FetchRequest>>>,
    }

    impl FakeTransport {
        fn new(body: &[u8]) -> Self {
            Self {
                body: body.to_vec(),
                requests: Arc::new(Mutex::new(Vec::new())),
            }
        }

        fn requests(&self) -> Vec<FetchRequest> {
            self.requests.lock().expect("下载记录锁未中毒").clone()
        }
    }

    impl MediaTransport for FakeTransport {
        fn get(
            &self,
            request: FetchRequest,
        ) -> BoxFuture<'_, gensokyo_media::Result<TransportResponse>> {
            self.requests
                .lock()
                .expect("下载记录锁未中毒")
                .push(request);
            let body = self.body.clone();
            Box::pin(async move {
                Ok(TransportResponse {
                    status: 200,
                    content_type: Some("image/png".to_owned()),
                    body,
                })
            })
        }
    }

    /// 假上传递出：成功时按调用序号给 `https://cdn.example/<n>.png`（Bilibili 响应形状），
    /// 非 200 时只回状态码（后端映射成不可重试的 `HttpStatus`，用例不必真等退避）。
    #[derive(Debug, Clone)]
    struct FakeHosting {
        status: u16,
        requests: Arc<Mutex<Vec<UploadRequest>>>,
    }

    impl FakeHosting {
        fn ok() -> Self {
            Self::with_status(200)
        }

        fn with_status(status: u16) -> Self {
            Self {
                status,
                requests: Arc::new(Mutex::new(Vec::new())),
            }
        }

        fn requests(&self) -> Vec<UploadRequest> {
            self.requests.lock().expect("上传记录锁未中毒").clone()
        }
    }

    impl HostingTransport for FakeHosting {
        fn send(
            &self,
            request: UploadRequest,
        ) -> BoxFuture<'_, gensokyo_media::Result<UploadResponse>> {
            let index = {
                let mut requests = self.requests.lock().expect("上传记录锁未中毒");
                requests.push(request);
                requests.len()
            };
            let status = self.status;
            Box::pin(async move {
                let body = if status == 200 {
                    format!(
                        r#"{{"code":0,"data":{{"location":"https://cdn.example/{index}.png"}}}}"#
                    )
                    .into_bytes()
                } else {
                    Vec::new()
                };
                Ok(UploadResponse { status, body })
            })
        }
    }

    /// oss_type=5 的可用配置（Bilibili 只要 csrf_token + sessdata）。
    const BILIBILI_SETTINGS: &str =
        "  oss_type: 5\n  bilibili:\n    csrf_token: csrf\n    sessdata: sess\n    bucket: b\n";

    /// oss_type=1~3 的可用配置：三后端凭据全填，后端只读自己那一段。
    fn oss_settings(oss_type: i64) -> String {
        const REST: &str = "  app_id: 10001
  t_COS_BUCKETNAME: bucket-125
  t_COS_REGION: ap-shanghai
  t_COS_SECRETID: t-id
  t_COS_SECRETKEY: t-key
  b_BOS_BUCKETNAME: bj.bcebos.com
  b_BCE_AK: b-ak
  b_BCE_SK: b-sk
  a_OSS_EndPoint: oss-cn-hangzhou.aliyuncs.com
  a_OSS_BucketName: a-bucket
  a_OSS_AccessKeyId: a-id
  a_OSS_AccessKeySecret: a-secret
";
        format!("  oss_type: {oss_type}\n{REST}")
    }

    fn request(target: SendTarget, plan: OutboundPlan) -> SendRequest {
        SendRequest {
            target,
            message: MessageOut {
                text: String::new(),
                plan,
                auto_escape: false,
            },
            wakeup: false,
            echo_context: EchoContext::default(),
        }
    }

    fn group_request(plan: OutboundPlan) -> SendRequest {
        request(SendTarget::Group(OPENID.to_owned()), plan)
    }

    /// 默认图床运行时：惰性客户端，测试里真正上传的用例都注入专用假传输。
    static TEST_HOSTING: LazyLock<HostingRuntime> = LazyLock::new(HostingRuntime::default);

    fn deps<'a>(media: &'a MediaRuntime, echo: Option<&'a EchoStore>) -> DeferredDeps<'a> {
        deps_with_hub(media, echo, None)
    }

    /// 带事件总线注入的依赖（wakeup 终局回推用例）；`hub` 传 `None` 即「未装配」形态。
    fn deps_with_hub<'a>(
        media: &'a MediaRuntime,
        echo: Option<&'a EchoStore>,
        hub: Option<&'a EventHub>,
    ) -> DeferredDeps<'a> {
        deps_with_hosting(media, echo, hub, &TEST_HOSTING)
    }

    /// 带上传出口注入的依赖（`oss_type` 1~3 内置云 OSS 与 4~6/8~10 图床的 markdown 图片用例）。
    fn deps_with_hosting<'a>(
        media: &'a MediaRuntime,
        echo: Option<&'a EchoStore>,
        hub: Option<&'a EventHub>,
        hosting: &'a HostingRuntime,
    ) -> DeferredDeps<'a> {
        // 测试统一零间隔：合并转发用例免真睡 2×500ms（评审 ③）；不限速：并行用例共享
        // 进程级桶会打满突发额度，等待超时后重试推高 `msg_seq`（见 `limiter` 字段文档）
        DeferredDeps {
            media,
            hosting,
            echo,
            hub,
            forward_send_interval: Duration::ZERO,
            limiter: None,
            url_mint: None,
        }
    }

    /// 临时 idmap（redb + bbolt 同构的身份库），返回值里的 `TempDir` 必须一直持有。
    fn idmap_store() -> (TempDir, Arc<IdMapStore>) {
        let dir = tempfile::tempdir().expect("临时目录");
        let options = IdMapOptions::new(
            dir.path().join("openid-map.redb"),
            dir.path().join("msgid-map.redb"),
        )
        .with_app_id("10001");
        let store = IdMapStore::open(options).expect("打开 idmap 存储失败");
        (dir, Arc::new(store))
    }

    /// 带自定义 `settings` 段的配置（每行已按两格缩进写成 YAML）。
    fn manager_with(settings: &str) -> (TempDir, Arc<ConfigManager>) {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("config.yml");
        std::fs::write(&path, format!("version: 1\nsettings:\n{settings}"))
            .expect("写测试配置失败");
        let manager = Arc::new(ConfigManager::new(&path).expect("加载配置失败"));
        (dir, manager)
    }

    fn context_with_settings(api: Arc<FakeQqApi>, settings: &str) -> (TempDir, ActionContext) {
        let (dir, manager) = manager_with(settings);
        (dir, ActionContext::new(api, manager))
    }

    /// P83：`cq_admin_actions=off` 时管理码整条大声拒绝（Protocol → 1400），零上游调用。
    #[tokio::test]
    async fn cq_admin_off_rejects_whole_message() {
        let api = Arc::new(FakeQqApi::default().with_send("m-off"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  cq_admin_actions: off\n");
        let plan = SendRequest {
            target: SendTarget::Group(OPENID.to_owned()),
            message: MessageOut::from_parts(
                "",
                &cqcode::parse("[CQ:set_group,action=kick,user_id=1]"),
                false,
            ),
            wakeup: false,
            echo_context: EchoContext::default(),
        };

        let err = execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect_err("off 必须整条拒绝");
        assert!(
            matches!(&err, Error::Protocol(message) if message.contains("cq_admin_actions=off")),
            "off 拒绝是 1400 形态的 Protocol 错误: {err}"
        );
        assert!(api.sent().is_empty(), "off 拒绝必须零上游调用");
    }

    /// P83：depth 守门（设计 §3.3-2）——QR 子请求重入（depth=1）不执行管理码；depth=0
    /// 进入执行（这里因 `user_id` 无法反查落 1400，证明门是开着的）。
    #[tokio::test]
    async fn cq_admin_stage_skips_at_depth_one() {
        let api = Arc::new(FakeQqApi::default());
        let (_dir, context) = context(Arc::clone(&api));
        let plan = SendRequest {
            target: SendTarget::Group(OPENID.to_owned()),
            message: MessageOut::from_parts(
                "",
                &cqcode::parse("[CQ:set_group,action=ban,user_id=1]"),
                false,
            ),
            wakeup: false,
            echo_context: EchoContext::default(),
        };

        let stage = crate::cq_admin::stage(&context, &plan, &deps(&no_media(), None), OPENID, 1)
            .await
            .expect("depth=1 不该执行管理码");
        assert!(stage.request.is_none() && stage.passive_event_id.is_none());

        let err = crate::cq_admin::stage(&context, &plan, &deps(&no_media(), None), OPENID, 0)
            .await
            .expect_err("depth=0 应进入执行");
        assert!(
            matches!(err, Error::Protocol(_)),
            "反查失败是 1400 形态: {err}"
        );
    }

    /// P83：纯动作消息（设计 §3.3-1）——动作在判空之前执行，正文为空时回 `EMPTY_MESSAGE_ID`；
    /// `admin_ops` 本身不参与 `is_empty`，否则会先被当成空消息打断。
    #[tokio::test]
    async fn pure_admin_action_returns_empty_message_id() {
        let api = Arc::new(FakeQqApi::default());
        let (_dir, context) = context(Arc::clone(&api));
        let plan = SendRequest {
            target: SendTarget::Group(OPENID.to_owned()),
            message: MessageOut::from_parts("", &cqcode::parse("[CQ:member,type=remove]"), false),
            wakeup: false,
            echo_context: EchoContext::default(),
        };

        let id = execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("member remove 零 API 调用");
        assert_eq!(
            id,
            crate::deferred::EMPTY_MESSAGE_ID,
            "纯动作消息回空消息 ID"
        );
        assert!(api.sent().is_empty(), "不发送空正文");
    }

    /// 2026-11-27 真机：`[CQ:set_group,action=kick]`（缺 `user_id` 的防误触形态）此前把字面
    /// 当正文 POST 出去。Go 默认链（`arch_mode=new`）在 Splice 阶段就移除该码
    /// （`handlers/cqparse/handlers_action.go:25-40`，执行器只打「参数为空」日志），正文变空后
    /// `send_group_msg.go:536-542` 直接回执 ⇒ 零上游调用 + `data.message_id 0`。
    #[tokio::test]
    async fn pure_admin_l1_defect_returns_empty_message_id() {
        for code in [
            "[CQ:set_group,action=kick]",
            "[CQ:set_group,action=blacklist_add]",
        ] {
            let api = Arc::new(FakeQqApi::default());
            let (_dir, context) = context(Arc::clone(&api));
            let mut plan = group_request(OutboundPlan::default());
            plan.message = MessageOut::from_parts("", &cqcode::parse(code), false);
            assert!(
                plan.message.text.is_empty(),
                "已知 action 的 L1 缺陷不该留在正文: {code}"
            );

            let outcome = execute_report(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("纯管理码消息应回执成功");
            assert_eq!(
                outcome.message_id, EMPTY_MESSAGE_ID,
                "回执 message_id 0: {code}"
            );
            assert!(outcome.message.is_none(), "不是降级，不带错误文案: {code}");
            assert!(api.sent().is_empty(), "零上游调用: {code}");
        }
    }

    // ---- group_info ----

    /// 正文里带 `[CQ:group_info,…]` 的计划，与生产同形：码以**字面**留在正文（生产是
    /// `MessageOut::from_content` 整串 parse 后把 `plan.text` 取回 `text`），因此这里不给
    /// segments——`from_parts` 会把段里的 text 段再追加一次，等于复制正文。
    fn group_info_plan(target: SendTarget, text: &str) -> SendRequest {
        let mut request = request(target, OutboundPlan::default());
        request.message = MessageOut::from_parts(text, &[], false);
        request
    }

    fn test_group_info() -> GroupInfo {
        GroupInfo {
            group_openid: OPENID.to_owned(),
            group_name: "一键测试".to_owned(),
            group_finger_memo: "备忘录".to_owned(),
            group_member_num: 11,
            ..GroupInfo::default()
        }
    }

    /// Go 默认链在解析期展开 `[CQ:group_info,field=member_count]`
    /// （`handlers/cqparse/handlers_groupinfo.go:42-104`）：2026-11-25 Go 侧 echo23 得到
    /// 「11 一键测试」即此路径，Rust 此前把字面原样发出。同群多码只取数一次（30 QPM 保护）。
    #[tokio::test]
    async fn group_info_fields_are_expanded_in_place() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-GI")
                .with_group_info(test_group_info()),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let plan = group_info_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:group_info,field=member_count] 一键测试",
        );

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("展开后应正常发送");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(
            sent[0].content.as_deref(),
            Some("11 一键测试"),
            "码应原地换成成员数"
        );
        assert_eq!(api.group_info_calls(), 1, "同群只取数一次");
    }

    /// 取数失败 → 替换 `fallback`（默认空串，即整段消失）+ WARN，不 `1400`
    /// （`handlers_groupinfo.go:88-101`）；私聊无群上下文同标准（`:57-66`，不发起查询）。
    #[tokio::test]
    async fn group_info_failure_falls_back_to_the_param() {
        let group_api = Arc::new(FakeQqApi::default().with_send("MSG-GI"));
        let (_group_dir, group_context) = context(Arc::clone(&group_api));
        let plan = group_info_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:group_info,field=name,fallback=暂无&#44;群名] 后文",
        );

        execute(&group_context, &plan, &deps(&no_media(), None))
            .await
            .expect("取数失败只降级 fallback");

        assert_eq!(
            group_api.sent()[0].content.as_deref(),
            Some("暂无,群名 后文"),
            "fallback 已反转义并原地替换"
        );
        assert_eq!(group_api.group_info_calls(), 1, "取数失败也记一次调用");

        let private_api = Arc::new(FakeQqApi::default().with_send("MSG-GI-P"));
        let (_private_dir, private_context) = context(Arc::clone(&private_api));
        let plan = group_info_plan(
            SendTarget::Private(OPENID.to_owned()),
            "[CQ:group_info,field=name,fallback=无群] 后文",
        );
        execute(&private_context, &plan, &deps(&no_media(), None))
            .await
            .expect("私聊无群上下文只降级 fallback");
        assert_eq!(private_api.sent()[0].content.as_deref(), Some("无群 后文"));
        assert_eq!(private_api.group_info_calls(), 0, "无群上下文不发起查询");
    }

    /// 无效 `field` 保留原文（参数错误，`handlers_groupinfo.go:48-55`）：不取数、不改字节。
    #[tokio::test]
    async fn group_info_invalid_field_stays_literal() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-GI"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = group_info_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:group_info,field=bogus] 后文",
        );

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("无效 field 不 1400");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("[CQ:group_info,field=bogus] 后文")
        );
        assert_eq!(api.group_info_calls(), 0, "无效 field 不取数");
    }

    /// 四字段齐备的合法卡片计划。
    fn card_plan() -> OutboundPlan {
        OutboundPlan {
            card: vec![CardPayload::from_fields(&CardFields {
                title: Some("标题".to_owned()),
                desc: Some("描述".to_owned()),
                pic: Some("https://example.com/a.png".to_owned()),
                url: Some("https://example.com/a".to_owned()),
            })],
            ..OutboundPlan::default()
        }
    }

    fn text_plan(target: SendTarget, text: &str) -> SendRequest {
        let mut request = request(target, OutboundPlan::default());
        request.message.text = text.to_owned();
        request
    }

    /// 客户端字符串形态的完整入参链：`MessageOut::from_content`（CQ 解析 → 计划 + 正文）。
    fn cq_request(target: SendTarget, message: &str) -> SendRequest {
        SendRequest {
            target,
            message: MessageOut::from_content(&MessageContent::Text(message.to_owned()), false),
            wakeup: false,
            echo_context: EchoContext::default(),
        }
    }

    /// deferred 用不到的传输：纯文本 / markdown / card 路径不下载任何东西。
    fn no_media() -> MediaRuntime {
        MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"")))
    }

    fn image_plan(image: MediaRef) -> OutboundPlan {
        OutboundPlan {
            images: vec![image],
            ..OutboundPlan::default()
        }
    }

    // ---- 媒体 ----

    #[tokio::test]
    async fn image_url_is_fetched_then_uploaded() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let transport = FakeTransport::new(b"PNG-BYTES");
        let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
        let plan = group_request(image_plan(MediaRef::Url(
            "https://example.com/a.png".to_owned(),
        )));

        let message_id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("URL 图片应发送成功");

        assert_eq!(message_id, "MSG-1");
        let requests = transport.requests();
        assert_eq!(requests.len(), 1, "URL 必须先经下载器");
        assert_eq!(requests[0].url, "https://example.com/a.png");
        assert_eq!(requests[0].max_bytes, MAX_UPLOAD_BYTES);

        let uploads = api.uploads();
        assert_eq!(uploads.len(), 1);
        assert_eq!(uploads[0].file_type, file_type::IMAGE);
        assert_eq!(
            uploads[0].file_data.as_deref(),
            Some(gensokyo_media::encode_base64(b"PNG-BYTES").as_str())
        );
        assert_eq!(uploads[0].file_name.as_deref(), Some("media.png"));

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(
            sent[0].media.as_ref().map(|media| media.file_info.as_str()),
            Some("FILE-INFO")
        );
        assert_eq!(sent[0].msg_type, Some(msg_type::RICH_MEDIA));
    }

    #[tokio::test]
    async fn local_image_is_read_without_copy_and_keeps_name() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("cat.png");
        std::fs::write(&path, b"LOCAL-BYTES").expect("写本地图片失败");
        let media = MediaRuntime::default();
        let plan = group_request(image_plan(MediaRef::Local(path.clone())));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("本地图片应发送成功");

        let uploads = api.uploads();
        assert_eq!(
            uploads[0].file_data.as_deref(),
            Some(gensokyo_media::encode_base64(b"LOCAL-BYTES").as_str())
        );
        assert_eq!(uploads[0].file_name.as_deref(), Some("cat.png"));
        assert!(path.exists(), "本地原文件不能被删除");
    }

    /// 媒体来源超限（下载上限）按 Go 的降级标准：丢该段、回执 `message_id 0` + 错误文案，
    /// 不再整条 `1400`（`send_group_msg.go:888-898` 只记日志）。
    #[tokio::test]
    async fn local_image_over_limit_degrades_to_ok_receipt() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("big.png");
        std::fs::write(&path, b"0123456789").expect("写本地图片失败");
        // 上限收到 4 字节：10 字节的本地文件必然超限
        let media =
            MediaRuntime::with_fetcher(Fetcher::new(FakeTransport::new(b"")).with_max_bytes(4));
        let plan = group_request(image_plan(MediaRef::Local(path)));

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("媒体超限应降级吞错");

        assert_eq!(
            outcome.message_id, EMPTY_MESSAGE_ID,
            "降级回执 message_id 为 0"
        );
        assert!(
            outcome
                .message
                .as_deref()
                .is_some_and(|text| text.contains("超过")),
            "回执带错误文本: {outcome:?}"
        );
        assert!(api.uploads().is_empty(), "超限不应触发上传");
        assert!(api.sent().is_empty(), "没有剩余内容时不应调上游");
    }

    // ---- 分片上传 / 压缩 / 转码 / 卡片图片 ----

    /// 质量 95 编码的 JPEG：压缩阶梯从 75 起步，重编码后字节必然不同。
    fn jpeg_fixture() -> Vec<u8> {
        let mut image = image::RgbImage::new(64, 64);
        for (x, y, pixel) in image.enumerate_pixels_mut() {
            *pixel = image::Rgb([x as u8 * 3, y as u8 * 3, (x + y) as u8]);
        }
        let mut out = Vec::new();
        let mut encoder = image::codecs::jpeg::JpegEncoder::new_with_quality(&mut out, 95);
        encoder.encode_image(&image).expect("编码测试 JPEG");
        out
    }

    #[tokio::test]
    async fn media_over_five_megabytes_uses_chunked_upload() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_chunked("CHUNK-FILE-INFO")
                .with_send("MSG-1"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let body = vec![7u8; MAX_MEDIA_BYTES as usize + 1];
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(&body)));
        let plan = group_request(image_plan(MediaRef::Url(
            "https://example.com/big.png".to_owned(),
        )));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect(">5MB 应走分片上传");

        assert!(api.uploads().is_empty(), ">5MB 不应走 file_data 直传");
        let prepares = api.prepares();
        assert_eq!(prepares.len(), 1);
        assert_eq!(prepares[0].file_type, file_type::IMAGE);
        assert_eq!(prepares[0].file_size, (MAX_MEDIA_BYTES + 1).to_string());
        assert_eq!(prepares[0].md5.len(), 32, "全文件 MD5 必须是 32 位十六进制");
        assert_eq!(prepares[0].md5_10m.len(), 32);

        let puts = api.chunk_puts();
        assert_eq!(puts.len(), 2, "两片各一次 PUT");
        assert_eq!(puts[0].0, "https://cos.example.com/part-0");
        assert_eq!(puts[0].1, MAX_MEDIA_BYTES as usize);
        assert_eq!(puts[1].1, 1, "次片是剩余 1 字节");

        let finishes = api.part_finishes();
        assert_eq!(finishes.len(), 2);
        assert_eq!(finishes[0].part_index, 0);
        assert_eq!(finishes[0].block_size, MAX_MEDIA_BYTES.to_string());
        assert_eq!(finishes[1].block_size, "1");

        let merges = api.merges();
        assert_eq!(merges.len(), 1);
        assert_eq!(merges[0].upload_id, "UP-1");
        assert_eq!(merges[0].file_name, "media.png");
        assert_eq!(
            api.sent()[0]
                .media
                .as_ref()
                .map(|media| media.file_info.as_str()),
            Some("CHUNK-FILE-INFO")
        );
    }

    #[tokio::test]
    async fn chunked_prepare_failure_does_not_fall_back_to_direct_upload() {
        let api = Arc::new(
            FakeQqApi::default().with_chunked_prepare_error(Error::Upstream {
                code: 40_034_001,
                message: "prepare failed".to_owned(),
            }),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let body = vec![7u8; MAX_MEDIA_BYTES as usize + 1];
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(&body)));
        let plan = group_request(image_plan(MediaRef::Url(
            "https://example.com/big.png".to_owned(),
        )));

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("预上传失败按降级吞错");

        assert_eq!(outcome.message_id, EMPTY_MESSAGE_ID);
        assert!(
            outcome
                .message
                .as_deref()
                .is_some_and(|text| text.contains("prepare failed")),
            "回执带上游错误文本: {outcome:?}"
        );
        assert!(api.uploads().is_empty(), "不得降级回 file_data 直传");
        assert!(api.chunk_puts().is_empty(), "预上传失败不应继续 PUT");
        assert!(api.sent().is_empty(), "没有剩余内容时不应调上游");
    }

    #[tokio::test]
    async fn local_image_is_compressed_when_image_sizelimit_is_set() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  image_sizelimit: 1\n");
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("cover.jpg");
        let source = jpeg_fixture();
        std::fs::write(&path, &source).expect("写本地图片失败");
        let media = MediaRuntime::default();

        execute(
            &context,
            &group_request(image_plan(MediaRef::Local(path))),
            &deps(&media, None),
        )
        .await
        .expect("压缩后应发送成功");

        let uploads = api.uploads();
        let data = uploads[0]
            .file_data
            .as_deref()
            .expect("直传路径应带 file_data");
        let decoded = gensokyo_media::decode_base64(data).expect("file_data 应是合法 base64");
        assert_ne!(decoded, source, "命中 image_sizelimit 必须重编码");
        assert!(decoded.starts_with(&[0xFF, 0xD8]), "JPEG 应保持 JPEG");
    }

    /// 假进程出口：ffmpeg 写 PCM，pts 写 Silk；都不启动真实进程。
    #[derive(Debug, Clone, Copy)]
    struct FakeSilkRunner;

    impl ProcessRunner for FakeSilkRunner {
        fn run(&self, program: &str, args: &[String]) -> gensokyo_media::Result<ProcessOutput> {
            match program {
                "ffmpeg" => {
                    std::fs::write(
                        std::path::Path::new(args.last().expect("末参是 PCM 路径")),
                        b"pcm",
                    )
                    .expect("写 PCM");
                }
                "pts" => {
                    let index = args
                        .iter()
                        .position(|arg| arg.as_str() == "-o")
                        .expect("pts 参数含 -o");
                    std::fs::write(
                        std::path::Path::new(&args[index + 1]),
                        b"\x02#!SILK_V3-deferred",
                    )
                    .expect("写 Silk");
                }
                other => panic!("意外的程序: {other}"),
            }
            Ok(ProcessOutput {
                status: Some(0),
                stdout: Vec::new(),
                stderr: Vec::new(),
            })
        }
    }

    #[tokio::test]
    async fn local_record_is_transcoded_before_upload() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) =
            context_with_settings(Arc::clone(&api), "  record_sampleRate: 24000\n");
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("voice.mp3");
        std::fs::write(&path, b"ID3\x04not-silk").expect("写本地语音失败");
        let media = MediaRuntime::default().with_silk_codec(SilkCodec::with_runner(FakeSilkRunner));

        execute(
            &context,
            &group_request(OutboundPlan {
                records: vec![MediaRef::Local(path)],
                ..OutboundPlan::default()
            }),
            &deps(&media, None),
        )
        .await
        .expect("语音转码后应发送成功");

        let uploads = api.uploads();
        assert_eq!(uploads[0].file_type, file_type::VOICE);
        let data = uploads[0].file_data.as_deref().expect("应带 file_data");
        assert_eq!(
            gensokyo_media::decode_base64(data).expect("file_data 应是合法 base64"),
            b"\x02#!SILK_V3-deferred"
        );
    }

    #[tokio::test]
    async fn url_record_is_transcoded_too() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) =
            context_with_settings(Arc::clone(&api), "  record_sampleRate: 24000\n");
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"ID3\x04url-audio")))
            .with_silk_codec(SilkCodec::with_runner(FakeSilkRunner));

        execute(
            &context,
            &group_request(OutboundPlan {
                records: vec![MediaRef::Url("https://example.com/a.mp3".to_owned())],
                ..OutboundPlan::default()
            }),
            &deps(&media, None),
        )
        .await
        .expect("URL 语音也应转码后发送");

        let uploads = api.uploads();
        let data = uploads[0].file_data.as_deref().expect("应带 file_data");
        assert_eq!(
            gensokyo_media::decode_base64(data).expect("file_data 应是合法 base64"),
            b"\x02#!SILK_V3-deferred"
        );
    }

    fn card_with_pic(pic: Option<String>) -> OutboundPlan {
        OutboundPlan {
            card: vec![CardPayload::from_fields(&CardFields {
                title: Some("标题".to_owned()),
                desc: Some("描述".to_owned()),
                pic,
                url: Some("https://example.com/a".to_owned()),
            })],
            ..OutboundPlan::default()
        }
    }

    #[tokio::test]
    async fn card_local_pic_is_uploaded_to_public_url() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), BILIBILI_SETTINGS);
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("cover.jpg");
        std::fs::write(&path, jpeg_fixture()).expect("写封面图失败");
        let hosting = HostingRuntime::with_transport(Arc::new(FakeHosting::ok()));
        let plan = group_request(card_with_pic(Some(path.to_string_lossy().into_owned())));

        execute(
            &context,
            &plan,
            &deps_with_hosting(&no_media(), None, None, &hosting),
        )
        .await
        .expect("本地封面图应上传后发送成功");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        let card = sent[0].card.as_ref().expect("卡片体");
        assert_eq!(
            card.content.pic_url.as_deref(),
            Some("https://cdn.example/1.png"),
            "本地路径应换成上传后的公网 URL"
        );
    }

    /// 本地封面图上传失败 → 终值仍是本地路径 → 卡片字段非法 → **丢卡片**（Go 同标准），
    /// 不再整条 `1400`；纯卡片的计划此时没有别的正文，因此确定不调上游（回执 `message_id 0`）。
    #[tokio::test]
    async fn card_local_pic_upload_failure_drops_the_card() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), BILIBILI_SETTINGS);
        let dir = tempfile::tempdir().expect("临时目录");
        let path = dir.path().join("cover.jpg");
        std::fs::write(&path, jpeg_fixture()).expect("写封面图失败");
        let hosting = HostingRuntime::with_transport(Arc::new(FakeHosting::with_status(400)));
        let plan = group_request(card_with_pic(Some(path.to_string_lossy().into_owned())));

        let outcome = execute_report(
            &context,
            &plan,
            &deps_with_hosting(&no_media(), None, None, &hosting),
        )
        .await
        .expect("非法卡片应丢弃而不是失败");

        assert_eq!(outcome.message_id, EMPTY_MESSAGE_ID);
        assert_eq!(outcome.message, None, "丢卡片不写 message（Go 同口径）");
        assert!(api.sent().is_empty(), "卡片丢弃后无可发内容，不应调上游");
    }

    #[tokio::test]
    async fn two_images_without_markdown_send_two_rich_media_messages() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-A").with_send("MSG-B"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        // `Unknown` 已是上游 file_info：免上传，只验拆条与顺序
        let plan = group_request(OutboundPlan {
            images: vec![
                MediaRef::Unknown("FILE-A".to_owned()),
                MediaRef::Unknown("FILE-B".to_owned()),
            ],
            ..OutboundPlan::default()
        });

        let message_id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("两图应拆成两条发送");

        assert_eq!(message_id, "MSG-B", "回执取最后一条");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "每图一条 msg_type=7");
        assert!(
            sent.iter()
                .all(|message| message.msg_type == Some(msg_type::RICH_MEDIA)),
            "每条都是富媒体消息"
        );
        assert!(
            sent.iter().all(|message| message.content.is_none()),
            "纯媒体条没有正文"
        );
        let infos = sent
            .iter()
            .map(|message| message.media.as_ref().map(|media| media.file_info.as_str()))
            .collect::<Vec<_>>();
        assert_eq!(
            infos,
            vec![Some("FILE-A"), Some("FILE-B")],
            "媒体条按计划顺序发出"
        );
    }

    #[tokio::test]
    async fn upload_failure_is_an_upstream_error() {
        let api = Arc::new(FakeQqApi::with_upload_error(Error::Upstream {
            code: 40034001,
            message: "file too large".to_owned(),
        }));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"PNG-BYTES")));
        let plan = group_request(image_plan(MediaRef::Url(
            "https://example.com/a.png".to_owned(),
        )));

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("上传失败按降级吞错");

        assert_eq!(outcome.message_id, EMPTY_MESSAGE_ID);
        assert!(
            outcome
                .message
                .as_deref()
                .is_some_and(|text| text.contains("file too large")),
            "回执带上游错误文本: {outcome:?}"
        );
        assert!(api.sent().is_empty(), "没有剩余内容时不应调上游");
    }

    #[tokio::test]
    async fn unknown_media_is_passed_through_as_file_info() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"x")));
        let plan = group_request(image_plan(MediaRef::Unknown("FILE-INFO".to_owned())));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("未知媒体按 file_info 透传");

        assert!(api.uploads().is_empty(), "透传不应再上传");
        assert_eq!(
            api.sent()[0]
                .media
                .as_ref()
                .map(|media| media.file_info.as_str()),
            Some("FILE-INFO")
        );
    }

    /// P59：裸媒体码（`file` 与 `url` 皆无）在外部形态上**不得**向 QQ 发出
    /// `"media":{"file_info":""}`——Go 对该形态原位保留字面文本
    /// （`handlers/cqparse/handlers_media.go:56-59`、`:88-91`）。修复前 Rust 经
    /// `MediaRef::Unknown("")` 透传臂产出空 `file_info`，本用例钉死纠正后的形态。
    /// 走 `MessageOut::from_content` 生产入口（CQ 文本 → MessageOut），断言的是发往
    /// 上游的 [`MessageToCreate`] 请求体外形态。
    #[tokio::test]
    async fn bare_media_code_never_sends_empty_file_info() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let raw = "看 [CQ:image] [CQ:video] [CQ:file] [CQ:record] [CQ:voice] 好";
        let mut send = group_request(OutboundPlan::default());
        send.message = MessageOut::from_content(&MessageContent::from(raw), false);

        execute(&context, &send, &deps(&no_media(), None))
            .await
            .expect("裸媒体码按文本发送");

        assert!(api.uploads().is_empty(), "裸码不应触发媒体上传");
        let sent = api.sent();
        assert_eq!(sent.len(), 1, "裸码不应拆出富媒体条");
        for message in &sent {
            assert!(
                message.media.is_none(),
                "裸码不占 media 槽，更不得出现空 file_info"
            );
        }
        assert_eq!(
            sent[0].content.as_deref(),
            Some(raw),
            "五族裸码原位保留字面（含方括号与两侧空白）"
        );
    }

    /// P59b：`file` 臂的**含 `url` 形态**同样不得向 QQ 发出 `"media":{"file_info":""}`。
    /// Go `resolveFileValue`（`handlers/cqparse/handlers_media.go:87-91`）只读 `file`，
    /// `file` 空即 `Replacement: tok.Raw`——`url` 从不参与取值，所以
    /// `[CQ:file,url=…]` 走的是与裸码相同的字面保留路径：不占 media 槽、不下载、
    /// 不上传，也不带 Go 不产的 `file_name`。断言的是发往上游的 [`MessageToCreate`]
    /// 请求体外形态（生产入口 `MessageOut::from_content`，fake api 同上例）。
    #[tokio::test]
    async fn file_arm_with_url_never_sends_empty_file_info() {
        for raw in [
            "附件 [CQ:file,url=https://x/a.bin] 结束",
            "附件 [CQ:file,file=,url=https://x/a.bin] 结束",
            "附件 [CQ:file,url=https://x/a.bin,file_name=a.bin] 结束",
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let mut send = group_request(OutboundPlan::default());
            send.message = MessageOut::from_content(&MessageContent::from(raw), false);

            execute(&context, &send, &deps(&no_media(), None))
                .await
                .unwrap_or_else(|err| panic!("file 臂含 url 应按文本发送: {err}"));

            assert!(api.uploads().is_empty(), "{raw} 不该触发媒体上传");
            let sent = api.sent();
            assert_eq!(sent.len(), 1, "{raw} 不该拆出富媒体条");
            for message in &sent {
                assert!(
                    message.media.is_none(),
                    "{raw} 不占 media 槽，更不得出现空 file_info"
                );
            }
            assert_eq!(
                sent[0].content.as_deref(),
                Some(raw),
                "{raw} 应原位保留字面（含 url 与 file_name 参数）"
            );
        }
    }

    // ---- reply / echo ----

    /// Go `applyGroupReply:941-944`：idmap 反查失败只记日志、不设 `MessageReference`，
    /// 正文照发——不让一个坏 reply 把整条消息打成失败。
    #[tokio::test]
    async fn reply_without_mapping_drops_the_reference_and_still_sends() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"x")));
        let mut plan = group_request(OutboundPlan {
            reply_msg_id: Some(Ob11Id::Num(424_242)),
            ..OutboundPlan::default()
        });
        plan.message.text = "正文".to_owned();

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("reply 反查失败应继续发送");

        assert_eq!(outcome.message_id, "MSG-1");
        assert_eq!(outcome.message, None, "reply 降级不写 message（Go 同口径）");
        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].content.as_deref(), Some("正文"));
        assert!(sent[0].message_reference.is_none(), "坏 reply 不设引用");
        assert!(sent[0].msg_id.is_none(), "坏 reply 不留 msg_id");
    }

    #[tokio::test]
    async fn reply_via_echo_sets_msg_id() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"x")));
        let echo = EchoStore::new();
        let row = echo
            .store_cache_in_memory("REAL-MSG-ID")
            .expect("登记虚拟号");
        let plan = group_request(OutboundPlan {
            reply_msg_id: Some(Ob11Id::Num(row)),
            ..OutboundPlan::default()
        });

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("echo 能反查时应发送成功");

        assert_eq!(api.sent()[0].msg_id.as_deref(), Some("REAL-MSG-ID"));
    }

    /// Go `handlers/reply_helpers.go:21-26` + `send_group_msg.go:415-419`：被引用消息登记过
    /// REFIDX 时 `message_reference.message_id` 取 REFIDX（引用非机器人消息的唯一合法值），
    /// `msg_id` 仍是真实消息 ID。
    #[tokio::test]
    async fn reply_uses_ref_idx_in_message_reference() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"x")));
        let echo = EchoStore::new();
        let row = echo
            .store_cache_in_memory("REAL-MSG-ID")
            .expect("登记虚拟号");
        echo.store_ref_idx("REAL-MSG-ID", "REFIDX_9");
        let content = format!("[CQ:reply,id={row}]hi");
        let mut plan = group_request(OutboundPlan::default());
        plan.message = MessageOut::from_content(&MessageContent::from(content.as_str()), false);

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("REFIDX 应在被动回复里生效");

        let sent = api.sent();
        assert_eq!(
            sent[0].msg_id.as_deref(),
            Some("REAL-MSG-ID"),
            "msg_id 恒为真实消息 ID"
        );
        let value = serde_json::to_value(&sent[0]).expect("序列化失败");
        assert_eq!(
            value.get("message_reference"),
            Some(&json!({"message_id": "REFIDX_9"})),
            "请求体应带 message_reference: {value}"
        );
    }

    #[tokio::test]
    async fn reply_with_real_string_id_passes_through() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"x")));
        let plan = group_request(OutboundPlan {
            reply_msg_id: Some(Ob11Id::str("REAL-MSG-ID")),
            ..OutboundPlan::default()
        });

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("字符串形态直接当真实 ID");

        assert_eq!(api.sent()[0].msg_id.as_deref(), Some("REAL-MSG-ID"));
    }

    /// QQ 2026-11-17：群消息 `msg_id` 可直接用于
    /// `POST /v2/users/{user_openid}/messages`。计划里带显式真实 `msg_id` 时，私聊出站体必须
    /// 原样带上它（`msg_id`），且被动凭据与 `event_id` 二选一（`stamp_message`）。
    #[tokio::test]
    async fn private_reply_with_explicit_msg_id_stamps_msg_id_only() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = context(Arc::clone(&api));
        // 仅 user_id 的 raw 规划即「群消息 msg_id → 私聊回复」的现有入口
        let plan = plan_send_group_msg_raw(&json!({
            "user_id": OPENID,
            "message": "hi",
            "message_id": "ROBOT1.0_FROM_GROUP"
        }))
        .expect("显式 msg_id 的私聊应规划成功");
        assert_eq!(plan.target, SendTarget::Private(OPENID.to_owned()));

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("显式 msg_id 的私聊应发送成功");

        let sent = api.sent();
        assert_eq!(sent.len(), 1, "纯文本只发一条");
        assert_eq!(
            sent[0].msg_id.as_deref(),
            Some("ROBOT1.0_FROM_GROUP"),
            "群消息 msg_id 必须原样进私聊出站体"
        );
        assert_eq!(sent[0].event_id, None, "被动凭据与 event_id 二选一");
    }

    #[tokio::test]
    async fn send_success_writes_message_id_into_echo() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-9"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"x")));
        let echo = EchoStore::new();
        // 有正文才会真的发上游（纯空计划走 P81 的「成功回执、不发送」出口）
        let plan = text_plan(SendTarget::Private(OPENID.to_owned()), "hi");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("纯文本应发送成功");

        // 行号是 MD5 派生的稳定值：用独立实例算出期望值，再查被测实例，才能证明回写真的发生了
        let expected_row = EchoStore::new()
            .store_cache_in_memory("MSG-9")
            .expect("换算行号");
        assert_eq!(
            echo.get_cache_id_from_memory_by_row_id(&expected_row.to_string()),
            Some("MSG-9".to_owned())
        );
    }

    // ---- markdown ----

    #[tokio::test]
    async fn markdown_plan_sends_msg_type_two_with_content_only() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            OutboundPlan {
                markdown: vec![MarkdownPayload::from_json(
                    r##"{"content":"# 标题","custom_template_id":"TPL","params":[{"key":"a","values":["b"]}]}"##,
                )
                .expect("markdown 载荷")],
                ..OutboundPlan::default()
            },
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown 应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("# 标题")
        );
        assert_eq!(sent[0].content, None, "markdown 消息的 content 必须为空");

        // 出站 JSON 只有 content：模板字段已废弃，不构造也不透传
        let value = serde_json::to_value(&sent[0]).expect("序列化失败");
        assert_eq!(value["markdown"], serde_json::json!({"content": "# 标题"}));
    }

    // ---- keyboard ----

    fn keyboard_plan(raw: &str) -> OutboundPlan {
        OutboundPlan {
            keyboard: vec![KeyboardPayload {
                raw: raw.to_owned(),
            }],
            ..OutboundPlan::default()
        }
    }

    /// 单按钮（`render_data` + `action`）：`permission.type` 与 `specify_user_ids` 可参数化。
    fn action_button(permission_type: i64, user_ids: &[&str]) -> Value {
        json!({
            "render_data": {"label": "确认", "visited_label": "确认", "style": 1},
            "action": {
                "type": 2,
                "permission": {"type": permission_type, "specify_user_ids": user_ids},
                "data": "confirm"
            }
        })
    }

    /// 单行单按钮的独立 `[CQ:keyboard]`（`content.rows` 形态）。
    fn permission_keyboard(permission_type: i64, user_ids: &[&str]) -> OutboundPlan {
        keyboard_plan(
            &json!({"content": {"rows": [{"buttons": [action_button(permission_type, user_ids)]}]}})
                .to_string(),
        )
    }

    /// markdown 载荷内嵌指定形态的 keyboard（`content` 与 `keyboard` 同层）。
    fn markdown_with_keyboard_shape(keyboard: Value) -> OutboundPlan {
        OutboundPlan {
            markdown: vec![
                MarkdownPayload::from_json(
                    &json!({"content": "### 确认绑定", "keyboard": keyboard}).to_string(),
                )
                .expect("markdown 载荷"),
            ],
            ..OutboundPlan::default()
        }
    }

    /// markdown 载荷内嵌 keyboard（qbind 等插件的真实形态，`keyboard.content.rows`）。
    fn markdown_with_keyboard(permission_type: i64, user_ids: &[&str]) -> OutboundPlan {
        markdown_with_keyboard_shape(json!({
            "content": {"rows": [{"buttons": [action_button(permission_type, user_ids)]}]}
        }))
    }

    /// 取发出去那条消息第一个按钮的 `action.permission`。
    fn sent_permission(api: &FakeQqApi) -> Value {
        let sent = api.sent();
        sent[0]
            .keyboard
            .as_ref()
            .expect("键盘必须挂上")
            .pointer("/content/rows/0/buttons/0/action/permission")
            .cloned()
            .expect("按钮必须带 permission")
    }

    #[tokio::test]
    async fn keyboard_is_attached_without_changing_msg_type() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = group_request(keyboard_plan(r#"{"content":{"rows":[]}}"#));
        plan.message.text = "带按钮的文本".to_owned();

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("键盘 + 文本应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].content.as_deref(), Some("带按钮的文本"));
        assert_eq!(sent[0].msg_type, None, "键盘不改变 msg_type（Go 同口径）");
        assert_eq!(
            sent[0].keyboard,
            Some(serde_json::json!({"content": {"rows": []}}))
        );
    }

    #[tokio::test]
    async fn keyboard_rides_along_with_markdown() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            markdown: vec![
                MarkdownPayload::from_json(r##"{"content":"# 标题"}"##).expect("markdown 载荷"),
            ],
            keyboard: vec![KeyboardPayload {
                raw: r#"{"id":"tpl_1"}"#.to_owned(),
            }],
            ..OutboundPlan::default()
        });

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown + 键盘应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("# 标题")
        );
        assert_eq!(
            sent[0].keyboard,
            Some(serde_json::json!({"id": "tpl_1"})),
            "键盘必须与 markdown 同条挂上"
        );
    }

    #[tokio::test]
    async fn invalid_keyboard_payload_is_a_request_error() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(keyboard_plan("not-json"));

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("非法 keyboard 载荷必须报错");

        assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
        assert!(api.sent().is_empty(), "非法键盘不应发送");
    }

    #[tokio::test]
    async fn c2c_keyboard_permission_is_normalized_to_everyone() {
        // Go `TestNormalizeC2CKeyboardPermissionAllTypes`：单聊只支持 type=2，其余一律统一转成
        let cases: [(i64, Vec<&str>); 5] = [
            (0, vec!["openid-a"]),
            (0, Vec::new()),
            (1, Vec::new()),
            (2, Vec::new()),
            (3, Vec::new()),
        ];
        for (permission_type, user_ids) in cases {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let plan = request(
                SendTarget::Private(OPENID.to_owned()),
                permission_keyboard(permission_type, &user_ids),
            );

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("单聊键盘应发送成功");

            let permission = sent_permission(&api);
            assert_eq!(
                permission["type"],
                json!(2),
                "C2C 的 type={permission_type} 应归一为 2"
            );
            assert_eq!(
                permission["specify_user_ids"],
                json!(user_ids),
                "specify_user_ids 应原样保留"
            );
        }
    }

    #[tokio::test]
    async fn c2c_markdown_embedded_keyboard_permission_is_normalized() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Private(OPENID.to_owned()),
            markdown_with_keyboard(3, &["openid-a"]),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown + 内嵌键盘应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        let permission = sent_permission(&api);
        assert_eq!(permission["type"], json!(2), "内嵌键盘 type=3 应归一为 2");
        assert_eq!(permission["specify_user_ids"], json!(["openid-a"]));
    }

    #[tokio::test]
    async fn c2c_placeholder_user_id_becomes_counterpart_openid() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Private(OPENID.to_owned()),
            permission_keyboard(0, &["__USER_ID__"]),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("单聊键盘应发送成功");

        let permission = sent_permission(&api);
        assert_eq!(
            permission["specify_user_ids"],
            json!([OPENID]),
            "__USER_ID__ 应换成对话对方 OpenID"
        );
        assert_eq!(permission["type"], json!(2));
    }

    #[tokio::test]
    async fn group_keyboard_keeps_plugin_permission_and_placeholder() {
        // 群聊是插件合法能力：type 原样、占位符不解析（与 Go 群侧现状一致）
        for plan in [
            permission_keyboard(0, &["__USER_ID__"]),
            markdown_with_keyboard(0, &["__USER_ID__"]),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let plan = group_request(plan);

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("群聊键盘应发送成功");

            let permission = sent_permission(&api);
            assert_eq!(permission["type"], json!(0), "群聊保留插件原始类型");
            assert_eq!(
                permission["specify_user_ids"],
                json!(["__USER_ID__"]),
                "群聊不解析占位符"
            );
        }
    }

    #[tokio::test]
    async fn keyboard_virtual_user_ids_become_real_openids() {
        // Go `ResolveKeyboardVirtualIDs`：群里 `permission.type=0` 要的是真实 OpenID，
        // 虚拟号不转就永远匹配不上（线上表现为点击提示「无权限操作」）
        let (_idmap_dir, idmap) = idmap_store();
        let virtual_id = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("分配虚拟号")
            .1
            .to_string();
        for plan in [
            permission_keyboard(0, &[virtual_id.as_str()]),
            markdown_with_keyboard(0, &[virtual_id.as_str()]),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let context = context.with_idmap(Arc::clone(&idmap));
            let media = no_media();
            let plan = group_request(plan);

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("群聊键盘应发送成功");

            let permission = sent_permission(&api);
            assert_eq!(
                permission["specify_user_ids"],
                json!([MEMBER_OPENID]),
                "数字虚拟号应转成真实 OpenID（内嵌 / 独立键盘同口径）"
            );
            assert_eq!(permission["type"], json!(0), "群聊不改 permission.type");
        }
    }

    #[tokio::test]
    async fn keyboard_openid_and_unregistered_number_are_kept_verbatim() {
        // Go `ResolveOriginalID`：非数字原样返回；数字反查不到也原样返回，不改插件的字面值
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(idmap);
        let media = no_media();
        let plan = group_request(permission_keyboard(0, &[MEMBER_OPENID, "99999999999"]));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("群聊键盘应发送成功");

        assert_eq!(
            sent_permission(&api)["specify_user_ids"],
            json!([MEMBER_OPENID, "99999999999"]),
            "32 位 OpenID 与 idmap 查不到的数字都应原样保留"
        );
    }

    #[tokio::test]
    async fn c2c_keyboard_virtual_user_id_becomes_openid_after_type_normalization() {
        // C2C 同一条链：先转虚拟号（早于占位符与类型统一转成），再 `__USER_ID__` → 对方 OpenID，
        // 最后 type 统一转成 2；两步互不覆盖（解析结果非数字）
        let (_idmap_dir, idmap) = idmap_store();
        let virtual_id = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("分配虚拟号")
            .1
            .to_string();
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = request(
            SendTarget::Private(OPENID.to_owned()),
            permission_keyboard(0, &[virtual_id.as_str(), "__USER_ID__"]),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("单聊键盘应发送成功");

        let permission = sent_permission(&api);
        assert_eq!(
            permission["specify_user_ids"],
            json!([MEMBER_OPENID, OPENID]),
            "虚拟号转 OpenID、占位符换对方 OpenID，各归各"
        );
        assert_eq!(permission["type"], json!(2), "C2C 的 type 仍归一为 2");
    }

    #[tokio::test]
    async fn top_level_rows_keyboard_resolves_virtual_user_ids() {
        // 插件简写形态 `{"rows":[…]}`：Go `parseMDData` 的 `len(temp.Rows) > 0` 分支同样转换
        let (_idmap_dir, idmap) = idmap_store();
        let virtual_id = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("分配虚拟号")
            .1
            .to_string();
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = group_request(keyboard_plan(
            &json!({"rows": [{"buttons": [action_button(0, &[virtual_id.as_str()])]}]}).to_string(),
        ));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("群聊键盘应发送成功");

        assert_eq!(
            api.sent()[0].keyboard,
            Some(json!({"rows": [{"buttons": [action_button(0, &[MEMBER_OPENID])]}]})),
            "顶层 rows 形态只换 specify_user_ids，形态与其余字段原样"
        );
    }

    #[tokio::test]
    async fn markdown_keyboard_rows_shape_resolves_virtual_user_ids() {
        // `keyboard:{"rows":[…]}` 写法：Go 的 `len(temp.Keyboard.Rows) > 0` 分支同样转换
        let (_idmap_dir, idmap) = idmap_store();
        let virtual_id = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("分配虚拟号")
            .1
            .to_string();
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = group_request(markdown_with_keyboard_shape(json!({
            "rows": [{"buttons": [action_button(0, &[virtual_id.as_str()])]}]
        })));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown + 内嵌键盘应发送成功");

        assert_eq!(
            api.sent()[0].keyboard,
            Some(json!({"rows": [{"buttons": [action_button(0, &[MEMBER_OPENID])]}]})),
            "markdown 内 keyboard.rows 同样只换 specify_user_ids"
        );
    }

    // ---- input_notify ----

    fn input_notify_plan(target: SendTarget, second: Option<i64>) -> SendRequest {
        request(
            target,
            OutboundPlan {
                input_notify: Some(InputNotifyPayload { kind: 1, second }),
                ..OutboundPlan::default()
            },
        )
    }

    #[tokio::test]
    async fn input_notify_private_sends_msg_type_six() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = input_notify_plan(SendTarget::Private(OPENID.to_owned()), None);

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("单聊输入状态应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::INPUT_NOTIFY));
        assert_eq!(
            sent[0].input_notify,
            Some(InputNotify {
                input_type: 1,
                input_second: 60,
            }),
            "second 缺省 60（Go 同口径）"
        );
        let value = serde_json::to_value(&sent[0]).expect("序列化失败");
        assert_eq!(
            value["input_notify"],
            serde_json::json!({"input_type": 1, "input_second": 60})
        );
    }

    #[tokio::test]
    async fn input_notify_keeps_explicit_seconds() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = input_notify_plan(SendTarget::Private(OPENID.to_owned()), Some(5));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("单聊输入状态应发送成功");

        assert_eq!(
            api.sent()[0].input_notify,
            Some(InputNotify {
                input_type: 1,
                input_second: 5,
            })
        );
    }

    #[tokio::test]
    async fn input_notify_in_group_is_a_request_error() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = input_notify_plan(SendTarget::Group(OPENID.to_owned()), None);

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("群聊输入状态必须报错");

        assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
        assert!(api.sent().is_empty(), "群聊输入状态不应发送");
    }

    /// Go `send_private_msg.go:473-477`：`[CQ:input_notify]` 与正文同条时**先发 msg_type=6
    /// 通知、再发正文**两条消息；回执取后发的那条（Go 的 `retmsg` 被文本路径覆盖）。
    #[tokio::test]
    async fn input_notify_with_text_sends_notify_then_body() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-N").with_send("MSG-T"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = input_notify_plan(SendTarget::Private(OPENID.to_owned()), None);
        plan.message.text = "正文".to_owned();

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("通知 + 正文应双发");

        assert_eq!(outcome.message_id, "MSG-T", "回执取后发的正文条");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "通知一条 + 正文一条");
        assert_eq!(sent[0].msg_type, Some(msg_type::INPUT_NOTIFY), "通知先发");
        assert_eq!(
            sent[0].input_notify,
            Some(InputNotify {
                input_type: 1,
                input_second: 60,
            })
        );
        assert_eq!(sent[0].content, None, "通知条不承载正文");
        assert_eq!(sent[1].content.as_deref(), Some("正文"), "正文照发");
        assert!(sent[1].input_notify.is_none(), "正文条不带通知");
    }

    // ---- stream ----

    fn stream_plan(
        target: SendTarget,
        kind: StreamKind,
        id: Option<&str>,
        index: Option<i64>,
    ) -> SendRequest {
        request(
            target,
            OutboundPlan {
                stream: Some(StreamPayload {
                    kind,
                    qq: Ob11Id::str(OPENID),
                    id: id.map(str::to_owned),
                    index,
                    seq: None,
                }),
                ..OutboundPlan::default()
            },
        )
    }

    #[tokio::test]
    async fn stream_start_sends_markdown_with_state_one() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = stream_plan(
            SendTarget::Private(OPENID.to_owned()),
            StreamKind::Start,
            None,
            None,
        );
        plan.message.text = "你好".to_owned();

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("单聊流式首片应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("你好"),
            "正文进 markdown.content（Go MessageSSE 口径）"
        );
        let stream = sent[0].stream.as_ref().expect("应带 stream");
        assert_eq!(stream.state, 1);
        assert_eq!(stream.index, 0);
        assert_eq!(stream.id, None);
    }

    #[tokio::test]
    async fn stream_finish_sends_state_ten_with_stream_id() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = stream_plan(
            SendTarget::Private(OPENID.to_owned()),
            StreamKind::Finish,
            Some("STREAM-1"),
            Some(2),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("单聊流式终片应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].markdown, None, "没有正文时不出 markdown 字段");
        let stream = sent[0].stream.as_ref().expect("应带 stream");
        assert_eq!(stream.state, 10, "finish 的 state 是 10");
        assert_eq!(stream.index, 2);
        assert_eq!(stream.id.as_deref(), Some("STREAM-1"));
    }

    /// Go `send_private_msg.go:141-142` / `:159-160`：续片 / 终片缺 `stream_msg_id` 只打日志
    /// 「跳过」——不打上游、也不回失败码（`sendStream` 仍返回 `present=true`，正文不再发）。
    /// Rust 此前整条回 `1400`，客户端看到的是参数错误而不是「无事可做」。
    #[tokio::test]
    async fn stream_pieces_without_id_are_skipped_like_go() {
        for kind in [StreamKind::Mid, StreamKind::Finish] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let mut plan = stream_plan(
                SendTarget::Private(OPENID.to_owned()),
                kind.clone(),
                None,
                Some(1),
            );
            // 正文与码同条时 Go 同样不发（present=true 直接 return）
            plan.message.text = "续写正文".to_owned();

            let outcome = execute_report(&context, &plan, &deps(&media, None))
                .await
                .expect("缺 id 是跳过，不是 1400");

            assert_eq!(
                outcome.message_id, EMPTY_MESSAGE_ID,
                "跳过按空消息回执（message_id 0）: {kind:?}"
            );
            assert!(outcome.message.is_none(), "跳过不是降级: {kind:?}");
            assert!(api.sent().is_empty(), "缺 id 不应发送: {kind:?}");
        }
    }

    /// 单聊 `[CQ:stream]` 的接受面对齐 Go **默认链**：`type` 或 `qq` 任一非空就吞码
    /// （`handlers/cqparse/handlers_content.go:157-176` 的 resolveStream），取值形状不校验。
    /// `type=start` 照样走流式路径发首片（Go `send_private_msg.go:124-139` 的 `case "start"`：
    /// 缺 `qq` 只影响缓存键，不影响这一片发不发）。真机泄漏的 `[CQ:stream,type=start,data={…}]`
    /// 正是「`type` 有值、`qq` 缺」这一形态。
    #[tokio::test]
    async fn stream_without_qq_is_swallowed_into_the_stream_path() {
        for text in [
            "[CQ:stream,type=start]正文",
            r#"[CQ:stream,type=start,data={"foo":"bar"}]正文"#,
            "[CQ:stream,type=start,qq=abc]正文",
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = cq_request(SendTarget::Private(OPENID.to_owned()), text);

            let outcome = execute_report(&context, &plan, &deps(&no_media(), None))
                .await
                .unwrap_or_else(|err| panic!("单聊流式首片应发送: {text} → {err}"));

            let sent = api.sent();
            assert_eq!(sent.len(), 1, "首片只一条: {text}");
            assert_eq!(
                sent[0].msg_type,
                Some(msg_type::MARKDOWN),
                "走流式 msg_type=2: {text}"
            );
            let content = sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref())
                .unwrap_or_default();
            assert_eq!(content, "正文", "正文进 markdown.content: {text}");
            assert!(!content.contains("[CQ:stream"), "不出现字面量: {text}");
            assert_eq!(
                sent[0].stream.as_ref().map(|stream| stream.state),
                Some(1),
                "start 的 state 是 1: {text}"
            );
            assert_eq!(outcome.message_id, "MSG-1", "回执 ok: {text}");
        }
    }

    /// `type` 缺省 / 非三枚举（`[CQ:stream,qq=123]`、`type=weird`）：Go `sendStream` 的
    /// `switch streamType` 无 case 命中 ⇒ 码已被 Splice 移除、**什么都不发**、也不回失败码
    /// （`handlers/send_private_msg.go:124-175`；`present=true` 让正文同样不发）。Rust 此前回 1400。
    #[tokio::test]
    async fn stream_unknown_stage_is_swallowed_with_empty_receipt() {
        for text in ["[CQ:stream,qq=123]正文", "[CQ:stream,type=weird,qq=1]正文"] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = cq_request(SendTarget::Private(OPENID.to_owned()), text);

            let outcome = execute_report(&context, &plan, &deps(&no_media(), None))
                .await
                .unwrap_or_else(|err| panic!("未知阶段是「无事可做」，不是 1400: {text} → {err}"));

            assert!(api.sent().is_empty(), "未知阶段不打上游: {text}");
            assert_eq!(
                outcome.message_id, EMPTY_MESSAGE_ID,
                "空消息回执（message_id 0）: {text}"
            );
            assert!(outcome.message.is_none(), "不是降级: {text}");
        }
    }

    /// 群聊目标带 `[CQ:stream]`：Go 群链**静默忽略**该码——解析期 cqparse 已吞码
    /// （`handlers/cqparse/handlers_content.go:157-176`），群发送链 `SendFoundItemsGroup`
    /// （`handlers/outbound_bridge.go:484-630`）里没有任何 `foundItems["stream"]` 分支 ⇒
    /// 码消失、正文照发、`retcode 0`（纯码消息则 `message_id 0`，同 `:542` 的空正文标准）。
    /// Rust 此前整条回 `1400`（旧用例 `stream_in_group_is_a_request_error`）。
    #[tokio::test]
    async fn stream_in_group_is_silently_ignored_like_go() {
        for (text, body) in [
            ("[CQ:stream,type=start,qq=123]正文", Some("正文")),
            (
                r#"[CQ:stream,type=start,data={"foo":"bar"}]正文"#,
                Some("正文"),
            ),
            ("[CQ:stream,type=start,qq=123]", None),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = cq_request(SendTarget::Group(OPENID.to_owned()), text);

            let outcome = execute_report(&context, &plan, &deps(&no_media(), None))
                .await
                .unwrap_or_else(|err| panic!("群聊 stream 不应 1400: {text} → {err}"));

            let sent = api.sent();
            if let Some(body) = body {
                assert_eq!(sent.len(), 1, "正文照发、只一条: {text}");
                assert_eq!(sent[0].msg_type, None, "群聊不带 stream / markdown: {text}");
                let content = sent[0].content.as_deref().unwrap_or_default();
                assert_eq!(content, body, "码被吞、正文保留: {text}");
                assert!(!content.contains("[CQ:stream"), "不出现字面量: {text}");
                assert_eq!(outcome.message_id, "MSG-1", "回执 ok: {text}");
            } else {
                assert!(sent.is_empty(), "纯码消息不打上游: {text}");
                assert_eq!(
                    outcome.message_id, EMPTY_MESSAGE_ID,
                    "空消息回执（message_id 0）: {text}"
                );
            }
            assert!(outcome.message.is_none(), "不是降级: {text}");
        }
    }

    // ---- music ----

    /// `get_song_detail_yqq` 的最小响应（字段标准同 Go `track_info`）。
    const MUSIC_JSON: &str = r#"{"songinfo":{"data":{"track_info":{"mid":"003OUlho2HcRHC","name":"晴天","singer":[{"name":"周杰伦"}],"album":{"mid":"000MkMni19ClKG"}}}}}"#;

    fn music_json_media(body: &str) -> MediaRuntime {
        MediaRuntime::with_transport(Arc::new(FakeTransport::new(body.as_bytes())))
    }

    fn music_plan() -> SendRequest {
        group_request(OutboundPlan {
            qqmusic: vec!["003OUlho2HcRHC".to_owned()],
            ..OutboundPlan::default()
        })
    }

    #[tokio::test]
    async fn music_is_queried_and_sent_as_markdown_with_keyboard() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-MUSIC"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = music_json_media(MUSIC_JSON);
        let plan = music_plan();

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("音乐应查曲目后发送 markdown");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(sent[0].content, None, "markdown 消息的 content 必须为空");
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some(
                "![图片 #180px #180px](https://y.gtimg.cn/music/photo_new/T002R180x180M000000MkMni19ClKG.jpg)\r晴天\r周杰伦"
            )
        );
        // 键盘逐字段照 Go `createMusicKeyboard`；配置缺省时 music_prefix 是空串，data 仍带那个空格
        assert_eq!(
            sent[0].keyboard,
            Some(serde_json::json!({
                "content": {"rows": [{"buttons": [
                    {
                        "render_data": {"label": "立刻播放", "visited_label": "已播放", "style": 1},
                        "action": {
                            "type": 0,
                            "permission": {"type": 2},
                            "data": "https://i.y.qq.com/v8/playsong.html?platform=11&appshare=android_qq&appversion=10030010&hosteuin=oKnlNenz7i-s7c**&songmid=003OUlho2HcRHC&type=0&appsongtype=1&_wv=1&source=qq&ADTAG=qfshare",
                            "unsupport_tips": "请升级新版手机QQ",
                            "anchor": 0,
                            "enter": false,
                            "reply": false
                        }
                    },
                    {
                        "render_data": {"label": "我也要点歌", "visited_label": "再次点歌", "style": 1},
                        "action": {
                            "type": 2,
                            "permission": {"type": 2},
                            "data": " ",
                            "unsupport_tips": "请升级新版手机QQ",
                            "anchor": 0,
                            "enter": false,
                            "reply": false
                        }
                    }
                ]}]}
            }))
        );
    }

    #[tokio::test]
    async fn music_keyboard_uses_configured_prefix() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-MUSIC"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  music_prefix: 点歌\n");
        let media = music_json_media(MUSIC_JSON);

        execute(&context, &music_plan(), &deps(&media, None))
            .await
            .expect("音乐应发送成功");

        let sent = api.sent();
        let keyboard = sent[0].keyboard.as_ref().expect("音乐消息必须带键盘");
        assert_eq!(
            keyboard.pointer("/content/rows/0/buttons/1/action/data"),
            Some(&serde_json::json!("点歌 "))
        );
    }

    #[tokio::test]
    async fn music_query_failure_falls_back_to_share_text() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-TEXT"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = music_json_media("not json");
        let plan = music_plan();

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("查询失败仍应发出分享文案");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(
            sent[0].content.as_deref(),
            Some("分享一首 QQ 音乐：003OUlho2HcRHC"),
            "查询失败保留原降级文案"
        );
        assert_eq!(sent[0].msg_type, None, "降级后是普通文本消息");
        assert_eq!(sent[0].keyboard, None, "降级后不伪造键盘");
    }

    #[tokio::test]
    async fn music_with_markdown_is_sent_as_a_second_message() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-MD")
                .with_send("MSG-MUSIC"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = music_json_media(MUSIC_JSON);
        let plan = group_request(OutboundPlan {
            qqmusic: vec!["003OUlho2HcRHC".to_owned()],
            ..markdown_plan("# 标题")
        });

        let message_id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown 与音乐应各成一条（Go foundItems 循环口径）");

        assert_eq!(message_id, "MSG-MUSIC", "回执取最后一条（音乐条）");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "markdown 一条 + 音乐一条");
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("# 标题"),
            "markdown 仍是主消息"
        );
        assert_eq!(sent[1].msg_type, Some(msg_type::MARKDOWN));
        assert!(
            sent[1]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref())
                .is_some_and(|content| content.contains("晴天")),
            "音乐另起一条，不被 markdown 吞掉"
        );
        assert!(sent[1].keyboard.is_some(), "音乐条自带键盘");
    }

    #[tokio::test]
    async fn music_with_card_sends_card_then_music() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-CARD")
                .with_send("MSG-MUSIC"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = music_json_media(MUSIC_JSON);
        let mut plan = group_request(card_plan());
        plan.message.plan.qqmusic = vec!["003OUlho2HcRHC".to_owned()];

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("卡片与音乐应各成一条");

        let sent = api.sent();
        assert_eq!(sent.len(), 2, "卡片一条 + 音乐一条");
        assert_eq!(sent[0].msg_type, Some(msg_type::CARD));
        assert_eq!(sent[1].msg_type, Some(msg_type::MARKDOWN));
        assert!(sent[1].keyboard.is_some(), "音乐条自带键盘");
    }

    #[tokio::test]
    async fn music_only_with_cq_keyboard_is_a_request_error() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-MUSIC"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = music_json_media(MUSIC_JSON);
        let mut plan = music_plan();
        plan.message.plan.keyboard = keyboard_plan(r#"{"content":{"rows":[]}}"#).keyboard;

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("纯音乐 + 独立 [CQ:keyboard] 应拒绝（两者抢同一个键盘字段）");

        assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
        assert!(api.sent().is_empty(), "被拒绝的消息不应发送");
    }

    #[tokio::test]
    async fn unknown_image_is_still_a_request_error() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            unknown_images: vec![MediaRef::Unknown("FILE-INFO".to_owned())],
            ..OutboundPlan::default()
        });

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("unknown_image 仍是 1400");

        assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
        assert!(api.sent().is_empty(), "不支持的段不应发送");
    }

    /// P80 改写（原 P79 `unconsumable_avatar_and_music_are_sent_as_literal_text`）：
    /// 带 `qq` 的 avatar 段已改走「发真图」标准（见下方 P80 段用例），字面形态只剩
    /// **无 `qq`** 的 avatar 与**形态不命中**的 music（Go cqparse 的 `Replacement: tok.Raw`，
    /// `handlers/cqparse/handlers_media.go:122-124`）。按生产链 `MessageOut::from_content`
    /// 构造（旧用例手工把整条原文塞回 `text`，会把已消费的段重复留在正文里）。
    #[tokio::test]
    async fn avatar_without_qq_and_music_stay_literal_text() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let text = "看 [CQ:avatar] 和 [CQ:avatar,qq=] 和 [CQ:music,type=163,id=1]";
        let request_plan = cq_request(SendTarget::Group(OPENID.to_owned()), text);

        execute(&context, &request_plan, &deps(&media, None))
            .await
            .expect("无 qq 的 avatar 与不命中形态的 music 都应按字面发出");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].msg_type, None, "纯文本消息不带 msg_type");
        assert_eq!(sent[0].content.as_deref(), Some(text), "字面逐字节保留");
    }

    // ---- P80：avatar 出站图片化（Go 段路径 / cqparse 标准） ----

    /// `[CQ:avatar,qq=<虚拟号>]` → 反查 openid → `q.qlogo.cn` 真图（`handlers/get_avatar.go:87-91`
    /// 的 URL 模板即唯一定型的标准答案样例；出站请求体含运行时 `file_info`，无法离线固化）。
    ///
    /// 走真握手（`SendRequest` serde 往返）：`OutboundPlan` 没有 serde derive，线上形态是
    /// `plan.to_segments()`，字段不进 `to_segments` 就会在这里静默消失。
    #[tokio::test]
    async fn avatar_becomes_qlogo_image_after_handshake() {
        let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 10001\n");
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let transport = FakeTransport::new(b"PNG-BYTES");
        let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
        let request = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:avatar,qq={vuin}]"),
        );
        let wired: SendRequest =
            serde_json::from_value(serde_json::to_value(&request).expect("序列化失败"))
                .expect("反序列化失败");
        assert_eq!(wired, request, "握手必须保真（含 avatars）");

        let message_id = execute(&context, &wired, &deps(&media, None))
            .await
            .expect("头像应发送成功");
        assert_eq!(message_id, "MSG-1");

        let requests = transport.requests();
        assert_eq!(requests.len(), 1, "头像必须先经下载器");
        assert_eq!(
            requests[0].url,
            format!("https://q.qlogo.cn/qqapp/10001/{MEMBER_OPENID}/640")
        );
        let uploads = api.uploads();
        assert_eq!(uploads.len(), 1, "上传恰好一次");
        assert_eq!(uploads[0].file_type, file_type::IMAGE);

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(
            sent[0].media.as_ref().map(|media| media.file_info.as_str()),
            Some("FILE-INFO")
        );
        assert_eq!(sent[0].msg_type, Some(msg_type::RICH_MEDIA));
        assert!(sent[0].content.is_none(), "正文不带 avatar 码");
    }

    /// 反查失败 / 非数字 qq ⇒ 吞段 + `warn`：不下载、不上传、不 `1400`
    /// （`handlers/cqparse/handlers_media.go:129-132`、`handlers/message_parser.go:1004`）。
    ///
    /// 只有头像且反查失败时正文也空 ⇒ 命中 P81 的空回执出口（Go 是消费完段才判
    /// `messageText == "" && len(foundItems) == 0`，`send_group_msg.go:557-562`），
    /// 回 `"0"` 且不调上游；有正文时其余文本照发。
    #[tokio::test]
    async fn avatar_resolve_failure_swallows_segment() {
        // 无 idmap：虚拟号与 32 位 OpenID 之外的形态都反查不出来，`abc` 更是解析即失败
        for qq in ["123", "abc"] {
            let api = Arc::new(FakeQqApi::default());
            let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 10001\n");
            let transport = FakeTransport::new(b"PNG-BYTES");
            let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
            let request = cq_request(
                SendTarget::Group(OPENID.to_owned()),
                &format!("[CQ:avatar,qq={qq}]"),
            );

            let message_id = execute(&context, &request, &deps(&media, None))
                .await
                .expect("头像反查失败不该让整条消息失败");
            assert_eq!(message_id, "0", "段被吞后无内容，应走空回执: {qq}");
            assert!(api.sent().is_empty(), "不应调用上游发送: {qq}");
            assert!(transport.requests().is_empty(), "不应尝试下载: {qq}");
        }

        // 有正文：头像段消失，其余文本原样发出
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 10001\n");
        let transport = FakeTransport::new(b"PNG-BYTES");
        let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
        let request = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            "你好 [CQ:avatar,qq=123] 世界",
        );

        execute(&context, &request, &deps(&media, None))
            .await
            .expect("头像反查失败只吞段");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].content.as_deref(), Some("你好  世界"), "段位置留空");
        assert_eq!(sent[0].msg_type, None);
        assert!(transport.requests().is_empty(), "不应尝试下载");
    }

    /// `app_id` 未配置 ⇒ 吞段 + `warn`。**刻意偏离 Go**：Go 会拼出 `qqapp//<openid>/640`
    /// 的坏 URL 送去上游换 `1500`（`handlers/get_avatar.go:87-91`），本仓不发坏请求。
    ///
    /// 用 32 位 OpenID 直通，把失败因素隔离到 `app_id` 一项上（不依赖 idmap）。
    #[tokio::test]
    async fn avatar_without_app_id_is_swallowed() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let transport = FakeTransport::new(b"PNG-BYTES");
        let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
        let request = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            &format!("看 [CQ:avatar,qq={MEMBER_OPENID}]"),
        );

        execute(&context, &request, &deps(&media, None))
            .await
            .expect("app_id 未配置不该让整条消息失败");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].content.as_deref(), Some("看 "));
        assert!(transport.requests().is_empty(), "不该把坏 URL 送去下载");
    }

    /// 头像与普通图片同现：段序是 image 先、avatar 后（头像追加在 `plan.images` 末尾），
    /// 各发一条 `msg_type=7`。Go 侧 `foundItems` 是 map，两类本就随机序，不追求严格同序。
    ///
    /// 普通图片用已上传的 `file_info`（`file=` 无协议前缀 ⇒ [`MediaRef::Unknown`]，不再上传），
    /// 这样一次真上传就够验证两条媒体条的次序。
    #[tokio::test]
    async fn avatar_and_image_are_sent_as_two_media_bodies() {
        let api = Arc::new(
            FakeQqApi::with_upload("AVATAR-FILE")
                .with_send("MSG-1")
                .with_send("MSG-2"),
        );
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 10001\n");
        let transport = FakeTransport::new(b"PNG-BYTES");
        let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
        let request = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:avatar,qq={MEMBER_OPENID}][CQ:image,file=IMAGE-FILE]"),
        );

        execute(&context, &request, &deps(&media, None))
            .await
            .expect("头像 + 图片都应发送成功");

        let requests = transport.requests();
        assert_eq!(requests.len(), 1, "只有头像需要下载");
        assert_eq!(
            requests[0].url,
            format!("https://q.qlogo.cn/qqapp/10001/{MEMBER_OPENID}/640")
        );
        assert_eq!(api.uploads().len(), 1, "只有头像需要上传");

        let sent = api.sent();
        assert_eq!(sent.len(), 2, "单条消息只有一个 media 槽，一段一条");
        assert_eq!(
            sent[0].media.as_ref().map(|media| media.file_info.as_str()),
            Some("IMAGE-FILE"),
            "图片段在前"
        );
        assert_eq!(
            sent[1].media.as_ref().map(|media| media.file_info.as_str()),
            Some("AVATAR-FILE"),
            "头像追加在末尾"
        );
        for body in &sent {
            assert_eq!(body.msg_type, Some(msg_type::RICH_MEDIA));
        }
    }

    /// `auto_escape = true` 不解析 CQ 码（与 Go 同标准）：avatar 码原样发出、不下载。
    #[tokio::test]
    async fn auto_escape_keeps_avatar_code_verbatim() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 10001\n");
        let transport = FakeTransport::new(b"PNG-BYTES");
        let media = MediaRuntime::with_transport(Arc::new(transport.clone()));
        let request = SendRequest {
            target: SendTarget::Group(OPENID.to_owned()),
            message: MessageOut::from_content(
                &MessageContent::Text("[CQ:avatar,qq=1]".to_owned()),
                true,
            ),
            wakeup: false,
            echo_context: EchoContext::default(),
        };

        execute(&context, &request, &deps(&media, None))
            .await
            .expect("auto_escape 消息应原样发送");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].content.as_deref(), Some("[CQ:avatar,qq=1]"));
        assert!(
            transport.requests().is_empty(),
            "auto_escape 不解析、不下载"
        );
    }

    // ---- P81：纯码空消息 / 字面保留 ----

    /// Go `send_group_msg.go:557-562`：CQ 管线把正文吃干净、也没留下任何 foundItems 时
    /// 直接回执成功、不调 QQ API。`[CQ:card]`（无参）在协议层就是静默丢弃，
    /// 正好落进这个出口（群聊 / 私聊都走同一条 `execute`）。
    #[tokio::test]
    async fn empty_pure_code_message_acks_without_sending() {
        for target in [
            SendTarget::Group(OPENID.to_owned()),
            SendTarget::Private(OPENID.to_owned()),
        ] {
            let api = Arc::new(FakeQqApi::default());
            let (_dir, context) = context(Arc::clone(&api));
            let plan = cq_request(target, "[CQ:card]");

            let message_id = execute(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("纯码空消息应成功回执");

            assert_eq!(
                message_id, "0",
                "无真实消息 ID 时如实置 0（Go resp=nil 分支）"
            );
            assert!(api.sent().is_empty(), "不应调用上游发送");
        }
    }

    /// P83：管理码不再是 1400——`set_group` 的 L1 解析期缺陷（这里 `action` 未知）原样留
    /// 字面，照常发送（`member` 例外，见下一条）。
    #[tokio::test]
    async fn malformed_management_code_is_sent_as_literal() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            "hi[CQ:set_group,action=nonsense,user_id=1]",
        );

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("L1 缺陷留字面、照常发送");

        let sent = api.sent();
        assert_eq!(sent.len(), 1, "字面照常发出");
        let content = sent[0].content.as_deref().unwrap_or_default();
        assert!(
            content.starts_with("hi[CQ:set_group"),
            "set_group L1 缺陷原样留字面: {content:?}"
        );
    }

    /// P83 F5：`[CQ:member]` 的 L1 缺陷（这里缺 `type`）按 Go `cqcode.go:331` 无条件吞码——
    /// 码消失、正文其余照发（`set_group` 只有未知 / 缺失 action 才留字面）。
    #[tokio::test]
    async fn malformed_member_code_is_swallowed_and_body_is_kept() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            "hi[CQ:member,qq=123,group_id=456]",
        );

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("member L1 缺陷吞码、正文照发");

        let sent = api.sent();
        assert_eq!(sent.len(), 1, "正文照常发出");
        let content = sent[0].content.as_deref().unwrap_or_default();
        assert_eq!(content, "hi", "管理码被吞、其余正文保留: {content:?}");
    }

    /// 无消费点的码按字面发出（Go legacy 保留 `tok.Raw`），不再整条 1400。
    #[tokio::test]
    async fn unconsumable_code_is_sent_as_literal_text() {
        // `[CQ:stream]`（两个参数都空）是 Go 回填 `tok.Raw` 的形态（`handlers_content.go:165-170`）；
        // `type` / `qq` 任一非空则是吞码路径，见 `stream_*` 系列用例。
        for text in ["[CQ:face,id=1]", "[CQ:markdown]", "[CQ:stream]"] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = cq_request(SendTarget::Group(OPENID.to_owned()), text);

            execute(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("字面形态应按文本发出");

            let sent = api.sent();
            assert_eq!(sent.len(), 1, "只发一条: {text}");
            assert_eq!(sent[0].msg_type, None, "纯文本消息不带 msg_type: {text}");
            assert_eq!(sent[0].content.as_deref(), Some(text), "字面逐字节保留");
        }
    }

    #[tokio::test]
    async fn markdown_without_content_is_a_request_error() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            OutboundPlan {
                markdown: vec![
                    MarkdownPayload::from_json(r#"{"custom_template_id":"TPL"}"#)
                        .expect("markdown 载荷"),
                ],
                ..OutboundPlan::default()
            },
        );

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("缺 content 必须拒绝");
        assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
        assert!(api.sent().is_empty(), "非法 markdown 不应发送");
    }

    // ---- card ----

    #[tokio::test]
    async fn card_plan_sends_msg_type_eight_for_group_and_private() {
        for target in [
            SendTarget::Group(OPENID.to_owned()),
            SendTarget::Private(OPENID.to_owned()),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let plan = request(target, card_plan());

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("卡片应发送成功");

            let sent = api.sent();
            assert_eq!(
                sent[0].msg_type,
                Some(msg_type::CARD),
                "卡片必须是 msg_type=8"
            );
            assert_eq!(sent[0].content, None, "卡片消息的 content 必须为空");
            let card = sent[0].card.as_ref().expect("card 必须有值");
            assert_eq!(card.card_type, "tuwen");
            assert_eq!(card.content.title.as_deref(), Some("标题"));
            assert_eq!(
                card.content.pic_url.as_deref(),
                Some("https://example.com/a.png")
            );
        }
    }

    /// 缺 `title` 的卡片按 Go「跳过卡片消息发送」的降级标准：丢卡片、正文照发、回执 ok。
    #[tokio::test]
    async fn card_without_title_is_dropped_and_body_is_sent() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = request(
            SendTarget::Group(OPENID.to_owned()),
            OutboundPlan {
                card: vec![CardPayload::from_fields(&CardFields {
                    desc: Some("有描述没标题".to_owned()),
                    pic: Some("https://example.com/a.png".to_owned()),
                    url: Some("https://example.com/a".to_owned()),
                    ..CardFields::default()
                })],
                ..OutboundPlan::default()
            },
        );
        plan.message.text = "正文".to_owned();

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("非法卡片应丢弃而不是失败");

        assert_eq!(outcome.message_id, "MSG-1", "正文照发");
        assert_eq!(outcome.message, None, "丢卡片不写 message（Go 同口径）");
        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert!(sent[0].card.is_none(), "卡片必须被丢弃");
        assert_eq!(sent[0].content.as_deref(), Some("正文"), "正文照发");
    }

    /// 纯卡片消息（无正文）的 `pic_url` 不是 https（现场插件发 `qqbot-media://image/v1/…`）⇒
    /// 卡片按 Go 标准丢弃后，计划里已无任何可发内容。
    ///
    /// Go 的判空在**处理之后**：`handlers/send_group_msg.go:537-542`（正文 trim 后为空且
    /// `foundItems` 空 ⇒ 回执成功、不调 API）；纯卡片走 `:725-767` 的独立分支，pic/url 为空时
    /// `:730-731` 只打日志并 `delete(foundItems, "card")`，随后的发送循环 `:771-776` 一个可发
    /// 项都没有 ⇒ 全程零上游调用。此前 Rust 只在 compose 之前判空，卡片在 compose 内部被丢弃后
    /// 照样带着只剩被动身份的裸条打上游（只是省略 `content`），换来 `40034030 消息content字段
    /// 不能为空` ⇒ `1500` ⇒ 插件侧 ActionFailed（现场日志 2026-11-28 22:12）。
    ///
    /// 回执：`execute` 回 [`EMPTY_MESSAGE_ID`] ⇒ 分发器渲染 `retcode 0` + `data.message_id 0`
    /// （见 `dispatcher::empty_receipt_is_numeric_zero_in_both_modes`）。
    #[tokio::test]
    async fn card_dropped_with_nothing_left_acks_without_upstream() {
        // 插件发的就是这种终值：`qqbot-media://` 不是 http(s)，`resolveCardPic` 原样留着，
        // 四字段校验因此判「pic_url 必须是 https 链接」。
        const CARD: &str = "[CQ:card,title=标题,desc=描述,\
                            pic=qqbot-media://image/v1/token,url=https://example.com/a]";
        for (label, target, member) in [
            (
                "群聊",
                SendTarget::Group(OPENID.to_owned()),
                Some(MEMBER_OPENID),
            ),
            ("私聊", SendTarget::Private(OPENID.to_owned()), None),
        ] {
            let api = Arc::new(FakeQqApi::default());
            let (_dir, context) = echo_context(Arc::clone(&api), "  lazy_message_id: true\n");
            let echo = EchoStore::new();
            // 现场请求体是 `{"msg_id":"…","msg_seq":1}`：懒池命中 ⇒ 条上只剩被动身份，
            // 正是「判空放行后打了上游」的那条路径。
            match member {
                Some(member) => {
                    echo.add_lazy_message_id_v2(OPENID, member, "POOL-MSG", SystemTime::now());
                }
                None => {
                    echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
                }
            }
            let mut plan = cq_request(target, CARD);
            plan.echo_context.user_id = member.map(str::to_owned);
            assert_eq!(
                plan.message.plan.card.len(),
                1,
                "{label}: 卡片载荷应进计划（不是协议层丢弃）"
            );

            let outcome = execute_report(&context, &plan, &deps(&no_media(), Some(&echo)))
                .await
                .expect("丢卡后无可发内容应回执成功");

            assert_eq!(
                outcome.message_id, EMPTY_MESSAGE_ID,
                "{label}: 无可发内容时 message_id 为 0"
            );
            assert_eq!(
                outcome.message, None,
                "{label}: 丢卡不写 message（Go 同口径）"
            );
            assert!(api.sent().is_empty(), "{label}: 零上游调用");
        }
    }

    /// 「合成后再判空」不能误伤合法非空形态：只有 keyboard / markdown / 媒体 / input_notify
    /// 都没有正文，但都是可发内容，必须照常打上游（Go 的判空看的是正文 + `foundItems`，
    /// 这四个都命不中空回执）。
    #[tokio::test]
    async fn payload_only_forms_still_reach_upstream() {
        // 只有 `[CQ:keyboard]`：Go `send_group_msg.go:601-615` 把它挂到文本条上，`:513` 的
        // `len(foundItems["keyboard"]) > 0` 正是为它留的入口。
        {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = group_request(keyboard_plan(r#"{"content":{"rows":[]}}"#));

            execute(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("只有键盘也应发送");
            assert_eq!(api.sent().len(), 1, "只有键盘必须打上游");
        }

        {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = group_request(markdown_plan("# 标题"));

            execute(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("只有 markdown 也应发送");
            assert_eq!(api.sent().len(), 1, "只有 markdown 必须打上游");
        }

        {
            let api = Arc::new(FakeQqApi::with_upload("FILE-INFO").with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"PNG-BYTES")));
            let plan = group_request(image_plan(MediaRef::Url(
                "https://example.com/a.png".to_owned(),
            )));

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("只有媒体也应发送");
            assert_eq!(api.sent().len(), 1, "只有媒体必须打上游");
        }

        // 只有 `[CQ:input_notify]`（单聊专属）
        {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = input_notify_plan(SendTarget::Private(OPENID.to_owned()), None);

            execute(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("只有 input_notify 也应发送");
            assert_eq!(api.sent().len(), 1, "只有 input_notify 必须打上游");
        }
    }

    /// 卡片**发送**失败（上游 `40034141 图片转存失败`）与卡片校验失败同族降级：只丢卡片那一发、
    /// 后续媒体条照发，回执 `retcode 0` / `data.message_id 0` / 上游错误文本进 `message`。
    ///
    /// Go `handlers/send_group_msg.go:666-679`：卡片塞进 `groupMessage` 后走与文本同一条
    /// `resp, err = apiv2.PostGroupMessage(...)`，错误分支只 `mylog.Printf` + `SaveError`、
    /// **不改 retcode**；`:705-722` 的 `SendResponse` 照常回执（现场日志 2026-11-29 01:11：
    /// 合法卡片被上游回 `40034141`，Rust 此前回 `1500` ⇒ 插件侧 ActionFailed）。
    #[tokio::test]
    async fn card_send_failure_degrades_and_keeps_media() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(Error::Upstream {
                    code: 40_034_141,
                    message: "图片转存失败，请重试".to_owned(),
                })
                .with_send("MSG-IMG"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let plan = group_request(OutboundPlan {
            images: vec![MediaRef::Unknown("FILE-1".to_owned())],
            ..card_plan()
        });

        let outcome = execute_report(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("卡片发送失败应降级而不是真失败");

        assert_eq!(outcome.message_id, EMPTY_MESSAGE_ID, "降级回 message_id 0");
        let message = outcome.message.expect("降级必须带回上游错误文本");
        assert!(
            message.contains("40034141"),
            "错误文本应含上游 code: {message}"
        );
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "卡片那一发 + 媒体那一发");
        assert_eq!(sent[0].msg_type, Some(msg_type::CARD), "先发卡片");
        assert_eq!(
            sent[1].media.as_ref().map(|media| media.file_info.as_str()),
            Some("FILE-1"),
            "媒体照发"
        );
    }

    /// 纯卡片（无媒体 / 无正文）发送失败：只有那一发打上游，回执同样降级成 ok/0 + `message`。
    #[tokio::test]
    async fn pure_card_send_failure_degrades_to_empty_receipt() {
        let api = Arc::new(FakeQqApi::default().with_send_error(Error::Upstream {
            code: 40_034_141,
            message: "图片转存失败，请重试".to_owned(),
        }));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = group_request(card_plan());

        let outcome = execute_report(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("纯卡片发送失败应降级");

        assert_eq!(outcome.message_id, EMPTY_MESSAGE_ID);
        assert!(
            outcome.message.expect("应带错误文本").contains("40034141"),
            "错误文本应含上游 code"
        );
        let sent = api.sent();
        assert_eq!(sent.len(), 1, "只打一次上游（卡片那一发）");
        assert_eq!(sent[0].msg_type, Some(msg_type::CARD));
    }

    #[tokio::test]
    async fn markdown_wins_over_card() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            OutboundPlan {
                markdown: vec![
                    MarkdownPayload::from_json(r##"{"content":"# 标题"}"##).expect("markdown 载荷"),
                ],
                card: vec![CardPayload::from_fields(&CardFields {
                    title: Some("卡片标题".to_owned()),
                    ..CardFields::default()
                })],
                ..OutboundPlan::default()
            },
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown 与 card 同现应发送");

        let sent = api.sent();
        assert_eq!(
            sent[0].msg_type,
            Some(msg_type::MARKDOWN),
            "markdown 胜 card"
        );
        assert!(sent[0].card.is_none(), "card 必须让位");
    }

    #[tokio::test]
    async fn markdown_with_one_image_sends_markdown_then_media() {
        let api = Arc::new(
            FakeQqApi::with_upload("FILE-1")
                .with_send("MSG-MD")
                .with_send("MSG-IMG"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"PNG-BYTES")));
        let plan = group_request(OutboundPlan {
            images: vec![MediaRef::Url("https://example.com/a.png".to_owned())],
            ..markdown_plan("# 标题")
        });

        let message_id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown + 图片应拆成两条发送");

        assert_eq!(message_id, "MSG-IMG", "回执取最后一条（媒体条）");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "markdown 一条 + 图片一条");
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert!(
            sent[0].content.is_none(),
            "markdown 条正文走 markdown.content"
        );
        assert!(sent[0].media.is_none(), "markdown 条不占 media 槽");
        assert_eq!(sent[1].msg_type, Some(msg_type::RICH_MEDIA));
        assert!(sent[1].markdown.is_none(), "媒体条不带 markdown");
        assert!(sent[1].content.is_none(), "媒体条没有正文");
        assert_eq!(
            sent[1].media.as_ref().map(|media| media.file_info.as_str()),
            Some("FILE-1")
        );
    }

    #[tokio::test]
    async fn markdown_with_two_images_sends_three_messages_in_plan_order() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-MD")
                .with_send("MSG-A")
                .with_send("MSG-B"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            // `Unknown` 已是上游 file_info：免上传，只验拆条与顺序
            images: vec![
                MediaRef::Unknown("FILE-A".to_owned()),
                MediaRef::Unknown("FILE-B".to_owned()),
            ],
            ..markdown_plan("# 标题")
        });

        let message_id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown + 两图应拆成三条发送");

        assert_eq!(message_id, "MSG-B", "回执取最后一条");
        let sent = api.sent();
        assert_eq!(sent.len(), 3, "markdown 一条 + 每图一条");
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        let infos = sent[1..]
            .iter()
            .map(|message| message.media.as_ref().map(|media| media.file_info.as_str()))
            .collect::<Vec<_>>();
        assert_eq!(
            infos,
            vec![Some("FILE-A"), Some("FILE-B")],
            "媒体条按计划顺序发出"
        );
    }

    #[tokio::test]
    async fn keyboard_and_reply_ride_on_the_markdown_body_only() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-MD")
                .with_send("MSG-IMG"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = group_request(OutboundPlan {
            keyboard: vec![KeyboardPayload {
                raw: r#"{"id":"tpl_1"}"#.to_owned(),
            }],
            images: vec![MediaRef::Unknown("FILE-1".to_owned())],
            ..markdown_plan("# 标题")
        });
        plan.message.plan.reply_msg_id = Some(Ob11Id::str("MSG-REF"));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown + 键盘 + 图片应发送成功");

        let sent = api.sent();
        assert_eq!(sent.len(), 2);
        assert_eq!(
            sent[0].keyboard,
            Some(serde_json::json!({"id": "tpl_1"})),
            "键盘只挂 markdown 条"
        );
        assert_eq!(
            sent[0].msg_id.as_deref(),
            Some("MSG-REF"),
            "reply 只挂 markdown 条"
        );
        assert!(sent[1].keyboard.is_none(), "媒体条不带键盘");
        assert!(sent[1].msg_id.is_none(), "媒体条不带 reply");
    }

    #[tokio::test]
    async fn failed_media_body_does_not_block_later_bodies() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-MD")
                .with_send_error(Error::Upstream {
                    code: 40_054_005,
                    message: "msgseq 去重".to_owned(),
                })
                .with_send("MSG-B"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            images: vec![
                MediaRef::Unknown("FILE-A".to_owned()),
                MediaRef::Unknown("FILE-B".to_owned()),
            ],
            ..markdown_plan("# 标题")
        });

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("单条媒体失败不能挡住后面的条");

        assert_eq!(
            outcome.message_id, EMPTY_MESSAGE_ID,
            "有降级时回执 message_id 归 0（Go 同口径）"
        );
        assert!(
            outcome
                .message
                .as_deref()
                .is_some_and(|text| text.contains("msgseq 去重")),
            "回执带上游错误文本: {outcome:?}"
        );
        assert_eq!(api.sent().len(), 3, "失败的那条不阻断后续发送");
    }

    #[tokio::test]
    async fn failed_first_media_body_does_not_block_the_next_image() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(Error::Upstream {
                    code: 40_054_005,
                    message: "msgseq 去重".to_owned(),
                })
                .with_send("MSG-B"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            images: vec![
                MediaRef::Unknown("FILE-A".to_owned()),
                MediaRef::Unknown("FILE-B".to_owned()),
            ],
            ..OutboundPlan::default()
        });

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("首条失败不能挡住后面的媒体条");

        assert_eq!(
            outcome.message_id, EMPTY_MESSAGE_ID,
            "首条媒体失败降级即回 0（Go 同口径）"
        );
        assert_eq!(api.sent().len(), 2, "首条失败不阻断后续发送");
    }

    #[tokio::test]
    async fn card_with_media_sends_card_then_media() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-CARD")
                .with_send("MSG-IMG"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            images: vec![MediaRef::Unknown("FILE-1".to_owned())],
            ..card_plan()
        });

        let message_id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("card 与媒体应拆成两条发送");

        assert_eq!(message_id, "MSG-IMG", "回执取最后一条（媒体条）");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "卡片一条 + 媒体一条");
        assert_eq!(sent[0].msg_type, Some(msg_type::CARD), "卡片先发");
        assert!(sent[0].card.is_some(), "首条是卡片");
        assert!(sent[0].media.is_none(), "卡片条不占 media 槽");
        assert_eq!(sent[1].msg_type, Some(msg_type::RICH_MEDIA), "媒体后发");
        assert!(sent[1].card.is_none(), "媒体条不是卡片");
        assert_eq!(
            sent[1].media.as_ref().map(|media| media.file_info.as_str()),
            Some("FILE-1")
        );
    }

    // ---- @全员 ----

    #[tokio::test]
    async fn at_everyone_cq_is_rendered_as_tag_and_reserves_quota() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=all] 开会");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("@全员 应发送成功");

        let sent = api.sent();
        assert_eq!(
            sent[0].content.as_deref(),
            Some("<qqbot-at-everyone /> 开会"),
            "CQ 段必须归一成官方标签，且不留 CQ 残留"
        );
        assert!(
            idmap.read_config(SECTION, OPENID).is_ok(),
            "发送成功应留下当天计数"
        );
    }

    #[tokio::test]
    async fn at_everyone_literal_tag_is_also_accepted() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "<qqbot-at-everyone /> 开会",
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("字面标签应放行");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("<qqbot-at-everyone /> 开会")
        );
        assert!(
            idmap.read_config(SECTION, OPENID).is_ok(),
            "字面标签也要计数"
        );
    }

    #[tokio::test]
    async fn at_everyone_in_private_is_a_request_error() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Private(OPENID.to_owned()),
            "<qqbot-at-everyone /> 开会",
        );

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("单聊 @全员 必须拒绝");
        assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
        assert!(api.sent().is_empty(), "单聊 @全员 不应发送");
    }

    #[tokio::test]
    async fn second_at_everyone_in_same_group_same_day_is_rejected() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=all]开会");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("首次应放行");
        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("同日第二次必须拒绝");

        assert!(matches!(err, Error::Protocol(_)), "超限应映射 1400: {err}");
        assert_eq!(api.sent().len(), 1, "超限的第二次不应发送");
    }

    #[tokio::test]
    async fn whitespace_at_everyone_counts_once_per_day() {
        // 空白写法统一转成后同样只计 1 次额度：同日第二次（换一种空白写法）回 1400
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let first = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:at, qq = all] 开会",
        );

        execute(&context, &first, &deps(&media, None))
            .await
            .expect("空白写法首次应放行");
        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("<qqbot-at-everyone /> 开会"),
            "空白写法必须归一为官方标签"
        );

        let second = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:at,qq = ALL] 开会",
        );
        let err = execute(&context, &second, &deps(&media, None))
            .await
            .expect_err("同日第二次必须拒绝");

        assert!(matches!(err, Error::Protocol(_)), "超限应映射 1400: {err}");
        assert_eq!(api.sent().len(), 1, "超限的第二次不应发送");
    }

    #[tokio::test]
    async fn at_everyone_limit_switch_off_allows_repeats_without_counting() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1").with_send("MSG-2"));
        let (_dir, context) =
            context_with_settings(Arc::clone(&api), "  enable_at_everyone_limit: false\n");
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=all]开会");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("开关关闭时首次应放行");
        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("开关关闭时同日第二次也应放行");

        assert_eq!(api.sent().len(), 2, "开关关闭时不应拦截");
        assert!(
            idmap.read_config(SECTION, OPENID).is_err(),
            "开关关闭时不应写计数"
        );
    }

    #[tokio::test]
    async fn send_failure_rolls_back_the_at_everyone_quota() {
        let api =
            Arc::new(FakeQqApi::default().with_send_error(Error::Network("上游挂了".to_owned())));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=all]开会");

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("上游失败应返回错误");
        assert!(
            matches!(err, Error::Network(_)),
            "发送失败应映射 1500: {err}"
        );

        assert!(
            idmap.read_config(SECTION, OPENID).is_err(),
            "发送失败必须回滚计数"
        );
        crate::at_everyone::reserve(&idmap, OPENID).expect("回滚后应能再次占位");
    }

    #[tokio::test]
    async fn at_everyone_tag_inside_markdown_content_is_reserved_and_kept() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            OutboundPlan {
                markdown: vec![
                    MarkdownPayload::from_json(r#"{"content":"[CQ:at,qq=all] 早安"}"#)
                        .expect("markdown 载荷"),
                ],
                ..OutboundPlan::default()
            },
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown @全员 应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(sent[0].content, None, "markdown 消息的 content 为空");
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("<qqbot-at-everyone /> 早安")
        );
        assert!(
            idmap.read_config(SECTION, OPENID).is_ok(),
            "markdown 也要计数"
        );
    }

    #[tokio::test]
    async fn duplicate_at_everyone_tags_collapse_to_one() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        // 正文同时带字面标签与 `[CQ:at,qq=all]`，文本侧还有一个：统一转成后只能留一个
        let mut plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=all] 开会");
        plan.message.plan = markdown_plan("<qqbot-at-everyone /> 议题 [CQ:at,qq=all]");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("重复标签应归一后发送");

        let content = api.sent()[0]
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.clone())
            .expect("markdown 正文");
        assert_eq!(
            content.matches("<qqbot-at-everyone />").count(),
            1,
            "同一份正文只能有一个 @全员 标签: {content}"
        );
        assert_eq!(
            content.trim_end(),
            "<qqbot-at-everyone /> 开会\n 议题",
            "整段文本前置进正文后，重复标签只留第一个"
        );

        // 额度只按一条消息计一次：同群同日第二条必须被限流拒绝
        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("同日第二条必须拒绝");
        assert!(matches!(err, Error::Protocol(_)), "超限应映射 1400: {err}");
    }

    #[tokio::test]
    async fn uppercase_cq_at_all_is_treated_as_everyone() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=ALL] 开会");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("qq=ALL 应归一为 @全员 标签，而不是走 idmap 反查");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("<qqbot-at-everyone /> 开会")
        );
        assert!(
            idmap.read_config(SECTION, OPENID).is_ok(),
            "qq=ALL 同样要占当天额度"
        );
    }

    #[tokio::test]
    async fn at_everyone_with_space_before_comma_is_normalized() {
        // `[CQ:at ,qq=all]` / `[CQ:at , qq = ALL]`：空白形态同样统一转成标签并计 1 次额度；
        // `[CQ: at,...]`（`[CQ:` 与 `at` 之间的空白）同批钉桩，防止识别层漏判再次静默丢
        for (text, expected) in [
            ("[CQ:at ,qq=all] 开会", "<qqbot-at-everyone /> 开会"),
            ("[CQ:at , qq = ALL] 开会", "<qqbot-at-everyone /> 开会"),
            ("[CQ: at,qq=all] 开会", "<qqbot-at-everyone /> 开会"),
            ("[CQ: at , qq = ALL] 开会", "<qqbot-at-everyone /> 开会"),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let (_idmap_dir, idmap) = idmap_store();
            let context = context.with_idmap(Arc::clone(&idmap));
            let media = no_media();
            let plan = text_plan(SendTarget::Group(OPENID.to_owned()), text);

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("空白写法的 @全员 应归一为官方标签");

            assert_eq!(api.sent()[0].content.as_deref(), Some(expected), "{text}");

            // 额度只计一次：同群同日再来一条必须 1400
            let err = execute(&context, &plan, &deps(&media, None))
                .await
                .expect_err("同日第二条必须拒绝");
            assert!(
                matches!(err, Error::Protocol(_)),
                "{text} 的空白写法同样要占额度: {err}"
            );
        }
    }

    // ---- 文本路径的 @用户：缺 qq 原样透传，齐备才反查 ----

    #[tokio::test]
    async fn text_at_without_qq_is_passed_through() {
        // 文本路径缺 qq 不报错：原样透传（与 Go 一致），只有 markdown 才 1400
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let text = "[CQ:at] 你好 [CQ:at,foo] 世界 [CQ:at,qq=]";
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), text);

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("文本路径缺 qq 不应报错");

        let sent = api.sent();
        assert_eq!(
            sent[0].content.as_deref(),
            Some(text),
            "缺 qq 的 at 段必须原样保留"
        );
        assert_eq!(sent[0].msg_type, None, "纯文本不应带 msg_type");
    }

    #[tokio::test]
    async fn text_non_numeric_qq_is_passed_through() {
        // `[CQ:at,qq=<32 位 openid>]`：Go 的正则只认数字，openid 形态原样保留
        // （改前会被当成虚拟号反查，失败后整段删除）
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let text = format!("[CQ:at,qq={MEMBER_OPENID}] 你好");
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), &text);

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("文本路径非纯数字 qq 不应报错");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(text.as_str()),
            "非纯数字 qq 的 CQ 码必须原样保留"
        );
    }

    #[tokio::test]
    async fn text_at_with_space_before_comma_still_resolves() {
        // `[CQ:at ,qq=N]` 与紧凑写法同标准：照样反查成 `<@openid>`；
        // 裸 at 段（`[CQ:at ]`）仍按缺 qq 原样透传
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at ,qq={vuin}] 你好 [CQ:at ] 世界"),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("文本路径带空白的 at 段不应报错");

        let expected = format!("<@{MEMBER_OPENID}>  你好 [CQ:at ] 世界");
        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(expected.as_str()),
            "参数齐备的空白写法要反查（Go 追加尾空格 → 源文本的空格照留，故两个空格）"
        );
    }

    // ---- AppID ⇄ BotID ----

    /// 正文里的 AppID 换成 BotID，群聊与私聊同一标准（Go 两条 `transformMessageTextAt*`）。
    #[tokio::test]
    async fn text_replaces_app_id_with_bot_id_for_group_and_private() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1").with_send("MSG-2"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 102001234\n");
        let context = context.with_bot_id("2633000001");
        let media = no_media();

        for target in [
            SendTarget::Group(OPENID.to_owned()),
            SendTarget::Private(OPENID.to_owned()),
        ] {
            let plan = text_plan(target, "机器人 102001234 在线");
            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("文本消息应发送成功");
        }

        let sent = api.sent();
        assert_eq!(sent.len(), 2, "群聊与私聊各一条");
        for body in &sent {
            assert_eq!(body.content.as_deref(), Some("机器人 2633000001 在线"));
        }
    }

    /// CQ 码区间不受替换影响（Go 先占位再 `ReplaceAll`）。
    #[tokio::test]
    async fn text_does_not_replace_app_id_inside_cq_codes() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 102001234\n");
        let context = context.with_bot_id("2633000001");
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "102001234 [CQ:image,file=102001234.png] 102001234",
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("CQ 段内的数字不应触发替换");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            // `[CQ:image,…]` 参数逐字保留（at 段不走这里：文本路径按三段式改写，见
            // `text_at_mention_*`）
            Some("2633000001 [CQ:image,file=102001234.png] 2633000001")
        );
    }

    /// `do_not_replace_appid` 打开时正文逐字透传。
    #[tokio::test]
    async fn do_not_replace_appid_keeps_text_verbatim() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(
            Arc::clone(&api),
            "  app_id: 102001234\n  do_not_replace_appid: true\n",
        );
        let context = context.with_bot_id("2633000001");
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "机器人 102001234 在线",
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("开关打开时也应发送成功");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("机器人 102001234 在线")
        );
    }

    /// BotID 缺失或与 AppID 相同时是空操作（Go 用空串守卫，相等替换本就无变化）。
    #[tokio::test]
    async fn missing_or_equal_bot_id_keeps_app_id() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1").with_send("MSG-2"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 102001234\n");
        let media = no_media();

        for context in [context.clone(), context.with_bot_id("102001234")] {
            let plan = text_plan(
                SendTarget::Group(OPENID.to_owned()),
                "机器人 102001234 在线",
            );
            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("BotID 缺失时也应发送成功");
        }

        let sent = api.sent();
        assert_eq!(sent.len(), 2);
        for body in &sent {
            assert_eq!(body.content.as_deref(), Some("机器人 102001234 在线"));
        }
    }

    #[tokio::test]
    async fn text_at_mention_without_idmap_is_dropped() {
        // 未装配 idmap：数字虚拟号两处都拿不到 → 整段删除（Go `resolvePlainTextAtMentions`
        // 的 `return ""`），只 warn，不像 markdown 那样 1400
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:at,qq=123456] 你好",
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("文本路径反查失败不应报错");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(" 你好"),
            "反查失败整段删除，不留 CQ 原文（源文本的尾空格照留）"
        );
    }

    #[tokio::test]
    async fn text_avatar_cq_is_not_treated_as_at() {
        // `[CQ:avatar]` 不是 at 段：文本路径同样原样放行，不误判成缺 qq
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let text = "[CQ:avatar] 你好";
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), text);

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("非 at 的 CQ 码应原样放行");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(text),
            "非 at 段不得被改写"
        );
    }

    #[tokio::test]
    async fn text_at_mention_still_resolves_to_openid() {
        // 齐备的 at 段照旧走 idmap 反查 → 旧式 `<@openid>`
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at,qq={vuin}] 你好"),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("文本 @用户 应发送成功");

        let expected = format!("<@{MEMBER_OPENID}>  你好");
        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(expected.as_str()),
            "数字虚拟号仍要反查成 <@openid>（Go 追加尾空格 → 两个空格）"
        );
    }

    #[tokio::test]
    async fn text_at_mention_accepts_whitespace_params() {
        // 键名/取值两侧空白要照样解析（与 Go `cqAtNumRe` 的 `\s*` 同标准）
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at, qq = {vuin} ] 你好"),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("空白写法的 at 段也应发送成功");

        let expected = format!("<@{MEMBER_OPENID}>  你好");
        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(expected.as_str()),
            "空白写法不得把 at 段原样发出去（Go 追加尾空格 → 两个空格）"
        );
    }

    /// 用户名缓存命中：入站群消息把 `author.username` 写进 idmap 的 10 分钟表，
    /// 出站 `[CQ:at,qq=虚号]` 因此渲染成 `@用户名 `（写侧由 inbound 的
    /// `group_message_caches_author_username` 覆盖，这里只验读侧）。
    #[tokio::test]
    async fn text_at_mention_uses_cached_user_name() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        // Go `StoreUserName(虚号, data.Author.Username)`，`Inbound::group_message` 走同一入口
        idmap.store_user_name(vuin, "阿求");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at,qq={vuin}]你好"),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("缓存命中的文本 @用户 应发送成功");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("@阿求 你好"),
            "缓存命中优先于 <@openid>，尾空格由渲染补上"
        );
    }

    /// 三级兜底的最后一级：缓存与 idmap 都拿不到 → 整段删除，不留空括号、不发 CQ 原文。
    #[tokio::test]
    async fn text_at_mention_without_cache_or_idmap_is_dropped() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        // 未登记的数字虚拟号：idmap 反查失败，缓存里也没有这一号
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:at,qq=999999]你好",
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("反查失败不应 1400");

        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some("你好"),
            "两处都拿不到时整段删除（Go `return \"\"`）"
        );
    }

    /// TTL 到期回落到 `<@openid>`：名字表 10 分钟失效，读取时惰性判过期。
    #[tokio::test]
    async fn text_at_mention_falls_back_after_user_name_ttl() {
        let dir = tempfile::tempdir().expect("临时目录");
        let idmap = Arc::new(
            IdMapStore::open(
                IdMapOptions::new(
                    dir.path().join("openid-map.redb"),
                    dir.path().join("msgid-map.redb"),
                )
                .with_app_id("10001")
                .with_user_name_ttl(Duration::from_millis(50)),
            )
            .expect("打开 idmap 存储失败"),
        );
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        idmap.store_user_name(vuin, "阿求");
        std::thread::sleep(Duration::from_millis(60));
        assert_eq!(idmap.get_user_name(vuin), None, "超过 TTL 后必须失效");

        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at,qq={vuin}]你好"),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("缓存过期后应回落到反查");

        let expected = format!("<@{MEMBER_OPENID}> 你好");
        assert_eq!(
            api.sent()[0].content.as_deref(),
            Some(expected.as_str()),
            "TTL 过期回落到 <@openid>（源文本无空格，只有渲染的尾空格）"
        );
    }

    // ---- markdown @用户 / 文本+markdown 的 @全员 迁移 / 卡片冲突 ----

    /// 用 `content` 构造一份 markdown 计划（json 编码由 serde 负责，避免手写转义）。
    fn markdown_plan(content: &str) -> OutboundPlan {
        OutboundPlan {
            markdown: vec![
                MarkdownPayload::from_json(&serde_json::json!({ "content": content }).to_string())
                    .expect("markdown 载荷"),
            ],
            ..OutboundPlan::default()
        }
    }

    /// 取发出去的那条 markdown 正文。
    fn sent_markdown(api: &FakeQqApi) -> String {
        let sent = api.sent();
        sent[0]
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.clone())
            .expect("markdown 必须有正文")
    }

    #[tokio::test]
    async fn markdown_union_at_user_is_rewritten_to_raw_openid() {
        // P38：入站把 `id ↔ union_openid` 记进 UnionCache，出站 markdown 的 @ 要反查回原始
        // OpenID（Go `mdutil.ReplaceQQBotAtUserIDUnionToRaw`，`send_group_msg.go:1531`）。
        const UNION: &str = "union-markdown-read-1";
        const RAW: &str = "u-markdown-read-1";
        UnionCache::shared().store(RAW, UNION);

        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  union_id: true\n");
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan(&format!("<qqbot-at-user id=\"{UNION}\" /> 你好")),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown union @ 应发送成功");

        assert_eq!(
            sent_markdown(&api),
            format!("<qqbot-at-user id=\"{RAW}\" /> 你好"),
            "union 必须反查成原始 OpenID"
        );
    }

    #[tokio::test]
    async fn markdown_union_at_user_is_untouched_when_union_id_is_off() {
        // `union_id` 关闭时 Go 整段跳过：缓存里就算有映射也不改写（零行为变化）
        const UNION: &str = "union-markdown-read-off-1";
        UnionCache::shared().store("u-markdown-read-off-1", UNION);

        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan(&format!("<qqbot-at-user id=\"{UNION}\" /> 你好")),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown @ 应发送成功");

        assert_eq!(
            sent_markdown(&api),
            format!("<qqbot-at-user id=\"{UNION}\" /> 你好"),
            "关闭 union_id 时正文不得被改写"
        );
    }

    #[tokio::test]
    async fn markdown_at_mention_becomes_qqbot_at_user() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan(&format!(
                "[CQ:at,qq={vuin}] 你好 [文档](https://example.com/a)"
            )),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown @用户 应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        let content = sent[0]
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.as_deref())
            .expect("markdown 必须有正文");
        assert_eq!(
            content,
            format!("<qqbot-at-user id=\"{MEMBER_OPENID}\" /> 你好 [文档](https://example.com/a)"),
            "数字虚拟号必须反查成官方 @ 标签，且不破坏 markdown 链接语法"
        );
        assert!(
            !content.contains("[CQ:at,"),
            "markdown 正文不得残留 CQ 码: {content}"
        );
    }

    #[tokio::test]
    async fn markdown_at_mention_accepts_whitespace_params() {
        // markdown 侧同一标准：键名/取值空白仍要渲染成 <qqbot-at-user>
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan(&format!("[CQ:at, qq = {vuin} ] 你好")),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown 空白写法的 at 段应发送成功");

        let content = api.sent()[0]
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.clone())
            .expect("markdown 必须有正文");
        assert_eq!(
            content,
            format!("<qqbot-at-user id=\"{MEMBER_OPENID}\" /> 你好"),
            "空白写法不得残留 CQ 码"
        );
    }

    #[tokio::test]
    async fn markdown_at_mention_resolution_failure_is_a_request_error() {
        // 未装配 idmap：数字虚拟号无法反查 → 1400，不静默留 CQ 码。
        // `[CQ: at,...]`（`[CQ:` 后跳空白形态）必须同样定位到：识别层漏判会让它既不 1400
        // 也不渲染，G2 回归（静默留 CQ 码当文本发出）正是本次补钉的场景
        for content in ["[CQ:at,qq=123456] 你好", "[CQ: at,qq=123456] 你好"] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let plan = request(SendTarget::Group(OPENID.to_owned()), markdown_plan(content));

            let err = execute(&context, &plan, &deps(&media, None))
                .await
                .expect_err("反查失败必须拒绝");
            assert!(matches!(err, Error::Protocol(_)), "应映射 1400: {err}");
            assert!(api.sent().is_empty(), "{content} 反查失败不应发送");
        }
    }

    #[tokio::test]
    async fn markdown_non_numeric_qq_keeps_cq_code() {
        // Go `cqAtNumRe` 只认 `qq=(\d+)`：裸 at 段、不成对的参数、空值、32 位 openid 都不进
        // 替换——CQ 码原样留在正文里（不反查、不删、不 1400）
        for content in [
            "[CQ:at] 你好",
            "[CQ:at ] 你好",
            "[CQ:at,foo] 你好",
            "[CQ:at ,foo] 你好",
            "[CQ:at,qq=] 你好",
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let plan = request(SendTarget::Group(OPENID.to_owned()), markdown_plan(content));

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("非纯数字 qq 不得拒绝整条消息");
            assert_eq!(sent_markdown(&api), content, "{content} 必须原样保留");
        }

        // 32 位 openid 不是受支持取值：同样原样保留，不反查成 `<qqbot-at-user>`
        let content = format!("[CQ:at,qq={MEMBER_OPENID}] 你好");
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan(&content),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("openid 形态的 qq 不得拒绝整条消息");
        assert_eq!(sent_markdown(&api), content, "openid 形态必须原样保留");
    }

    #[tokio::test]
    async fn markdown_at_with_space_before_comma_still_resolves() {
        // `[CQ:at , qq = N]`：空白不改变渲染结果，markdown 里必须是官方 @ 标签
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan(&format!("[CQ:at , qq = {vuin} ] 你好")),
        );

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("markdown 空白写法的 at 段应发送成功");

        let content = api.sent()[0]
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.clone())
            .expect("markdown 必须有正文");
        assert_eq!(
            content,
            format!("<qqbot-at-user id=\"{MEMBER_OPENID}\" /> 你好"),
            "空白写法不得残留 CQ 码"
        );
    }

    #[tokio::test]
    async fn markdown_avatar_cq_is_not_treated_as_at() {
        // 形似的码不是 at 段：不能被误判成缺 qq 而拒掉。`[CQ: atx]` / `[CQ: avatar]` 等
        // 段名前带空白/紧跟空白段名的形态同样不得命中（空白放宽不能扩大误判面）
        for text in ["[CQ:avatar] 你好", "[CQ: atx] 你好", "[CQ: atom,qq=1] 你好"] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let media = no_media();
            let plan = request(SendTarget::Group(OPENID.to_owned()), markdown_plan(text));

            execute(&context, &plan, &deps(&media, None))
                .await
                .expect("非 at 的 CQ 码应原样放行");

            let sent = api.sent();
            let content = sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref())
                .expect("markdown 必须有正文");
            assert_eq!(content, text, "非 at 段不得被改写");
        }
    }

    #[tokio::test]
    async fn text_prefix_and_at_everyone_merge_into_markdown_head() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let mut plan = text_plan(SendTarget::Group(OPENID.to_owned()), "[CQ:at,qq=all] 开会");
        plan.message.plan = markdown_plan("# 今天的议题");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("文本 + markdown 应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(sent[0].content, None, "markdown 消息的 content 必须为空");
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("<qqbot-at-everyone /> 开会\n# 今天的议题"),
            "整段文本前置进 markdown 正文，@全员 标签随之保留"
        );
        assert!(
            idmap.read_config(SECTION, OPENID).is_ok(),
            "迁移后的标签同样要占当天额度"
        );
    }

    #[tokio::test]
    async fn markdown_prefix_at_mention_becomes_qqbot_at_user() {
        // Go `send_group_msg.go:556` 对 messageText 也跑 `ResolveMarkdownAtMentions`：
        // 前缀里的 @ 与正文同一形态，不能留文本那套 `<@openid>`
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let mut plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at,qq={vuin}] 你好"),
        );
        plan.message.plan = markdown_plan("# 今天的议题");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("前缀 @ + markdown 应发送成功");

        assert_eq!(
            sent_markdown(&api),
            format!("<qqbot-at-user id=\"{MEMBER_OPENID}\" /> 你好\n# 今天的议题"),
            "前缀里的 @ 必须与正文同一形态"
        );
    }

    #[tokio::test]
    async fn markdown_prefix_non_numeric_qq_keeps_cq_code() {
        // 前缀与正文同一标准：openid 形态的 `qq` 不反查，CQ 码原样进 markdown 头部
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let text = format!("[CQ:at,qq={MEMBER_OPENID}] 你好");
        let mut plan = text_plan(SendTarget::Group(OPENID.to_owned()), &text);
        plan.message.plan = markdown_plan("# 今天的议题");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("前缀 openid 形态不应拒绝整条消息");

        assert_eq!(
            sent_markdown(&api),
            format!("{text}\n# 今天的议题"),
            "前缀里的非纯数字 qq 必须原样保留"
        );
    }

    #[tokio::test]
    async fn markdown_prefix_at_mention_keeps_code_when_resolution_fails() {
        // 反查失败与 Go 的 `return m` 同标准：前缀原样保留 CQ 码，不吞文本、整条不 1400
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            "[CQ:at,qq=123456] 你好",
        );
        plan.message.plan = markdown_plan("# 今天的议题");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("前缀 @ 反查失败不应拒绝整条消息");

        assert_eq!(
            sent_markdown(&api),
            "[CQ:at,qq=123456] 你好\n# 今天的议题",
            "反查失败必须原样保留，不得吞掉这段文本"
        );
    }

    #[tokio::test]
    async fn markdown_prefix_at_mention_does_not_rewrite_existing_tag() {
        // 已完成的 `<qqbot-at-user>` 不得被二次改写（幂等）：前缀新标签 + 正文原标签各留一个
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let (_idmap_dir, idmap) = idmap_store();
        let (_, vuin) = idmap
            .retrieve_virtual_value(MEMBER_OPENID)
            .expect("登记身份失败");
        let context = context.with_idmap(Arc::clone(&idmap));
        let media = no_media();
        let mut plan = text_plan(
            SendTarget::Group(OPENID.to_owned()),
            &format!("[CQ:at,qq={vuin}] 你好"),
        );
        plan.message.plan =
            markdown_plan(&format!("<qqbot-at-user id=\"{MEMBER_OPENID}\" /> 正文"));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("前缀 @ + 正文标签应发送成功");

        assert_eq!(
            sent_markdown(&api),
            format!(
                "<qqbot-at-user id=\"{MEMBER_OPENID}\" /> 你好\n\
                 <qqbot-at-user id=\"{MEMBER_OPENID}\" /> 正文"
            ),
            "正文里已完成的标签必须原样保留"
        );
    }

    /// 现场缺陷：`CQ[markdown]-A [CQ:markdown,…]` 的前缀文本此前被丢弃。
    #[tokio::test]
    async fn text_prefix_is_merged_into_markdown_content_head() {
        const BODY: &str = "# CQ markdown 标题\n\n**粗体** 与 `代码`";
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let payload = json!({ "content": BODY }).to_string();
        let plan = cq_request(
            SendTarget::Group(OPENID.to_owned()),
            &format!("CQ[markdown]-A [CQ:markdown,data={payload}]"),
        );

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("前缀 + markdown 应发送成功");

        assert_eq!(api.sent()[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(
            sent_markdown(&api),
            format!("CQ[markdown]-A \n{BODY}"),
            "前缀文本必须前置进 markdown 正文头部（Go `send_group_msg.go:557-562`）"
        );
    }

    #[tokio::test]
    async fn markdown_only_content_has_no_leading_newline() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = request(
            SendTarget::Group(OPENID.to_owned()),
            markdown_plan("# 只有正文"),
        );

        execute(&context, &plan, &deps(&no_media(), None))
            .await
            .expect("md-only 应发送成功");

        let content = sent_markdown(&api);
        assert_eq!(content, "# 只有正文", "无前缀时正文原样");
        assert!(
            !content.starts_with('\n'),
            "md-only 不得产出前导换行（Go :559）"
        );
    }

    #[tokio::test]
    async fn keyboard_code_never_leaks_into_markdown_content_in_either_order() {
        const KEYBOARD: &str = r#"[CQ:keyboard,data={"content":{"rows":[]}}]"#;
        const MARKDOWN: &str = r##"[CQ:markdown,data={"content":"# 标题"}]"##;
        for message in [
            format!("{KEYBOARD}{MARKDOWN}"),
            format!("{MARKDOWN}{KEYBOARD}"),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_dir, context) = context(Arc::clone(&api));
            let plan = cq_request(SendTarget::Group(OPENID.to_owned()), &message);

            execute(&context, &plan, &deps(&no_media(), None))
                .await
                .expect("keyboard + markdown 应发送成功");

            assert_eq!(api.sent()[0].msg_type, Some(msg_type::MARKDOWN));
            assert_eq!(
                sent_markdown(&api),
                "# 标题",
                "keyboard 标记不得混进 markdown 正文: {message}"
            );
        }
    }

    /// 卡片与 @全员 同现：卡片被丢弃（`msg_type=8` 会清空正文，标签无处安放），
    /// @全员 正文照发——不再整条 `1400`。
    #[tokio::test]
    async fn card_with_at_everyone_drops_the_card_and_keeps_the_tag() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = request(SendTarget::Group(OPENID.to_owned()), card_plan());
        plan.message.text = "[CQ:at,qq=all] 开会".to_owned();

        let outcome = execute_report(&context, &plan, &deps(&media, None))
            .await
            .expect("卡片被丢弃后仍应发出正文");

        assert_eq!(outcome.message_id, "MSG-1");
        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert!(sent[0].card.is_none(), "卡片被丢弃");
        assert_eq!(
            sent[0].content.as_deref(),
            Some("<qqbot-at-everyone /> 开会"),
            "@全员 标签照发"
        );
    }

    // ---- R3b：召回 / SSE / 合并转发的执行形状 ----

    #[tokio::test]
    async fn wakeup_plan_forces_is_wakeup_and_drops_reply() {
        let api = Arc::new(FakeQqApi::default().with_send("WAKE-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let mut plan = request(
            SendTarget::Private(OPENID.to_owned()),
            OutboundPlan {
                // 召回带回复目标：Go 强制 MsgID=""，reply 连反查都不做（互斥语义）
                reply_msg_id: Some(Ob11Id::Num(42)),
                ..OutboundPlan::default()
            },
        );
        plan.wakeup = true;
        plan.message.text = "召回正文".to_owned();

        let id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("召回发送应成功");
        assert_eq!(id, "WAKE-1");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert!(sent[0].is_wakeup, "应置 is_wakeup");
        assert_eq!(sent[0].msg_id, None, "召回不带 msg_id（Go 的互斥语义）");
        assert_eq!(sent[0].content.as_deref(), Some("召回正文"));
    }

    // ---- R4a：wakeup 终局 notice 回推（对齐 Go sendWakeupNotice）----

    /// 把总线收到的第一条事件序列化成 JSON 供逐键断言。
    async fn first_event_json(
        events: &mut tokio::sync::broadcast::Receiver<Arc<crate::event_hub::PublishedEvent>>,
    ) -> Value {
        let event = events.recv().await.expect("终局应收到一条 notice");
        // 断言发布时序列化的字节（WS/post_url 实际发出的那份），不是再序列化一遍。
        serde_json::from_str(event.json()).expect("notice 应可序列化")
    }

    /// wakeup 成功：JSON 与 Go `WakeupResponseNotice` 逐键一致，且只推一次。
    #[tokio::test]
    async fn wakeup_success_pushes_c2c_wakeup_resp_notice_once() {
        let api = Arc::new(FakeQqApi::default().with_send("WAKE-OK"));
        let (_dir, context) = context_with_settings(Arc::clone(&api), "  app_id: 102001234\n");
        let media = no_media();
        let hub = EventHub::default();
        let mut events = hub.subscribe();
        let mut plan = text_plan(SendTarget::Private(OPENID.to_owned()), "召回正文");
        plan.wakeup = true;

        execute(&context, &plan, &deps_with_hub(&media, None, Some(&hub)))
            .await
            .expect("召回发送应成功");

        let value = first_event_json(&mut events).await;
        assert_eq!(value["post_type"], "notice");
        assert_eq!(value["notice_type"], "c2c_wakeup_resp");
        assert_eq!(
            value["user_id"],
            serde_json::json!(0),
            "恒数字 0（Go int64）"
        );
        assert_eq!(value["real_user_id"], OPENID, "32 位 OpenID 字符串");
        assert_eq!(value["status"], "success");
        assert_eq!(value["message_id"], "WAKE-OK", "成功带真实上游 ID 字符串");
        assert!(
            value["time"].as_i64().is_some_and(|secs| secs > 0),
            "time 为 unix 秒: {value}"
        );
        assert_eq!(value["self_id"], serde_json::json!(102_001_234_u64));
        assert!(
            value.get("error_msg").is_none(),
            "成功不应带 error_msg（Go omitempty）"
        );
        assert!(events.try_recv().is_err(), "终局只推一次");
    }

    /// 成功但上游 `message_id` 为空串：整键消失（Go `omitempty`），status 仍 success。
    #[tokio::test]
    async fn wakeup_success_with_empty_message_id_omits_key() {
        let api = Arc::new(FakeQqApi::default().with_send(""));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let hub = EventHub::default();
        let mut events = hub.subscribe();
        let mut plan = text_plan(SendTarget::Private(OPENID.to_owned()), "召回正文");
        plan.wakeup = true;

        execute(&context, &plan, &deps_with_hub(&media, None, Some(&hub)))
            .await
            .expect("空 message_id 的成功仍应返回成功");

        let value = first_event_json(&mut events).await;
        assert_eq!(value["status"], "success");
        assert!(
            value.get("message_id").is_none(),
            "空 ID 应整键消失（Go omitempty）: {value}"
        );
        assert!(events.try_recv().is_err(), "终局只推一次");
    }

    /// wakeup 上游发送失败：推 failed，带 error_msg、不带 message_id。
    #[tokio::test]
    async fn wakeup_send_failure_pushes_failed_notice() {
        let api =
            Arc::new(FakeQqApi::default().with_send_error(Error::Network("上游挂了".to_owned())));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let hub = EventHub::default();
        let mut events = hub.subscribe();
        let mut plan = text_plan(SendTarget::Private(OPENID.to_owned()), "召回正文");
        plan.wakeup = true;

        execute(&context, &plan, &deps_with_hub(&media, None, Some(&hub)))
            .await
            .expect_err("发送失败应报错");

        let value = first_event_json(&mut events).await;
        assert_eq!(value["post_type"], "notice");
        assert_eq!(value["notice_type"], "c2c_wakeup_resp");
        assert_eq!(value["status"], "failed");
        assert!(
            value["error_msg"]
                .as_str()
                .is_some_and(|msg| msg.contains("上游挂了")),
            "error_msg 为错误文本（Go err.Error()）: {value}"
        );
        assert!(
            value.get("message_id").is_none(),
            "失败不应带 message_id（Go omitempty）"
        );
        assert!(events.try_recv().is_err(), "终局只推一次");
    }

    /// wakeup 媒体上传失败（Go :278 出口）：同样推 failed 且只推一次。
    #[tokio::test]
    async fn wakeup_media_upload_failure_pushes_failed_notice() {
        let api = Arc::new(FakeQqApi::with_upload_error(Error::Upstream {
            code: 40034001,
            message: "file too large".to_owned(),
        }));
        let (_dir, context) = context(Arc::clone(&api));
        let media = MediaRuntime::with_transport(Arc::new(FakeTransport::new(b"PNG-BYTES")));
        let hub = EventHub::default();
        let mut events = hub.subscribe();
        let mut plan = request(
            SendTarget::Private(OPENID.to_owned()),
            image_plan(MediaRef::Url("https://example.com/a.png".to_owned())),
        );
        plan.wakeup = true;

        execute(&context, &plan, &deps_with_hub(&media, None, Some(&hub)))
            .await
            .expect_err("上传失败应报错");

        let value = first_event_json(&mut events).await;
        assert_eq!(value["notice_type"], "c2c_wakeup_resp");
        assert_eq!(value["status"], "failed");
        assert!(
            value["error_msg"]
                .as_str()
                .is_some_and(|msg| msg.contains("file too large")),
            "error_msg 应带上游文案: {value}"
        );
        assert_eq!(value["real_user_id"], OPENID);
        assert!(value.get("message_id").is_none());
        assert!(events.try_recv().is_err(), "终局只推一次");
    }

    /// 非 wakeup 发送零影响（回归面）：挂了 hub 也不推。
    #[tokio::test]
    async fn non_wakeup_send_publishes_no_notice() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let hub = EventHub::default();
        let mut events = hub.subscribe();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "普通正文");

        execute(&context, &plan, &deps_with_hub(&media, None, Some(&hub)))
            .await
            .expect("普通发送应成功");

        assert!(events.try_recv().is_err(), "非 wakeup 不应有任何推送");
    }

    /// 收件人还原失败的早退不推（Go 该路径早退也不推，标准一致）。
    #[tokio::test]
    async fn wakeup_target_resolution_failure_pushes_no_notice() {
        let api = Arc::new(FakeQqApi::default());
        let (_dir, context) = context(api);
        let media = no_media();
        let hub = EventHub::default();
        let mut events = hub.subscribe();
        // 数字虚拟号 + 未装配 idmap：还原 OpenID 必失败，终局尚未发生
        let mut plan = text_plan(SendTarget::Private("12345".to_owned()), "召回正文");
        plan.wakeup = true;

        execute(&context, &plan, &deps_with_hub(&media, None, Some(&hub)))
            .await
            .expect_err("虚拟号无法反查应报错");

        assert!(events.try_recv().is_err(), "还原失败早退不推 notice");
    }

    #[tokio::test]
    async fn sse_request_posts_stream_body_to_c2c() {
        let api = Arc::new(FakeQqApi::default().with_send("SSE-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = SseRequest {
            target: SendTarget::Private(OPENID.to_owned()),
            message_sse: MessageToCreate {
                msg_type: Some(msg_type::MARKDOWN),
                markdown: Some(Markdown::content("流式正文")),
                msg_seq: Some(10),
                stream: Some(StreamSse {
                    state: 1,
                    index: 0,
                    id: None,
                }),
                ..MessageToCreate::default()
            },
        };

        let id = execute_sse(&context, &plan, &deps(&media, None))
            .await
            .expect("SSE 应直发 C2C 端点");
        assert_eq!(id, "SSE-1");

        let sent = api.sent();
        assert_eq!(sent.len(), 1);
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        assert_eq!(
            sent[0]
                .markdown
                .as_ref()
                .and_then(|markdown| markdown.content.as_deref()),
            Some("流式正文"),
            "正文原样进 markdown.content（Go 不解析 CQ）"
        );
        let stream = sent[0].stream.as_ref().expect("应带 stream");
        assert_eq!(stream.state, 1);
        assert_eq!(
            sent[0].msg_seq,
            Some(10),
            "msg_seq = index + 10 的防去重原样上送"
        );
    }

    // ---- 被动回复身份：懒消息池 / "2000" / msg_seq（Go send_group_msg.go:207-331） ----

    /// 带 echo 的上下文：`app_id` 显式给出，echo 键要用它拼。
    fn echo_context(api: Arc<FakeQqApi>, settings: &str) -> (TempDir, ActionContext) {
        context_with_settings(api, &format!("  app_id: 10001\n{settings}"))
    }

    #[tokio::test]
    async fn lazy_pool_hit_becomes_the_passive_msg_id() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "  lazy_message_id: true\n");
        let echo = EchoStore::new();
        echo.add_lazy_message_id_v2(OPENID, MEMBER_OPENID, "POOL-MSG", SystemTime::now());
        let media = no_media();
        let mut plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");
        plan.echo_context.user_id = Some(MEMBER_OPENID.to_owned());

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("懒池命中应发送成功");

        let sent = api.sent();
        assert_eq!(
            sent[0].msg_id.as_deref(),
            Some("POOL-MSG"),
            "群 × 用户懒池的命中值就是 msg_id"
        );
        assert_eq!(sent[0].event_id, None, "msg_id 与 event_id 二选一");
        assert_eq!(sent[0].msg_seq, Some(1), "首条 msg_seq 从 1 起");
    }

    #[tokio::test]
    async fn group_without_user_context_drops_the_cached_msg_id() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "  lazy_message_id: true\n");
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        let media = no_media();
        // 客户端没传 user_id：Go 认为缓存的 msg_id 已过期，清空后按主动推送发
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "主动");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        assert_eq!(api.sent()[0].msg_id, None, "无用户上下文时不带缓存 msg_id");
    }

    #[tokio::test]
    async fn empty_lazy_pool_backfills_event_id_in_both_string_modes() {
        for string_ob11 in [false, true] {
            let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
            let (_dir, context) = echo_context(
                Arc::clone(&api),
                &format!("  lazy_message_id: true\n  string_ob11: {string_ob11}\n"),
            );
            let (_idmap_dir, idmap) = idmap_store();
            let context = context.with_idmap(Arc::clone(&idmap));
            // 客户端拿虚拟群号发消息，真实群 OpenID 由 idmap 反查
            let virtual_group = idmap
                .retrieve_virtual_value(OPENID)
                .expect("分配虚拟群号")
                .1;
            let echo = EchoStore::new();
            if string_ob11 {
                // string_ob11 打开：直接按真实 OpenID 键查（Go 的 v2 分支）
                echo.add_event_id_v2("10001", OPENID, "EV-STRING");
            } else {
                // 关闭：先按虚拟号键查（Go 的 v1 分支）
                echo.add_event_id("10001", virtual_group, "EV-LEGACY");
            }
            let media = no_media();
            let mut plan = text_plan(SendTarget::Group(virtual_group.to_string()), "主动");
            plan.echo_context.user_id = Some(MEMBER_OPENID.to_owned());

            execute(&context, &plan, &deps(&media, Some(&echo)))
                .await
                .expect("应发送成功");

            let sent = api.sent();
            assert_eq!(sent[0].msg_id, None, "「2000」分支必须清空 msg_id");
            let expected = if string_ob11 {
                "EV-STRING"
            } else {
                "EV-LEGACY"
            };
            assert_eq!(
                sent[0].event_id.as_deref(),
                Some(expected),
                "string_ob11={string_ob11} 时回填对应键的 event_id"
            );
        }
    }

    #[tokio::test]
    async fn private_empty_lazy_pool_backfills_event_id_by_raw_openid() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "  lazy_message_id: true\n");
        let (_idmap_dir, idmap) = idmap_store();
        let context = context.with_idmap(Arc::clone(&idmap));
        let virtual_user = idmap.retrieve_virtual_value(OPENID).expect("分配虚拟号").1;
        let echo = EchoStore::new();
        echo.add_event_id_v2("10001", OPENID, "EV-C2C");
        let media = no_media();
        let plan = text_plan(SendTarget::Private(virtual_user.to_string()), "主动");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_id, None, "私聊「2000」也清空 msg_id");
        assert_eq!(
            sent[0].event_id.as_deref(),
            Some("EV-C2C"),
            "私聊按真实 OpenID 键回填 event_id"
        );
    }

    #[tokio::test]
    async fn request_echo_key_is_looked_up_for_the_passive_msg_id() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "");
        let echo = EchoStore::new();
        echo.add_msg_id_v3("10001", "ECHO-KEY", "MSG-FROM-ECHO");
        let media = no_media();
        let mut plan = text_plan(SendTarget::Private(OPENID.to_owned()), "回复");
        // Go 拿请求 `echo` 原样当键查表（`GetMsgIDByKey(echoStr)`，不再加前缀）
        plan.echo_context.echo_key = Some("10001_ECHO-KEY".to_owned());

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        assert_eq!(
            api.sent()[0].msg_id.as_deref(),
            Some("MSG-FROM-ECHO"),
            "echo 字符串当键查到的就是 msg_id"
        );
    }

    #[tokio::test]
    async fn active_marker_clears_msg_id_and_event_id() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "");
        let echo = EchoStore::new();
        echo.add_msg_id_v3("10001", "ECHO-KEY", "MSG-FROM-ECHO");
        echo.add_event_id_v2("10001", OPENID, "EV-1");
        let media = no_media();
        let mut plan = text_plan(
            SendTarget::Private(OPENID.to_owned()),
            "[CQ:active] 强制主动",
        );
        plan.echo_context.echo_key = Some("10001_ECHO-KEY".to_owned());
        plan.message.plan.active = Some(ActiveKind {
            active: true,
            ..ActiveKind::default()
        });

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        let sent = api.sent();
        assert_eq!(sent[0].msg_id, None, "[CQ:active] 必须清 msg_id");
        assert_eq!(sent[0].event_id, None, "[CQ:active] 必须清 event_id");
    }

    /// Go `send_private_msg.go:360-365`：`[CQ:active]` 在被动身份定稿后**无条件**清
    /// `messageID` / `eventID`；私聊没有 `[CQ:reply]` 可后写时，显式 `params.message_id`
    /// 也一并丢弃。
    #[tokio::test]
    async fn active_marker_drops_explicit_message_id_in_private_compose() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = plan_send_private_msg(&json!({
            "user_id": OPENID,
            "message": "[CQ:active]强制主动",
            "message_id": "ROBOT1.0_EXPLICIT"
        }))
        .expect("显式 msg_id + [CQ:active] 应规划成功");
        assert!(
            plan.message
                .plan
                .active
                .as_ref()
                .is_some_and(|active| active.active),
            "消息体里的 [CQ:active] 应置存在位"
        );
        assert!(
            plan.message.plan.reply_msg_id.is_none(),
            "Go 先按 [CQ:active] 双清、且没有 [CQ:reply] 可后写 ⇒ 显式 message_id 在规划阶段就丢弃"
        );

        let (body, extras, _degraded) = compose(
            &context,
            &plan.target,
            OPENID,
            &plan.message,
            &deps(&no_media(), None),
        )
        .await
        .expect("compose 应成功");

        assert!(extras.is_empty(), "纯文本只有一条");
        assert_eq!(body.msg_id, None, "[CQ:active] 必须丢弃显式 message_id");
        assert_eq!(body.event_id, None, "[CQ:active] 必须清 event_id");
        assert!(
            body.message_reference.is_none(),
            "[CQ:active] 时 reply 的引用块同样不落体"
        );
    }

    /// 群聊同构（Go `send_group_msg.go:313-317`）：显式 `message_id` + `[CQ:active]` ⇒ 出站体
    /// 不带 `msg_id` / `event_id`，即使 echo 里有可用的 `event_id`。
    #[tokio::test]
    async fn active_marker_drops_explicit_message_id_on_group_send() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "");
        let echo = EchoStore::new();
        echo.add_event_id_v2("10001", OPENID, "EV-1");
        let plan = plan_send_group_msg_raw(&json!({
            "group_id": OPENID,
            "message": "[CQ:active]强制主动",
            "message_id": "ROBOT1.0_GROUP"
        }))
        .expect("显式 msg_id 的群消息应规划成功");
        assert_eq!(plan.target, SendTarget::Group(OPENID.to_owned()));

        execute(&context, &plan, &deps(&no_media(), Some(&echo)))
            .await
            .expect("应发送成功");

        let sent = api.sent();
        assert_eq!(sent.len(), 1, "纯文本只发一条");
        assert_eq!(sent[0].msg_id, None, "[CQ:active] 必须丢弃显式 message_id");
        assert_eq!(sent[0].event_id, None, "[CQ:active] 必须清 event_id");
    }

    /// Go `send_private_msg.go:360-365` 先按 `[CQ:active]` 清、`:447-449` 再让 `[CQ:reply]`
    /// 后写覆盖 ⇒ 主动标记下 reply 的凭据胜出，`msg_id` / `event_id` 二选一。
    #[tokio::test]
    async fn active_marker_keeps_cq_reply_in_private_compose() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = plan_send_private_msg(&json!({
            "user_id": OPENID,
            "message": "[CQ:reply,id=REAL-MSG-ID][CQ:active]强制主动"
        }))
        .expect("主动标记 + [CQ:reply] 应规划成功");

        let (body, extras, _degraded) = compose(
            &context,
            &plan.target,
            OPENID,
            &plan.message,
            &deps(&no_media(), None),
        )
        .await
        .expect("compose 应成功");

        assert!(extras.is_empty(), "纯文本只有一条");
        assert_eq!(
            body.msg_id.as_deref(),
            Some("REAL-MSG-ID"),
            "[CQ:reply] 在主动标记之后后写，msg_id 来自 reply"
        );
        assert_eq!(body.event_id, None, "msg_id 与 event_id 二选一");
        assert_eq!(
            body.message_reference
                .as_ref()
                .map(|reference| reference.message_id.as_str()),
            Some("REAL-MSG-ID"),
            "reply 的引用块同样落体"
        );
    }

    /// Go 的执行顺序：`params.message_id` 先写（`send_private_msg.go:327-331`）、`[CQ:reply]`
    /// 后写（`:447-449`）⇒ 两者同现（含 `[CQ:active]`）时 reply 的 ID 胜出。
    #[tokio::test]
    async fn cq_reply_wins_over_explicit_message_id_under_active_marker() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = context(Arc::clone(&api));
        let plan = plan_send_group_msg_raw(&json!({
            "user_id": OPENID,
            "message_id": "ROBOT1.0_PARAM",
            "message": "[CQ:reply,id=REAL-MSG-ID][CQ:active]强制主动"
        }))
        .expect("显式 message_id + [CQ:reply] + [CQ:active] 应规划成功");
        assert_eq!(
            plan.message.plan.reply_msg_id,
            Some(Ob11Id::str("REAL-MSG-ID")),
            "规划阶段就要让 [CQ:reply] 覆盖 params.message_id"
        );

        let (body, _extras, _degraded) = compose(
            &context,
            &plan.target,
            OPENID,
            &plan.message,
            &deps(&no_media(), None),
        )
        .await
        .expect("compose 应成功");

        assert_eq!(
            body.msg_id.as_deref(),
            Some("REAL-MSG-ID"),
            "两者同现时出站 msg_id 取 reply 的值"
        );
        assert_eq!(body.event_id, None, "msg_id 与 event_id 二选一");
    }

    /// 群聊同构（Go `send_group_msg.go:314-316` 先清、`:411-424` / `:662-675` 后写）：
    /// `[CQ:active]` + `[CQ:reply]` 的出站体带 reply 的 `msg_id`，且不消耗 echo 里的 `event_id`。
    #[tokio::test]
    async fn active_marker_keeps_cq_reply_on_group_send() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "");
        let echo = EchoStore::new();
        echo.add_event_id_v2("10001", OPENID, "EV-1");
        let plan = plan_send_group_msg_raw(&json!({
            "group_id": OPENID,
            "message": "[CQ:reply,id=REAL-MSG-ID][CQ:active]强制主动"
        }))
        .expect("群聊主动标记 + [CQ:reply] 应规划成功");

        execute(&context, &plan, &deps(&no_media(), Some(&echo)))
            .await
            .expect("应发送成功");

        let sent = api.sent();
        assert_eq!(sent.len(), 1, "纯文本只发一条");
        assert_eq!(
            sent[0].msg_id.as_deref(),
            Some("REAL-MSG-ID"),
            "[CQ:reply] 后写覆盖 [CQ:active] 的清空"
        );
        assert_eq!(sent[0].event_id, None, "msg_id 与 event_id 二选一");
    }

    #[tokio::test]
    async fn same_chain_replies_increment_msg_seq_on_one_msg_id() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1").with_send("OUT-2"));
        let (_dir, context) = echo_context(Arc::clone(&api), "");
        let echo = EchoStore::new();
        echo.add_msg_id_v3("10001", "CHAIN", "SAME-MSG");
        let media = no_media();
        let mut plan = text_plan(SendTarget::Private(OPENID.to_owned()), "第一段");
        plan.echo_context.echo_key = Some("10001_CHAIN".to_owned());

        for _ in 0..2 {
            execute(&context, &plan, &deps(&media, Some(&echo)))
                .await
                .expect("应发送成功");
        }

        let sent = api.sent();
        assert_eq!(sent.len(), 2);
        assert_eq!(sent[0].msg_id.as_deref(), Some("SAME-MSG"));
        assert_eq!(sent[1].msg_id.as_deref(), Some("SAME-MSG"));
        assert_eq!(sent[0].msg_seq, Some(1), "同一 msg_id 上 seq 递增");
        assert_eq!(
            sent[1].msg_seq,
            Some(2),
            "同链第二段必须换 seq，否则撞 40054005（Issue #19）"
        );
    }

    #[tokio::test]
    async fn media_extras_get_their_own_msg_seq() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-MD")
                .with_send("MSG-IMG"),
        );
        let (_dir, context) = echo_context(Arc::clone(&api), "");
        let echo = EchoStore::new();
        echo.add_msg_id_v3("10001", "CHAIN", "SAME-MSG");
        let media = no_media();
        let mut plan = group_request(OutboundPlan {
            images: vec![MediaRef::Unknown("FILE-1".to_owned())],
            ..markdown_plan("# 标题")
        });
        plan.echo_context.echo_key = Some("10001_CHAIN".to_owned());
        plan.echo_context.user_id = Some(MEMBER_OPENID.to_owned());

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("markdown + 媒体应发送成功");

        let sent = api.sent();
        assert_eq!(sent.len(), 2);
        assert_eq!(sent[0].msg_id.as_deref(), Some("SAME-MSG"));
        assert_eq!(
            sent[1].msg_id.as_deref(),
            Some("SAME-MSG"),
            "媒体条与正文条共用同一被动 msg_id"
        );
        assert_eq!(sent[0].msg_seq, Some(1));
        assert_eq!(sent[1].msg_seq, Some(2), "媒体条各自再取一个 seq");
    }

    #[tokio::test]
    async fn wakeup_keeps_msg_id_and_event_id_off_even_with_echo_pooled() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "  lazy_message_id: true\n");
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        echo.add_event_id_v2("10001", OPENID, "EV-1");
        let media = no_media();
        let mut plan = text_plan(SendTarget::Private(OPENID.to_owned()), "召回");
        plan.wakeup = true;

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("召回应发送成功");

        let sent = api.sent();
        assert!(sent[0].is_wakeup, "召回标记必须落体");
        assert_eq!(sent[0].msg_id, None, "召回与 msg_id 互斥");
        assert_eq!(sent[0].event_id, None, "召回与 event_id 互斥");
    }

    #[tokio::test]
    async fn without_echo_nothing_is_stamped() {
        let api = Arc::new(FakeQqApi::default().with_send("OUT-1"));
        let (_dir, context) = echo_context(Arc::clone(&api), "  lazy_message_id: true\n");
        let media = no_media();
        let mut plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");
        plan.echo_context.user_id = Some(MEMBER_OPENID.to_owned());
        plan.echo_context.echo_key = Some("ECHO-KEY".to_owned());

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("未装配 echo 也应正常发送");

        let sent = api.sent();
        assert_eq!(sent[0].msg_id, None);
        assert_eq!(sent[0].event_id, None);
        assert_eq!(sent[0].msg_seq, None, "未装配 echo 时行为零变化");
    }

    // ---- markdown 正文图片 ----

    /// 最小 PNG 文件头：`sniff_image` 只看魔数，`validate_image_upload` 只看体积 / 扩展名。
    const PNG_HEADER: &[u8] = b"\x89PNG\r\n\x1a\n";

    fn write_png(dir: &TempDir, name: &str) -> String {
        let path = dir.path().join(name);
        std::fs::write(&path, PNG_HEADER).expect("写测试图片失败");
        path.to_string_lossy().into_owned()
    }

    #[tokio::test]
    async fn markdown_local_image_becomes_media_reference_and_keeps_size_syntax() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "本地 图.png");
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-1")
                .with_media("qqbot-media://image/v1/token"),
        );
        let (_cfg, context) = context_with_settings(Arc::clone(&api), "  oss_type: 7\n");
        let media = no_media();
        let plan = group_request(markdown_plan(&format!("![本地 #480px #640px]({path})")));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("本地图片应替换成素材引用");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some("![本地 #480px #640px](qqbot-media://image/v1/token)"),
            "只换 URL，alt 与尺寸语法原样保留"
        );
    }

    #[tokio::test]
    async fn markdown_plain_link_and_html_img_are_rewritten() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-1")
                .with_media("qqbot-media://image/v1/one")
                .with_media("qqbot-media://image/v1/two"),
        );
        let (_cfg, context) = context_with_settings(Arc::clone(&api), "  oss_type: 7\n");
        let media = no_media();
        let plan = group_request(markdown_plan(&format!(
            "[点我]({path}) <img src=\"{path}\" alt=\"封面\">"
        )));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("普通链接与 img 标签都要转换");

        let expected = "[点我](qqbot-media://image/v1/one) \
                        <img src=\"qqbot-media://image/v1/two\" alt=\"封面\">";
        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some(expected),
            "`!?` 让普通链接也转换（Go 同口径），img 只动 src"
        );
    }

    #[tokio::test]
    async fn remote_inline_and_media_references_are_left_untouched() {
        let api = Arc::new(FakeQqApi::default());
        let (_cfg, context) = context_with_settings(api, "  oss_type: 7\n");
        for raw in [
            "![a](https://example.com/a.png)",
            "![a](http://example.com/a.png)",
            "![a](data:image/png;base64,AAAA)",
            "![a](qqbot-media://image/v1/token)",
        ] {
            assert_eq!(
                resolve_markdown_images(&context, &TEST_HOSTING, raw).await,
                raw
            );
        }
    }

    #[tokio::test]
    async fn unreadable_or_rejected_images_keep_the_original_reference() {
        let dir = tempfile::tempdir().expect("临时目录");
        let missing = dir
            .path()
            .join("missing.png")
            .to_string_lossy()
            .into_owned();

        let api = Arc::new(FakeQqApi::default());
        let (_cfg, context) = context_with_settings(Arc::clone(&api), "  oss_type: 7\n");
        let raw = format!("![坏图]({missing})");
        assert_eq!(
            resolve_markdown_images(&context, &TEST_HOSTING, &raw).await,
            raw,
            "读失败保留原引用"
        );

        let path = write_png(&dir, "b.png");
        let api = Arc::new(FakeQqApi::default().with_media_error());
        let (_cfg, context) = context_with_settings(api, "  oss_type: 7\n");
        let raw = format!("![坏上传]({path})");
        assert_eq!(
            resolve_markdown_images(&context, &TEST_HOSTING, &raw).await,
            raw,
            "上传失败保留原引用"
        );
    }

    #[tokio::test]
    async fn every_image_in_one_message_is_replaced() {
        let dir = tempfile::tempdir().expect("临时目录");
        let first = write_png(&dir, "1.png");
        let second = write_png(&dir, "2.png");
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-1")
                .with_media("qqbot-media://image/v1/a")
                .with_media("qqbot-media://image/v1/b"),
        );
        let (_cfg, context) = context_with_settings(Arc::clone(&api), "  oss_type: 7\n");
        let media = no_media();
        let plan = group_request(markdown_plan(&format!("![一]({first}) 和 ![二]({second})")));

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect("多图应逐个替换");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some("![一](qqbot-media://image/v1/a) 和 ![二](qqbot-media://image/v1/b)")
        );
    }

    #[tokio::test]
    async fn local_image_goes_through_the_configured_hosting_backend() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_cfg, context) = context_with_settings(Arc::clone(&api), BILIBILI_SETTINGS);
        let media = no_media();
        let transport = Arc::new(FakeHosting::ok());
        let hosting = HostingRuntime::with_transport(transport.clone());
        let plan = group_request(markdown_plan(&format!("![本地]({path})")));

        execute(
            &context,
            &plan,
            &deps_with_hosting(&media, None, None, &hosting),
        )
        .await
        .expect("图床上传成功后应替换成 CDN URL");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some("![本地](https://cdn.example/1.png)"),
            "oss_type=5 的本地图片换成图床返回的 URL"
        );
        let requests = transport.requests();
        assert_eq!(requests.len(), 1, "一张图一次上传");
        assert_eq!(requests[0].method, UploadMethod::Post);
        assert!(requests[0].body.is_some(), "Bilibili 走 multipart POST");
    }

    #[tokio::test]
    async fn hosting_failure_keeps_the_original_reference() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_cfg, context) = context_with_settings(Arc::clone(&api), BILIBILI_SETTINGS);
        let media = no_media();
        let transport = Arc::new(FakeHosting::with_status(400));
        let hosting = HostingRuntime::with_transport(transport.clone());
        let raw = format!("![图]({path})");
        let plan = group_request(markdown_plan(&raw));

        execute(
            &context,
            &plan,
            &deps_with_hosting(&media, None, None, &hosting),
        )
        .await
        .expect("上传失败不能阻断发送");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some(raw.as_str()),
            "上传失败保留原引用"
        );
        assert_eq!(transport.requests().len(), 1, "4xx 不重试");
    }

    #[tokio::test]
    async fn chatglm_keeps_media_store_chain_and_never_calls_hosting() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("MSG-1")
                .with_media("qqbot-media://image/v1/token"),
        );
        let (_cfg, context) = context_with_settings(Arc::clone(&api), "  oss_type: 7\n");
        let media = no_media();
        let transport = Arc::new(FakeHosting::ok());
        let hosting = HostingRuntime::with_transport(transport.clone());
        let plan = group_request(markdown_plan(&format!("![本地]({path})")));

        execute(
            &context,
            &plan,
            &deps_with_hosting(&media, None, None, &hosting),
        )
        .await
        .expect("oss_type=7 仍走素材库");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some("![本地](qqbot-media://image/v1/token)"),
            "oss_type=7 零回归：仍是素材库引用"
        );
        assert!(transport.requests().is_empty(), "oss_type=7 不走图床链");
    }

    #[tokio::test]
    async fn builtin_oss_backends_upload_and_rewrite_markdown() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        for (oss_type, prefix) in [
            (1, "https://bucket-125.cos.ap-shanghai.myqcloud.com/"),
            (2, "https://bj.bcebos.com/10001/"),
            (3, "https://a-bucket.oss-cn-hangzhou.aliyuncs.com/"),
        ] {
            let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
            let (_cfg, context) = context_with_settings(Arc::clone(&api), &oss_settings(oss_type));
            let media = no_media();
            let transport = Arc::new(FakeHosting::ok());
            let hosting = HostingRuntime::with_transport(transport.clone());
            let plan = group_request(markdown_plan(&format!("![本地]({path})")));

            execute(
                &context,
                &plan,
                &deps_with_hosting(&media, None, None, &hosting),
            )
            .await
            .expect("内置云 OSS 上传成功后应替换成对象 URL");

            let sent = api.sent();
            let content = sent[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref())
                .expect("有 markdown 正文");
            assert!(
                content.starts_with(&format!("![本地]({prefix}")),
                "oss_type={oss_type}: {content}"
            );
            assert!(content.ends_with(".jpg)"), "oss_type={oss_type}: {content}");

            let requests = transport.requests();
            assert_eq!(
                requests.len(),
                1,
                "oss_type={oss_type}：一张图一次上传、不重试"
            );
            assert_eq!(requests[0].method, UploadMethod::Put);
            assert!(
                requests[0].body.is_some(),
                "oss_type={oss_type} 原始字节直传（不是 multipart）"
            );
        }
    }

    #[tokio::test]
    async fn builtin_oss_failure_keeps_the_original_reference() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_cfg, context) = context_with_settings(Arc::clone(&api), &oss_settings(1));
        let media = no_media();
        let transport = Arc::new(FakeHosting::with_status(403));
        let hosting = HostingRuntime::with_transport(transport.clone());
        let raw = format!("![图]({path})");
        let plan = group_request(markdown_plan(&raw));

        execute(
            &context,
            &plan,
            &deps_with_hosting(&media, None, None, &hosting),
        )
        .await
        .expect("内置 OSS 失败不能阻断发送");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some(raw.as_str()),
            "上传失败保留原引用"
        );
        assert_eq!(transport.requests().len(), 1, "4xx 不重试");
    }

    #[tokio::test]
    async fn builtin_oss_audit_switch_uploads_then_audits() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let transport = Arc::new(FakeHosting::ok());
        let hosting = HostingRuntime::with_transport(transport.clone());
        let api = Arc::new(FakeQqApi::default());
        let settings = format!("{}  t_audit: true\n", oss_settings(1));
        let (_cfg, context) = context_with_settings(api, &settings);
        let raw = format!("![图]({path})");

        assert_eq!(
            resolve_markdown_images(&context, &hosting, &raw).await,
            raw,
            "审核响应不可用（这里回的不是 CI XML）同样保留原引用"
        );
        let requests = transport.requests();
        assert_eq!(requests.len(), 2, "t_audit 打开：先 PUT 再审核");
        assert_eq!(requests[0].method, UploadMethod::Put);
        assert_eq!(requests[1].method, UploadMethod::Get);
        assert!(
            requests[1]
                .url
                .ends_with("?ci-process=sensitive-content-recognition"),
            "{}",
            requests[1].url
        );
    }

    #[tokio::test]
    async fn local_upload_type_zero_keeps_local_paths() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let transport = Arc::new(FakeHosting::ok());
        let hosting = HostingRuntime::with_transport(transport.clone());
        let api = Arc::new(FakeQqApi::default());
        let (_cfg, context) = context_with_settings(api, "  oss_type: 0\n");
        let raw = format!("![图]({path})");

        assert_eq!(
            resolve_markdown_images(&context, &hosting, &raw).await,
            raw,
            "oss_type=0 依赖 Go 的 /uploadpic 端点，Rust 侧没有 → 保留原引用"
        );
        assert!(transport.requests().is_empty(), "0 不走图床也不走内置 OSS");
    }

    #[tokio::test]
    async fn missing_hosting_credentials_keep_the_original_reference() {
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let transport = Arc::new(FakeHosting::ok());
        let hosting = HostingRuntime::with_transport(transport.clone());
        let api = Arc::new(FakeQqApi::default());
        // oss_type=5 但 bilibili 段缺失：后端在发请求前就报 HostingConfig
        let (_cfg, context) = context_with_settings(api, "  oss_type: 5\n");
        let raw = format!("![图]({path})");

        assert_eq!(
            resolve_markdown_images(&context, &hosting, &raw).await,
            raw,
            "缺凭据保留原引用"
        );
        assert!(transport.requests().is_empty(), "缺凭据不发请求");
    }

    #[tokio::test]
    async fn signed_backend_without_config_is_dispatched() {
        // oss_type=9（星野，免配置）：签名请求发出去就证明走的是图床链而不是素材库
        let dir = tempfile::tempdir().expect("临时目录");
        let path = write_png(&dir, "a.png");
        let transport = Arc::new(FakeHosting::with_status(400));
        let hosting = HostingRuntime::with_transport(transport.clone());
        let api = Arc::new(FakeQqApi::default());
        let (_cfg, context) = context_with_settings(api, "  oss_type: 9\n");
        let raw = format!("![图]({path})");

        assert_eq!(
            resolve_markdown_images(&context, &hosting, &raw).await,
            raw,
            "签名失败保留原引用"
        );
        assert_eq!(transport.requests().len(), 1, "星野先取签名");
    }

    #[tokio::test]
    async fn every_markdown_image_goes_through_hosting() {
        let dir = tempfile::tempdir().expect("临时目录");
        let first = write_png(&dir, "1.png");
        let second = write_png(&dir, "2.png");
        let api = Arc::new(FakeQqApi::default().with_send("MSG-1"));
        let (_cfg, context) = context_with_settings(Arc::clone(&api), BILIBILI_SETTINGS);
        let media = no_media();
        let transport = Arc::new(FakeHosting::ok());
        let hosting = HostingRuntime::with_transport(transport.clone());
        let plan = group_request(markdown_plan(&format!("![一]({first}) 和 ![二]({second})")));

        execute(
            &context,
            &plan,
            &deps_with_hosting(&media, None, None, &hosting),
        )
        .await
        .expect("多图应逐个上传替换");

        assert_eq!(
            api.sent()[0]
                .markdown
                .as_ref()
                .and_then(|md| md.content.as_deref()),
            Some("![一](https://cdn.example/1.png) 和 ![二](https://cdn.example/2.png)")
        );
        assert_eq!(transport.requests().len(), 2);
    }

    #[tokio::test]
    async fn forward_loops_every_node_and_reports_failed_index() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("F-1")
                .push_send(Err(Error::Upstream {
                    code: 40_054_005,
                    message: "msgseq 去重".to_owned(),
                }))
                .with_send("F-3"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = ForwardRequest {
            // node_index 与计划下标刻意不一致（模拟坏 / 空 node 被跳过，评审 ①）：
            // 计划里是 node 0 / 1 / 4，node 3 规划层解析失败
            forward: vec![
                ForwardPlan {
                    node_index: 0,
                    request: text_plan(SendTarget::Group(OPENID.to_owned()), "第一条"),
                },
                ForwardPlan {
                    node_index: 1,
                    request: text_plan(SendTarget::Group(OPENID.to_owned()), "第二条"),
                },
                ForwardPlan {
                    node_index: 4,
                    request: text_plan(SendTarget::Group(OPENID.to_owned()), "第五条"),
                },
            ],
            parse_failed: vec![ForwardParseFailure {
                node_index: 3,
                error: "段解析失败".to_owned(),
            }],
        };

        let outcome = execute_forward(&context, &plan, &deps(&media, None)).await;

        assert_eq!(
            outcome.message_ids,
            vec!["F-1".to_owned(), "F-3".to_owned()],
            "已发送的不回滚（Go 逐条独立）"
        );
        // 失败清单报**原 node 序号**（发送失败 1 + 规划解析失败 3，按序合并）
        let indices: Vec<usize> = outcome.failed.iter().map(|item| item.index).collect();
        assert_eq!(indices, vec![1, 3]);
        assert!(
            outcome.failed[0].error.contains("msgseq 去重"),
            "实际错误: {}",
            outcome.failed[0].error
        );
        assert_eq!(outcome.failed[1].error, "段解析失败");
        let sent = api.sent();
        assert_eq!(sent.len(), 3, "三条都各打了一次上游");
        assert_eq!(sent[2].content.as_deref(), Some("第五条"), "顺序与计划一致");
    }

    // ---- SSM 补发：入队 / 触发 / 补发语义（Go send_group_msg.go:207-288 / 483-490 / 2662-2697） ----

    /// 往队列里塞一条积压：载荷用真实 [`MessageToCreate`] 序列化，与生产入队同构。
    fn push_ssm(echo: &EchoStore, group: &str, text: &str) {
        let body = MessageToCreate {
            content: Some(text.to_owned()),
            ..MessageToCreate::default()
        };
        echo.push_global_stack(MessageGroupPair {
            payload: Some(serde_json::to_string(&body).expect("消息体应可序列化")),
            ..MessageGroupPair::new(group)
        });
    }

    /// 队列里每条载荷的正文（断言顺序 / 存活情况用）。
    fn ssm_texts(echo: &EchoStore, count: usize) -> Vec<String> {
        echo.pop_global_stack_multi(count)
            .iter()
            .filter_map(|pair| pair.payload.as_deref())
            .filter_map(|payload| serde_json::from_str::<MessageToCreate>(payload).ok())
            .filter_map(|body| body.content)
            .collect()
    }

    /// 补发生效所需的配置：lazy 开启 + 队列条数（`Settings::default()` 的 `ato_p_count` 是 0）。
    const SSM_SETTINGS: &str = "  lazy_message_id: true\n  AMsgRetryAsPMsg_Count: 3\n";

    #[tokio::test]
    async fn group_22009_enqueues_the_failed_body() {
        let api = Arc::new(FakeQqApi::default().with_send_error(Error::Upstream {
            code: 22009,
            message: "频控".to_owned(),
        }));
        let (_dir, context) = context(Arc::clone(&api));
        let echo = EchoStore::new();
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "被频控的正文");

        let err = execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect_err("22009 仍要如实回报失败");

        assert!(matches!(err, Error::Upstream { code: 22009, .. }));
        assert_eq!(echo.global_stack_len(), 1, "失败的群消息应入队");
        let pair = echo.pop_global_stack_multi(1).remove(0);
        assert_eq!(pair.group, OPENID);
        assert!(
            pair.correlation_id.starts_with("ssm-"),
            "关联标识: {}",
            pair.correlation_id
        );
        assert!(pair.enqueue_time.is_some());
        let body: MessageToCreate =
            serde_json::from_str(pair.payload.as_deref().expect("payload 应是消息体 JSON"))
                .expect("payload 应是 MessageToCreate");
        assert_eq!(body.content.as_deref(), Some("被频控的正文"));
    }

    #[tokio::test]
    async fn only_group_22009_enters_the_queue() {
        // 非 22009：不入队
        let api = Arc::new(FakeQqApi::default().with_send_error(Error::Upstream {
            code: 1500,
            message: "别的错".to_owned(),
        }));
        let (_dir, only_group) = context(Arc::clone(&api));
        let echo = EchoStore::new();
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");
        execute(&only_group, &plan, &deps(&media, Some(&echo)))
            .await
            .expect_err("其他上游错误同样失败");
        assert_eq!(echo.global_stack_len(), 0, "只有 22009 入队");

        // 私聊 22009：不入队（Go `send_private_msg.go` 只记日志）
        let api = Arc::new(FakeQqApi::default().with_send_error(Error::Upstream {
            code: 22009,
            message: "频控".to_owned(),
        }));
        let (_dir, private_context) = context(Arc::clone(&api));
        let echo = EchoStore::new();
        let plan = text_plan(SendTarget::Private(MEMBER_OPENID.to_owned()), "正文");
        execute(&private_context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect_err("私聊同样失败");
        assert_eq!(echo.global_stack_len(), 0, "私聊不入队");
    }

    #[tokio::test]
    async fn ssm_resent_only_for_the_current_group() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("SSM-1")
                .with_send("SSM-2")
                .with_send("MAIN"),
        );
        let (_dir, context) = echo_context(Arc::clone(&api), SSM_SETTINGS);
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        push_ssm(&echo, OPENID, "积压一");
        push_ssm(&echo, "OTHER-GROUP-OPENID", "别的群");
        push_ssm(&echo, OPENID, "积压二");
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        let sent = api.sent();
        let texts: Vec<Option<&str>> = sent.iter().map(|body| body.content.as_deref()).collect();
        assert_eq!(
            texts,
            vec![Some("积压一"), Some("积压二"), Some("正文")],
            "先补发本群积压，再发本条"
        );
        assert_eq!(echo.global_stack_len(), 1, "异群那条留在队列里");
        assert_eq!(ssm_texts(&echo, 1), vec!["别的群"]);
    }

    #[tokio::test]
    async fn ssm_consumes_increasing_msg_seq() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("SSM-1")
                .with_send("SSM-2")
                .with_send("MAIN"),
        );
        let (_dir, context) = echo_context(Arc::clone(&api), SSM_SETTINGS);
        let echo = EchoStore::new();
        echo.add_lazy_message_id_v2(OPENID, MEMBER_OPENID, "POOL-MSG", SystemTime::now());
        push_ssm(&echo, OPENID, "积压一");
        push_ssm(&echo, OPENID, "积压二");
        let media = no_media();
        let mut plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");
        plan.echo_context.user_id = Some(MEMBER_OPENID.to_owned());

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        let sent = api.sent();
        let seqs: Vec<Option<u32>> = sent.iter().map(|body| body.msg_seq).collect();
        assert_eq!(
            seqs,
            vec![Some(1), Some(2), Some(3)],
            "补发与主条共用同一 msg_id，seq 逐条递增不重复"
        );
        let ids: Vec<Option<&str>> = sent.iter().map(|body| body.msg_id.as_deref()).collect();
        assert_eq!(
            ids,
            vec![Some("POOL-MSG"), Some("POOL-MSG"), Some("POOL-MSG")]
        );
    }

    #[tokio::test]
    async fn ssm_success_removes_and_22009_failure_requeues() {
        let api = Arc::new(
            FakeQqApi::default()
                .push_send(Err(Error::Upstream {
                    code: 22009,
                    message: "频控".to_owned(),
                }))
                .with_send("SSM-2")
                .with_send("MAIN"),
        );
        let (_dir, context) = echo_context(Arc::clone(&api), SSM_SETTINGS);
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        push_ssm(&echo, OPENID, "失败的");
        push_ssm(&echo, OPENID, "成功的");
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("主消息成功");

        assert_eq!(
            echo.global_stack_len(),
            2,
            "成功那条已移除；失败那条留在原地，另有一份重新入队的副本"
        );
        assert_eq!(ssm_texts(&echo, 2), vec!["失败的", "失败的"]);
        let pairs = echo.pop_global_stack_multi(2);
        assert_eq!(
            pairs[0].correlation_id, pairs[1].correlation_id,
            "重新入队保留原关联标识"
        );
    }

    #[tokio::test]
    async fn zero_retry_count_skips_ssm() {
        let api = Arc::new(FakeQqApi::default().with_send("MAIN"));
        let (_dir, context) = echo_context(
            Arc::clone(&api),
            "  lazy_message_id: true\n  AMsgRetryAsPMsg_Count: 0\n",
        );
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        push_ssm(&echo, OPENID, "积压一");
        push_ssm(&echo, OPENID, "积压二");
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        assert_eq!(api.sent().len(), 1, "只发本条");
        assert_eq!(echo.global_stack_len(), 2, "队列原样保留");
    }

    #[tokio::test]
    async fn ssm_skipped_when_lazy_off_or_active_push() {
        // lazy 关：队列有积压也不补发
        let api = Arc::new(FakeQqApi::default().with_send("MAIN"));
        let (_dir, context) = context(Arc::clone(&api));
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        push_ssm(&echo, OPENID, "积压");
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");
        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");
        assert_eq!(api.sent().len(), 1, "lazy 关时不补发");
        assert_eq!(echo.global_stack_len(), 1);

        // lazy 开但懒池没有可用值（等价 "2000" 主动推送）：同样不补发
        let api = Arc::new(FakeQqApi::default().with_send("MAIN"));
        let (_dir, context) = echo_context(Arc::clone(&api), SSM_SETTINGS);
        let echo = EchoStore::new();
        push_ssm(&echo, OPENID, "积压");
        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");
        assert_eq!(api.sent().len(), 1, "懒池值为 \"2000\" 时不补发");
        assert_eq!(echo.global_stack_len(), 1);
    }

    #[tokio::test]
    async fn ssm_removes_every_resent_entry() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send("SSM-1")
                .with_send("SSM-2")
                .with_send("SSM-3")
                .with_send("MAIN"),
        );
        let (_dir, context) = echo_context(Arc::clone(&api), SSM_SETTINGS);
        let echo = EchoStore::new();
        echo.add_lazy_message_id(OPENID, "POOL-MSG", SystemTime::now());
        for text in ["一", "二", "三"] {
            push_ssm(&echo, OPENID, text);
        }
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");

        execute(&context, &plan, &deps(&media, Some(&echo)))
            .await
            .expect("应发送成功");

        assert_eq!(api.sent().len(), 4, "三条积压 + 本条");
        assert_eq!(
            echo.global_stack_len(),
            0,
            "三条全成功：倒序删除把每一条都删掉（正序删会漏一条）"
        );
    }

    #[tokio::test]
    async fn without_echo_ssm_is_a_no_op() {
        let api = Arc::new(FakeQqApi::default().with_send_error(Error::Upstream {
            code: 22009,
            message: "频控".to_owned(),
        }));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = text_plan(SendTarget::Group(OPENID.to_owned()), "正文");

        execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("未装配 echo 时行为与接线前一致");

        assert_eq!(api.sent().len(), 1);
    }

    // ---- 错误分类与重试分支（Go `handlers/retry_policy.go:18-30`，P57-①） ----

    /// 分类谓词按已统一转成的数字码分派：频控走 SSM、事件过期走清空重发、其余两者皆否。
    #[test]
    fn upstream_codes_split_into_the_three_branches() {
        let rate_limited = Error::Upstream {
            code: 22009,
            message: "频控".to_owned(),
        };
        let expired = Error::Upstream {
            code: 40_034_025,
            message: "请求参数event_id无效".to_owned(),
        };
        // Go `ClassifyQQError` 把 40034026 也记进 EventExpired 标志位，但活路径的重发判定
        // 一律按 40034025 单码写（`IsQQError(err, 40034025)`），标志位本身没有生产消费点。
        let adjacent = Error::Upstream {
            code: 40_034_026,
            message: "相邻码".to_owned(),
        };
        let other = Error::Upstream {
            code: 1500,
            message: "别的错".to_owned(),
        };
        let network = Error::Network("HTTP 传输失败: connection reset".to_owned());

        assert!(is_ssm_retry(&rate_limited));
        assert!(!is_event_expired(&rate_limited), "频控不清空 event_id 重发");
        assert!(is_event_expired(&expired));
        assert!(!is_ssm_retry(&expired), "过期不入 SSM");
        assert!(!is_event_expired(&adjacent), "40034026 在 Go 无活消费点");
        assert!(!is_event_expired(&other));
        assert!(!is_ssm_retry(&other));
        // 非业务码错误既不是频控也不算过期：超时那半由 `queue::should_retry` 判定（见下条用例）
        assert!(!is_event_expired(&network));
        assert!(!is_ssm_retry(&network));
    }

    /// 直接喂给发送收敛修复一份带 `event_id` 的消息体，绕开被动身份解析（那半另有用例覆盖）。
    fn event_message(text: &str) -> MessageToCreate {
        MessageToCreate {
            content: Some(text.to_owned()),
            event_id: Some("EV-1".to_owned()),
            ..MessageToCreate::default()
        }
    }

    /// 上游事件过期错误（群 / 私聊共用同一个码）。
    fn expired_error() -> Error {
        Error::Upstream {
            code: 40_034_025,
            message: "请求参数event_id无效".to_owned(),
        }
    }

    #[tokio::test]
    async fn event_expired_resends_once_with_the_event_id_cleared() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(expired_error())
                .with_send("MSG-FALLBACK"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let echo = EchoStore::new();

        let id = send_body(
            &context,
            &SendTarget::Group(OPENID.to_owned()),
            OPENID,
            event_message("正文"),
            &deps(&media, Some(&echo)),
        )
        .await
        .expect("重发成功应返回第二次的 message_id");

        assert_eq!(id, "MSG-FALLBACK");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "Go：40034025 清空 EventID 重发一次");
        assert_eq!(sent[0].event_id.as_deref(), Some("EV-1"));
        assert_eq!(sent[1].event_id, None, "Go `gm.EventID = \"\"` 之后才重发");
        assert_eq!(
            sent[1].content.as_deref(),
            Some("正文"),
            "重发的是同一条消息体"
        );
        assert_eq!(echo.global_stack_len(), 0, "重发成功不入 SSM");
    }

    #[tokio::test]
    async fn event_expired_second_failure_is_not_resended_again() {
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(expired_error())
                .with_send_error(expired_error()),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let echo = EchoStore::new();

        let err = send_body(
            &context,
            &SendTarget::Group(OPENID.to_owned()),
            OPENID,
            event_message("正文"),
            &deps(&media, Some(&echo)),
        )
        .await
        .expect_err("重发仍失败要如实回报");

        assert!(matches!(
            err,
            Error::Upstream {
                code: 40_034_025,
                ..
            }
        ));
        assert_eq!(api.sent().len(), 2, "重发只有一次，不构成循环");
        assert_eq!(echo.global_stack_len(), 0, "非 22009 不入队");
    }

    #[tokio::test]
    async fn event_expired_then_22009_enqueues_the_cleared_body() {
        // Go `outbound_bridge.go:501-505`：入队判定发生在重发之后、push 的是已清空 EventID
        // 的那份 gm，所以最终错误 22009 会带着「无 event_id」的载荷入队。
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(expired_error())
                .with_send_error(Error::Upstream {
                    code: 22009,
                    message: "频控".to_owned(),
                }),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let echo = EchoStore::new();

        let err = send_body(
            &context,
            &SendTarget::Group(OPENID.to_owned()),
            OPENID,
            event_message("正文"),
            &deps(&media, Some(&echo)),
        )
        .await
        .expect_err("重发撞频控同样要回报失败");

        assert!(matches!(err, Error::Upstream { code: 22009, .. }));
        assert_eq!(api.sent().len(), 2);
        assert_eq!(echo.global_stack_len(), 1, "最终错误是 22009 → 入队");
        let pair = echo.pop_global_stack_multi(1).remove(0);
        let body: MessageToCreate =
            serde_json::from_str(pair.payload.as_deref().expect("payload 应是消息体 JSON"))
                .expect("payload 应是 MessageToCreate");
        assert_eq!(body.event_id, None, "入队载荷跟着重发那份一起清空 event_id");
        assert_eq!(body.content.as_deref(), Some("正文"));
    }

    #[tokio::test]
    async fn adjacent_event_expired_code_does_not_resend() {
        let api = Arc::new(FakeQqApi::default().with_send_error(Error::Upstream {
            code: 40_034_026,
            message: "相邻码".to_owned(),
        }));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let echo = EchoStore::new();

        let err = send_body(
            &context,
            &SendTarget::Group(OPENID.to_owned()),
            OPENID,
            event_message("正文"),
            &deps(&media, Some(&echo)),
        )
        .await
        .expect_err("40034026 在 Go 无活消费点");

        assert!(matches!(
            err,
            Error::Upstream {
                code: 40_034_026,
                ..
            }
        ));
        assert_eq!(api.sent().len(), 1, "不重发");
        assert_eq!(echo.global_stack_len(), 0);
    }

    #[tokio::test]
    async fn private_event_expired_also_resends_once() {
        // Go `postC2CMessageWithEventIDFallback`（`outbound_bridge.go:907-916`）：私聊同语义
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(expired_error())
                .with_send("MSG-C2C"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let echo = EchoStore::new();

        let id = send_body(
            &context,
            &SendTarget::Private(MEMBER_OPENID.to_owned()),
            MEMBER_OPENID,
            event_message("正文"),
            &deps(&media, Some(&echo)),
        )
        .await
        .expect("私聊重发成功");

        assert_eq!(id, "MSG-C2C");
        let sent = api.sent();
        assert_eq!(sent.len(), 2);
        assert_eq!(sent[1].event_id, None);
        assert_eq!(
            echo.global_stack_len(),
            0,
            "私聊任何情况都不入队（Go 只记日志）"
        );
    }

    #[tokio::test]
    async fn timeout_retry_refetches_msg_seq() {
        // 投递超时：走 `queue::should_retry` 那条重试臂，重试前重取 `msg_seq`
        // （Go `echo.NextMappingSeq`）。退避 1s × attempt，本条只重试一次，实际睡 1 秒。
        let api = Arc::new(
            FakeQqApi::default()
                .with_send_error(Error::Network(
                    "HTTP 传输失败: operation timed out".to_owned(),
                ))
                .with_send("MSG-RETRY"),
        );
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let echo = EchoStore::new();
        let mut message = event_message("正文");
        message.event_id = None;
        message.msg_id = Some("M-1".to_owned());

        let id = send_body(
            &context,
            &SendTarget::Group(OPENID.to_owned()),
            OPENID,
            message,
            &deps(&media, Some(&echo)),
        )
        .await
        .expect("第 2 次成功");

        assert_eq!(id, "MSG-RETRY");
        let sent = api.sent();
        assert_eq!(sent.len(), 2, "超时重试一次即成功");
        assert!(sent[0].msg_seq.is_none());
        assert!(sent[1].msg_seq.is_some(), "重试前重取 msg_seq");
    }

    /// 真没有 content（模板消息形态）：仍然 `1400`，错误里列出已尝试的层级。
    #[tokio::test]
    async fn markdown_without_any_content_is_rejected() {
        let api = Arc::new(FakeQqApi::default().with_send("MSG-X"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();
        let plan = group_request(OutboundPlan {
            markdown: vec![
                MarkdownPayload::from_json(r#"{"template_id":"tpl-1"}"#).expect("编码失败"),
            ],
            ..OutboundPlan::default()
        });

        let err = execute(&context, &plan, &deps(&media, None))
            .await
            .expect_err("没有 content 必须 1400");
        assert!(
            matches!(&err, Error::Protocol(message)
                if message.contains("缺少 content")
                    && message.contains("data.data.markdown.content")),
            "实际错误: {err}"
        );
        assert!(api.sent().is_empty(), "拒绝时零上游调用");
    }

    /// 现场故障（2026-11-20 18:40，群 389876336）：NoneBot 发 `send_msg`，Rust 侧一条
    /// QQ API 请求都没有、NoneBot 却收到成功回执。载荷里的 markdown `data` 是对象
    /// （`data.data.markdown.content`），整条链必须把它发成 markdown 消息。
    ///
    /// 唯一的改动是 `group_id` 换成 32 位 OpenID：现场值是虚拟号，需要 idmap 反查，
    /// 而本用例考察的是 markdown 载荷链（消息体逐字段与现场一致）。
    #[tokio::test]
    async fn field_markdown_object_payload_sends_markdown() {
        // 现场载荷逐字段还原（`send_msg` 的 params）
        let params = json!({
            "group_id": OPENID,
            "message_type": "group",
            "message": [{
                "type": "markdown",
                "data": {"data": {"markdown": {"content": "### AT 检测结果\n> 消息 @ 了机器人"}}}
            }]
        });
        let planned = gensokyo_actions::plan_send_msg(&params).expect("send_msg 规划失败");
        // handler 响应 `data` → dispatcher 还原：与生产同一条序列化链
        let wire = serde_json::to_value(&planned).expect("计划序列化失败");
        let plan: SendRequest = serde_json::from_value(wire).expect("计划反序列化失败");

        let api = Arc::new(FakeQqApi::default().with_send("MSG-MD"));
        let (_dir, context) = context(Arc::clone(&api));
        let media = no_media();

        let id = execute(&context, &plan, &deps(&media, None))
            .await
            .expect("现场载荷必须发出一条 markdown，不得报错也不得静默成功");
        assert_eq!(id, "MSG-MD");
        let sent = api.sent();
        assert_eq!(sent.len(), 1, "应只有一条 markdown 消息");
        assert_eq!(sent[0].msg_type, Some(msg_type::MARKDOWN));
        let content = sent[0]
            .markdown
            .as_ref()
            .and_then(|markdown| markdown.content.as_deref())
            .expect("markdown.content 不应为空");
        assert!(
            content.to_lowercase().contains("at 检测结果"),
            "markdown 正文丢了: {content}"
        );
    }
}
