# send_private_msg_wakeup

> 🧪 **测试插件**：[gsk-wakeup](https://github.com/Te-River/Gensokyo-NewQQ-Test-plugins/tree/main/gsk-wakeup) — 发送「召回测试」体验

## 说明

向用户发送 C2C 召回消息。发送时会设置 `is_wakeup=true`。

范围：`私聊 (C2C)`

## 请求参数

与 `send_private_msg` 一致：

| 参数 | 类型 | 说明 |
|------|------|------|
| `user_id` | string | 目标用户 OpenID；如果不是 32 位 OpenID，会先尝试按虚拟用户 ID 反查。 |
| `message` | array/string | 消息内容，支持文本、图片、Markdown 等 |

无法反查为 32 位 OpenID 时，请求会停止发送。

## 返回方式

推送一个伪造的 `notice` 事件：

```json
{
    "post_type": "notice",
    "notice_type": "c2c_wakeup_resp",
    "user_id": 虚拟数字ID,
    "real_user_id": "32位OpenID",
    "status": "success",
    "message_id": "xxx",
    "self_id": 123456,
    "time": 1700000000
}
```

`message_id`（失败时缺失）、`error_msg`（成功时缺失）与 `real_user_id` 都是 `omitempty`，实际帧里不出现的键即该字段为空；失败帧为 `status:"failed"` + `error_msg:"<官方错误>"`（`handlers/send_private_msg_wakeup.go:19-31`、`:400-408`）。

## action 回执

notice 之外，本 action **另有一条 action 回执**（两条独立下发，notice 不是回执）：

| 结果 | 回执 |
|------|------|
| 成功 | `{"status": "ok", "retcode": 0}`（字面量，无 `data` / `message` / `echo` 键，`handlers/send_private_msg_wakeup.go:342`） |
| 参数错误（缺 `user_id` / 反查不到 OpenID） | `retcode:1400`、`status:"failed"`、`data:null`、`echo` 原样（`handlers/send_private_msg_wakeup.go:44`、`:55`） |
| 消息构造/上传失败（图文·文本·富媒体断言、上传图片） | `retcode:1500`（`sendFailRetCode`）、`data:null`，文案如 `图文消息生成失败: 消息类型不匹配`（`:141`、`:149`） |
| 上游发送失败 | `retcode:1500`、`status:"failed"`、`data:null`、`echo` 原样，`message` 为 `召回消息发送失败: <官方错误>`（`handlers/send_private_msg_wakeup.go:338-340`） |

- 上游失败时 **notice 仍会推一条**（`status:"failed"` + `error_msg`，`handlers/send_private_msg_wakeup.go:400-408`），随后才回 1500 失败回执；一次请求只回一条 action 回执。
- 全部场景都跳过（纯 `[CQ:active]`/`[CQ:wakeup]` 无实际内容）时也会发一次纯唤醒请求并推 notice（`:320-336`）。

## nonebot2 示例

```python
from nonebot import on_command
from nonebot.adapters.onebot.v11 import Bot, Event

@on_command("wakeup").handle()
async def _(bot: Bot, event: Event):
    await bot.call_api(
        "send_private_msg_wakeup",
        user_id="目标用户OpenID或虚拟用户ID",
        message="这是一条 C2C 召回消息"
    )
```
