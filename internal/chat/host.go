package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
)

// The host is `conch chat`: the program of a Chat session's pane. It runs
// the agent through a backend, gives each item its turn, settles whatever
// a turn leaves open, coalesces streaming text, and tells its server —
// through a Link — while drawing a plain log in its own pane and saying
// the agent's state over OSC 7501, as `conch acp` does. One goroutine
// owns all of it: the loop in run.
//
// The agent ending is not the chat ending: the host says so, keeps the
// conversation, and starts the agent again — resuming the same session —
// on the next message.

// Link is the host's way to its server. Nil runs the host alone, as a
// terminal chat with nobody else watching.
type Link interface {
	// Attach says which chat this is, and is told the newest turn the
	// server's journal has.
	Attach(ctx context.Context, p proto.ChatHostAttachParams) (proto.ChatHostAttachResult, error)
	// Event reports what changed. A link that is down keeps it for when it
	// is back, so it does not fail for that.
	Event(p proto.ChatHostEventParams)
	// Commands are what the server tells the host to do.
	Commands() <-chan proto.ChatHostCommand
	// Send, Answer and Interrupt are the pane's own keys, put through the
	// server like any client's: it decides what is queued and who
	// answered first.
	Send(ctx context.Context, text string) (proto.ChatSendResult, error)
	Answer(ctx context.Context, item string, a proto.ChatAnswer) error
	Interrupt(ctx context.Context, force bool) error
	// Resume sends a paused queue on.
	Resume(ctx context.Context) error
}

// HostOptions start a host.
type HostOptions struct {
	// Agent is the agent's name in conch, Label the one people know, and
	// Backend the protocol it is spoken to in.
	Agent, Label, Backend string
	// Pane is the pane the host runs in, as the server names it.
	Pane  string
	Start Options
	// Prompt is a first message.
	Prompt string
	Link   Link
	In     io.Reader
	Out    io.Writer
	// StopWait is how long an interrupt is given before the agent is
	// said to be unresponsive; 0 is ten seconds.
	StopWait time.Duration
	// Flush is how often streaming text is sent; 0 is 100 ms.
	Flush time.Duration
}

// flushBytes is how much streaming text is sent without waiting for the
// next flush.
const flushBytes = 2 << 10

type host struct {
	pasting bool   // inside a bracketed paste whose end has not come
	held    []byte // the start of a paste's end marker, cut off by a read
	o       HostOptions
	app     string
	sess    Session
	events  <-chan Event
	done    <-chan struct{}
	state   proto.ChatState
	turn    int
	ids     *ids
	open    map[string]proto.ChatItem // tools, subagents, approvals, questions, plans not settled
	asks    []string                  // approvals and questions waiting, oldest first
	partial map[string]proto.ChatItem
	pbytes  int
	// streaming is each item whose text is still coming, as it stands: a
	// turn's end makes it final, or a reply cut short by Stop would stay
	// streaming for ever.
	streaming map[string]proto.ChatItem
	// steers are steered messages the agent has not said it took in yet,
	// oldest first; carry those it took between its turns, for the turn
	// it begins next.
	steers, carry []proto.ChatItem
	stopAt        time.Time // when an interrupt was asked, zero when none
	input         []rune
	queued        []string // typed with no server to queue them
	paused        bool     // the server said its queue is paused
	midLine       bool
}

// RunHost runs a host until ctx ends or the person leaves.
func RunHost(ctx context.Context, o HostOptions) error {
	if o.StopWait == 0 {
		o.StopWait = 10 * time.Second
	}
	if o.Flush == 0 {
		o.Flush = 100 * time.Millisecond
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	label := o.Label
	if label == "" {
		label = o.Agent
	}
	h := &host{o: o, app: appName(o.Agent), ids: newIDs(), open: map[string]proto.ChatItem{}, partial: map[string]proto.ChatItem{}, streaming: map[string]proto.ChatItem{},
		state: proto.ChatState{Agent: o.Agent, Label: label, Backend: o.Backend, State: proto.ChatStarting, Session: o.Start.Resume,
			Model: o.Start.Model, Effort: o.Start.Effort, Permission: o.Start.Permission, Plan: o.Start.Plan}}
	prog := ""
	if len(o.Start.Argv) > 0 {
		prog = " · " + filepath.Base(o.Start.Argv[0])
	}
	// Bracketed paste, so a message pasted in — agent.prompt's way, or a
	// person's — arrives whole: without it each line break is an Enter
	// and the message is sent a line at a time.
	h.printf("\x1b[?2004h")
	defer h.printf("\x1b[?2004l")
	h.printf("\x1b[2m%s · Chat over %s%s\x1b[0m\n", sanitize(label), o.Backend, sanitize(prog))
	h.status(pane.StatusWorking, "", "starting")

	fresh := true
	if o.Start.Resume != "" && !o.Start.Fork && o.Link != nil {
		// The journal says whether the conversation is here already. A
		// fork's is not: its session is the agent's to name, and the one
		// it forks from is another chat's.
		if r, err := o.Link.Attach(ctx, proto.ChatHostAttachParams{ID: o.Pane, State: h.state, Fresh: true}); err == nil {
			h.turn = r.Turn
			fresh = false
		}
	}
	start := o.Start
	start.Replay = o.Start.Resume != "" && h.turn == 0
	if err := h.startAgent(ctx, start); err != nil {
		h.fail(err)
		h.report()
		if o.Link != nil {
			_, _ = o.Link.Attach(ctx, proto.ChatHostAttachParams{ID: o.Pane, State: h.state, Fresh: fresh})
		}
		return err
	}
	if o.Link != nil {
		r, err := o.Link.Attach(ctx, proto.ChatHostAttachParams{ID: o.Pane, State: h.state, Fresh: fresh})
		if err == nil && r.Turn > h.turn {
			h.turn = r.Turn
		}
	}
	h.state.State = proto.ChatIdle
	h.report()
	h.status(pane.StatusIdle, "", "")
	if strings.TrimSpace(o.Prompt) != "" {
		h.typed(ctx, o.Prompt)
	}
	h.drawPrompt()
	return h.run(ctx)
}

// startAgent starts (or starts again) the agent's process.
func (h *host) startAgent(ctx context.Context, o Options) error {
	s, err := Start(ctx, h.o.Backend, o)
	if err != nil {
		return err
	}
	h.sess, h.events, h.done = s, s.Events(), s.Done()
	h.info(s.Info())
	h.state.Error, h.state.Stop = "", ""
	return nil
}

func (h *host) run(ctx context.Context) error {
	keys := make(chan []byte)
	go func() {
		defer close(keys)
		if h.o.In == nil {
			return
		}
		buf := make([]byte, 4096)
		for {
			n, err := h.o.In.Read(buf)
			if n > 0 {
				keys <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	var cmds <-chan proto.ChatHostCommand
	if h.o.Link != nil {
		cmds = h.o.Link.Commands()
	}
	tick := time.NewTicker(h.o.Flush)
	defer tick.Stop()
	defer func() {
		if h.sess != nil {
			h.sess.Close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			h.flush()
			return ctx.Err()
		case ev := <-h.events:
			h.event(ev)
		case <-h.done:
			h.agentEnded()
		case c, ok := <-cmds:
			if !ok {
				cmds = nil
				continue
			}
			h.command(ctx, c)
		case b, ok := <-keys:
			if !ok {
				keys = nil
				continue
			}
			if h.keys(ctx, b) {
				h.flush()
				return nil
			}
		case <-tick.C:
			h.flush()
			if !h.stopAt.IsZero() && !h.state.Unresponsive && time.Since(h.stopAt) >= h.o.StopWait {
				h.state.Unresponsive = true
				h.note("The agent has not stopped after " + h.o.StopWait.String() + ": Force stop ends its process; the conversation is kept.")
				h.report()
			}
		}
	}
}

// ---- what the agent does ----

func (h *host) event(ev Event) {
	switch {
	case ev.Item != nil:
		h.item(*ev.Item)
	case ev.Started:
		if h.state.State != proto.ChatWorking && h.state.State != proto.ChatBlocked {
			h.turn++
			h.state.State, h.state.Turn = proto.ChatWorking, h.turn
			h.report()
			h.status(pane.StatusWorking, "", "")
			for _, it := range h.carry {
				h.moveTo(it, h.turn)
			}
			h.carry = nil
		}
	case ev.Took:
		if len(h.steers) == 0 {
			return
		}
		it := h.steers[0]
		h.steers = h.steers[1:]
		if h.state.State == proto.ChatWorking || h.state.State == proto.ChatBlocked {
			h.moveTo(it, h.turn)
		} else {
			h.carry = append(h.carry, it)
		}
	case ev.Ended != nil:
		h.turnEnded(*ev.Ended)
	case ev.Info != nil:
		h.info(*ev.Info)
		h.report()
	case ev.Settled != "":
		if it, ok := h.open[ev.Settled]; ok {
			it.EndedAs = proto.ChatEndedTurn
			h.settled(it)
			h.put(it)
		}
	case ev.Problem != "":
		h.printf("\x1b[33m%s\x1b[0m\n", sanitize(ev.Problem))
	}
}

func (h *host) info(in Info) {
	if in.Session != "" {
		// The same agent in a session of its own making — Claude Code's
		// /clear — remembers nothing of the chat above: said where it
		// happened, or what is above reads as if it still knew it.
		if was := h.state.Session; was != "" && was != in.Session {
			label := h.state.Label
			if label == "" {
				label = "The agent"
			}
			h.item(proto.ChatItem{ID: h.ids.next("cleared"), Kind: proto.ChatKindNote, Time: time.Now(),
				Text: "Context cleared — " + label + " remembers nothing above",
				Meta: map[string]string{"cleared": "true", "from": was, "to": in.Session}})
		}
		h.state.Session = in.Session
	}
	if in.Version != "" {
		h.state.Version = in.Version
	}
	if in.Model != "" {
		h.state.Model = in.Model
	}
	if in.Effort != "" {
		h.state.Effort = in.Effort
	}
	if in.Permission != "" {
		h.state.Permission = in.Permission
	}
	if in.Plan != nil {
		h.state.Plan = *in.Plan
	}
	if in.Context > 0 {
		h.state.Context = in.Context
	}
	if in.Caps != nil {
		h.state.Caps = *in.Caps
	}
}

// opens are the kinds an item can be left open in.
func opens(it proto.ChatItem) bool {
	switch it.Kind {
	case proto.ChatKindApproval, proto.ChatKindQuestion:
		return it.Answer == nil && it.EndedAs == ""
	case proto.ChatKindPlan:
		return it.Approval != nil && it.Answer == nil && it.EndedAs == ""
	case proto.ChatKindTool, proto.ChatKindSubagent:
		return it.Tool != nil && it.Tool.Status == "running" && it.EndedAs == ""
	}
	return false
}

func asks(it proto.ChatItem) bool {
	return it.Kind == proto.ChatKindApproval || it.Kind == proto.ChatKindQuestion || it.Kind == proto.ChatKindPlan && it.Approval != nil
}

func (h *host) item(it proto.ChatItem) {
	if it.Turn == 0 {
		it.Turn = h.turn
	}
	if it.Time.IsZero() {
		it.Time = time.Now()
	}
	if it.Partial {
		h.streaming[it.ID] = it
		prev := h.partial[it.ID]
		h.pbytes += len(it.Text) - len(prev.Text)
		h.partial[it.ID] = it
		if h.pbytes >= flushBytes {
			h.flush()
		}
		return
	}
	delete(h.partial, it.ID)
	delete(h.streaming, it.ID)
	if opens(it) {
		_, was := h.open[it.ID]
		h.open[it.ID] = it
		if asks(it) && !was {
			h.asks = append(h.asks, it.ID)
			h.blocked()
		}
	} else if _, ok := h.open[it.ID]; ok {
		h.settled(it)
	}
	h.put(it)
	h.draw(it)
}

// settled takes it off what is open.
func (h *host) settled(it proto.ChatItem) {
	delete(h.open, it.ID)
	for i, id := range h.asks {
		if id == it.ID {
			h.asks = append(h.asks[:i], h.asks[i+1:]...)
			break
		}
	}
	if len(h.asks) == 0 && h.state.State == proto.ChatBlocked {
		h.state.State = proto.ChatWorking
		h.report()
		h.status(pane.StatusWorking, "", "")
	} else if len(h.asks) > 0 {
		h.blocked()
	}
}

func (h *host) blocked() {
	if h.state.State == proto.ChatWorking || h.state.State == proto.ChatBlocked {
		h.state.State = proto.ChatBlocked
	}
	first := h.open[h.asks[0]]
	kind := pane.BlockedPermission
	if first.Kind == proto.ChatKindQuestion {
		kind = pane.BlockedQuestion
	}
	h.report()
	h.status(pane.StatusBlocked, kind, askTitle(first))
	h.drawAsk()
}

func askTitle(it proto.ChatItem) string {
	switch {
	case it.Approval != nil:
		return it.Approval.Title
	case it.Question != nil && len(it.Question.Questions) > 0:
		return it.Question.Questions[0].Question
	}
	return "the agent asks"
}

// put sends an item to the server.
// moveTo puts a steered message in the turn that took it in.
func (h *host) moveTo(it proto.ChatItem, turn int) {
	if it.Turn == turn {
		return
	}
	it.Turn = turn
	h.put(it)
}

func (h *host) put(it proto.ChatItem) {
	if h.o.Link != nil {
		h.o.Link.Event(proto.ChatHostEventParams{ID: h.o.Pane, Items: []proto.ChatItem{it}})
	}
}

// flush sends the streaming text gathered since the last flush.
func (h *host) flush() {
	if len(h.partial) == 0 {
		return
	}
	items := make([]proto.ChatItem, 0, len(h.partial))
	for _, it := range h.partial {
		items = append(items, it)
	}
	h.partial, h.pbytes = map[string]proto.ChatItem{}, 0
	if h.o.Link != nil {
		h.o.Link.Event(proto.ChatHostEventParams{ID: h.o.Pane, Items: items})
	}
}

// report sends the state.
func (h *host) report() {
	h.state.Turn = h.turn
	if h.o.Link != nil {
		st := h.state
		h.o.Link.Event(proto.ChatHostEventParams{ID: h.o.Pane, State: &st})
	}
}

// settleAll ends everything left open, as how.
func (h *host) settleAll(how string) {
	for _, it := range h.open {
		it.EndedAs = how
		if it.Tool != nil {
			tc := *it.Tool
			tc.Ended = time.Now()
			it.Tool = &tc
		}
		h.put(it)
	}
	h.open, h.asks = map[string]proto.ChatItem{}, nil
}

func (h *host) turnEnded(end proto.ChatTurnEnd) {
	if end.Context == 0 {
		end.Context = h.state.Context
	}
	h.flush()
	for _, it := range h.streaming {
		it.Partial = false
		h.item(it)
	}
	how := proto.ChatEndedTurn
	switch end.Stop {
	case proto.ChatStopInterrupted:
		how = proto.ChatEndedInterrupted
	case proto.ChatStopAgentEnded:
		how = proto.ChatEndedAgent
	}
	h.settleAll(how)
	h.put(proto.ChatItem{ID: fmt.Sprintf("end-%s-%d", h.ids.run, h.turn), Turn: h.turn, Kind: proto.ChatKindTurn, Time: time.Now(), End: &end})
	h.stopAt, h.state.Unresponsive = time.Time{}, false
	h.state.Stop, h.state.Error = end.Stop, end.Error
	if h.state.State != proto.ChatEnded {
		h.state.State = proto.ChatIdle
	}
	h.report()
	h.breakLine()
	switch end.Stop {
	case proto.ChatStopInterrupted:
		h.printf("\x1b[2m(stopped)\x1b[0m\n")
		h.status(pane.StatusIdle, "", "")
	case proto.ChatStopFailed, proto.ChatStopAgentEnded:
		h.printf("\x1b[31m%s\x1b[0m\n", sanitize(firstNonEmpty(end.Error, end.Stop)))
		h.status(pane.StatusError, "", firstLine(firstNonEmpty(end.Error, end.Stop)))
	default:
		h.status(pane.StatusDone, "", "")
	}
	if len(h.queued) > 0 && h.state.State == proto.ChatIdle {
		next := h.queued[0]
		h.queued = h.queued[1:]
		h.sendTurn(next, nil, "")
		return
	}
	h.drawPrompt()
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// agentEnded is the agent's process gone: whatever it had open ends with
// it, and the chat waits for a message to start it again.
func (h *host) agentEnded() {
drain:
	for {
		select {
		case ev := <-h.events:
			h.event(ev)
		default:
			break drain
		}
	}
	why := h.sess.Why()
	if why == "" {
		why = "the agent exited"
	}
	running := h.state.State == proto.ChatWorking || h.state.State == proto.ChatBlocked
	h.state.State = proto.ChatEnded
	if running {
		h.turnEnded(proto.ChatTurnEnd{Stop: proto.ChatStopAgentEnded, Error: why})
	} else {
		h.settleAll(proto.ChatEndedAgent)
	}
	h.state.Stop, h.state.Error = proto.ChatStopAgentEnded, why
	h.done, h.events = nil, nil
	h.report()
	h.printf("\x1b[2m%s — the conversation is kept; the next message starts it again.\x1b[0m\n", sanitize(why))
	h.status(pane.StatusError, "", firstLine(why))
}

// ---- what the host is told ----

func (h *host) command(ctx context.Context, c proto.ChatHostCommand) {
	if c.ID != "" && c.ID != h.o.Pane {
		return
	}
	switch c.Op {
	case proto.ChatCmdSend:
		h.sendTurn(c.Text, c.Files, c.Context)
	case proto.ChatCmdSteer:
		if h.sess == nil || h.state.State != proto.ChatWorking {
			// Nothing to steer any more: the turn ended on the way. Sent
			// as a turn of its own rather than lost.
			h.sendTurn(c.Text, c.Files, "")
			return
		}
		if err := h.sess.Steer(c.Text); err != nil {
			h.note("Not steered: " + err.Error())
			return
		}
		u := proto.ChatItem{ID: h.ids.next("u"), Turn: h.turn, Kind: proto.ChatKindUser, Time: time.Now(), Text: c.Text,
			Meta: map[string]string{"steer": "true"}}
		h.put(u)
		// Kept to move, should the agent answer it in a turn of its own;
		// an agent that never says it took one leaves a few here at most.
		if h.steers = append(h.steers, u); len(h.steers) > 16 {
			h.steers = h.steers[1:]
		}
		h.printf("\x1b[1m›\x1b[0m %s \x1b[2m(steer)\x1b[0m\n", sanitize(c.Text))
	case proto.ChatCmdInterrupt:
		if h.sess == nil || (h.state.State != proto.ChatWorking && h.state.State != proto.ChatBlocked) {
			return
		}
		h.stopAt = time.Now()
		if err := h.sess.Interrupt(); err != nil {
			h.note("The interrupt was not taken: " + err.Error())
		}
	case proto.ChatCmdForce:
		if h.sess != nil && h.done != nil {
			h.note("Force stop: ending the agent's process.")
			h.sess.Close()
		}
	case proto.ChatCmdAnswer:
		if c.Answer == nil || h.sess == nil {
			return
		}
		it, ok := h.open[c.Item]
		if !ok {
			return
		}
		if err := h.sess.Answer(c.Item, *c.Answer); err != nil {
			h.note("The answer was not taken: " + err.Error())
			return
		}
		it.Answer = c.Answer
		h.settled(it)
		h.printf("\x1b[2m%s → %s\x1b[0m\n", sanitize(askTitle(it)), sanitize(answerText(it, *c.Answer)))
		h.drawPrompt()
	case proto.ChatCmdRewind:
		if h.sess == nil || h.state.State == proto.ChatWorking || h.state.State == proto.ChatBlocked {
			h.note("Not rewound: stop the turn running first.")
			return
		}
		if err := h.sess.Rewind(c.Item); err != nil {
			h.note("Not rewound: " + err.Error())
			return
		}
		h.note("The conversation was taken back to before that message.")
	case proto.ChatCmdSet:
		if c.Set == nil || h.sess == nil {
			return
		}
		if err := h.sess.Set(*c.Set); err != nil {
			h.note("Not changed: " + err.Error())
			return
		}
		h.info(h.sess.Info())
		h.report()
	}
}

func answerText(it proto.ChatItem, a proto.ChatAnswer) string {
	if a.Skipped {
		return "skipped"
	}
	if it.Approval != nil {
		for _, o := range it.Approval.Options {
			if o.ID == a.Option {
				return o.Label
			}
		}
	}
	var parts []string
	for _, x := range a.Answers {
		parts = append(parts, strings.Join(append(append([]string{}, x.Choices...), x.Text), " "))
	}
	if len(parts) > 0 {
		return strings.TrimSpace(strings.Join(parts, "; "))
	}
	return a.Option
}

// sendTurn starts a turn with text: the agent started again first if it
// had ended.
// sendTurn sends text as a turn; carried, where given, goes to the agent
// before it and is not shown.
func (h *host) sendTurn(text string, files []string, carried string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if h.state.State == proto.ChatEnded || h.sess == nil {
		o := h.o.Start
		o.Resume, o.Replay = h.state.Session, false
		o.Model, o.Permission, o.Plan, o.Effort = h.state.Model, h.state.Permission, h.state.Plan, h.state.Effort
		h.state.State = proto.ChatStarting
		h.report()
		if err := h.startAgent(context.Background(), o); err != nil {
			h.state.State = proto.ChatEnded
			h.fail(err)
			h.report()
			return
		}
		h.state.State = proto.ChatIdle
	}
	whole := text
	if strings.TrimSpace(carried) != "" {
		whole = strings.TrimSpace(carried) + "\n\n" + text
	}
	if h.state.State != proto.ChatIdle {
		h.queued = append(h.queued, whole)
		return
	}
	h.turn++
	u := proto.ChatItem{ID: h.ids.next("u"), Turn: h.turn, Kind: proto.ChatKindUser, Time: time.Now(), Text: text, Files: files}
	if whole != text {
		u.Meta = map[string]string{"context": "carried"}
	}
	h.put(u)
	h.eraseInput()
	h.printf("\x1b[1m›\x1b[0m %s\n", sanitize(text))
	if err := h.sess.Send(whole, files); err != nil {
		h.turnEnded(proto.ChatTurnEnd{Stop: proto.ChatStopFailed, Error: err.Error()})
		return
	}
	h.state.State, h.state.Stop, h.state.Error = proto.ChatWorking, "", ""
	h.report()
	h.status(pane.StatusWorking, "", "")
}

func (h *host) note(text string) {
	h.put(proto.ChatItem{ID: h.ids.next("n"), Turn: h.turn, Kind: proto.ChatKindNote, Time: time.Now(), Text: text})
	h.printf("\x1b[33m%s\x1b[0m\n", sanitize(text))
}

func (h *host) fail(err error) {
	h.state.Error = err.Error()
	var old *ErrTooOld
	if errors.As(err, &old) {
		h.state.Stop = "too_old"
	}
	h.breakLine()
	h.printf("\x1b[31m%s\x1b[0m\n", sanitize(err.Error()))
	h.status(pane.StatusError, "", firstLine(err.Error()))
}

// ---- the pane: a log, a prompt line, keys ----

// typed is a line entered in the pane: through the server, which decides
// whether it is sent or queued, or straight to the agent with none.
func (h *host) typed(ctx context.Context, text string) {
	text = strings.TrimSpace(text)
	if h.o.Link != nil {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if text == "" {
			// An empty line sends a paused queue on, the one way to from
			// here.
			if h.paused {
				if err := h.o.Link.Resume(cctx); err == nil {
					h.paused = false
					h.printf("\x1b[2m(the queue goes on)\x1b[0m\n")
				}
			}
			return
		}
		if r, err := h.o.Link.Send(cctx, text); err == nil {
			if r.Done == "queued" {
				// Said, or a line typed here would seem to vanish.
				why := ""
				if r.Why != "" {
					why = " — " + r.Why
				}
				h.paused = strings.Contains(r.Why, "paused")
				if h.paused {
					why += "; Enter on an empty line sends it on"
				}
				h.printf("\x1b[2m› %s (queued%s)\x1b[0m\n", sanitize(text), sanitize(why))
			}
			return
		} else if pe := (*proto.Error)(nil); errors.As(err, &pe) && pe.Code == proto.ErrQueueFull {
			// Refused, not unreachable: sending it straight to the agent
			// would go round the limit.
			h.printf("\x1b[31m› %s (not sent: %s)\x1b[0m\n", sanitize(firstLine(text)), sanitize(pe.Message))
			return
		}
	}
	if text == "" {
		return
	}
	h.sendTurn(text, nil, "")
}

// keys takes what the terminal sent; true means the person left.
func (h *host) keys(ctx context.Context, b []byte) bool {
	if len(h.held) > 0 {
		b = append(h.held, b...)
		h.held = nil
	}
	for len(b) > 0 {
		if h.pasting {
			// A paste comes in as many reads as it takes (the emulator
			// writes its start, its text and its end apart): all of it is
			// text until the end, line breaks included.
			s := string(b)
			end := strings.Index(s, pasteEnd)
			if end < 0 {
				keep := partialSuffix(s, pasteEnd)
				h.held = []byte(s[len(s)-keep:])
				if s = s[:len(s)-keep]; s != "" {
					h.key(ctx, key{name: "paste", text: s})
				}
				return false
			}
			h.pasting = false
			if end > 0 {
				h.key(ctx, key{name: "paste", text: s[:end]})
			}
			b = b[end+len(pasteEnd):]
			continue
		}
		k, n := nextKey(b)
		b = b[n:]
		if k.open {
			h.pasting = true
		}
		if k.name == "paste" && k.text == "" {
			continue
		}
		if h.key(ctx, k) {
			return true
		}
	}
	return false
}

// partialSuffix is how much of s's end could be the start of marker,
// cut off by the read: kept for the next one.
func partialSuffix(s, marker string) int {
	for n := min(len(marker)-1, len(s)); n > 0; n-- {
		if strings.HasSuffix(s, marker[:n]) {
			return n
		}
	}
	return 0
}

func (h *host) key(ctx context.Context, k key) bool {
	busy := h.state.State == proto.ChatWorking || h.state.State == proto.ChatBlocked
	if len(h.asks) > 0 && k.name == "" && len(k.text) == 1 && k.text[0] >= '1' && k.text[0] <= '9' && len(h.input) == 0 {
		it := h.open[h.asks[0]]
		if it.Approval != nil {
			i := int(k.text[0] - '1')
			if i < len(it.Approval.Options) {
				h.answer(ctx, it, proto.ChatAnswer{Option: it.Approval.Options[i].ID})
			}
			return false
		}
	}
	switch k.name {
	case "escape", "ctrl+c":
		if busy {
			if h.o.Link != nil {
				cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := h.o.Link.Interrupt(cctx, false)
				cancel()
				if err == nil {
					return false
				}
			}
			h.command(ctx, proto.ChatHostCommand{Op: proto.ChatCmdInterrupt})
			return false
		}
		h.input = nil
	case "ctrl+d":
		if !busy && len(h.input) == 0 {
			return true
		}
	case "ctrl+u":
		h.input = nil
	case "backspace":
		if len(h.input) > 0 {
			h.input = h.input[:len(h.input)-1]
		}
	case "enter":
		text := string(h.input)
		h.input = nil
		h.typed(ctx, text)
		h.drawPrompt()
		return false
	case "paste", "":
		h.input = append(h.input, []rune(strings.ReplaceAll(k.text, "\r", "\n"))...)
	default:
		return false
	}
	h.drawPrompt()
	return false
}

func (h *host) answer(ctx context.Context, it proto.ChatItem, a proto.ChatAnswer) {
	if h.o.Link != nil {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if h.o.Link.Answer(cctx, it.ID, a) == nil {
			return
		}
	}
	h.command(ctx, proto.ChatHostCommand{Op: proto.ChatCmdAnswer, Item: it.ID, Answer: &a})
}

func (h *host) write(s string) {
	if s == "" {
		return
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	h.midLine = !strings.HasSuffix(s, "\n")
	_, _ = io.WriteString(h.o.Out, strings.ReplaceAll(s, "\n", "\r\n"))
}

func (h *host) printf(format string, args ...any) {
	h.eraseInput()
	h.write(fmt.Sprintf(format, args...))
}

func (h *host) breakLine() {
	if h.midLine {
		h.write("\n")
	}
}

func (h *host) eraseInput() {
	if h.midLine {
		_, _ = io.WriteString(h.o.Out, "\r\x1b[K")
		h.midLine = false
	}
}

func (h *host) drawPrompt() {
	if h.state.State != proto.ChatIdle && h.state.State != proto.ChatEnded || len(h.asks) > 0 {
		return
	}
	h.eraseInput()
	h.write("\x1b[1m›\x1b[0m " + sanitize(strings.ReplaceAll(string(h.input), "\n", "↵")))
}

func (h *host) drawAsk() {
	it := h.open[h.asks[0]]
	h.breakLine()
	h.printf("\x1b[1m%s\x1b[0m\n", sanitize(askTitle(it)))
	if it.Approval != nil {
		if it.Approval.Why != "" {
			h.printf("  \x1b[2m%s\x1b[0m\n", sanitize(it.Approval.Why))
		}
		for i, o := range it.Approval.Options {
			h.printf("  %d. %s\n", i+1, sanitize(o.Label))
		}
	}
	if it.Question != nil {
		h.printf("  \x1b[2manswer it in the chat\x1b[0m\n")
	}
}

// draw puts an item in the log once it is final.
func (h *host) draw(it proto.ChatItem) {
	switch it.Kind {
	case proto.ChatKindAssistant:
		h.breakLine()
		h.printf("%s\n", sanitize(it.Text))
	case proto.ChatKindReasoning:
		h.breakLine()
		h.printf("\x1b[2;3m%s\x1b[0m\n", sanitize(clip(it.Text, 2000)))
	case proto.ChatKindTool, proto.ChatKindSubagent:
		if it.Tool == nil {
			return
		}
		mark := "\x1b[36m⏺\x1b[0m"
		switch it.Tool.Status {
		case "completed":
			mark = "\x1b[32m✓\x1b[0m"
		case "failed":
			mark = "\x1b[31m✗\x1b[0m"
		}
		h.breakLine()
		h.printf("%s %s\n", mark, sanitize(oneLine(firstNonEmpty(it.Tool.Title, it.Tool.Name))))
	case proto.ChatKindDiff:
		if it.Diff != nil {
			h.printf("  \x1b[1medit\x1b[0m %s \x1b[32m+%d\x1b[0m \x1b[31m-%d\x1b[0m\n", sanitize(it.Diff.Path), it.Diff.Added, it.Diff.Removed)
		}
	case proto.ChatKindTodos:
		var b strings.Builder
		for _, t := range it.Todos {
			box := "☐"
			switch t.Status {
			case "in_progress":
				box = "◐"
			case "completed":
				box = "☑"
			}
			b.WriteString("  " + box + " " + sanitize(oneLine(t.Text)) + "\n")
		}
		h.printf("\x1b[1mTodos\x1b[0m\n%s", b.String())
	case proto.ChatKindPlan:
		h.printf("\x1b[1mPlan\x1b[0m\n%s\n", sanitize(it.Text))
	case proto.ChatKindNote:
		if it.Text != "" {
			h.printf("\x1b[2m%s\x1b[0m\n", sanitize(it.Text))
		}
	}
}

func (h *host) status(st, kind, msg string) {
	_, _ = io.WriteString(h.o.Out, pane.StatusSequence(pane.ProgramStatus{
		State: st, Kind: kind, App: h.app, Msg: clip(sanitize(strings.ReplaceAll(msg, "\n", " ")), 500), Progress: -1}))
}

// sanitize keeps what an agent says from being a terminal escape of its
// own, dropping control characters other than newline and tab.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0:
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "�"))
}

// appName is the agent's name as OSC 7501 allows it.
func appName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.+-", r)) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 || b.Len() > 32 {
		return "chat"
	}
	return b.String()
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return clip(s, 200)
}

type key struct {
	name string // escape, enter, backspace, ctrl+c, ctrl+d, ctrl+u, paste; "" for text
	text string
	open bool // a paste whose end has not come yet
}

const pasteStart, pasteEnd = "\x1b[200~", "\x1b[201~"

func nextKey(b []byte) (key, int) {
	s := string(b)
	switch {
	case strings.HasPrefix(s, pasteStart):
		rest := s[len(pasteStart):]
		end := strings.Index(rest, pasteEnd)
		if end < 0 {
			return key{name: "paste", open: true}, len(pasteStart) // the rest is read as the paste's (keys)
		}
		return key{name: "paste", text: rest[:end]}, len(pasteStart) + end + len(pasteEnd)
	case strings.HasPrefix(s, "\x1b[") || strings.HasPrefix(s, "\x1bO"):
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				return key{}, i + 1
			}
		}
		return key{}, len(b)
	case b[0] == 0x1b:
		return key{name: "escape"}, 1
	case b[0] == '\r' || b[0] == '\n':
		return key{name: "enter"}, 1
	case b[0] == 0x7f || b[0] == 0x08:
		return key{name: "backspace"}, 1
	case b[0] == 0x03:
		return key{name: "ctrl+c"}, 1
	case b[0] == 0x04:
		return key{name: "ctrl+d"}, 1
	case b[0] == 0x15:
		return key{name: "ctrl+u"}, 1
	case b[0] < 0x20:
		return key{}, 1
	}
	r, n := utf8.DecodeRune(b)
	return key{text: string(r)}, n
}
