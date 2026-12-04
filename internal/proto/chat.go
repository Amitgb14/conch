package proto

import "time"

// Agent Chat (chat.v1): a session drawn as a native chat rather than the
// agent's own terminal interface. A Chat session is still a pane — its
// program is `conch chat`, the host, which runs the agent behind it over
// the agent's own protocol (Claude Code's stream-json, Codex's app-server,
// ACP) and is a client of its own server. The server owns what more than
// one client has to agree on: the journal sent to every subscriber, the
// queue, first-wins answers. The host owns the agent's process.
//
// Every protocol, and the transcript of a Terminal session, is mapped to
// one model — ChatItem — so a client has one thing to draw. An item has a
// stable ID (an update replaces it) and a Ver the server bumps on every
// change, which an answer is checked against.

// CapChat is the chat.* methods and events.
const CapChat = "chat.v1"

// CapChatAsk is chat.ask: a turn's question put to another agent too.
const CapChatAsk = "chat.ask.v1"

// CapChatSearch is chat.search: every chat's journal searched.
const CapChatSearch = "chat.search.v1"

// CapChatTask is task.create's Chat: a task started as a Chat session.
// An older server ignores the field and starts a terminal, so a client
// asks first.
const CapChatTask = "chat.task.v1"

const (
	// MethodChatSubscribe sends the chat's items (all of them, or those
	// changed since Seq of Epoch) and then chat.batch events.
	MethodChatSubscribe   = "chat.subscribe"
	MethodChatUnsubscribe = "chat.unsubscribe"
	// MethodChatSend sends a message: now, queued, or steering the turn
	// that is running (ChatDispatch*).
	MethodChatSend = "chat.send"
	// The queue is the server's, so it survives the app closing and every
	// device sees the same one.
	MethodChatQueueList   = "chat.queue.list"
	MethodChatQueueEdit   = "chat.queue.edit"
	MethodChatQueueMove   = "chat.queue.move"
	MethodChatQueueDrop   = "chat.queue.drop"
	MethodChatQueueResume = "chat.queue.resume"
	// MethodChatAnswer answers an approval or a question, compared and set
	// on the item's Ver: the first answer wins on every device.
	MethodChatAnswer = "chat.answer"
	// MethodChatInterrupt is the agent's own interrupt; Force ends its
	// process, keeping the conversation.
	MethodChatInterrupt = "chat.interrupt"
	// MethodChatSet changes the model, effort, plan mode or permission,
	// refused when the agent cannot make the change.
	MethodChatSet = "chat.set"
	// MethodChatOutput is a tool's whole output, kept beside the journal
	// when it is too long to send with the item.
	MethodChatOutput = "chat.output"
	// MethodChatRestore puts the files back as they were before a turn,
	// from its checkpoint, what is there now saved first.
	MethodChatRestore = "chat.restore"
	// MethodChatRewind takes the conversation back to before a turn —
	// refused, touching nothing, where the agent cannot — and with Files
	// the files too.
	MethodChatRewind = "chat.rewind"
	// MethodChatFork starts a new Chat session on a new worktree branch
	// from the conversation and files as a turn left them.
	MethodChatFork = "chat.fork"
	// MethodChatChanges is what a turn changed in the chat's worktree:
	// from the checkpoint before it to the one before the next turn, or to
	// the files as they are now for the latest; with File, that file's diff.
	MethodChatChanges = "chat.changes"
	// MethodChatAsk puts the question of a chat's turn to another agent
	// too (CapChatAsk): a new Chat session of To on a branch of its own,
	// from the files as they were before the turn, given what was said
	// before it and then the question. The two panes name each other in
	// PaneInfo.ChatRace.
	MethodChatAsk = "chat.ask"
	// MethodChatSearch finds words in every chat's journal on this server,
	// open chats and closed (CapChatSearch).
	MethodChatSearch = "chat.search"

	// The host's own channel: only the pane's own program may use it.
	MethodChatHostAttach = "chat.host.attach"
	MethodChatHostEvent  = "chat.host.event"

	// EventChatBatch carries what changed in a chat a client subscribed to.
	EventChatBatch = "chat.batch"
	// EventChatHostCommand is sent to a chat's host alone: something to
	// do with the agent.
	EventChatHostCommand = "chat.host.command"
)

// The kinds of ChatItem. A client that meets a kind it does not know
// draws its Text as a note.
const (
	ChatKindUser      = "user"
	ChatKindAssistant = "assistant"
	ChatKindReasoning = "reasoning"
	ChatKindTool      = "tool"
	ChatKindDiff      = "diff"
	ChatKindApproval  = "approval"
	ChatKindQuestion  = "question"
	ChatKindPlan      = "plan"
	ChatKindTodos     = "todos"
	ChatKindTurn      = "turn"
	ChatKindSubagent  = "subagent"
	ChatKindNote      = "note"
)

// ChatItem is one thing in a conversation.
type ChatItem struct {
	ID   string `json:"id"`
	Turn int    `json:"turn"`
	Kind string `json:"kind"`
	// Ver is bumped by the server on every change.
	Ver  int64     `json:"ver"`
	Time time.Time `json:"time,omitempty"`
	// Text is a message, a thought, a plan in markdown or a note.
	Text string `json:"text,omitempty"`
	// Partial is text still streaming in: sent to clients, never written
	// to the journal, which keeps only an item's final text.
	Partial bool `json:"partial,omitempty"`
	// Parent is the subagent (its tool call's ID) the item belongs to.
	Parent string `json:"parent,omitempty"`

	Tool     *ChatToolCall     `json:"tool,omitempty"`
	Diff     *ChatFileDiff     `json:"diff,omitempty"`
	Approval *ChatApprovalAsk  `json:"approval,omitempty"`
	Question *ChatQuestionAsk  `json:"question,omitempty"`
	Todos    []ChatTodo        `json:"todos,omitempty"`
	End      *ChatTurnEnd      `json:"end,omitempty"`
	Files    []string          `json:"files,omitempty"` // a user message's attachments
	Meta     map[string]string `json:"meta,omitempty"`

	// EndedAs settles an item that can be open — a tool, a subagent, an
	// approval, a question — when its turn ends some other way than by
	// finishing it: ChatEnded*. Nothing is left spinning.
	EndedAs string `json:"ended_as,omitempty"`
	// Answer is what an approval or question was answered with, by whom
	// (the client's own name for itself, "iPhone") and when.
	Answer     *ChatAnswer `json:"answer,omitempty"`
	AnsweredBy string      `json:"answered_by,omitempty"`
	AnsweredAt time.Time   `json:"answered_at,omitempty"`
}

// How an open item was settled.
const (
	ChatEndedTurn        = "turn_ended"  // the turn ended with it open
	ChatEndedInterrupted = "interrupted" // stopped
	ChatEndedAgent       = "agent_ended" // ended with the agent
)

// ChatToolCall is a tool the agent ran.
type ChatToolCall struct {
	Name  string `json:"name,omitempty"`
	Title string `json:"title,omitempty"`
	// Kind is what it does: read, edit, execute, search, fetch, think,
	// other.
	Kind  string `json:"kind,omitempty"`
	Input string `json:"input,omitempty"`
	// Output is the first of what it printed; More says there is more,
	// OutputSize how much, fetched with chat.output.
	Output     string `json:"output,omitempty"`
	OutputSize int64  `json:"output_size,omitempty"`
	More       bool   `json:"more,omitempty"`
	// Status is running, completed or failed.
	Status  string    `json:"status,omitempty"`
	Started time.Time `json:"started,omitempty"`
	Ended   time.Time `json:"ended,omitempty"`
	// Tokens is how much a subagent has used: its last model call's
	// input, cache and output, Claude Code's totalTokens once it ends.
	Tokens int64 `json:"tokens,omitempty"`
}

// ChatFileDiff is an edit to one file.
type ChatFileDiff struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Created bool   `json:"created,omitempty"`
	// Hunks are the edit's hunks in unified form, each starting "@@".
	Hunks []string `json:"hunks,omitempty"`
}

// ChatApprovalAsk is the agent asking to do something.
type ChatApprovalAsk struct {
	Title string `json:"title"`
	// Detail is the command or path.
	Detail string `json:"detail,omitempty"`
	// Why says why it asks: the rule and the mode.
	Why     string       `json:"why,omitempty"`
	Options []ChatOption `json:"options"`
}

// ChatOption is one way to answer an approval.
type ChatOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Kind is allow_once, allow_always, reject_once or reject_always.
	Kind string `json:"kind,omitempty"`
	// Rule is what "always" would allow, as the agent writes it:
	// Bash(go test:*).
	Rule string `json:"rule,omitempty"`
}

// The kinds of ChatOption.
const (
	ChatAllowOnce    = "allow_once"
	ChatAllowAlways  = "allow_always"
	ChatRejectOnce   = "reject_once"
	ChatRejectAlways = "reject_always"
)

// ChatQuestionAsk is the agent asking the person questions
// (AskUserQuestion, Codex's request for input).
type ChatQuestionAsk struct {
	Questions []ChatAsk `json:"questions"`
}

// ChatAsk is one question.
type ChatAsk struct {
	ID       string       `json:"id,omitempty"`
	Header   string       `json:"header,omitempty"`
	Question string       `json:"question"`
	Multi    bool         `json:"multi,omitempty"`
	Options  []ChatChoice `json:"options,omitempty"`
}

// ChatChoice is one choice of a question.
type ChatChoice struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// ChatAnswer answers an approval (Option, and Reason for a denial said
// why) or a question (Answers, one for each, in order).
type ChatAnswer struct {
	Option  string          `json:"option,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Answers []ChatAskAnswer `json:"answers,omitempty"`
	// Skipped answers nothing: the question is put aside.
	Skipped bool `json:"skipped,omitempty"`
}

// ChatAskAnswer is the answer to one question: the labels chosen, or
// free text ("Something else…").
type ChatAskAnswer struct {
	Choices []string `json:"choices,omitempty"`
	Text    string   `json:"text,omitempty"`
}

// ChatTodo is one line of the agent's todo list.
type ChatTodo struct {
	Text   string `json:"text"`
	Status string `json:"status"` // pending, in_progress, completed
}

// ChatTurnEnd ends a turn: how long it took, what it cost, what it
// touched and why it stopped.
type ChatTurnEnd struct {
	DurationMS int64   `json:"duration_ms,omitempty"`
	Cost       float64 `json:"cost,omitempty"`
	Files      int     `json:"files,omitempty"`
	Stop       string  `json:"stop,omitempty"` // ChatStop*
	Error      string  `json:"error,omitempty"`
	Checkpoint string  `json:"checkpoint,omitempty"`
	// Ref is the agent's own name for the turn (Codex's turn id), which a
	// rewind or a fork from it gives back.
	Ref string `json:"ref,omitempty"`
	// Context is how full the agent's context was as the turn ended, 0 to
	// 1, where the agent says (Claude Code's usage against its model's
	// window); absent where it does not.
	Context float64 `json:"context,omitempty"`
}

// Why a turn stopped.
const (
	ChatStopDone        = "done"
	ChatStopInterrupted = "interrupted"
	ChatStopFailed      = "failed"
	ChatStopAgentEnded  = "agent_ended"
)

// ChatCaps is what the agent's protocol can do, which decides what a
// client offers. A feature is never faked: Why says why one is missing.
type ChatCaps struct {
	Steer     bool `json:"steer,omitempty"`
	Interrupt bool `json:"interrupt,omitempty"`
	Rewind    bool `json:"rewind,omitempty"`
	Fork      bool `json:"fork,omitempty"`
	Plan      bool `json:"plan,omitempty"`
	Images    bool `json:"images,omitempty"`
	Compact   bool `json:"compact,omitempty"`
	// ForkLatest says a fork can start only from the newest turn: Claude
	// Code forks a whole conversation.
	ForkLatest bool `json:"fork_latest,omitempty"`
	Subagents  bool `json:"subagents,omitempty"`
	// SetModel is a change of model while the session runs.
	SetModel    bool     `json:"set_model,omitempty"`
	Models      []string `json:"models,omitempty"`
	Efforts     []string `json:"efforts,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	Commands    []string `json:"commands,omitempty"`
	// Why is why a feature is missing, by its JSON name.
	Why map[string]string `json:"why,omitempty"`
}

// The states of a chat.
const (
	ChatStarting = "starting"
	ChatIdle     = "idle"
	ChatWorking  = "working"
	ChatBlocked  = "blocked" // an approval or a question waits
	ChatEnded    = "ended"   // the agent's process ended; the next message resumes it
)

// The permissions a chat can run with, from the most careful.
const (
	ChatPermAsk         = "ask"
	ChatPermAcceptEdits = "accept_edits"
	ChatPermAuto        = "auto"
	ChatPermFull        = "full"
)

// ChatState is a chat's state as its host reports it, and the queue's as
// the server keeps it.
type ChatState struct {
	Agent   string `json:"agent,omitempty"`
	Label   string `json:"label,omitempty"`
	Backend string `json:"backend,omitempty"`
	Session string `json:"session,omitempty"`
	Version string `json:"version,omitempty"`
	State   string `json:"state"`
	// Turn is the newest turn's number.
	Turn int `json:"turn,omitempty"`
	// Stop is why the last turn ended (ChatStop*), Error what went wrong.
	Stop  string `json:"stop,omitempty"`
	Error string `json:"error,omitempty"`
	// Unresponsive says an interrupt has had no answer for a while:
	// time to offer Force stop.
	Unresponsive bool     `json:"unresponsive,omitempty"`
	Model        string   `json:"model,omitempty"`
	Effort       string   `json:"effort,omitempty"`
	Permission   string   `json:"permission,omitempty"`
	Plan         bool     `json:"plan,omitempty"`
	Caps         ChatCaps `json:"caps"`
	// Context is how much of the model's context the conversation fills,
	// 0 to 1, where the agent says.
	Context float64 `json:"context,omitempty"`
	// Attached says the host is connected to the server now.
	Attached bool `json:"attached,omitempty"`
	// Paused says the queue waits for chat.queue.resume, and PausedWhy
	// why: a Stop, a failure, a restart.
	Paused    bool   `json:"paused,omitempty"`
	PausedWhy string `json:"paused_why,omitempty"`
}

// ChatQueued is a message waiting for the turn running to end.
type ChatQueued struct {
	ID    string    `json:"id"`
	Text  string    `json:"text"`
	Files []string  `json:"files,omitempty"`
	Time  time.Time `json:"time"`
	By    string    `json:"by,omitempty"`
	// Context goes with Text, unseen (ChatSendParams.Context).
	Context string `json:"context,omitempty"`
}

// ChatSubscribeParams subscribes to pane ID's chat. A client that has
// some of it sends the Epoch and Seq it has and is sent only what changed;
// from another epoch (the journal was compacted) it is sent everything
// with Reset.
type ChatSubscribeParams struct {
	ID    string `json:"id"`
	Epoch string `json:"epoch,omitempty"`
	Seq   int64  `json:"seq,omitempty"`
}

// ChatBatch is a chat's items and state: chat.subscribe's reply, and each
// chat.batch event after it. Items replace those of the same ID when
// their Ver is newer. State is the whole state each time; Queue is sent
// whole whenever it changes, and is nil when it has not.
type ChatBatch struct {
	ID    string       `json:"id"`
	Epoch string       `json:"epoch"`
	Seq   int64        `json:"seq"`
	Reset bool         `json:"reset,omitempty"`
	Items []ChatItem   `json:"items"`
	State *ChatState   `json:"state,omitempty"`
	Queue []ChatQueued `json:"queue,omitempty"`
	// QueueSet says Queue is the queue now, even when it is empty.
	QueueSet bool `json:"queue_set,omitempty"`
}

// How chat.send hands a message to the agent.
const (
	// ChatDispatchQueue sends it once the agent is free: at once when it
	// already is.
	ChatDispatchQueue = "queue"
	// ChatDispatchSteer adds it to the turn running, where the agent can
	// take that; refused, with the reason, where it cannot.
	ChatDispatchSteer = "steer"
	// ChatDispatchNow sends it now, ahead of the queue, and is refused
	// while the agent works.
	ChatDispatchNow = "now"
)

// ChatSendParams sends Text to pane ID's agent. By is the client's name
// for itself, said on a queued card.
type ChatSendParams struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Files    []string `json:"files,omitempty"`
	Dispatch string   `json:"dispatch,omitempty"`
	By       string   `json:"by,omitempty"`
	// Context is read by the agent before Text and not shown in the chat:
	// what Ask Another Agent carries of the conversation before the
	// question. An older host sends Text alone.
	Context string `json:"context,omitempty"`
}

// ChatSendResult says what was done with it — "sent", "queued" or
// "steered" — and, for a message queued rather than steered, why.
type ChatSendResult struct {
	Done   string `json:"done"`
	Queued string `json:"queued,omitempty"` // the queued card's ID
	Why    string `json:"why,omitempty"`
}

// ChatQueueParams addresses pane ID's queue: Item is a queued card, Text
// its new text for edit, Delta how far to move it (−1 up, 1 down).
type ChatQueueParams struct {
	ID    string `json:"id"`
	Item  string `json:"item,omitempty"`
	Text  string `json:"text,omitempty"`
	Delta int    `json:"delta,omitempty"`
}

// ChatAnswerParams answers item Item at version Ver. By is the client's
// name for itself.
type ChatAnswerParams struct {
	ID     string     `json:"id"`
	Item   string     `json:"item"`
	Ver    int64      `json:"ver"`
	Answer ChatAnswer `json:"answer"`
	By     string     `json:"by,omitempty"`
}

// ChatInterruptParams stops pane ID's turn; Force ends the agent's
// process.
type ChatInterruptParams struct {
	ID    string `json:"id"`
	Force bool   `json:"force,omitempty"`
}

// ChatSetParams changes what pane ID's agent runs with; an empty field
// is left alone, and Plan only when PlanSet.
type ChatSetParams struct {
	ID         string `json:"id"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Permission string `json:"permission,omitempty"`
	Plan       bool   `json:"plan,omitempty"`
	PlanSet    bool   `json:"plan_set,omitempty"`
}

// ChatOutputParams asks for tool item Item's whole output.
type ChatOutputParams struct {
	ID   string `json:"id"`
	Item string `json:"item"`
}

// ChatOutput is a tool's whole output.
type ChatOutput struct {
	Text string `json:"text"`
}

// ChatHostAttachParams is a host saying which chat it is: the pane it
// runs in and the agent's session. Fresh says this host has just started,
// rather than reconnected after the server reloaded, which pauses a queue
// that had messages in it.
type ChatHostAttachParams struct {
	ID    string    `json:"id"`
	State ChatState `json:"state"`
	Fresh bool      `json:"fresh,omitempty"`
	// Journal is the conversation the chat was first kept under
	// ("claude-SESSION"), named when the host attaches again after its
	// agent took a session of its own making (/clear): the chat is the
	// same, and its journal with it. An older server opens the journal by
	// the session, as before.
	Journal string `json:"journal,omitempty"`
}

// ChatHostAttachResult is what the server has of the chat: the newest
// turn, so a host resuming a conversation counts on from it.
type ChatHostAttachResult struct {
	Turn int `json:"turn"`
}

// ChatHostEventParams is what changed, from the host: items, and its
// state when that changed.
type ChatHostEventParams struct {
	ID    string     `json:"id"`
	Items []ChatItem `json:"items,omitempty"`
	State *ChatState `json:"state,omitempty"`
}

// The things a host is told to do.
const (
	ChatCmdSend      = "send"
	ChatCmdSteer     = "steer"
	ChatCmdInterrupt = "interrupt"
	ChatCmdForce     = "force"
	ChatCmdAnswer    = "answer"
	ChatCmdSet       = "set"
	ChatCmdRewind    = "rewind"
)

// ChatHostCommand is one of them, for pane ID's host.
type ChatHostCommand struct {
	ID     string         `json:"id"`
	Op     string         `json:"op"`
	Text   string         `json:"text,omitempty"`
	Files  []string       `json:"files,omitempty"`
	Item   string         `json:"item,omitempty"`
	Answer *ChatAnswer    `json:"answer,omitempty"`
	Set    *ChatSetParams `json:"set,omitempty"`
	// Context is sent to the agent before Text, unseen in the chat.
	Context string `json:"context,omitempty"`
}

// ErrChatAnswered is chat.answer losing: the item was answered already
// (by whom is in the error's message and the item), it ended, or it
// changed since the version the client had.
const ErrChatAnswered = "chat_answered"

// ChatTurnParams names turn Turn of pane ID's chat: for chat.restore and
// chat.fork. Files, for chat.rewind, restores the files as well.
type ChatChangesParams struct {
	ID   string `json:"id"`
	Turn int    `json:"turn"`
	File string `json:"file,omitempty"`
}

// ChatChanges is what turn Turn changed: From and To are the checkpoints
// compared, To "" for the worktree now. Diff is File's, when one was asked.
type ChatChanges struct {
	Turn  int          `json:"turn"`
	From  string       `json:"from"`
	To    string       `json:"to,omitempty"`
	Files []FileChange `json:"files"`
	Diff  string       `json:"diff,omitempty"`
}

// ChatSearchParams is what chat.search looks for: all of Query's words,
// any case, in the messages, answers and commands of every chat (Kinds:
// user, assistant, tool; all when empty), of the Agents named (all when
// empty), at most Limit hits (100 when 0).
type ChatSearchParams struct {
	Query  string   `json:"query"`
	Agents []string `json:"agents,omitempty"`
	Kinds  []string `json:"kinds,omitempty"`
	Limit  int      `json:"limit,omitempty"`
}

// ChatSearchResult is what was found, newest chat first; More says the
// limit was reached.
type ChatSearchResult struct {
	Hits []ChatSearchHit `json:"hits"`
	More bool            `json:"more,omitempty"`
}

// ChatSearchHit is one item found: Chat its journal ("agent-session"),
// Pane the pane it is open in (else closed), the chat's agent, session,
// name and folder where known; the item's turn, id and kind, and the
// words around the hit.
type ChatSearchHit struct {
	Chat    string    `json:"chat"`
	Pane    string    `json:"pane,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Session string    `json:"session,omitempty"`
	Name    string    `json:"name,omitempty"`
	Cwd     string    `json:"cwd,omitempty"`
	Turn    int       `json:"turn"`
	Item    string    `json:"item"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Time    time.Time `json:"time,omitempty"`
}

// ChatAskParams asks agent To the question of turn Turn of pane ID's chat.
type ChatAskParams struct {
	ID   string `json:"id"`
	Turn int    `json:"turn"`
	To   string `json:"to"`
}

// ChatRace says a chat answers the same question as another (chat.ask):
// With is the other pane, Turn the turn of the chat that asked, Question
// what was asked.
type ChatRace struct {
	With     string `json:"with"`
	Turn     int    `json:"turn"`
	Question string `json:"question,omitempty"`
}

type ChatTurnParams struct {
	ID    string `json:"id"`
	Turn  int    `json:"turn"`
	Files bool   `json:"files,omitempty"`
}

// ChatRestoreResult says where what was in the worktree was saved before
// the files were put back.
type ChatRestoreResult struct {
	Stash string `json:"stash,omitempty"`
}
