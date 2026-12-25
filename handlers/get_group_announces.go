package handlers

import (
	"context"

	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

func init() {
	callapi.RegisterHandler("get_group_announces", GetGroupAnnounces)
}

// GetGroupAnnounces 获取群公告列表（官方 GET /v2/groups/{group_openid}/announces，
// 入群须知仅在首页返回且排在最前）。
// params: group_id(必选,虚拟/真实群ID), cursor(可选,分页游标,空串为首页), limit(可选,单页数量,默认10,最大50)
func GetGroupAnnounces(client callapi.Client, api openapi.OpenAPI, apiv2 openapi.OpenAPI, message callapi.ActionMessage) (string, error) {
	groupID := paramsID(message.Params.GroupID)
	if groupID == "" {
		mylog.Printf("get_group_announces: 缺少 group_id")
		return sendActionResult(client, message, "group_id 不能为空", sendParamRetCode)
	}

	// 反查真实 OpenID（32 位原生 OpenID 直接使用）
	groupOpenID, err := resolveGroupOpenID(groupID)
	if err != nil {
		mylog.Printf("get_group_announces: %v", err)
		return sendActionResult(client, message, "无法反查群 OpenID", 100)
	}

	cursor := message.Params.Cursor
	limit := message.Params.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		mylog.Printf("get_group_announces: limit=%d 超过官方上限 50,已截断", limit)
		limit = 50
	}

	list, err := apiv2.GetGroupAnnounces(context.TODO(), groupOpenID, cursor, limit)
	if err != nil {
		mylog.Printf("get_group_announces: 获取群公告失败: %v", err)
		return sendActionResult(client, message, err.Error(), 100)
	}

	announces := list.Announces
	if announces == nil {
		announces = []dto.GroupAnnouncement{}
	}
	data := struct {
		Announces  []dto.GroupAnnouncement `json:"announces"`
		NextCursor string                  `json:"next_cursor"`
	}{
		Announces:  announces,
		NextCursor: list.NextCursor,
	}
	mylog.Printf("get_group_announces: group=%s announces=%d next_cursor=%q", groupOpenID, len(list.Announces), list.NextCursor)
	return sendActionResultWithData(client, message, data)
}
