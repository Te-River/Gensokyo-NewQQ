package main

import (
	"testing"

	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/tencent-connect/botgo/event"
)

func TestDisableWSKeepsWebhookEventHandlerRegistration(t *testing.T) {
	savedHandlers := event.DefaultHandlers
	t.Cleanup(func() { event.DefaultHandlers = savedHandlers })
	settings := &structs.Settings{DisableWS: true}
	if shouldStartQQGateway(settings) {
		t.Fatal("disable_ws=true must skip the QQ Gateway WebSocket")
	}
	if !shouldStartQQGateway(&structs.Settings{}) {
		t.Fatal("disable_ws defaults to false and must preserve the existing Gateway behavior")
	}

	intent, enabled := registerTextIntentHandlers([]string{
		"GroupMessageEventHandler",
		"GroupATMessageEventHandler",
	})
	if intent == 0 {
		t.Fatal("group message handlers must still contribute registered intents")
	}
	if !enabled["GroupMessageEventHandler"] || !enabled["GroupATMessageEventHandler"] {
		t.Fatalf("configured handlers were not registered: %#v", enabled)
	}
	if event.DefaultHandlers.GroupMessage == nil || event.DefaultHandlers.GroupATMessage == nil {
		t.Fatal("disable_ws must leave both webhook-dispatched group handlers registered")
	}
}
