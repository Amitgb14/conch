package server

import (
	"testing"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// What a new Chat session starts with, from what was asked and [chat].
func TestChatStartDefaults(t *testing.T) {
	for _, c := range []struct {
		name               string
		cfg                config.ChatCfg
		agent, perm, model string
		wantPerm           string
		wantPlan           bool
		wantModel          string
	}{
		{name: "nothing set", agent: "claude", wantPerm: proto.ChatPermAsk},
		{name: "asked wins", cfg: config.ChatCfg{Permission: "full"}, agent: "claude", perm: "auto", wantPerm: "auto"},
		{name: "configured", cfg: config.ChatCfg{Permission: "accept_edits"}, agent: "codex", wantPerm: "accept_edits"},
		{name: "plan is ask in plan mode", cfg: config.ChatCfg{Permission: "plan"}, agent: "claude", wantPerm: proto.ChatPermAsk, wantPlan: true},
		{name: "full for every agent", cfg: config.ChatCfg{Permission: "full"}, agent: "codex", wantPerm: proto.ChatPermFull},
		{name: "full for the agents named", cfg: config.ChatCfg{Permission: "full", FullAgents: []string{"claude"}}, agent: "claude", wantPerm: proto.ChatPermFull},
		{name: "the rest start on ask", cfg: config.ChatCfg{Permission: "full", FullAgents: []string{"claude"}}, agent: "codex", wantPerm: proto.ChatPermAsk},
		{name: "model by agent", cfg: config.ChatCfg{Models: map[string]string{"claude": "claude-haiku-5-5"}}, agent: "claude", wantPerm: proto.ChatPermAsk, wantModel: "claude-haiku-5-5"},
		{name: "another agent keeps its own", cfg: config.ChatCfg{Models: map[string]string{"claude": "claude-haiku-5-5"}}, agent: "codex", wantPerm: proto.ChatPermAsk},
		{name: "a model asked for wins", cfg: config.ChatCfg{Models: map[string]string{"claude": "a"}}, agent: "claude", model: "b", wantPerm: proto.ChatPermAsk, wantModel: "b"},
	} {
		perm, plan, model := chatStart(c.cfg, c.agent, c.perm, c.model)
		if perm != c.wantPerm || plan != c.wantPlan || model != c.wantModel {
			t.Errorf("%s: %q %v %q", c.name, perm, plan, model)
		}
	}
}
