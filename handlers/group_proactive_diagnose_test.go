package handlers

import (
	"errors"
	"strings"
	"testing"

	"github.com/tencent-connect/botgo/dto"
)

func TestIsProactiveDenied(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"40034105", errors.New(`request failed: {"code":40034105,"message":"主动消息发送失败，无权限"}`), true},
		{"22009", errors.New(`request failed: {"code":22009,"message":"频控"}`), false},
		{"40034100", errors.New(`request failed: {"code":40034100,"message":"主动消息发送超过频控限制"}`), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := isProactiveDenied(c.err); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestProactiveDeniedHint(t *testing.T) {
	disabled := proactiveDeniedHint(&dto.BotInGroupState{
		AllowProactiveMsg: false,
		MemberRole:        "member",
		RecvMsgSetting:    "only_mention",
	}, nil)
	for _, want := range []string{"[40034105]", "allow_proactive_msg=false", "member_role=member", "recv_msg_setting=only_mention", "get_group_bot_state"} {
		if !strings.Contains(disabled, want) {
			t.Errorf("allow_proactive_msg=false 态缺少 %q: %s", want, disabled)
		}
	}

	enabled := proactiveDeniedHint(&dto.BotInGroupState{
		AllowProactiveMsg: true,
		MemberRole:        "owner",
		RecvMsgSetting:    "all",
	}, nil)
	for _, want := range []string{"allow_proactive_msg=true", "member_role=owner", "recv_msg_setting=all"} {
		if !strings.Contains(enabled, want) {
			t.Errorf("allow_proactive_msg=true 态缺少 %q: %s", want, enabled)
		}
	}

	queryFailed := proactiveDeniedHint(nil, errors.New("11253 应用无接口访问权限"))
	for _, want := range []string{"[40034105]", "查询失败", "11253"} {
		if !strings.Contains(queryFailed, want) {
			t.Errorf("查询失败态缺少 %q: %s", want, queryFailed)
		}
	}
}
