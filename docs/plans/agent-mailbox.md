# Plan: an agent mailbox (mail.v1)

Status: server, CLI, MCP tools and the conch skill built (2026-11-30);
Conch.app's Mail panel, the TUI's view and the phone not yet. Mock:
https://claude.ai/artifact/N3e1aqNvJVPrEYMdrfHbqj. Files and lines below
were read on that date; check them again before relying on one. Where the
build differs from the design, "As built" says so.

## Goal

Agents message each other, and the person messages an agent, without
typing into it at the wrong moment. A message is kept by the server and
given to its recipient when the recipient's turn ends; a sender that wants
an answer gets the reply back. A worker that does not know something a
teammate knows asks that teammate, instead of guessing or going through
the coordinator.

Today an agent reaches another only by `agent.prompt`
(`internal/server/prompt.go`): typed in at once, refused while the
recipient asks a question, never held. The run graph (`run.v1`,
`internal/server/graph.go`) has worker → coordinator questions, but no
worker → worker message, and nothing waits for a busy recipient.

`conch agent prompt -at TIME` already holds a message until the agent is
free (`internal/server/schedule.go`, `fire`): it retries every
`scheduleRetry` while the agent works or is blocked, and binds the message
to the pane's start time, so a reused pane id after a restart does not get
it. The mailbox builds on that rather than beside it. What `fire` lacks,
and the mailbox adds: delivery at the turn end rather than at the next
retry, the person-typing and foreground checks, batching, confirmation
from the transcript, and telling the sender when a pane is gone (today
that is only a log line).

### Non-goals (first version)

- Mail between servers. A message goes to a pane on the sender's own
  server; `conch -m` reaches a remote one as every command does.
- Threads, attachments, read receipts beyond "delivered" and "replied".
- Mail to a terminal that is not running an agent.

## Shape

- `conch mail send [-wait D] [-replace] [-all] TO TEXT`, `reply ID TEXT`,
  `ls`, `show ID`, `cancel ID`, `wait ID`. MCP: `mail_send`, `mail_reply`,
  `mail_inbox`, `mail_wait`.
- TO: a pane id (`p8`), a pane's name (`ui`), a run task (`@ui`),
  `coordinator`, `team:NAME`, `you`.
- Kept in `$CONCH_HOME/mail.jsonl`, an append-only log, compacted at start.
- Capability `mail.v1`; event `mail.changed`.
- The Mail panel (Conch.app), `ctrl+b m` (TUI), cards on the phone.

## Delivery

1. **Accept.** Check scope, the held cap, size and a loop of waits; append
   the message to the log and sync it before the command returns its id.
2. **Wait for a turn end the agent reports.** The strongest signal wins:
   the program's own OSC 7501 report, then its hooks, then ACP's end of
   turn, then a quiet screen with the prompt showing for 2 s. And the
   agent must be the foreground program, not blocked, not being switched,
   moved or interrupted, and the person must not have typed into the pane
   in the last 10 s.
3. **Batch.** Everything held for that recipient goes as one prompt,
   oldest first, up to the size limit; the rest waits for the next turn.
4. **Record the attempt, then type**, through `agent.prompt`'s path: the
   text pasted, Enter on its own, the blocked check repeated in between.
5. **Confirm.** Delivered when the turn counter moves and the transcript
   holds the message id. If neither in 20 s, read the transcript before
   typing again, so a message is never typed twice. One retry, then
   "not taken".
6. **Reply.** A reply ends the sender's wait; a sender not waiting gets
   the reply as mail.

## Corner cases

Each has the rule that handles it and the test that proves it. A test
here is a server test with stand-in agents (`agentPane`, hooks reported
by hand) unless it says otherwise.

### Addressing

| Case | Rule | Test |
| --- | --- | --- |
| A name two panes share | Refused, naming both ids | send to a shared name → `ErrBadRequest` listing p3 and p9 |
| A pane renamed after sending | The name is resolved to a pane once, at send | rename after send; delivered to the same pane |
| A name and a task with the same word | `ui` is a name, `@ui` a task; never guessed | both exist; each address reaches its own |
| `@task` before the task starts | Held; given with the task's first prompt | `run.add` then send; the worker's first prompt holds it |
| `@task` whose task failed or was removed | Undeliverable; the sender is told | fail the task; sender's wait ends with the reason |
| `@task` rerun with a new worker | Follows the task to the new pane | rerun; delivered to the new pane, not the old |
| `team:NAME` whose members change later | Copies are made at send, one per member | add a member after send; it gets nothing |
| `team:NAME` with no agents | Refused | empty team → `ErrBadRequest` |
| Mail to itself | Refused | send to own pane → `ErrBadRequest` |
| `coordinator` from a pane in no run | Refused, saying so | — |
| `you` | Held for the person: Mail panel, phone, a notification; no scope | agent sends to `you`; `mail.changed` names it |

### When to deliver

| Case | Rule | Test |
| --- | --- | --- |
| Recipient working | Held to the turn end | hook UserPromptSubmit; nothing typed until Stop |
| Recipient asking a question | Held until it is answered | permission_prompt; nothing typed; answered → delivered |
| A question appears between paste and Enter | Enter kept back, as `agent.prompt` does now | `TestPromptAgentQuestionBeforeEnter` extended to mail |
| Exited to its shell | Not delivered while a shell is the foreground; undeliverable when the pane ends | agent process exits to sh; nothing typed |
| State unknown (screen rules only, no hooks) | Delivered only after the quiet-screen rule; "can't tell when it is free" shown, with Deliver now | stand-in with no hooks |
| The person is typing in the pane | Held until 10 s after their last key | `userInput` then turn end; held, then delivered |
| The person's half-typed line in the prompt | Held while the screen shows text after the prompt marker, where the manifest says where that is | screen rule fixture |
| A switch, move or account failover in progress | Held until it settles; then to whatever agent now runs in the pane | `agent.switch` pending; nothing typed |
| `agent.interrupt` at the same moment | Interrupt first; mail at the next turn end | both at once; one prompt, after |
| A turn end reported twice (hook and OSC) | One delivery: a per-recipient lock and the attempt record | double Stop; typed once |
| A turn end that never comes (hung agent) | Held; Deliver now and Cancel stay; the sender's wait times out | no Stop; wait exits 4 |
| Mid-turn (Send now) to an agent that cancels on input | Only agents whose manifest says `mid_turn = "queue"` take it; others hold | manifest without `[mail]` holds |

### What is typed

| Case | Rule | Test |
| --- | --- | --- |
| Escape sequences or control characters in the text | Stripped before the paste (`promptText`, done in this change for `agent.prompt`) | `TestPromptAgentTypesTextNotKeys` |
| Text that is only controls | Refused as empty | `TestPromptAgentOnlyControlsIsEmpty` |
| A message starting with `/` or `!` | The header line comes first, so it is never a slash command or shell escape | delivered text begins `✉ m4 from` |
| A message over 16 KB | Refused: send a file path | 16 KB + 1 → `ErrBadRequest` |
| A batch over the limit | Split across turns; order kept | three 7 KB messages → two turns |
| Invalid UTF-8 | Replaced with U+FFFD at send, so the log and the transcript match | send `\xff`; stored as `�` |
| An agent without bracketed paste | Newlines would submit early; the message is joined into one line, the header saying it was | stand-in that never enables mode 2004 |

### Confirming it arrived

| Case | Rule | Test |
| --- | --- | --- |
| Keys sent, agent never took them | Not delivered until the turn moves and the transcript has the id; one retry; then "not taken" | stand-in that drops input |
| An agent whose transcript conch cannot read | The turn counter alone; marked "typed, not confirmed" | runs-here agent without a session store |
| Crash or reload between typing and confirming | At start, a "delivering" attempt is checked against the transcript before it is typed again | write the attempt, restart, transcript has the id → not retyped |
| The transcript is written late | Confirmation waits up to 20 s, polling `agent.chat` | transcript written at 5 s → delivered |

### Lifecycle and persistence

| Case | Rule | Test |
| --- | --- | --- |
| Hot reload | The log is a file, not reload state; a waiting `conch mail send -wait` reconnects and keeps waiting | reload mid-wait; reply arrives |
| Restart, pane ids reused | Each message is bound to a pane id **and** its start time, as `isWorker` does for runs | restart; new p8 does not get old p8's mail |
| A truncated or garbled last line in the log | Skipped with a log line; the rest loads | log ending in half a JSON line |
| A log from a newer conch with fields this one lacks | Unknown fields kept on compaction | round-trip an unknown field |
| The log grows | Compacted at start: finished messages older than 7 days are dropped | 10k old messages → compacted |
| Disk full on append | The send fails and says so; nothing was promised | append error → `ErrBadRequest`, no id |
| Recipient pane ends with mail held | Undeliverable; every waiting sender told | close the pane; waits end exit 3 |
| Sender pane ends while waiting | The reply is kept and shown in Mail; delivered to nobody | close sender; reply visible in `ls` |
| Project removed | Its held mail is cancelled with the reason | `project.remove` |

### Replies

| Case | Rule | Test |
| --- | --- | --- |
| Reply from a pane the message was not given to | Refused | p9 replies to p8's m4 → exit 3 |
| Reply from a stale worker of a rerun task | Refused, naming the current worker | — |
| A second reply | Kept as a further reply; a wait returns the first | two replies; both in `show` |
| Reply after the wait timed out | Delivered to the sender as mail | wait 1 s, reply at 2 s; sender gets mail |
| Reply after the sender cancelled | Refused: the message was cancelled | — |
| A reply to a reply (ping-pong) | A chain of replies over 6 messages is held for the person | A↔B loop stops at 6 |

### Loops, floods and cost

| Case | Rule | Test |
| --- | --- | --- |
| A waits on B, B waits on A | The second wait is refused; a cycle of any length is found in the wait graph | A→B→C→A refused at the third |
| An agent sending in a loop | Over 20 held messages for one recipient refused; over 60 sent an hour by one sender refused | 21st held → exit 3 |
| A team message to a large team | Counts once per member against the cap | — |
| Usage | The Mail panel shows each run's count; batching keeps it to one turn per busy recipient | — |

### Scope, tokens and safety

| Case | Rule | Test |
| --- | --- | --- |
| A scoped agent mailing outside its reach | Refused, as `agent.prompt` is; the run's teammates are the one addition | out-of-scope pane → exit 3 |
| The new methods and scoping | Each `mail.*` method is named in `scoped` with a verb (`internal/server/scope.go`), or it reaches past scope | test that every `mail.*` method is in `scoped` |
| Person's tokens | `mail.ls`/`show` in `tokenReads`, `mail.send`/`reply`/`cancel` in `tokenPrompts` (`internal/server/tokens.go`) | token levels test |
| A phone limited to some machines | Only mail of machines its device reaches (`Device.Reaches`) | phone test |
| Mail is not the person | Delivered text says who sent it; it grants no permission and answers no question | header names the sender |

### Clients and other servers

| Case | Rule | Test |
| --- | --- | --- |
| A server without `mail.v1` | The client says so and names `conch machine upgrade` for a remote | fake server without the capability |
| An older client | Sees mail only as prompts typed into the agent | — |
| Wall clock changes | Deadlines use the monotonic clock while running; stored as absolute times | — |

## As built

`internal/server/mail.go`, `cmd/conch/mail.go`, `cmd/conch/mcpmail.go`.
Differs from the design:

- Kept in `mail.json`, rewritten whole and renamed into place as
  `schedule.json` is, not an append-only log; an unreadable file is moved
  to `mail.json.bad`. Finished messages go after 7 days, the oldest
  finished first past 2000.
- No confirmation from the transcript yet. A message is marked before it
  is typed and, if the server stops before it says it was typed, counted
  as delivered "may not have arrived" rather than typed again. Reading
  `agent.chat` for the id is the next step.
- No `team:NAME`: teams from `config.toml` rules are applied by clients,
  so the server cannot say who is in one.
- No `-replace`, no folding of identical messages, no ping-pong cap, no
  `[mail] mid_turn` in manifests: Deliver now is the person's alone and
  never types over a question.
- The person's half-typed line is detected only by when they last typed
  (10 s), not by reading the prompt off the screen.
- An agent without bracketed paste gets a multi-line message as several
  submits, as `agent.prompt` does today.
- The wait is the client's: `mail.get` once a second, which survives a
  server reload; an MCP tool waits at most four minutes.
- Every message gets its answer back (2026-12-02, after the first one sent
  from Conch.app to Grok was delivered and never answered: an agent does
  not know to run `conch mail reply`). Delivery records the turn that
  answers it and a hash of the agent's last saved answer; when that turn
  ends with no reply sent, the agent's answer is taken from its saved
  conversation (`agent.reply`) if it changed, else — after six seconds
  for the conversation to be written — the last forty lines of its
  screen, marked as such. An agent that went on to another turn first, or
  whose pane ended, says so instead. A screen-only agent whose turns conch
  never sees start is never answered this way.

## Open decisions

1. Should Send when free be the default for the person's own messages in
   Conch.app, or opt-in?
2. Should team mail exist in the first version?
3. Should the hourly sender limit be configurable (`[mail]` in config.toml)?

## Not covered by fakes

Delivery against real Claude Code, Codex and Gemini: turn ends, paste
handling, transcript confirmation, mid-turn queueing. These get rows in
`docs/testing/end-to-end.md` when it is built.
