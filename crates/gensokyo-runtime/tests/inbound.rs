//! 入站转换单测：QQ 事件 `t` + `d` → OneBot `Event` 字段。
//!
//! 全部走公开 API（[`gensokyo_runtime::Inbound`]），无外网、无真实 QQ 连接。

mod support;

use std::sync::Arc;
use std::time::{SystemTime, UNIX_EPOCH};

use gensokyo_core::Ob11Id;
use gensokyo_protocol::Event;
use gensokyo_protocol::MessageContent;
use gensokyo_protocol::cqcode;
use gensokyo_protocol::event::MessageType;
use gensokyo_runtime::Inbound;
use gensokyo_storage::{EchoStore, IdMapOptions, IdMapStore, UnionCache};
use serde_json::{Value, json};
use tempfile::TempDir;

/// 字符串上报 + 关闭增强字段，字段断言最直观。
const BASE: &str = r#"  app_id: 12345
  string_ob11: true
  native_ob11: true
  enable_ws_server: false
  http_address: ""
"#;

fn inbound(settings: &str) -> (Inbound, TempDir) {
    let (state, dir) = support::state(settings);
    (Inbound::from_state(&state), dir)
}

/// 转换时刻的墙上时钟（秒），给 `time` 断言取闭区间用。
fn wall_clock_now() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .expect("系统时钟早于 UNIX_EPOCH")
        .as_secs() as i64
}

/// `time` 是处理时刻而非负载 `timestamp`：Go 在
/// `Processor/ProcessGroupNormalMessage.go:223`、`ProcessGroupMessage.go:235`、
/// `ProcessC2CMessage.go:150,200` 等处一律用 `time.Now().Unix()`。
/// 断言取「转换前后两次取钟」的闭区间：既不依赖负载字段，也不会因跨秒抖动。
fn assert_processed_now(time: i64, before: i64, after: i64, what: &str) {
    assert!(
        (before..=after).contains(&time),
        "{what} 的 time 应为处理时刻（Go 用 time.Now()，见 ProcessGroupNormalMessage.go:223），\
         期望落在 [{before}, {after}]，实际 {time}"
    );
}

fn group_message_payload() -> Value {
    json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice", "member_role": "admin"}
    })
}

#[test]
fn group_at_message_becomes_group_message() {
    let (inbound, _dir) = inbound(BASE);
    let before = wall_clock_now();
    let events = inbound
        .convert(
            "GROUP_AT_MESSAGE_CREATE",
            Some(&group_message_payload()),
            None,
        )
        .expect("转换失败");
    let after = wall_clock_now();
    assert_eq!(events.len(), 1);

    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实际 {events:?}");
    };
    assert_eq!(message.message_type, MessageType::Group);
    assert_eq!(message.sub_type.as_deref(), Some("normal"));
    assert_eq!(message.self_id, Ob11Id::num(12345));
    assert_eq!(message.group_id.as_ref(), Some(&Ob11Id::str("G1")));
    assert_eq!(message.user_id, Ob11Id::str("U1"));
    assert_eq!(message.message_id, Ob11Id::str("M1"));
    assert_eq!(message.raw_message, "hi");
    assert_eq!(message.text(), "hi");
    assert_eq!(message.to_me, Some(true));
    assert_processed_now(message.time, before, after, "群消息");
    let sender = message.sender.as_ref().expect("sender 不应缺失");
    assert_eq!(sender.nickname.as_deref(), Some("alice"));
    assert_eq!(sender.role.as_deref(), Some("admin"));
    // Go M1-B：string 形态不做 idmap 转换，`sender.user_id` 恒为 0（数字）
    assert_eq!(sender.user_id.as_ref(), Some(&Ob11Id::num(0)));
    assert_eq!(
        sender.tiny_id.as_deref(),
        Some(""),
        "tiny_id 恒上报（空串）"
    );
    assert_eq!(sender.sex.as_deref(), Some("0"));
    assert_eq!(sender.level.as_deref(), Some("0"));
    assert_eq!(sender.age, None, "Go `Sender.Age` 带 omitempty，0 不上报");
    assert_eq!(
        message.extra.get("platform"),
        Some(&Value::String("qq".to_owned())),
        "string 形态的群消息恒带 platform"
    );
    assert_eq!(
        message.message_seq,
        Some(0),
        "message_seq 非 omitempty，缺省上报 0"
    );
}

#[test]
fn full_group_message_is_not_to_me() {
    let (inbound, _dir) = inbound(BASE);
    let events = inbound
        .convert("GROUP_MESSAGE_CREATE", Some(&group_message_payload()), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件");
    };
    assert_eq!(
        message.to_me, None,
        "Go `ToMe` 带 omitempty：全量群消息不上报该字段"
    );
    assert_eq!(
        message.extra.get("is_full_group_message"),
        Some(&Value::Bool(true))
    );
}

#[test]
fn numeric_mode_without_idmap_falls_back_to_raw_strings() {
    let (inbound, _dir) = inbound(&BASE.replace("string_ob11: true", "string_ob11: false"));
    let events = inbound
        .convert(
            "GROUP_AT_MESSAGE_CREATE",
            Some(&group_message_payload()),
            None,
        )
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件");
    };
    // 没有 idmap 时不能伪造数字：原样字符串（模块文档承诺的标准）。
    assert_eq!(message.group_id.as_ref(), Some(&Ob11Id::str("G1")));
    assert_eq!(message.user_id, Ob11Id::str("U1"));
    assert_eq!(message.self_id, Ob11Id::num(12345), "self_id 恒为数字");
}

#[test]
fn enhanced_fields_are_present_without_native_ob11() {
    let (inbound, _dir) = inbound(&BASE.replace("native_ob11: true", "native_ob11: false"));
    let events = inbound
        .convert(
            "GROUP_AT_MESSAGE_CREATE",
            Some(&group_message_payload()),
            None,
        )
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件");
    };
    assert_eq!(
        message.extra.get("real_user_id"),
        Some(&Value::String("U1".to_owned()))
    );
    assert_eq!(
        message.extra.get("real_group_id"),
        Some(&Value::String("G1".to_owned()))
    );
    assert_eq!(
        message.extra.get("real_message_type"),
        Some(&Value::String("group".to_owned()))
    );
}

#[test]
fn c2c_message_becomes_private_message() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "id": "M2",
        "content": "私聊",
        "timestamp": 1_700_000_100,
        "author": {"id": "U2", "username": "bob"}
    });
    let before = wall_clock_now();
    let events = inbound
        .convert("C2C_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let after = wall_clock_now();
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件");
    };
    assert_eq!(message.message_type, MessageType::Private);
    assert_eq!(message.sub_type.as_deref(), Some("friend"));
    assert_eq!(message.group_id, None);
    assert_eq!(message.to_me, None);
    assert_eq!(message.user_id, Ob11Id::str("U2"));
    assert_eq!(message.raw_message, "私聊");
    assert_processed_now(message.time, before, after, "C2C 消息");
}

/// Go 私信 sender 是结构体二选一：`string_ob11` 关闭用 `PrivateSender`（`Processor.go:202`，
/// 没有 `tiny_id` 字段），打开用 `PrivateSenderS`（`:208`，`TinyID` 非 omitempty，恒空串）。
#[test]
fn c2c_sender_tiny_id_follows_string_ob11() {
    let payload = json!({
        "id": "M2",
        "content": "私聊",
        "timestamp": 1_700_000_100,
        "author": {"id": "U2", "username": "bob"}
    });

    let (numeric, _dir) = inbound(&BASE.replace("string_ob11: true", "string_ob11: false"));
    let events = numeric
        .convert("C2C_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let encoded = serde_json::to_value(&events[0]).expect("事件序列化失败");
    assert_eq!(
        encoded["sender"].get("tiny_id"),
        None,
        "string_ob11 关闭时用 Go PrivateSender，事件帧不含 tiny_id"
    );

    let (string_form, _dir) = inbound(BASE);
    let events = string_form
        .convert("C2C_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let encoded = serde_json::to_value(&events[0]).expect("事件序列化失败");
    assert_eq!(
        encoded["sender"].get("tiny_id"),
        Some(&Value::String(String::new())),
        "string_ob11 打开时 PrivateSenderS.TinyID 恒为空串"
    );
}

#[test]
fn friend_add_emits_request_then_notice() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "openid": "U3",
        "timestamp": "1700000200",
        "scene": 3,
        "scene_param": "from-search"
    });
    let events = inbound
        .convert("FRIEND_ADD", Some(&payload), Some("EV1"))
        .expect("转换失败");
    assert_eq!(events.len(), 2, "对齐 Go：request + notice");

    let Event::Request(request) = &events[0] else {
        panic!("首条应为 request");
    };
    assert_eq!(request.request_type, "friend");
    assert_eq!(request.user_id.as_ref(), Some(&Ob11Id::str("U3")));
    assert_eq!(request.comment, "from-search");
    assert_eq!(request.flag, "EV1", "d.event_id 缺失时用信封 id");

    let Event::Notice(notice) = &events[1] else {
        panic!("第二条应为 notice");
    };
    assert_eq!(notice.notice_type, "friend_add");
    assert_eq!(notice.user_id.as_ref(), Some(&Ob11Id::str("U3")));
    assert_eq!(
        notice.extra.get("scene_param"),
        Some(&Value::String("from-search".to_owned()))
    );
}

#[test]
fn group_add_robot_emits_request_then_group_increase() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "group_openid": "G9",
        "op_member_openid": "U9",
        "timestamp": "1700000300"
    });
    let events = inbound
        .convert("GROUP_ADD_ROBOT", Some(&payload), None)
        .expect("转换失败");
    assert_eq!(events.len(), 2);

    let Event::Request(request) = &events[0] else {
        panic!("首条应为 request");
    };
    assert_eq!(request.request_type, "group");
    assert_eq!(request.sub_type.as_deref(), Some("invite"));
    assert_eq!(request.group_id.as_ref(), Some(&Ob11Id::str("G9")));

    let Event::Notice(notice) = &events[1] else {
        panic!("第二条应为 notice");
    };
    assert_eq!(notice.notice_type, "group_increase");
    assert_eq!(notice.sub_type.as_deref(), Some("invite"));
    assert_eq!(notice.user_id.as_ref(), Some(&Ob11Id::str("U9")));
    assert_eq!(notice.operator_id, Some(Ob11Id::num(0)));
}

#[test]
fn group_management_events_map_to_their_notices() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "group_openid": "G7",
        "op_member_openid": "U7",
        "timestamp": 1_700_000_400
    });
    // `GROUP_DEL_ROBOT` 走 `group_op_notice`，`time` 仍取负载 timestamp（`src/inbound.rs:1379`）；
    // `GROUP_MSG_REJECT` / `GROUP_MSG_RECEIVE` 走 `group_payload_notice`，取处理时刻（`:1441`）。
    let cases = [
        ("GROUP_DEL_ROBOT", "group_decrease", Some("kick_me"), false),
        ("GROUP_MSG_REJECT", "group_reject", Some("create"), true),
        ("GROUP_MSG_RECEIVE", "group_receive", Some("create"), true),
    ];
    for (kind, notice_type, sub_type, processed_now) in cases {
        let before = wall_clock_now();
        let events = inbound
            .convert(kind, Some(&payload), None)
            .expect("转换失败");
        let after = wall_clock_now();
        assert_eq!(events.len(), 1, "{kind} 应只产出一条 notice");
        let Event::Notice(notice) = &events[0] else {
            panic!("{kind} 应为 notice");
        };
        assert_eq!(notice.notice_type, notice_type);
        assert_eq!(notice.sub_type.as_deref(), sub_type);
        assert_eq!(notice.group_id.as_ref(), Some(&Ob11Id::str("G7")));
        if processed_now {
            assert_processed_now(notice.time, before, after, kind);
        } else {
            assert_eq!(
                notice.time, 1_700_000_400,
                "{kind} 的 time 取负载 timestamp（group_op_notice）"
            );
        }
    }
}

#[test]
fn friend_del_becomes_friend_decrease_notice() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({"openid": "U4", "timestamp": "1700000500"});
    let events = inbound
        .convert("FRIEND_DEL", Some(&payload), None)
        .expect("转换失败");
    assert_eq!(events.len(), 1, "Go ProcessFriendDel 只上报 notice");

    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice，实际 {events:?}");
    };
    assert_eq!(notice.notice_type, "friend_decrease");
    assert_eq!(notice.sub_type, None);
    assert_eq!(notice.group_id, None);
    assert_eq!(notice.user_id.as_ref(), Some(&Ob11Id::str("U4")));
    assert_eq!(notice.operator_id, None);
    assert_eq!(notice.self_id, Ob11Id::num(12345));
    assert_eq!(notice.time, 1_700_000_500);
    assert!(notice.extra.is_empty(), "native_ob11 下不应有增强字段");
}

#[test]
fn c2c_switch_events_become_their_notices() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({"openid": "U6", "timestamp": 1_700_000_700});
    for (kind, notice_type) in [
        ("C2C_MSG_REJECT", "c2c_msg_reject"),
        ("C2C_MSG_RECEIVE", "c2c_msg_receive"),
    ] {
        let before = wall_clock_now();
        let events = inbound
            .convert(kind, Some(&payload), None)
            .expect("转换失败");
        let after = wall_clock_now();
        assert_eq!(events.len(), 1, "{kind} 应只产出一条 notice");
        let Event::Notice(notice) = &events[0] else {
            panic!("{kind} 应为 notice");
        };
        assert_eq!(notice.notice_type, notice_type);
        assert_eq!(notice.group_id, None);
        assert_eq!(notice.user_id.as_ref(), Some(&Ob11Id::str("U6")));
        assert_processed_now(notice.time, before, after, kind);
    }
}

#[test]
fn group_member_add_becomes_group_increase_notice() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "event_id": "EV9",
        "group_openid": "G9",
        "member_openid": "U9",
        "timestamp": 1_700_000_600
    });
    let events = inbound
        .convert("GROUP_MEMBER_ADD", Some(&payload), None)
        .expect("转换失败");
    assert_eq!(events.len(), 1);

    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice，实际 {events:?}");
    };
    assert_eq!(notice.notice_type, "group_increase");
    assert_eq!(notice.sub_type.as_deref(), Some("approve"));
    assert_eq!(notice.group_id.as_ref(), Some(&Ob11Id::str("G9")));
    assert_eq!(notice.user_id.as_ref(), Some(&Ob11Id::str("U9")));
    assert_eq!(notice.operator_id, Some(Ob11Id::num(0)));
    assert_eq!(notice.time, 1_700_000_600);
    assert_eq!(
        notice.extra.get("message"),
        Some(&json!("[CQ:member,type=add,group_id=G9,user_id=U9]"))
    );
    assert_eq!(notice.extra.get("event_id"), Some(&json!("EV9")));
    // Go 对这两个事件不区分 native_ob11：real_* 只被 omitempty 省略空值。
    assert_eq!(notice.extra.get("real_user_id"), Some(&json!("U9")));
    assert_eq!(notice.extra.get("real_group_id"), Some(&json!("G9")));
}

#[test]
fn group_member_remove_becomes_group_decrease_notice() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "event_id": "EV10",
        "group_openid": "G9",
        "member_openid": "U9",
        "timestamp": "1700000800"
    });
    let events = inbound
        .convert("GROUP_MEMBER_REMOVE", Some(&payload), None)
        .expect("转换失败");

    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice，实际 {events:?}");
    };
    assert_eq!(notice.notice_type, "group_decrease");
    assert_eq!(notice.sub_type.as_deref(), Some("leave"));
    assert_eq!(notice.operator_id, Some(Ob11Id::num(0)));
    assert_eq!(notice.time, 1_700_000_800);
    assert_eq!(
        notice.extra.get("message"),
        Some(&json!("[CQ:member,type=remove,group_id=G9,user_id=U9]"))
    );
    assert!(
        notice.extra.get("event_id").is_none(),
        "Go 只给入群方向保留 event_id"
    );
}

#[test]
fn group_join_request_becomes_group_add_request() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "join_request_id": "JR1",
        "group_openid": "G5",
        "member_openid": "U5",
        "username": "carol",
        "apply_at": "2023-11-14T22:13:20Z",
        "verify_info": {"method": "verify_message", "verify_message": "让我进来"},
        "auto_approved": {"strategy_id": "s1"}
    });
    let events = inbound
        .convert("GROUP_JOIN_REQUEST", Some(&payload), None)
        .expect("转换失败");
    assert_eq!(events.len(), 1);

    let Event::Request(request) = &events[0] else {
        panic!("应为 request，实际 {events:?}");
    };
    assert_eq!(request.request_type, "group");
    assert_eq!(request.sub_type.as_deref(), Some("add"));
    assert_eq!(request.flag, "JR1", "flag 为 join_request_id，供审批回传");
    assert_eq!(request.comment, "让我进来");
    assert_eq!(request.user_id.as_ref(), Some(&Ob11Id::str("U5")));
    assert_eq!(request.group_id.as_ref(), Some(&Ob11Id::str("G5")));
    assert_eq!(request.time, 1_700_000_000, "apply_at 按 RFC3339 解析");
    assert_eq!(request.extra.get("username"), Some(&json!("carol")));
    assert_eq!(request.extra.get("auto_approved_bool"), Some(&json!(true)));
}

#[test]
fn group_join_request_accepts_legacy_verify_string_and_numbers() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "join_request_id": "JR2",
        "group_openid": "G5",
        "member_openid": "U5",
        "apply_at": "1700000900",
        "verify_info": "旧格式",
        "auto_approved": false
    });
    let events = inbound
        .convert("GROUP_JOIN_REQUEST", Some(&payload), None)
        .expect("转换失败");
    let Event::Request(request) = &events[0] else {
        panic!("应为 request");
    };
    assert_eq!(request.comment, "旧格式");
    assert_eq!(request.time, 1_700_000_900);
    assert_eq!(request.extra.get("auto_approved_bool"), Some(&json!(false)));
    assert!(
        request.extra.get("username").is_none(),
        "username 为空时不补字段"
    );
}

#[test]
fn relation_events_carry_enhanced_ids_without_native_ob11() {
    let (inbound, _dir) = inbound(&BASE.replace("native_ob11: true", "native_ob11: false"));

    let user_op = json!({"openid": "U8", "timestamp": 1_700_001_000});
    let events = inbound
        .convert("FRIEND_DEL", Some(&user_op), None)
        .expect("转换失败");
    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice");
    };
    assert_eq!(notice.extra.get("real_user_id"), Some(&json!("U8")));

    let join = json!({
        "join_request_id": "JR3",
        "group_openid": "G8",
        "member_openid": "U8",
        "apply_at": 1_700_001_100
    });
    let events = inbound
        .convert("GROUP_JOIN_REQUEST", Some(&join), None)
        .expect("转换失败");
    let Event::Request(request) = &events[0] else {
        panic!("应为 request");
    };
    assert_eq!(request.extra.get("real_user_id"), Some(&json!("U8")));
    assert_eq!(request.extra.get("real_group_id"), Some(&json!("G8")));
    assert_eq!(request.comment, "", "verify_info 缺失时 comment 为空");
    assert_eq!(request.time, 1_700_001_100);
}

#[test]
fn all_twelve_botgo_events_convert() {
    // botgo/dto/websocket_event.go:42-57 的 12 类自定义事件，逐条确认不会掉进未知分支。
    let (inbound, _dir) = inbound(BASE);
    let cases = [
        (
            "GROUP_MESSAGE_CREATE",
            json!({"id": "M1", "group_id": "G1", "content": "x"}),
            "post_type=message",
        ),
        (
            "GROUP_ADD_ROBOT",
            json!({"group_openid": "G1", "op_member_openid": "U1"}),
            "post_type=request",
        ),
        (
            "GROUP_DEL_ROBOT",
            json!({"group_openid": "G1", "op_member_openid": "U1"}),
            "post_type=notice",
        ),
        (
            "GROUP_MSG_REJECT",
            json!({"group_openid": "G1", "op_member_openid": "U1"}),
            "post_type=notice",
        ),
        (
            "GROUP_MSG_RECEIVE",
            json!({"group_openid": "G1", "op_member_openid": "U1"}),
            "post_type=notice",
        ),
        (
            "FRIEND_ADD",
            json!({"openid": "U1", "scene": 1}),
            "post_type=request",
        ),
        ("FRIEND_DEL", json!({"openid": "U1"}), "post_type=notice"),
        (
            "C2C_MSG_REJECT",
            json!({"openid": "U1"}),
            "post_type=notice",
        ),
        (
            "C2C_MSG_RECEIVE",
            json!({"openid": "U1"}),
            "post_type=notice",
        ),
        (
            "GROUP_MEMBER_ADD",
            json!({"group_openid": "G1", "member_openid": "U1"}),
            "post_type=notice",
        ),
        (
            "GROUP_MEMBER_REMOVE",
            json!({"group_openid": "G1", "member_openid": "U1"}),
            "post_type=notice",
        ),
        (
            "GROUP_JOIN_REQUEST",
            json!({"group_openid": "G1", "member_openid": "U1", "join_request_id": "JR"}),
            "post_type=request",
        ),
    ];
    assert_eq!(cases.len(), 12);
    for (kind, payload, expected) in cases {
        let events = inbound
            .convert(kind, Some(&payload), None)
            .unwrap_or_else(|err| panic!("{kind} 转换失败: {err}"));
        assert!(!events.is_empty(), "{kind} 不应落到未知事件分支");
        let actual = format!("post_type={}", events[0].post_type());
        assert_eq!(actual, expected, "{kind} 的首条事件类型");
    }
}

#[test]
fn lifecycle_and_heartbeat_meta_events_match_go_shape() {
    let (inbound, _dir) = inbound(BASE);

    let Event::MetaEvent(connect) = inbound.lifecycle_connect() else {
        panic!("应为 meta_event");
    };
    assert_eq!(connect.meta_event_type, "lifecycle");
    assert_eq!(connect.sub_type.as_deref(), Some("connect"));
    assert_eq!(connect.self_id, Ob11Id::num(12345));

    let Event::MetaEvent(heartbeat) = inbound.heartbeat(5000) else {
        panic!("应为 meta_event");
    };
    assert_eq!(heartbeat.meta_event_type, "heartbeat");
    assert_eq!(heartbeat.interval, Some(5000));
    let status = heartbeat.status.expect("心跳应带 status");
    assert!(status.online && status.good);
}

#[test]
fn invalid_json_is_an_error_not_a_panic() {
    let (inbound, _dir) = inbound(BASE);
    assert!(inbound.convert_json(b"not json").is_err());
    assert!(inbound.convert_json(b"{]").is_err());
    // 合法 JSON 但不是对象：serde 反序列化到 Envelope 失败 → Err，不是 panic。
    // （空数组 `[]` 会被 serde 按字段位置解成全默认值，因此不算错误。）
    assert!(inbound.convert_json(b"\"oops\"").is_err());
}

#[test]
fn unknown_or_incomplete_events_yield_nothing() {
    let (inbound, _dir) = inbound(BASE);
    assert!(
        inbound
            .convert_json(br#"{"t":"GUILD_CREATE","d":{}}"#)
            .expect("结构合法")
            .is_empty()
    );
    // 缺 t / 缺 d 都不能炸。
    assert!(
        inbound
            .convert_json(br#"{"d":{}}"#)
            .expect("结构合法")
            .is_empty()
    );
    assert!(
        inbound
            .convert_json(br#"{"t":"GROUP_AT_MESSAGE_CREATE"}"#)
            .expect("结构合法")
            .is_empty()
    );
    // 已知 t 但 d 字段类型不对：返回 Err（webhook 回 400），同样不 panic。
    assert!(
        inbound
            .convert("GROUP_AT_MESSAGE_CREATE", Some(&json!("oops")), None)
            .is_err()
    );
}

/// 段数组模式（`array_value = true`）：`string_ob11` 只决定 ID 类型，不改变消息形态。
fn array_settings(string_ob11: bool) -> String {
    format!(
        "  app_id: 12345\n  string_ob11: {string_ob11}\n  native_ob11: true\n  array: true\n  enable_ws_server: false\n  http_address: \"\"\n"
    )
}

fn message_payload(content: &str) -> Value {
    json!({
        "id": "M1",
        "group_id": "G1",
        "content": content,
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"}
    })
}

/// 转换一条群消息，拆出 `message` 段数组（JSON 形态）并带上 `raw_message`。
fn segments_of(settings: &str, content: &str) -> (Vec<Value>, String) {
    segments_of_payload(settings, &message_payload(content))
}

/// 同上，负载自定（附件 / `ark_data` / `msg_elements` 需要自己拼 `d`）。
fn segments_of_payload(settings: &str, payload: &Value) -> (Vec<Value>, String) {
    let (inbound, _dir) = inbound(settings);
    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    let MessageContent::Array(segments) = &message.message else {
        panic!("array_value=true 应上报段数组，实得 {:?}", message.message);
    };
    (
        segments
            .iter()
            .map(|segment| serde_json::to_value(segment).expect("段序列化失败"))
            .collect(),
        message.raw_message.clone(),
    )
}

#[test]
fn array_value_parses_plain_text_into_text_segment() {
    let (segments, raw) = segments_of(&array_settings(true), "hi");
    assert_eq!(
        segments,
        vec![json!({"type": "text", "data": {"text": "hi"}})]
    );
    assert_eq!(raw, "hi", "raw_message 恒为字符串");
}

/// P73 收位后的标准：段数组路径的正文段**只**来自 `revert_mentions` 的 NUL 哨兵与
/// 附件 / 事件结构化段，整条路径不解析正文里的 CQ——所以手打的 `[CQ:at,…]` 与
/// `[CQ:face,…]` 一样，按原文留在同一条 text 段里（对齐 Go `ConvertToSegmentedMessage`
/// `handlers/message_parser.go:2253-2334`：只做整段切片 + `<@OpenID>` 正则）。
/// 真实 @ 的 at 段仍照常产出，见下面 `array_form_emits_at_segment_in_place` 与
/// `array_and_string_forms_match_go_inbound_at_order_cases`。
#[test]
fn array_value_folds_hand_typed_at_code_into_text() {
    let (segments, raw) = segments_of(&array_settings(true), "a[CQ:at,qq=10086]b[CQ:face,id=1]c");
    assert_eq!(
        segments,
        vec![json!({
            "type": "text",
            "data": {"text": "a[CQ:at,qq=10086]b[CQ:face,id=1]c"}
        })],
        "手打的 at 不再落成类型化段（P73 收掉最后一个手打码偏差）"
    );
    assert_eq!(raw, "a[CQ:at,qq=10086]b[CQ:face,id=1]c");
}

#[test]
fn array_value_degrades_unknown_codes_to_text() {
    // `bogus` 不在码表；`remove` 是出站专用。两者都留在 text 原文，而且整段只有一条 text——
    // 数组路径压根不解析正文（P73），没有「相邻 text 再合并」这一步：Go 的文本段本就是
    // 两条哨兵之间的连续切片。
    let content = "a[CQ:bogus,foo=1]b[CQ:remove,user_id=9]c";
    let (segments, raw) = segments_of(&array_settings(true), content);
    assert_eq!(
        segments,
        vec![json!({"type": "text", "data": {"text": content}})]
    );
    assert_eq!(raw, content);
}

/// 数组形态上报的三视图：段数组的 JSON、`raw_message`、以及 `message` 拼出的纯文本。
fn array_report(content: &str) -> (Vec<Value>, String, String) {
    let (inbound, _dir) = inbound(&array_settings(true));
    let events = inbound
        .convert(
            "GROUP_AT_MESSAGE_CREATE",
            Some(&message_payload(content)),
            None,
        )
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    let MessageContent::Array(segments) = &message.message else {
        panic!("array_value=true 应上报段数组，实得 {:?}", message.message);
    };
    (
        segments
            .iter()
            .map(|segment| serde_json::to_value(segment).expect("段序列化失败"))
            .collect(),
        message.raw_message.clone(),
        message.text(),
    )
}

/// 手打形态的码（P72 收位的那批 + P73 补上的 `at`），数组上报一律按原文留 text 段。
///
/// Go `ConvertToSegmentedMessage`（`handlers/message_parser.go:2253-2334`）对正文只做整段
/// 切片 + `<@OpenID>` 正则、**不解析 CQ**，所以用户手打的任何 `[CQ:…]` 都留在 text；
/// 数组路径已不再调用 `cqcode::parse`，`CodeSpec::inbound` 也失去消费点。
/// 用例刻意混入码名大写、段名内空格、大写键名、`&#44;` 转义、JSON 值与 stream 冒号语法：
/// 一个字节都不该被改写。
#[test]
fn array_value_folds_every_hand_typed_code_verbatim() {
    // (手打原文, parse 应识别出的段名)。第二列钉住「这些原文确实是可解析的码段」，
    // 否则断言会顺从「本来就解析不成码」这条与数组路径无关的路径通过。
    let cases: &[(&str, &str)] = &[
        (
            "[CQ:image,file=a.png,subType=0,url=https://x/a.png]",
            "image",
        ),
        ("[CQ:Image,FILE=a.png]", "image"),
        ("[CQ:record,file=https://x/a.wav,asr=你好]", "record"),
        ("[CQ:video , file = clip.mp4]", "video"),
        ("[CQ:file,file=my file.txt,file_name=my file.txt]", "file"),
        ("[CQ:face , id = 14, name=a&#44;b]", "face"),
        ("[CQ:at,qq=10086]", "at"),
        (
            "[CQ:markdown,data={\"text\":{\"alt\":\"a,b\"}}]",
            "markdown",
        ),
        ("[CQ:card,title=t,desc=d,pic=p,url=u]", "card"),
        ("[CQ:keyboard,data={\"rows\":[]}]", "keyboard"),
        ("[CQ:stream,type:start,qq:123]", "stream"),
        ("[CQ:input_notify,type=1,second=3]", "input_notify"),
        ("[CQ:music,type=qq,id=123]", "music"),
        ("[CQ:qqmusic,style=1,id=2]", "qqmusic"),
        ("[CQ:active,type=0,sub_type=1]", "active"),
        ("[CQ:wakeup,userid=10086]", "wakeup"),
        ("[CQ:node,id=1,user_id=2,nickname=n,content=c]", "node"),
        ("[CQ:poke,qq=10086]", "poke"),
        ("[CQ:json,data={\"type\":\"text\"}]", "json"),
        (
            "[CQ:ark,ark_type=tuwen,ark_name=甲&#44;乙,prompt=点我]",
            "ark",
        ),
        ("[CQ:reply,id=123,msg_idx=1]", "reply"),
    ];
    for (code, kind) in cases {
        let content = format!("x{code}y");
        let parsed = cqcode::parse(&content);
        assert_eq!(
            parsed.len(),
            3,
            "{code} 应切成 文本 + 码段 + 文本 三段: {parsed:?}"
        );
        assert_eq!(
            parsed[1].kind, *kind,
            "{code} 必须先是可解析的码段，才谈得上被数组路径按原文留成 text"
        );
        let (segments, raw, text) = array_report(&content);
        assert_eq!(
            segments,
            vec![json!({"type": "text", "data": {"text": content}})],
            "手打 {code} 应整段留进同一条 text，不拆分、不改写"
        );
        assert_eq!(raw, content, "{code} 的 raw_message 必须逐字节等于原文");
        assert_eq!(
            text, raw,
            "{code} 的 message 文本与 raw_message 必须逐字节一致"
        );
    }
}

/// 收位不伤结构化路径：真图片附件照常落类型化 image 段（`image_segments` 按 `attachments`
/// 产出，与 `CodeSpec::inbound` 无关），同一条正文里用户手打的 `[CQ:image,…]` 留 text 原文。
#[test]
fn array_value_keeps_structured_image_segment_while_folding_typed_image_code() {
    let typed = "[CQ:image,file=manual.png,subType=0,url=https://manual.example/x.png]";
    let mut payload = message_payload(&format!("前{typed}后"));
    payload["attachments"] = json!([{
        "content_type": "image/png",
        "filename": "abc.png",
        "url": "https://gchat.qpic.cn/abc.png"
    }]);
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": format!("前{typed}后")}}),
            json!({"type": "image", "data": {
                "file": "abc.image",
                "subType": "0",
                "url": "https://gchat.qpic.cn/abc.png"
            }}),
        ],
        "手打的 image 码折回 text，真附件的 image 段照旧产出并排在正文段之后"
    );
    assert_eq!(
        raw,
        format!("前{typed}后[CQ:image,file=abc.image,subType=0,url=https://gchat.qpic.cn/abc.png]"),
        "字符串路径的媒体码仍由附件追加，与手打的那段互不影响"
    );
}

#[test]
fn array_value_off_keeps_string_message() {
    let (inbound, _dir) = inbound(BASE);
    let events = inbound
        .convert(
            "GROUP_AT_MESSAGE_CREATE",
            Some(&message_payload("hi")),
            None,
        )
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    let MessageContent::Text(text) = &message.message else {
        panic!(
            "array_value 关闭时应为字符串形态，实得 {:?}",
            message.message
        );
    };
    assert_eq!(text, "hi");
    assert_eq!(message.raw_message, "hi");
}

#[test]
fn add_at_group_prefix_only_reaches_raw_message_in_array_mode() {
    let settings = format!("{}  add_at_group: true\n", array_settings(true));
    let (inbound, _dir) = inbound(&settings);
    let events = inbound
        .convert("GROUP_MESSAGE_CREATE", Some(&message_payload("hi")), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert_eq!(message.raw_message, "[CQ:at,qq=12345] hi");
    let MessageContent::Array(segments) = &message.message else {
        panic!("array_value=true 应上报段数组，实得 {:?}", message.message);
    };
    let segments: Vec<Value> = segments
        .iter()
        .map(|segment| serde_json::to_value(segment).expect("段序列化失败"))
        .collect();
    assert_eq!(
        segments,
        vec![json!({"type": "text", "data": {"text": "hi"}})],
        "Go 数组路径读 data.Content，add_at_group 前缀不进 message"
    );
}

#[test]
fn array_value_is_independent_of_string_ob11() {
    for string_ob11 in [true, false] {
        let (segments, _raw) = segments_of(&array_settings(string_ob11), "hi[CQ:at,qq=7]");
        assert_eq!(
            segments,
            vec![json!({
                "type": "text",
                "data": {"text": "hi[CQ:at,qq=7]"}
            })],
            "string_ob11={string_ob11} 时消息段形态不变：手打的 at 留 text（P73）"
        );
    }
}

#[test]
fn array_value_applies_to_private_message() {
    let (inbound, _dir) = inbound(&array_settings(true));
    let events = inbound
        .convert(
            "C2C_MESSAGE_CREATE",
            Some(&json!({
                "id": "M2",
                "content": "x[CQ:at,qq=7]",
                "timestamp": "1700000000",
                "author": {"id": "U1"}
            })),
            None,
        )
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert!(message.message.is_array(), "单聊同样走段数组");
    assert_eq!(message.raw_message, "x[CQ:at,qq=7]");
}

// ---- 入站媒体段：attachments / ark_data / msg_elements（Go `ConvertToSegmentedMessage`）----

/// 段数组路径的图片段：`file` 删掉 `{` `}` `.png` `.jpg` `.gif` `-` 后加 `.image`，
/// `url` 原样（Go `handlers/message_parser.go:2214-2235`）；字符串路径另走
/// `strip_extension` 标准 + 补协议头（同文件 `:2137-2154`）。
#[test]
fn array_value_maps_image_attachment_to_image_segment() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "attachments": [{
            "content_type": "image/jpeg",
            "filename": "A1B2{}.png",
            "url": "https://gchat.qpic.cn/a.jpg"
        }]
    });
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "image", "data": {
                "file": "A1B2.image",
                "subType": "0",
                "url": "https://gchat.qpic.cn/a.jpg"
            }}),
        ],
        "图片段排在正文段之后"
    );
    assert_eq!(
        raw, "hi[CQ:image,file=A1B2{}.image,subType=0,url=https://gchat.qpic.cn/a.jpg]",
        "字符串路径只去最后一个扩展名，不做花括号/短横线归一"
    );
}

/// 视频附件不产段（Go M2-B 的 `image/` 前缀过滤）；语音附件降级为 record 段。
#[test]
fn non_image_attachments_are_not_reported_as_image() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "attachments": [
            {"content_type": "video/mp4", "filename": "clip.mp4", "url": "https://x/clip.mp4"},
            {
                "content_type": "voice",
                "url": "https://x/a.silk",
                "voice_wav_url": "https://x/a.wav",
                "asr_refer_text": "你好"
            }
        ]
    });
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "record", "data": {
                "file": "https://x/a.wav",
                "url": "https://x/a.silk",
                "asr_refer_text": "你好"
            }}),
        ],
        "视频不落段；语音走 record，file 取 voice_wav_url"
    );
    assert_eq!(raw, "hi[CQ:record,file=https://x/a.wav,asr=你好]");
}

/// `ark_data` → ark 段：`ark_type` / `ark_name` / `prompt` / `fields` 四键恒定存在
/// （Go `arkSegmentData` `handlers/message_parser.go:2431-2449`）。
///
/// `fields` 出真 JSON 对象（P52，`Segment::param_json`）；段 JSON 键序对齐 Go
/// `json.Marshal`（P53：外层 `data` 先于 `type`、内层键字母序）。数值形态/HTML 转义
/// 边缘仍有已知残留（见 `reports/refactor/17-go-rust-parity.md`）。
#[test]
fn ark_data_becomes_ark_segment_with_four_keys() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "message_type": 3,
        "ark_data": {
            "ark_type": "tuwen",
            "ark_name": "图文 H5",
            "prompt": "点我",
            "fields": {"tag": "tuwen", "title": "T"}
        }
    });
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "ark", "data": {
                "ark_type": "tuwen",
                "ark_name": "图文 H5",
                "prompt": "点我",
                "fields": {"tag": "tuwen", "title": "T"}
            }}),
        ]
    );
    assert!(
        segments[1]["data"]["fields"].is_object(),
        "fields 必须是真 JSON 对象"
    );
    assert_eq!(
        raw,
        "hi[CQ:ark,ark_type=tuwen,ark_name=图文 H5,prompt=点我]"
    );
}

/// `message_type=3` 但无 `ark_data`：段仍出四键（空值），字符串路径保留 `[CQ:ark]`
/// ——卡片存在的事实不静默丢弃（Go `messageEventCQText` `:2490-2494`）。
#[test]
fn message_type_3_without_ark_data_keeps_ark_placeholder() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "message_type": 3
    });
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "ark", "data": {
                "ark_type": "",
                "ark_name": "",
                "prompt": "",
                "fields": {}
            }}),
        ]
    );
    assert!(
        segments[1]["data"]["fields"].is_object(),
        "空 fields 必须是对象而非字符串"
    );
    assert_eq!(raw, "hi[CQ:ark]");
}

/// `fields` 缺失 / null / 非对象：一律出空对象 `{}`（Go `ark.Fields == nil` →
/// `map[string]interface{}{}`，`arkSegmentData` `handlers/message_parser.go:2437,2445-2447`）。
#[test]
fn ark_fields_missing_or_non_object_becomes_empty_object() {
    let cases: [Option<Value>; 4] = [
        None,
        Some(json!(null)),
        Some(json!("text")),
        Some(json!([1])),
    ];
    for fields in cases {
        let mut ark = json!({"ark_type": "tuwen", "ark_name": "n", "prompt": "p"});
        if let Some(fields) = fields {
            ark["fields"] = fields;
        }
        let payload = json!({
            "id": "M1",
            "group_id": "G1",
            "content": "hi",
            "timestamp": "1700000000",
            "author": {"id": "U1", "username": "alice"},
            "message_type": 3,
            "ark_data": ark
        });
        let (segments, _raw) = segments_of_payload(&array_settings(true), &payload);
        let fields_value = &segments[1]["data"]["fields"];
        assert!(
            fields_value.is_object(),
            "fields 应为对象，实得 {fields_value:?}"
        );
        assert_eq!(fields_value, &json!({}), "缺失/null/非对象一律折成空对象");
    }
}

/// `msg_elements` 递归：顶层先出 reply（各元素正文拼接），再逐元素出 text / 嵌套 reply
/// （Go `collectMessageEventExtras` + `collectElementExtras` `:2386-2429`）。
#[test]
fn msg_elements_expand_to_reply_and_text_in_go_order() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "message_type": 103,
        "msg_elements": [{
            "msg_idx": "R1",
            "content": "引用正文",
            "msg_elements": [{"msg_idx": "R2", "content": "更内层"}]
        }]
    });
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "reply", "data": {"msg_idx": "R1", "content": "引用正文"}}),
            json!({"type": "text", "data": {"text": "引用正文"}}),
            json!({"type": "reply", "data": {"msg_idx": "R2", "content": "更内层"}}),
            json!({"type": "text", "data": {"text": "更内层"}}),
        ]
    );
    assert_eq!(
        raw,
        "hi[CQ:reply,msg_idx=R1]引用正文[CQ:reply,msg_idx=R2]更内层"
    );
}

/// 空 `msg_idx`：段数组照出 reply（`msg_idx` 空串），字符串路径整段跳过
/// （Go `:2500-2503` 的 `extra.msgIdx == ""` 分支）。
#[test]
fn empty_msg_idx_reply_is_skipped_in_string_form_only() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "msg_elements": [{"content": "x"}]
    });
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "reply", "data": {"msg_idx": "", "content": "x"}}),
            json!({"type": "text", "data": {"text": "x"}}),
        ]
    );
    assert_eq!(raw, "hix", "空 msg_idx 不产出 [CQ:reply]");
}

/// 字符串路径：图片码在前、事件码在后，接在正文末尾；缺协议头的 url 补 `http://`，
/// `file` 用去扩展名的 `filename`（Go `RevertTransformedText` `:2137-2157`）。
#[test]
fn string_form_appends_image_and_event_codes_after_body() {
    let (inbound, _dir) = inbound(BASE);
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1", "username": "alice"},
        "attachments": [
            {"content_type": "image/png", "filename": "abc.png", "url": "gchat.qpic.cn/abc"},
            {"content_type": "voice", "voice_wav_url": "https://x/a.wav"}
        ]
    });
    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    let expected = concat!(
        "hi",
        "[CQ:image,file=abc.image,subType=0,url=http://gchat.qpic.cn/abc]",
        "[CQ:record,file=https://x/a.wav]"
    );
    assert_eq!(message.raw_message, expected);
    let MessageContent::Text(text) = &message.message else {
        panic!(
            "array_value 关闭时应为字符串形态，实得 {:?}",
            message.message
        );
    };
    assert_eq!(text, expected, "message 与 raw_message 同源");
}

/// 整数组 `null` 不丢事件（Go `[]*T` 容忍 null，P51）：顶层与嵌套的
/// `attachments` / `msg_elements` 都按空数组收。
#[test]
fn null_arrays_are_tolerated_like_go_slices() {
    let mut payload = message_payload("hi");
    payload["attachments"] = json!(null);
    payload["msg_elements"] = json!(null);
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![json!({"type": "text", "data": {"text": "hi"}})],
        "顶层 null 数组按空数组收，事件不丢"
    );
    assert_eq!(raw, "hi");

    let mut nested = message_payload("hi");
    nested["msg_elements"] = json!([{
        "msg_idx": "R1",
        "content": "引用",
        "attachments": null,
        "msg_elements": null
    }]);
    let (segments, raw) = segments_of_payload(&array_settings(true), &nested);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "reply", "data": {"msg_idx": "R1", "content": "引用"}}),
            json!({"type": "text", "data": {"text": "引用"}}),
        ],
        "嵌套元素里的 null 数组同样容忍"
    );
    assert_eq!(raw, "hi[CQ:reply,msg_idx=R1]引用");
}

/// 远端卡片字段含 `[CQ:…]` 形状时按 Go `EncodeValue` 四字符转义（P51）：
/// `[` → `&#91;`、`,` → `&#44;`、`]` → `&#93;`、`&` → `&amp;`，下游不会重解析成段。
#[test]
fn remote_card_values_escape_cq_shape() {
    let payload = json!({
        "id": "M1",
        "group_id": "G1",
        "content": "hi",
        "timestamp": "1700000000",
        "author": {"id": "U1"},
        "attachments": [{
            "content_type": "voice",
            "voice_wav_url": "https://x/a.wav",
            "asr_refer_text": "[CQ:at,qq=123]"
        }],
        "message_type": 3,
        "ark_data": {"ark_type": "[CQ:at,qq=123]", "ark_name": "n[1]", "prompt": "a&b"},
        "msg_elements": [{"msg_idx": "[CQ:at,qq=123]", "content": "x"}]
    });
    let (inbound, _dir) = inbound(BASE);
    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert_eq!(
        message.raw_message,
        concat!(
            "hi",
            "[CQ:record,file=https://x/a.wav,asr=&#91;CQ:at&#44;qq=123&#93;]",
            "[CQ:ark,ark_type=&#91;CQ:at&#44;qq=123&#93;,ark_name=n&#91;1&#93;,prompt=a&amp;b]",
            "[CQ:reply,msg_idx=&#91;CQ:at&#44;qq=123&#93;]",
            "x"
        ),
        "asr/ark_type/ark_name/prompt/msg_idx 五处都补 [ 转义"
    );
}

/// 语音 `file` 回退链（Go `voiceAttachmentExtra`）：`voice_wav_url` 空 → 用 `url`；
/// 两者皆空 → 不产 record。
#[test]
fn voice_file_falls_back_to_url_and_skips_when_both_empty() {
    let mut payload = message_payload("hi");
    payload["attachments"] = json!([
        {"content_type": "voice", "url": "https://x/a.silk"},
        {"content_type": "voice"}
    ]);
    let (segments, raw) = segments_of_payload(&array_settings(true), &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "text", "data": {"text": "hi"}}),
            json!({"type": "record", "data": {
                "file": "https://x/a.silk",
                "url": "https://x/a.silk"
            }}),
        ],
        "voice_wav_url 空时 file 回退 url；两者皆空的附件不产 record"
    );
    assert_eq!(raw, "hi[CQ:record,file=https://x/a.silk]");
}

/// `add_at_group=true` 的字符串路径：前缀在媒体码之前（Go handler 在
/// `RevertTransformedText` 之后才前置，`ProcessGroupNormalMessage.go:148-150`）。
#[test]
fn add_at_group_prefix_precedes_media_codes_in_string_form() {
    let settings = format!("{BASE}  add_at_group: true\n");
    let (inbound, _dir) = inbound(&settings);
    let mut payload = message_payload("hi");
    payload["attachments"] = json!([
        {"content_type": "image/png", "filename": "abc.png", "url": "https://x/abc.png"}
    ]);
    let events = inbound
        .convert("GROUP_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    let expected = "[CQ:at,qq=12345] hi[CQ:image,file=abc.image,subType=0,url=https://x/abc.png]";
    assert_eq!(message.raw_message, expected, "前缀落在媒体码之前");
    let MessageContent::Text(text) = &message.message else {
        panic!("array_value 关闭应为字符串形态，实得 {:?}", message.message);
    };
    assert_eq!(text, expected, "message 与 raw_message 同源");
}

// ---- 入站正文：mention 反解 / remove_at / remove_prefix（Go `RevertTransformedText`）----

/// 群场景里机器人的 OpenID（来自 `mentions[].is_you`，与 Ready 的 `bot_id` 形态不同）。
const BOT_MENTION: &str = "BEDAB0A652B5271EF7A8E9EB9ED48B42";
/// 机器人真实 ID（`GET /users/@me`）；纯数字，也能被 `<@([0-9A-Fa-f]+)>` 匹配。
const BOT_ID: &str = "7000012345678901234";
/// 消息发送者：被 `is_you` 误标时也不允许当作 @bot。
const SENDER_OPENID: &str = "D8FB64288B16F160289247BA495B7233";
/// 可反查的他人。
const OTHER_OPENID: &str = "AAAA1111AAAA1111AAAA1111AAAA1111";
/// 故意不入 idmap 的他人。
const UNMAPPED_OPENID: &str = "BBBB2222BBBB2222BBBB2222BBBB2222";

const AT_BASE: &str = "  app_id: 12345\n  string_ob11: true\n  native_ob11: true\n";

/// 带 idmap 的入站：预置 `seed` 里 OpenID 的 vUIN（`convert_other_at` 是**只查不分配**）。
fn at_inbound(settings: &str, seed: &[&str]) -> (Inbound, Vec<String>, TempDir) {
    let (manager, dir) = support::config(settings);
    let store = Arc::new(
        IdMapStore::open(
            IdMapOptions::new(
                dir.path().join("openid-map.redb"),
                dir.path().join("msgid-map.redb"),
            )
            .with_app_id("12345"),
        )
        .expect("打开 idmap 存储失败"),
    );
    let vids = seed
        .iter()
        .map(|openid| {
            let (_, vuin) = store.retrieve_virtual_value(openid).expect("预置映射失败");
            vuin.to_string()
        })
        .collect();
    (Inbound::new(manager, Some(store)), vids, dir)
}

fn at_payload(content: &str, mentions: Value) -> Value {
    json!({
        "id": "M1",
        "group_id": "G1",
        "content": content,
        "timestamp": "1700000000",
        "author": {"id": SENDER_OPENID, "username": "alice"},
        "mentions": mentions,
    })
}

/// 转换一条群消息，返回 (`raw_message`, `message` 的纯文本形态)。
fn at_text(inbound: &Inbound, kind: &str, payload: &Value) -> (String, String) {
    let events = inbound
        .convert(kind, Some(payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    (message.raw_message.clone(), message.text())
}

/// 段数组形态的 `message` 段（JSON 视图）。
fn array_segments(inbound: &Inbound, kind: &str, payload: &Value) -> (Vec<Value>, String) {
    let events = inbound
        .convert(kind, Some(payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    let MessageContent::Array(segments) = &message.message else {
        panic!("array_value=true 应上报段数组，实得 {:?}", message.message);
    };
    (
        segments
            .iter()
            .map(|segment| serde_json::to_value(segment).expect("段序列化失败"))
            .collect(),
        message.raw_message.clone(),
    )
}

#[test]
fn mention_of_other_becomes_cq_at() {
    let settings = format!("{AT_BASE}  convert_other_at: true\n  remove_at: true\n");
    let (inbound, vids, _dir) = at_inbound(&settings, &[OTHER_OPENID]);
    let payload = at_payload(
        &format!("<@{BOT_MENTION}> <@{OTHER_OPENID}> 你好"),
        json!([{"id": BOT_MENTION, "is_you": true}]),
    );
    let (raw, text) = at_text(&inbound, "GROUP_AT_MESSAGE_CREATE", &payload);
    assert_eq!(raw, format!("[CQ:at,qq={}] 你好", vids[0]));
    assert_eq!(text, " 你好", "纯文本形态只剩 at 之后的正文");
}

#[test]
fn self_mention_uses_self_id_when_remove_at_is_off() {
    let settings = format!("{AT_BASE}  remove_at: false\n");
    let (inbound, _vids, _dir) = at_inbound(&settings, &[]);
    let payload = at_payload(
        &format!("<@{BOT_MENTION}> 你好"),
        json!([{"id": BOT_MENTION, "is_you": true}]),
    );
    let (raw, _) = at_text(&inbound, "GROUP_AT_MESSAGE_CREATE", &payload);
    assert_eq!(
        raw, "[CQ:at,qq=12345] 你好",
        "关闭 remove_at 时自身 @ 还原成 self_id（`use_uin ? uin : app_id`）"
    );
}

#[test]
fn self_mention_strip_follows_event_and_remove_at() {
    let content = format!("<@{BOT_MENTION}> 你好");
    let mentions = json!([{"id": BOT_MENTION, "is_you": true}]);
    for (kind, remove_at, want) in [
        ("GROUP_AT_MESSAGE_CREATE", true, "你好"),
        ("GROUP_AT_MESSAGE_CREATE", false, "[CQ:at,qq=12345] 你好"),
        // 全量群消息的 @bot 恒剥离，与 remove_at 无关
        ("GROUP_MESSAGE_CREATE", false, "你好"),
        ("GROUP_MESSAGE_CREATE", true, "你好"),
    ] {
        let settings = format!("{AT_BASE}  remove_at: {remove_at}\n");
        let (inbound, _vids, _dir) = at_inbound(&settings, &[]);
        let (raw, _) = at_text(&inbound, kind, &at_payload(&content, mentions.clone()));
        assert_eq!(raw, want, "kind={kind} remove_at={remove_at}");
    }
}

#[test]
fn mention_matching_bot_id_is_stripped_without_mention_flags() {
    let settings = format!("{AT_BASE}  remove_at: true\n");
    let (inbound, _vids, _dir) = at_inbound(&settings, &[]);
    let inbound = inbound.with_bot_id(BOT_ID);
    let payload = at_payload(&format!("<@{BOT_ID}> 你好"), json!([]));
    let (raw, _) = at_text(&inbound, "GROUP_AT_MESSAGE_CREATE", &payload);
    assert_eq!(raw, "你好", "mentions 缺失时 BotID 直等仍判为自身");
}

#[test]
fn mention_author_is_never_treated_as_self() {
    // Go `zzzz_inbound_at_order_test.go` ⑦：`is_you` 误标发送者时，发送者的 @ 既不能被
    // 当成 @bot 剥掉，也不能被映射成 bot 的 ID。
    let settings = format!("{AT_BASE}  convert_other_at: true\n  remove_at: true\n");
    let (inbound, vids, _dir) = at_inbound(&settings, &[SENDER_OPENID]);
    let payload = at_payload(
        &format!("<@{BOT_MENTION}> at检测 <@{SENDER_OPENID}>"),
        json!([
            {"id": SENDER_OPENID, "is_you": true},
            {"id": BOT_MENTION, "bot": true},
        ]),
    );
    let (raw, _) = at_text(&inbound, "GROUP_AT_MESSAGE_CREATE", &payload);
    assert_eq!(raw, format!("at检测 [CQ:at,qq={}]", vids[0]));
}

#[test]
fn unresolvable_mention_keeps_raw_text_in_place() {
    let settings = format!("{AT_BASE}  convert_other_at: true\n  remove_at: true\n");
    let (inbound, _vids, _dir) = at_inbound(&settings, &[]);
    let payload = at_payload(
        &format!("<@{BOT_MENTION}> <@{UNMAPPED_OPENID}> 中"),
        json!([{"id": BOT_MENTION, "is_you": true}]),
    );
    let (raw, _) = at_text(&inbound, "GROUP_AT_MESSAGE_CREATE", &payload);
    assert_eq!(raw, format!("<@{UNMAPPED_OPENID}> 中"), "反查失败原位保留");
}

#[test]
fn all_switches_off_keeps_content_verbatim() {
    // 他人 OpenID 已进 idmap，但 convert_other_at 关闭：不得查表、不得生成 at。
    let (inbound, _vids, _dir) = at_inbound(AT_BASE, &[OTHER_OPENID]);
    let content = format!("<@{OTHER_OPENID}> at检测 <@1234>");
    let (raw, _) = at_text(
        &inbound,
        "GROUP_AT_MESSAGE_CREATE",
        &at_payload(&content, json!([])),
    );
    assert_eq!(raw, content, "三个开关全关时正文零变化");
    assert!(
        !raw.contains("[CQ:at"),
        "convert_other_at 关闭时不得生成 at 码"
    );
}

#[test]
fn remove_prefix_value_drops_first_slash() {
    let settings = format!("{AT_BASE}  remove_prefix: true\n");
    let (inbound, _vids, _dir) = at_inbound(&settings, &[]);
    let (raw, _) = at_text(
        &inbound,
        "GROUP_AT_MESSAGE_CREATE",
        &at_payload("/指令 a/b", json!([])),
    );
    assert_eq!(raw, "指令 a/b", "只去第一个 `/`（Go `strings.Index` 口径）");
}

#[test]
fn string_form_trims_surrounding_whitespace() {
    let (inbound, _vids, _dir) = at_inbound(AT_BASE, &[]);
    let (raw, _) = at_text(
        &inbound,
        "GROUP_AT_MESSAGE_CREATE",
        &at_payload("  你好  ", json!([])),
    );
    assert_eq!(raw, "你好");
}

#[test]
fn lone_slash_and_space_survives_trim_and_prefix_removal() {
    // 字符串路径把 "/ " 统一转成 " "（Go `message_parser.go:1832`），既不再 trim 也不去 `/`。
    let settings = format!("{AT_BASE}  remove_prefix: true\n  remove_at: true\n");
    let (inbound, _vids, _dir) = at_inbound(&settings, &[]);
    let (raw, _) = at_text(
        &inbound,
        "GROUP_AT_MESSAGE_CREATE",
        &at_payload("/ ", json!([])),
    );
    assert_eq!(raw, " ");
}

#[test]
fn array_form_emits_at_segment_in_place() {
    let settings = "  app_id: 12345\n  string_ob11: true\n  native_ob11: true\n  array: true\n  convert_other_at: true\n  remove_at: true\n";
    let (inbound, vids, _dir) = at_inbound(settings, &[OTHER_OPENID]);
    let payload = at_payload(
        &format!("<@{BOT_MENTION}> <@{OTHER_OPENID}> 你好"),
        json!([{"id": BOT_MENTION, "is_you": true}]),
    );
    let (segments, raw) = array_segments(&inbound, "GROUP_AT_MESSAGE_CREATE", &payload);
    assert_eq!(
        segments,
        vec![
            json!({"type": "at", "data": {"qq": vids[0]}}),
            json!({"type": "text", "data": {"text": " 你好"}}),
        ],
        "at 段按原位顺序落段，不前移"
    );
    assert_eq!(raw, format!("[CQ:at,qq={}] 你好", vids[0]));
}

/// Go `zzzz_inbound_at_order_test.go` 的 `atStdMentions()`：bot 标 `is_you`，发送者与
/// 可反查的他人只带 id，`UNMAPPED_OPENID`（Go 的 `atOther2OpenID`）故意不入 idmap。
fn at_std_mentions() -> Value {
    json!([
        {"id": BOT_MENTION, "is_you": true},
        {"id": SENDER_OPENID},
        {"id": OTHER_OPENID},
        {"id": UNMAPPED_OPENID},
    ])
}

fn at_seg(qq: &str) -> Value {
    json!({"type": "at", "data": {"qq": qq}})
}

fn text_seg(text: &str) -> Value {
    json!({"type": "text", "data": {"text": text}})
}

/// 段数组按序拼回文本：Go `atAssertConsistency`（`:218-238`）的交叉不变式——array 与
/// string 两条路径必须表达同一序列。只拼 at / text 两类段，与 Go 的 switch 分支一致。
fn rejoin_at_text(segments: &[Value]) -> String {
    let mut out = String::new();
    for segment in segments {
        match segment["type"].as_str().expect("段必须有 type") {
            "at" => {
                let qq = segment["data"]["qq"].as_str().expect("at 段的 qq 是字符串");
                out.push_str(&format!("[CQ:at,qq={qq}]"));
            }
            "text" => out.push_str(
                segment["data"]["text"]
                    .as_str()
                    .expect("text 段的 text 是字符串"),
            ),
            _ => {}
        }
    }
    out
}

/// Go 一条子用例的共同断言。`expect` 用回读到的虚拟 ID 构造期望值——Go 侧同样是
/// `atSeedIDmap` 回读 `atSenderVID` / `atOther1VID`，不硬编码数字。
///
/// 夹具对应：`BOT_MENTION`=`atBotOpenID`、`SENDER_OPENID`=`atSenderOpenID`、
/// `OTHER_OPENID`=`atOther1OpenID`、`UNMAPPED_OPENID`=`atOther2OpenID`；自身 ID 在 Go
/// 夹具里是 `AppID = "8888"`（故 ③⑥ 的期望是 `at(8888)`），本仓配置是 `app_id: 12345`，
/// 形态相同、数值随配置。除三条硬门外，这里还钉住「上报里不残留 NUL 哨兵」。
fn go_at_case(
    name: &str,
    kind: &str,
    extra_settings: &str,
    content: &str,
    mentions: Value,
    expect: impl Fn(&[String]) -> (String, Vec<Value>),
) {
    let settings = format!(
        "  app_id: 12345\n  string_ob11: true\n  native_ob11: true\n  array: true\n{extra_settings}"
    );
    let (inbound, vids, _dir) = at_inbound(&settings, &[SENDER_OPENID, OTHER_OPENID]);
    let (want_str, want_arr) = expect(&vids);
    let (segments, raw) = array_segments(&inbound, kind, &at_payload(content, mentions));
    assert_eq!(raw, want_str, "{name}：字符串形态与 Go wantStr 不一致");
    assert_eq!(segments, want_arr, "{name}：段数组与 Go wantArr 不一致");
    assert_eq!(
        rejoin_at_text(&segments),
        raw,
        "{name}：段数组按序拼回必须逐字节等于 raw_message（Go atAssertConsistency）"
    );
    let dump = serde_json::to_string(&segments).expect("段数组可序列化");
    assert!(
        !raw.contains('\0') && !dump.contains("\\u0000"),
        "{name}：NUL 哨兵泄漏进上报: {dump}"
    );
}

/// Go `handlers/zzzz_inbound_at_order_test.go` 的 8 组入站 @ 保位用例，逐字移植。
/// wantStr / wantArr 的期望序列抄 Go `:259`、`:275`、`:291`、`:307`、`:323`、`:338`、
/// `:359`、`:374`（含文本片断里的每个空格），外加 Go `atAssertConsistency` 的交叉不变式。
#[test]
fn array_and_string_forms_match_go_inbound_at_order_cases() {
    let content_std = format!(
        "<@{BOT_MENTION}> at检测 <@{SENDER_OPENID}> <@{OTHER_OPENID}> <@{UNMAPPED_OPENID}>"
    );
    let raw_other2 = format!("<@{UNMAPPED_OPENID}>");
    let convert_and_remove = "  remove_at: true\n  convert_other_at: true\n";
    let remove_off = "  remove_at: false\n  convert_other_at: true\n";

    // ① Go `:256-269`
    go_at_case(
        "①_atbot加多他人_保位",
        "GROUP_AT_MESSAGE_CREATE",
        convert_and_remove,
        &content_std,
        at_std_mentions(),
        |v| {
            (
                format!(
                    "at检测 [CQ:at,qq={}] [CQ:at,qq={}] {raw_other2}",
                    v[0], v[1]
                ),
                vec![
                    text_seg("at检测 "),
                    at_seg(&v[0]),
                    text_seg(" "),
                    at_seg(&v[1]),
                    text_seg(&format!(" {raw_other2}")),
                ],
            )
        },
    );

    // ② Go `:271-285`
    let content = format!("前置 <@{BOT_MENTION}> 中间 <@{SENDER_OPENID}> 尾 <@{OTHER_OPENID}>");
    go_at_case(
        "②_atbot在中间_保位",
        "GROUP_AT_MESSAGE_CREATE",
        convert_and_remove,
        &content,
        at_std_mentions(),
        |v| {
            (
                format!("前置  中间 [CQ:at,qq={}] 尾 [CQ:at,qq={}]", v[0], v[1]),
                vec![
                    text_seg("前置  中间 "),
                    at_seg(&v[0]),
                    text_seg(" 尾 "),
                    at_seg(&v[1]),
                ],
            )
        },
    );

    // ③ Go `:287-301`：`remove_at=false` 时只 @bot，整条正文就一个自身 at 段
    let content = format!("<@{BOT_MENTION}>");
    go_at_case(
        "③_仅atbot_removeAt=false_转为自身段",
        "GROUP_AT_MESSAGE_CREATE",
        remove_off,
        &content,
        at_std_mentions(),
        |_| (String::from("[CQ:at,qq=12345]"), vec![at_seg("12345")]),
    );

    // ④ Go `:303-317`：反查失败的他人原位保留，其后的文本片断跟着它走
    let content = format!("<@{BOT_MENTION}> {raw_other2} 中 <@{SENDER_OPENID}>");
    go_at_case(
        "④_反查失败他人_原位保留",
        "GROUP_AT_MESSAGE_CREATE",
        convert_and_remove,
        &content,
        at_std_mentions(),
        |v| {
            (
                format!("{raw_other2} 中 [CQ:at,qq={}]", v[0]),
                vec![text_seg(&format!("{raw_other2} 中 ")), at_seg(&v[0])],
            )
        },
    );

    // ⑤ Go `:319-333`：`convert_other_at=false` 一律不产段，正文连 `<@OpenID>` 一起留 text
    let content = format!("<@{BOT_MENTION}> at检测 <@{SENDER_OPENID}> <@{OTHER_OPENID}>");
    let untouched = format!("at检测 <@{SENDER_OPENID}> <@{OTHER_OPENID}>");
    go_at_case(
        "⑤_convertOtherAt=false_原样保留在原位",
        "GROUP_AT_MESSAGE_CREATE",
        "  remove_at: true\n  convert_other_at: false\n",
        &content,
        at_std_mentions(),
        |_| (untouched.clone(), vec![text_seg(&untouched)]),
    );

    // ⑥ Go `:335-348`：`remove_at=false` ⇒ 不 trim，首个文本片断保留 @bot 后那个空格
    go_at_case(
        "⑥_removeAt=false_全部原位转换",
        "GROUP_AT_MESSAGE_CREATE",
        remove_off,
        &content_std,
        at_std_mentions(),
        |v| {
            (
                format!(
                    "[CQ:at,qq=12345] at检测 [CQ:at,qq={}] [CQ:at,qq={}] {raw_other2}",
                    v[0], v[1]
                ),
                vec![
                    at_seg("12345"),
                    text_seg(" at检测 "),
                    at_seg(&v[0]),
                    text_seg(" "),
                    at_seg(&v[1]),
                    text_seg(&format!(" {raw_other2}")),
                ],
            )
        },
    );

    // ⑦ Go `:350-369`：`is_you` 误标发送者时，发送者的 @ 既不当 @bot 剥掉也不误转
    let mentions = json!([
        {"id": SENDER_OPENID, "is_you": true},
        {"id": BOT_MENTION, "bot": true},
    ]);
    let content = format!("<@{BOT_MENTION}> at检测 <@{SENDER_OPENID}>");
    go_at_case(
        "⑦_is_you误标发送者_不丢失不误转",
        "GROUP_AT_MESSAGE_CREATE",
        convert_and_remove,
        &content,
        mentions,
        |v| {
            (
                format!("at检测 [CQ:at,qq={}]", v[0]),
                vec![text_seg("at检测 "), at_seg(&v[0])],
            )
        },
    );

    // ⑧ Go `:371-384`：全量群消息（`GROUP_MESSAGE_CREATE`）同语义保位
    go_at_case(
        "⑧_全量群消息_同语义保位",
        "GROUP_MESSAGE_CREATE",
        convert_and_remove,
        &content_std,
        at_std_mentions(),
        |v| {
            (
                format!(
                    "at检测 [CQ:at,qq={}] [CQ:at,qq={}] {raw_other2}",
                    v[0], v[1]
                ),
                vec![
                    text_seg("at检测 "),
                    at_seg(&v[0]),
                    text_seg(" "),
                    at_seg(&v[1]),
                    text_seg(&format!(" {raw_other2}")),
                ],
            )
        },
    );
}

/// Go 8 组之外的边界覆盖（P73 要求）：非 hex 占位符、连续 @ 的哨兵序号、
/// 以及「trim 先于展开」这一步的可观测后果。
#[test]
fn array_form_covers_placeholder_edge_cases() {
    // `<@all>` 之类非 hex 形态：Go `incomingAtRe = <@!?([0-9A-Fa-f]+)>` 匹配不到，
    // `MentionEveryone` 入站零消费 ⇒ 原样留 text，不产段、不报错。
    let content = format!("请 <@all> 看 <@{OTHER_OPENID}>");
    go_at_case(
        "非hex占位符_原样留text",
        "GROUP_AT_MESSAGE_CREATE",
        "  remove_at: false\n  convert_other_at: true\n",
        &content,
        json!([]),
        |v| {
            (
                format!("请 <@all> 看 [CQ:at,qq={}]", v[1]),
                vec![text_seg("请 <@all> 看 "), at_seg(&v[1])],
            )
        },
    );

    // 连续三个 @：哨兵序号按出现顺序递增，at 与 at 之间不得夹空 text 段。
    let content = format!("<@{SENDER_OPENID}><@{OTHER_OPENID}><@{SENDER_OPENID}>");
    go_at_case(
        "连续多个@_序号按出现顺序",
        "GROUP_AT_MESSAGE_CREATE",
        "  remove_at: false\n  convert_other_at: true\n",
        &content,
        json!([]),
        |v| {
            (
                format!("[CQ:at,qq={}][CQ:at,qq={}][CQ:at,qq={}]", v[0], v[1], v[0]),
                vec![at_seg(&v[0]), at_seg(&v[1]), at_seg(&v[0])],
            )
        },
    );

    // 全量群消息 + 尾部空白：Go 先 TrimSpace 再展开哨兵（`message_parser.go:2291-2306`），
    // 所以尾部空白属于「还没成段的 rest」，被 trim 吃掉 ⇒ 只剩一条 at 段。
    let content = format!("<@{SENDER_OPENID}>  ");
    go_at_case(
        "trim先于展开_尾部空白不成段",
        "GROUP_MESSAGE_CREATE",
        "  remove_at: true\n  convert_other_at: true\n",
        &content,
        json!([]),
        |v| (format!("[CQ:at,qq={}]", v[0]), vec![at_seg(&v[0])]),
    );
}

#[test]
fn array_form_keeps_whitespace_when_remove_at_is_off() {
    // Go 段路径（`ConvertToSegmentedMessage`）没有初始 trim：`remove_at=false` 的 AT 事件
    // 把 "  你好  " 原样报成 text 段，而字符串路径（先 trim）报 "你好"。
    let settings = "  app_id: 12345\n  string_ob11: true\n  native_ob11: true\n  array: true\n";
    let (inbound, _vids, _dir) = at_inbound(settings, &[]);
    let (segments, raw) = array_segments(
        &inbound,
        "GROUP_AT_MESSAGE_CREATE",
        &at_payload("  你好  ", json!([])),
    );
    assert_eq!(
        segments,
        vec![json!({"type": "text", "data": {"text": "  你好  "}})]
    );
    assert_eq!(raw, "你好");
}

#[test]
fn private_message_converts_other_mentions() {
    // 单聊在 Go 里同样走 `RevertTransformedText`（`ProcessC2CMessage.go:104`）。
    let settings = format!("{AT_BASE}  convert_other_at: true\n");
    let (inbound, vids, _dir) = at_inbound(&settings, &[OTHER_OPENID]);
    let events = inbound
        .convert(
            "C2C_MESSAGE_CREATE",
            Some(&json!({
                "id": "M2",
                "content": format!("<@{OTHER_OPENID}> hi"),
                "timestamp": "1700000000",
                "author": {"id": SENDER_OPENID}
            })),
            None,
        )
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert_eq!(message.raw_message, format!("[CQ:at,qq={}] hi", vids[0]));
}

/// `union_id = true`：群消息上报改用 `author.union_openid`（Go `ProcessGroupMessage.go:58-64`），
/// 映射仍按切换前的原始 id 写入。
#[test]
fn union_id_switch_reports_union_and_keeps_reverse_lookup() {
    let settings = BASE.replace("native_ob11: true", "native_ob11: false") + "  union_id: true\n";
    let (inbound, _dir) = inbound(&settings);
    // `UnionCache::shared()` 是进程级表：键用本用例独有的字面量，避免与其他用例互踩
    let raw = "u-p42-group-raw";
    let union = "u-p42-group-union";
    let payload = json!({
        "id": "M42",
        "group_id": "G42",
        "content": "hi",
        "author": {"id": raw, "union_openid": union}
    });

    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert_eq!(message.user_id, Ob11Id::str(union), "上报身份是 union");
    assert_eq!(
        message.extra.get("real_user_id"),
        Some(&Value::String(union.to_owned())),
        "Go 先 `data.Author.ID = UnionOpenID` 再赋 RealUserID（`:244`）"
    );
    assert_eq!(
        message.extra.get("platform"),
        Some(&Value::String("unionqq".to_owned())),
        "Go `platform = \"unionqq\"`（`:61`）"
    );
    assert_eq!(
        UnionCache::shared().id(union).as_deref(),
        Some(raw),
        "反查仍是原始 OpenID：映射在切换之前写入"
    );
}

/// `union_id = false`（不写该键）：上报零变化，但映射照写。
#[test]
fn union_id_off_keeps_raw_id_but_still_caches_the_pair() {
    let settings = BASE.replace("native_ob11: true", "native_ob11: false");
    let (inbound, _dir) = inbound(&settings);
    let raw = "u-p42-off-raw";
    let union = "u-p42-off-union";
    let payload = json!({
        "id": "M42",
        "group_id": "G42",
        "content": "hi",
        "author": {"id": raw, "union_openid": union}
    });

    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert_eq!(message.user_id, Ob11Id::str(raw));
    assert_eq!(
        message.extra.get("real_user_id"),
        Some(&Value::String(raw.to_owned()))
    );
    assert_eq!(
        message.extra.get("platform"),
        Some(&Value::String("qq".to_owned()))
    );
    assert_eq!(
        UnionCache::shared().union(raw).as_deref(),
        Some(union),
        "关闭切换不影响建映射"
    );
}

/// `union_id: true` + `string_action: true`：echo 的懒 message_id **群 × 用户**键必须是切换后
/// 的 union id。Go `ProcessGroupMessage.go:302` 读的是 `data.Author.ID`，而它在 `:60` 已被改成
/// `union_openid`；用原始 OpenID 去查必须查不到。
#[test]
fn union_id_switch_moves_the_echo_lazy_key_to_union() {
    let settings = BASE.replace("native_ob11: true", "native_ob11: false")
        + "  union_id: true\n  string_action: true\n";
    let (state, _dir) = support::state(&settings);
    // echo 是内存表，`Inbound::from_state` 只从 state 里取；用例自备一份，不碰进程级实例。
    let echo = Arc::new(EchoStore::new());
    let inbound = Inbound::from_state(&state.with_echo(echo.clone()));
    let raw = "u-p42-echo-raw";
    let union = "u-p42-echo-union";
    let payload = json!({
        "id": "M43",
        "group_id": "G43",
        "content": "hi",
        "author": {"id": raw, "union_openid": union}
    });

    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(_) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };

    assert_eq!(
        echo.get_lazy_messages_id_v2("G43", union),
        "M43",
        "键是切换后的 union（Go `ProcessGroupMessage.go:302` 读 `data.Author.ID`）"
    );
    assert_eq!(
        echo.get_lazy_messages_id_v2("G43", raw),
        gensokyo_storage::echo::DEFAULT_MESSAGE_ID,
        "原始 OpenID 键必须为空（回落默认值），说明键确实跟着切换走了"
    );
}

/// 登记差异：`union_id` 打开但 `author.union_openid` 为空时，Go 会无条件把 `author.id`
/// 置空（`ProcessGroupMessage.go:60`），这里保留原 id——不产出空 ID 事件。
#[test]
fn union_id_on_without_union_openid_keeps_raw_id() {
    let settings = BASE.replace("native_ob11: true", "native_ob11: false") + "  union_id: true\n";
    let (inbound, _dir) = inbound(&settings);
    let raw = "u-p42-empty-raw";
    let payload = json!({
        "id": "M42",
        "group_id": "G42",
        "content": "hi",
        "author": {"id": raw}
    });

    let events = inbound
        .convert("GROUP_AT_MESSAGE_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Message(message) = &events[0] else {
        panic!("应为 message 事件，实得 {events:?}");
    };
    assert_eq!(message.user_id, Ob11Id::str(raw), "不空置");
    assert_eq!(
        message.extra.get("real_user_id"),
        Some(&Value::String(raw.to_owned()))
    );
}

fn interaction_payload(member_openid: &str) -> Value {
    json!({
        "id": "i-42",
        "event_id": "e-42",
        "type": 11,
        "chat_type": 1,
        "group_openid": "G42",
        "group_member_openid": member_openid,
        "data": {
            "name": "按钮",
            "type": 9,
            "resolved": {"button_data": "/菜单"}
        }
    })
}

/// `union_id` 的 inline search 读点（Go `ProcessInlineSearch.go:106-119`）：只把回显的
/// `data.group_member_openid` 换成 union。`fromuid` 在 `:39`（替换之前）取值，所以
/// `user_id` / `real_user_id` 仍是原始 OpenID——这是 Go 的实际行为，不是漏做。
#[test]
fn interaction_union_read_point_rewrites_only_the_echoed_group_member_openid() {
    let raw = "u-p42-interaction-raw";
    let union = "u-p42-interaction-union";
    UnionCache::shared().store(raw, union);

    let settings = BASE.replace("native_ob11: true", "native_ob11: false") + "  union_id: true\n";
    let (on, _dir) = inbound(&settings);
    let payload = interaction_payload(raw);
    let events = on
        .convert("INTERACTION_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice 事件，实得 {events:?}");
    };
    assert_eq!(
        notice.user_id,
        Some(Ob11Id::str(raw)),
        "fromuid 在 union 替换之前取值"
    );
    assert_eq!(
        notice.extra.get("real_user_id"),
        Some(&Value::String(raw.to_owned()))
    );
    assert_eq!(notice.extra["data"]["group_member_openid"], json!(union));

    // 缓存未命中：保持原值
    let miss = "u-p42-interaction-miss";
    let events = on
        .convert("INTERACTION_CREATE", Some(&interaction_payload(miss)), None)
        .expect("转换失败");
    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice 事件，实得 {events:?}");
    };
    assert_eq!(notice.extra["data"]["group_member_openid"], json!(miss));

    // `union_id` 关闭：零变化
    let (off, _off_dir) = inbound(&BASE.replace("native_ob11: true", "native_ob11: false"));
    let events = off
        .convert("INTERACTION_CREATE", Some(&payload), None)
        .expect("转换失败");
    let Event::Notice(notice) = &events[0] else {
        panic!("应为 notice 事件，实得 {events:?}");
    };
    assert_eq!(notice.extra["data"]["group_member_openid"], json!(raw));
    assert_eq!(notice.user_id, Some(Ob11Id::str(raw)));
}
