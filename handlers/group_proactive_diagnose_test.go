package handlers

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/errs"
)

func TestIsProactiveDenied(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"40034105", errors.New(`request failed: {"code":40034105,"message":"主动消息发送失败，无权限"}`), true},
		{"botgo 真实形态", errs.New(400, `{"code":40034105,"message":"主动消息发送失败，无权限"}`, "trace-abc"), true},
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

func TestShouldDiagnoseProactive(t *testing.T) {
	proactiveDiagMu.Lock()
	proactiveDiagLast = make(map[string]time.Time)
	proactiveDiagMu.Unlock()
	t.Cleanup(func() {
		proactiveDiagMu.Lock()
		proactiveDiagLast = make(map[string]time.Time)
		proactiveDiagMu.Unlock()
	})

	base := time.Now()
	const group = "should-diagnose-ttl-group"
	if !shouldDiagnose(group, base) {
		t.Fatal("首次诊断应放行")
	}
	if shouldDiagnose(group, base.Add(5*time.Second)) {
		t.Error("TTL 内（5s）重复诊断应被去重")
	}
	if !shouldDiagnose(group, base.Add(proactiveDiagTTL+time.Second)) {
		t.Error("超过 TTL（11s）应重新放行")
	}

	const other = "should-diagnose-other-group"
	if !shouldDiagnose(other, base.Add(5*time.Second)) {
		t.Error("不同群不应被其他群的 TTL 去重")
	}
}

func TestProactiveDeniedHint(t *testing.T) {
	disabled := proactiveDeniedHint(&dto.BotInGroupState{
		AllowProactiveMsg: false,
		MemberRole:        "member",
		RecvMsgSetting:    "only_mention",
	}, nil)
	for _, want := range []string{"[40034105]", "allow_proactive_msg=false", "member_role=member", "recv_msg_setting=only_mention", "群主需用最新版手机QQ", "get_group_bot_state"} {
		if !strings.Contains(disabled, want) {
			t.Errorf("allow_proactive_msg=false 态缺少 %q: %s", want, disabled)
		}
	}

	enabled := proactiveDeniedHint(&dto.BotInGroupState{
		AllowProactiveMsg: true,
		MemberRole:        "owner",
		RecvMsgSetting:    "all",
	}, nil)
	for _, want := range []string{"allow_proactive_msg=true", "member_role=owner", "recv_msg_setting=all", "trace_id"} {
		if !strings.Contains(enabled, want) {
			t.Errorf("allow_proactive_msg=true 态缺少 %q: %s", want, enabled)
		}
	}
	if strings.Contains(enabled, "群主需用") {
		t.Errorf("allow_proactive_msg=true 态不应再拼群主建议: %s", enabled)
	}

	queryFailed := proactiveDeniedHint(nil, errors.New("11253 应用无接口访问权限"))
	for _, want := range []string{"[40034105]", "查询失败", "11253"} {
		if !strings.Contains(queryFailed, want) {
			t.Errorf("查询失败态缺少 %q: %s", want, queryFailed)
		}
	}
	if strings.Contains(queryFailed, "群主需用") {
		t.Errorf("查询失败态不应再拼群主建议: %s", queryFailed)
	}
}
