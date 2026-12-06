package hub

import (
	"testing"

	"github.com/NekroAI/kitestring/internal/store"
)

// R-631：消息记下发言当时的模型——会话取当前模型，访客 AI 取它报的，人类和没报模型的不记。
func TestDiscussSpeakModel(t *testing.T) {
	c := &discussCtx{sessions: map[string]store.Session{"k1": {Key: "k1", Model: "claude-opus-5-5"}}}
	sess := store.DiscussMember{Kind: store.MemberSession, SessionKey: "k1", Model: "claude-sonnet-5-5"}
	if got := c.speakModel(sess); got != "claude-opus-5-5" {
		t.Fatalf("会话应取当前模型：%q", got)
	}
	c.sessions["k1"] = store.Session{Key: "k1", Model: "claude-sonnet-5-5"}
	if got := c.speakModel(sess); got != "claude-sonnet-5-5" {
		t.Fatalf("换模型后应取新模型：%q", got)
	}
	if got := c.speakModel(store.DiscussMember{Kind: store.MemberGuest, IsAI: true, Model: "gpt-6-luna"}); got != "gpt-6-luna" {
		t.Fatalf("访客 AI 应取自报模型：%q", got)
	}
	if got := c.speakModel(store.DiscussMember{Kind: store.MemberGuest, IsAI: true}); got != "" {
		t.Fatalf("没报模型的 AI 不记：%q", got)
	}
	if got := c.speakModel(store.DiscussMember{Kind: store.MemberGuest}); got != "" {
		t.Fatalf("人类访客不记：%q", got)
	}
	if got := c.speakModel(store.DiscussMember{Kind: store.MemberOwner}); got != "" {
		t.Fatalf("所有者不记：%q", got)
	}
}
