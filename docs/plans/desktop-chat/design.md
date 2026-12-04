# Agent Chat in Conch.app — design

Status: proposal, 2026-11-28. For the release after 0.2.3. Desktop
(Conch.app) only; the TUI and the phone keep what they have, and the
server work is shaped so the phone can draw the same thing later.
Mock: [mock.html](mock.html) (eight artboards; PNGs in `shots/`).

## What we're building

Every agent session is one of two kinds, chosen by the person:

| | **Terminal** (today, improved) | **Chat** (new) |
| --- | --- | --- |
| What runs in the pane | the agent's own TUI | `conch chat`, a host that talks to the agent over its protocol and draws a plain log |
| Where the chat comes from | the agent's transcript, read by the server (`agent.chat`) | the protocol's own events, kept in a journal |
| Sending | typed into the TUI | `turn/start`, a stream-json user message, `session/prompt` |
| Approvals, questions | answered with the agent's own keys | answered through the protocol |
| Steer, rewind, fork, plan, model switch | no | where the agent's protocol has them |

The default is per agent and per machine (Settings › Agents, artboard 1).
Fresh installs stay on Terminal. The agent menu can start either kind (⌥),
and **Continue as Chat / Continue in Terminal** resumes the *same*
conversation in the other kind: Claude Code's stream-json and its TUI share
session files, and Codex's `app-server` and its TUI share rollouts, so this
is a resume, not a copy. Orca can only copy a conversation across. ACP
agents resume through `session/load`.

This follows Orca's split (terminal-backed chat plus structured chat) and
borrows from T3 Code where it is better: dispatch modes, a queue kept on the
server, checkpoints as git refs, capability flags rather than checks on the
agent's name, and settling every open item when a turn ends. It also avoids
what T3 Code's issue tracker shows going wrong (see *Risks*).

## The key decision: a chat session is still a pane

Orca runs structured agents in its main process and T3 Code in a Node
server, so neither can show a structured session's terminal, and both
needed a second lifecycle for them. In conch a Chat session is **a pane
whose program is `conch chat`**, generalising what `conch acp`
(`internal/acp`) already does for ACP agents:

```
Conch.app ──socket/bridge──► conch server ──pty──► conch chat (host) ──stdio──► claude / codex app-server / ACP agent
     ▲                         │   ▲                     │
     └─ chat.subscribe ◄───────┘   └──── chat.host.* ◄───┘  (the host is a client of its own server)
```

That one choice gives us, with no new machinery:

- **Survives the app closing and a server hot reload.** The pane's pty
  carries through `syscall.Exec` as every pane's does; the host's socket
  connection is a client's and reconnects like one.
- **Everything that already lists, scopes and counts panes keeps working**:
  the tree, tabs and splits, Needs you, the ⚑ pill, notifications, teams,
  `conch read`, the scope walk (the agent's process is under the pane's
  program), pane tokens, autopilot and factory turns, usage and accounts,
  remote machines over the bridge.
- **"▮ Terminal" on a Chat session** shows its log: the host draws a plain
  transcript in its pane, as `conch acp` does.
- **State** comes from OSC 7501, which the host reports from the protocol
  itself (working, `blocked:kind=permission`, done). No screen rules.

The **server** owns what more than one client must agree on: the journal
fan-out, the message queue, first-wins answers, checkpoints. The **host**
owns the agent process and translation from its protocol.

## Components

### 1. `internal/chat`: model and journal (Go, new)

One render model for all three protocols and for the transcript reader,
so Conch.app has one chat view.

```go
type Item struct {
    ID     string    // stable; an update replaces the item with this ID
    Turn   int       // the user turn it belongs to
    Kind   string    // see below
    Ver    int64     // bumped on every change; CAS for answers
    Time   time.Time
    // kind-specific, all omitempty:
    Role, Text, Reasoning string
    Tool  *ToolCall   // name, input, input_kind, output (capped), state, ended_as
    Diff  *FileChange // path, patch (capped), adds, dels
    Ask   *Approval   // title, tool, input, reason, rule, options[{id,label,intent}], answer, answered_by
    Quest *Questions  // []{header, question, options[{label,desc}], multi, free}, answers, answered_by
    Plan  *Plan       // markdown, state proposed|accepted|rejected
    Todos []Todo
    Turn  *TurnInfo   // state running|done|interrupted|failed|ended_with_agent, duration, cost, ctx_used, checkpoint
    Sub   *Subagent   // id, label, state, items count
    Note  *Note       // compaction, handoff, fork, error, unknown provider frame
}
```

Kinds: `user`, `assistant`, `reasoning`, `tool`, `diff`, `approval`,
`question`, `plan`, `todos`, `turn`, `subagent`, `note`. Unknown fields and
kinds from a newer host degrade to a `note` drawn as plain text. Orca's
`openEnum`.

**Journal**: append-only JSONL per session at
`$CONCH_HOME/chats/<session>.jsonl` on the agent's machine, plus a small
`index.json`. JSONL rather than SQLite keeps conch free of cgo and new
dependencies, and it is how conch keeps everything else. Rules:

- Streaming text is **coalesced** in the host (flush every 100 ms or 2 KB)
  and only the item's final text is journaled. Deltas go over the wire
  but not to disk. T3 Code stored every reasoning delta and one user had
  2.2 GB in a day (#23365).
- Tool output over 64 KB is kept in a side file and sent only on request
  (`chat.output`), as T3 Code omits large output from its wire.
- A torn last line (crash mid-write) is dropped on load, never fatal.
- A journal is compacted when it passes 50 MB: items superseded by a later
  version are dropped.

### 2. `conch chat`: the host (Go, new; grows out of `conch acp`)

`conch chat -agent NAME [-resume ID] [-mode chat]` runs in a pane, starts
the agent and speaks one of three backends behind one interface:

```go
type Backend interface {
    Start(ctx, Resume) (Session, error)
    Caps() Caps // steer, interrupt, rewind, fork, plan, models, effort, images, slash, compact, subagents
}
type Session interface {
    Send(Msg, Dispatch) error     // queue | steer | now
    Interrupt() error
    Answer(itemID string, Answer) error
    Set(Settings) error           // model, effort, plan, permission mode
    Rewind(turn int) error; Fork(turn int) (resumeID string, err error); Compact() error
    Events() <-chan Event         // already in the chat.Item model
}
```

| Backend | Agents | Transport |
| --- | --- | --- |
| `claude` | Claude Code | the `claude` CLI in stream-json mode, the same control protocol the Agent SDK speaks (`--input-format stream-json --output-format stream-json --verbose --permission-prompt-tool stdio`; `can_use_tool`, `interrupt`, `set_permission_mode`, `set_model` control requests). Written in Go, no Node. Uses the person's own `claude` login and account. |
| `codex` | Codex | `codex app-server` JSON-RPC: `thread/start`/`resume`/`fork`, `turn/start`/`steer`/`interrupt`, `thread/compact/start`, `item/*`, `turn/diff/updated`, `turn/plan/updated`, `item/tool/requestUserInput`, approval requests. |
| `acp` | Gemini CLI, Kimi, Qwen, Goose, Cline and any `[acp]` manifest | `internal/acp` as it is, with a per-agent quirks table when one is needed. Strict spec otherwise. |

Exact flags and message shapes are pinned to a CLI version in phase 0 and
tested against **recorded real transcripts** (T3 Code's approach). The CLI
version is checked at start, and a CLI older than the pinned one falls back
to Terminal with a message.

The host also:

- **Draws the log** in its pane (plain scrolling text, like `conch acp`)
  and reports state over OSC 7501.
- **Connects to its own server** (`chat.host.attach{pane}`, authenticated
  by the pane's `CONCH_TOKEN`), streams events up and takes commands down.
  If the server is away (reload), it buffers events and keeps the agent
  running.
- **Settles everything when a turn ends.** On the turn's end, an interrupt
  or the agent's exit, every open tool, subagent, approval and question is
  closed with an `ended_as` ("interrupted", "ended with the agent"), never
  left spinning.
- **Escalates Stop**: interrupt; if no turn end arrives within 10 s,
  `run_interrupt` reports it unresponsive and the client offers Force stop,
  which kills the agent process. The conversation is kept, and the next
  message resumes it.

### 3. Server (Go, `internal/server/chat*.go`)

New methods (capability **`chat.v1`**, which is also how a client knows a
remote machine can start Chat sessions):

| Method | What |
| --- | --- |
| `chat.subscribe{pane, cursor}` → `snapshot` then `chat.batch` events | items since the cursor; `reset` when the journal was compacted or replaced |
| `chat.send{pane, text, attachments, dispatch}` | `dispatch`: `queue` (default), `steer`, `now`. Refused with a reason if the backend lacks `steer`. |
| `chat.queue.{list,edit,move,drop,resume}` | the queue is the server's, in `chats/<id>.queue.json`. It pauses after Stop, a failure or a restart, and `resume` restarts it. |
| `chat.answer{pane, item, ver, answer}` | **compare-and-set** on `ver`: a second device's answer gets "already answered on iPhone". Writes `answered_by`. |
| `chat.interrupt{pane, force}` | forwards to the host; `force` ends the agent process |
| `chat.set{pane, model, effort, plan, permission}` | mid-session changes; refused, never faked, when the backend can't make them |
| `chat.rewind{pane, turn, files}`, `chat.fork{pane, turn}` | refused **before anything is touched** when `Caps` lacks them. `files` restores from the checkpoint (below). Fork starts a new pane on a new worktree branch. |
| `chat.compact{pane}`, `chat.output{pane, item}` | compact the conversation; fetch large output |
| `chat.host.attach`, `chat.host.event`, `chat.host.command` | the host's own channel (pane-token only) |

All of these go in `scoped` with a verb, and in the token tables:
subscribe and output are *read*, send and answer are *prompt*, and the rest
are *drive*.

**Checkpoints**: at each turn's start, the server writes the worktree's
state to a hidden ref (`refs/conch/checkpoints/<session>/<turn>`, made by
`git stash create` plus `update-ref`, which touches neither the index nor
the working tree). Rewind with files first saves anything uncommitted to
`refs/conch/stash/…`, then restores. Refs are dropped when the session is
deleted, and kept for 14 days otherwise. This works in Terminal sessions
too, from the turn boundaries their transcripts give.

**Terminal sessions** use the same model: `agent.chat`'s transcript reader
emits `chat.Item`s and `chat.subscribe` serves both kinds, so Conch.app has
one renderer. Sending in Terminal mode is `agent.prompt` as today, and
answers are typed keys. Orca's rules, kept as tests:

- Questions are answered with arrows and Enter, never pasted text.
- An approval is answered with its numbered key.
- Stop never sends a second Esc to Claude Code or Codex, where Esc-Esc
  means rewind.
- Mail from another agent is never typed into a TUI. Only "run
  `conch inbox`" is typed, and only when the agent is idle.

**Adapters**: `internal/adapter` gains `ChatBackend` per agent (`claude`,
`codex`, `acp`, or none), and `config.toml` gains:

```toml
[agents.claude]
opens_as = "chat"        # "terminal" (default) | "chat"
[chat]
permission = "ask"       # ask | accept_edits | auto | full — never more than the agent enforces
follow_up  = "queue"     # queue | steer
checkpoints = true
```

### 4. Conch.app (Swift)

- **ConchKit**: `ChatModel` (the item model, decoding optionals for
  `omitempty`), `ChatStore` (subscribe, apply batches by ID and `ver`, the
  cursor, reset), and a pure `ChatTimeline` that groups items into rows
  (work fold, turn footer, cards). This is where the tests live, as
  `ChatAttach`/`ChatStop` are tested now.
- **ConchApp**: `ChatView` is rebuilt on `ChatTimeline`; it is the view for
  both kinds, with features shown off rather than hidden, from `Caps`:
  - **Pane content**: Chat or Terminal, ⌘⇧J flips between them.
  - **Composer**: model, effort, plan and permission pills; context meter;
    `/` `$` `@` `#` menus; pastes over 32 KB become a file; comment chips;
    queue cards.
  - **Cards**: approval, question panel, plan, diff (opens the existing git
    tab), todo, subagent.
  - **Sheets**: Edit from here, Fork.
  - **Settings › Agents**: "Open new sessions as" and the chat defaults.
- The existing workbench Chat leaf (`WorkbenchView`) becomes this same view
  beside a Terminal session.
- Replaces the 1–5 s polling of `agent.chat` with `chat.subscribe`. A
  server without `chat.v1` keeps the polling path.

## Compatibility

- A server without `chat.v1`: Conch.app offers Terminal only on that
  machine, saying "busybox runs conch 0.2.2 — Upgrade" (artboard 8).
  Terminal sessions are unchanged.
- An older Conch.app on a newer server: a Chat pane is a pane; it draws
  its log terminal and `agent.chat` still answers from the journal.
- Reload state: a Chat pane needs nothing new, since its pty carries. The
  queue and the CAS versions are files, not memory.
- A journal from a newer conch: unknown kinds become `note`s, as above.

## Phases

0. **Spike (1 wk)**: Go stream-json client for `claude` and app-server
   client for `codex` against a pinned CLI each; record real sessions as
   test fixtures (run once by hand, never in CI).
1. **Model + journal + host (Claude, Codex, ACP)** with the log terminal
   and OSC 7501; `chat.v1` subscribe, send (queue/now), answer with CAS,
   interrupt/force.
2. **Conch.app chat view** (artboards 2–4, 7), Settings choice (1), ⌘⇧J,
   Continue as Chat or Terminal, transcript items for Terminal sessions.
3. **Steer, server queue, plan mode, model/effort/permission** (3, 5).
4. **Checkpoints, rewind, fork, diff comments, compact** (6), menus and
   edge states (8).
5. Docs (`web/src/app/docs/mac-app`, agents, sessions), e2e rows, then the
   phone (it reads the same `chat.subscribe`).

## Tests (beyond each package's unit tests)

- **Backends**: replay recorded protocol transcripts through each backend
  and assert the item stream. Use fake agents (`internal/tools/acpfake`
  grows siblings `claudefake`, `codexfake`) for live paths. Never a real
  agent.
- **Edge cases**:
  - a turn ends while an approval is open;
  - a steer while a question is pending (must not cancel it, T3 #26841);
  - a send just after Stop (queues, T3 #42910);
  - a steer before the first turn starts (T3 #22531);
  - the agent exits mid-tool;
  - a server reload mid-turn (the host buffers, then replays);
  - two clients answer at once (one wins);
  - a torn journal line, a 50 MB journal, a 10 MB tool output;
  - an older server lacking `chat.v1`;
  - a remote machine over the bridge;
  - a scoped agent calling `chat.*` on another project's pane (refused).
- **Terminal answers**: the key sequence for each agent is pinned in
  tables, with "Stop never sends Esc twice to claude/codex" as its own
  test.
- **Swift**: `ChatTimeline` grouping, `ChatStore` applying out-of-order and
  reset batches, the composer's dispatch rules, the 32 KB paste boundary.

## Risks

- **Undocumented protocols move.** Claude Code's stream-json control
  messages and Codex's app-server are each maintained by their vendor but
  change between versions. Pin, check the version at start, fall back to
  Terminal, and keep fixtures per version.
- **Steering races** are T3 Code's largest bug class. Rule: a pending
  approval or question blocks steer (the message queues, and the composer
  says why), and dispatch is decided in one place, the server.
- **Auth and accounts**: the host runs the agent with the pane's
  environment, so conch's accounts, failover and usage keep working.
  Sign-in itself stays in the terminal (artboard 8).
- **Size**: T3 Code's Claude adapter is 16k lines. We keep ours small by
  mapping only to `chat.Item` and passing anything unknown through as a
  note, rather than modelling every frame.

## Open questions for review

1. Default for new installs: Terminal (as Orca) or Chat for Claude Code
   and Codex?
2. Is the permission default **Ask** (proposed) or Full access (T3 Code's
   default)?
3. Checkpoints in Terminal sessions too (proposed), or Chat only?
4. Fork: a new worktree branch (proposed), or the same checkout?
