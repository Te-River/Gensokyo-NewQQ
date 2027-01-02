// 图形化配置表单：覆盖 structs.Settings 下 settings: 段的全部 yaml 键，
// 改动按行合并回 YAML 原文（标量行替换、已知列表键整块替换），
// 只写 settings: 块内的行，其余行与注释原样保留；嵌套键用 dot 路径（如 cos.secret_id）。
// 解析用 vendored js-yaml（只 load 不 dump）。
// 增删 Settings 字段后同步 GROUPS，structs/settings_form_coverage_test.go 会对比漏项。

import { load } from '../vendor/js-yaml.esm.js';

// 表单只覆盖 settings: 段下的这些键。type 决定控件：
// bool→开关，number→数字框，select→下拉框，text→文本框，password→密码框（遮罩），
// list→逐行编辑（带 options 时同时提供“从已知列表选择 / 手动输入”两种添加方式），
// readonly→只展示说明。嵌套路径用 dot 连接，图床凭据等结构走这里。
// 图床后端枚举（与 config.oss_type 对齐；7 为 QQ 官方图床）
const OSS_OPTIONS = [
  { value: '0', label: '0 · 本机（local）' },
  { value: '1', label: '1 · 腾讯云 COS（tencent_cos）' },
  { value: '2', label: '2 · 百度云 BOS（baidu_bos）' },
  { value: '3', label: '3 · 阿里云 OSS（aliyun_oss）' },
  { value: '4', label: '4 · 腾讯云 COS 自签（cos）' },
  { value: '5', label: '5 · Bilibili（bilibili）' },
  { value: '6', label: '6 · QQ 频道（qq_channel）' },
  { value: '7', label: '7 · QQ官方图床' },
  { value: '8', label: '8 · Ukaka（ukaka）' },
  { value: '9', label: '9 · 星野（xingye）' },
  { value: '10', label: '10 · Nature（nature）' },
];

const OP_USERID_OPTIONS = [
  { value: 'vuin', label: 'vuin · 内部虚拟 ID' },
  { value: 'raw', label: 'raw · 原始 ID 直出' },
  { value: 'ruin', label: 'ruin · 仅 ruin- 前缀用真实 ID' },
];

const LOG_LEVEL_OPTIONS = [
  { value: '0', label: '0 · debug' },
  { value: '1', label: '1 · info' },
  { value: '2', label: '2 · warning' },
  { value: '3', label: '3 · error' },
];

const CQ_PARSE_OPTIONS = [
  { value: 'legacy', label: 'legacy · 旧正则解析（默认）' },
  { value: 'shadow', label: 'shadow · 新旧并行，差异只记日志' },
  { value: 'new', label: 'new · 统一解析器 cqparse' },
];

const BAUDIT_OPTIONS = [
  { value: '0', label: '0 · 不审核，只用 OSS' },
  { value: '1', label: '1 · OSS + 内容审核' },
  { value: '2', label: '2 · 只审核，不走 OSS' },
];

// 与 main.go getHandlerByName 对齐的 text_intent 事件处理器（用于列表添加时选择；
// 仍保留手动输入，供新事件名/实验性事件使用）。
const HANDLER_OPTIONS = [
  { value: 'ReadyHandler', label: 'ReadyHandler · 连接成功' },
  { value: 'ErrorNotifyHandler', label: 'ErrorNotifyHandler · 连接关闭' },
  { value: 'InteractionHandler', label: 'InteractionHandler · 按钮 / 卡片回调' },
  { value: 'GroupATMessageEventHandler', label: 'GroupATMessageEventHandler · 群 @ 消息' },
  { value: 'GroupMessageEventHandler', label: 'GroupMessageEventHandler · 普通群消息' },
  { value: 'C2CMessageEventHandler', label: 'C2CMessageEventHandler · 单聊（C2C）消息' },
  { value: 'FriendAddEventHandler', label: 'FriendAddEventHandler · 用户添加机器人' },
  { value: 'FriendDelEventHandler', label: 'FriendDelEventHandler · 用户删除机器人' },
  { value: 'C2CMsgRejectHandler', label: 'C2CMsgRejectHandler · 用户关闭 C2C 推送' },
  { value: 'C2CMsgReceiveHandler', label: 'C2CMsgReceiveHandler · 用户开启 C2C 推送' },
  { value: 'GroupAddRobotEventHandler', label: 'GroupAddRobotEventHandler · 机器人入群' },
  { value: 'GroupDelRobotEventHandler', label: 'GroupDelRobotEventHandler · 机器人退群' },
  { value: 'GroupMsgRejectHandler', label: 'GroupMsgRejectHandler · 群推送关闭（旧事件）' },
  { value: 'GroupMsgReceiveHandler', label: 'GroupMsgReceiveHandler · 群推送开启（旧事件）' },
  { value: 'GroupBotRecvScopeChangeHandler', label: 'GroupBotRecvScopeChangeHandler · 群接收范围变更' },
  { value: 'GroupBotProactiveMsgChangeHandler', label: 'GroupBotProactiveMsgChangeHandler · 群主动消息开关变更' },
  { value: 'GroupMemberRoleChangeHandler', label: 'GroupMemberRoleChangeHandler · 群成员角色变更' },
  { value: 'GroupBotPermissionChangeHandler', label: 'GroupBotPermissionChangeHandler · 机器人权限变更' },
  { value: 'GroupMemberAddEventHandler', label: 'GroupMemberAddEventHandler · 群成员新增' },
  { value: 'GroupMemberRemoveEventHandler', label: 'GroupMemberRemoveEventHandler · 群成员移除' },
  { value: 'GroupJoinRequestEventHandler', label: 'GroupJoinRequestEventHandler · 入群申请' },
];

const GROUPS = [
  {
    title: '基础配置',
    fields: [
      { key: 'app_id', label: 'App ID', type: 'number', hint: 'QQ 开放平台的应用 ID' },
      { key: 'uin', label: 'Uin', type: 'number', hint: '机器人 QQ 号' },
      { key: 'use_uin', label: '用 Uin 登录', type: 'bool', hint: '关掉用 App ID 当机器人 ID，打开用上面的 QQ 号' },
      { key: 'token', label: 'Token', type: 'password', hint: '已不参与鉴权，仅兼容旧版保留，可留空' },
      { key: 'client_secret', label: 'Client Secret', type: 'password', hint: 'QQ 开放平台的客户端密钥' },
      { key: 'shard_count', label: '分片数量', type: 'number' },
      { key: 'shard_id', label: '当前分片 ID', type: 'number', hint: '从 0 开始' },
      { key: 'shard_num', label: '并发分片数', type: 'number', hint: '触发频率限制时同时连的分片数，和 shard_count / shard_id 无关' },
      { key: 'disable_ws', label: '仅通过 Webhook 接收 QQ 事件', type: 'bool', hint: '跳过 QQ Gateway WebSocket，修改后需重启' },
      { key: 'idmap_isolation', label: 'ID 映射按 UIN 隔离', type: 'bool', hint: '多个 Bot 共用一个数据库时打开，key 会加 UIN 前缀' },
      { key: 'idmap_legacy_compat', label: '兼容旧版 ID 映射', type: 'bool', hint: '同时写一份旧格式 key，方便和官方 Gensokyo 共用数据库' },
      { key: 'op_userid_type', label: '下游 ID 类型', type: 'select', options: OP_USERID_OPTIONS },
      { key: 'msgid_ttl_seconds', label: '消息 ID 映射保留（秒）', type: 'number', hint: 'msgid-map.db 里的映射能留多久，默认 1 小时' },
      { key: 'hash_id', label: '哈希形式的 ID', type: 'bool', hint: 'user_id 用 hash，而不是从 123 开始递增' },
      { key: 'title', label: '程序标题', type: 'text', hint: '控制台 / 日志里显示的标题' },
      { key: 'custom_bot_name', label: '机器人名称', type: 'text', hint: 'API 里返回的机器人名字' },
      { key: 'disable_webui', label: '禁用 WebUI', type: 'bool', hint: '打开后 WebUI 不启动' },
      { key: 'auto_open_webui', label: '启动时自动打开浏览器', type: 'bool', hint: '需 WebUI 已启用且 frp_port 为 0；改完下次启动生效' },
      { key: 'server_user_name', label: 'WebUI 用户名', type: 'text', hint: '建议设成强密码' },
      { key: 'server_user_password', label: 'WebUI 密码', type: 'password', hint: '建议设成强密码' },
    ],
  },
  {
    title: '反向 WS',
    hint: '本服务主动连出去的下游框架地址，可以配多条，令牌与地址按顺序对应。',
    fields: [
      { key: 'ws_address', label: 'WS 地址', type: 'list', hint: '每行一个 ws:// 或 wss:// 地址' },
      { key: 'ws_token', label: 'WS 令牌', type: 'list', hint: '和上面的地址按行对应，没有令牌留空' },
      { key: 'reconnect_times', label: '断线重连次数', type: 'number', hint: '一直重试可以填 9999' },
      { key: 'heart_beat_interval', label: '心跳间隔（秒）', type: 'number' },
      { key: 'launch_reconnect_times', label: '启动重连次数', type: 'number' },
    ],
  },
  {
    title: '正向 WS 与 HTTP API',
    hint: '正向 WS、HTTP API、反向 HTTP POST 和 Webhook 的监听地址。',
    fields: [
      { key: 'ws_server_path', label: '正向 WS 路径', type: 'text', hint: '默认 ws；要监听 / 填 ""' },
      { key: 'enable_ws_server', label: '启用正向 WS 服务器', type: 'bool' },
      { key: 'ws_server_token', label: '正向 WS 令牌', type: 'password', hint: '建议设强密码' },
      { key: 'http_address', label: 'HTTP 监听地址', type: 'text', hint: '如 0.0.0.0:5700，留空不开启' },
      { key: 'http_access_token', label: 'HTTP 访问令牌', type: 'password' },
      { key: 'http_version', label: 'HTTP 版本', type: 'number', hint: '目前只支持 11' },
      { key: 'http_timeout', label: '反向 HTTP 超时（秒）', type: 'number', hint: '小于 5 会被忽略' },
      { key: 'post_url', label: '反向 POST 地址', type: 'list', hint: '每行一个，留空代表不开启' },
      { key: 'post_secret', label: '反向 POST 密钥', type: 'list', hint: '和上面的地址按行对应' },
      { key: 'post_max_retries', label: '最大重试次数', type: 'list', itemType: 'int', hint: '和地址按行对应，0 不重试' },
      { key: 'post_retries_interval', label: '重试间隔（毫秒）', type: 'list', itemType: 'int', hint: '0 立即重试' },
      { key: 'webhook_path', label: 'Webhook 路径', type: 'text', hint: '默认 webhook' },
    ],
  },
  {
    title: '事件订阅与转换',
    hint: '公域 / 私域事件订阅和回调转换，text_intent 写错会直接连不上。',
    fields: [
      { key: 'text_intent', label: '订阅事件', type: 'list', options: HANDLER_OPTIONS, hint: '从已知事件里选，或手动输入事件名；每行一个，未知名字启动时会被忽略（修改后需重启）' },
      { key: 'discover_unknown_events', label: '发现未知事件', type: 'bool', hint: '订阅所有没用的 intent 位，日志会打未知事件' },
      { key: 'suppress_disallowed_intents', label: '屏蔽高危 intent 位', type: 'bool', hint: '只屏蔽 text_intent 已启用位里的高风险项' },
      { key: 'extra_intents', label: '额外 intent 位', type: 'list', itemType: 'int', hint: '每行一个整数，探测未文档化事件位用' },
      { key: 'global_interaction_to_message', label: '按钮 / 表态回调转消息', type: 'bool' },
      { key: 'global_group_msg_rre_to_message', label: '群资料页推送事件转文本', type: 'bool' },
      { key: 'global_group_msg_reject_message', label: '群推送被关闭时的文本', type: 'text' },
      { key: 'global_group_msg_receive_message', label: '群推送被开启时的文本', type: 'text' },
      { key: 'global_c2c_msg_switch_to_message', label: 'C2C 推送开关事件转文本', type: 'bool' },
      { key: 'global_c2c_msg_reject_message', label: 'C2C 推送被关闭时的文本', type: 'text' },
      { key: 'global_c2c_msg_receive_message', label: 'C2C 推送被开启时的文本', type: 'text' },
      { key: 'auto_put_interaction', label: '自动回应按钮回调', type: 'bool', hint: '需要邮件申请权限' },
      { key: 'put_interaction_delay', label: '回应延迟（毫秒）', type: 'number', hint: '按用户分别计时' },
      { key: 'put_interaction_except', label: '手动回复的按钮前缀', type: 'list', hint: '每行一个，这些按钮不自动回应' },
    ],
  },
  {
    title: '消息行为',
    hint: '入站事件和收发行为的常见开关，关掉就恢复默认行为。',
    fields: [
      { key: 'lazy_message_id', label: '被动转主动消息', type: 'bool', hint: '主动推送需要打开，前提是有足够的活跃消息刷新 ID 池' },
      { key: 'ramdom_seq', label: '多开随机 seq', type: 'bool', hint: '多开 Gensokyo 时防止群消息只能发出一条' },
      { key: 'remove_prefix', label: '忽略指令开头的 /', type: 'bool' },
      { key: 'remove_at', label: '群 @ 事件剥离 @bot', type: 'bool' },
      { key: 'convert_other_at', label: '@ 其他人转 CQ 码', type: 'bool', hint: '只转已有 idmap 映射的 OpenID' },
      { key: 'remove_bot_at_group', label: '隐藏群机器人发出的 @', type: 'bool' },
      { key: 'add_at_group', label: '出站群消息自动 @bot', type: 'bool' },
      { key: 'twoway_echo', label: '双向 echo', type: 'bool' },
      { key: 'array', label: '消息段数组上报', type: 'bool', hint: '连接 trss 云崽请打开' },
      { key: 'native_ob11', label: '兼容模式（native ob11）', type: 'bool', hint: '收到事件报错时打开' },
      { key: 'string_ob11', label: '字符串形式 ID', type: 'bool', hint: 'API 返回字符串 ID，需要应用端适配' },
      { key: 'string_action', label: 'action 接受字符串 ID', type: 'bool', hint: '容忍 user_id / group_id 以字符串传入' },
      { key: 'disable_error_chan', label: '禁用断线补发频道', type: 'bool' },
      { key: 'cq_parse_mode', label: 'CQ 码解析器', type: 'select', options: CQ_PARSE_OPTIONS, hint: '建议先在 shadow 看日志没差异，再切 new' },
      { key: 'auto_withdraw', label: '自动撤回指令前缀', type: 'list', hint: '每行一个，仅支持双向 echo 的应用端可用' },
      { key: 'auto_withdraw_time', label: '自动撤回延时（秒）', type: 'number' },
    ],
  },
  {
    title: '发送与错误处理',
    fields: [
      { key: 'send_delay', label: '发送间隔（毫秒）', type: 'number', hint: '默认 300，可酌情降到 100 或 50' },
      { key: 'a_msg_retry_as_p_msg_count', label: '主动转被动队列上限', type: 'number', hint: '需要打开 lazy_message_id' },
      { key: 'bot_forum_title', label: '帖子回复标题', type: 'text' },
      { key: 'forward_msg_limit', label: '折叠转发最大条数', type: 'number', hint: '发转发消息需要打开 lazy_message_id' },
      { key: 'get_g_list_delay', label: '群列表拉取间隔（毫秒）', type: 'number', hint: 'get_group_list 逐群拉取的间隔' },
      { key: 'transform_api_ids', label: 'API 返回转换后的 ID', type: 'bool', hint: '影响群列表 / 成员列表 / 成员信息' },
      { key: 'send_error', label: '报错用文本发出', type: 'bool', hint: '避免机器人被审核判无响应' },
      { key: 'save_error', label: '报错保存到 log 目录', type: 'bool' },
      { key: 'downtime_message', label: '维护回复文案', type: 'text' },
      { key: 'memory_msgid', label: '内存 msgid', type: 'bool', hint: '日消息量很大时打开，依赖 msgid 的功能可能受影响' },
      { key: 'threads_ret_msg', label: '异步发送回执', type: 'bool', hint: '仅 ws 可用' },
      { key: 'no_ret_msg', label: '屏蔽回执', type: 'bool', hint: '性能提升明显，但需要应用端适配' },
      { key: 'enable_change_word', label: '敏感词替换', type: 'bool', hint: '会在运行目录生成词库 txt' },
      { key: 'default_change_word', label: '默认替换词', type: 'text', hint: '开启敏感词替换后使用' },
    ],
  },
  {
    title: '白名单与指令魔法',
    hint: '公域过审常用；涉及 prefix 的项需要同时打开 remove_prefix 或 remove_at。',
    fields: [
      { key: 'white_prefix_mode', label: '指令白名单模式', type: 'bool', hint: '只放行白名单开头的指令' },
      { key: 'v_white_prefix_mode', label: '二级指令白名单', type: 'bool', hint: '虚拟前缀的独立白名单' },
      { key: 'white_prefixs', label: '白名单前缀', type: 'list', hint: '每行一个' },
      { key: 'white_bypass', label: '白名单例外', type: 'list', itemType: 'int', hint: '不套白名单的群或用户 ID，每行一个' },
      { key: 'white_enable', label: '白名单生效范围', type: 'list', itemType: 'bool', hint: '依次对应群、群私聊和保留位，填 true / false' },
      { key: 'white_bypass_reverse', label: '反转白名单例外', type: 'bool', hint: '只对 white_bypass 里的群/用户启用白名单' },
      { key: 'no_white_response', label: '白名单兜底回复', type: 'text', hint: '没命中时回什么' },
      { key: 'black_prefix_mode', label: '指令黑名单模式', type: 'bool', hint: '拦截黑名单开头的指令' },
      { key: 'black_prefixs', label: '黑名单前缀', type: 'list', hint: '每行一个' },
      { key: 'alias', label: '指令替换', type: 'list', hint: '两两成对：a、b 表示把 a 开头换成 b 开头' },
      { key: 'enters', label: '卡片点击直接触发', type: 'list', hint: '每行一个，配合双向 echo 和 visual_prefixs 使用' },
      { key: 'enters_except', label: '卡片触发例外', type: 'list', hint: '每行一个，对子按钮生效' },
      { key: 'visual_prefixs', label: '虚拟前缀', type: 'list', itemType: 'object', hint: '每行一个 JSON 对象：{"prefix":"","white_list":[""],"no_white_response":""}，不熟就切源码改' },
      { key: 'visual_prefixs_bypass', label: '绕过二级指令白名单', type: 'list', hint: '每行一个指令前缀' },
    ],
  },
  {
    title: '内置指令与友情链接',
    fields: [
      { key: 'bind_prefix', label: '绑定指令前缀', type: 'text', hint: '需要先设置 master_id' },
      { key: 'me_prefix', label: '个人信息指令前缀', type: 'text', hint: '需要先设置 master_id' },
      { key: 'status_prefix', label: '状态查询指令前缀', type: 'text', hint: '设为 "" 或 /disabled 可禁用' },
      { key: 'broadcast_prefix', label: '广播指令前缀', type: 'text', hint: '设为 "" 或 /disabled 可禁用' },
      { key: 'unlock_prefix', label: '解锁指令前缀', type: 'text', hint: '频道功能已移除，保留兼容' },
      { key: 'link_prefix', label: '友情链接指令前缀', type: 'text', hint: '配置 custom_template_id 后可用' },
      { key: 'auto_link', label: '入群自动发友情链接', type: 'bool' },
      { key: 'music_prefix', label: '点歌指令前缀', type: 'text' },
      { key: 'link_bots', label: '友情链接机器人', type: 'list', hint: '每行一个，格式 appid-qq名 或 url-文字' },
      { key: 'link_text', label: '友情链接文本', type: 'text', hint: '不能为空' },
      { key: 'link_pic', label: '友情链接图片', type: 'text', hint: '需要 url 图片' },
      { key: 'link_lines', label: '按钮列数', type: 'number' },
      { key: 'link_num', label: '随机展示数量', type: 'number', hint: '从 link_bots 里随机挑几个' },
    ],
  },
  {
    title: '增强配置',
    fields: [
      { key: 'master_id', label: '管理员 user_id', type: 'list', hint: '每行一个，内置管理指令依赖它' },
      { key: 'record_sample_rate', label: '语音采样率', type: 'number', hint: '最高 48000' },
      { key: 'record_bit_rate', label: '语音比特率', type: 'number' },
      { key: 'card_nick', label: '机器人称谓', type: 'text', hint: '连接 mirai-overflow 时需要非空' },
      { key: 'auto_bind', label: '自动绑定（测试）', type: 'bool', hint: '测试功能，后续可能移除' },
      { key: 'self_introduce', label: '自我介绍', type: 'list', hint: '每行一条随机发；需在 text_intent 加 GroupAddRobotEventHandler、GroupDelRobotEventHandler' },
    ],
  },
  {
    title: 'MD 与卡片',
    hint: '图文转 markdown、按钮和卡片相关。',
    fields: [
      { key: 'custom_template_id', label: 'Markdown 模板 ID', type: 'text', hint: '图文转 md 需要，应用端要支持双向 echo' },
      { key: 'keyboard_id', label: '按钮 ID', type: 'text', hint: '图文转 md 需要，应用端要支持双向 echo' },
      { key: 'native_md', label: '原生 Markdown', type: 'bool', hint: '自动把图文信息转成 markdown 发送' },
      { key: 'enters_as_block', label: '换行转空格', type: 'bool', hint: '转 markdown 时把换行替换成空格' },
      { key: 'force_verify_image_resource', label: '强制校验图片转存', type: 'bool', hint: '转存失败就不发消息，仅在确实需要时打开' },
    ],
  },
  {
    title: '图床与媒体',
    hint: 'oss_type 一次只选一个后端，对应凭据在下面两组里填。',
    fields: [
      { key: 'oss_type', label: '图床后端', type: 'select', options: OSS_OPTIONS },
      { key: 'image_sizelimit', label: '图片压缩上限（KB）', type: 'number', hint: '0 不压缩' },
      { key: 'image_limit', label: '每分钟上传上限', type: 'number' },
      { key: 'url_pic_transfer', label: '图片 URL 转备案域名', type: 'bool', hint: '需要 SSL 和备案域名' },
      { key: 'uploadpicv2_b64', label: 'uploadpicv2 用 base64', type: 'bool' },
      { key: 'ukaka', label: 'Ukaka 图床', type: 'readonly', hint: '免配置；2026-11 实测签名服务已失效' },
      { key: 'xingye', label: '星野图床', type: 'readonly', hint: '免配置；2026-11 实测预签名不匹配（403）' },
      { key: 'nature', label: 'Nature 图床', type: 'readonly', hint: '腾讯 COS 直传，密钥内置，开箱即用' },
    ],
  },
  {
    title: '图床凭据：自签 / B 站 / QQ 频道',
    hint: '对应 oss_type=4、5、6，结构是 settings 下的嵌套 map。',
    fields: [
      { key: 'cos.secret_id', label: 'COS SecretId', type: 'password', hint: '腾讯云 API SecretId' },
      { key: 'cos.secret_key', label: 'COS SecretKey', type: 'password', hint: '腾讯云 API SecretKey' },
      { key: 'cos.region', label: 'COS 地域', type: 'text', hint: '如 ap-guangzhou' },
      { key: 'cos.bucket', label: 'COS 存储桶', type: 'text' },
      { key: 'cos.domain', label: 'COS 自定义域名', type: 'text', hint: '留空用 COS 默认域名' },
      { key: 'bilibili.csrf_token', label: 'B 站 bili_jct', type: 'password' },
      { key: 'bilibili.sessdata', label: 'B 站 SESSDATA', type: 'password' },
      { key: 'bilibili.bucket', label: 'B 站存储桶', type: 'text', hint: '默认 openplatform' },
      { key: 'qq_channel.channel_id', label: 'QQ 频道 ID', type: 'text' },
      { key: 'qq_channel.token', label: 'QQ 频道 Authorization', type: 'password', hint: '完整 Authorization 值，如 QQBot xxx.yyy' },
    ],
  },
  {
    title: '云存储凭据：腾讯 / 百度 / 阿里',
    hint: '对应 oss_type=1、2、3 的凭据。',
    fields: [
      { key: 't_cos_bucket_name', label: '腾讯云存储桶名称', type: 'text' },
      { key: 't_cos_region', label: '腾讯云地域', type: 'text', hint: '在 COS 控制台复制' },
      { key: 't_cos_secret_id', label: '腾讯云 SecretId', type: 'password', hint: '建议用子账号密钥' },
      { key: 't_cos_secret_key', label: '腾讯云 SecretKey', type: 'password' },
      { key: 't_audit', label: '腾讯云内容审核', type: 'bool', hint: '需要先在控制台开通' },
      { key: 'b_bos_bucket_name', label: '百度 BOS 域名', type: 'text', hint: '完整官方域名，如 xxx.gz.bcebos.com' },
      { key: 'b_bce_ak', label: '百度 BCE AK', type: 'password' },
      { key: 'b_bce_sk', label: '百度 BCE SK', type: 'password' },
      { key: 'b_audit', label: '百度审核模式', type: 'select', options: BAUDIT_OPTIONS },
      { key: 'a_oss_endpoint', label: '阿里云 Endpoint', type: 'text', hint: '如 https://oss-cn-hangzhou.aliyuncs.com' },
      { key: 'a_oss_bucket_name', label: '阿里云存储桶名称', type: 'text' },
      { key: 'a_oss_access_key_id', label: '阿里云 AccessKey ID', type: 'password' },
      { key: 'a_oss_access_key_secret', label: '阿里云 AccessKey Secret', type: 'password' },
      { key: 'a_audit', label: '阿里云图片审核', type: 'bool', hint: '需开通阿里云内容安全（企业认证）' },
    ],
  },
  {
    title: '数据库',
    hint: '自定义数据库目录，改完需要重启。',
    fields: [
      { key: 'custom_db_enabled', label: '自定义数据库目录', type: 'bool', hint: '启动时把 idmap 族和消息历史迁到下面的目录' },
      { key: 'custom_db_path', label: '目录路径', type: 'text', hint: '绝对路径、相对路径或 UNC 路径；不要用 smb:// 这类协议 URL' },
    ],
  },
  {
    title: '日志',
    fields: [
      { key: 'developer_log', label: '开发者日志', type: 'bool' },
      { key: 'log_level', label: '日志级别', type: 'select', options: LOG_LEVEL_OPTIONS },
      { key: 'save_logs', label: '保存本地日志', type: 'bool', hint: '和启动参数 run --local-logger=enable 等效' },
      { key: 'log_suffix_per_mins', label: '日志切分间隔（分钟）', type: 'number', hint: '0 不切分' },
      { key: 'log_color_enabled', label: '控制台彩色日志', type: 'bool' },
      { key: 'log_max_age_days', label: '日志最大保留天数', type: 'number' },
      { key: 'log_max_size_mb', label: '单个日志大小上限（MB）', type: 'number' },
      { key: 'log_keep_files', label: '旧日志保留个数', type: 'number' },
      { key: 'log_slow_event_threshold_ms', label: '慢事件阈值（毫秒）', type: 'number' },
    ],
  },
  {
    title: 'SSL 与域名',
    hint: '证书、域名校验和 HTTPS 相关。',
    fields: [
      { key: 'identify_file', label: '自动生成域名校验文件', type: 'bool' },
      { key: 'identify_appids', label: '需校验的其他 appid', type: 'list', itemType: 'int', hint: '每行一个整数' },
      { key: 'crt', label: 'SSL 证书路径', type: 'text' },
      { key: 'key', label: 'SSL 私钥路径', type: 'password', hint: 'Apache 的 key 文件路径' },
      { key: 'use_self_crt', label: '手动指定证书', type: 'bool', hint: '打开后保存会校验 crt / key 文件存在可读' },
      { key: 'webhook_prefix_ip', label: 'Webhook 来源 IP 前缀', type: 'list', hint: '保留项，当前版本未使用' },
      { key: 'force_ssl', label: '强制 SSL', type: 'bool', hint: 'port 为 443 时默认开' },
      { key: 'http_port_after_ssl', label: 'SSL 后备用 HTTP 端口', type: 'text' },
    ],
  },
  {
    title: 'URL 与二维码',
    fields: [
      { key: 'visible_ip', label: 'URL 显示 IP', type: 'bool', hint: 'server_dir 填 IP 时是否以 IP 形式发 URL' },
      { key: 'url_to_qrimage', label: 'URL 转二维码图片', type: 'bool', hint: '需要同时开 transfer_url 和 visible_ip' },
      { key: 'qr_size', label: '二维码尺寸（像素）', type: 'number' },
      { key: 'transfer_url', label: '自动 302 跳转', type: 'bool', hint: '关闭后自己处理 URL 发送' },
    ],
  },
  {
    title: 'Gensokyo 互联（Lotus）',
    hint: '多个 Gensokyo 实例之间共用图床和 idmap。',
    fields: [
      { key: 'server_dir', label: 'Lotus 域名或 IP', type: 'text', hint: '图床服务器要带端口；发 base64 图需要公网可达' },
      { key: 'port', label: 'Lotus 端口', type: 'text', hint: 'idmap 和图床对外开放的端口，也是被连接时的入口' },
      { key: 'backup_port', label: 'WebUI 备用端口', type: 'text', hint: 'lotus 打开后本机 WebUI 改用这个端口' },
      { key: 'lotus', label: 'Lotus 模式', type: 'bool', hint: '连接另一个 Gensokyo 的图床和 idmap 服务' },
      { key: 'lotus_password', label: 'Lotus 密码', type: 'password', hint: '开启鉴权后两边的密码要一致' },
      { key: 'lotus_without_idmaps', label: '远端只传图不转 ID', type: 'bool', hint: 'idmap 转换留在本地' },
      { key: 'lotus_without_uploadpic', label: '远端只转 ID 不传图', type: 'bool' },
      { key: 'lotus_grpc', label: 'Lotus 走 gRPC', type: 'bool', hint: '实验特性' },
      { key: 'lotus_grpc_port', label: 'gRPC 端口', type: 'number', hint: '两边要一致，防火墙要放通' },
      { key: 'frp_port', label: 'frp 对外端口', type: 'text', hint: '不用保持 0' },
      { key: 'union_webhook', label: '转发 Webhook', type: 'text', hint: '把 webhook 流量转给另一个 Gensokyo' },
      { key: 'union_id', label: '使用转发来的 ID', type: 'bool', hint: '把传入的罚壳 id 当主 id 用' },
    ],
  },
  {
    title: '开发者与调试',
    hint: '调试用，不确定就别改。',
    fields: [
      { key: 'develop_access_token_dir', label: '测试环境 access_token 地址', type: 'text', hint: '正常留空' },
      { key: 'develop_bot_id', label: '测试环境 botid', type: 'text', hint: '开发者调试用，正常别填' },
      { key: 'sandbox_mode', label: '沙箱模式', type: 'bool', hint: '只在沙箱环境使用' },
      { key: 'dev_message_id', label: '沙箱不限 msg_id', type: 'bool', hint: '仅沙盒有效，正式环境关掉' },
      { key: 'fix_11300', label: '修复 11300 报错', type: 'bool', hint: '需要 develop_bot_id 填机器人 appid' },
      { key: 'http_only_bot', label: '仅 HTTP 机器人', type: 'bool', hint: '程序自动配置，保持 false' },
      { key: 'do_not_replace_appid', label: '不替换头像 URL 里的 appid', type: 'bool', hint: '群内要发用户头像 URL 时打开' },
    ],
  },
];

function escRe(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

// 值写成 YAML 标量：能裸写就裸写，有歧义（数字样、布尔样、含 : # 等）就双引号
function fmtScalar(v) {
  const s = v == null ? '' : String(v);
  if (s === '') return '""';
  if (/^-?\d+(\.\d+)?$/.test(s)) return `"${s}"`;
  if (/^(true|false|yes|no|null|~)$/i.test(s)) return `"${s}"`;
  if (/^[-?:,\[\]{}#&*!|>'"%@`]/.test(s) || /:(\s|$)/.test(s) || /\s#/.test(s) || /^\s|\s$/.test(s)) {
    return JSON.stringify(s);
  }
  return s;
}

// 数字框里的值：空串写 null（Go 侧零值），数字裸写，其余按字符串兜底
function fmtNumber(s) {
  const t = String(s == null ? '' : s).trim();
  if (t === '') return '';
  return /^-?\d+(\.\d+)?$/.test(t) ? t : fmtScalar(t);
}

// 列表项按 itemType 写出：int 裸数字、bool 裸布尔、object 写单行 JSON，其余按字符串兜底
function fmtListItem(v, itemType) {
  const s = v == null ? '' : String(v).trim();
  if (itemType === 'int') return /^-?\d+$/.test(s) ? s : fmtScalar(s);
  if (itemType === 'bool') {
    const low = s.toLowerCase();
    return low === 'true' || low === 'false' ? low : fmtScalar(s);
  }
  if (itemType === 'object') {
    try {
      const obj = load(s);
      if (obj && typeof obj === 'object') return JSON.stringify(obj);
    } catch (e) {
      // 不是合法 YAML/JSON 就按原串写回，交给保存校验报错
    }
    return fmtScalar(s);
  }
  return fmtScalar(s);
}

// 拆一行尾部的注释（引号内的 # 不算）
function splitComment(rest) {
  let quote = null;
  for (let k = 0; k < rest.length; k++) {
    const c = rest[k];
    if (quote) {
      if (c === '\\') k++;
      else if (c === quote) quote = null;
      continue;
    }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === '#' && (k === 0 || /\s/.test(rest[k - 1]))) {
      return [rest.slice(0, k).trimEnd(), rest.slice(k)];
    }
  }
  return [rest.trim(), ''];
}

// 定位 settings: 块：返回块缩进、块内首行号与块结束行号（不含）；
// 没有根级 settings: 时返回 null
function findSettingsBlock(lines) {
  const si = lines.findIndex((l) => /^settings\s*:/.test(l));
  if (si === -1) return null;
  // 块缩进取 settings 行后第一个非空行；块为空时默认两格
  let indent = null;
  for (let j = si + 1; j < lines.length; j++) {
    const l = lines[j];
    if (l.trim() === '') continue;
    indent = l.match(/^ */)[0];
    break;
  }
  if (indent === '' || indent === null) indent = '  ';
  const indentLen = indent.length;
  let end = lines.length;
  for (let j = si + 1; j < lines.length; j++) {
    const l = lines[j];
    if (l.trim() === '') continue;
    if (l.match(/^ */)[0].length < indentLen) { end = j; break; }
  }
  return { start: si + 1, end, indent };
}

// 块内最后一个非空行之后；块为空时紧跟块头
function insertPos(lines, start, end) {
  for (let j = end - 1; j >= start; j--) {
    if (lines[j].trim() !== '') return j + 1;
  }
  return start;
}

// 找到父键行后的子块范围与子键缩进（没有子行时按两格缩进）
function childBlock(lines, parentEnd, i, indent) {
  let end = parentEnd;
  for (let j = i + 1; j < parentEnd; j++) {
    const l = lines[j];
    if (l.trim() === '') continue;
    if (l.match(/^ */)[0].length <= indent.length) { end = j; break; }
  }
  let childIndent = null;
  for (let j = i + 1; j < end; j++) {
    const l = lines[j];
    if (l.trim() === '' || /^\s*#/.test(l)) continue;
    childIndent = l.match(/^ */)[0];
    break;
  }
  if (!childIndent || childIndent.length <= indent.length) childIndent = indent + '  ';
  return { start: i + 1, end, indent: childIndent };
}

function getPath(root, key) {
  let cur = root;
  for (const seg of key.split('.')) {
    if (cur == null || typeof cur !== 'object') return undefined;
    cur = cur[seg];
  }
  return cur;
}

function snapshotForm(form) {
  const snap = {};
  for (const k of Object.keys(form)) {
    snap[k] = Array.isArray(form[k]) ? [...form[k]] : form[k];
  }
  return snap;
}

function parseYamlScalar(s) {
  if (s === '') return null;
  try {
    return load(s);
  } catch (e) {
    return s;
  }
}

// 把 dot 路径的标量写进 YAML 行：逐层找父键，父键缺失就补齐整条链；
// 父键是内联 map 时就地解析后写回单行 JSON（仍是合法 YAML）
function mergeScalarAtPath(lines, key, valText) {
  let blk = findSettingsBlock(lines);
  if (!blk) return;
  const path = key.split('.');
  let indent = blk.indent;
  let start = blk.start;
  let end = blk.end;
  for (let p = 0; p < path.length; p++) {
    const seg = path[p];
    const keyRe = new RegExp('^' + escRe(indent) + escRe(seg) + '\\s*:');
    let found = -1;
    for (let j = start; j < end; j++) {
      if (keyRe.test(lines[j])) { found = j; break; }
    }
    const last = p === path.length - 1;
    if (last) {
      const suffix = valText === '' ? '' : ` ${valText}`;
      if (found === -1) {
        lines.splice(insertPos(lines, start, end), 0, `${indent}${seg}:${suffix}`);
        return;
      }
      const [, comment] = splitComment(lines[found].replace(keyRe, ''));
      lines[found] = `${indent}${seg}:${suffix}${comment ? ' ' + comment : ''}`;
      return;
    }
    if (found === -1) {
      const chain = [];
      let ind = indent;
      for (let q = p; q < path.length; q++) {
        const tail = q === path.length - 1 && valText !== '' ? ` ${valText}` : '';
        chain.push(`${ind}${path[q]}:${tail}`);
        ind += '  ';
      }
      lines.splice(insertPos(lines, start, end), 0, ...chain);
      return;
    }
    const rest = lines[found].replace(keyRe, '');
    const [valuePart, comment] = splitComment(rest);
    if (valuePart === '' || valuePart === 'null' || valuePart === '~' || valuePart === '{}') {
      lines[found] = `${indent}${seg}:${comment ? ' ' + comment : ''}`;
      const cb = childBlock(lines, end, found, indent);
      indent = cb.indent;
      start = cb.start;
      end = cb.end;
      continue;
    }
    let obj = null;
    try {
      obj = load(valuePart);
    } catch (e) {
      obj = null;
    }
    if (!obj || typeof obj !== 'object' || Array.isArray(obj)) {
      // 父键当前不是 map（多半是写错的标量），按空 map 改写成块写法，注释保留
      lines[found] = `${indent}${seg}:${comment ? ' ' + comment : ''}`;
      const cb = childBlock(lines, end, found, indent);
      indent = cb.indent;
      start = cb.start;
      end = cb.end;
      continue;
    }
    let cur = obj;
    for (let q = p + 1; q < path.length - 1; q++) {
      const k = path[q];
      if (!cur[k] || typeof cur[k] !== 'object' || Array.isArray(cur[k])) cur[k] = {};
      cur = cur[k];
    }
    cur[path[path.length - 1]] = parseYamlScalar(valText);
    lines[found] = `${indent}${seg}: ${JSON.stringify(obj)}${comment ? ' ' + comment : ''}`;
    return;
  }
}

// 把顶层列表键整块写回：行内写法换成块写法，块写法从头替换到最后一个 - 项
function mergeListKey(lines, ch) {
  const blk = findSettingsBlock(lines);
  if (!blk) return;
  const indent = blk.indent;
  const keyRe = new RegExp('^' + escRe(indent) + escRe(ch.key) + '\\s*:');
  let i = -1;
  for (let j = blk.start; j < blk.end; j++) {
    if (keyRe.test(lines[j])) { i = j; break; }
  }
  const items = Array.isArray(ch.value) ? ch.value : [];
  const rendered = [`${indent}${ch.key}:`, ...items.map((it) => `${indent}  - ${fmtListItem(it, ch.itemType)}`)];
  if (i === -1) {
    lines.splice(insertPos(lines, blk.start, blk.end), 0, ...rendered);
    return;
  }
  // 行内写法 ws_address: [a, b] 整行换掉；
  const inline = new RegExp('^' + escRe(indent) + escRe(ch.key) + '\\s*:\\s*\\[').test(lines[i]);
  if (inline) {
    // 同行注释回填到键行：列表项行下次整块替换会被吃掉，键行才稳定
    const [, comment] = splitComment(lines[i].replace(keyRe, ''));
    rendered[0] = `${indent}${ch.key}:${comment ? ' ' + comment : ''}`;
    lines.splice(i, 1, ...rendered);
    return;
  }
  const [, comment] = splitComment(lines[i].replace(keyRe, ''));
  let last = i;
  let dashIndent = null;
  let j = i + 1;
  while (j < blk.end) {
    const l = lines[j];
    const dash = l.match(/^(\s*)-\s/);
    const lineIndent = l.match(/^ */)[0].length;
    if (dash && (dashIndent === null || dash[1].length === dashIndent)) {
      if (dashIndent === null) dashIndent = dash[1].length;
      last = j;
      j++;
      continue;
    }
    // 对象列表项下面的续行（缩进比 - 更深）也属于当前列表块
    if (dashIndent !== null && l.trim() !== '' && !/^\s*#/.test(l) && lineIndent > dashIndent) {
      last = j;
      j++;
      continue;
    }
    // # 行与空行仅当后面（忽略空行与注释）还有本列表的内容才计入块体，
    // 否则停止，避免吞掉下一个键的注释
    if (/^\s*#/.test(l) || l.trim() === '') {
      let k = j + 1;
      while (k < blk.end && (lines[k].trim() === '' || /^\s*#/.test(lines[k]))) k++;
      if (k < blk.end) {
        const nl = lines[k];
        const nd = nl.match(/^(\s*)-\s/);
        const nIndent = nl.match(/^ */)[0].length;
        if ((nd && (dashIndent === null || nd[1].length === dashIndent)) || (dashIndent !== null && nIndent > dashIndent)) {
          j++;
          continue;
        }
      }
    }
    break;
  }
  lines[i] = `${indent}${ch.key}:${comment ? ' ' + comment : ''}`;
  lines.splice(i + 1, last - i, ...rendered.slice(1));
}

// 把 base→form 的差异逐行合回 YAML 文本，只动 settings: 块内的已知键，
// 其余行与注释原样保留
function mergeText(text, base, form) {
  const changes = [];
  for (const g of GROUPS) {
    for (const f of g.fields) {
      if (f.type === 'readonly') continue;
      const cur = form[f.key];
      const old = base[f.key];
      const same = Array.isArray(cur) && Array.isArray(old)
        ? cur.length === old.length && cur.every((v, i) => v === old[i])
        : cur === old;
      if (!same) changes.push({ key: f.key, type: f.type, itemType: f.itemType, value: cur });
    }
  }
  if (!changes.length) return text;

  const trailingNewline = text.endsWith('\n');
  const lines = text.split('\n');
  // 没有 settings: 块时 sync 已给 parseError、表单不可用，不写任何键
  if (!findSettingsBlock(lines)) return text;
  for (const ch of changes) {
    if (ch.type === 'list') {
      mergeListKey(lines, ch);
      continue;
    }
    // 标量
    const val = ch.type === 'bool'
      ? (ch.value ? 'true' : 'false')
      : ch.type === 'number' || ch.type === 'select' ? fmtNumber(ch.value) : fmtScalar(ch.value);
    mergeScalarAtPath(lines, ch.key, val);
  }
  const out = lines.join('\n');
  return trailingNewline && !out.endsWith('\n') ? out + '\n' : out;
}

// 解析后的值归一成表单表示：bool→布尔，number/text→字符串，list→字符串数组
function normalize(type, raw, field) {
  switch (type) {
    case 'bool': return raw === true;
    case 'number': case 'text': case 'password': return raw == null ? '' : String(raw);
    case 'select': {
      const s = raw == null ? '' : String(raw);
      const opts = field && field.options ? field.options : [];
      return opts.some((o) => o.value === s) ? s : (opts[0] ? opts[0].value : s);
    }
    case 'list': {
      if (!Array.isArray(raw)) return [];
      const itemType = field && field.itemType;
      return raw.map((v) => {
        if (itemType === 'object' && v && typeof v === 'object') return JSON.stringify(v);
        if (typeof v === 'boolean') return v ? 'true' : 'false';
        return v == null ? '' : String(v);
      });
    }
    case 'readonly': return '';
    default: return '';
  }
}

export const ConfigForm = {
  props: { modelValue: { type: String, default: '' } },
  emits: ['update:modelValue'],
  data: () => ({ form: {}, base: {}, parseError: '', lastEmitted: null, activeGroup: 0, query: '', unlocked: {}, pick: {}, custom: {} }),
  computed: {
    groups() { return GROUPS; },
    searching() { return this.query.trim() !== ''; },
    // 非搜索时只渲染当前组；搜索时按组聚合命中字段（跨组过滤 label / key）
    sections() {
      if (!this.searching) {
        const g = GROUPS[this.activeGroup] || GROUPS[0];
        return [{ key: 'group-' + this.activeGroup, title: g.title, hint: g.hint || '', fields: g.fields, countLabel: g.fields.length + ' 项' }];
      }
      const q = this.query.trim().toLowerCase();
      const out = [];
      GROUPS.forEach((g, i) => {
        const fields = g.fields.filter((f) => (f.label + ' ' + f.key).toLowerCase().includes(q));
        if (fields.length) {
          out.push({ key: 'group-' + i, title: g.title, hint: '', fields, countLabel: fields.length + ' 项匹配' });
        }
      });
      return out;
    },
    matchCount() {
      return this.sections.reduce((n, s) => n + s.fields.length, 0);
    },
  },
  watch: {
    modelValue(v) {
      // 自己刚合并出去的内容不必回头重建表单，否则会打断输入
      if (v === this.lastEmitted) return;
      this.sync(v);
    },
  },
  created() { this.sync(this.modelValue); },
  methods: {
    selectGroup(i) {
      if (i < 0 || i >= GROUPS.length) return;
      this.activeGroup = i;
      this.query = '';
    },
    sync(text) {
      this.parseError = '';
      let doc;
      try {
        doc = load(text);
      } catch (e) {
        this.parseError = '这份 YAML 解析不了：' + (e && e.message ? e.message : String(e));
        this.form = {};
        this.base = {};
        return;
      }
      if (doc == null) doc = {};
      if (typeof doc !== 'object' || Array.isArray(doc)) {
        this.parseError = '顶层不是键值对，图形模式用不了';
        this.form = {};
        this.base = {};
        return;
      }
      // 真实 config.yml 的键全部嵌套在 settings: 下，从该子树读取
      const settings = doc.settings;
      if (settings == null || typeof settings !== 'object' || Array.isArray(settings)) {
        this.parseError = '缺少 settings: 段（或不是键值对），图形模式用不了';
        this.form = {};
        this.base = {};
        return;
      }
      const form = {};
      const pick = {};
      const custom = {};
      for (const g of GROUPS) {
        for (const f of g.fields) {
          if (f.type === 'readonly') continue;
          form[f.key] = normalize(f.type, getPath(settings, f.key), f);
          if (f.type === 'list' && f.options) {
            pick[f.key] = '';
            custom[f.key] = '';
          }
        }
      }
      this.form = form;
      this.pick = pick;
      this.custom = custom;
      // 列表必须拷贝：base 与 form 共享引用会让列表改动互相吞掉
      this.base = snapshotForm(form);
      this.lastEmitted = null;
    },
    unlock(key) {
      if (!this.unlocked[key]) this.unlocked[key] = true;
    },
    onFieldInput(f, e) {
      // 自动填充可能在输入框未聚焦时写值并触发 input，忽略并回滚，避免凭据进配置、误标脏
      if (document.activeElement !== e.target) {
        e.target.value = this.form[f.key] == null ? '' : String(this.form[f.key]);
        return;
      }
      this.setField(f.key, e.target.value);
    },
    setField(key, value) {
      this.form[key] = value;
      this.emit();
    },
    addListItem(key) {
      this.form[key].push('');
      this.emit();
    },
    addOptionItem(f) {
      const v = (this.pick[f.key] || '').trim();
      if (!v) return;
      if (!this.form[f.key].includes(v)) this.form[f.key].push(v);
      this.pick[f.key] = '';
      this.emit();
    },
    addCustomItem(f) {
      const v = (this.custom[f.key] || '').trim();
      if (!v) return;
      if (!this.form[f.key].includes(v)) this.form[f.key].push(v);
      this.custom[f.key] = '';
      this.emit();
    },
    hasOption(f, value) {
      return (f.options || []).some((o) => o.value === value);
    },
    availableOptions(f) {
      const cur = this.form[f.key] || [];
      return (f.options || []).filter((o) => !cur.includes(o.value));
    },
    removeListItem(key, i) {
      this.form[key].splice(i, 1);
      this.emit();
    },
    setListItem(key, i, v) {
      this.form[key][i] = v;
      this.emit();
    },
    emit() {
      // 上次合并出的文本比 prop 更及时（parent 的 v-model 回填在下一拍），
      // 改完立刻再改一次时以它为准；base 同步成当前表单，来回切换才不会丢。
      const source = this.lastEmitted != null ? this.lastEmitted : this.modelValue;
      const merged = mergeText(source, this.base, this.form);
      this.lastEmitted = merged;
      this.base = snapshotForm(this.form);
      this.$emit('update:modelValue', merged);
    },
  },
  template: `
    <div class="notice notice--error" v-if="parseError" role="alert">
      <p>{{ parseError }}</p>
      <p>先到「源码」把 YAML 改对，再回图形模式。</p>
    </div>
    <div class="cfg" v-else>
      <div class="cfg-top">
        <label class="cfg-search">
          <span class="sr-only">搜索配置项</span>
          <input
            type="search"
            v-model="query"
            placeholder="搜索配置项：名称或键名，如 图床 / ws_address"
            autocomplete="off"
            aria-label="搜索配置项"
          >
        </label>
        <span class="cfg-top__meta" v-if="searching" role="status">命中 {{ matchCount }} 项 · {{ sections.length }} 组</span>
        <button class="btn btn--ghost" type="button" v-if="searching" @click="query = ''">清空搜索</button>
      </div>
      <div class="cfg-layout">
        <nav class="cfg-nav" aria-label="配置分组">
          <button
            class="cfg-nav__item"
            v-for="(g, i) in groups"
            :key="g.title"
            type="button"
            :class="{ 'cfg-nav__item--active': !searching && i === activeGroup }"
            :aria-current="!searching && i === activeGroup ? 'true' : null"
            @click="selectGroup(i)"
          >
            <span class="cfg-nav__name">{{ g.title }}</span>
            <span class="cfg-nav__count">{{ g.fields.length }}</span>
          </button>
        </nav>
        <div class="cfg-main">
          <div class="cfg-pick">
            <select :value="activeGroup" aria-label="配置分组" @change="selectGroup(Number($event.target.value))">
              <option v-for="(g, i) in groups" :key="g.title" :value="i">{{ g.title }}（{{ g.fields.length }}）</option>
            </select>
          </div>
          <section class="card cfg-panel" v-for="sec in sections" :key="sec.key">
            <header class="cfg-panel__head">
              <div>
                <h3 class="cfg-panel__title">{{ sec.title }}</h3>
                <p class="cfg-panel__hint" v-if="sec.hint">{{ sec.hint }}</p>
              </div>
              <span class="cfg-panel__count">{{ sec.countLabel }}</span>
            </header>
            <div class="cfg-fields">
              <div class="cfg-field" :class="{ 'cfg-field--wide': f.type === 'list' }" v-for="f in sec.fields" :key="f.key">
                <div class="cfg-field__info">
                  <label class="cfg-field__label" v-if="f.type !== 'readonly' && f.type !== 'list'" :for="'cfg-' + f.key">
                    <span class="cfg-field__name">{{ f.label }}</span>
                    <code class="cfg-field__code">{{ f.key }}</code>
                  </label>
                  <span class="cfg-field__label" v-else>
                    <span class="cfg-field__name">{{ f.label }}</span>
                    <code class="cfg-field__code">{{ f.key }}</code>
                  </span>
                  <p class="cfg-field__hint" v-if="f.hint">{{ f.hint }}</p>
                </div>
                <div class="cfg-field__control" v-if="f.type === 'bool'">
                  <label class="switch">
                    <input type="checkbox" :id="'cfg-' + f.key" :checked="!!form[f.key]" :aria-label="f.label" @change="setField(f.key, $event.target.checked)">
                    <span class="switch__track" aria-hidden="true"></span>
                  </label>
                </div>
                <div class="cfg-field__control" v-else-if="f.type === 'readonly'">
                  <span class="badge badge--mute">只读</span>
                </div>
                <div class="cfg-field__control" v-else-if="f.type === 'select'">
                  <select :id="'cfg-' + f.key" :value="form[f.key]" @change="setField(f.key, $event.target.value)">
                    <option v-for="o in f.options" :key="o.value" :value="o.value">{{ o.label }}</option>
                  </select>
                </div>
                <div class="cfg-field__control" v-else-if="f.type !== 'list'">
                  <input
                    :id="'cfg-' + f.key"
                    :type="f.type === 'password' ? 'password' : f.type === 'number' ? 'number' : 'text'"
                    :value="form[f.key]"
                    :autocomplete="f.type === 'password' ? 'new-password' : 'off'"
                    :readonly="f.type === 'password' && !unlocked[f.key]"
                    @focus="unlock(f.key)"
                    @input="onFieldInput(f, $event)"
                  >
                </div>
                <div class="cfg-field__control" v-else>
                  <div class="listedit">
                    <div class="listedit__row" v-for="(item, i) in form[f.key]" :key="i">
                      <input
                        type="text"
                        :value="item"
                        :aria-label="f.label + ' 第 ' + (i + 1) + ' 行'"
                        autocomplete="off"
                        @input="setListItem(f.key, i, $event.target.value)"
                      >
                      <span class="badge badge--warn" v-if="f.options && item && !hasOption(f, item)" title="当前版本不认识这个事件名，启动时会被忽略">未知</span>
                      <button class="btn btn--danger-ghost" type="button" @click="removeListItem(f.key, i)">删除</button>
                    </div>
                    <div class="listedit__add" v-if="f.options">
                      <div class="listedit__add-opt">
                        <select v-model="pick[f.key]" :aria-label="f.label + ' 从已知事件选择'">
                          <option value="">从已知事件选择…</option>
                          <option v-for="o in availableOptions(f)" :key="o.value" :value="o.value">{{ o.label }}</option>
                        </select>
                        <button class="btn" type="button" @click="addOptionItem(f)" :disabled="!pick[f.key]">添加</button>
                      </div>
                      <div class="listedit__add-opt">
                        <input
                          v-model="custom[f.key]"
                          type="text"
                          placeholder="或手动输入事件名…"
                          :aria-label="f.label + ' 手动输入'"
                          autocomplete="off"
                          @keyup.enter="addCustomItem(f)"
                        >
                        <button class="btn btn--ghost" type="button" @click="addCustomItem(f)" :disabled="!custom[f.key] || !custom[f.key].trim()">添加自定义</button>
                      </div>
                    </div>
                    <button class="btn" v-else type="button" @click="addListItem(f.key)">添加一行</button>
                  </div>
                </div>
              </div>
            </div>
          </section>
          <div class="card cfg-empty" v-if="searching && !sections.length">
            <p class="empty">没有匹配「{{ query }}」的配置项。</p>
            <button class="btn btn--ghost" type="button" @click="query = ''">清空搜索，回到分组浏览</button>
          </div>
        </div>
      </div>
      <p class="page-foot">图形模式覆盖 settings 下的全部配置项，改动会按行合回 YAML，其余键和注释原样保留；复杂结构或想改别的请切「源码」。</p>
    </div>`,
};
