# Agent Chat: better than Orca and T3 Code

The backlog worked through round by round (#428). Each item: a test that
fails first, the change, `make lint`, the touched packages' tests with
`-race`, `swift test`, tried live in the isolated test conch with the real
agents where it matters, committed, then ticked here with what was
verified. A new UI flow gets a mock on the canvas
(claude.ai/artifact/4yy56qtp4NedVHwPuVzqis) and waits for review; the
next item is taken meanwhile. Never pushed, merged or run against the
person's own conch server.

What Orca and T3 Code do that the chat does not yet, then what neither
does.

## Catching up

- [x] **Code blocks**: syntax highlighting in answers, a Copy button on
      each block, long ones folded; tables drawn as tables. *Done
      2026-11-29: the editor's highlighter by the fence's language
      (`CodeLanguage(fence:)`), blocks past 24 lines folded with Show N
      More Lines (`codeFold`); Copy and tables were there. Live: real
      Claude (haiku) wrote a 36-line Go block, coloured and folded.*
- [x] **Split diffs**: Unified or Split for This Turn's diff in the git
      panel (T3 Code has both), and the panel's diff wide on ⤢. *Done
      2026-11-29: Unified/Split for This Turn (remembered), each side its
      own numbers (`splitRows`, moved to ConchKit and tested); ⤢ widens
      the panel to most of the pane, the chat keeping 560
      (`chatPanelWidth`). Live: Claude (haiku)'s rewrite of notes.txt side
      by side, widened; found the panel overflowing the pane and the
      Plan pill losing its text beside it, both fixed.*
- [x] **Notes on a turn's lines**: the + on a line of This Turn's diff,
      notes sent to the chat's agent (Orca's Send to agent), as Branch
      already does. *Done 2026-11-29: + on a line's number as the pointer
      passes, a note under the line, Send Notes to the agent as one message
      (`chatNotesMessage`: each note with its file, line and code, in
      order; queued if it works). Live: two notes on Claude (haiku)'s
      notes.txt — it made beta BETA and took delta out.*
- [x] **Commit, Push & Create PR in one step** from the panel, the
      pull request's title and body drafted from the turn (T3 Code's
      Commit, Push, & Create PR). *Done 2026-11-29: the panel's Branch
      view, each step only after the last worked; the title from the
      commit's first line, the body its rest, the files and what was
      asked in the chat (`chatPRDraft`). Live: committed and pushed to a
      remote on disk; the pull request step said gh's own reason (no
      GitHub remote). A real pull request: still to see with gh.*
- [x] **Fix Broken Checks** on the git button's red dot: the failing
      check's log sent to the chat's agent in one click (Orca). *Done
      2026-11-29: Fix Checks beside the git button while checks fail, and
      the PR & CI tab's send, put the failure in the chat as a message —
      the server's own words for it now in branch.ci_log's `prompt`
      (CIFailurePrompt, as fix-ci sends), else `chatCIPrompt`. Live: with
      no GitHub CI it says why and sends nothing; a real red check is
      still to see with gh.*
- [x] **A cleared context said**: `/clear` (or Codex's new thread) puts
      a divider in the chat, "Context cleared — the agent remembers
      nothing above", rather than the old messages reading as if it did.
      *Done 2026-11-29: the host notes the agent taking a session of its
      own making (claudefake learnt /clear). Live: real Claude (haiku),
      hi then /clear — the divider where it happened.*
- [x] **Live command output**: a running command's output streams into
      its row as it comes, not only once it ends. *Done 2026-11-29: Codex's
      outputDelta already reached the item; the row now shows its newest
      lines while it runs (`chatOutputTail`: escapes out, a \r line at its
      newest), folded once it ends. Seen in the render with a fixture;
      not live — Codex's account is out of quota, and Claude Code's
      stream-json gives a command's output only at its end.*

## Ahead of them

- [x] **⌘↑ edits the last message** you sent (queued: in place; sent:
      Edit from here), ⌘K finds a turn by its words. *Done 2026-11-29: ⌘↑
      in an empty box (`chatLastEdit`): the newest queued message opened
      where it waits, else Edit from here on the newest sent. ⌘K stays
      the app's own search; finding in a chat is its ⌘F. Live: a message
      queued behind real Claude's turn, opened for editing by ⌘↑.*
- [x] **Per-turn cost of context**: the context meter's change each turn,
      and a warning before the window fills, with /compact one click.
      *Done 2026-11-29: Claude Code's result read for the last call's input
      against the model's window (`contextUsed`), kept on the turn's end;
      each turn's line says "3% of context (+1%)" (`chatContextLine`), and
      from 80% a warning over the box with Compact where the agent has
      /compact. Live: real Claude (haiku), two turns at 3%; the warning in
      the render at 84%.*
- [x] **Pictures in messages**: a pasted or attached image shown as a
      thumbnail on its message, opening full size. *Done 2026-11-29: a
      thumbnail on the message and on the composer's chip, a sheet whole
      on a click (`chatIsImage`, `ChatPicture`); on another machine the
      name as before. Live: a red square to Claude (haiku), shown on the
      message, answered "Red". Found on the way: a chat cleared with
      /clear lost its history at a reload — fixed (the journal named on
      reattach). The sheet itself not yet seen live.*
- [x] **Two agents on one question**: Ask Another Agent on a message —
      the same question to Codex beside Claude Code in a split, each on a
      fork of its own, to compare (conch-team's race, from the chat).
      *Done 2026-11-29 (board 12, approved): chat.ask (chat.ask.v1) puts
      the turn's question to the other agent on a branch BRANCH-AGENT from
      the files before it, its chat seeded with the turns before and a
      note, the conversation carried as unseen context; the panes name
      each other (ChatRace, kept through a reload). The app: Ask Another
      Agent under a message, the two in a "Two Answers" tab, a strip with
      Compare Changes, Stop Both and Keep This One — which keeps that chat
      on its branch and closes the other (its branch left), as a race
      does, rather than copying files between chats. Live: Claude Code
      (haiku) and OpenCode side by side on "which file holds the sales
      table?" — sales.csv and app.sqlite.*
- [x] **Compare the two answers** (board 13, approved 2026-11-29): one
      sheet from the race strip, a column per chat — how it went, what it
      took, its answer, the files it changed, marked the same or
      different where both changed one, Keep under each. Live:
      Antigravity CLI and OpenCode each wrote race.txt, "differently" —
      ok against ok. — and so they had. Found on the way: a switched chat
      lost its earlier turns' checkpoints; fixed.
- [x] **Long chats stay fast**: a chat of thousands of items scrolls and
      updates without stalling (measured, with a fixture). *Done
      2026-11-29: 2,000 streamed changes to a 5,000-item chat took 50s
      (25 ms each, debug); now 0.03s. The transcript keeps its list, what
      waits, the task lists, each turn's context and its rows, regrouping
      only the newest turn when it can (a test checks it always equals
      working it out whole); the model no longer copies it at each change,
      and rows no longer scan the chat. Live: chats drawn as before.*
- [x] **Every agent with an ACP mode is a chat** (asked 2026-11-29): 14
      agents' own ACP modes, the rest greyed out with the reason. Live:
      OpenCode answered; Antigravity started; Gemini CLI's account refused
      by Google.
- [ ] **Not yet seen live**: ~~the out-of-plan card in a chat at a real
      limit~~ *(seen 2026-11-29: Codex out of quota in a chat, the card
      offered Claude Code, taken, the conversation carried and answered —
      after two fixes: a chat at its limit is known by its turn's error,
      and a client connecting later is told of standing offers)*; ~~a handoff to an ACP agent~~ *(seen 2026-11-29: Claude Code to OpenCode over ACP, handed over as a document, which OpenCode read and summed up)*; ~~Pixel style
      in the app~~ *(seen 2026-11-29: OpenCode to Antigravity CLI in a
      chat, the blocky crab between their shells, the steps ticking; it
      showed a chat passing through Terminals mid-switch, fixed)*; a real pull request in the panel.

## Round two: every day

- [x] **Retry** on a turn that failed or was stopped: the same message
      again, its files with it, one click. *Done 2026-11-29: Retry on the
      latest turn's line when it failed, was stopped or its agent ended
      (`chatRetry`: its own message, not a steer). Live: Codex out of
      quota, Retry sent "Say ok." again as turn 2.*
- [x] **Drafts kept**: what is half-written in a chat's box stays there
      across switching chats and the app starting again. *Done
      2026-11-29: kept by conversation (agent and session — a pane's id
      is given again after a server restart), following the chat to a new
      one at a switch or /clear, forgotten when sent or emptied, a month
      at most (`ChatDrafts`). Live: typed, the app started again, the
      text back in the box.*
- [x] **Export a chat** as Markdown: copied or saved, each turn's
      question, answer and the files it changed. *Done 2026-11-29: ⋯ →
      Copy as Markdown / Save as Markdown… (`chatMarkdown`: each turn's
      message and files, each agent's answer by name, the files changed,
      the turn's line, notes quoted, steers under the message, rewound
      turns left out). Live: a chat of nine turns with a switch, /clear
      and media exported whole.*
- [x] **Find across every chat**: one search over all the chats'
      journals, a result opening its chat at the turn (mock first).
      *Done 2026-11-29 (board 14, approved): Find in Chats ⌥⇧⌘F
      (⇧⌘F was Search in Files) over chat.search on every machine,
      grouped by chat, words marked, filtered by project, agent and kind;
      ⏎ opens the chat with its find on that hit, a closed chat continued
      from its journal, ⌘⏎ beside. The chat's own ⌘F now matches each
      word as Find in Chats does. Live: an open chat and the same chat
      closed and reopened, each at the hit, 1 of 2.*

## Round three: less friction

- [x] **Drop files on a chat**: files and pictures dropped on the
      conversation go on the next message, as + puts them. *Done
      2026-11-29: dashed outline saying what will be attached; files by
      path once each, folders left out (`chatAddFiles`), a picture with no
      file saved as a paste; a remote chat says why not. Not seen live: a
      drag cannot be made from the agent session.*
- [x] **A chat names itself** from its first message, as a terminal agent
      names its pane from its task, unless it was named by hand. *Done
      2026-11-29: the server titles a chat pane from its first message
      (`chatTitle`: first line, cut at a word near 48, a slash command no
      title), again from its journal after a reload; a rename wins, as it
      does over a terminal agent's title. Live: an unnamed Claude chat
      shown in the tree by its message. Found: two chat tests read
      pane.list as a bare list and checked nothing; fixed.*
- [x] **Notified when a chat needs you**: a turn done or an approval
      waiting while you are elsewhere, as for an agent in a terminal
      (check, then fix what is missing). *Checked 2026-11-29, nothing
      missing: a chat's host reports blocked (with the ask's title), done
      and error over OSC 7501 like any program; done is idle with nobody
      watching, and only the chat on screen holds a terminal attached —
      so a chat in another tab went working → done live (Claude Code,
      haiku), which is what posts the notification and badges the Dock.
      The notification itself goes to the desktop and is not seen from
      the agent session.*

## Round four

- [x] **Media in chats on other machines**: files a remote chat names
      fetched through that machine's conch and shown as a local file is.
      *Done 2026-11-29: a picture fetched by itself, anything bigger behind
      Show Here with the machine named (`chatRemoteFetch`), through
      fs.download into the app's cache once an app run, one fetch for a
      file named twice; a remote chat's attached pictures the same way.
      Live against a second conch reached through a stand-in ssh: the
      picture under the message and the reply "from fakebox", the CSV's
      table on Show Here; then on busybox over the real ssh (in a home of
      its own there): the picture, the CSV, a 6 MB recording. Found on the way: a picture waiting to fetch drew
      nothing, so its fetch never began; and the same file fetched twice
      at once removed itself.*
- [x] **What a chat has taken**: the header's usage line opens the whole
      chat's totals. *Done 2026-11-29: turns and how they ended, time
      worked, commands and reads, files changed (each once, +/−), context
      now, cost only on an API key (`chatSummary`). Live: a two-turn
      Claude chat, 2.4s worked, 3% of context, no cost on its plan (the
      drive's summary; the popover itself is not opened from the agent
      session).*
- [x] **Agent Chat on the phone** (board 15, approved 2026-11-29). Built: `/api/chat` and its send, answer, stop and queue routes; the conversation, work lines, what it runs, approvals and questions as buttons, Queue/Steer, the queue. Seen live in headless Chrome at a phone's size with Claude Code on haiku: read, sent, an approval allowed from the phone. Pictures from a reply since (`/api/chat/picture`: only files the chat's item names, PNG/JPEG/GIF/WebP up to 5 MB, read on the pane's machine), seen live. Not yet: on a real phone and through the relay.
- [x] **A new chat from the phone, with attachments** (board 16, approved
      2026-11-30 with attachments added). *Done: New's Open as Chat |
      Terminal (agent and task, remembered, greyed with why), 📎 under the
      first message and in a chat's box; the server's task.create takes
      chat (chat.task.v1), and a new chat's first queued message is no
      longer held as a restart. Live: a Claude chat from New with a picture,
      described; 📎 in a chat's box, answered. Found on the way: a data race
      in the worktree watcher (fixed). Not yet: a task as a chat live, a
      real phone, the relay.*
- [x] **A chat's model and permission on the phone** (board 17, approved
      2026-11-30). *Done: the pills and their sheets (chat.set through
      /api/chat/set; the permission only from a device with full control),
      New's Model row (chat_model, a task's too). The phone is sent the app
      without its comments: 72 KB became 57, the download cap back to 60
      KiB. Live: the model changed and back on a Claude chat, both sheets,
      New's row.*
