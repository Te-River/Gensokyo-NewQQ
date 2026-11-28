# 获取机器人分享链接

> 🧪 **测试插件**：[gsk-robot_share_link](https://github.com/Te-River/Gensokyo-NewQQ-Test-plugins/tree/main/gsk-robot_share_link) — 发送「分享链接」体验

## 说明

调用 QQ API 生成机器人资料页的分享链接，结果通过 `notice` 事件推送回客户端。

## 请求参数

| 参数 | 类型 | 说明 |
|------|------|------|
| `callback_data` | string | 透传参数，会在返回的 notice 中带回，用于区分请求 |

## 返回方式

先推送一个伪造的 `notice` 事件（链接本体在这里），**再补发一条 action 回执**——分发层丢弃 handler 返回值，回执必须由 handler 自己发出，否则客户端只能等到超时（`handlers/get_robot_share_link.go:72-81`）。

```json
{
    "post_type": "notice",
    "notice_type": "share_link_generated",
    "url": "https://qun.qq.com/...",
    "callback_data": "你传的透传参数",
    "self_id": 123456,
    "time": 1700000000
}
```

| 结果 | 下发内容 |
|------|----------|
| 成功 | 一条 `share_link_generated` notice + 一条**空对象回执** `{}`（不带 `retcode` / `status` / `data` / `echo`，`handlers/get_robot_share_link.go:75-81`） |
| 上游失败（`GenerateURLLink` 返回错误） | **不推 notice**，只回 `retcode:1500` / `status:"failed"` / `data:null` / `message:"生成分享链接失败: <官方错误>"` / `echo` 原样（`handlers/get_robot_share_link.go:45-49`；用例 `handlers/get_robot_share_link_test.go:83-105`） |

> ⚠️ 成功回执是空对象，插件不要按 `retcode == 0` 判断成败——链接本体以 notice 的 `url` 为准。

## nonebot2 示例

```python
from nonebot import on_command
from nonebot.adapters.onebot.v11 import Bot, Event

@on_command("share_link").handle()
async def _(bot: Bot, event: Event):
    await bot.call_api("get_robot_share_link", callback_data="my_link_1")
```

在 bot 的 `notice` 事件处理器中接收结果：

```python
from nonebot import on_notice
from nonebot.adapters.onebot.v11 import PokeNotifyEvent

@on_notice().handle()
async def _(event: PokeNotifyEvent):
    if event.notice_type == "share_link_generated":
        url = event.url
        await event.finish(f"分享链接已生成：{url}")
```
