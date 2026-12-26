//! 头像 / 已读 / 分享链接 / 互动 / 群消息撤回 / 入群审批 / 黑名单 / 合并转发 / 直接发送 /
//! 快速操作 action。
//!
//! # 覆盖范围
//!
//! | action | Go 对应 | 上游端点 | 结果 |
//! |--------|---------|----------|------|
//! | `get_avatar` | `handlers/get_avatar.go` | 无（`q.qlogo.cn` URL 模板） | 本地拼 URL：`{"message": url, "user_id": …}` |
//! | `get_user_info` | 无（官方 2026-11-16 新增端点） | `GET /v2/users/{openid}/info` | `{"user_id": …, "username": …, "allow_proactive_msg": …, "avatar": …}` |
//! | `mark_msg_as_read` | `handlers/mark_msg_as_read.go` | 无（官方无已读上报接口） | 本地空实现：`retcode = 0` + 顶层 `msg` / `wording` 空串 |
//! | `.handle_quick_operation` | `handlers/handle_quick_operation.go` | 无（复用发送链） | deferred 计划（`send_group_msg` / `send_private_msg`） |
//! | `.handle_quick_operation_async` | `handlers/handle_quick_operation_async.go` | 同上 | 同上 |
//! | `get_robot_share_link` | `handlers/get_robot_share_link.go` | `POST /v2/generate_url_link` | 先推 `share_link_generated` notice，回执字面量 `{}` |
//! | `put_interaction` | `handlers/put_interaction.go` | `PUT /interactions/{interaction_id}` | `data = ""` |
//! | `delete_group_msg` | `handlers/delete_group_msg.go` | `DELETE /v2/groups/{gid}/messages/{mid}` | `data = null` |
//! | `set_group_add_request` | `handlers/set_group_add_request.go` | `POST /v2/groups/{gid}/approval_join_request/{member}` | `data = null` |
//! | `get_group_member_blacklist` | `handlers/get_group_member_blacklist.go` | `GET /v2/groups/{gid}/member_blacklist` | 黑名单分页 |
//! | `set_group_member_blacklist` | `handlers/set_group_member_blacklist.go` | `POST /v2/groups/{gid}/member_blacklist` | `{"fail_openids": […]}` |
//! | `send_group_forward_msg` | `handlers/send_group_forward_msg.go` | 无（官方无折叠转发端点，逐条重发） | deferred 多计划（`forward`，runtime 逐条循环发送） |
//! | `send_group_msg_raw` | `handlers/send_group_msg_raw.go` | 发送链（`send_group_msg` 同端点） | deferred 计划（`params.message_id` → 被动回复） |
//! | `send_private_msg_sse` | `handlers/send_private_msg_sse.go` | `POST /v2/users/{openid}/messages`（SSE 与普通 C2C 同端点） | deferred 计划（`message_sse`） |
//! | `send_private_msg_wakeup` | `handlers/send_private_msg_wakeup.go` | 同 C2C 端点（`is_wakeup=true`） | deferred 计划（`wakeup` 标记） |
//! | `send_private_forward_msg` | 无（go-cqhttp 扩展名） | 无（群侧同款逐条重发，端点是 C2C 消息） | deferred 多计划（`forward`） |
//! | `get_group_honor_info` | 无（go-cqhttp 扩展名） | 无 | `1500` |
//! | `set_group_anonymous_ban` | 无（go-cqhttp 扩展名） | 无 | `1500` |
//!
//! # 本地可判定的三项
//!
//! - **`get_avatar`**：Go 用 `https://q.qlogo.cn/qqapp/{app_id}/{openid}/640` 拼头像地址，不触达
//!   上游。这里同样取配置 `app_id` + 反查出的 `user_openid` 拼 URL；响应的键集与 Go
//!   `AvatarData` 逐字段一致（`message` / `user_id`），**URL 只放 `message`**。
//!   Go 在 `idmap_pro` 下用「群 + 成员」二维反查，本 crate 只有一维虚拟号反查——32 位 OpenID
//!   直通，两者结果一致；虚拟号场景下以 `user_openid` 映射为准。
//! - **`mark_msg_as_read`**：官方没有已读上报端点，Go 回 `retcode = 0` + `status = ok` + 顶层
//!   `msg` / `wording` 空串（`MarkThisMessageAsReadAPIResponse`，没有 omitempty）。这里照抄
//!   字段与键名，不触达上游。**唯一的差异**：Go 的 `data` 是 `gjson.Result` 零值，`json.Marshal`
//!   会把它展开成第三方结构体转储（`{"Type":0,"Raw":"",…}`）；那是实现泄漏而不是契约，这里
//!   按语义回 `data = null`。
//! - **`.handle_quick_operation` / `.handle_quick_operation_async`**：Go 的
//!   `CreateSendGroupMsgAction` 只做一件事——按 `context.message_type` 把 `operation.reply`
//!   转成一次 `send_group_msg` / `send_private_msg`。本 crate 复用 [`crate::handler`] 的 deferred
//!   计划（[`crate::send::plan_send_group_msg`] / [`crate::send::plan_send_private_msg`]），
//!   响应形状与同步发送 action 一致，真正的发送仍由 runtime 接管。
//!
//! # 仍然回 1500 的项
//!
//! 官方根本没有对应端点的两项（群荣誉、匿名成员禁言）：按 [`crate::unsupported`] 的标准回
//! `1500` + 说明；参数仍照 Go 的 `callapi.ParamsContent` 校验，缺失或类型不对回 `1400`。
//! 合并转发 / 原始直发 / SSE / `IsWakeup` 四条发送路径已接入 deferred 发送链
//! （规划在 [`crate::send`]，执行在 runtime 的 `deferred` 模块）。
//!
//! # 分享链接
//!
//! `get_robot_share_link` 与 Go 同标准：handler 产出 `share_link_generated` notice 载荷
//! （`self_id` 取配置 `app_id`），分发器把它发到事件总线、再把回执换成字面量 `{}`
//! （无 `retcode` / `echo`，`handlers/get_robot_share_link.go:36`）。载荷经 `data` 交接的
//! 原因见 [`GetRobotShareLinkHandler`] 的 `execute`。上游没给 url 时按 Go 的 err 分支早退：
//! `1500` 失败、不产 notice（判定在 `gensokyo-qq` 的 `generate_url_link`，与 Go 同层）。
//!
//! # 刻意的差异（相对 Go）
//!
//! - **`.handle_quick_operation` 的未知 `message_type`**：Go 返回空串（客户端收不到任何回执），
//!   这里回 `1400` + 说明，便于定位客户端的事件字段错误。
//! - **合并转发**：Go 只取 node `content` 解析后的正文，媒体在「解析 → 拼回文本」的往返中
//!   丢弃；这里保留 node 的完整出站计划（媒体走同一条 deferred 发送链），单条 node 组合非法
//!   （如 markdown 与图片同条）只让该条进失败清单，不回滚已发送的条——失败清单按**原 node
//!   序号**上报（坏 / 空 node 被跳过后计划下标≠node 位置），段解析失败的 node 也计入回执，
//!   不静默消失。节点署名（`uin` / `name`）与节点内 `[CQ:keyboard]` 与 Go 同标准保留，
//!   细节见 [`crate::send`] 模块文档。
//! - **合并转发的空 `messages` 数组**：Go 循环零轮后照发**整体成功回执**（`retcode = 0`、
//!   一条未发）；这里在规划层直接 `1400` 拒绝——**刻意收紧**，retcode 对客户端可见，
//!   空转发几乎必为客户端 bug，要暴露而不是假装成功。
//! - **`put_interaction`**：Go 从 `echo`（字符串）取 interaction_id、从顶层 `post_type` 取结果码；
//!   `ActionRequest` 现在也有顶层 `post_type`，结果码按 `params.code` → 顶层 `post_type`
//!   → `params.post_type`（旧写法）取值；interaction_id 仍先看 `params.interaction_id`，
//!   缺省回退 `echo`。
//! - **黑名单 / 审批的 ID 反查**：Go 逐个反查、失败跳过该条；这里任一反查失败整体回 `1400`，
//!   与 [`crate::group_admin`] 的 `set_group_kick` 同标准——`add` 少一个成员比多一个更安全。

use std::sync::Arc;

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};

use gensokyo_core::{Error, Ob11Id, Result};
use gensokyo_protocol::action::{ActionRequest, ActionResponse};
use gensokyo_protocol::{Handler, HandlerFuture};
use gensokyo_qq::dto::{
    ApprovalJoinRequest, GenerateUrlLinkRequest, MemberBlacklistList, MemberBlacklistRequest,
};

use crate::group_admin::collect_user_ids;
use crate::handler::{deferred_data_of, respond_to_params};
use crate::messages::resolve_message_id;
use crate::params;
use crate::qqapi::{ActionContext, RetractRequest};
use crate::rfc3339;
use crate::send::{
    SendRequest, plan_send_group_forward_msg, plan_send_group_msg, plan_send_group_msg_raw,
    plan_send_private_forward_msg, plan_send_private_msg, plan_send_private_msg_sse,
    plan_send_private_msg_wakeup,
};
use crate::unsupported::{checked_unsupported, required_add_del_op, required_object};
use crate::util::{
    ResolvedId, bad_request, ob11_id, ok_data, params_object, params_or_empty, resolve_group,
    resolve_identity_text, resolve_member, respond,
};
/// `get_group_honor_info` 的说明。
const GET_GROUP_HONOR_INFO: &str = "get_group_honor_info: QQ 官方未提供群荣誉信息接口";
/// `set_group_anonymous_ban` 的说明。
const SET_GROUP_ANONYMOUS_BAN: &str = "set_group_anonymous_ban: QQ 官方未提供匿名成员禁言接口";

/// `get_avatar` 的响应数据（逐字段对齐 Go `AvatarData`：URL 放在 `message` 里）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AvatarData {
    /// 头像地址（Go 把 URL 放在 `message` 字段里）。
    pub message: String,
    /// 请求里的用户 ID：**恒 JSON 数字**——Go `get_avatar.go:15-18,68-73` 把它写成
    /// `int64`，值来自 `strconv.ParseInt(userIDStr, 10, 64)` 且忽略 err（32 位 OpenID
    /// 解析失败落 `0`）；不跟 `string_ob11` 分叉（审计 D-i）。
    pub user_id: i64,
}

/// Go `strconv.ParseInt(s, 10, 64)` 的回执形态：解析失败给 `0`（`get_avatar.go:68-73`
/// 取 `userid64` 时忽略 err）。
fn go_int64_id(text: &str) -> i64 {
    text.parse::<i64>().unwrap_or(0)
}

/// Go `resolveDeleteGroupMessageID`（`delete_group_msg.go:131-158`）：非正数字与含非数字
/// 字符的 ID **原样透传**（插件拿到的就是真实消息 ID），只有正整数才按虚拟号反查。
fn resolve_delete_message_id(context: &ActionContext, text: &str) -> Result<String> {
    let trimmed = text.trim();
    if let Ok(value) = trimmed.parse::<i64>()
        && value <= 0
    {
        return Ok(trimmed.to_owned());
    }
    if !trimmed.bytes().all(|b| b.is_ascii_digit()) {
        return Ok(trimmed.to_owned());
    }
    resolve_message_id(context, trimmed)
}

/// Go `actionIDString`（`delete_group_msg.go:160-169`）：nil → 空串、字符串 trim、其余
/// `fmt.Sprint` 后 trim（JSON 数字经 float64 解码再 Sprint，整数形态即十进制文本）。
fn go_action_id_text(value: Option<&Value>) -> String {
    match value {
        None | Some(Value::Null) => String::new(),
        Some(Value::String(text)) => text.trim().to_owned(),
        Some(other) => other.to_string().trim().to_owned(),
    }
}

/// Go `isNonPositiveNumericID`（`delete_group_msg.go:176-179`）叠加判空：空串与非正数字
/// 都算「没给 ID」（解析不动的数字串按 Go 语义是「给了一个真实 ID」，不算空）。
fn is_absent_or_non_positive(text: &str) -> bool {
    text.is_empty() || text.parse::<i64>().is_ok_and(|value| value <= 0)
}

/// `message` 必填：消息体可以是字符串 / 数组 / 对象，只拒绝缺失与 `null`。
fn required_message(object: &Map<String, Value>) -> Result<()> {
    match object.get("message") {
        None | Some(Value::Null) => Err(Error::Protocol("缺少 message".to_owned())),
        Some(_) => Ok(()),
    }
}

/// `messages` 必须是非空的 node 列表（合并转发）。
fn required_nodes(object: &Map<String, Value>) -> Result<()> {
    match object.get("messages") {
        Some(Value::Array(items)) if !items.is_empty() => Ok(()),
        Some(Value::Array(_)) => Err(Error::Protocol("messages 不能是空数组".to_owned())),
        None | Some(Value::Null) => Err(Error::Protocol("缺少 messages".to_owned())),
        Some(_) => Err(Error::Protocol("messages 必须是数组".to_owned())),
    }
}

/// `group_id` 与 `user_id` 至少给一个（`send_group_msg_raw` 的群 / 私聊二选一）。
fn either_group_or_user(object: &Map<String, Value>) -> Result<()> {
    if params::id_text(object, "group_id")?.is_none()
        && params::id_text(object, "user_id")?.is_none()
    {
        return Err(Error::Protocol(
            "group_id 与 user_id 至少要有一个".to_owned(),
        ));
    }
    Ok(())
}

/// 群黑名单默认单页条数（官方单页上限）。
const DEFAULT_BLACKLIST_PAGE: u32 = 100;

/// 互动事件的 ID：`params.interaction_id` 优先，缺省回退 `echo`（Go 只读 echo）。
fn interaction_id(request: &ActionRequest<Value>, object: &Map<String, Value>) -> Result<String> {
    if let Some(id) = params::optional_text(object, "interaction_id")? {
        return Ok(id);
    }
    match request.echo.as_ref() {
        Some(Value::String(id)) if !id.is_empty() => Ok(id.clone()),
        Some(Value::Number(id)) => Ok(id.to_string()),
        _ => Err(Error::Protocol(
            "put_interaction 需要 interaction_id（params.interaction_id 或 echo）".to_owned(),
        )),
    }
}

/// 互动结果码：`params.code` → 顶层 `post_type`（Go 的唯一来源）→ `params.post_type`（旧写法）。
///
/// Go 读 `callapi.ActionMessage.PostType`（**字符串** `"0"`~`"5"`，
/// `handlers/put_interaction.go:62-78`）；插件也可能按数字发 `{"post_type": 0}`，两种形态都
/// 接受。缺失 / 越界一律 `1400`——Go 的 `switch` 没有默认分支，不会静默当 0。
fn interaction_code(request: &ActionRequest<Value>, object: &Map<String, Value>) -> Result<u32> {
    if let Some(code) = params::optional_u32(object, "code")? {
        return match code {
            0..=5 => Ok(code),
            _ => Err(Error::Protocol(format!("code 只支持 0~5: {code}"))),
        };
    }
    if let Some(value) = request
        .post_type
        .as_ref()
        .or_else(|| object.get("post_type"))
    {
        return post_type_code(value);
    }
    Err(Error::Protocol(
        "put_interaction 需要结果码：params.code 或顶层 post_type（0~5）".to_owned(),
    ))
}

/// `post_type` 值 → 结果码：JSON 数字与十进制字符串都接受（Go 侧是字符串）。
fn post_type_code(value: &Value) -> Result<u32> {
    let parsed = match value {
        Value::Number(number) => number.as_u64().and_then(|code| u32::try_from(code).ok()),
        Value::String(text) => text.trim().parse::<u32>().ok(),
        _ => None,
    };
    match parsed {
        Some(code) if code <= 5 => Ok(code),
        _ => Err(Error::Protocol(format!(
            "无效的 post_type: {value}（只支持 0~5）"
        ))),
    }
}

/// `send_group_forward_msg`：`group_id` + 非空 `messages`。
fn validate_send_group_forward_msg(object: &Map<String, Value>) -> Result<()> {
    params::required_id(object, "group_id")?;
    required_nodes(object)
}

/// `send_private_forward_msg`：`user_id` + 非空 `messages`。
fn validate_send_private_forward_msg(object: &Map<String, Value>) -> Result<()> {
    params::required_id(object, "user_id")?;
    required_nodes(object)
}

/// `send_group_msg_raw`：`message` 必填 + `group_id` / `user_id` 二选一。
fn validate_send_group_msg_raw(object: &Map<String, Value>) -> Result<()> {
    required_message(object)?;
    either_group_or_user(object)
}

/// `send_private_msg_sse` / `send_private_msg_wakeup`：`user_id` + `message` 必填。
fn validate_private_send(object: &Map<String, Value>) -> Result<()> {
    params::required_id(object, "user_id")?;
    required_message(object)
}

/// `get_group_honor_info`：`group_id` 必填。
fn validate_get_group_honor_info(object: &Map<String, Value>) -> Result<()> {
    params::required_id(object, "group_id")?;
    params::optional_text(object, "type")?;
    Ok(())
}

/// `set_group_anonymous_ban`：`group_id` 必填 + `anonymous` / `flag` 至少一个。
fn validate_set_group_anonymous_ban(object: &Map<String, Value>) -> Result<()> {
    params::required_id(object, "group_id")?;
    let anonymous = object.get("anonymous");
    if let Some(value) = anonymous
        && !value.is_object()
    {
        return Err(Error::Protocol("anonymous 必须是 JSON 对象".to_owned()));
    }
    let flag = params::optional_text(object, "flag")?;
    if anonymous.is_none() && flag.is_none() {
        return Err(Error::Protocol("anonymous 与 flag 至少要有一个".to_owned()));
    }
    params::optional_i64(object, "duration")?;
    Ok(())
}

/// 一次发送的规划函数（[`plan_send_group_msg`] / [`plan_send_private_msg`]）。
type Planner = fn(&Value) -> Result<SendRequest>;

/// 从 `context` / `operation` 还原一次发送（对齐 Go `CreateSendGroupMsgAction`）。
///
/// 返回构造好的发送 `params` 与对应的规划函数：`message_type = group` → 群聊，
/// `private` → 私聊；其余取值按参数错误处理（Go 返回空串，客户端收不到回执）。
fn quick_operation_params(object: &Map<String, Value>) -> Result<(Value, Planner)> {
    let context = required_object(object, "context")?;
    let operation = required_object(object, "operation")?;
    let message_type = params::optional_text(context, "message_type")?
        .ok_or_else(|| Error::Protocol("缺少 context.message_type".to_owned()))?;
    let reply = params::optional_text(operation, "reply")?
        .ok_or_else(|| Error::Protocol("缺少 operation.reply".to_owned()))?;
    match message_type.as_str() {
        "group" => {
            let group_id = params::required_id(context, "group_id")?;
            Ok((
                json!({"group_id": group_id, "message": reply}),
                plan_send_group_msg,
            ))
        }
        "private" => {
            let user_id = params::required_id(context, "user_id")?;
            Ok((
                json!({"user_id": user_id, "message": reply}),
                plan_send_private_msg,
            ))
        }
        other => Err(Error::Protocol(format!(
            "context.message_type 只支持 group / private: {other}"
        ))),
    }
}

/// `.handle_quick_operation` / `.handle_quick_operation_async` 的公共流程。
fn quick_operation(request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
    let object = match params_or_empty(request) {
        Ok(object) => object,
        Err(err) => return Ok(bad_request(request, &err)),
    };
    let (params, planner) = match quick_operation_params(&object) {
        Ok(planned) => planned,
        Err(err) => return Ok(bad_request(request, &err)),
    };
    respond_to_params(request, &params, planner)
}

/// `get_avatar`：本地拼 `q.qlogo.cn` 头像地址。
#[derive(Debug, Clone)]
pub struct GetAvatarHandler {
    context: Arc<ActionContext>,
}

impl GetAvatarHandler {
    /// 构造：需要 `ActionContext`（配置 `app_id` + idmap 反查）。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = match params_object(request) {
            Ok(object) => object,
            Err(err) => return Ok(bad_request(request, &err)),
        };
        let requested = match params::required_id(object, "user_id") {
            Ok(user_id) => user_id,
            Err(err) => return Ok(bad_request(request, &err)),
        };
        let resolved =
            match resolve_identity_text(&self.context, "user_id", &requested, "user_openid") {
                Ok(resolved) => resolved,
                Err(err) => return Ok(bad_request(request, &err)),
            };
        let app_id = self.context.config().snapshot().get_app_id();
        let url = format!("https://q.qlogo.cn/qqapp/{app_id}/{}/640", resolved.openid);
        let data = AvatarData {
            message: url,
            user_id: go_int64_id(&requested),
        };
        ok_data(request, &data)
    }
}

impl Handler for GetAvatarHandler {
    fn name(&self) -> &'static str {
        "get_avatar"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `get_user_info` 的响应数据（`user_id` 回显请求值，其余三个字段照抄上游）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct UserInfoData {
    /// 请求里的用户 ID：**恒 JSON 字符串原样回显**——Go `get_user_info.go:19,55` 的
    /// `UserID string` 装的是 `params.user_id` 统一转成后的文本（数字入参经
    /// `ParamsContent.UnmarshalJSON` 变十进制字符串），不跟 `string_ob11` 分叉（审计 D-i）。
    pub user_id: String,
    /// 用户昵称。
    pub username: String,
    /// 是否允许机器人主动发消息。
    pub allow_proactive_msg: bool,
    /// 头像直链。
    pub avatar: String,
}

/// `get_user_info`：按虚拟号 / openid 查 QQ 用户资料（官方 2026-11-16 新增端点）。
#[derive(Debug, Clone)]
pub struct GetUserInfoHandler {
    context: Arc<ActionContext>,
}

impl GetUserInfoHandler {
    /// 构造：需要 `ActionContext`（idmap 反查）。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_object(request)?;
        let requested = params::required_id(object, "user_id")?;
        let resolved = resolve_identity_text(&self.context, "user_id", &requested, "user_openid")?;
        let info = self.context.api().get_user_info(&resolved.openid).await?;
        ok_data(
            request,
            &UserInfoData {
                user_id: requested,
                username: info.username,
                allow_proactive_msg: info.allow_proactive_msg,
                avatar: info.avatar,
            },
        )
    }
}

impl Handler for GetUserInfoHandler {
    fn name(&self) -> &'static str {
        "get_user_info"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `mark_msg_as_read`：本地空实现（官方无已读上报接口，Go 同样不触达上游）。
#[derive(Debug, Clone, Copy, Default)]
pub struct MarkMsgAsReadHandler;

impl MarkMsgAsReadHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let mut response = ok_data(request, &Value::Null)?;
        // Go `MarkThisMessageAsReadAPIResponse` 的顶层键是 `msg` / `wording`（不是 `message`），
        // 两者都没有 omitempty：成功回执里恒为空串。
        response.msg = Some(String::new());
        response.wording = Some(String::new());
        Ok(response)
    }
}

impl Handler for MarkMsgAsReadHandler {
    fn name(&self) -> &'static str {
        "mark_msg_as_read"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `.handle_quick_operation`。
#[derive(Debug, Clone, Copy, Default)]
pub struct QuickOperationHandler;

impl QuickOperationHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }
}

impl Handler for QuickOperationHandler {
    fn name(&self) -> &'static str {
        ".handle_quick_operation"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(async move { quick_operation(request) })
    }
}

/// `.handle_quick_operation_async`（Go 与同步版注册到同一函数）。
#[derive(Debug, Clone, Copy, Default)]
pub struct QuickOperationAsyncHandler;

impl QuickOperationAsyncHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }
}

impl Handler for QuickOperationAsyncHandler {
    fn name(&self) -> &'static str {
        ".handle_quick_operation_async"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(async move { quick_operation(request) })
    }
}

/// `get_robot_share_link`。
#[derive(Debug, Clone)]
pub struct GetRobotShareLinkHandler {
    context: Arc<ActionContext>,
}

impl GetRobotShareLinkHandler {
    /// 构造。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_or_empty(request)?;
        let callback_data =
            params::optional_text(object.as_ref(), "callback_data")?.unwrap_or_default();
        let link = self
            .context
            .api()
            .generate_url_link(&GenerateUrlLinkRequest {
                callback_data: callback_data.clone(),
            })
            .await?;
        // Go 把这几个字段包成一条伪造的 `share_link_generated` notice 推给客户端，action 本身
        // 回字面量 `{}`。本 crate 拿不到事件总线（在 runtime，依赖方向向下），所以 notice 载荷
        // 经 `data` 交给分发器——与 deferred 计划同一握手标准：发到总线后由分发器把回执换成 `{}`。
        ok_data(
            request,
            &json!({
                "post_type": "notice",
                "notice_type": "share_link_generated",
                "url": link.url,
                "callback_data": callback_data,
                "time": rfc3339::now_unix_secs(),
                // Go `int64(config.GetAppID())`
                "self_id": i64::try_from(self.context.config().snapshot().get_app_id())
                    .unwrap_or(i64::MAX),
            }),
        )
    }
}

impl Handler for GetRobotShareLinkHandler {
    fn name(&self) -> &'static str {
        "get_robot_share_link"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `put_interaction`。
#[derive(Debug, Clone)]
pub struct PutInteractionHandler {
    context: Arc<ActionContext>,
}

impl PutInteractionHandler {
    /// 构造。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_or_empty(request)?;
        let object = object.as_ref();
        let interaction_id = interaction_id(request, object)?;
        let code = interaction_code(request, object)?;
        self.context
            .api()
            .put_interaction(&interaction_id, code)
            .await?;
        // Go `handlers/put_interaction.go:92` 显式 `response.Data = ""`
        ok_data(request, &json!(""))
    }
}

impl Handler for PutInteractionHandler {
    fn name(&self) -> &'static str {
        "put_interaction"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `delete_group_msg`。
#[derive(Debug, Clone)]
pub struct DeleteGroupMsgHandler {
    context: Arc<ActionContext>,
}

impl DeleteGroupMsgHandler {
    /// 构造。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_object(request)?;
        let group = resolve_group(&self.context, object)?;
        // Go `delete_group_msg.go:79-87`：`user_id` 统一转成后非空且不是非正数字 ⇒ 「撤回该成员
        // 最新消息」分支——本仓没有「按成员定位最新消息」的上游能力，如实拒绝（§F D39a）。
        // 其余形态（缺失 / null / 空串 / 非正数）与 Go 一样落「机器人自己发的消息」模式。
        if !is_absent_or_non_positive(&go_action_id_text(object.get("user_id"))) {
            return Err(Error::Protocol(
                "delete_group_msg 暂不支持按 user_id 撤回指定成员的消息".to_owned(),
            ));
        }
        // Go `delete_group_msg.go:89-101` + `actionIDString`/`isNonPositiveNumericID`：
        // `message_id` 缺失 / null / 空串 / 非正数字 ⇒ 撤回「机器人在该群发送的最后一条消息」
        // （`GetLatestBotMsgID`，idmap latest 表的哨兵键），取不到才失败；给了有效值才按
        // 虚拟号反查。**不走 `params::required_id`**——它把 `0` 拦成参数错，Go 却当「没给 ID」。
        let message_id = {
            let text = go_action_id_text(object.get("message_id"));
            if is_absent_or_non_positive(&text) {
                self.latest_bot_message_id(&group)?
            } else {
                resolve_delete_message_id(&self.context, &text)?
            }
        };
        self.context
            .api()
            .delete_msg(RetractRequest {
                group_openid: Some(group.openid.clone()),
                user_openid: None,
                message_id,
            })
            .await?;
        ok_data(request, &Value::Null)
    }

    /// Go `deleteGroupMsgGetLatestBot` = `idmap.GetLatestBotMsgID`，失败文案照抄
    /// `delete_group_msg.go:92-95`（`未找到机器人在群 %s 发送的最后一条消息: %w`）。
    /// Go 侧查不到时 err 恒为 `key not found`（`idmap/new_service.go:1076-1078` 把
    /// 「无记录」与「已过期」都映射成它）；Rust 的 `StorageError` 文案逐字对齐这条。
    fn latest_bot_message_id(&self, group: &ResolvedId) -> Result<String> {
        let missing = || {
            Error::Protocol(format!(
                "未找到机器人在群 {} 发送的最后一条消息: key not found",
                group.requested
            ))
        };
        let Some(store) = self.context.idmap() else {
            return Err(missing());
        };
        match store.get_latest_bot_msg_id(&group.openid) {
            Ok(id) if !id.trim().is_empty() => Ok(id),
            _ => Err(missing()),
        }
    }
}

impl Handler for DeleteGroupMsgHandler {
    fn name(&self) -> &'static str {
        "delete_group_msg"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `set_group_add_request`。
#[derive(Debug, Clone)]
pub struct SetGroupAddRequestHandler {
    context: Arc<ActionContext>,
}

impl SetGroupAddRequestHandler {
    /// 构造。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_object(request)?;
        let group = resolve_group(&self.context, object)?;
        let member = resolve_member(&self.context, object)?;
        // Go 的 `approve` 缺省为 true；`flag` 是入群申请列表里的申请 ID
        let approve = params::optional_bool(object, "approve")?.unwrap_or(true);
        let body = ApprovalJoinRequest {
            op: if approve { "approve" } else { "decline" }.to_owned(),
            join_request_id: params::optional_text(object, "flag")?.unwrap_or_default(),
            reject_reason: params::optional_text(object, "reason")?.unwrap_or_default(),
            add_to_member_blacklist: params::optional_bool(object, "add_to_member_blacklist")?
                .unwrap_or(false),
        };
        self.context
            .api()
            .approve_join_request(&group.openid, &member.openid, &body)
            .await?;
        ok_data(request, &Value::Null)
    }
}

impl Handler for SetGroupAddRequestHandler {
    fn name(&self) -> &'static str {
        "set_group_add_request"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `get_group_member_blacklist`。
#[derive(Debug, Clone)]
pub struct GetGroupMemberBlacklistHandler {
    context: Arc<ActionContext>,
}

impl GetGroupMemberBlacklistHandler {
    /// 构造。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_object(request)?;
        let group = resolve_group(&self.context, object)?;
        let cursor = params::optional_text(object, "cursor")?;
        let limit = match params::optional_u32(object, "limit")? {
            None | Some(0) => DEFAULT_BLACKLIST_PAGE,
            Some(limit) => limit,
        };
        let list: MemberBlacklistList = self
            .context
            .api()
            .member_blacklist_list(&group.openid, cursor.as_deref(), Some(limit))
            .await?;
        let data = blacklist_data(&self.context, list);
        ok_data(request, &data)
    }
}

/// 黑名单条目（`user_id` 是虚拟号，与入站上报标准一致，可直接回传增删接口）。
#[derive(Debug, Clone, Serialize)]
struct BlacklistEntry {
    /// 成员虚拟号（未装配 idmap 时跳过该条）。
    user_id: Ob11Id,
    /// union_openid。
    union_openid: String,
    /// member_openid。
    member_openid: String,
    /// 昵称。
    username: String,
    /// 拉黑时间（RFC3339）。
    banned_at: String,
    /// 是否机器人。
    bot: bool,
}

/// 黑名单响应：`user_id` 换成虚拟号，反查失败跳过（对齐 Go）。
#[derive(Debug, Clone, Serialize)]
struct BlacklistData {
    /// 黑名单条目。
    users: Vec<BlacklistEntry>,
    /// 下一页游标。
    next_cursor: String,
}

/// 上游黑名单 → 响应（`member_openid` → 虚拟号）。
fn blacklist_data(context: &ActionContext, list: MemberBlacklistList) -> BlacklistData {
    let string_mode = context.string_ob11();
    let idmap = context.idmap();
    let users = list
        .users
        .into_iter()
        .filter_map(|user| {
            let virtual_id = idmap
                .and_then(|store| store.retrieve_virtual_value(&user.member_openid).ok())
                .map(|(_, vuin)| ob11_id(&vuin.to_string(), string_mode))?;
            Some(BlacklistEntry {
                user_id: virtual_id,
                union_openid: user.union_openid,
                member_openid: user.member_openid,
                username: user.username,
                banned_at: user.banned_at,
                bot: user.bot,
            })
        })
        .collect();
    BlacklistData {
        users,
        next_cursor: list.next_cursor,
    }
}

impl Handler for GetGroupMemberBlacklistHandler {
    fn name(&self) -> &'static str {
        "get_group_member_blacklist"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `set_group_member_blacklist`。
#[derive(Debug, Clone)]
pub struct SetGroupMemberBlacklistHandler {
    context: Arc<ActionContext>,
}

impl SetGroupMemberBlacklistHandler {
    /// 构造。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let result = self.execute(request).await;
        respond(request, result)
    }

    async fn execute(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = params_object(request)?;
        let group = resolve_group(&self.context, object)?;
        required_add_del_op(object)?;
        let virtual_ids = collect_user_ids(object)?;
        if virtual_ids.is_empty() {
            return Err(Error::Protocol(
                "user_id 与 user_ids 至少要有一个".to_owned(),
            ));
        }
        let mut member_openids = Vec::with_capacity(virtual_ids.len());
        for virtual_id in &virtual_ids {
            member_openids.push(
                resolve_identity_text(&self.context, "user_id", virtual_id, "member_openid")?
                    .openid,
            );
        }
        let response = self
            .context
            .api()
            .update_member_blacklist(
                &group.openid,
                &MemberBlacklistRequest {
                    op: params::optional_text(object, "op")?.unwrap_or_default(),
                    member_openids,
                },
            )
            .await?;
        ok_data(request, &response)
    }
}

impl Handler for SetGroupMemberBlacklistHandler {
    fn name(&self) -> &'static str {
        "set_group_member_blacklist"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `send_group_forward_msg`：逐 node 重发为普通群消息（Go `send_group_forward_msg.go` 标准）。
#[derive(Debug, Clone)]
pub struct SendGroupForwardMsgHandler {
    context: Arc<ActionContext>,
}

impl SendGroupForwardMsgHandler {
    /// 构造：需要 `ActionContext`（读配置 `forward_msg_limit`）。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        forward_send(request, &self.context, true)
    }
}

impl Handler for SendGroupForwardMsgHandler {
    fn name(&self) -> &'static str {
        "send_group_forward_msg"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `send_private_forward_msg`（go-cqhttp 扩展名）：群侧同款逐条重发，目标换私聊。
#[derive(Debug, Clone)]
pub struct SendPrivateForwardMsgHandler {
    context: Arc<ActionContext>,
}

impl SendPrivateForwardMsgHandler {
    /// 构造：需要 `ActionContext`（读配置 `forward_msg_limit`）。
    #[must_use]
    pub fn new(context: Arc<ActionContext>) -> Self {
        Self { context }
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        forward_send(request, &self.context, false)
    }
}

impl Handler for SendPrivateForwardMsgHandler {
    fn name(&self) -> &'static str {
        "send_private_forward_msg"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// 两个合并转发 action 的公共流程：node 校验 → 逐条重发计划 → deferred 握手。
///
/// `forward_msg_limit` 在规划层截断（Go 是发送循环里判断，语义一致）；真正的逐条循环发送
/// 在 runtime 的 deferred 执行链（`execute_forward`）里做，部分失败不回滚、失败索引进回执。
fn forward_send(
    request: &ActionRequest<Value>,
    context: &ActionContext,
    to_group: bool,
) -> Result<ActionResponse<Value>> {
    let object = match params_or_empty(request) {
        Ok(object) => object,
        Err(err) => return Ok(bad_request(request, &err)),
    };
    let validation = if to_group {
        validate_send_group_forward_msg(&object)
    } else {
        validate_send_private_forward_msg(&object)
    };
    if let Err(err) = validation {
        return Ok(bad_request(request, &err));
    }
    let null = Value::Null;
    let params = request.params.as_ref().unwrap_or(&null);
    let limit = context.config().snapshot().get_forward_msg_limit();
    let planned = if to_group {
        plan_send_group_forward_msg(params, limit)
    } else {
        plan_send_private_forward_msg(params, limit)
    };
    match planned {
        Ok(planned) => {
            Ok(ActionResponse::ok(deferred_data_of(&planned)?).with_echo(request.echo.clone()))
        }
        Err(err) => Ok(bad_request(request, &err)),
    }
}

/// `send_group_msg_raw`：与 `send_group_msg` 同一条发送链，`params.message_id` 转被动回复。
#[derive(Debug, Clone, Copy, Default)]
pub struct SendGroupMsgRawHandler;

impl SendGroupMsgRawHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = match params_or_empty(request) {
            Ok(object) => object,
            Err(err) => return Ok(bad_request(request, &err)),
        };
        if let Err(err) = validate_send_group_msg_raw(&object) {
            return Ok(bad_request(request, &err));
        }
        let null = Value::Null;
        let params = request.params.as_ref().unwrap_or(&null);
        respond_to_params(request, params, plan_send_group_msg_raw)
    }
}

impl Handler for SendGroupMsgRawHandler {
    fn name(&self) -> &'static str {
        "send_group_msg_raw"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `send_private_msg_sse`：Go `InterfaceBody` 形态的消息体 → SSE 直发 C2C 端点。
#[derive(Debug, Clone, Copy, Default)]
pub struct SendPrivateMsgSseHandler;

impl SendPrivateMsgSseHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = match params_or_empty(request) {
            Ok(object) => object,
            Err(err) => return Ok(bad_request(request, &err)),
        };
        if let Err(err) = validate_private_send(&object) {
            return Ok(bad_request(request, &err));
        }
        let null = Value::Null;
        let params = request.params.as_ref().unwrap_or(&null);
        match plan_send_private_msg_sse(params) {
            Ok(planned) => {
                Ok(ActionResponse::ok(deferred_data_of(&planned)?).with_echo(request.echo.clone()))
            }
            Err(err) => Ok(bad_request(request, &err)),
        }
    }
}

impl Handler for SendPrivateMsgSseHandler {
    fn name(&self) -> &'static str {
        "send_private_msg_sse"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `send_private_msg_wakeup`：`send_private_msg` 的召回形态（`is_wakeup` 由执行链落体）。
#[derive(Debug, Clone, Copy, Default)]
pub struct SendPrivateMsgWakeupHandler;

impl SendPrivateMsgWakeupHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        let object = match params_or_empty(request) {
            Ok(object) => object,
            Err(err) => return Ok(bad_request(request, &err)),
        };
        if let Err(err) = validate_private_send(&object) {
            return Ok(bad_request(request, &err));
        }
        let null = Value::Null;
        let params = request.params.as_ref().unwrap_or(&null);
        respond_to_params(request, params, plan_send_private_msg_wakeup)
    }
}

impl Handler for SendPrivateMsgWakeupHandler {
    fn name(&self) -> &'static str {
        "send_private_msg_wakeup"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `get_group_honor_info`（go-cqhttp 扩展名）。
#[derive(Debug, Clone, Copy, Default)]
pub struct GetGroupHonorInfoHandler;

impl GetGroupHonorInfoHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        checked_unsupported(request, GET_GROUP_HONOR_INFO, validate_get_group_honor_info)
    }
}

impl Handler for GetGroupHonorInfoHandler {
    fn name(&self) -> &'static str {
        "get_group_honor_info"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

/// `set_group_anonymous_ban`（go-cqhttp 扩展名）。
#[derive(Debug, Clone, Copy, Default)]
pub struct SetGroupAnonymousBanHandler;

impl SetGroupAnonymousBanHandler {
    /// 构造（handler 无状态）。
    #[must_use]
    pub const fn new() -> Self {
        Self
    }

    async fn run(&self, request: &ActionRequest<Value>) -> Result<ActionResponse<Value>> {
        checked_unsupported(
            request,
            SET_GROUP_ANONYMOUS_BAN,
            validate_set_group_anonymous_ban,
        )
    }
}

impl Handler for SetGroupAnonymousBanHandler {
    fn name(&self) -> &'static str {
        "set_group_anonymous_ban"
    }

    fn handle<'a>(&'a self, request: &'a ActionRequest<Value>) -> HandlerFuture<'a> {
        Box::pin(self.run(request))
    }
}

#[cfg(test)]
mod tests {
    use serde_json::{Value, json};

    use super::{
        DeleteGroupMsgHandler, GetAvatarHandler, GetGroupHonorInfoHandler,
        GetGroupMemberBlacklistHandler, GetRobotShareLinkHandler, GetUserInfoHandler,
        MarkMsgAsReadHandler, PutInteractionHandler, QuickOperationAsyncHandler,
        QuickOperationHandler, SendGroupForwardMsgHandler, SendGroupMsgRawHandler,
        SendPrivateForwardMsgHandler, SendPrivateMsgSseHandler, SendPrivateMsgWakeupHandler,
        SetGroupAddRequestHandler, SetGroupAnonymousBanHandler, SetGroupMemberBlacklistHandler,
    };
    use crate::handler::{DEFERRED_FIELD, RETCODE_BAD_REQUEST};
    use crate::send::SendRequest;
    use crate::testing::{
        Call, block_on, context, context_with_idmap, failed, idmap_store, ok_data, request,
        request_without_params,
    };
    use crate::util::RETCODE_UPSTREAM;
    use gensokyo_core::{Error, Ob11Id};
    use gensokyo_protocol::Handler;
    use gensokyo_protocol::Status;
    use gensokyo_qq::dto::{
        ApprovalJoinRequest, GenerateUrlLink, GenerateUrlLinkRequest, MemberBlacklistList,
        MemberBlacklistRequest, MemberBlacklistResponse, UserInfo,
    };
    use std::sync::Arc;

    const GROUP: &str = "0123456789abcdef0123456789abcdef";
    const MEMBER: &str = "fedcba9876543210fedcba9876543210";

    /// 断言 `1500`。
    fn assert_unsupported(handler: &dyn Handler, params: Value) {
        let response = block_on(handler.handle(&request(handler.name(), params)))
            .expect("未实现端点也应是 Ok(失败响应)");
        let (status, retcode, data) = failed(response);
        assert_eq!(status, Status::Failed);
        assert_eq!(retcode, RETCODE_UPSTREAM, "{}", handler.name());
        assert_eq!(data, None);
    }

    /// 取失败响应的 `message`（wire 文案断言用）。
    fn status_message(response: &gensokyo_protocol::action::ActionResponse<Value>) -> String {
        response.message.clone().unwrap_or_default()
    }

    /// 断言 `1400`。
    fn assert_bad_request(handler: &dyn Handler, params: Value) {
        let response = block_on(handler.handle(&request(handler.name(), params)))
            .expect("参数错误也应是 Ok(失败响应)");
        let (status, retcode, data) = failed(response);
        assert_eq!(status, Status::Failed);
        assert_eq!(retcode, RETCODE_BAD_REQUEST, "{}", handler.name());
        assert_eq!(data, None);
    }

    #[test]
    fn avatar_is_built_locally_from_app_id_and_openid() {
        let (ctx, api) = context();
        let handler = GetAvatarHandler::new(ctx);

        let response = block_on(handler.handle(&request("get_avatar", json!({"user_id": MEMBER}))))
            .expect("本地拼 URL 不应失败");
        // Go `AvatarData.UserID` 是 `int64`（`get_avatar.go:15-18`），值取
        // `strconv.ParseInt(userIDStr, 10, 64)` 并忽略 err（`:68-73`）：32 位 OpenID 解析
        // 失败落 **0**，恒 JSON 数字、不跟 `string_ob11` 分叉（审计 D-i）。
        assert_eq!(
            serde_json::to_string(&response).expect("响应应可序列化"),
            r#"{"data":{"message":"https://q.qlogo.cn/qqapp/102001234/fedcba9876543210fedcba9876543210/640","user_id":0},"echo":"e-1","message":"","retcode":0,"status":"ok"}"#
        );
        let data = ok_data(response);
        let url = format!("https://q.qlogo.cn/qqapp/102001234/{MEMBER}/640");
        assert_eq!(data["message"], json!(url));
        assert_eq!(data["user_id"], json!(0));
        // 键集与 Go `AvatarData` 逐字段一致：只有 message / user_id（URL 在 message 里）
        let mut keys: Vec<&str> = data
            .as_object()
            .expect("data 应为对象")
            .keys()
            .map(String::as_str)
            .collect();
        keys.sort_unstable();
        assert_eq!(keys, ["message", "user_id"]);
        assert!(api.calls().is_empty(), "get_avatar 不应触达上游");
        assert_eq!(handler.name(), "get_avatar");

        assert_bad_request(&handler, json!({}));
        assert_bad_request(&handler, json!({"user_id": "not-a-vuin"}));

        // 数字虚拟号形态：ParseInt 成功 ⇒ 回执带该数字（仍恒数字）
        let store = idmap_store("avatar-num");
        let (_, vuin) = store.retrieve_virtual_value(MEMBER).expect("预置虚拟号");
        let (ctx, _api) = context_with_idmap(store, false);
        let handler = GetAvatarHandler::new(ctx);
        let response =
            block_on(handler.handle(&request("get_avatar", json!({"user_id": vuin.to_string()}))))
                .expect("虚拟号反查不应失败");
        assert_eq!(
            serde_json::to_string(&response).expect("响应应可序列化"),
            format!(
                "{{\"data\":{{\"message\":\"https://q.qlogo.cn/qqapp/102001234/{MEMBER}/640\",\"user_id\":{vuin}}},\"echo\":\"e-1\",\"message\":\"\",\"retcode\":0,\"status\":\"ok\"}}"
            )
        );
    }

    /// 官方 2026-11-16 的 `get_user_info`：回显请求 ID + 上游三个字段。
    ///
    /// Go `UserInfoData.UserID` 是 `string`（`get_user_info.go:19,55`），装的是统一转成后的
    /// 入参文本 ⇒ **恒 JSON 字符串原样回显**，数字 / 字符串入参同形（审计 D-i）。
    #[test]
    fn user_info_echoes_request_id_and_maps_three_fields() {
        // 数字虚拟号要先经 idmap 反查：播种一个非 32 位的身份（长度不是 32 才不走
        // openid 直通分支），拿到的 vUIN 作数字入参
        let store = idmap_store("user-info");
        let short_openid = "u-short-user-1".to_owned();
        let (_, vuin) = store
            .retrieve_virtual_value(&short_openid)
            .expect("预置虚拟号");
        assert_ne!(vuin, 0, "顺序分配的 vUIN 应为正数");
        // 三元组：入参 / data.user_id（**请求文本原样回显**，Go `UserID: userID`）/
        // 上游收到的 openid（反查结果）
        for (requested, echoed, upstream) in [
            (json!(MEMBER), MEMBER, MEMBER),
            (
                json!(vuin),
                vuin.to_string().as_str(),
                short_openid.as_str(),
            ),
            (
                json!(vuin.to_string()),
                vuin.to_string().as_str(),
                short_openid.as_str(),
            ),
        ] {
            let (ctx, api) = context_with_idmap(Arc::clone(&store), true);
            *api.user_info.lock().unwrap() = Some(Ok(UserInfo {
                username: "同道中人".to_owned(),
                allow_proactive_msg: true,
                avatar: "https://thirdqq.qlogo.cn/bqqthird?x=1".to_owned(),
            }));
            let handler = GetUserInfoHandler::new(ctx);

            let response =
                block_on(handler.handle(&request("get_user_info", json!({"user_id": requested}))))
                    .expect("查询用户资料不应失败");
            assert_eq!(response.retcode, 0);
            let data = ok_data(response.clone());
            assert_eq!(
                data,
                json!({
                    "user_id": echoed,
                    "username": "同道中人",
                    "allow_proactive_msg": true,
                    "avatar": "https://thirdqq.qlogo.cn/bqqthird?x=1",
                }),
                "user_id 必须是字符串形态的原样回显: {requested} / {echoed}"
            );
            assert_eq!(
                serde_json::to_string(&response).expect("响应应可序列化"),
                format!(
                    r#"{{"data":{{"allow_proactive_msg":true,"avatar":"https://thirdqq.qlogo.cn/bqqthird?x=1","user_id":"{echoed}","username":"同道中人"}},"echo":"e-1","message":"","retcode":0,"status":"ok"}}"#
                ),
                "wire 整串：user_id 恒带引号"
            );
            assert_eq!(api.calls(), vec![Call::UserInfo(upstream.to_owned())]);
            assert_eq!(handler.name(), "get_user_info");
        }
    }

    /// 缺 `user_id` / 不可解析 → `1400`；上游错误 → `1500`。
    #[test]
    fn user_info_maps_bad_params_to_1400_and_upstream_errors_to_1500() {
        let (ctx, api) = context();
        let handler = GetUserInfoHandler::new(ctx);
        assert_bad_request(&handler, json!({}));
        assert_bad_request(&handler, json!({"user_id": "not-a-vuin"}));
        assert!(api.calls().is_empty(), "参数错误不应触达上游");

        *api.user_info.lock().unwrap() = Some(Err(Error::Upstream {
            code: 40034,
            message: "token invalid".to_owned(),
        }));
        let response =
            block_on(handler.handle(&request("get_user_info", json!({"user_id": MEMBER}))))
                .expect("上游错误也应是 Ok(失败响应)");
        let (status, retcode, data) = failed(response);
        assert_eq!(status, Status::Failed);
        assert_eq!(retcode, RETCODE_UPSTREAM);
        assert_eq!(data, None);
    }

    #[test]
    fn mark_msg_as_read_is_a_local_noop_success() {
        let handler = MarkMsgAsReadHandler::new();
        for req in [
            request("mark_msg_as_read", json!({"message_id": 42})),
            request_without_params("mark_msg_as_read"),
        ] {
            let response = block_on(handler.handle(&req)).expect("本地空实现不应失败");
            // Go `json.Marshal(MarkThisMessageAsReadAPIResponse{})`：`msg` / `wording` 在顶层且
            // 恒为空串；`data` 是 `gjson.Result` 零值（这里按语义回 `null`，见模块文档）。
            assert_eq!(
                serde_json::to_string(&response).expect("响应应可序列化"),
                r#"{"data":null,"echo":"e-1","msg":"","retcode":0,"status":"ok","wording":""}"#
            );
        }
        assert_eq!(handler.name(), "mark_msg_as_read");
    }

    #[test]
    fn quick_operation_plans_group_and_private_sends() {
        let group = QuickOperationHandler::new();
        let response = block_on(group.handle(&request(
            ".handle_quick_operation",
            json!({
                "context": {"message_type": "group", "group_id": 10086},
                "operation": {"reply": "收到"},
            }),
        )))
        .expect("快速操作应产出 deferred 计划");
        let data = ok_data(response);
        assert_eq!(data[DEFERRED_FIELD], json!(true));
        assert_eq!(data["target"], json!({"group": "10086"}));
        assert_eq!(data["message"]["text"], json!("收到"));
        assert_eq!(group.name(), ".handle_quick_operation");

        let private = QuickOperationAsyncHandler::new();
        let response = block_on(private.handle(&request(
            ".handle_quick_operation_async",
            json!({
                "context": {"message_type": "private", "user_id": "12345"},
                "operation": {"reply": "在"},
            }),
        )))
        .expect("快速操作应产出 deferred 计划");
        let data = ok_data(response);
        assert_eq!(data["target"], json!({"private": "12345"}));
        assert_eq!(private.name(), ".handle_quick_operation_async");
    }

    #[test]
    fn quick_operation_rejects_malformed_context() {
        let handler = QuickOperationHandler::new();
        assert_bad_request(&handler, json!({}));
        assert_bad_request(
            &handler,
            json!({"context": {"message_type": "group"}, "operation": {"reply": "hi"}}),
        );
        assert_bad_request(
            &handler,
            json!({"context": {"message_type": "channel"}, "operation": {"reply": "hi"}}),
        );
        assert_bad_request(
            &handler,
            json!({"context": {"message_type": "group", "group_id": 1}, "operation": {}}),
        );
    }

    /// Go 标准：先推一条伪造的 `share_link_generated` notice，action 回执是字面量 `{}`。
    /// handler 只产出 notice 载荷（事件总线在 runtime），分发器负责发布与 `{}` 回执。
    #[test]
    fn share_link_yields_the_fake_notice_payload() {
        let (ctx, api) = context();
        // 上游实测响应把链接放在 `data.url`（Go `gjson.Get(jsonStr, "data.url")`）。
        let link: GenerateUrlLink = serde_json::from_str(
            r#"{"retcode":0,"msg":"success","data":{"url":"https://example.com/link"}}"#,
        )
        .expect("上游响应应可解析");
        *api.share_link.lock().unwrap() = Some(Ok(link));
        let handler = GetRobotShareLinkHandler::new(ctx);

        let response = block_on(handler.handle(&request(
            "get_robot_share_link",
            json!({"callback_data": "c1"}),
        )))
        .expect("生成分享链接不应失败");
        let data = ok_data(response);
        assert_eq!(data["post_type"], json!("notice"));
        assert_eq!(data["notice_type"], json!("share_link_generated"));
        assert_eq!(data["url"], json!("https://example.com/link"));
        assert_eq!(data["callback_data"], json!("c1"));
        // `self_id` 取配置 app_id（Go `int64(config.GetAppID())`）
        assert_eq!(data["self_id"], json!(102001234));
        assert!(data["time"].as_i64().is_some_and(|time| time > 0));
        let mut keys: Vec<&str> = data
            .as_object()
            .expect("data 应为对象")
            .keys()
            .map(String::as_str)
            .collect();
        keys.sort_unstable();
        assert_eq!(
            keys,
            [
                "callback_data",
                "notice_type",
                "post_type",
                "self_id",
                "time",
                "url",
            ]
        );
        assert_eq!(
            api.calls(),
            vec![Call::ShareLink(GenerateUrlLinkRequest {
                callback_data: "c1".to_owned(),
            })]
        );
        assert_bad_request(&handler, json!({"callback_data": ["c1"]}));
        assert_eq!(handler.name(), "get_robot_share_link");
    }

    /// Go `openapi/v2/message.go:394-396` + `handlers/get_robot_share_link.go:47-50`：
    /// 上游 `retcode=0` 却没有 url 时 action 回 `1500` 失败（data 不写、echo 原样），
    /// handler 不产出 notice 载荷，分发器因此无帧可推。
    #[test]
    fn share_link_without_url_fails() {
        let (ctx, api) = context();
        *api.share_link.lock().unwrap() = Some(Err(Error::Network(
            "上游未返回 url（API success but url is empty）. Response: {\"retcode\":0,\"data\":{}}"
                .to_owned(),
        )));
        let handler = GetRobotShareLinkHandler::new(ctx);

        let mut req = request("get_robot_share_link", json!({"callback_data": "c1"}));
        req.echo = Some(json!("e1"));
        let response = block_on(handler.handle(&req)).expect("失败也应是 Ok(失败响应)");
        assert_eq!(response.status, Status::Failed);
        assert_eq!(response.retcode, RETCODE_UPSTREAM);
        assert_eq!(response.data, None);
        assert_eq!(response.echo, Some(json!("e1")));
        assert!(
            response
                .message
                .as_deref()
                .is_some_and(|message| message.contains("上游未返回 url")),
            "message 应带上游原因: {:?}",
            response.message
        );
        assert_eq!(
            api.calls(),
            vec![Call::ShareLink(GenerateUrlLinkRequest {
                callback_data: "c1".to_owned(),
            })]
        );
    }

    #[test]
    fn put_interaction_uses_echo_id_and_result_code() {
        let (ctx, api) = context();
        *api.interaction.lock().unwrap() = Some(Ok(()));
        let handler = PutInteractionHandler::new(ctx);

        let response = block_on(handler.handle(&request(
            "put_interaction",
            json!({"interaction_id": "inter-1", "code": 3}),
        )))
        .expect("回应互动不应失败");
        assert_eq!(ok_data(response), json!(""));
        assert_eq!(
            api.calls(),
            vec![Call::Interaction("inter-1".to_owned(), 3)]
        );

        // Go 标准：echo 就是 interaction_id，结果码走顶层 post_type（Go 侧是字符串形态）
        let mut by_echo = request("put_interaction", json!({}));
        by_echo.echo = Some(json!("inter-2"));
        by_echo.post_type = Some(json!("0"));
        *api.interaction.lock().unwrap() = Some(Ok(()));
        let response = block_on(handler.handle(&by_echo)).expect("echo 也应可作 interaction_id");
        assert_eq!(response.echo, Some(json!("inter-2")));
        assert_eq!(
            api.calls(),
            vec![
                Call::Interaction("inter-1".to_owned(), 3),
                Call::Interaction("inter-2".to_owned(), 0),
            ]
        );

        let mut no_echo = request("put_interaction", json!({"code": 1}));
        no_echo.echo = None;
        let missing =
            block_on(handler.handle(&no_echo)).expect("缺 interaction_id 也应是 Ok(失败响应)");
        assert_eq!(missing.status, Status::Failed);
        assert_eq!(missing.retcode, RETCODE_BAD_REQUEST);
        assert_bad_request(&handler, json!({"interaction_id": "i2", "code": 9}));
        assert_eq!(handler.name(), "put_interaction");
    }

    /// A：顶层 `post_type` 是互动结果码的正式来源（Go `callapi.ActionMessage.PostType`），
    /// 数字与字符串两种形态都收；`params.code` 优先；两者都缺 → `1400`。
    #[test]
    fn put_interaction_reads_top_level_post_type() {
        let (ctx, api) = context();
        let handler = PutInteractionHandler::new(ctx);

        for (post_type, expected) in [(json!(0), 0), (json!("4"), 4)] {
            *api.interaction.lock().unwrap() = Some(Ok(()));
            let mut req = request("put_interaction", json!({}));
            req.echo = Some(json!("inter-9"));
            req.post_type = Some(post_type.clone());
            let response = block_on(handler.handle(&req)).expect("回应互动不应失败");
            assert_eq!(response.status, Status::Ok);
            assert_eq!(response.data, Some(json!("")));
            assert_eq!(
                api.calls().last(),
                Some(&Call::Interaction("inter-9".to_owned(), expected)),
                "post_type {post_type} 应转成结果码 {expected}"
            );
        }

        // 具名参数优先于顶层 post_type
        *api.interaction.lock().unwrap() = Some(Ok(()));
        let mut both = request("put_interaction", json!({"interaction_id": "i", "code": 1}));
        both.post_type = Some(json!(2));
        let _ = block_on(handler.handle(&both)).expect("两者都给也应成功");
        assert_eq!(
            api.calls().last(),
            Some(&Call::Interaction("i".to_owned(), 1))
        );

        // 两者都缺 → 1400（Go 的 switch 没有默认分支，不会静默当 0）
        let mut missing = request("put_interaction", json!({}));
        missing.echo = Some(json!("inter-x"));
        let response = block_on(handler.handle(&missing)).expect("参数错误也应是 Ok(失败响应)");
        assert_eq!(response.status, Status::Failed);
        assert_eq!(response.retcode, RETCODE_BAD_REQUEST);
        assert_eq!(response.data, None);

        // 越界 / 非数字同样 1400
        for bad in [json!(6), json!("abc"), json!(true)] {
            let mut req = request("put_interaction", json!({}));
            req.echo = Some(json!("inter-y"));
            req.post_type = Some(bad.clone());
            let response = block_on(handler.handle(&req)).expect("参数错误也应是 Ok(失败响应)");
            assert_eq!(response.retcode, RETCODE_BAD_REQUEST, "{bad}");
        }
    }

    /// Go `delete_group_msg.go:52-67` 的三条路：显式 `message_id`（含非数字真实 ID 原样
    /// 透传）、缺省时撤回「机器人在该群的最后一条」、两者皆不可得回 `1400" + Go 逐字文案。
    #[test]
    fn delete_group_msg_retracts_through_the_group_endpoint() {
        let (ctx, api) = context();
        *api.delete.lock().unwrap() = Some(Ok(()));
        let handler = DeleteGroupMsgHandler::new(ctx);

        let response = block_on(handler.handle(&request(
            "delete_group_msg",
            json!({"group_id": GROUP, "message_id": "msg-1"}),
        )))
        .expect("撤回群消息不应失败");
        // 回执 data:null + 空 message（Go sendDeleteGroupMsgResponse 的成功帧）
        assert_eq!(
            serde_json::to_string(&response).expect("响应应可序列化"),
            r#"{"data":null,"echo":"e-1","message":"","retcode":0,"status":"ok"}"#
        );
        assert_eq!(
            api.calls(),
            vec![Call::DeleteMsg(
                Some(GROUP.to_owned()),
                None,
                "msg-1".to_owned()
            )]
        );
        assert_eq!(handler.name(), "delete_group_msg");
    }

    /// 缺 `message_id`（或空串 / 非正数）⇒ 撤回机器人最后一条（Go
    /// `delete_group_msg.go:89-101` + `idmap.GetLatestBotMsgID`）。
    #[test]
    fn delete_group_msg_without_message_id_retracts_latest_bot_message() {
        let store = idmap_store("dgm-latest");
        store
            .store_latest_bot_msg_id(GROUP, "ROBOT1.0_LATEST_BOT")
            .expect("预置机器人最新消息");
        let (ctx, api) = context_with_idmap(store, true);
        let handler = DeleteGroupMsgHandler::new(ctx);

        for params in [
            json!({"group_id": GROUP}),
            json!({"group_id": GROUP, "message_id": ""}),
            json!({"group_id": GROUP, "message_id": 0}),
            json!({"group_id": GROUP, "message_id": -1}),
        ] {
            // FakeQqApi 的槽位一次调用取走一次（testing.rs::take），逐轮重新预置
            *api.delete.lock().unwrap() = Some(Ok(()));
            let response = block_on(handler.handle(&request("delete_group_msg", params.clone())))
                .expect("缺省 message_id 应撤回机器人最后一条");
            assert_eq!(
                serde_json::to_string(&response).expect("响应应可序列化"),
                r#"{"data":null,"echo":"e-1","message":"","retcode":0,"status":"ok"}"#,
                "{params}"
            );
        }
        let expected: Vec<Call> = (0..4)
            .map(|_| {
                Call::DeleteMsg(
                    Some(GROUP.to_owned()),
                    None,
                    "ROBOT1.0_LATEST_BOT".to_owned(),
                )
            })
            .collect();
        assert_eq!(api.calls(), expected);
    }

    /// 无 latest-bot 记录 ⇒ 档位与文案照 Go（`未找到机器人在群 %s 发送的最后一条消息: %w`，
    /// err 恒为 `key not found`），且零上游调用。
    #[test]
    fn delete_group_msg_without_latest_bot_record_is_1400_with_go_text() {
        let store = idmap_store("dgm-none");
        let (ctx, api) = context_with_idmap(store, true);
        let handler = DeleteGroupMsgHandler::new(ctx);

        let response =
            block_on(handler.handle(&request("delete_group_msg", json!({"group_id": GROUP}))))
                .expect("取不到目标也应是 Ok(失败响应)");
        let (status, retcode, _) = failed(response.clone());
        assert_eq!(status, Status::Failed);
        assert_eq!(retcode, RETCODE_BAD_REQUEST);
        assert_eq!(
            status_message(&response),
            format!("协议错误: 未找到机器人在群 {GROUP} 发送的最后一条消息: key not found")
        );
        assert!(api.calls().is_empty(), "定位失败不得触达上游");
    }

    /// 「撤回指定成员最新消息」分支（Go `delete_group_msg.go:82-87,97-100`）本仓无上游能力，
    /// 如实拒绝而不是静默撤机器人那条（§F D39a）。
    #[test]
    fn delete_group_msg_rejects_member_targeted_retract() {
        let (ctx, api) = context();
        let handler = DeleteGroupMsgHandler::new(ctx);
        for user_id in [json!("12345"), json!(12345_u64)] {
            let response = block_on(handler.handle(&request(
                "delete_group_msg",
                json!({"group_id": GROUP, "user_id": user_id}),
            )))
            .expect("不支持的分支也应是 Ok(失败响应)");
            let (_, retcode, _) = failed(response);
            assert_eq!(retcode, RETCODE_BAD_REQUEST, "{user_id}");
        }
        assert!(api.calls().is_empty(), "拒绝路径不得触达上游");
        // 非正数 user_id 与 Go 一样落「机器人消息」模式（botMessage=true）：不报文案错，
        // 走 latest-bot 定位——无 idmap 时按 Go 标准回「未找到…」
        let response = block_on(handler.handle(&request(
            "delete_group_msg",
            json!({"group_id": GROUP, "user_id": -1}),
        )))
        .expect("非正 user_id 应落机器人消息模式");
        let message = response.message.clone().unwrap_or_default();
        assert!(
            message.contains("未找到机器人在群") && message.contains("发送的最后一条消息"),
            "非正 user_id 不该被当成成员撤回: {message}"
        );
    }

    #[test]
    fn set_group_add_request_maps_approve_to_op() {
        let (ctx, api) = context();
        *api.join_approval.lock().unwrap() = Some(Ok(()));
        let handler = SetGroupAddRequestHandler::new(ctx);

        let response = block_on(handler.handle(&request(
            "set_group_add_request",
            json!({
                "group_id": GROUP,
                "user_id": MEMBER,
                "approve": false,
                "flag": "f1",
                "reason": "满员",
                "add_to_member_blacklist": true,
            }),
        )))
        .expect("审批入群申请不应失败");
        assert_eq!(ok_data(response), Value::Null);
        assert_eq!(
            api.calls(),
            vec![Call::JoinApproval(
                GROUP.to_owned(),
                MEMBER.to_owned(),
                ApprovalJoinRequest {
                    op: "decline".to_owned(),
                    join_request_id: "f1".to_owned(),
                    reject_reason: "满员".to_owned(),
                    add_to_member_blacklist: true,
                }
            )]
        );
        assert_bad_request(&handler, json!({"group_id": GROUP}));
        // `approve` 非布尔：Go 的 `ParamsContent.Approve` 是 `bool`，整包反序列化失败由分发层回
        // 1400「参数解析失败」（`wsclient/ws.go:253-258` → `callapi.ReplyUnparseableMessage`），
        // handler 看不到这个形状；Rust 在 params 层同样拒绝（文案不同、档位同为 1400）。
        let response = block_on(handler.handle(&request(
            "set_group_add_request",
            json!({"group_id": GROUP, "user_id": MEMBER, "approve": "yes"}),
        )))
        .expect("参数错误也应是 Ok(失败响应)");
        let (status, retcode, _) = failed(response);
        assert_eq!(status, Status::Failed);
        assert_eq!(retcode, RETCODE_BAD_REQUEST);
        assert_eq!(handler.name(), "set_group_add_request");
    }

    #[test]
    fn blacklist_actions_forward_paging_and_batches() {
        let (ctx, api) = context();
        *api.blacklist_list.lock().unwrap() = Some(Ok(MemberBlacklistList {
            users: Vec::new(),
            next_cursor: "n1".to_owned(),
        }));
        let get = GetGroupMemberBlacklistHandler::new(ctx);

        let response = block_on(get.handle(&request(
            "get_group_member_blacklist",
            json!({"group_id": GROUP}),
        )))
        .expect("查询黑名单不应失败");
        let data = ok_data(response);
        assert_eq!(data["next_cursor"], json!("n1"));
        assert_eq!(data["users"], json!([]));
        assert_eq!(
            api.calls(),
            vec![Call::BlacklistList(GROUP.to_owned(), None, Some(100))]
        );
        assert_bad_request(&get, json!({}));
        assert_eq!(get.name(), "get_group_member_blacklist");

        let (ctx, api) = context();
        *api.blacklist_update.lock().unwrap() = Some(Ok(MemberBlacklistResponse {
            fail_openids: Vec::new(),
        }));
        let set = SetGroupMemberBlacklistHandler::new(ctx);

        let response = block_on(set.handle(&request(
            "set_group_member_blacklist",
            json!({"group_id": GROUP, "op": "add", "user_ids": [MEMBER]}),
        )))
        .expect("增删黑名单不应失败");
        assert_eq!(ok_data(response)["fail_openids"], json!([]));
        assert_eq!(
            api.calls(),
            vec![Call::BlacklistUpdate(
                GROUP.to_owned(),
                MemberBlacklistRequest {
                    op: "add".to_owned(),
                    member_openids: vec![MEMBER.to_owned()],
                }
            )]
        );
        assert_bad_request(&set, json!({"group_id": GROUP, "op": "add"}));
        assert_bad_request(
            &set,
            json!({"group_id": GROUP, "op": "remove", "user_id": MEMBER}),
        );
        assert_eq!(set.name(), "set_group_member_blacklist");
    }

    #[test]
    fn forward_actions_plan_node_resends() {
        let (ctx, api) = context();
        let group = SendGroupForwardMsgHandler::new(ctx);
        let response = block_on(group.handle(&request(
            "send_group_forward_msg",
            json!({
                "group_id": GROUP,
                "messages": [
                    {"data": {"content": "第一段"}},
                    {"bogus": true},
                ],
            }),
        )))
        .expect("转发应产出 deferred 计划");
        let data = ok_data(response);
        assert_eq!(data[DEFERRED_FIELD], json!(true));
        let forward = data["forward"]
            .as_array()
            .expect("forward 应是逐条计划数组");
        assert_eq!(forward.len(), 1, "坏形状 node 应跳过（Go continue 口径）");
        assert_eq!(forward[0]["node_index"], json!(0));
        assert_eq!(forward[0]["request"]["target"], json!({"group": GROUP}));
        assert_eq!(forward[0]["request"]["message"]["text"], json!("第一段"));
        assert!(api.calls().is_empty(), "转发规划不应触达上游");
        assert_eq!(group.name(), "send_group_forward_msg");

        assert_bad_request(&group, json!({"group_id": GROUP, "messages": []}));
        assert_bad_request(&group, json!({"group_id": GROUP, "messages": "raw"}));

        let (ctx2, _api2) = context();
        let private = SendPrivateForwardMsgHandler::new(ctx2);
        assert_bad_request(&private, json!({"user_id": MEMBER}));
        assert_eq!(private.name(), "send_private_forward_msg");
    }

    #[test]
    fn raw_wakeup_and_sse_plan_deferred_sends() {
        let raw = SendGroupMsgRawHandler::new();
        let response = block_on(raw.handle(&request(
            "send_group_msg_raw",
            json!({"group_id": GROUP, "message": "收到", "message_id": "REAL-7"}),
        )))
        .expect("raw 应产出 deferred 计划");
        let data = ok_data(response);
        assert_eq!(data[DEFERRED_FIELD], json!(true));
        assert_eq!(data["target"], json!({"group": GROUP}));
        let restored: SendRequest =
            serde_json::from_value(data).expect("runtime 应能从载荷还原计划");
        assert_eq!(
            restored.message.plan.reply_msg_id,
            Some(Ob11Id::str("REAL-7"))
        );
        assert!(!restored.wakeup);
        assert_bad_request(&raw, json!({"group_id": GROUP}));
        assert_bad_request(&raw, json!({"message": "hi"}));
        assert_eq!(raw.name(), "send_group_msg_raw");

        let wakeup = SendPrivateMsgWakeupHandler::new();
        let response = block_on(wakeup.handle(&request(
            "send_private_msg_wakeup",
            json!({"user_id": MEMBER, "message": "召回"}),
        )))
        .expect("唤醒应产出 deferred 计划");
        let data = ok_data(response);
        assert_eq!(data["wakeup"], json!(true));
        assert_eq!(data["target"], json!({"private": MEMBER}));
        assert_bad_request(&wakeup, json!({"message": "hi"}));
        assert_eq!(wakeup.name(), "send_private_msg_wakeup");

        let sse = SendPrivateMsgSseHandler::new();
        let response = block_on(sse.handle(&request(
            "send_private_msg_sse",
            json!({"user_id": MEMBER, "message": {"content": "第一段", "state": 1}}),
        )))
        .expect("SSE 应产出 deferred 计划");
        let data = ok_data(response);
        assert_eq!(data[DEFERRED_FIELD], json!(true));
        assert_eq!(data["target"], json!({"private": MEMBER}));
        assert_eq!(data["message_sse"]["msg_type"], json!(2));
        assert_eq!(data["message_sse"]["markdown"]["content"], json!("第一段"));
        assert_eq!(
            data["message_sse"]["stream"],
            json!({"state": 1, "index": 0})
        );
        assert_eq!(
            data["message_sse"]["msg_seq"],
            json!(10),
            "Go 口径 msg_seq = index + 10"
        );
        // 非数字 state 回 1400（十进制字符串按本仓数字字段家规放行）；message 非对象（普通 CQ 文本）也拒
        assert_bad_request(
            &sse,
            json!({"user_id": MEMBER, "message": {"content": "x", "state": "abc"}}),
        );
        assert_bad_request(&sse, json!({"user_id": MEMBER, "message": "hi"}));
        assert_eq!(sse.name(), "send_private_msg_sse");
    }

    #[test]
    fn extension_actions_are_unsupported() {
        let honor = GetGroupHonorInfoHandler::new();
        assert_unsupported(&honor, json!({"group_id": GROUP, "type": "all"}));
        assert_bad_request(&honor, json!({}));
        assert_eq!(honor.name(), "get_group_honor_info");

        let anonymous = SetGroupAnonymousBanHandler::new();
        assert_unsupported(
            &anonymous,
            json!({"group_id": GROUP, "anonymous": {"id": 1}, "duration": 60}),
        );
        assert_unsupported(&anonymous, json!({"group_id": GROUP, "flag": "f1"}));
        assert_bad_request(&anonymous, json!({"group_id": GROUP}));
        assert_bad_request(&anonymous, json!({"group_id": GROUP, "anonymous": "raw"}));
        assert_eq!(anonymous.name(), "set_group_anonymous_ban");
    }
}
