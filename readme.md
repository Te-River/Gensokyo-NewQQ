<p align="center">
  <a href="https://github.com/Te-River/Gensokyo-NewQQ">
    <img src="images/head.gif" width="200" height="200" alt="gensokyo">
  </a>
</p>

<div align="center">

# Gensokyo-NewQQ

_✨ 基于 [OneBot](https://github.com/howmanybots/onebot/blob/master/README.md) QQ官方机器人Api Golang 原生实现 ✨_  

</div>

<p align="center">
  <a href="https://raw.githubusercontent.com/Te-River/Gensokyo-NewQQ/main/LICENSE">
    <img src="https://img.shields.io/github/license/Te-River/Gensokyo-NewQQ" alt="license">
  </a>
  <a href="https://github.com/Te-River/Gensokyo-NewQQ/releases">
    <img src="https://img.shields.io/github/v/release/Te-River/Gensokyo-NewQQ?color=blueviolet&include_prereleases" alt="release">
  </a>
  <a href="https://github.com/howmanybots/onebot/blob/master/README.md">
    <img src="https://img.shields.io/badge/OneBot-v11-blue?style=flat&logo=data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAEAAAABABAMAAABYR2ztAAAAIVBMVEUAAAAAAAADAwMHBwceHh4UFBQNDQ0ZGRkoKCgvLy8iIiLWSdWYAAAAAXRSTlMAQObYZgAAAQVJREFUSMftlM0RgjAQhV+0ATYK6i1Xb+iMd0qgBEqgBEuwBOxU2QDKsjvojQPvkJ/ZL5sXkgWrFirK4MibYUdE3OR2nEpuKz1/q8CdNxNQgthZCXYVLjyoDQftaKuniHHWRnPh2GCUetR2/9HsMAXyUT4/3UHwtQT2AggSCGKeSAsFnxBIOuAggdh3AKTL7pDuCyABcMb0aQP7aM4AnAbc/wHwA5D2wDHTTe56gIIOUA/4YYV2e1sg713PXdZJAuncdZMAGkAukU9OAn40O849+0ornPwT93rphWF0mgAbauUrEOthlX8Zu7P5A6kZyKCJy75hhw1Mgr9RAUvX7A3csGqZegEdniCx30c3agAAAABJRU5ErkJggg==" alt="gensokyo">
  </a>
  <a href="https://github.com/Te-River/Gensokyo-NewQQ/actions">
    <img src="images/badge.svg" alt="action">
  </a>
  <a href="https://goreportcard.com/report/github.com/Te-River/Gensokyo-NewQQ">
  <img src="https://goreportcard.com/badge/github.com/Te-River/Gensokyo-NewQQ" alt="GoReportCard">
  </a>
</p>

<p align="center">
 <a href="https://www.star-history.com/Te-River/Gensokyo-NewQQ">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=Te-River/Gensokyo-NewQQ&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=Te-River/Gensokyo-NewQQ" />
    <img alt="Star History Rank" src="https://api.star-history.com/badge?repo=Te-River/Gensokyo-NewQQ" />
  </picture>
 </a>
</p>

<p align="center">
  <a href="/docs/更多文档.md">文档</a>
  ·
  <a href="https://github.com/Te-River/Gensokyo-NewQQ/releases">下载</a>
  ·
  <a href="/docs/开始使用.md">开始使用</a>
  ·
  <a href="https://github.com/Te-River/Gensokyo-NewQQ">参与贡献</a>
</p>
<p align="center">
  <a href="https://gsk.mizuki.top">项目主页:gsk.mizuki.top</a>
  ·
  <a href="https://help.mizuki.top">帮助文档</a>
</p>

> 本项目基于 [hoshinonyaruko/gensokyo](https://github.com/hoshinonyaruko/gensokyo)（Apache-2.0）修改而来，修改 by Te-River。

## 介绍

Gensokyo 是一款兼容 [OneBot V11](https://github.com/botuniverse/onebot-11) 标准的 QQ 机器人服务端，将 QQ 官方 API 和 WebSocket 事件和 HTTP 接口转换为 OneBot V11 协议。

**支持连接的客户端框架：** Koishi、NoneBot2、Trss、Zerobot、MiraiCQ、Hoshino、Tata、派蒙、炸毛、早苗、Yobot、Mirai(Overflow) 等所有支持 OneBot V11 适配器的项目。

实现插件开发和用户开发者无需重新开发，**复用过往生态的插件和使用体验**。

交流群：**196173384**

## 快速开始

1. 前往 [Releases](https://github.com/Te-River/Gensokyo-NewQQ/releases) 下载对应系统的二进制文件
2. 参考[开始使用](/docs/开始使用.md) 创建机器人并配置
3. 启动 gensokyo，连接你的 OneBot V11 客户端

## 功能亮点

-  兼容 OneBot V11 的 HTTP API、反向 HTTP POST、正向 WebSocket、反向 WebSocket
-  群非 @ 消息支持（GroupMessageEventHandler）
-  q群 (Group Chat) 消息自动剔除 @机器人字符
-  非自身 @ 可配置转换为已有 idmap 的 `[CQ:at,qq=虚拟ID]` 格式
-  按钮权限中虚拟数字 ID 自动转化为 QQ 官方 OpenID
-  扩展 API：`get_avatar`（获取头像直链）
-  event_id 存储，支持被动消息
-  消息事件新增 `to_me` 字段，标识是否 @ 了机器人
-  多 WS 地址连接
-  WebUI 管理界面（零构建前端无 npm 步骤；总览/数据/配置/日志/监控/连接/会话，主题亮暗两态初次跟随系统，会话页含仿 QQ 消息台）
-  指令黑白名单、URL 自动转换
-  可自定义图片压缩/图床/OSS 服务（oss_type 统一选择，11 种后端；7=QQ 官方图床，走官方素材链 qqbot-media://）
-  `[CQ:file]` 文件上传（支持本地路径/HTTP/base64 三种方式）
-  `send_private_msg_wakeup` C2C 互动召回消息
-  `[CQ:active]` 主动消息标记，强制走主动推送通道
-  `[CQ:wakeup,userid=xxx]` C2C 互动召回消息标记（在 send_private_msg 中指定目标用户）
-  `[CQ:card]` 群聊/单聊图文卡片消息（msg_type=8）
-  `[CQ:at,qq=all]` @全体成员（群聊出站，官方 2026-12 新增）
-  `[CQ:input_notify]` 单聊输入状态通知（msg_type=6）
-  `[CQ:stream]` 单聊流式消息（打字机效果）
-  send_private_msg 可选参数 suggest_prompt（自动建议文字：用户在客户端点一下就能直接发送，官方 2026-12-18 新增）
-  QQ API 错误码中文提示（控制台直接输出错误码含义和排查建议）
-  idmap 迁移阻塞式 + 强制解绑工具（`getid type=18` 按 OpenID 清理重复映射）
-  支持文字、图片、语音、视频、Markdown 等多种消息类型
-  主动信息失败自动转被动
-  完善的重连机制
-  分层架构基础设施（`internal/` 类型化消息/身份/出站/入站/媒体/队列/配置管线，消息链路一律走新链）

## 文档

- [开始使用](/docs/开始使用.md) — 注册机器人、配置、启动
- [本版新增功能](/docs/本版新增功能.md) — 本版新增功能
- [API 介绍](/docs/api/api介绍.md) — 支持的 API 列表与扩展
- [扩展 API](/docs/api/扩展API文档.md) — 扩展 API 文档索引
- [Markdown 消息](/docs/文档-markdown消息.md) — Markdown 卡片消息说明
- [扩展 CQ 码](/docs/cq码/扩展CQ码汇总.md) — 本 Fork 新增 CQ 码
- [标准 CQ 码差异](/docs/cq码/标准CQ码/) — 与标准 OneBot 有差异的 CQ 码
- [图床/OSS 后端](/imagehosting/README.md) — oss_type 统一选择，11 种后端（含 QQ 官方图床）
- [更多文档](/docs/更多文档.md) — 完整文档索引

## CQ 码与 API 支持

<details>
<summary>已实现 CQ 码</summary>

> 新增了如下 **CQ码**</br>
> -------
> - **[CQ:avatar]** 头像获取
> - **[CQ:markdown]** Markdown 卡片消息
> - **[CQ:member]** 群成员变动
> - **[CQ:active,type=...,sub_type=...]** active 标记
> - **[CQ:wakeup,userid=...]** C2C 互动召回消息标记
> - **[CQ:file,file=...,file_name=...]** 文件上传
> - **[CQ:card,title=...,desc=...,pic=...,url=...]** 群聊/单聊图文卡片消息
> - **[CQ:input_notify,type=...,second=...]** 单聊输入状态通知
> - **[CQ:stream,type:start,qq:...]** 单聊流式消息（start→mid→finish）
> - **[CQ:group_info,field=...,group_id=...,fallback=...]** 群信息内容展开码（群名/群简报/成员数/三字段 JSON；需 `cq_parse_mode: new`，legacy/shadow 下该码不被识别会原文发出）

#### 符合 OneBot 标准的 CQ 码

| CQ 码 | 功能 |
| ------------ | --------------------------- |
| [CQ:face]    | [QQ 表情]                   |
| [CQ:record]  | [语音]                      |
| [CQ:video]   | [短视频]                    |
| [CQ:at]      | [@某人]                     |
| [CQ:share]   | [链接分享]                  |
| [CQ:music]   | [音乐分享] [音乐自定义分享] |
| [CQ:reply]   | [回复]                      |
| [CQ:forward] | [合并转发]                  |
| [CQ:node]    | [合并转发节点]              |
| [CQ:xml]     | [XML 消息]                  |
| [CQ:json]    | [JSON 消息]（两端均未实现） |

#### 拓展 CQ 码及与 OneBot 标准有略微差异的 CQ 码

| 拓展 CQ 码 | 功能 |
| -------------- | --------------------------------- |
| [CQ:image]     | [图片]                            |
| [CQ:poke]      | [戳一戳]（未实现，仅码表占位）    |
| [CQ:node]      | [合并转发消息节点]                |
| [CQ:markdown]  | [markdown卡片收发] |
| [CQ:avatar]    | [头像获取] |
| [CQ:member]    | [q群成员变动] |
| [CQ:active]    | [active 标记] |
| [CQ:wakeup]    | [C2C 互动召回消息标记] |
| [CQ:tts]       | [文本转语音]                      |
| [CQ:file]      | [文件上传]                        |
| [CQ:card]      | [群聊/单聊图文卡片消息]                  |
| [CQ:input_notify] | [单聊输入状态通知]               |
| [CQ:stream]      | [单聊流式消息]                    |
| [CQ:set_group]  | [群管理动作统一码(禁言/全员禁言/入群审批/策略/踢人/黑名单, 出站动作)] |


</details>

<details>
<summary>已实现 API</summary>

> 新增了如下 **API**</br>
> -------
> - **get_avatar**（获取头像直链）
> - **get_robot_share_link**（获取分享链接）
> - **send_private_msg_wakeup**（C2C 召回消息）
> - **send_private_msg_sse**（SSE 私聊）
> - **put_interaction**（处理按钮回调）
> - **get_group_ban**（查询 q群 禁言）
> - **get_group_whole_ban**（查询 q群 全员禁言；官方 POST 无写入字段，固定失败 retcode 100）
> - **send_to_group**（send_group_msg 别名）
> - **send_group_msg_raw**（发送原始消息）
> - **get_group_member_blacklist**（获取群黑名单列表）
> - **set_group_member_blacklist**（群黑名单增删，≤20）
> - **get_custom_menu**（获取 C2C 自定义菜单）
> - **set_custom_menu**（设置 C2C 自定义菜单）
> - **get_panel_list**（获取指令面板列表）
> - **create_panel**（创建指令面板）
> - **get_panel**（获取指令面板详情）
> - **set_panel**（更新指令面板）
> - **delete_panel**（删除指令面板）
> - **set_panel_target**（增删面板关联对象）
> - **get_group_announces**（获取群公告列表）


#### 符合 OneBot 标准的 API

| API                      | 功能                   |
| ------------------------ | ---------------------- |
| /send_private_msg | [发送私聊 (C2C) 消息；可选参数 suggest_prompt 附带自动建议文字] |
| /send_group_msg | [发送 q群 (Group Chat) 消息] |
| /send_msg | [发送消息] |
| /delete_msg              | [撤回信息；撤回已被撤回的消息返回成功] |
| /delete_group_msg        | [撤回QQ群用户或Bot消息；撤回已被撤回的消息返回成功] |
| /set_group_kick          | [群批量踢人(≤20,真实API；拉黑走 set_group_member_blacklist)] |
| /set_group_ban | [群单人禁言(禁言/解禁)] |
| /set_group_whole_ban | [群全员禁言(开/关)；⚠️ 官方 POST 无写入字段，固定失败 retcode 100] |
| /set_group_admin         | [群设置管理员] |
| /set_group_card          | [设置群名片] |
| /set_group_name          | [设置群名称] |
| /set_group_leave         | [退出群] |
| /set_group_special_title | [设置群专属头衔] |
| /set_friend_add_request  | [处理加好友请求]       |
| /set_group_add_request   | [处理加群请求(真实审批)] |
| /get_login_info | [获取登录号信息] |
| /get_stranger_info | [获取陌生人信息] |
| /get_friend_list | [获取好友列表] |
| /get_group_info | [获取群聊信息(真实)；响应新增 owner_openid（群主 OpenID）、owner_union_openid（群主 UnionOpenID）] |
| /get_group_list | [获取群列表] |
| /get_group_member_info | [获取群成员信息] |
| /get_group_member_list | [获取群成员列表] |
| /get_group_honor_info    | [获取群荣誉信息] |
| /can_send_image | [检查是否可以发送图片] |
| /can_send_record | [检查是否可以发送语音] |
| /get_version_info | [获取版本信息] |
| /set_restart | [重启 Gensokyo] |
| /.handle_quick_operation | [对事件执行快速操作]   |


> suggest_prompt 参数说明（send_private_msg 可选，官方 2026-12-18 新增）：字符串数组，每条形如 {text: 内容}，
> 用户在客户端点一下就能直接发送。一条消息最多 3 条、每条不超过 20 个汉字（仓库按 Unicode 码点数校验），
> 不能是空白，违规回 1400 回执。适用于私聊文本 / Markdown / 流式消息；wakeup 消息不带；
> 文本和 [CQ:card] 同发转成卡片消息时也不带（避免官方拒收整条）。流式消息的终片形态（InputState=20）细节待联调确认。

> 撤回幂等说明：delete_msg / delete_group_msg 撤回一条已被别人撤回（错误码 40064009）
> 或已被本机器人撤回（40064010）的消息，现在返回成功（retcode 0，即成功回执），以前返回失败——
> 消息已经不在了，再试也没有意义。既有失败码不变：40064004 = 超过撤回时限（2 分钟）、40062003 = 无权限、50065001 = 系统失败。

#### 拓展 API 及与 OneBot 标准有略微差异的 API

| 拓展 API                    | 功能                   |
| --------------------------- | ---------------------- |
| /set_group_portrait         | [设置群头像]           |
| /get_image                  | [获取图片信息]         |
| /get_msg                    | [获取消息]             |
| /get_forward_msg            | [获取合并转发内容]     |
| /send_group_forward_msg | [发送合并转发] |
| /.get_word_slices           | [获取中文分词]         |
| /.ocr_image                 | [图片 OCR]             |
| /get_group_system_msg       | [获取群系统消息]       |
| /get_group_file_system_info | [获取群文件系统信息]   |
| /get_group_root_files       | [获取群根目录文件列表] |
| /get_group_files_by_folder  | [获取群子目录文件列表] |
| /get_group_file_url         | [获取群文件资源链接]   |
| /get_status | [获取状态] |
| /get_group_join_request_list | [获取入群申请列表] |
| /get_group_bot_state | [获取机器人群内状态；响应新增 admin_permissions（机器人组内权限）] |
| /join_approval_strategy_create | [创建入群自动审批策略] |
| /join_approval_strategy_list | [查询入群自动审批策略列表] |
| /join_approval_strategy_update | [修改入群自动审批策略] |
| /join_approval_strategy_execute | [执行入群自动审批策略] |
| /join_approval_strategy_whitelist | [修改策略白名单号码] |
| /join_approval_strategy_delete | [删除入群自动审批策略] |
| /get_group_member_blacklist | [获取群黑名单列表] |
| /set_group_member_blacklist | [群黑名单增删(≤20)] |
| /get_custom_menu | [获取 C2C 自定义菜单] |
| /set_custom_menu | [设置 C2C 自定义菜单] |
| /get_panel_list | [获取指令面板列表] |
| /create_panel | [创建指令面板] |
| /get_panel | [获取指令面板详情] |
| /set_panel | [更新指令面板] |
| /delete_panel | [删除指令面板] |
| /set_panel_target | [增删面板关联对象] |
| /get_group_announces | [获取群公告列表] |

> get_group_bot_state 响应新增字段 admin_permissions：机器人在群里的权限，固定 3 项——
> remove_member（移出成员）、recall_others_message（撤回他人消息）、at_all_members（@全体成员），每项带群主是否授权。


</details>

<details>
<summary>已实现 Event</summary>

> 新增了如下 **Event**</br>
> -------
> - **friend_decrease**（好友删除）
> - **friend_increase**（好友新增）
> - **group_reject**（群推送关闭）
> - **group_receive**（群推送开启）
> - **interaction**（按钮回调）
> - **group_increase**（群成员新增，标准 OneBot V11 notice）
> - **group_decrease**（q群成员移除，标准 OneBot V11 notice）

#### 符合 OneBot 标准的 Event（部分 Event 比 OneBot 标准多上报几个字段，不影响使用）

| 事件类型 | Event            |
| -------- | ---------------- |
| 消息事件 | [私聊信息] |
| 消息事件 | [群消息] |
| 通知事件 | [群文件上传]   |
| 通知事件 | [群管理员变动] |
| 通知事件 | [群成员减少]   |
| 通知事件 | [群成员增加]   |
| 通知事件 | [群禁言]       |
| 通知事件 | [好友添加]       |
| 通知事件 | [好友删除]       |
| 通知事件 | [群消息撤回]   |
| 通知事件 | [好友消息撤回]   |
| 通知事件 | [群内戳一戳]（未实现，仅列表占位） |
| 通知事件 | [群红包运气王] |
| 通知事件 | [群成员荣誉变更] |
| 通知事件 | [群消息推送关闭] |
| 通知事件 | [群消息推送开启] |
| 请求事件 | [加好友请求]     |
| 请求事件 | [加群请求/邀请] |


#### 拓展 Event

| 事件类型 | 拓展 Event       |
| -------- | ---------------- |
| 通知事件 | [好友戳一戳]（未实现，仅列表占位）     |
| 通知事件 | [群内戳一戳]（未实现，仅列表占位）   |
| 通知事件 | [群成员名片更新] |
| 通知事件 | [接收到离线文件] |
| 通知事件 | [按钮交互回调] |
| 通知事件 | [私聊 (C2C) 消息推送关闭] |
| 通知事件 | [私聊 (C2C) 消息推送开启] |

</details>


<details>
<summary>已实现 Intent</summary>

#### 允许向后端推送的事件类型
> 新增了如下 **Intent**</br>
> -------
> - **GroupMessageEventHandler**（非@群消息）事件
> - **GroupAddRobotEventHandler**（群机器人新增）
> - **GroupDelRobotEventHandler**（群机器人删除）
> - **GroupMsgRejectHandler**（群推送关闭，兼容回退）
> - **GroupMsgReceiveHandler**（群推送开启，兼容回退）
> - **GroupBotRecvScopeChangeHandler**（群消息推送范围变更；官方 2026-12-18 将 GROUP_MSG_RECEIVE/REJECT 合并为此事件）
> - **GroupBotProactiveMsgChangeHandler**（群机器人主动消息开关变更）
> - **GroupMemberRoleChangeHandler**（群成员角色变更）
> - **GroupBotPermissionChangeHandler**（群机器人权限变更）
> 注：GroupBotProactiveMsgChangeHandler、GroupMemberRoleChangeHandler、GroupBotPermissionChangeHandler 这 3 个 handler 默认不开启，需在 config.yml 的 text_intent 列表里加上 handler 名才生效
> - **GroupMemberAddEventHandler**（群成员新增）
> - **GroupMemberRemoveEventHandler**（群成员移除）
> - **GroupJoinRequestEventHandler**（入群申请）

| 事件名称                   | 代表含义                         |
| --------------------------- | ------------------------------- |
| GroupATMessageEventHandler | [群聊@ 消息]                       |
| GroupMessageEventHandler   | [群聊普通消息]                     |
| C2CMessageEventHandler     | [私聊 (C2C)]                       |
| FriendAddEventHandler      | [被添加好友]                       |
| FriendDelEventHandler      | [被删除好友]                       |
| GroupAddRobotEventHandler  | [群聊机器人新增]                   |
| GroupDelRobotEventHandler  | [群聊机器人删除]                   |
| GroupMsgRejectHandler      | [群聊请求关闭推送]（兼容回退）                 |
| GroupMsgReceiveHandler     | [群聊请求开启推送]（兼容回退） |
| GroupBotRecvScopeChangeHandler | [群消息推送范围变更] |
| GroupBotProactiveMsgChangeHandler | [群机器人主动消息开关变更] |
| GroupMemberRoleChangeHandler | [群成员角色变更] |
| GroupBotPermissionChangeHandler | [群机器人权限变更]                 |
| GroupMemberAddEventHandler | [群聊成员新增]                     |
| GroupMemberRemoveEventHandler | [群聊成员移除]                  |
| GroupJoinRequestEventHandler | [入群申请]                       |
| C2CMsgRejectHandler        | [用户拒绝私聊 (C2C) 消息推送]      |
| C2CMsgReceiveHandler       | [用户同意私聊 (C2C) 消息推送]      |


</details>

## 完整配置示例

> 全部配置项以首次运行自动生成的 `config.yml` 为准，以下为常见用法的完整示例：
>
> 配置 schema 当前为版本 2：启动时检测到低版本配置会自动原地迁移（原文件备份为 `config.yml.v1.bak`，任一步失败进程退出）；v2 为纯键名规范化，改名映射表见 `release_log/CHANGELOG_v017.md`。

```yaml
version: 2
settings:
  #── 基础设置 ────────────────────────────────────────
  app_id: 123456789                    # QQ 开放平台应用 ID
  token: "your_app_token"              # 应用令牌
  client_secret: "your_client_secret"  # 客户端密钥
  uin: 0                               # 机器人 QQ 号（用于 use_uin）
  use_uin: false                       # 使用 QQ 号作为 bot ID

  #── 连接方式（至少启用一种）──────────────────────────
  ws_address: ["ws://127.0.0.1:8080/onebot/v11/ws"]  # 反向 WS
  disable_ws: false                                    # 只通过 QQ 官方 Webhook 收事件时设为 true
  enable_ws_server: true                               # 正向 WS
  ws_server_token: "12345"                             # 正向 WS token
  http_address: "0.0.0.0:5700"                         # HTTP API
  http_access_token: ""                                # HTTP token
  post_url: [""]                                       # 反向 HTTP POST

  #── 事件订阅 ────────────────────────────────────────
  text_intent:                                       # 请根据公域 私域来选择intent,错误的intent将连接失败
    # - "ReadyHandler"                               # 连接成功
    # - "ErrorNotifyHandler"                         # 连接关闭
    # - "InteractionHandler"                         # 按钮回调事件
    - "GroupATMessageEventHandler"                   # 群 @ 消息
    - "GroupMessageEventHandler"                     # 群普通消息（需开放平台申请）
    - "C2CMessageEventHandler"                       # 私聊（需开放平台申请）
    # - "FriendAddEventHandler"                      # 用户添加机器人
    # - "FriendDelEventHandler"                      # 用户删除机器人
    # - "C2CMsgRejectHandler"                        # 用户拒绝 C2C 推送
    # - "C2CMsgReceiveHandler"                       # 用户开启 C2C 推送
    # - "GroupAddRobotEventHandler"                  # 群聊机器人新增
    # - "GroupDelRobotEventHandler"                  # 群聊机器人删除
    # - "GroupMemberAddEventHandler"                 # 群成员新增
    # - "GroupMemberRemoveEventHandler"              # 群成员移除
    # - "GroupJoinRequestEventHandler"               # 入群申请事件（需群管理员身份）

  #── 消息转换 ────────────────────────────────────────
  hash_id: true                       # 使用 hash 生成虚拟 ID
  op_userid_type: "vuin"             # user_id 来源
  array: false                        # segment 数组格式上报
  cq_parse_mode: legacy               # CQ 码解析器：legacy(默认，旧正则管道)/shadow(新旧并行解析，差异仅日志上报，行为仍走 legacy)/new(统一解析器 cqparse，修复 C1 贪婪 JSON/C3 批量 user_ids/私聊动作码拦截等，支持 [CQ:group_info]；建议先 shadow 观察日志无 diff 再切 new，可随时改回 legacy 回滚)

  #── Gensokyo 互联 ──────────────────────────────────
  server_dir: "your_server_ip"        # Lotus/互联地址：不带 http 头的域名或 IP，图床服务器需带端口；不用于 WebUI 地址
  port: "15630"                       # HTTP 服务端口
  lotus: false                        # Lotus 互联模式

  #── WebUI ──────────────────────────────────────────
  disable_webui: false                # 关闭后 /webui 与 /webui/api 不再注册（启动日志会提示）
  auto_open_webui: false              # 启动时自动打开浏览器；仅启动时生效（改后需重启），需 webui 已启用（frp_port=0 且 disable_webui=false）
  server_user_name: "admin"
  server_user_password: "admin"

  #── 数据库位置 ────────────────────────────────────────
  # idmap 族数据库（idmap.db / idmap-identity.db / idmap-msg.db，含历史 openid-map.db / msgid-map.db）与消息台会话历史库 message_history.db
  # 开启后启动时自动迁移到 custom_db_path 并从该目录打开；目标不可达 / 两侧同名冲突时拒绝启动（不回退本地）
  # ⚠️ 网络文件系统（NFS/SMB/挂载盘）上文件锁语义无官方保证，多进程并发访问同一目录会损坏数据，
  #    请保持单实例运行（etcd-io/bbolt issue #257 实测）
  custom_db_enabled: false            # 变更需重启生效
  custom_db_path: ""                  # 如 "D:\\gsk-data" 或 UNC "\\\\nas\\gsk"；不支持 smb:// 等协议 URL

  #── Markdown 消息 ──────────────────────────────────
  twoway_echo: false                  # 双向 echo
  custom_template_id: ""              # 图文转 MD 模板 ID
  keyboard_id: ""                     # 图文转 MD 按钮 ID
  force_verify_image_resource: false  # Markdown 图片转存结果校验（转存失败返回 40034004 且不发送；仅需确保图片必然可显示时开启）

  #── 消息发送 ──────────────────────────────────────
  lazy_message_id: false              # 惰性 message_id（主动推送用）
  send_delay: 300                     # 发送间隔（毫秒）
  no_ret_msg: false                   # 禁用回执（提升性能）

  #── 指令控制 ──────────────────────────────────────
  remove_prefix: false                # 忽略指令前 /
  remove_at: false                    # 忽略指令前 @
  bind_prefix: "/bind"
  status_prefix: "/gskstatus"

  #── 云存储 / 图床 ──────────────────────────────────
  # oss_type 仅控制图片上传路径；语音上传不受此选项影响（仍走本机或 1~3 云OSS）
  # 0=本机上传 1=腾讯云COS(t_cos_*) 2=百度云BOS 3=阿里云OSS 4=腾讯云COS自签(cos.*)
  # 5=Bilibili 6=QQ频道 7=QQ官方图床（qq_official，走官方素材链 qqbot-media://，无需配置；素材链失败回退本地公网 URL） 8=Ukaka 9=星野 10=Nature
  # ⚠️ 2026-11-07 实测：8=Ukaka、9=星野 上传链路已失效（签名服务器上游凭证断链）
  oss_type: 0                         # 请根据需求选择一个，同时只能启用一个

  #── 腾讯云配置 ──────────────────────────────────────
  t_cos_bucket_name : ""               # 存储桶名称
  t_cos_secret_id : ""                 # 用户的 SecretId
  t_cos_secret_key : ""                # 用户的 SecretKey
  t_audit : false                     # 是否审核内容
  cos:                                # 腾讯云COS自签（oss_type=4）
    secret_id: ""                   # 腾讯云 API SecretId
    secret_key: ""                  # 腾讯云 API SecretKey
    region: "ap-guangzhou"          # 存储桶所在地域
    bucket: ""                      # 存储桶名称
    domain: ""                      # 自定义域名（留空使用COS默认域名）

  #── 百度云配置 ──────────────────────────────────────
  b_bos_bucket_name : ""               # 存储桶域名
  b_bce_ak : ""                       # BCE AK
  b_bce_sk : ""                       # BCE SK

  #── 阿里云配置 ──────────────────────────────────────
  a_oss_endpoint : ""                 # EndPoint
  a_oss_bucket_name : ""               # 存储桶名称
  a_oss_access_key_id : ""              # AccessKeyId
  a_oss_access_key_secret : ""          # AccessKeySecret
  a_audit : false                     # 是否审核图片
  # 图床凭证（oss_type=5~10；7=QQ官方图床无需配置）
  bilibili:                           # B站图床（oss_type=5）
    csrf_token: ""                  # B站 bili_jct
    sessdata: ""                    # B站 SESSDATA
    bucket: "openplatform"
  qq_channel:                         # QQ频道图床（oss_type=6）
    channel_id: ""                  # 上传图片的子频道 ID
    token: ""                       # Authorization, 如 "QQBot xxx.yyy"
  ukaka: {}                           # Ukaka 免费图床（oss_type=8；❌2026-11-07 实测失效：签名服务器不再返回上传 token）
  xingye: {}                          # 星野免费图床（oss_type=9；❌2026-11-07 实测失效：预签名与 OSS 不匹配 403）
  nature: {}                          # Nature 免费图床（oss_type=10）
  ```

> 详细配置指南请参阅 [docs/开始使用.md](./docs/开始使用.md) 和 [docs/idmap.md](./docs/idmap.md)

## WebUI 控制台

前端在 `webui/dist/` 零构建入库（vendored Vue 3 ESM + js-yaml，无 npm 步骤，改完刷新页面即可）；后端端点沿用 cookie 鉴权。页面：

- **总览**：连接概况、收发/错误计数、运行时长与最近日志。
- **数据**：idmap 双向映射（分页 + 搜索）、echo 内存缓存（5 类，只读，重启清空，分页 + 搜索）、botstats 今日收发。
- **配置**：图形/源码双模式。图形表单覆盖 `settings:` 全部配置项（19 组，含嵌套图床凭据；`structs/settings_form_coverage_test.go` 防止漏项），改动按行合回 YAML 并保留注释与未知键，复杂结构可切源码编辑完整 `config.yml`；保存经解析→迁移→校验→原子写，热重载接管。
- **日志**：实时日志流，按级别过滤、自动滚动可关。
- **监控**：CPU / 内存 / 磁盘 / 进程内存曲线（服务端每 5 秒采样、保留 5 分钟，SVG 折线图；`small` 构建为占位值）。
- **连接**：连接矩阵（反向 WS / 正向 WS / HTTP API / WebUI 启用状态）与设备信息。
- **会话**：下游 WS 会话列表（反向 WS 断开后不自动重连，需重启进程恢复）+ 仿 QQ 消息台：左侧私聊/群聊联系人侧边栏，右侧对话，纯文本主动发送、每 5 秒轮询收发记录，历史存 `message_history.db`（每联系人最近 200 条，重启不丢）。

主题为亮/暗两态，首次打开跟随系统，手动切换后记住。

### 控制台地址与启动顺序

- `/webui`（含 `/webui/api/*`）注册在**主 server** 上，与 HTTP 服务共用同一端口：默认 `port`；`lotus: true` 时改用 `backup_port`（`main.go:211-216`、`main.go:253-265`）。
- 注册条件是 `frp_port: "0"`（默认）**且** `disable_webui: false`；两者任一不满足时路由不注册，启动日志打印 `Either FRP port is set to '0' or WebUI is disabled.`（`main.go:253-265`）。
- `auto_open_webui: true` 时在横幅前记一行日志并异步打开控制台地址：先轮询端口就绪（5 秒超时），失败只记警告不阻断启动；仅在启动时判定一次，改后需重启；与路由同门控，被拦时日志写明原因（`main.go:379-395`、`openbrowser.go`）。
- 启动顺序：webui 路由、监听、监控采样、auto_open 与启动横幅先于 token/QQ 连接与反向 WS dial（首屏保障），首跑或 token 配错时也能先看到控制台地址；横幅仅打印一次（`main.go:202-206`、`main.go:397-403`）：

```text
Gensokyo-NewQQ - Te-River
欢迎来到Gensokyo-NewQQ, 控制台地址: http://127.0.0.1:<port>/webui
<Logo>
欢迎来到Gensokyo-NewQQ, 公网控制台地址(需开放端口): http://<公网IP>:<port>/webui
```

- 「控制台地址」固定用 `127.0.0.1` + 端口拼出（`config.ComposeWebUIURL`，端口为 `443` 时用 `https`，`config/config.go:1202-1222`）；`server_dir` 是 Lotus/域名配置，不参与本地控制台地址。「公网控制台地址」用 `sys.GetPublicIP()` 取本机公网 IP（`config.ComposeWebUIURLv2`，`config/config.go:1224-1244`），取不到时 IP 为空。
- 首次运行（`app_id` 仍为默认 `12345`）时横幅照常打印，随后仅提示「请完成机器人配置后重启框架。」（`main.go:405-407`）。

## 关于 ISSUE

以下 ISSUE 会被直接关闭

- 提交 BUG 不使用 Template
- 询问已知问题
- 提问找不到重点
- 重复提问

> 请注意：开发者并没有义务回复您的问题。您应该具备基本的提问技巧。 
> 有关如何提问，请阅读[《提问的智慧》](https://github.com/ryanhanwu/How-To-Ask-Questions-The-Smart-Way/blob/main/README-zh_CN.md)

## 性能

10mb内存占用 端口错开可多开 稳定运行无报错

当`cq_parse_mode: new`时，性能相比原先提升7~20倍

## 特别鸣谢

- 感谢[`mnixry/nonebot-plugin-gocqhttp`](https://github.com/mnixry/nonebot-plugin-gocqhttp/) 本项目采用了mnixry编写的前端并实现了与它对应的基于qq官方api的后端
- 感谢[`ElainaCore/ElainaBot_v2`](https://github.com/ElainaCore/ElainaBot_v2) 为本项目的图床方面提供了相关思路
- 感谢[`HX-Wrdzgzs/GensokyoNewQQWeb`](https://github.com/HX-Wrdzgzs/GensokyoNewQQWeb) 为本项目搭建了 WebUI ~~(虽然没什么人看就是了)~~`已被收官`
- 感谢[`Hoshinonyaruko/Gensokyo`](https://github.com/Hoshinonyaruko/Gensokyo/) 本项目的母版

## 引用

- [`QQ 机器人官方文档`](https://bot.q.qq.com/wiki/) 本项目许多处理均参考该文档
- [`tencent-connect/botgo`](https://github.com/tencent-connect/botgo) 本项目引用了此项目并做了一些改动
- [`ElainaCore/ElainaBot_v2`](https://github.com/ElainaCore/ElainaBot_v2) 本项目的图床服务部分基于其相关源代码修改
- [`Te-River/Gensokyo-NewQQ-Test-plugins`](https://github.com/Te-River/Gensokyo-NewQQ-Test-plugins) 基于Nonebot2的测试插件

## ⭐ Star History

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=Te-River/Gensokyo-NewQQ&type=date&theme=dark&legend=top-left" />
  <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=Te-River/Gensokyo-NewQQ&type=date&legend=top-left" />
  <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=Te-River/Gensokyo-NewQQ&type=date&legend=top-left" />
</picture>
