package template

const ConfigTemplate = `
version: 2
settings:
  # 反向 WS 设置
  ws_address: ["ws://<YOUR_WS_ADDRESS>:<YOUR_WS_PORT>"] # 下游框架的 WS 地址，支持多个 ["","",""]
  ws_token: ["","",""]                                  # 连接 wss 地址所需的 token，与 ws_address 按顺序一一对应；ws 无密钥请留空
  reconnect_times: 100                                  # 反向 ws 连接失败后的重试次数，希望一直重试可设置 9999
  heart_beat_interval: 5                                # 反向 ws 心跳间隔（秒），推荐 5-10
  launch_reconnect_times: 1                             # 启动时尝试反向 ws 连接的次数；反向 ws dial 已后移至 webui/HTTP 服务就绪之后执行，默认 1 次，可自行增大

  # 基础设置
  app_id: 12345                                         # 你的应用ID
  uin: 0                                                # 你的机器人 QQ 号，点击机器人资料卡查看
  use_uin: false                                        # false=用 appid 作为机器人 id；true=用机器人 QQ 号，需设置正确的 uin
  idmap_isolation: false                                # 数据库 key 加 UIN 前缀，隔离多个 Bot（多个 Bot 连同一数据库时开启）
  idmap_legacy_compat: false                            # 同时写入旧格式 key 兼容官方 Gensokyo（开启 idmap_isolation 时有效）
  token: "<YOUR_APP_TOKEN>"                             # 应用令牌；已不参与 API 鉴权（仅兼容旧版保留），程序用 appid+client_secret 自动获取动态 AccessToken，无需填写
  client_secret: "<YOUR_CLIENT_SECRET>"                 # 你的客户端密钥
  shard_count: 1                                        # 分片数量，默认 1
  shard_id: 0                                           # 当前分片 id，默认从 0 开始，详见 https://bot.q.qq.com/wiki/develop/api/gateway/reference.html
  shard_num: 1                                          # 接口调用超过频率限制时的分片数；gsk 会连接 n 个分片处理信息，n 为所配置的值，与 shard_count/shard_id 互不相干
  disable_ws: false                                    # 仅通过 QQ 官方 Webhook 收事件时设为 true，修改后需重启

  # 事件订阅
  text_intent:                                          # 按公域/私域选择 intent，错误的 intent 将连接失败
    # - "ReadyHandler"                                  # 连接成功
    # - "ErrorNotifyHandler"                            # 连接关闭
    # - "InteractionHandler"                            # 添加按钮互动回应、卡片按钮 data 回调事件
    # - "GroupATMessageEventHandler"                    # 群 at 信息
    # - "GroupMessageEventHandler"                      # 普通群消息（无需 @ 机器人）
    # - "C2CMessageEventHandler"                        # 群私聊
    - "FriendAddEventHandler"                           # 用户添加机器人（成为好友）
    - "FriendDelEventHandler"                           # 用户删除机器人（解除好友）
    # - "C2CMsgRejectHandler"                           # 用户拒绝（关闭）C2C 消息推送
    # - "C2CMsgReceiveHandler"                          # 用户开启（接收）C2C 消息推送
    # - "GroupMemberAddEventHandler"                    # 群成员新增（非文档化事件）
    # - "GroupMemberRemoveEventHandler"                 # 群成员移除（非文档化事件）
    # - "GroupJoinRequestEventHandler"                  # 入群申请事件（需群管理员身份）
    # - "GroupBotRecvScopeChangeHandler"                # 群机器人接收消息范围变更（旧 GroupMsgReject/ReceiveHandler 的后继事件）
    # - "GroupBotProactiveMsgChangeHandler"             # 群主动消息开关变更
    # - "GroupMemberRoleChangeHandler"                  # 群成员角色变更（member/admin/owner）
    # - "GroupBotPermissionChangeHandler"               # 机器人管理员权限变更

  # 转换类
  global_interaction_to_message: false                  # 是否将按钮和表态回调转化为消息，仅在设置了按钮回调中的 message 时有效
  global_group_msg_rre_to_message: false                # 是否将用户开关机器人资料页推送开关的事件转为文本信息发给应用端；false 时用 onebot v11 的 notice 类型上报
  global_group_msg_reject_message: "机器人主动消息被关闭"         # 开启 global_group_msg_rre_to_message 时自动订阅，无需手动添加 intent
  global_group_msg_receive_message: "机器人主动消息被开启"        # 同上，开启后自动订阅
  global_c2c_msg_switch_to_message: false               # 是否将用户（C2C）开关机器人资料页推送开关的事件转为文本信息；false 时用自定义 notice 类型上报
  global_c2c_msg_reject_message: "机器人C2C推送被关闭"          # 开启 global_c2c_msg_switch_to_message 时，C2C 主动信息被关闭将上报的信息
  global_c2c_msg_receive_message: "机器人C2C推送已开启"         # 开启 global_c2c_msg_switch_to_message 时，C2C 主动信息被开启将上报的信息

  hash_id: true                                         # 使用 hash 进行 idmaps 转换，可让 user_id 不是 123 开始的递增值
  op_userid_type: "vuin"                                # 下游 user_id/group_id 来源：vuin/raw/ruin，默认使用内部 vUIN
  msgid_ttl_seconds: 3600                               # msgid-map.db 中 message_id 映射保留时间（秒），默认 1 小时

  # Gensokyo 互联类
  server_dir: "<YOUR_SERVER_DIR>"                       # Lotus 地址：不带 http 头的域名或 ip，图床服务器需带端口号；发 base64 图需公网 ip 且开放对应端口
  port: "15630"                                         # Lotus 端口：idmaps 和图床对外开放的端口号；连接到另一个 gensokyo 时也是链接端口
  backup_port: "5200"                                   # lotus 为 true 时 port 不再是本地 webui 端口，用 backup_port 访问 webui
  lotus: false                                          # lotus 默认 false；为 true 时连接另一个 lotus 为 false 的 gensokyo，用其图床和 idmaps 服务（场景：同一机器人多服务器运行、内网发 base64 图）。发 base64 图需公网 server_dir 并开放端口；开启鉴权后从 gsk 需相同密码
  lotus_password: ""
  lotus_without_idmaps: false                           # lotus 只通过 url 传图和语音、不做 id 转换，idmaps 转换在本地当前 gsk 维护
  lotus_without_uploadpic: false                        # lotus 只转换 id，不进行图片上传
  lotus_grpc: false                                     # 实验特性：用 grpc 进行 lotus 连接，提高性能
  lotus_grpc_port: 50051                                # grpc 端口，连接与被连接需保持一致，并在防火墙放通

  # 增强配置项
  master_id: ["1","2"]                                  # 群场景尚未开放获取管理员列表能力，需手动从日志获取管理员 user_id 填入（适用插件有权限判断场景）
  record_sample_rate: 24000                             # 语音文件采样率，最高 48000，默认 24000，单位 Khz
  discover_unknown_events: false                        # 订阅所有未使用的 intent 位，用于探测 QQ API 未文档化的事件（如 GROUP_MEMBER_ADD），日志将输出未知事件类型
  suppress_disallowed_intents: false                    # 开启后仅屏蔽已在 text_intent 启用的高风险 intent 位，不自动注册 handler
  record_bit_rate: 24000                                # 语音文件比特率，默认 25000（代表 25 kbps），最高无限，请按带宽和实际发送码率调整
  card_nick: ""                                         # 默认为空；连接 mirai-overflow 时需设置为非空（机器人对用户的称谓，为空时插件获取，mirai 不支持）
  auto_bind: true                                       # 测试功能，后期会移除

  # 发图相关
  # oss_type 仅控制图片上传路径，语音上传不受此选项影响（仍走本机或 1~3 云 OSS）
  # 0=本机上传 1=腾讯云COS(t_cos_*) 2=百度云BOS 3=阿里云OSS 4=腾讯云COS自签(image_hosting.cos)
  # 5=Bilibili 6=QQ频道 7=QQ官方图床（素材管理 qqbot-media://，无需配置） 8=Ukaka 9=星野 10=Nature
  oss_type: 0                                           # 请完善后方具体配置；同时只能选择一个，避免多个图床同时启用导致错误
  image_sizelimit: 0                                    # 单位 kb，默认 0 不压缩；腾讯 api 要求图片 1500ms 内完成传输，图片发不出时请提升上行或设置此值
  image_limit: 100                                      # 每分钟上传的最大图片数量，可自行增加
  url_pic_transfer: false                               # 把图片 url（任意来源图链）变成你备案的白名单 url；需要较高上下行 + ssl + 自备案域名 + 设置白名单域名（暂时不需要）
  uploadpicv2_b64: true                                 # uploadpicv2 接口使用 base64 直接上传，https://www.yuque.com/km57bt/hlhnxg/ig2nk88fccykn6dm

  # 正向 WS 设置
  ws_server_path: "ws"                                  # 默认监听 0.0.0.0:port/ws_server_path；有安全需求可不放通 port 到公网，或设置 ws_server_token；监听 / 可改为 ""，监听不带 / 的地址请写 nil
  enable_ws_server: true                                # 是否启用正向 ws 服务器，监听 server_dir:port/ws_server_path
  ws_server_token: ""                                   # 正向 ws 的 token，不启动正向 ws 可忽略，建议设置强密码

  # SSL 配置类 和 白名单域名自动验证
  identify_file: true                                   # 自动生成域名校验文件：在 q.qq.com 配置信息 URL，server_dir 填入已备案域名并正确解析到机器人所在服务器 ip，机器人即可发送链接
  identify_appids: []                                   # 默认不需要设置；完成 SSL 配置 + server_dir 设为域名 + 备案 + ssl 全套后，若多个机器人（自己名下）需过域名校验可设置，格式为整数 appid 组成的数组
  crt: ""                                               # 证书路径：从域名服务商或云服务商申请签发 SSL 证书（qq 要求 SSL）
  key: ""                                               # 密钥路径（Apache 的 crt/key 文件），示例 "C:\\123.key"，反斜杠需双写成 \\
  webhook_path: "webhook"                               # webhook 监听的地址，默认 \webhook
  force_ssl: false                                      # port 设置为 443 时默认启用 ssl；true 可在其他 port 设置下强制启用 ssl
  http_port_after_ssl: "444"                            # 启动 SSL 之后备用 HTTP 服务器的端口号，默认 444

  # 日志类
  developer_log: false                                  # 开启开发者日志，默认关闭
  log_level: 1                                          # 0=debug 1=info 2=warning 3=error，默认 1
  save_logs: false                                      # 是否保存本地日志，与启动参数 run --local-logger=enable 等效
  log_suffix_per_mins: 0                                # 默认 0 不切分日志文件；设置 60 代表每 60 分钟存一个日志文件，日志文件太大打不开时可设置
  log_color_enabled: true                               # 控制台日志彩色高亮显示，默认 true
  log_max_age_days: 7                                   # 本地日志最大保留天数，默认 7
  log_max_size_mb: 24                                   # 单个日志文件大小上限（MB），默认 24
  log_keep_files: 12                                    # 本地旧日志文件最大保留个数，默认 12
  log_slow_event_threshold_ms: 500                      # 慢事件判定耗时阈值（毫秒），默认 500

  # webui 设置
  disable_webui: false                                  # 禁用 webui
  auto_open_webui: false                                # 启动时自动打开浏览器；仅在启动时生效，修改后需重启；需 webui 已启用（frp_port=0 且 disable_webui=false）
  server_user_name: ""                                  # 网页面板用户名，建议设置强密码
  server_user_password: ""                              # 网页面板密码，建议设置强密码

  # 数据库位置类
  custom_db_enabled: false                              # 是否启用自定义数据库位置（idmap 族：idmap.db/idmap-identity.db/idmap-msg.db，含历史 openid-map.db/msgid-map.db；消息台会话历史库 message_history.db），默认关闭；启用后启动时自动迁移并从该目录打开，目标不可达/两侧冲突时拒绝启动，绝不回退本地；变更需重启生效
  custom_db_path: ""                                    # 数据库目录，支持绝对路径/相对路径（相对工作目录）/UNC 网络挂载，如 "D:\\gsk-data" 或 "\\\\nas\\gsk"；不支持 smb:// 等协议 URL；网络文件系统（NFS/SMB/挂载盘）文件锁语义无官方保证，多进程并发访问同一目录会损坏数据，请单实例使用

  # 指令魔法类
  remove_prefix: false                                  # 是否忽略公域机器人指令前第一个 /
  remove_at: false                                      # 是否忽略公域机器人指令前第一个 [CQ:at,qq=机器人]（场景：公域机器人但插件未适配 at 开头）
  convert_other_at: false                               # 是否将消息中非机器人自身的 <@OpenID> 转成已有 idmap 映射；false 时保留原文，避免假 at 创建映射
  remove_bot_at_group: true                             # 群聊机器人不支持发 at，开启本开关会自动隐藏群机器人发出的 at
  add_at_group: false                                   # 自动在群聊指令前加上 at；某些机器人写法特别、必须有 at 才反应时打开，默认请关闭（群场景目前没有 at 概念，如需 at 请优化代码适配）

  white_prefix_mode: false                              # 公域过审用的指令白名单模式开关；审核严格时开启并设置白名单指令，以白名单开头的指令会被通过，反之被拦截
  v_white_prefix_mode: true                             # 虚拟二级指令（虚拟前缀）的白名单，默认开启，有二级指令帮助的效果
  white_prefixs: [""]                                   # 可设置多个；比如设置 机器人 测试，则只有信息以 机器人 测试 开头会响应；remove_prefix/remove_at 需为 true 时生效
  white_bypass: []                                      # 格式 [1,2,3]，白名单不生效的群或用户（私聊时）；用于设置自己的灰度沙箱群/私聊，避免开发测试时反复开关白名单，请勿用于生产环境
  white_enable: [true,true,true,true,true]              # 指令白名单生效范围，5 个分别对应群、群私聊以及保留占位；改成 false 对应范围就不生效指令白名单（使用场景：群全量、群私聊）
  white_bypass_reverse: false                           # 反转 white_bypass 的效果，可仅在 white_bypass 应用 white_prefix_mode；场景：不同用户群开放不同层次功能，便于运营和规化（测试/正式环境）
  no_white_response: ""                                 # 默认不兜底，强烈建议设置一个友善的兜底回复，告知审核机器人已无隐藏指令，如：你输入的指令不对哦，@机器人来获取可用指令

  black_prefix_mode: false                              # 公私域过审用的指令黑名单模式开关，过滤被审核打回的指令不响应，无需改机器人后端
  black_prefixs: [""]                                   # 可设置多个；比如设置 查询，则查询开头的信息均被拦截，防止审核失败
  alias: ["",""]                                        # 两两成对，指令替换："a","b","c","d" 代表将 a 开头替换为 b 开头，c 开头替换为 d 开头
  enters: ["",""]                                       # 自动 md 卡片点击直接触发，小众功能；满足条件：应用端支持双向 echo + 设置了 visual_prefixs 和 white_list
  enters_except: ["",""]                                # 自动 md 卡片点击直接触发的例外，对子按钮生效
  auto_withdraw: []                                     # 仅当应用端实现了双向 echo 可用；实现不难，可以去找对应开发者提需求
  auto_withdraw_time: 30                                # 自动撤回延时，单位秒
  visual_prefixs_bypass: []                             # 要绕过二级指令白名单的指令，比如需要用户回答自定义内容的指令

  visual_prefixs:                                       # 虚拟前缀，与 white_prefixs 配合使用；处理流程自动忽略该前缀，remove_prefix/remove_at 需为 true 时生效
    - prefix: ""                                        # 虚拟前缀开头。例：你有 3 个指令 帮助 测试 查询，将 prefix 设置为 工具类 后，可通过 工具类 帮助 触发机器人
      white_list: [""]                                  # 开关状态取决于 white_prefix_mode，为每一个二级指令头设计独立的白名单
      no_white_response: ""                             # 带有 * 代表不忽略掉，但是应用二级白名单的普通指令；如果 white_list=邀请机器人 就是邀请机器人按钮
    - prefix: ""
      white_list: [""]
      no_white_response: ""
    - prefix: ""
      white_list: [""]
      no_white_response: ""

  # 开发增强类
  develop_access_token_dir: ""                          # 开发者测试环境 access_token 自定义获取地址，默认留空，请留空忽略
  develop_bot_id: "1234"                                # 开发者环境需自行获取 botid 填入，用户请不要设置这两行（开发者调试用）
  sandbox_mode: false                                   # 默认 false；如果只希望沙箱环境使用，请改为 true
  dev_message_id: false                                 # 在沙盒和测试环境使用无限制 msg_id，仅沙盒有效；正式环境请关闭，内测结束后 tx 侧未来会移除
  send_error: true                                      # 将报错用文本发出，避免机器人被审核报无响应
  save_error: false                                     # 将错误保存在 log 文件夹，方便开发者定位发送错误
  downtime_message: "我正在维护中~请不要担心,维护结束就回来~维护时间:(1小时)"
  memory_msgid: false                                   # 单日信息量超过 100 万时需高性能 SSD 或开启此选项；部分依赖 msgid 的功能可能受影响（如 delete_msg）
  threads_ret_msg: false                                # 异步并发发送回执信息，仅 ws 可用
  no_ret_msg: false                                     # 信息量达到 1000 万/天且业务不需要获取回调信息时，直接屏蔽可提升 50% 收发性能；需应用端适配!!!

  # 增长营销类（推荐 gensokyo-broadcast 项目）
  self_introduce: ["",""]                               # 自我介绍，可设置多个随机发送；不为空时机器人被邀入群会发送自定义自我介绍，需手动添加新 text_intent："GroupAddRobotEventHandler"、"GroupDelRobotEventHandler"

  # API 修改
  get_g_list_delay: 500                                 # get_group_list 逐群拉取间隔（毫秒）
  forward_msg_limit: 3                                  # 发送折叠转发信息时的最大限制条数；若要发转发信息请设置 lazy_message_id 为 true
  custom_bot_name: "Gensokyo全域机器人"                      # 自定义 api 返回的机器人名字，会在 api 调用中返回，默认 Gensokyo全域机器人
  transform_api_ids: true                               # 对 get_group_member_list/get_group_member_info/get_group_list 生效，是否在其中返回转换后的值（默认转换；不转换请自行处理插件逻辑，比如调用 gsk 的 http api 转换）
  auto_put_interaction: false                           # 自动回应按钮回调的 /interactions/{interaction_id}；本 api 需要邮件申请，详细方法参考群公告：196173384
  put_interaction_delay: 0                              # 单位毫秒，表示回应已收到回调类型按钮的毫秒数，会按用户进行区分，非全局 delay
  put_interaction_except: []                            # 自动回复按钮的例外：当你想要自己用 api 回复、回复特殊状态时，将指令前缀填入（根据按钮的 data 字段判断）

  # Onebot 修改
  twoway_echo: false                                    # 是否采用双向 echo，根据机器人选择：獭獭\早苗 true、红色问答\椛椛 或者其他请使用 false
  array: false                                          # 连接 trss 云崽请开启 array，是否以 segment 形式上报信息
  native_ob11: false                                    # 如果机器人收到事件报错，请开启此选项增加兼容性
  disable_error_chan: false                             # 禁用 ws 断开时候将信息放入补发频道；信息非常多时可能冲垮应用端，可设置本选项为 true
  string_ob11: false                                    # api 不再返回转换后的 int 类型，而是直接转换，需应用端适配
  string_action: false                                  # 开启后将兼容 action 调用中使用 string 形式的 user_id 和 group_id
  cq_parse_mode: legacy                                 # CQ 码解析器模式：legacy（默认，旧正则管道，行为零变化）/shadow（新旧解析器并行，差异仅日志上报，行为仍走 legacy）/new（统一解析器 cqparse：修 C1 贪婪 JSON/C3 批量 user_ids/M1 私聊动作拦截等，支持 [CQ:group_info]）；建议先 shadow 观察日志无 diff 再切 new，可随时改回 legacy 回滚

  # URL 相关
  visible_ip: false                                     # 转换 url 时，如果 server_dir 是 ip，true 将以 ip 形式发出 url；默认隐藏 url，将 server_dir 配置为自己域名可以转换 url
  url_to_qrimage: false                                 # 将信息中的 url 转换为二维码单独作为图片发出；需要同时设置 SSL 配置类中 transfer_url 为 true，visible_ip 也需要为 true
  qr_size: 200                                          # 二维码尺寸，单位像素
  transfer_url: true                                    # 默认开启；关闭后自理 url 发送。配置 server_dir 为你的域名、配置 crt 和 key 后，将域名/url 和 /image 在 q.qq.com 后台通过校验，自动使用 302 跳转处理机器人发出的所有域名

  # 框架修改
  title: "Gensokyo-NewQQ - Te-River"                    # 程序的标题；多个机器人可根据标题区分
  frp_port: "0"                                         # 不使用请保持为 0；frp 的端口，frp 有内外端口，请在 frp 软件设置 gensokyo 的 port，并将 frp 显示的对外端口填入这里
  union_webhook: ""                                     # 罚壳模式，将 webhook 流量转发给另一个 gensokyo 一起运行
  union_id: false                                       # 启用罚壳 id，将传入的罚壳 id 作为主 id 使用

  # MD 相关
  custom_template_id: ""                                # 自动转换图文信息到 md 所需要的 id，*需要应用端支持双方向 echo
  keyboard_id: ""                                       # 自动转换图文信息到 md 所需要的按钮 id，*需要应用端支持双方向 echo
  native_md: false                                      # 自动转换图文信息到 md，使用原生 markdown 能力
  enters_as_block: false                                # 自动转换图文信息到 md，\r \r\n \n 替换为空格
  force_verify_image_resource: false                    # 发送 markdown 消息时官方校验图片转存结果，转存失败将返回错误（40034004）且消息不发送；仅需要确保图片必然可显示时开启

  # 发送行为修改
  lazy_message_id: false                                # false=message_id 条条准确对应；true=message_id 按时间范围随机对应（适合主动推送 bot），前提是有足够多的活跃信息刷新 id 池
  ramdom_seq: false                                     # 多开 gensokyo 时遇到群信息只能发出一条，请开启每个 gsk 的此项（建议使用一个 gsk 连接多个应用）
  bot_forum_title: "机器人帖子"                              # 机器人发帖子回复默认标题
  a_msg_retry_as_p_msg_count: 30                        # 主动信息发送失败时自动转为后续被动信息发送，需开启 lazy_message_id；该配置项为所有群的主动转被动消息队列最大长度，建议 30-100，无上限
  send_delay: 300                                       # 单位毫秒，默认 300ms，可以视情况减少到 100 或 50
  enable_change_word: false                             # 敏感词替换系统，具有 IN 和 OUT 两个文本维度，会在运行目录下释放 txt 文件，一行一个，格式为 aaa####bbb：将 aaa 替换为 bbb；输入替换是对用户输入进行替换，输出则是替换机器人发出的文本信息
  default_change_word: "*"                              # 默认替换词（开启 enable_change_word 时使用）

  # 错误临时修复类
  fix_11300: false                                      # 修复 11300 报错，需要在 develop_bot_id 填入自己机器人的 appid；11300 原因暂时未知，临时修复方案
  http_only_bot: false                                  # 这个配置项会自动配置，请不要修改，保持 false
  do_not_replace_appid: false                           # 群内机器人有发送用户头像 url 的需求时设为 true（用户头像 url 包含 appid，false 时会出错）

  # 内置指令类
  bind_prefix: "/bind"                                  # 需在增强配置项设置 master_id 后可触发
  me_prefix: "/me"                                      # 需在增强配置项设置 master_id 后可触发
  status_prefix: "/gskstatus"                           # 运行状态查询指令；设为 ""、/disabled 或 /disabled... 可禁用
  broadcast_prefix: "/gskbroadcast"                     # 广播指令；设为 ""、/disabled 或 /disabled... 可禁用
  unlock_prefix: "/unlock"                              # 保留兼容，该功能已随频道剔除失效
  link_prefix: "/link"                                  # 友情链接配置，配置 custom_template_id 后可用（https://www.yuque.com/km57bt/hlhnxg/tzbr84y59dbz6pib）
  auto_link: false                                      # 友情链接最高礼仪：机器人被添加到群内时发送友情链接
  music_prefix: "点歌"                                    # [CQ:music,type=qq,id=123] 在消息文本组合 qq 音乐歌曲 id，可以发送点歌；这是歌曲按钮第二个按钮的填充内容，应为你的机器人点歌插件的指令
  link_bots: ["",""]                                    # 发送友情链接时下方按钮携带的机器人，格式 "appid-qq-name" 或 "http://xxx.com-文字"；链接中的 - 号自行用 %2D 替换，如 cgi-bin 替换为 cgi%2Dbin
  link_text: ""                                         # 友情链接文本，不可为空!
  link_pic: ""                                          # 友情链接图片，可为空；需 url 图片，可带端口，不填可能会有显示错误
  link_lines: 2                                         # 内置的 /link 指令按钮列数（默认一行 2 个按钮）
  link_num: 6                                           # 在 link_bots 中随机选 n 个 bot 上友情链接，避免用户选择困难，少即是多

  # HTTP API 配置-正向 http
  http_address: ""                                      # http 监听地址，与 websocket 独立，示例 0.0.0.0:5700，为空代表不开启
  http_access_token: ""                                 # http 访问令牌
  http_version: 11                                      # 暂时只支持 11
  http_timeout: 5                                       # 反向 HTTP 超时时间（秒），<5 时将被忽略

  # HTTP API 配置-反向 http
  post_url: [""]                                        # 反向 HTTP POST 地址列表，为空代表不开启，示例 http://192.168.0.100:5789
  post_secret: [""]                                     # 密钥
  post_max_retries: [3]                                 # 最大重试，0 时禁用
  post_retries_interval: [1500]                         # 重试时间（毫秒），0 时立即

  # 腾讯云配置
  t_cos_bucket_name: ""                                 # 存储桶名称
  t_cos_region: ""                                      # 存储桶所属地域（在控制台复制填入），查看 https://console.cloud.tencent.com/cos5/bucket，地域详情 https://cloud.tencent.com/document/product/436/6224
  t_cos_secret_id: ""                                   # 用户的 SecretId，建议使用子账号密钥，授权遵循最小权限指引以降低风险；子账号密钥获取参考 https://cloud.tencent.com/document/product/598/37140
  t_cos_secret_key: ""                                  # 用户的 SecretKey，请在腾讯云搜索 api密钥管理 生成并填写，妥善保存避免泄露
  t_audit: false                                        # 是否审核内容，请先到控制台开启

  cos:                                                  # 腾讯云 COS 自签（oss_type=4，需配置 secret_id/secret_key）
    secret_id: ""                                       # 腾讯云 API SecretId
    secret_key: ""                                      # 腾讯云 API SecretKey
    region: "ap-guangzhou"                              # 存储桶地域
    bucket: ""                                          # 存储桶名称
    domain: ""                                          # 自定义域名（留空使用 COS 默认域名）

  # 百度云配置
  b_bos_bucket_name: ""                                 # 百度智能云-BOS 控制台-Bucket 列表-需要选择的存储桶-域名发布信息-完整官方域名-填入，形如 hellow.gz.bcebos.com
  b_bce_ak: ""                                          # 百度 BCE 的 AK 获取方法 https://cloud.baidu.com/doc/BOS/s/Tjwvyrw7a
  b_bce_sk: ""                                          # 百度 BCE 的 SK
  b_audit: 0                                            # 0 不审核仅使用 oss，1 使用 oss+审核，2 不使用 oss 仅审核

  # 阿里云配置
  a_oss_endpoint: ""                                    # 形如 https://oss-cn-hangzhou.aliyuncs.com，这里获取 https://oss.console.aliyun.com/bucket/oss-cn-shenzhen/sanaee/overview
  a_oss_bucket_name: ""                                 # 要使用的桶名称，上方 EndPoint 不包含这个名称，如果有请填在这里
  a_oss_access_key_id: ""                               # 阿里云控制台-最右上角点击自己头像-AccessKey 管理-然后管理和生成
  a_oss_access_key_secret: ""
  a_audit: false                                        # 是否审核图片，请先开通阿里云内容安全（需企业认证），具体操作参见 https://help.aliyun.com/document_detail/69806.html

  bilibili:                                             # B 站图床（oss_type=5，需配置 Cookie）
    csrf_token: ""                                      # B 站 bili_jct
    sessdata: ""                                        # B 站 SESSDATA
    bucket: "openplatform"
  qq_channel:                                           # QQ 频道图床（oss_type=6，需 channel_id+token）
    channel_id: ""
    token: ""                                           # Authorization 值，如 "QQBot xxx.yyy"
  ukaka:                                                # Ukaka 免费图床（oss_type=8，❌2026-11-07 实测失效：签名服务器不再返回上传 token）
  xingye:                                               # 星野免费图床（oss_type=9，❌2026-11-07 实测失效：预签名与 OSS 不匹配 403）
  nature:                                               # Nature 腾讯 COS 直传（oss_type=10，密钥内置，开箱即用）

`
const Logo = `
'                                                                                                           
'    ,hakurei,                                                         ka                                   
'   ho"'     iki                                                       gu                                   
'  ra'                                                                 ya                                   
'  is                ,kochiya,   52|,sanae,    ,Remilia,   ,Scarlet,   fl   and  yu        ya   ,Flandre,   
'  an       Reimu   Dai_____sei  yas     'ka  Rei    sen  Ten     shi  re  sca    yu      ku'  ta"     "ko  
'  Jun         ko   8PP""""""""  na       yu    "Mirai,   sa       ig  Koishi       ko   mo'   ta       ga  
'   you.     rei    sui     ,aa  ko       hi  Ina    baI  'ran   you   ka  rlet      komei'    "ra,   ,sa"  
'     "Marisa"       'LunaRyu'   ji       na   "Sakuya"'    "Cirno"'   bu     sen     yu''       'Satori    
'                                                                                    ka'                    
'                                                                                   ri'                                        
`
