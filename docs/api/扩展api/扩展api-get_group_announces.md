# `get_group_announces`

范围：`q群 (Group Chat)`

获取指定群的群公告列表（QQ 官方 v2 接口 `GET /v2/groups/{group_openid}/announces`，限流 30QPS）。入群须知（`type=instruction`）仅在首页返回且排在最前。

## 参数

| 参数 | 类型 | 必填 | 说明 |
|------|------|:----:|------|
| `group_id` | string/int | 是 | 群虚拟 ID 或实际 Group OpenID（32 位原生 OpenID 直接使用，非 32 位经 idmap 反查）。 |
| `cursor` | string | 否 | 分页游标，空串或缺省为首页；取自上一次响应的 `next_cursor`。 |
| `limit` | int | 否 | 单页数量，默认 10，官方上限 50（超出截断并记录警告日志）。 |

## 返回

`data` 字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `announces` | array | 公告列表；上游返回 nil 时统一转成 `[]`。 |
| `next_cursor` | string | 下一页游标；空串表示无更多。 |

`announces[]` 元素（`GroupAnnouncement`）：

| 字段 | 类型 | 说明 |
|------|------|------|
| `content` | string | 公告内容。 |
| `publish_time` | string | 发布时间（RFC3339）。 |
| `pinned` | bool | 是否置顶。 |
| `publisher_openid` | string | 发布者 OpenID。 |
| `publisher_name` | string | 发布者名称。 |
| `read_count` | int | 阅读数。 |
| `images` | array | 公告图片（字符串数组）。 |
| `type` | string | 公告类型：`announcement` 公告 / `instruction` 入群须知。 |

> ⚠️ 官方响应结构与 `cursor` 格式尚未完全核验，**待联调确认**；以上字段以 fork 的 `GetGroupAnnounces` 实现为准。

错误码：`11253` 应用无接口访问权限（该接口仅白名单机器人可用）；缺少 `group_id` 回 `retcode:1400`，群 OpenID 反查失败或上游调用失败回 `retcode:100`。

## 示例

```json
{
  "action": "get_group_announces",
  "params": {
    "group_id": 870389197
  }
}
```

响应 `data`（值为示例，官方结构待联调确认）：

```json
{
  "announces": [
    {
      "content": "示例公告内容",
      "publish_time": "2026-12-01T10:00:00+08:00",
      "pinned": true,
      "publisher_openid": "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
      "publisher_name": "群主",
      "read_count": 42,
      "images": [],
      "type": "announcement"
    }
  ],
  "next_cursor": ""
}
```

## nonebot2 示例

```python
from nonebot import on_command
from nonebot.adapters.onebot.v11 import Bot, Event

@on_command("announces").handle()
async def _(bot: Bot, event: Event):
    data = await bot.call_api("get_group_announces", group_id=event.group_id)
    lines = [item["content"] for item in data.get("announces", [])]
    await event.finish("\n".join(lines) if lines else "本群暂无公告")
```
