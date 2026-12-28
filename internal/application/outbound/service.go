package outbound

import (
	"context"
	"time"
)

// SendResult 发送结果。
type SendResult struct {
	MessageID string
}

// OutboundConfig 出站服务需要的子配置（P11.3：Service 只接受需要的子配置，
// 而非全局 Settings；由 bootstrap 从 Snapshot 提取注入）。
type OutboundConfig struct {
	// FallbackToPassive 全局默认：主动失败时是否回退被动补发。
	FallbackToPassive bool
}

// OutboundService 统一出站发送服务。
// 群聊/私聊/raw/wakeup 的差异由 DeliveryPolicy + QQ Adapter 承担，此处只有一条主链。
type OutboundService struct {
	sender QQSender
	retry  RetryPolicy
	// fallbackToPassive 全局默认回退（可由 DeliveryPolicy 覆盖）。
	fallbackToPassive bool
}

// NewService 创建出站服务（默认配置）。
func NewService(sender QQSender, retry RetryPolicy) *OutboundService {
	return NewServiceWithConfig(sender, retry, OutboundConfig{})
}

// NewServiceWithConfig 创建出站服务（构造注入子配置）。
func NewServiceWithConfig(sender QQSender, retry RetryPolicy, cfg OutboundConfig) *OutboundService {
	return &OutboundService{
		sender:            sender,
		retry:             retry,
		fallbackToPassive: cfg.FallbackToPassive,
	}
}

// Send 发送一条出站指令。
// 流程：Build → Send → Classify error → RetryPolicy → retry / fallback / fail
func (s *OutboundService) Send(ctx context.Context, cmd OutboundCommand) (SendResult, error) {
	msg := cmd.Message
	// Reply 已包含在 cmd.Message.Reply（发送行为独立于消息内容）

	// lastID 保留最后一次非空的 QQ message_id：重试中/最终失败时仍回传，
	// 供上层 rememberLatestBotGroupMessageInGroup 记录（legacy send_group_msg.go:504/715）。
	var lastID string
	for attempt := 0; ; attempt++ {
		res, err := s.sender.Send(ctx, cmd.Target, msg)
		if res.MessageID != "" {
			lastID = res.MessageID
		}
		if err == nil {
			return SendResult{MessageID: res.MessageID}, nil
		}
		// 非幂等保护：只有显式标记 RetrySafe（幂等/携带平台去重凭据）的指令才允许自动重试；
		// 普通消息发送超时后重试可能重复发送。
		if !cmd.Delivery.RetrySafe || !s.retry.ShouldRetry(err, attempt) {
			return SendResult{MessageID: lastID}, err
		}
		backoff := s.retry.Backoff(attempt)
		if backoff <= 0 {
			continue
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return SendResult{MessageID: lastID}, ctx.Err()
		}
	}
}
