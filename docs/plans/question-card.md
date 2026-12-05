# A waiting agent's question, sent by the server — plan

Status: proposal, 2026-12-04. Conch.app first; the phone and the TUI can
use the same event afterwards. The card's look is mocked separately (the
Calm question card: being read, every question, answering, question
changed, answered).

## The problem

The card that lets you answer a waiting agent from the sidebar sometimes
shows less than the agent asked, appears late, and responds slowly to a
click. All three come from how the app gets the question, not from
drawing it.

**Every read is a new process, every two seconds.** `Store.watchQuestions`
(`macos/Sources/ConchApp/Store.swift`) runs a 2 s timer; for each blocked
pane it runs `conch agent question PANE` (`ConchKit/CLI.swift`
`readQuestion`). Each run starts conch, connects, handshakes, lists every
pane (`pane.list`), reads the whole screen (`pane.read`) and exits. A card
can come up to two seconds after the agent starts waiting, plus the
process start. On another machine the command goes through `-m`, over
ssh, so it is slower again. Answering is another process
(`conch agent answer -question QID PANE CHOICE`).

**The question is read off the screen.** `phone.ReadQuestion`
(`internal/phone/question.go`) finds the numbered menu nearest the bottom
of the visible screen. So:

- the agent reports `blocked` before it draws the menu; a read in between
  finds no choices, or takes the paragraph above as the question (the
  comment on `watchQuestions` says this happened);
- a menu taller than the pane, or lines wrapped in a narrow pane, are cut;
- a choice's description, and Claude Code's several questions in one ask
  (`AskUserQuestion` takes up to four, a tab each), are mostly not on
  screen at once, so only the visible one is shown.

**A click has no in-between.** `Store.answer` removes the buttons at
once, and nothing confirms the answer landed. If the answer is refused
(the question changed), the card comes back. Either way it reads as lag.

**Every change redraws a lot.** `questions` lives in `Store`, one large
`ObservableObject`; each read that finds a change republishes it to every
view watching the store. To be measured with Instruments before changing.

## What we build

### 1. The server sends the question (`agent.question.v1`)

The server already has each pane's screen and its agent's state in
memory. It reads the question itself and sends it when it changes:

- **Event `agent.question`** `{pane, question | null}`, broadcast like
  `pane.updated` (`Server.broadcast`) to clients that subscribed. `null`
  when the pane stops waiting.
- **When it is read:** on the agent entering `blocked`, and again on each
  screen change while it stays blocked, debounced (~100 ms) so a menu
  being drawn is read once it is complete. A read that finds the same
  question (same id) sends nothing.
- **Method `agent.question`** `{pane}` → the current question, for a
  client that connects while an agent is already waiting.
- **Method `agent.answer`** `{pane, question_id, choice}`: compare-and-set
  on the id, the keys sent in-process. It returns a typed error,
  `question_changed`, carrying the new question, so the client can show
  it straight away.

The screen-reading code moves out of `internal/phone` into a package
both the server and the phone can use (`internal/question`), so every
way of answering agrees on the choices, as it does now. `conch agent
question/answer` become thin calls to the new methods, and keep reading
the screen themselves against a server without the capability.

Capability `agent.question.v1` in `proto.Capabilities`. Payload fields
are `omitempty`. Both methods go in `scoped` (read / prompt verbs) and in
the token tables: `agent.question` is *read*, `agent.answer` is *prompt*.

### 2. The full question, from the conversation

For Claude Code's `AskUserQuestion`, the question comes from the
transcript, as the phone already does (`pendingAsk` in
`internal/phone/ask.go`, through `agent.chat`): every question, header,
option and description, and whether it takes several choices. The screen
is then used only to confirm the question is still open, and to map each
choice to its keys. A permission prompt's tool and command come from the
agent's own report where it gives one, and from the screen otherwise
(phase 0 checks what each agent's hooks carry).

The `Question` payload gains, all `omitempty`:

```go
type Question struct {
    ID        string
    Kind      string        // "choice" | "permission" | "reply"
    Parts     []QuestionPart // several questions in one ask; one for most
    Command   string        // a permission prompt's command, if known
    Source    string        // "transcript" | "screen"
}
type QuestionPart struct {
    Header, Text string
    Multi        bool
    Options      []Option   // label, description, key
}
```

An older client reading the new payload sees the first part's choices
where it always did.

### 3. The app

- Subscribe to `agent.question` on each machine's existing connection;
  drop the timer and the process for servers with the capability. Keep
  `readQuestion` only as the fallback.
- **Being read:** blocked with no question yet shows "Claude Code is
  asking…" over a faint outline, never a half-read card.
- **Answering:** the pressed choice stays lit with a spinner; the rest
  step back. It becomes the green *Answered* line when `agent.question`
  says `null` or a new question. No optimistic removal.
- **Question changed:** on `question_changed`, show the new question with
  "The question changed — *X* was not sent".
- **Several questions:** a tab each; answering one moves to the next,
  the answered tab ticked with its choice and *change*; boxes for a
  question taking several choices; nothing is sent until *Send N
  answers*. The keys for each part are sent in order by `agent.answer`
  in one call, so a half-answered ask never reaches the agent.
- **Redraw less:** each pane's question in its own small observable,
  keyed by question id, so a change redraws its card and not the window.
- A notification for several questions says how many and offers only
  *Answer in Conch*: it cannot step through tabs.

## Order

1. **Phase 0 (measure):** time a read and an answer today, locally and
   over `-m`; check with Instruments what a `questions` change redraws;
   record what each agent's hooks carry for a permission prompt.
2. Move screen reading to `internal/question`; no behaviour change.
3. Server: event, both methods, capability, scope and token tables.
4. Transcript source and `Parts`.
5. App: subscribe, the four states, several questions, the fallback.
6. Phone gateway and `conch agent question/answer` onto the methods.

## Tests

- **Server:** the event is sent once when the menu is complete, not while
  it is being drawn (a fake agent drawing it in pieces); `null` when it
  stops waiting; nothing when a read finds the same question; a menu
  taller than the pane read from the transcript; `agent.answer` refused
  with `question_changed` and the new question; several parts answered in
  one call, in order; a scoped agent cannot answer outside its scope; a
  read-level token cannot answer.
- **Compatibility:** a client against a server without
  `agent.question.v1` falls back to the command; the new payload decodes
  in an older client (first part's choices).
- **Reload:** a question open across a hot reload is sent again to a
  client that reconnects.
- **App (`swift test`, ConchKit):** the four states from a sequence of
  events; tabs and boxes; a `question_changed` reply; no redraw for a
  repeated question.
- **Edge cases:** an agent that exits while asked; two clients answering
  at once (one wins, the other gets `question_changed`); an empty or
  truncated transcript falls back to the screen; a remote machine
  dropping mid-answer.
- A row in `docs/testing/end-to-end.md` for answering a real Claude Code
  `AskUserQuestion` with two questions from the sidebar.

## Not doing

- Answering questions inside the notification itself beyond single-choice
  and reply: macOS cannot step through tabs.
- Changing how the TUI shows questions; it reads the same event later.
