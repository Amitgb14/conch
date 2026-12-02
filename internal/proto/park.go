package proto

import "time"

// CapAgentPark is parking an idle agent: with [agents] park on, an
// agent left idle for park_after minutes has its program ended — an idle
// agent still holds a few hundred megabytes — and its pane kept, same id,
// showing the last screen. Its conversation resumes in that pane when a
// client opens the pane, or when anything is sent to it: typing, a click,
// agent.prompt, agent.broadcast, the autopilot. What was sent while it
// woke is delivered once it is ready. PaneInfo.Parked says which panes
// are parked; a server without it never parks one.
const CapAgentPark = "agent.park.v1"

// ParkedAgent is the agent a parked pane will resume.
type ParkedAgent struct {
	Agent   string `json:"agent"`
	Session string `json:"session"`
	// Account is the account it ran on, "" for the agent's own: its
	// conversation resumes there and nowhere else.
	Account string `json:"account,omitempty"`
	// State is the agent's when it was parked, idle or done: one that
	// finished while nobody looked still counts as done.
	State string    `json:"state,omitempty"`
	Since time.Time `json:"since"`
	// Title is the title its agent gave the pane, kept while it is parked.
	Title string `json:"title,omitempty"`
	// Args are the model and effort flags it was started with, given
	// again when it is woken so it comes back on the same model.
	Args string `json:"args,omitempty"`
}
