package Processor

import (
	"context"
	"errors"
	"time"

	"github.com/hoshinonyaruko/gensokyo/adapter/onebot"
	"github.com/hoshinonyaruko/gensokyo/adapter/qq"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/internal/application/inbound"
	"github.com/hoshinonyaruko/gensokyo/internal/domain/event"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/webui"
	"github.com/tencent-connect/botgo/dto"
)

// 入站新链的装配件；由 SetInbound 注入，未注入时回退 legacy 广播（生产侧 bootstrap fail-fast 保证注入）。
var (
	inboundNormalizer inbound.EventNormalizer
	inboundPublisher  inbound.EventPublisher
)

// errInboundNotConfigured 表示 SetInbound 尚未调用，入站新链未注入时回退 legacy 广播。
var errInboundNotConfigured = errors.New("Processor: inbound new path not configured (SetInbound not called)")

// qqNormalizerConfig 委托旧 config 包 getter：每次调用读当前值，
// 与 legacy 入站保持同一热重载语义（adapter/qq 不直接依赖 config 包）。
type qqNormalizerConfig struct{}

func (qqNormalizerConfig) ConvertOtherAt() bool { return config.GetConvertOtherAt() }
func (qqNormalizerConfig) UseUin() bool         { return config.GetUseUin() }
func (qqNormalizerConfig) UinStr() string       { return config.GetUinStr() }
func (qqNormalizerConfig) AppIDStr() string     { return config.GetAppIDStr() }

// SetInbound 装配入站新路径（Normalizer + Publisher + BroadcastSender）。
// 由 bootstrap（main.go）在构造 Processors 后调用一次；未调用时入站新链未注入，回退 legacy 广播。
func SetInbound(p *Processors) {
	if p == nil {
		return
	}
	inboundNormalizer = qq.NewNormalizer(qqNormalizerConfig{}, handlers.IsSelfAtID, func() string { return handlers.AppID })
	inboundPublisher = onebot.NewPublisher(onebot.NewBroadcastSender(p), config.GetArrayValue())
}

// dispatchInbound 分派入站上报路径：Normalize → Publisher.Publish；
// payload 为 legacy 构造的上报 map（逐字节复用）。
// Normalizer 未覆盖的事件类型（及 SetInbound 未调用时）回退 legacyBroadcast。
func (p *Processors) dispatchInbound(data interface{}, payload map[string]interface{}, legacyBroadcast func()) {
	ev, err := p.normalizeInbound(data)
	if err != nil {
		// 未覆盖的事件类型（inline search / join request / reject / friend 等）回退 legacy 广播。
		legacyBroadcast()
		return
	}
	ev.Payload = payload
	go p.publishInbound(ev)
}

// dispatchGroupMember 处理群成员变动事件（DTO 无 add/remove 判别字段，需显式 eventType）。
func (p *Processors) dispatchGroupMember(data *dto.GroupMemberEvent, eventType string, payload map[string]interface{}, legacyBroadcast func()) {
	p.dispatchInbound(&qq.MemberEvent{Data: data, EventType: eventType}, payload, legacyBroadcast)
}

// BroadcastInbound 把入站 payload 广播到全部传输通道（反向 WS / 正向 WS / HTTP POST），
// 复用 legacy BroadcastMessageToAll 的通道覆盖，保证 new 路径与 legacy 送达一致。
func (p *Processors) BroadcastInbound(message map[string]interface{}) error {
	return p.BroadcastMessageToAll(message, p.Apiv2, nil)
}

// BroadcastInboundWithRaw 同 BroadcastInbound，但携带原始 QQ DTO：
// 全通道失败时 BroadcastMessageToAll 的 downtime 兜底依赖 data 的类型断言（Processor.go:370-395）。
func (p *Processors) BroadcastInboundWithRaw(message map[string]interface{}, data interface{}) error {
	return p.BroadcastMessageToAll(message, p.Apiv2, data)
}

func (p *Processors) normalizeInbound(data interface{}) (event.DomainEvent, error) {
	if inboundNormalizer == nil {
		return event.DomainEvent{}, errInboundNotConfigured
	}
	return inboundNormalizer.Normalize(data)
}

func (p *Processors) publishInbound(ev event.DomainEvent) {
	if inboundPublisher == nil {
		return
	}
	if err := inboundPublisher.Publish(context.Background(), ev); err != nil {
		mylog.Errorf("[arch] inbound publish failed: %v", err)
	}
}

// recordInboundHistory 把入站文本消息旁路写入消息台会话历史（direction=in）。
// 只读钩子：异步落库、失败仅记日志，不改动也不阻塞既有转发链路。
// ts 在调用线程（接收时刻）取得后传入，避免 goroutine 调度倒序致同毫秒记录逆序。
func recordInboundHistory(targetType, target, content string) {
	if target == "" || content == "" {
		return
	}
	ts := time.Now().UnixMilli()
	go func() {
		if err := webui.RecordInboundMessage(targetType, target, content, ts); err != nil {
			mylog.Errorf("[webui] 记录入站会话历史失败 target_type=%s target=%s: %v", targetType, target, err)
		}
	}()
}
