// Package phone is the gateway `conch web` runs: HTTP and a WebSocket for a
// phone, in front of the local conch server, which it talks to as a client
// like the TUI does.
//
// The types in this file mirror the contract in docs/plans/phone-api.md one
// to one; change that file first when a shape here has to change.
package phone

import (
	"slices"
	"time"
)

// APIVersion is what hello reports, so a UI cached from an older build can
// see that it is out of date. 2 is machines: a pane ID is machine:pane,
// which is not something an older app can read.
const APIVersion = 2

// Features are the routes added since APIVersion 2, named in hello's
// features so a client can tell what this gateway answers before calling
// one; a gateway from before a feature answers 404 "no such route". They
// are additions, so they leave APIVersion alone: an app that knows none of
// them still works against this gateway.
const (
	FeatureProject      = "project"       // GET /api/project
	FeatureResources    = "resources"     // GET /api/resources
	FeatureAttach       = "attach"        // POST /api/attach
	FeatureGitReview    = "git.review"    // changes, diff, stage, review/note, commit, push, pr
	FeatureArtifacts    = "artifacts"     // GET /api/artifacts?pane=
	FeatureArtifactsAll = "artifacts.all" // GET /api/artifacts with no pane: every session's
	FeatureLimits       = "limits"        // GET /api/limits
	FeatureAsk          = "ask"           // GET /api/ask?pane=
	FeatureChatPicture  = "chat.picture"  // GET /api/chat/picture: a picture a chat names
	FeatureChat         = "chat"          // a Chat session: /api/chat and its send, answer, stop, queue
)

// featureRoutes is which routes each feature stands for, sorted by name.
var featureRoutes = map[string][]string{
	FeatureArtifacts:    {"GET /api/artifacts"},
	FeatureArtifactsAll: {"GET /api/artifacts"},
	FeatureAttach:       {"POST /api/attach"},
	FeatureGitReview: {"GET /api/changes", "GET /api/diff", "POST /api/stage", "POST /api/review/note",
		"POST /api/commit", "POST /api/push", "POST /api/pr"},
	FeatureAsk:         {"GET /api/ask"},
	FeatureChat:        {"GET /api/chat", "POST /api/chat/send", "POST /api/chat/answer", "POST /api/chat/stop", "POST /api/chat/queue", "POST /api/chat/set"},
	FeatureChatPicture: {"GET /api/chat/picture"},
	FeatureLimits:      {"GET /api/limits"},
	FeatureProject:     {"GET /api/project"},
	FeatureResources:   {"GET /api/resources"},
}

// features is hello's list: every feature, sorted.
func features() []string {
	out := make([]string, 0, len(featureRoutes))
	for f := range featureRoutes {
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}

// CookieName carries the device token.
const CookieName = "conch_device"

// CSRFHeader carries hello's csrf_token on state-changing requests.
const CSRFHeader = "X-CSRF-Token"

// LocalMachine is this computer, which is always listed and always first.
const LocalMachine = "local"

// Machine states, as the phone sees them.
const (
	MachineOnline     = "online"
	MachineConnecting = "connecting"
	MachineOffline    = "offline"
)

// Machine is one machine the gateway reaches. Agents counts what the list
// carries for it, so the app can show a machine with none without counting
// them itself; Detail says why an offline one is offline, for people.
type Machine struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	State  string `json:"state"`
	Agents int    `json:"agents"`
	Detail string `json:"detail,omitempty"`
	// Behind says this machine's conch is older than what the app needs,
	// in words for a person: "replies need a newer conch there". A phone
	// shows it beside the machine rather than offering something that
	// will be refused when it is tried. Empty for a machine that can do
	// everything — which is every machine on the same build.
	Behind string `json:"behind,omitempty"`
	// Missing names the capabilities it lacks, for a report rather than
	// for a person (internal/report's rule: facts, not contents).
	Missing []string `json:"missing,omitempty"`
	// Ref is what conch's commands call it in front of a pane — the
	// busybox of `conch read busybox:p3` — which is its label only when
	// no other machine answers to that name, disabled ones and those this
	// device was not given included (remote.RefName); its ID otherwise.
	// Empty for this computer, whose panes need no machine.
	Ref string `json:"ref,omitempty"`
	// Chat says an agent can be started there as a Chat session, and
	// ChatTasks that a task can (its conch has chat.v1, chat.task.v1).
	Chat      bool `json:"chat,omitempty"`
	ChatTasks bool `json:"chat_tasks,omitempty"`
}

// MachineList is GET /api/machines and the socket's "machines".
type MachineList struct {
	Machines []Machine `json:"machines"`
}

// Permissions, lowest first. A device with a higher one can do everything
// a lower one can.
const (
	PermView  = "view"
	PermReply = "reply"
	PermFull  = "full"
)

// permRank orders the permissions; 0 is none.
func permRank(p string) int {
	switch p {
	case PermView:
		return 1
	case PermReply:
		return 2
	case PermFull:
		return 3
	}
	return 0
}

// ValidPermission reports whether p names a permission.
func ValidPermission(p string) bool { return permRank(p) > 0 }

// allows reports whether a device with permission have may do what needs
// need. An unknown permission on either side allows nothing.
func allows(have, need string) bool {
	return permRank(have) > 0 && permRank(need) > 0 && permRank(have) >= permRank(need)
}

// Error codes. Clients act on the code; the message is for people.
const (
	CodeBadRequest        = "bad_request"
	CodeUnauthorized      = "unauthorized"
	CodeForbidden         = "forbidden"
	CodeNotFound          = "not_found"
	CodeAgentBlocked      = "agent_blocked"
	CodeNotWaiting        = "not_waiting"
	CodeQuestionChanged   = "question_changed"
	CodeNoChoices         = "no_choices"
	CodeHunkChanged       = "hunk_changed"
	CodePairExpired       = "pair_expired"
	CodeRateLimited       = "rate_limited"
	CodeServerUnavailable = "server_unavailable"
	CodeTooLarge          = "too_large"
)

// httpStatus is the status each code travels with.
var httpStatus = map[string]int{
	CodeBadRequest:        400,
	CodeUnauthorized:      401,
	CodeForbidden:         403,
	CodeNotFound:          404,
	CodeAgentBlocked:      409,
	CodeNotWaiting:        409,
	CodeQuestionChanged:   409,
	CodeNoChoices:         422,
	CodeHunkChanged:       409,
	CodePairExpired:       410,
	CodeRateLimited:       429,
	CodeServerUnavailable: 503,
	CodeTooLarge:          413,
}

// APIError is the one shape every error has, over HTTP and the socket.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

// ErrorBody wraps an APIError as it is sent.
type ErrorBody struct {
	Error *APIError `json:"error"`
}

// Agent states as the phone sees them: the server's "blocked" is sent as
// "waiting", the word the TUI uses.
const (
	StateWorking = "working"
	StateWaiting = "waiting"
	StateDone    = "done"
	StateIdle    = "idle"
)

// ProjectRef is the project an agent works in.
type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Agent is one agent, as the list and its updates carry it.
type Agent struct {
	Machine   string      `json:"machine"`
	Pane      string      `json:"pane"`
	Name      string      `json:"name"`
	Project   *ProjectRef `json:"project,omitempty"`
	Branch    string      `json:"branch,omitempty"`
	Agent     string      `json:"agent"`
	State     string      `json:"state"`
	Since     time.Time   `json:"since"`
	Title     string      `json:"title,omitempty"`
	CreatedBy string      `json:"created_by,omitempty"`
	CostUSD   float64     `json:"cost_usd,omitempty"`
	Failed    bool        `json:"failed"`
	// Question is there only while State is waiting.
	Question *Question `json:"question,omitempty"`
	// Review is what was said about its branch's diff and not yet handed
	// to it, oldest first: POST /api/review/send hands it over.
	Review []ReviewNote `json:"review,omitempty"`
	// Background is what the agent left running while it is not working
	// — a dev server, a watcher — from a server with agent.background.v1.
	Background []BackgroundJob `json:"background,omitempty"`
	// Chat says it is a Chat session (chat.v1): its conversation is read
	// and spoken to through /api/chat rather than off its screen.
	Chat bool `json:"chat,omitempty"`
}

// BackgroundJob is one program an agent left running. A server that
// counted it without saying what it is leaves all but the count empty.
type BackgroundJob struct {
	PID     int       `json:"pid,omitempty"`
	Command string    `json:"command,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	Ports   []int     `json:"ports,omitempty"`
}

// ReviewNote is one comment on an agent's branch, written in the TUI's
// changes view, from the command line or by a reviewing agent, or on the
// branch's pull request (GitHub: By is the reviewer, URL the comment,
// Replies the rest of its thread, Outdated that its lines have changed).
// Where is the file and the line or hunk it is about, for people.
type ReviewNote struct {
	ID       string        `json:"id"`
	Where    string        `json:"where"`
	Note     string        `json:"note"`
	By       string        `json:"by,omitempty"`
	GitHub   bool          `json:"github,omitempty"`
	URL      string        `json:"url,omitempty"`
	Outdated bool          `json:"outdated,omitempty"`
	Replies  []ReviewReply `json:"replies,omitempty"`
}

// ReviewReply is a later comment in a pull request's thread.
type ReviewReply struct {
	By   string `json:"by,omitempty"`
	Note string `json:"note"`
}

// Question is what a waiting agent asks. Choices is empty when they
// couldn't be read off the screen; the phone then offers only the terminal.
type Question struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Choices []Choice `json:"choices"`
}

// Choice is one answer to a question.
type Choice struct {
	Choice  string `json:"choice"`
	Label   string `json:"label"`
	Default bool   `json:"default,omitempty"`
}

// Kinds of pane.
const (
	KindAgent    = "agent"
	KindTerminal = "terminal"
)

// Pane is any pane, an agent's or a plain terminal's: the Agent object
// with its kind and directory. A terminal's agent is "", its state idle,
// and since is when it started.
type Pane struct {
	Agent
	Kind string `json:"kind"`
	Cwd  string `json:"cwd,omitempty"`
}

// PaneList is GET /api/panes and the socket's "panes".
type PaneList struct {
	Panes []Pane `json:"panes"`
}

// NewPaneRequest is POST /api/panes: a terminal, or an agent with an
// optional first message, in a project's folder or the home folder.
type NewPaneRequest struct {
	Kind string `json:"kind"`
	// Machine is where to start it; "" is this computer. A project ID is
	// that machine's own.
	Machine string `json:"machine,omitempty"`
	Project string `json:"project,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Name    string `json:"name,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	// Chat starts the agent as a Chat session (Machine.Chat says where),
	// on ChatModel ("" is the agent's own).
	Chat      bool   `json:"chat,omitempty"`
	ChatModel string `json:"chat_model,omitempty"`
}

// NewPaneResponse is the pane started.
type NewPaneResponse struct {
	Pane string `json:"pane"`
}

// CloseRequest is POST /api/close.
type CloseRequest struct {
	Pane string `json:"pane"`
}

// CloseResponse says the pane is closed.
type CloseResponse struct {
	Pane   string `json:"pane"`
	Closed bool   `json:"closed"`
}

// RenameRequest is POST /api/rename, and its response.
type RenameRequest struct {
	Pane string `json:"pane"`
	Name string `json:"name"`
}

// AttachResponse is POST /api/attach?pane=…&name=…, whose body is the
// file itself. Path is where it was saved on the pane's machine; Rel is
// the same from the pane's folder (".conch/attachments/settings.png"),
// left out with Note when the pane had no folder to save it in and it went
// to conch's uploads folder there instead. Size is in bytes.
type AttachResponse struct {
	Pane string `json:"pane"`
	Path string `json:"path"`
	Rel  string `json:"rel,omitempty"`
	Size int64  `json:"size"`
	Note string `json:"note,omitempty"`
}

// BranchChanges is GET /api/changes?pane=…: the branch the pane is on,
// as the TUI's changes view reads it — the uncommitted files where it is
// checked out, and its commits ahead of the base, newest first. Ahead and
// Behind count commits against the project's base branch. Files and
// Commits are never null; PR is its pull request, when it has one.
type BranchChanges struct {
	Pane    string          `json:"pane"`
	Branch  string          `json:"branch"`
	Base    string          `json:"base"`
	Ahead   int             `json:"ahead,omitempty"`
	Behind  int             `json:"behind,omitempty"`
	Files   []ChangedFile   `json:"files"`
	Commits []CommitSummary `json:"commits"`
	PR      *BranchPR       `json:"pr,omitempty"`
}

// File states and how much of a file is staged.
const (
	FileModified  = "modified"
	FileAdded     = "added"
	FileDeleted   = "deleted"
	FileRenamed   = "renamed"
	FileUntracked = "untracked"

	StagedNone    = "none"
	StagedPartial = "partial"
	StagedAll     = "all"
)

// ChangedFile is one uncommitted file. OldPath is a rename's old name;
// Staged says how much of it is in the index.
type ChangedFile struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Staged  string `json:"staged"`
	Binary  bool   `json:"binary,omitempty"`
}

// CommitSummary is one commit: Short is the abbreviated SHA.
type CommitSummary struct {
	SHA     string    `json:"sha"`
	Short   string    `json:"short"`
	Subject string    `json:"subject"`
	Author  string    `json:"author,omitempty"`
	At      time.Time `json:"at"`
}

// BranchPR is a branch's pull request: State as PullRequest's, Checks never
// null.
type BranchPR struct {
	Number int       `json:"number"`
	URL    string    `json:"url"`
	State  string    `json:"state"`
	Checks []PRCheck `json:"checks"`
}

// FileDiff is GET /api/diff?pane=…&path=…[&commit=…]: one file's diff cut
// into hunks. Truncated says hunks were left out to keep it small.
type FileDiff struct {
	Path      string     `json:"path"`
	OldPath   string     `json:"old_path,omitempty"`
	Binary    bool       `json:"binary"`
	Truncated bool       `json:"truncated"`
	Hunks     []DiffHunk `json:"hunks"`
}

// DiffHunk is one hunk. ID names it to POST /api/stage for as long as the
// worktree stays as it is; Staged says it is in the index.
type DiffHunk struct {
	ID     string     `json:"id"`
	Header string     `json:"header"`
	Staged bool       `json:"staged"`
	Lines  []DiffLine `json:"lines"`
}

// DiffLine is one line of a hunk: K is " ", "+" or "-"; Old and New its
// numbers in the old and new file, the one it is not in left out.
type DiffLine struct {
	K   string `json:"k"`
	Old int    `json:"old,omitempty"`
	New int    `json:"new,omitempty"`
	T   string `json:"t"`
}

// StageRequest is POST /api/stage: a file, or one of its hunks, put in
// the index or (Unstage) taken out of it.
type StageRequest struct {
	Pane    string `json:"pane"`
	Path    string `json:"path"`
	Hunk    string `json:"hunk,omitempty"`
	Unstage bool   `json:"unstage,omitempty"`
}

// StageResponse is how much of the file is staged now.
type StageResponse struct {
	Pane   string `json:"pane"`
	Path   string `json:"path"`
	Staged string `json:"staged"`
}

// NoteRequest is POST /api/review/note: a note on a line of the pane's
// branch, for its agent. Side is "new" (the default) or "old", the side
// of the diff Line counts on. The answer is the ReviewNote made.
type NoteRequest struct {
	Pane string `json:"pane"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side,omitempty"`
	Note string `json:"note"`
}

// CommitRequest is POST /api/commit: what is staged, or with All every
// change, untracked files included.
type CommitRequest struct {
	Pane    string `json:"pane"`
	Message string `json:"message"`
	All     bool   `json:"all,omitempty"`
}

// CommitResponse is the commit made.
type CommitResponse struct {
	Pane    string `json:"pane"`
	SHA     string `json:"sha"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
}

// PushRequest is POST /api/push.
type PushRequest struct {
	Pane string `json:"pane"`
}

// PushResponse says which branch went to which remote.
type PushResponse struct {
	Pane   string `json:"pane"`
	Branch string `json:"branch"`
	Remote string `json:"remote"`
}

// PRRequest is POST /api/pr: an empty Title takes the title and
// description from the commits.
type PRRequest struct {
	Pane  string `json:"pane"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	Draft bool   `json:"draft,omitempty"`
}

// PRResponse is the branch's pull request: the one opened, or the one
// already open.
type PRResponse struct {
	Pane   string `json:"pane"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Frame is a pane's screen as the server renders it: a snapshot, drawn
// whole each time.
type Frame struct {
	Pane      string   `json:"pane"`
	Cols      int      `json:"cols"`
	Rows      int      `json:"rows"`
	Lines     []string `json:"lines"`
	Offset    int      `json:"offset"`
	History   int      `json:"history"`
	AltScreen bool     `json:"alt_screen"`
	// Mouse says the program asked for mouse input: the wheel scrolls its
	// own view (an agent's conversation) rather than the pane's history.
	Mouse bool `json:"mouse"`
}

// Project is a project a task can be started in.
type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	Base string `json:"base,omitempty"`
}

// ProjectDetail is GET /api/project: a project's worktrees, its pull
// requests and their checks, and what its agents have spent — the TUI's
// project page. Worktrees and PRs are empty, never absent: a plain folder
// has neither, and a server without pull requests (project.pr.v1) has no
// PRs. Usage is absent while none of its agents has reported any.
type ProjectDetail struct {
	Project   Project       `json:"project"`
	Worktrees []Worktree    `json:"worktrees"`
	PRs       []PullRequest `json:"prs"`
	Usage     *ProjectUsage `json:"usage,omitempty"`
}

// Worktree is a checkout of the project. Ahead and Behind are its
// branch's commits against the project's base branch, so the main
// checkout's are 0; Added and Removed are the uncommitted lines. Panes are
// the agents working on its branch, as machine:pane.
type Worktree struct {
	Branch  string   `json:"branch"`
	Path    string   `json:"path"`
	Base    bool     `json:"base,omitempty"`
	Panes   []string `json:"panes,omitempty"`
	Ahead   int      `json:"ahead,omitempty"`
	Behind  int      `json:"behind,omitempty"`
	Added   int      `json:"added,omitempty"`
	Removed int      `json:"removed,omitempty"`
	Dirty   bool     `json:"dirty,omitempty"`
	PR      int      `json:"pr,omitempty"`
}

// Pull request states.
const (
	PROpen   = "open"
	PRDraft  = "draft"
	PRMerged = "merged"
	PRClosed = "closed"
)

// PullRequest is a branch's pull request: the server keeps one a branch,
// an open one before any other. Checks are its checks one by one, empty
// when it has none or the server is too old to say them singly.
type PullRequest struct {
	Number int       `json:"number"`
	Title  string    `json:"title"`
	Branch string    `json:"branch"`
	URL    string    `json:"url,omitempty"`
	State  string    `json:"state"`
	Checks []PRCheck `json:"checks"`
	// Review is GitHub's decision in words: "approved", "changes
	// requested" or "review required".
	Review string `json:"review,omitempty"`
}

// PRCheck is one check: State is pass, fail or pending.
type PRCheck struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// ProjectUsage is what the project's agents conch sees have used so far,
// as the TUI's project page sums it: only Claude Code and OpenCode report
// a cost, so CostAgents says how many of Agents CostUSD stands for.
// Input counts cache reads and writes.
type ProjectUsage struct {
	Agents       int     `json:"agents"`
	CostUSD      float64 `json:"cost_usd,omitempty"`
	CostAgents   int     `json:"cost_agents,omitempty"`
	InputTokens  int     `json:"input_tokens,omitempty"`
	OutputTokens int     `json:"output_tokens,omitempty"`
}

// Resources is GET /api/resources: what this computer and conch on it are
// using, as the TUI's resource monitor adds it up. CPU is a rate, worked
// out between two samples; a CPU field is left out when it cannot be
// (cpu_percent on a system conch cannot read it on). 1.0 of CPUCores is
// one core busy; CPUPercent is the whole machine, 0–100. Memory is in
// bytes; MemUsed is what free(1) or Activity Monitor calls used, without
// the file cache (procs.Memory). Panes are never null.
type Resources struct {
	Machine    string          `json:"machine"`
	SampledAt  time.Time       `json:"sampled_at"`
	Cores      int             `json:"cores"`
	CPUPercent *float64        `json:"cpu_percent,omitempty"`
	MemTotal   int64           `json:"mem_total"`
	MemUsed    int64           `json:"mem_used"`
	Conch      ResourceUse     `json:"conch"`
	Panes      []PaneResources `json:"panes"`
}

// ResourceUse is a group of processes: conch's is the server with every
// pane and everything they started.
type ResourceUse struct {
	CPUCores *float64 `json:"cpu_cores,omitempty"`
	Mem      int64    `json:"mem"`
}

// PaneResources is one pane: its program and everything it started.
// Procs counts those processes; Top names up to three that used the most
// CPU (memory breaking ties), the pane's own shell left out while
// something else runs under it. Top is never null.
type PaneResources struct {
	Pane     string   `json:"pane"`
	CPUCores *float64 `json:"cpu_cores,omitempty"`
	Mem      int64    `json:"mem"`
	Procs    int      `json:"procs"`
	Top      []string `json:"top"`
}

// PairRequest is POST /pair.
type PairRequest struct {
	Code       string `json:"code"`
	DeviceName string `json:"device_name"`
	// Name is taken for DeviceName when that is not given: a client
	// written by hand sends "name", and was listed as "phone" (#199).
	Name string `json:"name,omitempty"`
}

// PairResponse answers it, along with the cookie.
type PairResponse struct {
	DeviceID   string `json:"device_id"`
	Permission string `json:"permission"`
}

// Hello is GET /api/hello.
type Hello struct {
	APIVersion   int    `json:"api_version"`
	ConchVersion string `json:"conch_version"`
	DeviceID     string `json:"device_id"`
	Permission   string `json:"permission"`
	CSRFToken    string `json:"csrf_token"`
	// Machines is every machine the gateway reaches, local first, so the
	// app can draw them before asking for anything else.
	Machines []Machine `json:"machines"`
	// Features names the routes added since APIVersion 2 that this
	// gateway answers (FeatureProject and the rest); absent from a
	// gateway older than them.
	Features []string `json:"features,omitempty"`
}

// AgentList is GET /api/agents and the socket's "agents".
type AgentList struct {
	Agents []Agent `json:"agents"`
}

// ProjectList is GET /api/projects.
type ProjectList struct {
	Projects []Project `json:"projects"`
}

// ReplyRequest is POST /api/reply.
type ReplyRequest struct {
	Pane string `json:"pane"`
	Text string `json:"text"`
}

// ReplyResponse says which turn of the agent answers the reply.
type ReplyResponse struct {
	Pane  string `json:"pane"`
	Agent string `json:"agent"`
	Turn  int    `json:"turn"`
}

// ReviewSendRequest is POST /api/review/send: hand the comments on the
// pane's branch to the agent in it.
type ReviewSendRequest struct {
	Pane string `json:"pane"`
}

// ReviewSendResponse says how many went, and which turn answers them.
type ReviewSendResponse struct {
	Pane  string `json:"pane"`
	Agent string `json:"agent"`
	Sent  int    `json:"sent"`
	Turn  int    `json:"turn"`
}

// AnswerRequest is POST /api/answer: a choice, and the question it answers.
type AnswerRequest struct {
	Pane       string `json:"pane"`
	QuestionID string `json:"question_id"`
	Choice     string `json:"choice"`
}

// AnswerResponse says the choice's keys went in.
type AnswerResponse struct {
	Pane string `json:"pane"`
	Sent bool   `json:"sent"`
}

// TaskRequest is POST /api/task. Machine is where to start it; "" is this
// computer, and the project is that machine's own..
type TaskRequest struct {
	Machine string `json:"machine,omitempty"`
	Project string `json:"project"`
	Agent   string `json:"agent,omitempty"`
	Name    string `json:"name,omitempty"`
	Prompt  string `json:"prompt"`
	// Tries starts the same task more than once, each on a branch of its
	// own, to keep the best: what `conch task -n` does. 0 and 1 are one.
	Tries int `json:"tries,omitempty"`
	// Chat starts each as a Chat session (Machine.ChatTasks says where),
	// on ChatModel.
	Chat      bool   `json:"chat,omitempty"`
	ChatModel string `json:"chat_model,omitempty"`
}

// MaxTries is the most tries a task may be started with from a phone.
const MaxTries = 3

// TaskResponse is the pane the task started in. With tries, Pane is the
// first, and Panes every one in order. Failed says why a later try did
// not start, when an earlier one did: those run on, so the answer is
// what started rather than an error that would leave them unseen.
type TaskResponse struct {
	Pane     string   `json:"pane"`
	Worktree string   `json:"worktree,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Panes    []string `json:"panes,omitempty"`
	Failed   string   `json:"failed,omitempty"`
}

// PushKey is GET /api/push/key.
type PushKey struct {
	VAPIDPublicKey string `json:"vapid_public_key"`
}

// PushKeys are a push subscription's keys, as the browser gives them.
type PushKeys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// PushSubscription is POST /api/push/subscribe; DELETE names the endpoint
// alone.
type PushSubscription struct {
	Endpoint string   `json:"endpoint"`
	Keys     PushKeys `json:"keys"`
	On       []string `json:"on,omitempty"`
}

// Socket message types.
const (
	MsgAgentsWatch = "agents.watch"
	MsgFrameOpen   = "frame.open"
	MsgFrameClose  = "frame.close"
	MsgKeys        = "keys"
	MsgPing        = "ping"
	MsgPanesWatch  = "panes.watch"
	MsgText        = "text"
	MsgScroll      = "scroll"
	MsgResize      = "resize"
	MsgWheel       = "wheel"

	MsgAgents    = "agents"
	MsgAgent     = "agent"
	MsgAgentGone = "agent.gone"
	MsgFrame     = "frame"
	MsgError     = "error"
	MsgPong      = "pong"
	MsgBye       = "bye"

	MsgMachines    = "machines"
	MsgPanes       = "panes"
	MsgPaneChanged = "pane.changed"
	MsgPaneGone    = "pane.gone"
)

// Reasons a socket is closed for.
const (
	ByeRevoked      = "revoked"
	ByeServerGone   = "server_gone"
	ByeShuttingDown = "shutting_down"
)

// ClientMessage is what the phone sends on the socket. ID, when given, is
// repeated by the answer.
type ClientMessage struct {
	Type string   `json:"type"`
	ID   string   `json:"id,omitempty"`
	Pane string   `json:"pane,omitempty"`
	Keys []string `json:"keys,omitempty"`
	Text string   `json:"text,omitempty"`
	// Offset is how many lines back into history a scroll goes; 0 is live.
	Offset int `json:"offset,omitempty"`
	// Direction and Count are a wheel's: up or down, that many steps.
	Direction string `json:"direction,omitempty"`
	Count     int    `json:"count,omitempty"`
	// Cols and Rows resize the pane itself, for a window that can show
	// more than the laptop gave it.
	Cols int `json:"cols,omitempty"`
	Rows int `json:"rows,omitempty"`
}

// ServerMessage is what the gateway sends on the socket; Type says which
// of the other fields are there.
type ServerMessage struct {
	Type     string     `json:"type"`
	ID       string     `json:"id,omitempty"`
	Agents   *[]Agent   `json:"agents,omitempty"`
	Machines *[]Machine `json:"machines,omitempty"`
	Panes    *[]Pane    `json:"panes,omitempty"`
	Info     *Pane      `json:"info,omitempty"`
	Agent    *Agent     `json:"agent,omitempty"`
	Pane     string     `json:"pane,omitempty"`
	Frame    *Frame     `json:"frame,omitempty"`
	Error    *APIError  `json:"error,omitempty"`
	Reason   string     `json:"reason,omitempty"`
}

// socketNeeds is the permission each socket message needs. A type that
// isn't here is refused.
var socketNeeds = map[string]string{
	MsgAgentsWatch: PermView,
	MsgFrameOpen:   PermView,
	MsgFrameClose:  PermView,
	MsgKeys:        PermFull,
	MsgPing:        PermView,
	MsgPanesWatch:  PermView,
	MsgText:        PermFull,
	MsgScroll:      PermView,
	MsgResize:      PermReply,
	MsgWheel:       PermReply,
}

// Resize bounds. A pane may be made as small as a phone and as large as a
// wide screen, and no further: a program given a thousand columns draws a
// thousand columns, and every client watching pays for them.
const (
	MinPaneCols, MaxPaneCols = 20, 500
	MinPaneRows, MaxPaneRows = 5, 200
)
