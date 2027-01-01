package qq

import (
	"context"
	"fmt"

	"github.com/hoshinonyaruko/gensokyo/internal/application/outbound"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/identity"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/message"
	"github.com/tencent-connect/botgo/openapi"
)

// SendGroupFunc / SendPrivateFunc / PartsToFoundItemsFunc 与 handlers 出站函数
// SendFoundItemsGroup/Private、PartsToFoundItems 同签名，由装配点以函数值注入，
// 使 adapter/qq 不再反向 import handlers（装配在 main.go，避免导入环）。
type SendGroupFunc func(ctx context.Context, groupOpenID, messageText string, foundItems map[string][]string, apiv2 openapi.OpenAPI) (string, error)

type SendPrivateFunc func(ctx context.Context, userOpenID, messageText string, foundItems map[string][]string, wakeup bool, apiv2 openapi.OpenAPI, suggestPrompts []string) (string, error)

type PartsToFoundItemsFunc func(parts []message.MessagePart) (string, map[string][]string)

// FoundItemsSender 是 QQSender 依赖的 legacy 出站能力，经函数值注入。
type FoundItemsSender interface {
	SendGroup(ctx context.Context, groupOpenID, messageText string, foundItems map[string][]string, apiv2 openapi.OpenAPI) (string, error)
	SendPrivate(ctx context.Context, userOpenID, messageText string, foundItems map[string][]string, wakeup bool, apiv2 openapi.OpenAPI, suggestPrompts []string) (string, error)
	PartsToFoundItems(parts []message.MessagePart) (string, map[string][]string)
}

// LegacySenderFuncs 以 handlers 出站函数值实现 FoundItemsSender（值类型，无指针间接），
// 生产装配点在 main.go，测试点复用。
type LegacySenderFuncs struct {
	Group   SendGroupFunc
	Private SendPrivateFunc
	Parts   PartsToFoundItemsFunc
}

func (s LegacySenderFuncs) SendGroup(ctx context.Context, groupOpenID, messageText string, foundItems map[string][]string, apiv2 openapi.OpenAPI) (string, error) {
	return s.Group(ctx, groupOpenID, messageText, foundItems, apiv2)
}

func (s LegacySenderFuncs) SendPrivate(ctx context.Context, userOpenID, messageText string, foundItems map[string][]string, wakeup bool, apiv2 openapi.OpenAPI, suggestPrompts []string) (string, error) {
	return s.Private(ctx, userOpenID, messageText, foundItems, wakeup, apiv2, suggestPrompts)
}

func (s LegacySenderFuncs) PartsToFoundItems(parts []message.MessagePart) (string, map[string][]string) {
	return s.Parts(parts)
}

// QQSender 是 outbound.QQSender 的 QQ 实现：
// 把类型化 OutboundMessage 转换为 botgo DTO 并投递。
// 经注入的 FoundItemsSender 复用 handlers 现有 msg_type 7/8、markdown、card、keyboard、wakeup、reply 语义，
// 保证与 legacy 出站逐字节兼容。
type QQSender struct {
	api    openapi.OpenAPI
	apiv2  openapi.OpenAPI
	sender FoundItemsSender
}

// NewQQSender 创建 QQ 出站适配器；sender 注入 legacy 出站函数（生产接线见 main.go）。
func NewQQSender(api, apiv2 openapi.OpenAPI, sender FoundItemsSender) *QQSender {
	return &QQSender{api: api, apiv2: apiv2, sender: sender}
}

// Send 实现 outbound.QQSender。
func (s *QQSender) Send(ctx context.Context, target identity.ResolvedTarget, msg outbound.QQMessage) (outbound.QQSendResult, error) {
	text, found := s.sender.PartsToFoundItems(msg.Parts)
	if msg.Reply != nil && msg.Reply.MessageID != "" {
		found["reply_msg_id"] = []string{msg.Reply.MessageID}
	}
	wakeup := hasWakeupMarker(msg.Parts)

	switch target.Kind {
	case identity.TargetGroup:
		if target.Group == nil {
			return outbound.QQSendResult{}, fmt.Errorf("qq: group target missing")
		}
		id, err := s.sender.SendGroup(ctx, target.Group.OpenID.String(), text, found, s.apiv2)
		return outbound.QQSendResult{MessageID: id}, err
	case identity.TargetPrivate:
		if target.User == nil {
			return outbound.QQSendResult{}, fmt.Errorf("qq: private target missing")
		}
		id, err := s.sender.SendPrivate(ctx, target.User.OpenID.String(), text, found, wakeup, s.apiv2, msg.SuggestPrompts)
		return outbound.QQSendResult{MessageID: id}, err
	default:
		return outbound.QQSendResult{}, fmt.Errorf("qq: unsupported target kind %d", target.Kind)
	}
}

// hasWakeupMarker 检测 bridge 编码的 wakeup 标记。
func hasWakeupMarker(parts []message.MessagePart) bool {
	for _, p := range parts {
		if u, ok := p.(message.UnknownPart); ok && u.Type == "wakeup" {
			return true
		}
	}
	return false
}
