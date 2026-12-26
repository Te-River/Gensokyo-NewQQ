# Changelog — Release015

> 🚀 **已封版**：Release015 已封版，后续变更请记录到 [CHANGELOG_v016.md](./CHANGELOG_v016.md)。

> 📝 2026-12-26：应维护者要求做过平实化改写（黑话换成白话），事实、数字与结论未变。

> 自 Release014 以来的所有变更。

---

## ✨ 新功能 / 变更

### QQ CDN 富媒体与统一图床上传重试机制

为 QQ CDN 富媒体上传与统一图床上传添加重试机制：

- **重试策略**：上传失败后最多重试 2 次（线性退避 1s/2s）
- **重试范围**：CDN 仅对超时类错误重试，图床对所有错误重试

### 群成员管理（QQ 官方 v2 接口）

群成员管理接入 QQ 官方 v2 接口，成员列表与单成员信息升级为真实数据，并新增踢人与黑名单 action：

- `get_group_member_list` 升级为真实成员列表（游标分页全量拉取，单页≤30、安全上限 100 页；`join_time`/`role`/`nickname` 为真实数据）；官方接口不可用时自动回退本地 idmap-pro 缓存路径，中途页失败返回已收集数据
- `get_group_member_info` 升级为真实单成员信息；接口失败时回退中性值兜底
- 新增 `set_group_kick`：批量移出群成员（单批≤20，`user_id`/`user_ids` 二选一可合并去重，`add_blacklist` 移出同时拉黑）
- 新增 `get_group_member_blacklist` / `set_group_member_blacklist`：群黑名单列表查询与增删

### C2C 自定义菜单与指令面板

新增 C2C 自定义菜单与指令面板共 8 个扩展 action：

- **菜单**：`get_custom_menu` / `set_custom_menu`（菜单仅 C2C 全局生效）
- **面板**：`get_panel_list` / `create_panel` / `get_panel` / `set_panel` / `delete_panel` / `set_panel_target`（面板支持 c2c/group/channel/dm；`create_panel`/`set_panel_target` 关联对象列表任一反查失败整体报错）

### `[CQ:set_group]` 新增 3 个子动作

`[CQ:set_group]` 新增踢人与黑名单相关子动作：

- `action=kick`：批量踢人，`user_ids` 逗号分隔、≤20 截断警告、`add_blacklist` 同步拉黑
- `action=blacklist_add` / `action=blacklist_del`：黑名单增删

文档：[扩展 CQ:set_group](../docs/cq码/扩展CQ码/扩展cq码-cq-set_group.md)

### 全局域名统一：`api.sgroup.qq.com` → `api.bot.qq.com`

全局统一 API 请求域名（botgo v1/v2 与图床直连地址）：

- **背景**：官方"统一请求地址"仅记载 `api.bot.qq.com`，sandbox 域名官方文档已不再单列
- **影响**：`sandbox_mode` 配置项保留，行为收敛到同一域名

### 登录排障提示（UX）

登录失败时按官方错误码输出针对性指引；启动时输出当前 API 域名日志，便于确认新旧构建：

- `11245`：固定 Token 已禁用，提示使用 appid+client_secret 动态鉴权
- `11243`：Token 错误，提示核对 appid/client_secret

### Markdown 消息新增配置项 `force_verify_image_resource`

Markdown 消息新增配置项 `force_verify_image_resource`（默认 false）：

- **行为**：开启后官方校验图片转存结果，转存失败返回错误（40034004）且消息不发送
- **实现**：注入点收敛在 `parseMDData()`，群聊与单聊 Markdown 共用

### 行为变化（假数据诚实化）

以下接口行为发生变化（假数据诚实化），无真实数据时不再伪造：

- 发送失败/官方审核中场景的回执 `message_id` 由固定假值 `123` 改为 `0`（无真实 message_id 不再伪造；`retcode 0` 语义保持不变）
- `set_group_card` 由假成功改为明确失败回执（`retcode 100`，QQ 官方 API 未提供设置群名片接口）
- `get_group_list` 的 `group_create_time` 由当前时间戳改为 `0`（官方无群创建时间字段），并逐群拉取真实群名/群简介/成员数（受 `get_g_list_delay` 毫秒节流防超 QPM，群量大时响应变慢属预期）
- `get_status` 的包收发/断线/丢包统计由假数据改为 `0`（官方无统计接口且 wsclient 无导出连接计数），`online`/`good` 保持 true（进程存活即在线）；消息收发统计仍为 botstats 真实数据
- `mark_msg_as_read` 清除假字面量，保持空实现回执（QQ 官方无已读上报接口）
- `get_group_member_list` 弱字段（`level`/`area`/`title`）由固定 `"0"` 改为空字符串（真实接口无对应字段，不再伪造；下游按数字解析 `level` 需注意，本地缓存回退路径仍为 `"0"`）

### CQ 码统一解析架构（cqparse）与新扩展码

新增 `handlers/cqparse` 统一解析包，根治"修一个漏一片"：

- **统一解析包**：字符串 CQ 码 / 消息段数组 / TRSS map 三输入统一转换为 Token 流，转义编解码唯一实现，替换值单遍拼接永不回炉重扫；22 个既有码全部迁入，新增码只需注册一次
- **新扩展码 `[CQ:group_info]`**：`[CQ:group_info,field=name/memo/member_count/all,group_id=...,fallback=...]`，正文展开群名/群简报/成员数或三字段 JSON；同消息同群多码合并一次取数（30 QPM 保护）；失败分级（参数错保留原文，取数失败替换 fallback 默认空串）；详见 [扩展 CQ:group_info](../docs/cq码/扩展CQ码/扩展cq码-cq-group_info.md)
- **新配置项 `cq_parse_mode`**：`cq_parse_mode: legacy|shadow|new`（默认 `legacy`，合并后零行为变化）；`shadow` 并行跑新旧解析、差异仅日志上报（`[cqparse-shadow]`）行为仍走 legacy；`new` 全走统一解析器；可随时改回 `legacy` 回滚。**建议先 shadow 观察一版无意外 diff 再切 new**
- **`cq_parse_mode: new` 下的行为修复**（legacy 模式维持旧行为）：
  - 修复贪婪 JSON 正则跨码吞噬：`[CQ:markdown,...]`普通文本`[CQ:keyboard,...]` 相邻时正文与 keyboard 不再丢失
  - 修复字符串路径批量 `user_ids=1,2,3` 只取第一个的问题，与消息段/TRSS 路径等价
  - 修复 `[CQ:remove]`/`[CQ:set_group]` 失败路径把 CQ 码原文留在正文发出的问题（统一"无论成败移除+日志"）
  - 修复动作码在私聊/转发路径原样泄漏为聊天文本的问题（现拦截：移除+日志，不执行不发送）
  - 修复媒体码附加参数污染 URL（`file=xx,subType=0,url=...`）、`xxx.image` 文件名整码泄漏、`file` 值含逗号被截断、未知前缀泄漏等问题（统一入 `unknown_*` 或按参数正确解析）
  - 修复 `[CQ:cardboard]` 被 `[CQ:card]` 前缀误吞、`[CQ:stream,type=start,qq=1]` 等号语法不识别、`[CQ:reply,id=字母数字]` 不解析、消息段数字 qq/group_id 产 `[CQ:at,qq=]` 空参等问题
  - `[CQ:avatar]` 多码不再共用第一个 URL；产物直接入 `url_images`，不再以 `[CQ:image,...]` 形式回写正文；反查失败时丢弃该码并记录日志（不再产出破损 URL）
- **入站修复（独立于解析模式，立即生效）**：
  - `array=true` 全量群消息（GROUP_MESSAGE_CREATE）现在与字符串路径一致剥离 @bot（此前 array 模式会向下游上报"有人@了机器人"，可能触发自我应答）
  - `string_ob11=true` 时 C2C 私聊消息与群消息对齐：`message_id`/`user_id`/`sender.user_id` 上报真实 string（此前私聊无 StringOb11 分支，ID 体系割裂）
  - `array=true` 时附件按 ContentType 过滤，视频/语音附件不再误标为 image 段
  - 平台事件伪装消息（c2c_switch / 群消息拒收）的 `message_id` 由固定假值 `123` 改为保留值 `-1`（杜绝与真实虚拟 msg_id 撞号导致 reply/撤回串扰；该消息不可 reply）
  - 修复 user_id 含正则元字符时出站 @ 处理触发 `regexp.MustCompile` panic 可致进程崩溃的问题（改为精确字符串匹配）
  - 入站热路径正则改为包级预编译（每条群消息节省 ≥2 次正则编译）

---

## 🐛 修复

### CodeQL 整数转换告警：消息 ID `int64→int` 统一收敛到 `safeMessageID`

Processor 包 9 处消息 ID 的 `int64→int` 无界转换统一收敛到 `safeMessageID` 边界检查：

- **修改**：统一按 int32 边界收紧（`safeMessageID` 守卫为 int32 显式边界）
- **影响**：越界记日志回退 `-1` 哨兵，杜绝截断产生错误 ID

### 纯 markdown/keyboard 段消息（无文本段）不再被静默丢弃

纯 markdown/keyboard 段消息（无文本段）此前在群聊与私聊被静默丢弃（存量：发送门槛只看文本段）：

- **修改**：发送门槛不再只看文本段，md-only/kb-only 消息正常发送

### 消息段嵌套 `data.data` 双层包装在 `cq_parse_mode: shadow/new` 下内容丢失

消息段嵌套 `data.data` 双层包装（`{"type":"markdown","data":{"data":{"markdown":{"content":...}}}}`，keyboard 同构）在 `cq_parse_mode: shadow/new` 下内容丢失：cqparse 段路径未按 legacy 取法解包 `segment["data"]["data"]`，内层 map 被 `coerceString` 归空后 markdown/keyboard 静默丢弃（`new` 模式发送门槛不开 → 日志停在"群组发信息使用messageID"、群里无消息、无报错；`shadow` 模式持续上报 `[cqparse-shadow]` diff）。

- **修改**：normalize 层对齐 legacy 解包（仅一层，markdown marshal+base64 / keyboard marshal 原样 JSON），三模式 `foundItems` payload 逐字节一致
- **影响**：内层 JSON 字符串与 `base64://` 形态行为不变

### 入站 @ 转换"前移/丢失"

真实环境暴露：`@bot at检测 @同道中人 @备用 @晓山瑞希` 上报成 `[at:qq=..]at检测  <@备用裸文本>`，at 被拼到消息最前、部分 mention 丢失。

- **@前移**：`array=true` 时 `ConvertToSegmentedMessage` 产出的所有 at 段被 `sortMessageSegments` 统一排到消息最前，与原文位置脱钩。现改为按 `<@OpenID>` 原位逐段扫描：at 段在原位置展开（text/at 交错保序），反查失败的 `<@OpenID>` 原样保留在原位文本中，不前移、不重排、不丢失；图片段保持"内容段之后"的既有语义。字符串路径本就原位替换，两路径行为对齐（新增一致性断言）
- **@bot 识别（mentions 联合判定）**：`GROUP_AT_MESSAGE_CREATE`（AT 路径）此前不注册 mentions 中 `is_you/bot` 标记的 OpenID，`<@bot>` 判定落入 idmap 反查，失败时裸文本残留或被误转换；全量群消息路径的注册循环带 `break`，首个误标项会挤掉真正的 @bot。现两条路径均全量注册，且 `RevertTransformedText`/`ConvertToSegmentedMessage` 改为"事件 mentions(is_you/bot) ∪ 全局注册"联合判定
- **is_you 误标发送者导致 @ 丢失**：`is_you` 在多实例等场景可能误标到发送者上，发送者的 @ 会被当作 @bot 剥离。现判定时排除消息作者（发送者自身绝不视为 @bot），性能模式（`disable_error_chan=true`）的 @bot 剥离同步排除作者；@bot 自身的解析结果仍按 `use_uin` 映射 UIN/AppID，不会映射成发送者 ID
- **附带加固**：`BotID` 为空（Ready 事件异常未设置）时跳过 `BotID→AppID` 全文替换，防止空串替换把消息逐字符穿插污染
- **测试**：新增回归网 `handlers/zzzz_inbound_at_order_test.go`，8 个场景（@bot+多他人 / @bot 在中间 / 仅 @bot / 反查失败他人 / convertOtherAt=false / removeAt=true·false / is_you 误标发送者 / 全量群消息），逐场景断言 string 输出与 array 段序列完全保位，并校验两路径一致

### legacy 模式下嵌套 `data.data.markdown` 双层包装识别失败，md-only 段消息发送空消息（40034030）

legacy 模式下嵌套 `data.data.markdown` 双层包装识别失败，导致 md-only 段消息发送空消息（40034030）：

- **修改**：`parseMDData` 新增 `unwrapNestedMarkdown`（gjson 安全导航），支持标准 `{"markdown":{"content":...}}`、双包装 `{"markdown":{"markdown":{...}}}`、顶层 `{"content":"..."}` 三种 JSON 形态；群聊 Markdown CQ 码字符串路径 keyboard 类型不匹配一并修复
- **影响**：D2 ForceVerifyImageResource 注入点不受影响

### `generate_url_link` 请求字段对齐官方 20260916 修正（callbackData→callback_data）

对齐官方 20260916 字段修正：`/v2/generate_url_link` 请求体字段名由 camelCase `callbackData` 改为官方文档的 `callback_data`（botgo/dto `GenerateURLLinkToCreate` json tag）。

- **背景**：此前 callback 透传数据可能静默丢失（链接仍可生成，加好友事件 scene_param 回传断链）
- **影响**：响应侧 `data.url` 本就一致，未改动
- **注意**：服务端对旧 camelCase 的容忍度未实测（无法离线验证），以官方文档为权威对齐

---

## 📝 工程与文档变更

### README 文档更新

README 同步本版新增能力：

- 完整配置示例补 `force_verify_image_resource`
- API 高亮框补 11 个新接口（群成员管理/踢人/黑名单、C2C 菜单与指令面板等）

### 移除临时复现测试文件

移除临时复现测试文件 `zzz_tmp_repro_nestdata_test.go`，其断言已由 `cq_parse_regression_test.go` 正式用例覆盖。

### readme 特别鸣谢新增 ElainaCore/ElainaBot_v2

readme 特别鸣谢新增 [ElainaCore/ElainaBot_v2](https://github.com/ElainaCore/ElainaBot_v2)（为本项目的图床方面提供了相关思路）。

---

## ✅ 提交记录

```
533abff  Update readme.md
ae30a85  fix: generate_url_link 请求字段对齐官方 20260916 修正（callbackData→callback_data）
f17f892  docs: README 完整配置示例补 force_verify_image_resource；新增 API 高亮框补 11 个新接口
311a4e0  fix: parseMDData 未解包嵌套 markdown 包装导致 legacy 模式 md-only 段发送400
6de6a4e  chore: 移除临时复现测试文件 zzz_tmp_repro_nestdata_test.go（其断言已由 cq_parse_regression_test.go 正式用例覆盖）
a60bb1e  fix: 段路径嵌套 data 包装丢失 + 入站 @ 前移/丢失——两个真实环境暴露问题
39f5d2d  fix: 纯 markdown/keyboard 段消息（无文本段）被静默丢弃——存量发送门槛只看文本段
bc01ced  fix: CodeQL 二次告警——safeMessageID 守卫收紧为 int32 显式边界
dfdf231  fix: CodeQL 整数转换告警——Processor 9 处消息 ID int64→int 统一 safeMessageID 边界检查
8933986  feat: CQ 码统一解析架构（单点解析+位置化替换）+ group_info 内容码 + 启动排障增强
985a2a9  feat: 跟进官方 20260810~20260903 changelog 全量缺口
0f0a4bb  feat: 为 CDN 与图传上传添加重试机制
```
