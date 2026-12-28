# OneBot V11 能力兼容矩阵（QQ 官方 API 实现）

> 依据：`callapi.RegisterHandler` 实际注册表（55 个 action）、`handlers/` 实现、`docs/api/api介绍.md`、QQ 官方 API v2 现行能力。
> 分类口径：
> - **真实实现**：调用 QQ 官方 API 并返回官方真实结果。
> - **模拟/回退**：官方无对应接口或调用失败时返回本地数据/中性值（不伪装成功；字段来源在说明列标注）。
> - **明确不支持**：返回失败回执（`retcode` 非 0），不伪造成功。
> - **平台限制**：QQ 官方 API 本身缺失该能力（OneBot V11 标准有、QQ 官方无）。

## 一、OneBot V11 标准 Action

| Action | 分类 | 场景 | 说明（证据） |
|---|---|---|---|
| `send_msg` | 真实实现 | C2C / 群 | 按 echo/msgType 分流到 `send_group_msg` / `send_private_msg`（`handlers/send_msg.go`） |
| `send_group_msg`（别名 `send_to_group` / `send_group_msg_async` / `send_group_msg_raw`） | 真实实现 | 群 | CQ 码解析 + idmap 转换 + 出站服务（`handlers/send_group_msg.go`） |
| `send_private_msg`（`send_private_msg_async`） | 真实实现 | C2C | 同上私聊路径（`handlers/send_private_msg.go`） |
| `delete_msg` | 真实实现 | C2C / 群 | 按消息归属调用撤回接口（`handlers/delete_msg.go`） |
| `get_login_info` | 真实实现 | - | 机器人自身信息（`handlers/get_login_info.go`） |
| `get_friend_list` | 真实实现 | C2C | 基于 idmap 的 C2C 用户列表（`handlers/get_friend_list.go`） |
| `get_group_list` | 真实实现 | 群 | 逐群拉取官方群信息（带节流 `get_g_list_delay`）；`group_create_time` 官方无字段，诚实置 0（`handlers/get_group_list.go`） |
| `get_group_info` | 真实实现 | 群 | 官方 v2 群信息（`handlers/get_group_info.go`） |
| `get_group_member_info` | 真实实现 + 回退 | 群 | 调官方 v2 成员接口；失败回退中性值（`handlers/get_group_member_info.go`） |
| `get_group_member_list` | 真实实现 + 回退 | 群 | 官方 v2 游标分页（单页≤30、上限 100 页）；不可用回退 idmap 缓存（`handlers/get_group_member_list.go`） |
| `get_status` | 真实实现（部分） | - | 消息收发计数来自 botstats 真实数据；包收发/丢包/断线统计当前恒 0（`handlers/get_status.go`） |
| `get_version_info` | 真实实现 | - | 构建信息（`handlers/get_version_info.go`） |
| `get_online_clients` | 模拟 | - | 本地状态，非官方在线列表（`handlers/get_online_clients.go`） |
| `send_group_forward_msg` | 真实实现 | 群 | 合并转发（`handlers/send_group_forward_msg.go`） |
| `set_group_ban`（`get_group_ban` 兼容入口） | 真实实现 | 群 | 单人禁言/解禁（`handlers/set_group_ban.go`） |
| `set_group_whole_ban`（`get_group_whole_ban`） | 明确不支持 | 群 | 官方 `POST /restrict_chat_setting` 无全员禁言写入字段，固定 `retcode 100`（`handlers/set_group_whole_ban.go:17-40`） |
| `set_group_kick` | 真实实现 | 群 | 批量移出（单批≤20）；`add_blacklist` 参数已随官方接口移除，传了会 warn 忽略（`handlers/set_group_kick.go`） |
| `set_group_card` | 明确不支持 | 群 | 官方无设置群名片接口，固定 `retcode 100`（`handlers/set_group_card.go:12-14`） |
| `.handle_quick_operation` / `.handle_quick_operation_async` | 真实实现 | - | 快速操作（`handlers/handle_quick_operation.go`） |
| `mark_msg_as_read` | 模拟 | - | 官方无已读上报接口，空实现仅回执 `ok`（`handlers/mark_msg_as_read.go:26-28`） |
| `get_msg` | 平台限制 | - | 未注册；QQ 官方 API 无按 message_id 拉取消息体接口 |
| `get_forward_msg` | 平台限制 | - | 未注册；官方无合并转发展开接口 |
| `get_stranger_info` | 平台限制 | - | 未注册；官方无陌生人资料接口（好友资料见扩展 API） |
| `get_group_honor_info` | 平台限制 | - | 未注册；官方无群荣誉接口 |
| `get_image` / `can_send_image` / `get_record` / `can_send_record` | 平台限制 | - | 未注册；官方无媒体文件查询接口 |
| `get_cookies` / `get_csrf_token` / `get_credentials` | 平台限制 | - | 未注册；QQ 官方 API 不暴露网页协议凭据 |
| `send_like` | 平台限制 | - | 未注册；官方无点赞接口 |
| `set_group_leave` | 平台限制 | - | 未注册；官方无主动退群接口 |
| `set_friend_add_request` / `set_group_add_request` | 部分 | 群 | `set_group_add_request` 已实现（见下表）；好友申请无官方写入接口 |
| `get_group_file_*` / `upload_group_file` / `delete_group_file` 等文件 API | 平台限制 | - | 未注册；官方无群文件接口（文件消息请用 `[CQ:file]`） |
| `set_restart` / `clean_cache` | 平台限制 | - | 未注册；由进程管理/WebUI 重启替代 |
| `.get_word_slices` / `_get_model_show` / `_send_group_notice` / `_get_group_notice` | 平台限制 | - | 未注册；官方无对应接口（群公告读取见扩展 `get_group_announces`） |

## 二、Gensokyo 扩展 Action（55 注册项中标准以外部分）

| Action | 分类 | 场景 | 说明 |
|---|---|---|---|
| `get_avatar` | 真实实现 | - | 虚拟用户 ID → OpenID → 头像直链 |
| `get_robot_share_link` | 真实实现 | - | 机器人资料页分享链接 |
| `put_interaction` | 真实实现 | 群 | 回复按钮交互结果 |
| `send_private_msg_wakeup` | 真实实现 | C2C | `is_wakeup=true` 召回消息（`MessageToCreate.IsWakeup` 与 MsgID/EventID 互斥） |
| `send_private_msg_sse` | 真实实现 | C2C | SSE 私聊消息（流式） |
| `set_group_add_request` | 真实实现 | 群 | 入群申请审批（与 `[CQ:set_group,action=add_request]` 共用底层） |
| `delete_group_msg` | 真实实现 | 群 | 撤回群内指定用户或 Bot 消息 |
| `get_group_join_request_list` | 真实实现 | 群 | 入群申请列表分页 |
| `get_group_bot_state` | 真实实现 | 群 | 机器人群内状态（入群时间/可推送/角色/权限） |
| `get_group_announces` | 真实实现 | 群 | 群公告/入群须知（`cursor`/`limit`，官方 2026-12 新增） |
| `join_approval_strategy_*`（create/list/update/execute/whitelist/delete） | 真实实现 | - | 入群自动审批策略管理 |
| `get_group_member_blacklist` / `set_group_member_blacklist` | 真实实现 | 群 | 群黑名单查询 / 增删（单批≤20） |
| `get_custom_menu` / `set_custom_menu` | 真实实现 | C2C | C2C 自定义菜单 |
| `get_panel_list` / `create_panel` / `get_panel` / `set_panel` / `delete_panel` / `set_panel_target` | 真实实现 | - | 指令面板管理 |

## 三、CQ 码矩阵

| CQ 码 | 分类 | 说明 |
|---|---|---|
| `text` / `at` / `at,qq=all` / `face` / `image` / `record` / `video` / `file` / `reply` / `markdown` | 真实实现 | 文本/提及/表情/图片/语音/视频/文件/回复/Markdown（`handlers/message_parser.go`、`docs/cq码/`） |
| `card` / `keyboard` / `input_notify` / `stream` / `wakeup` / `active` / `group_info` / `member` / `remove` / `set_group` | 真实实现（扩展） | 官方 msg_type 6/8、键盘、流式、召回、群管理（`docs/cq码/扩展CQ码/`） |
| `music` / `share` / `location` / `forward` | 平台限制 | 无官方对应消息类型或仅本地回退处理（`docs/cq码/标准CQ码/`） |
| 未知/非法 CQ 码 | 容错 | 原样保留/降级处理，不 panic（`protocol/testdata/cq_samples.json` 契约样本） |

## 四、统一语义

| 语义 | 现行行为 | 证据 |
|---|---|---|
| 回执外壳 | `{"status":"ok|failed","retcode":0|非0,"data":…,"message":…,"echo":…}`；`echo` 按原始字节保留（大整数不被 float64 改写） | `callapi/`、`wsclient/recv_unparseable_test.go`、`protocol/testdata/action_receipt_samples.json` |
| 解析失败 | 同步回执 `retcode=1400`、`status=failed`、`data=null` | `callapi.ReplyUnparseableMessage` |
| 参数错误 | `retcode=1400`；不支持/平台限制 `retcode=100` | `handlers/send_group_msg.go` 等 |
| message_id | 每个 message_id 在 echo 层映射为固定虚拟整数 ID（`echo.StoreCachev2`），`StringOb11` 控制字符串/整数形态 | `echo/`、`config.GetStringOb11()` |
| OpenID ↔ 虚拟 ID | 双向映射（`idmap.RetrieveRowByIDv2` / `RetrieveVirtualValuev2`）；未命中的数字 ID 原样透传 | `idmap/`、`AGENTS.md` |
| 错误码 | 官方错误码经 `handlers.FormatQQError` 透出；特定码（40034105/22009 等）有专门处理/诊断 | `handlers/`、CHANGELOG_v017 |

## 五、待联调事项（延续 CHANGELOG_v017 与 `docs/待办与已知缺口.md`）

- `[CQ:at,qq=all]`：官方 2026-12-11 新增，真实渲染与限额（管理员、每群每日 1 次）待真机确认。
- `GROUP_MSG_RECEIVE` / `GROUP_MSG_REJECT` → `GROUP_BOT_RECV_SCOPE_CHANGE` 新旧事件双推观测待真机确认。
- `suggest_prompt` 流式终片形态、`get_group_announces` 响应 cursor 格式、入群审批策略接口返回结构待真机抓包确认。
- `set_group_kick` 移除 `add_blacklist` 后的官方实际行为待联调确认。
