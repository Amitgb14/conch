import Foundation
import Testing
@testable import ConchKit

struct AgentChatTests {
    func item(_ id: String, _ kind: String, ver: Int64 = 1, text: String? = nil, tool: ChatToolCall? = nil) -> ChatItem {
        ChatItem(id: id, turn: 1, kind: kind, ver: ver, text: text, tool: tool)
    }

    @Test func testDecodesTheServersBatch() throws {
        let json = """
        {"id":"p3","epoch":"ab12","seq":7,"reset":true,"queue_set":true,
         "queue":[{"id":"q1","text":"after","time":"2026-11-28T01:18:10.99368-08:00","by":"iPhone"}],
         "state":{"agent":"claude","state":"blocked","turn":2,"paused_why":"stopped","paused":true,
                  "caps":{"steer":true,"set_model":true,"why":{"rewind":"not yet"}}},
         "items":[{"id":"ask-1","turn":2,"kind":"approval","ver":3,"ended_as":"interrupted","answered_by":"Mac",
                   "answered_at":"0001-01-01T00:00:00Z",
                   "approval":{"title":"Run ls","options":[{"id":"allow","label":"Allow once","kind":"allow_once"},
                                                         {"id":"always","label":"Always","kind":"allow_always","rule":"Bash(ls:*)"}]}},
                  {"id":"t1","turn":2,"kind":"tool","ver":1,"tool":{"name":"Bash","status":"running","output_size":99000,"more":true}},
                  {"id":"e1","turn":2,"kind":"turn","ver":1,"end":{"duration_ms":64000,"cost":0.042,"files":3,"stop":"done"}},
                  {"id":"x","turn":2,"kind":"from-the-future","ver":1,"text":"hi"}]}
        """
        let b = try chatDecoder().decode(ChatBatch.self, from: Data(json.utf8))
        #expect(b.state?.pausedWhy == "stopped")
        #expect(b.state?.caps?.setModel == true)
        #expect(b.items?[0].endedAs == "interrupted")
        #expect(b.items?[0].approval?.options[1].rule == "Bash(ls:*)")
        #expect(b.items?[1].tool?.outputSize == 99000)
        #expect(b.items?[2].end?.durationMs == 64000)
        #expect(b.queue?.first?.by == "iPhone")
        #expect(!(b.items![0].waiting), "settled")
        // An item of a kind this build does not know is drawn as a note.
        #expect(chatRows(b.items!).last == .note(b.items![3]))
    }

    @Test func testEncodesSnakeCase() throws {
        struct P: Encodable { var id: String; var queueSet: Bool }
        let s = String(data: try chatEncoder().encode(P(id: "p1", queueSet: true)), encoding: .utf8)!
        #expect(s.contains("\"queue_set\":true"), "\(s)")
    }

    @Test func testTranscriptKeepsNewestVersionOutOfOrder() {
        var t = ChatTranscript()
        let c1 = t.apply(ChatBatch(id: "p", epoch: "e", seq: 1, reset: true, items: [item("a", "assistant", ver: 1, text: "he")]))
        #expect(c1)
        #expect(t.loaded)
        t.apply(ChatBatch(id: "p", epoch: "e", seq: 3, items: [item("a", "assistant", ver: 3, text: "hello")]))
        // An older version arriving late is ignored.
        let c2 = t.apply(ChatBatch(id: "p", epoch: "e", seq: 2, items: [item("a", "assistant", ver: 2, text: "hel")]))
        #expect(!c2)
        #expect(t.items["a"]?.text == "hello")
        #expect(t.seq == 3)
        // The same batch twice changes nothing.
        let c3 = t.apply(ChatBatch(id: "p", epoch: "e", seq: 3, items: [item("a", "assistant", ver: 3, text: "hello")]))
        #expect(!c3)
        // A reset starts again, under its epoch.
        t.apply(ChatBatch(id: "p", epoch: "f", seq: 1, reset: true, items: [item("b", "user", text: "x")]))
        #expect(t.order == ["b"])
        #expect(t.epoch == "f")
        #expect(t.seq == 1)
    }

    @Test func testQueueOnlyWhenSet() {
        var t = ChatTranscript()
        t.apply(ChatBatch(id: "p", epoch: "e", seq: 1, queue: [ChatQueued(id: "q", text: "x")], queueSet: true))
        #expect(t.queue.count == 1)
        // A batch that does not say the queue leaves it alone.
        t.apply(ChatBatch(id: "p", epoch: "e", seq: 2))
        #expect(t.queue.count == 1)
        // One that says it is empty empties it.
        t.apply(ChatBatch(id: "p", epoch: "e", seq: 3, queue: nil, queueSet: true))
        #expect(t.queue.isEmpty)
    }

    @Test func testRowsFoldWorkAndKeepCards() {
        let start = Date(timeIntervalSince1970: 1000)
        let items = [
            item("u1", "user", text: "fix it"),
            item("r1", "reasoning", text: "hmm"),
            item("t1", "tool", tool: ChatToolCall(kind: "read", status: "completed", started: start, ended: start + 10)),
            item("t2", "tool", tool: ChatToolCall(kind: "read", status: "completed", started: start + 10, ended: start + 20)),
            item("t3", "tool", tool: ChatToolCall(kind: "execute", status: "completed", started: start + 20, ended: start + 192)),
            item("s1", "subagent", tool: ChatToolCall(kind: "subagent", status: "completed", started: start, ended: start + 5)),
            item("d1", "diff"),
            item("t4", "tool", tool: ChatToolCall(kind: "edit", status: "completed", started: start, ended: start + 1)),
            item("a1", "assistant", text: "done"),
            item("e1", "turn"),
        ]
        let rows = chatRows(items)
        // The subagent is a card of its own, between the work before it and
        // after; a command is a card of its own too (board 18), so the work
        // before it says what was read and the card what was run.
        #expect(rows.map(\.id) == ["u1", "work:r1", "t3", "agents:s1", "d1", "work:t4", "a1", "e1"])
        guard case .work(let w) = rows[1] else { Issue.record("not work"); return }
        #expect(w.summary() == "Read 2 files · thought once")
        guard case .command(let c) = rows[2] else { Issue.record("not a command"); return }
        #expect(c.id == "t3")
        #expect(chatRows([]) == [])
    }

    @Test func testWorkingSummary() {
        let now = Date(timeIntervalSince1970: 2000)
        let w = ChatWork(id: "t", items: [item("t", "tool", tool: ChatToolCall(kind: "execute", status: "running", started: now - 42))])
        #expect(w.running)
        #expect(w.summary(now: now) == "Working for 42s · ran 1 command")
        var settled = w.items[0]
        settled.endedAs = "agent_ended"
        #expect(!(ChatWork(id: "t", items: [settled]).running), "an ended call is not left spinning")
    }

    @Test func testWaitingAndAnswered() {
        var ask = ChatItem(id: "a", kind: "approval", approval: ChatApprovalAsk(title: "Run", options: [
            ChatOption(id: "allow", label: "Allow once", kind: "allow_once"),
            ChatOption(id: "always", label: "Always allow", kind: "allow_always"),
            ChatOption(id: "deny", label: "Deny", kind: "reject_once")]))
        #expect(ask.waiting)
        #expect((chatAnswered(ask)) == nil)
        var t = ChatTranscript()
        t.apply(ChatBatch(id: "p", epoch: "e", seq: 1, items: [ask]))
        #expect(t.waiting.map(\.id) == ["a"])
        ask.answer = ChatAnswer(option: "allow")
        ask.answeredBy = "iPhone"
        ask.answeredAt = Date(timeIntervalSince1970: 14 * 3600 + 5 * 60)
        #expect(!(ask.waiting))
        #expect(chatAnswered(ask, timeZone: TimeZone(identifier: "UTC")!) == "Allowed · on iPhone · 14:05")
        ask.answer = ChatAnswer(option: "deny")
        #expect(chatAnswered(ask, timeZone: TimeZone(identifier: "UTC")!) == "Denied · on iPhone · 14:05")
        var gone = ChatItem(id: "b", kind: "question")
        gone.endedAs = "agent_ended"
        #expect(chatAnswered(gone) == "Ended with the agent")
        #expect(!(gone.waiting))
    }

    @Test func testDispatch() {
        var s = ChatSessionState(state: "idle", caps: ChatCaps(steer: true))
        #expect(chatDispatch(followUp: nil, command: false, state: s).dispatch == "queue")
        #expect(chatDispatch(followUp: "steer", command: true, state: s).dispatch == "queue", "idle: sent now either way")
        s.state = "working"
        #expect(chatDispatch(followUp: nil, command: false, state: s).dispatch == "queue")
        #expect(chatDispatch(followUp: nil, command: true, state: s).dispatch == "steer")
        #expect(chatDispatch(followUp: "steer", command: false, state: s).dispatch == "steer")
        #expect(chatDispatch(followUp: "steer", command: true, state: s).dispatch == "queue")
        // An agent that cannot be steered is queued, and told why.
        s.caps = ChatCaps(steer: false, why: ["steer": "ACP cannot"])
        let d = chatDispatch(followUp: nil, command: true, state: s)
        #expect(d.dispatch == "queue")
        #expect(d.note == "Queued: ACP cannot")
    }

    @Test func testPasteBoundaryAndStop() {
        #expect(!(chatPasteIsFile(String(repeating: "a", count: chatPasteLimit))))
        #expect(chatPasteIsFile(String(repeating: "a", count: chatPasteLimit + 1)))
        #expect(chatPasteIsFile(String(repeating: "é", count: chatPasteLimit / 2 + 1)), "bytes, not characters")
        var s = ChatSessionState(state: "idle")
        #expect((chatStopLabel(s)) == nil)
        s.state = "working"
        #expect(chatStopLabel(s) == "Stop")
        s.unresponsive = true
        #expect(chatStopLabel(s) == "Force stop")
    }

    @Test func testToolLineAndTurnLine() {
        let bash = ChatItem(id: "t", kind: "tool", tool: ChatToolCall(name: "Bash", title: "Bash go test ./...", kind: "execute"))
        #expect(chatToolLine(bash).verb == "Ran" && chatToolLine(bash).target == "go test ./...")
        let shell = ChatItem(id: "t", kind: "tool", tool: ChatToolCall(name: "shell", title: "go vet ./...", kind: "execute"))
        #expect(chatToolLine(shell).target == "go vet ./...")
        let mcp = ChatItem(id: "t", kind: "tool", tool: ChatToolCall(name: "linear.get", title: "linear.get", kind: "other"))
        #expect(chatToolLine(mcp).verb == "linear.get" && chatToolLine(mcp).target == "")
        #expect(chatToolLine(ChatItem(id: "r", kind: "reasoning")).verb == "Thought")
        #expect(chatTurnLine(ChatTurnEnd(durationMs: 204_000, cost: 0.38, files: 2, stop: "done")) == "Worked for 3m 24s · $0.38 · 2 files")
        #expect(chatTurnLine(ChatTurnEnd(durationMs: 12_000, stop: "interrupted")) == "Interrupted after 12s")
        #expect(chatTurnLine(ChatTurnEnd(durationMs: 4_000, stop: "failed", error: "boom")) == "Failed after 4s: boom")
        #expect(chatTurnLine(ChatTurnEnd()) == "Done")
        #expect(chatPermissionTitle("auto") == "Approve for me" && chatPermissionTitle(nil) == "Ask for approval")
    }

    @Test func testFooterAndDuration() {
        #expect(chatDuration(42) == "42s")
        #expect(chatDuration(192) == "3m 12s")
        #expect(chatDuration(3840) == "1h 4m")
        #expect(chatTurnFooter(ChatTurnEnd(durationMs: 64000, cost: 0.042, files: 3, stop: "done")) == "1m 4s · $0.04 · 3 files")
        #expect(chatTurnFooter(ChatTurnEnd(stop: "failed", error: "boom")) == "failed: boom")
        #expect(chatTurnFooter(ChatTurnEnd()) == "")
        #expect(chatPermissionLabel("full") == "Full access")
        #expect(chatPermissionLabel(nil) == "Ask")
    }
}

@Test func chatFindMatchesRowsInOrder() {
    let items = [
        ChatItem(id: "u1", turn: 1, kind: "user", text: "Fix the Login test"),
        ChatItem(id: "t1", turn: 1, kind: "tool", tool: ChatToolCall(name: "Bash", title: "Bash go test ./login", kind: "execute", output: "FAIL login")),
        ChatItem(id: "a1", turn: 1, kind: "assistant", text: "The login retry slept."),
        ChatItem(id: "e1", turn: 1, kind: "turn", end: ChatTurnEnd(stop: "done")),
        ChatItem(id: "d1", turn: 2, kind: "diff", diff: ChatFileDiff(path: "auth/login.go", added: 1, removed: 0, hunks: ["@@ -1 +1 @@\n+x\n"])),
    ]
    let rows = chatRows(items)
    #expect(chatFind(rows, "LOGIN") == ["u1", "t1", "a1", "d1"])
    #expect(chatFind(rows, "retry") == ["a1"])
    #expect(chatFind(rows, "  ") == [])
    #expect(chatFind(rows, "nothing like it") == [])
    // Each word, anywhere in the row and in any order, as Find in Chats
    // matches — so a search opened from there finds what it found.
    #expect(chatFind(rows, "retry LOGIN") == ["a1"])
    #expect(chatFind(rows, "login nothing") == [])
}

@Test func chatNewMarkerIsTheFirstUnseenRow() {
    #expect(chatNewMarker(before: ["a", "b"], now: ["a", "b", "c", "d"]) == "c")
    #expect(chatNewMarker(before: ["a", "b"], now: ["a", "b"]) == nil)
    #expect(chatNewMarker(before: [], now: ["a"]) == "a")
}

@Test func chatEditAndForkChoices() {
    var end = ChatTurnEnd(stop: "done")
    end.checkpoint = "refs/conch/checkpoints/k/2"
    end.ref = "turn-2"
    let items = [ChatItem(id: "e2", turn: 2, kind: "turn", end: end), ChatItem(id: "e3", turn: 3, kind: "turn", end: ChatTurnEnd(stop: "done"))]
    let codex = ChatCaps(), claude = ChatCaps(why: ["rewind": "Claude cannot", "fork_latest": "latest only"])
    var cx = codex
    cx.rewind = true
    cx.fork = true
    #expect(chatEditChoice(turn: 2, items: items, caps: cx) == ChatEditChoice(rewind: true, files: true, why: nil))
    // A turn with no checkpoint and no name.
    let three = chatEditChoice(turn: 3, items: items, caps: cx)
    #expect(!three.rewind && !three.files && three.why != nil)
    // Claude: the files only, and why.
    let cl = chatEditChoice(turn: 2, items: items, caps: claude)
    #expect(!cl.rewind && cl.files && cl.why == "Claude cannot")
    var clf = claude
    clf.fork = true
    clf.forkLatest = true
    #expect(chatForkWhy(turn: 2, latest: 3, busy: false, caps: clf) == "latest only")
    #expect(chatForkWhy(turn: 3, latest: 3, busy: false, caps: clf) == nil)
    #expect(chatForkWhy(turn: 3, latest: 3, busy: true, caps: clf) != nil)
    #expect(chatForkWhy(turn: 1, latest: 3, busy: true, caps: cx) == nil)
    #expect(chatForkWhy(turn: 1, latest: 3, busy: false, caps: ChatCaps()) != nil)
}

@Test func chatTurnEndDecodesItsRefAndCheckpoint() throws {
    let json = #"{"duration_ms":5,"checkpoint":"refs/conch/checkpoints/k/1","ref":"turn-1"}"#
    let e = try chatDecoder().decode(ChatTurnEnd.self, from: Data(json.utf8))
    #expect(e.ref == "turn-1" && e.checkpoint == "refs/conch/checkpoints/k/1")
    let caps = try chatDecoder().decode(ChatCaps.self, from: Data(#"{"fork":true,"fork_latest":true}"#.utf8))
    #expect(caps.forkLatest == true)
}

@Test func chatRowRewoundCoversEveryKind() {
    var a = ChatItem(id: "a", turn: 2, kind: "tool")
    a.meta = ["rewound": "true"]
    var b = ChatItem(id: "b", turn: 2, kind: "tool")
    #expect(!chatRowRewound(.work(ChatWork(id: "a", items: [a, b]))))
    b.meta = ["rewound": "true"]
    #expect(chatRowRewound(.work(ChatWork(id: "a", items: [a, b]))))
    var e = ChatItem(id: "e", turn: 2, kind: "turn")
    #expect(!chatRowRewound(.end(e)))
    e.meta = ["rewound": "true"]
    #expect(chatRowRewound(.end(e)))
}

@Test func chatMenuTokenFindsTheWordAtTheCursor() {
    #expect(chatMenuToken("/com", cursor: 4) == ChatMenuToken(kind: .slash, location: 0, length: 4, query: "com"))
    #expect(chatMenuToken("/", cursor: 1)?.query == "")
    #expect(chatMenuToken("fix it\n  /rev", cursor: 13) == ChatMenuToken(kind: .slash, location: 9, length: 4, query: "rev"))
    // A / mid-sentence or in a path is no command.
    #expect(chatMenuToken("read a/b", cursor: 8) == nil)
    #expect(chatMenuToken("see /etc", cursor: 8) == nil)
    #expect(chatMenuToken("/usr/bin", cursor: 8) == nil)
    #expect(chatMenuToken("look at @src/ma", cursor: 15) == ChatMenuToken(kind: .at, location: 8, length: 7, query: "src/ma"))
    #expect(chatMenuToken("mail a@b", cursor: 8) == nil)
    // The word must end at the cursor.
    #expect(chatMenuToken("@a b", cursor: 4) == nil)
    #expect(chatMenuToken("", cursor: 0) == nil)
    #expect(chatMenuToken("x", cursor: 5) == nil)
    // UTF-16: an emoji before counts two.
    #expect(chatMenuToken("😀 @f", cursor: 5)?.location == 3)
}

@Test func chatSlashItemsOfferWhatTheAgentCan() {
    var st = ChatSessionState(state: "idle")
    st.model = "opus"
    st.permission = "ask"
    st.label = "Claude Code"
    var caps = ChatCaps(plan: true, setModel: true, models: ["opus", "sonnet"], permissions: ["ask", "auto"])
    caps.commands = ["compact", "review"]
    let all = chatSlashItems(caps: caps, state: st, query: "").map(\.title)
    #expect(all == ["/compact", "/review", "/model sonnet", "/plan on", "/permission auto"])
    #expect(chatSlashItems(caps: caps, state: st, query: "re").map(\.title) == ["/review"])
    #expect(chatSlashItems(caps: caps, state: st, query: "mo").first?.action == .set(model: "sonnet", plan: nil, permission: nil))
    #expect(chatSlashItems(caps: caps, state: st, query: "comp").first?.action == .insert("/compact "))
    // An agent with none of it offers nothing of it.
    #expect(chatSlashItems(caps: ChatCaps(), state: st, query: "").isEmpty)
    #expect(chatSlashItems(caps: caps, state: st, query: "zzz").isEmpty)
}

@Test func chatAtItemsPutSessionsFirst() {
    let items = chatAtItems(files: ["src/main.go", "README.md"], sessions: [(key: "local|p2", name: "review-bot", agent: "codex"), (key: "local|p3", name: "docs", agent: "claude")], query: "re")
    #expect(items.map(\.title) == ["@review-bot", "main.go", "README.md"])
    #expect(items[1].action == .insert("@src/main.go "))
    #expect(items[0].action == .session(key: "local|p2", name: "review-bot"))
    #expect(chatMentionName("fix the login!") == "fix-the-login")
    #expect(chatMentionName("codex · fork") == "codex-fork")
    #expect(chatMentionName("") == "session")
    #expect(chatMentionName("···") == "session")
    let m = chatMentionables([(key: "l|p6", id: "p6", name: "codex", agent: "Codex"), (key: "l|p9", id: "p9", name: "codex", agent: "Codex"),
                              (key: "l|p2", id: "p2", name: "docs", agent: "Claude Code")])
    #expect(m.map(\.name) == ["codex-p6", "codex-p9", "docs"])
}

@Test func chatSkillAndPRTokens() {
    #expect(chatMenuToken("use $rev", cursor: 8) == ChatMenuToken(kind: .skill, location: 4, length: 4, query: "rev"))
    #expect(chatMenuToken("costs $5", cursor: 8) == nil)
    #expect(chatMenuToken("run $(pwd)", cursor: 10) == nil)
    #expect(chatMenuToken("see #12", cursor: 7) == ChatMenuToken(kind: .pr, location: 4, length: 3, query: "12"))
    #expect(chatMenuToken("#", cursor: 1)?.kind == .pr)
    #expect(chatMenuToken("##", cursor: 2) == nil)
}

@Test func chatSkillAndPRItems() {
    let skills = chatSkillItems([(name: "conch-review", path: "/s/conch-review/SKILL.md", detail: "review a branch"), (name: "deploy", path: nil, detail: nil)], query: "rev")
    #expect(skills.map(\.title) == ["$conch-review"])
    #expect(skills[0].action == .mention(word: "$conch-review", line: "Use the conch-review skill (/s/conch-review/SKILL.md)."))
    #expect(chatSkillItems([(name: "deploy", path: nil, detail: nil)], query: "").first?.detail == "a skill")
    let prs = [ChatPR(number: 12, title: "Fix login", branch: "fix-login", state: "MERGED", url: "u12"),
               ChatPR(number: 130, title: "Retry on arm64", branch: "arm", state: "OPEN", url: "u130"),
               ChatPR(number: 125, title: "Docs", branch: "docs", state: "OPEN", url: "u125")]
    #expect(chatPRItems(prs, query: "").map(\.id) == ["pr:130", "pr:125", "pr:12"])
    #expect(chatPRItems(prs, query: "12").map(\.id) == ["pr:125", "pr:12"])
    #expect(chatPRItems(prs, query: "login").map(\.id) == ["pr:12"])
    #expect(chatPRItems(prs, query: "arm").first?.action == .mention(word: "#130", line: "#130 is the pull request “Retry on arm64” on arm: u130"))
}

@Test func chatMentionLinesOnlyForWordsStillThere() {
    let m = ["#12": "PR twelve", "#123": "PR one-two-three", "$deploy": "Use deploy."]
    #expect(chatMentionLines("look at #123 please", m) == "\nPR one-two-three")
    #expect(chatMentionLines("#12, then $deploy", m) == "\nPR twelve\nUse deploy.")
    #expect(chatMentionLines("nothing", m) == "")
}

@Test func chatPasteNameAndSize() {
    let at = Date(timeIntervalSince1970: 1_800_000_000)
    #expect(chatPasteName(at, ext: "txt", timeZone: TimeZone(identifier: "UTC")!) == "pasted-20270115-080000.txt")
    #expect(chatSize(40 * 1024) == "40 KB")
    #expect(chatSize(10) == "1 KB")
    #expect(chatSize(1_258_291) == "1.2 MB")
}

@Test func chatTurnLineCostOnlyWhenThereIsOne() {
    // On a plan the server sends no cost: none is said.
    #expect(!chatTurnLine(ChatTurnEnd(durationMs: 6000, files: 1, stop: "done")).contains("$"))
    // Under a cent on an API key is not $0.00.
    #expect(chatTurnLine(ChatTurnEnd(durationMs: 6000, cost: 0.0043, stop: "done")).contains("<$0.01"))
    #expect(chatTurnLine(ChatTurnEnd(durationMs: 6000, cost: 0.25, stop: "done")).contains("$0.25"))
}

@Test func chatTranscriptMovesAnItemToItsNewTurn() {
    // A steered message Claude Code answered as a turn of its own: the
    // server moves it to that turn, and it is drawn at that turn's start.
    var t = ChatTranscript()
    t.apply(ChatBatch(id: "p", epoch: "e", seq: 4, items: [
        ChatItem(id: "u1", turn: 1, kind: "user", text: "list"),
        ChatItem(id: "u2", turn: 1, kind: "user", text: "then STEERED"),
        ChatItem(id: "a1", turn: 1, kind: "assistant", text: "1. one"),
        ChatItem(id: "t1", turn: 1, kind: "turn"),
    ]))
    t.apply(ChatBatch(id: "p", epoch: "e", seq: 7, items: [
        ChatItem(id: "a2", turn: 2, kind: "assistant", text: "STEERED"),
        ChatItem(id: "u2", turn: 2, kind: "user", ver: 2, text: "then STEERED"),
        ChatItem(id: "t2", turn: 2, kind: "turn"),
    ]))
    #expect(t.order == ["u1", "a1", "t1", "u2", "a2", "t2"])
    // Within its turn, an item changing keeps its place.
    t.apply(ChatBatch(id: "p", epoch: "e", seq: 8, items: [ChatItem(id: "a1", turn: 1, kind: "assistant", ver: 2, text: "1. one, 2. two")]))
    #expect(t.order == ["u1", "a1", "t1", "u2", "a2", "t2"])
}

@Test func chatTranscriptLoadsAMovedItemInItsTurn() {
    // The journal keeps where an item was first written; a whole load
    // still draws each in its turn.
    var t = ChatTranscript()
    t.apply(ChatBatch(id: "p", epoch: "e", seq: 9, reset: true, items: [
        ChatItem(id: "u1", turn: 1, kind: "user", text: "list"),
        ChatItem(id: "u2", turn: 2, kind: "user", ver: 2, text: "then STEERED"),
        ChatItem(id: "a1", turn: 1, kind: "assistant", text: "1. one"),
        ChatItem(id: "t1", turn: 1, kind: "turn"),
        ChatItem(id: "a2", turn: 2, kind: "assistant", text: "STEERED"),
    ]))
    #expect(t.order == ["u1", "a1", "t1", "u2", "a2"])
}

private func sub(_ id: String, _ text: String, _ status: String, _ started: Date, _ ended: Date? = nil) -> ChatItem {
    var it = ChatItem(id: id, turn: 1, kind: "subagent", text: text,
                      tool: ChatToolCall(name: "Task", title: "Task " + text, kind: "subagent", status: status, started: started, ended: ended))
    it.parent = nil
    return it
}

private func step(_ id: String, _ parent: String, _ title: String, _ status: String, kind: String = "execute") -> ChatItem {
    var it = ChatItem(id: id, turn: 1, kind: "tool", tool: ChatToolCall(name: String(title.split(separator: " ").first ?? ""), title: title, kind: kind, status: status))
    it.parent = parent
    return it
}

@Test func chatRowsGatherATurnsAgents() {
    let t0 = Date(timeIntervalSince1970: 1000)
    let items = [
        ChatItem(id: "u1", turn: 1, kind: "user", text: "why is it flaky"),
        sub("s1", "Find where login retries", "completed", t0, t0 + 48),
        step("c1", "s1", "Grep time.Sleep", "completed", kind: "search"),
        sub("s2", "Read CI logs", "running", t0 + 2),
        step("c2", "s2", "Bash gh run view 4412", "completed"),
        step("c3", "s2", "Bash gh run view 4413 --log-failed", "running"),
        sub("s3", "Check other tests", "running", t0 + 3),
        ChatItem(id: "a1", turn: 1, kind: "assistant", text: "looking"),
    ]
    let rows = chatRows(items)
    // One card for the turn's agents; their own steps are theirs, not the turn's.
    #expect(rows.map(\.id) == ["u1", "agents:s1", "a1"])
    guard case .agents(let g) = rows[1] else { Issue.record("not agents"); return }
    #expect(g.agents.map(\.id) == ["s1", "s2", "s3"])
    #expect(g.agents[1].doing == "Running gh run view 4413 --log-failed")
    #expect(g.agents[1].steps.count == 2)
    #expect(g.agents[0].doing == "Done")
    #expect(g.agents[2].doing == "Starting")
    #expect(g.summary(now: t0 + 60) == "3 agents · 2 working · 1 done")
    let done = ChatAgents(id: "s1", agents: [ChatAgent(item: sub("s1", "a", "completed", t0, t0 + 48), steps: [])])
    #expect(done.summary(now: t0 + 600) == "1 agent · done in 48s")
}

@Test func chatLiveSaysWhatTheAgentIsDoing() {
    let t0 = Date(timeIntervalSince1970: 1000)
    var think = ChatItem(id: "r1", turn: 2, kind: "reasoning", text: "hmm")
    think.partial = true
    let todos = ChatItem(id: "td", turn: 2, kind: "todos", todos: [ChatTodo(text: "Reproduce", status: "completed"), ChatTodo(text: "Fix", status: "in_progress")])
    var user = ChatItem(id: "u2", turn: 2, kind: "user", text: "go")
    user.time = t0
    // Not working: nothing to say.
    #expect(chatLive([user], turn: 2, working: false, blocked: false) == nil)
    var live = chatLive([user, think, todos], turn: 2, working: true, blocked: false)
    #expect(live?.doing == "Thinking")
    #expect(live?.since == t0)
    #expect(live?.todos.map(\.text) == ["Reproduce", "Fix"])
    // A tool running is what it is doing; a subagent's own step is not.
    let run = ChatItem(id: "t1", turn: 2, kind: "tool", tool: ChatToolCall(name: "Bash", title: "Bash go test -race ./internal/auth", kind: "execute", status: "running"))
    live = chatLive([user, think, todos, run, step("c9", "s9", "Bash ls", "running")], turn: 2, working: true, blocked: false)
    #expect(live?.doing == "Running go test -race ./internal/auth")
    let read = ChatItem(id: "t2", turn: 2, kind: "tool", tool: ChatToolCall(name: "Read", title: "Read a.go", kind: "read", status: "running"))
    #expect(chatLive([user, read], turn: 2, working: true, blocked: false)?.doing == "Reading a.go")
    // Agents out and nothing else running: waiting on them.
    var s1 = sub("s1", "x", "running", t0), s2 = sub("s2", "y", "running", t0)
    (s1.turn, s2.turn) = (2, 2)
    #expect(chatLive([user, s1, s2], turn: 2, working: true, blocked: false)?.doing == "Waiting on 2 agents")
    var writing = ChatItem(id: "a1", turn: 2, kind: "assistant", text: "The")
    writing.partial = true
    #expect(chatLive([user, writing], turn: 2, working: true, blocked: false)?.doing == "Writing")
    #expect(chatLive([user], turn: 2, working: true, blocked: true)?.doing == "Waiting for you")
    #expect(chatLive([user], turn: 2, working: true, blocked: false)?.doing == "Working")
    // The tasks are this turn's: last turn's list is not pinned.
    let old = ChatItem(id: "td", turn: 1, kind: "todos", todos: [ChatTodo(text: "Old", status: "pending")])
    #expect(chatLive([old, user], turn: 2, working: true, blocked: false)?.todos == [])
}

@Test func chatTurnTasksForItsLine() {
    let items = [
        ChatItem(id: "td", turn: 3, kind: "todos", todos: [ChatTodo(text: "A", status: "completed"), ChatTodo(text: "B", status: "completed"), ChatTodo(text: "C", status: "pending")]),
    ]
    #expect(chatTurnTasks(items, turn: 3)?.label == "Tasks 2 of 3")
    #expect(chatTurnTasks(items, turn: 2) == nil)
    #expect(chatTurnTasks([ChatItem(id: "td", turn: 1, kind: "todos", todos: [])], turn: 1) == nil)
}

@Test func chatOutputTailIsTheLastLinesPlain() {
    let out = (1...20).map { "line \($0)" }.joined(separator: "\n") + "\n"
    #expect(chatOutputTail(out) == "line 15\nline 16\nline 17\nline 18\nline 19\nline 20")
    // Colours and cursor moves a command prints for a terminal are not text.
    #expect(chatOutputTail("\u{1B}[32mok\u{1B}[0m  pkg\t0.2s\n\u{1B}[2K\rdone") == "ok  pkg\t0.2s\ndone")
    // A line still being written is shown as it stands.
    #expect(chatOutputTail("a\nb\npartial", lines: 2) == "b\npartial")
    #expect(chatOutputTail("") == "")
    #expect(chatOutputTail("\n\n") == "")
    // A carriage return's progress line: the newest of it.
    #expect(chatOutputTail("10%\r50%\r100%") == "100%")
}

@Test func chatLastEditPicksWhatWasLastWritten() {
    var u1 = ChatItem(id: "u1", turn: 1, kind: "user", text: "first")
    var u2 = ChatItem(id: "u2", turn: 2, kind: "user", text: "second")
    let a = ChatItem(id: "a2", turn: 2, kind: "assistant", text: "ok")
    // Something queued: that, edited where it waits.
    #expect(chatLastEdit(queue: [ChatQueued(id: "q1", text: "later"), ChatQueued(id: "q2", text: "latest")], items: [u1, u2, a]) == .queued("q2", "latest"))
    // Nothing queued: the last message sent.
    #expect(chatLastEdit(queue: [], items: [u1, u2, a]) == .sent("u2"))
    // One rewound past is not there to edit, nor one before the chat began.
    u2.meta = ["rewound": "true"]
    #expect(chatLastEdit(queue: [], items: [u1, u2, a]) == .sent("u1"))
    u1.turn = 0
    #expect(chatLastEdit(queue: [], items: [u1, u2]) == nil)
    #expect(chatLastEdit(queue: [], items: []) == nil)
}

@Test func chatContextOnATurnsLine() {
    #expect(chatContextLine(0.12, previous: 0.09) == "12% of context (+3%)")
    #expect(chatContextLine(0.12, previous: nil) == "12% of context")
    // Compacted: it went down.
    #expect(chatContextLine(0.05, previous: 0.82) == "5% of context (−77%)")
    // A change under a point is no change worth saying.
    #expect(chatContextLine(0.4, previous: 0.398) == "40% of context")
    #expect(chatContextLine(nil, previous: 0.3) == nil)
    #expect(chatContextLine(0, previous: nil) == nil)
    #expect(chatContextLine(0.004, previous: nil) == "<1% of context")
}

@Test func chatContextWarnsBeforeItFills() {
    #expect(chatContextWarning(0.79) == nil)
    #expect(chatContextWarning(0.84) == "Context 84% full: compact it before it fills, or the agent compacts on its own")
    #expect(chatContextWarning(nil) == nil)
}

@Test func chatUnsupportedSaysWhy() {
    // The server's own words where it gave them.
    #expect(chatUnsupported(title: "Droid", chat: nil, noChat: "conch speaks no protocol of Droid's: it runs in its terminal")
        == "Droid can't open as a chat: conch speaks no protocol of Droid's: it runs in its terminal")
    // An older server says nothing: still a reason.
    #expect(chatUnsupported(title: "Aider", chat: nil, noChat: nil)
        == "Aider can't open as a chat: it has no protocol conch speaks, so it runs in its terminal")
    #expect(chatUnsupported(title: "Aider", chat: "", noChat: " ") == "Aider can't open as a chat: it has no protocol conch speaks, so it runs in its terminal")
    // One that can is not unsupported.
    #expect(chatUnsupported(title: "Gemini CLI", chat: "acp", noChat: nil) == nil)
}

@Test func chatImageFilesAreKnownByTheirName() {
    #expect(chatIsImage("/tmp/Screenshot 2026-11-28 at 10.17.41 PM.png"))
    #expect(chatIsImage("a/b/photo.JPEG"))
    #expect(chatIsImage("x.webp") && chatIsImage("x.heic") && chatIsImage("x.gif"))
    #expect(!chatIsImage("notes.txt"))
    #expect(!chatIsImage("png"))
    #expect(!chatIsImage(""))
    #expect(!chatIsImage("archive.png.zip"))
}

/// A long chat stays fast: thousands of items, then a turn streaming into
/// its newest one, the whole list read at each change as a redraw reads it.
@Test func chatLongTranscriptStaysFast() {
    var t = ChatTranscript()
    var items: [ChatItem] = []
    for i in 0..<5000 {
        var it = ChatItem(id: "i\(i)", turn: i / 10 + 1, kind: i % 10 == 0 ? "user" : "assistant", text: String(repeating: "word ", count: 20))
        it.ver = 1
        items.append(it)
    }
    t.apply(ChatBatch(id: "p1", epoch: "e", seq: 1, reset: true, items: items))
    let start = Date()
    var streaming = ChatItem(id: "live", turn: 501, kind: "assistant", text: "")
    for n in 0..<2000 {
        streaming.ver = Int64(n + 1)
        streaming.text = (streaming.text ?? "") + "x"
        t.apply(ChatBatch(id: "p1", epoch: "e", seq: Int64(n + 2), items: [streaming]))
        // What one redraw reads.
        _ = t.list.count
        _ = t.waiting
        _ = t.todos
        _ = t.rows.count
    }
    let took = Date().timeIntervalSince(start)
    #expect(t.list.count == 5001 && t.list.last?.text?.count == 2000 && t.rows == chatRows(t.list))
    // 0.02s on an idle machine; the work done whole each time took 50s.
    // The bound sits far from both, so a machine loaded past a hundred
    // (seen: 2.2s at load 141) does not fail it and that cost would.
    #expect(took < 10.0, "2000 streamed changes to a 5000-item chat took \(took)s")
    print("long chat: \(took)s")
}

/// What the transcript keeps is always what working it out from scratch
/// gives — the rows above all, regrouped only in the newest turn when it
/// can be — through work runs, task lists, subagents and their steps, a
/// waiting ask answered, a steer moved to another turn, and a reset.
@Test func chatTranscriptKeepsWhatItWouldWorkOut() {
    var t = ChatTranscript()
    var seq: Int64 = 0
    func send(_ items: [ChatItem], reset: Bool = false) {
        seq += 1
        t.apply(ChatBatch(id: "p1", epoch: "e", seq: seq, reset: reset, items: items))
        #expect(t.list == t.order.compactMap { t.items[$0] }, "list at \(seq)")
        #expect(t.rows == chatRows(t.list), "rows at \(seq)")
        #expect(t.waiting.map(\.id) == t.list.filter(\.waiting).map(\.id), "waiting at \(seq)")
        #expect(t.todos?.id == t.list.last { $0.kind == "todos" }?.id, "todos at \(seq)")
        #expect(t.switched == t.list.contains { $0.kind == "note" && $0.meta?["switch"] == "true" }, "switched at \(seq)")
        for turn in Set(t.list.map(\.turn)) {
            let scan = t.list.last { $0.kind == "turn" && $0.turn < turn && $0.end?.context != nil }?.end?.context
            #expect(t.context(before: turn) == scan, "context before \(turn) at \(seq)")
            #expect(t.todosByTurn[turn]?.id == t.list.last { $0.turn == turn && $0.kind == "todos" }?.id)
        }
    }
    func it(_ id: String, _ turn: Int, _ kind: String, ver: Int64 = 1, text: String? = nil, parent: String? = nil) -> ChatItem {
        var i = ChatItem(id: id, turn: turn, kind: kind, ver: ver, text: text)
        i.parent = parent
        return i
    }
    send([it("u1", 1, "user", text: "hi"), it("r1", 1, "reasoning"), it("t1", 1, "tool")])
    send([it("a1", 1, "assistant", text: "o")])
    send([it("a1", 1, "assistant", ver: 2, text: "ok")])
    var e1 = it("e1", 1, "turn")
    e1.end = ChatTurnEnd(stop: "done")
    e1.end?.context = 0.12
    send([e1])
    // Turn 2 streams: tools, a task list, a subagent with steps, a reply.
    send([it("u2", 2, "user", text: "go")])
    send([it("t2", 2, "tool"), it("d2", 2, "todos")])
    send([it("s2", 2, "subagent"), it("s2a", 2, "tool", parent: "s2")])
    send([it("t3", 2, "tool")])
    for v in 1...5 { send([it("a2", 2, "assistant", ver: Int64(v), text: String(repeating: "x", count: v))]) }
    var ask = it("q2", 2, "approval")
    ask.approval = ChatApprovalAsk(title: "Run it?", options: [])
    send([ask])
    #expect(t.waiting.count == 1)
    ask.ver = 2
    ask.answer = ChatAnswer(option: "yes")
    send([ask])
    #expect(t.waiting.isEmpty)
    var e2 = it("e2", 2, "turn")
    e2.end = ChatTurnEnd(stop: "done")
    e2.end?.context = 0.2
    send([e2])
    var sw = it("n2", 2, "note", text: "Switched")
    sw.meta = ["switch": "true"]
    send([sw])
    // A change to an older turn, then a steer moved into turn 3.
    send([it("a1", 1, "assistant", ver: 3, text: "ok!")])
    send([it("u3", 3, "user", text: "more"), it("s3", 2, "user", text: "steer")])
    send([it("s3", 3, "user", ver: 2, text: "steer")])
    send([it("t4", 3, "tool"), it("a3", 3, "assistant", text: "done")])
    // A turn that ends without its line, then the next starting with work.
    send([it("u4", 4, "user", text: "x"), it("t5", 4, "tool")])
    send([it("t6", 5, "tool"), it("a5", 5, "assistant", text: "y")])
    send([it("a5", 5, "assistant", ver: 2, text: "yy")])
    // Everything again from the journal.
    send(t.list, reset: true)
    send([it("u6", 6, "user", text: "after")])
}

@Test func chatMediaAReplyNames() {
    let text = """
    It's saved at `/tmp/cr/work/sales-chart.png`, so you can open it. The script is at /tmp/cr/make_chart.py.
    Here it is: ![chart](out/plot.jpg) and the recording, demo.mp4, plus ~/Desktop/report.pdf.
    Again: /tmp/cr/work/sales-chart.png.
    """
    let m = chatMedia(in: text, cwd: "/tmp/cr/work", home: "/Users/a")
    #expect(m.map(\.path) == ["/tmp/cr/work/sales-chart.png", "/tmp/cr/work/out/plot.jpg", "/tmp/cr/work/demo.mp4", "/Users/a/Desktop/report.pdf"])
    #expect(m.map(\.kind) == [.image, .image, .video, .document])
    // Nothing named, or a URL (not a file on disk): none.
    #expect(chatMedia(in: "Done. Ran go test.", cwd: "/x", home: "/h").isEmpty)
    // A link to a picture is online, never a file in cwd.
    #expect(chatMedia(in: "See https://example.com/a.png", cwd: "/x", home: "/h") == [ChatMedia(path: "https://example.com/a.png", kind: .image, online: true)])
    // Relative with no folder to resolve against: left out.
    #expect(chatMedia(in: "plot.png", cwd: nil, home: "/h").isEmpty)
}

@Test func chatMediaOnline() {
    let text = """
    Watch https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=10s or https://youtu.be/abc_DEF-123, the clip
    at https://cdn.example.com/media/demo.mp4?sig=1, the Vimeo one https://vimeo.com/76979871,
    and the song https://example.org/a/song.mp3. A page: https://example.com/about.
    """
    let m = chatMedia(in: text, cwd: "/w", home: "/h")
    #expect(m.map(\.path) == [
        "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=10s", "https://youtu.be/abc_DEF-123",
        "https://cdn.example.com/media/demo.mp4?sig=1", "https://vimeo.com/76979871", "https://example.org/a/song.mp3",
    ])
    #expect(m.map(\.kind) == [.video, .video, .video, .video, .audio])
    #expect(m.allSatisfy { $0.online })
    #expect(m.map(\.embed) == [
        "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ", "https://www.youtube-nocookie.com/embed/abc_DEF-123",
        nil, "https://player.vimeo.com/video/76979871", nil,
    ])
    // A file on disk is not online and has no embed.
    let f = chatMedia(in: "/tmp/a.mov", cwd: nil, home: "/h")
    #expect(f.first?.online == false && f.first?.embed == nil)
}

@Test func chatMediaOnlinePicturesAndHosts() {
    let m = chatMedia(in: "A picture https://example.com/p/cat.JPG and https://encrypted-tbn0.gstatic.com/images?q=tbn:ANd9Gc&s and https://i.imgur.com/abcd and https://example.com/docs", cwd: nil, home: "/h")
    #expect(m.map(\.path) == ["https://example.com/p/cat.JPG", "https://encrypted-tbn0.gstatic.com/images?q=tbn:ANd9Gc&s", "https://i.imgur.com/abcd"])
    #expect(m.map(\.kind) == [.image, .unknown, .unknown])
    #expect(m.allSatisfy { $0.online })
    // What a server says a link is decides how it shows.
    #expect(chatMediaKind(contentType: "image/jpeg; charset=binary") == .image)
    #expect(chatMediaKind(contentType: "video/mp4") == .video)
    #expect(chatMediaKind(contentType: "audio/mpeg") == .audio)
    #expect(chatMediaKind(contentType: "application/pdf") == .document)
    #expect(chatMediaKind(contentType: "text/html") == nil)
    #expect(chatMediaKind(contentType: nil) == nil)
}

@Test func chatZoomSteps() {
    // Fit: the whole picture in the box, never past its own size.
    #expect(ChatZoom.fit(image: CGSize(width: 2000, height: 1000), box: CGSize(width: 1000, height: 1000)) == 0.5)
    #expect(ChatZoom.fit(image: CGSize(width: 200, height: 100), box: CGSize(width: 1000, height: 1000)) == 1)
    #expect(ChatZoom.fit(image: .zero, box: CGSize(width: 10, height: 10)) == 1)
    // In and out go by steps, from wherever it is, within 10%–800%.
    #expect(ChatZoom.zoomIn(0.5) == 0.75)
    #expect(ChatZoom.zoomIn(0.6) == 0.75)
    #expect(ChatZoom.zoomIn(8) == 8)
    #expect(ChatZoom.zoomOut(1) == 0.75)
    #expect(ChatZoom.zoomOut(0.1) == 0.1)
    #expect(ChatZoom.clamp(20) == 8 && ChatZoom.clamp(0.01) == 0.1)
    #expect(ChatZoom.label(0.5) == "50%" && ChatZoom.label(1.234) == "123%")
}

@Test func chatMediaChartPages() {
    // A chart saved as a page (Plotly, Bokeh, Vega) is interactive: shown live.
    let m = chatMedia(in: "Open chart.html or /tmp/x/report.htm — see https://example.com/a.html too", cwd: "/w", home: "/h")
    #expect(m.map(\.path) == ["/w/chart.html", "/tmp/x/report.htm"])
    #expect(m.allSatisfy { $0.kind == .page })
}

@Test func chatMediaDevFiles() {
    let m = chatMedia(in: "See out/sales.csv, data.tsv, report.xlsx, plan.numbers, notes.docx, conf.json, app.sqlite and dev.db", cwd: "/w", home: "/h")
    #expect(m.map(\.kind) == [.table, .table, .office, .office, .office, .json, .database, .database])
}

@Test func chatCSVParses() {
    let rows = chatCSV("name,qty,note\n\"Widget, large\",3,\"says \"\"hi\"\"\"\nBolt,10,\n\"multi\nline\",1,x\r\n", separator: ",")
    #expect(rows == [["name", "qty", "note"], ["Widget, large", "3", "says \"hi\""], ["Bolt", "10", ""], ["multi\nline", "1", "x"]])
    #expect(chatCSV("a\tb\n1\t2", separator: "\t") == [["a", "b"], ["1", "2"]])
    #expect(chatCSV("", separator: ",").isEmpty)
    // Numbers sort as numbers, the rest as text; a header stays on top.
    let sorted = chatSortRows([["n"], ["10"], ["9"], ["x"]], column: 0, ascending: true)
    #expect(sorted == [["n"], ["9"], ["10"], ["x"]])
    #expect(chatSortRows([["n"], ["1"], ["2"]], column: 0, ascending: false) == [["n"], ["2"], ["1"]])
    #expect(chatSortRows([["n"]], column: 3, ascending: true) == [["n"]])
}

@Test func chatJSONTree() throws {
    let n = try #require(ChatJSONNode.parse(Data(#"{"name":"conch","tags":["a","b"],"n":3,"ok":true,"x":null}"#.utf8)))
    #expect(n.summary == "{5 keys}")
    #expect(n.children.map(\.key) == ["name", "tags", "n", "ok", "x"])
    #expect(n.children.map(\.summary) == ["\"conch\"", "[2 items]", "3", "true", "null"])
    #expect(n.children[1].children.map(\.key) == ["0", "1"])
    #expect(ChatJSONNode.parse(Data("not json".utf8)) == nil)
    // JSON Lines: each line a node.
    let l = try #require(ChatJSONNode.parse(Data("{\"a\":1}\n{\"a\":2}\n".utf8)))
    #expect(l.summary == "[2 lines]")
}

@Test func chatSQLiteReads() throws {
    let path = NSTemporaryDirectory() + "conch-test-\(UUID().uuidString).db"
    defer { try? FileManager.default.removeItem(atPath: path) }
    try ChatSQLite.execForTest(path: path, sql: "CREATE TABLE users(id INTEGER, name TEXT); INSERT INTO users VALUES(1,'ada'),(2,'bo'); CREATE TABLE empty(x);")
    let db = try ChatSQLite(path: path)
    #expect(db.tables() == ["empty", "users"])
    let r = db.rows(table: "users", limit: 1)
    #expect(r.columns == ["id", "name"] && r.rows == [["1", "ada"]] && r.total == 2)
    #expect(db.rows(table: "nope\"; DROP", limit: 5).rows.isEmpty)
    #expect(throws: (any Error).self) { try ChatSQLite(path: path + ".missing") }
}

@Test func chatDiagramPage() {
    #expect(chatIsDiagram("mermaid") && chatIsDiagram("Mermaid") && !chatIsDiagram("go") && !chatIsDiagram(""))
    let html = chatDiagramHTML("graph TD\n  A[<b>x</b>] --> B & C", dark: true)
    // The diagram's text cannot become markup of the page.
    #expect(html.contains("A[&lt;b&gt;x&lt;/b&gt;] --&gt; B &amp; C") && !html.contains("<b>x</b>"))
    #expect(html.contains("mermaid@11.4.1") && html.contains("theme: 'dark'") && html.contains("securityLevel: 'strict'"))
    #expect(chatDiagramHTML("graph TD", dark: false).contains("theme: 'default'"))
}

@Test func paneSaysItsRace() throws {
    let json = #"{"id":"p2","name":"x","cwd":"/w","cols":80,"rows":24,"state":"running","chat":true,"chat_race":{"with":"p1","turn":2,"question":"which file?"}}"#
    let p = try JSONDecoder().decode(PaneInfo.self, from: Data(json.utf8))
    #expect(p.chatRace == ChatRace(with: "p1", turn: 2, question: "which file?"))
    let old = try JSONDecoder().decode(PaneInfo.self, from: Data(#"{"id":"p1","name":"x","cwd":"/w","cols":80,"rows":24,"state":"running"}"#.utf8))
    #expect(old.chatRace == nil)
    // Who to offer: agents that can be a chat, but not the one asking.
    func av(_ n: String, _ chat: String?, installed: Bool = true) -> AgentAvailability {
        var a = AgentAvailability(name: n, installed: installed)
        a.chat = chat
        return a
    }
    let agents = [av("claude", "claude"), av("codex", "codex"), av("aider", nil), av("gemini", "acp", installed: false)]
    #expect(chatAskTargets(agents, current: "claude").map(\.name) == ["codex"])
}

@Test func agentTitleFromAnyMachine() {
    var kimi = AgentAvailability(name: "kimi", installed: true)
    kimi.label = "Kimi Code"
    // An agent's label from whichever machine knows it, else the shipped name, else its own.
    #expect(agentTitle("kimi", machines: [[], [kimi]]) == "Kimi Code")
    #expect(agentTitle("opencode", machines: []) == "OpenCode")
    #expect(agentTitle("antigravity", machines: []) == "Antigravity CLI")
    #expect(agentTitle("mystery", machines: []) == "mystery")
}

/// A chat pane is an agent's from its start: while its program has begun
/// and the agent in it is not yet seen (a new chat, or mid-switch), it
/// stays among the agents rather than passing through Terminals.
@Test func aChatPaneIsAnAgentBeforeItsAgentIsSeen() {
    var chat = PaneInfo(id: "p9", name: "limit-test", projectID: "r1")
    chat.chat = true
    #expect(chat.isAgentPane && !PaneInfo(id: "p2", name: "zsh").isAgentPane)
    let api = ProjectInfo(id: "r1", name: "api", path: "/src/api", worktrees: [WorktreeInfo(path: "/src/api", branch: "main", main: true)])
    let tree = Snapshot(panes: [chat, PaneInfo(id: "p2", name: "zsh", projectID: "r1")], projects: [api]).tree()
    let proj = tree.children?.first?.children?.first
    let agents = proj?.children?.first { $0.title == "Agents" }
    let terms = proj?.children?.first { $0.title == "Terminals" }
    #expect(agents?.children?.map(\.title) == ["limit-test"])
    #expect(agents?.children?.first?.kind == .agent("local|p9"))
    #expect(terms?.children?.map(\.title) == ["zsh"])
    // Loose ones, under the CLI group, the same way.
    var loose = PaneInfo(id: "p8", name: "chat")
    loose.chat = true
    let cli = Snapshot(panes: [loose]).tree().children?.last
    #expect(cli?.children?.map(\.title) == ["Agents"])
}

@Test func chatRaceTurnAndSummary() {
    func it(_ id: String, _ turn: Int, _ kind: String, text: String? = nil, tool: String? = nil, meta: [String: String]? = nil) -> ChatItem {
        var i = ChatItem(id: id, turn: turn, kind: kind, text: text)
        if let tool { i.tool = ChatToolCall(kind: tool) }
        i.meta = meta
        return i
    }
    var end = it("e3", 3, "turn")
    end.end = ChatTurnEnd(durationMs: 130_000, stop: "done")
    end.end?.context = 0.18
    let other = [
        it("u1", 1, "user", text: "hello"), it("a1", 1, "assistant", text: "hi"),
        it("u3", 3, "user", text: "why?", meta: ["context": "carried"]),
        it("r", 3, "tool", tool: "read"), it("r2", 3, "tool", tool: "read"), it("x", 3, "tool", tool: "execute"),
        it("a3a", 3, "assistant", text: "Looking."), it("a3b", 3, "assistant", text: "Because of the clock."), end,
    ]
    // The other chat's turn: where the question came with what was carried.
    #expect(chatRaceTurn(other, question: "why?", asked: 2) == 3)
    // The asking chat's own turn is the race's.
    #expect(chatRaceTurn([it("u2", 2, "user", text: "why?")], question: "why?", asked: 2) == 2)
    // Not there yet: none.
    #expect(chatRaceTurn([it("u1", 1, "user", text: "hello")], question: "why?", asked: 9) == nil)
    let s = chatRaceSummary(other, turn: 3, working: false)
    #expect(s.answer == "Because of the clock." && s.state == .done && s.reads == 2 && s.commands == 1)
    #expect(s.durationMs == 130_000 && s.context == 0.18)
    let w = chatRaceSummary(Array(other.dropLast()), turn: 3, working: true)
    #expect(w.state == .working && w.durationMs == nil)
    #expect(chatRaceSummary([], turn: 1, working: false).state == .waiting)
}

@Test func chatRaceFilesPair() {
    let l = [FileChange(path: "a.go", code: "M", added: 4, deleted: 2), FileChange(path: "only-left.go", code: "A", added: 1, deleted: 0)]
    let r = [FileChange(path: "a.go", code: "M", added: 3, deleted: 1), FileChange(path: "b.go", code: "M", added: 7, deleted: 3)]
    let pairs = chatRaceFiles(left: l, right: r)
    #expect(pairs.map(\.path) == ["a.go", "b.go", "only-left.go"])
    #expect(pairs.map(\.who) == [.both, .right, .left])
    // Both changed it, and the same way or not, once the diffs are in.
    #expect(chatRaceSame(left: "@@ -1 +1 @@\n-a\n+b\n", right: "@@ -1 +1 @@\n-a\n+b\n"))
    #expect(!chatRaceSame(left: "-a\n+b\n", right: "-a\n+c\n"))
}

@Test func chatRetryTakesTheTurnsMessage() {
    var u = ChatItem(id: "u2", turn: 2, kind: "user", text: "fix the test")
    u.files = ["/w/.conch/attachments/log.txt"]
    var steer = ChatItem(id: "s2", turn: 2, kind: "user", text: "also the docs")
    steer.meta = ["steer": "true"]
    var failed = ChatItem(id: "e2", turn: 2, kind: "turn")
    failed.end = ChatTurnEnd(stop: "failed", error: "Quota exceeded")
    let items = [ChatItem(id: "u1", turn: 1, kind: "user", text: "hi"), u, steer, failed]
    let r = chatRetry(items, turn: 2)
    #expect(r?.text == "fix the test" && r?.files == ["/w/.conch/attachments/log.txt"])
    // Stopped is retried too; a turn that went well, or one with no message, is not.
    var stopped = failed
    stopped.end?.stop = "interrupted"
    #expect(chatRetry([u, stopped], turn: 2)?.text == "fix the test")
    var done = failed
    done.end?.stop = "done"
    #expect(chatRetry([u, done], turn: 2) == nil)
    #expect(chatRetry([failed], turn: 2) == nil)
    #expect(chatRetry(items, turn: 7) == nil)
}

@Test func chatDraftsKeptByConversation() throws {
    let suite = "conch-drafts-test-\(UUID().uuidString)"
    let d = try #require(UserDefaults(suiteName: suite))
    defer { d.removePersistentDomain(forName: suite) }
    var drafts = ChatDrafts(defaults: d)
    let now = Date(timeIntervalSince1970: 1_800_000_000)
    drafts.save(ChatDraft(text: "half a thought", files: ["/w/a.png"]), for: "claude-s1", now: now)
    // Another app run reads it back.
    let again = ChatDrafts(defaults: d)
    #expect(again.draft(for: "claude-s1") == ChatDraft(text: "half a thought", files: ["/w/a.png"]))
    #expect(again.draft(for: "claude-s2") == nil)
    // Sent or emptied: gone.
    drafts.save(ChatDraft(text: "  ", files: []), for: "claude-s1", now: now)
    #expect(ChatDrafts(defaults: d).draft(for: "claude-s1") == nil)
    // Old ones are forgotten, and only so many are kept.
    drafts.save(ChatDraft(text: "old", files: []), for: "old", now: now.addingTimeInterval(-40 * 86400))
    drafts.save(ChatDraft(text: "new", files: []), for: "new", now: now)
    drafts.prune(now: now, keep: 30 * 86400, max: 200)
    #expect(drafts.draft(for: "old") == nil && drafts.draft(for: "new")?.text == "new")
    for i in 0..<5 { drafts.save(ChatDraft(text: "\(i)", files: []), for: "k\(i)", now: now.addingTimeInterval(Double(i))) }
    drafts.prune(now: now, keep: 30 * 86400, max: 3)
    #expect(drafts.draft(for: "k4") != nil && drafts.draft(for: "k0") == nil)
}

@Test func chatDraftFollowsTheChat() throws {
    let suite = "conch-drafts-move-\(UUID().uuidString)"
    let d = try #require(UserDefaults(suiteName: suite))
    defer { d.removePersistentDomain(forName: suite) }
    var drafts = ChatDrafts(defaults: d)
    drafts.save(ChatDraft(text: "keep me", files: []), for: "codex-s1")
    // The chat switched agents (or cleared): its draft goes with it.
    drafts.move(from: "codex-s1", to: "claude-s2")
    #expect(drafts.draft(for: "codex-s1") == nil && drafts.draft(for: "claude-s2")?.text == "keep me")
    // Nothing to move: nothing changes; a draft already there is kept.
    drafts.save(ChatDraft(text: "mine", files: []), for: "x")
    drafts.move(from: "none", to: "x")
    #expect(drafts.draft(for: "x")?.text == "mine")
}

@Test func chatMarkdownExport() {
    var u1 = ChatItem(id: "u1", turn: 1, kind: "user", text: "Why is the test flaky?")
    u1.files = ["/w/.conch/attachments/ci.log"]
    var a1 = ChatItem(id: "a1", turn: 1, kind: "assistant", text: "It waits on the real clock.")
    a1.meta = ["agent": "claude"]
    var d1 = ChatItem(id: "d1", turn: 1, kind: "diff")
    d1.diff = ChatFileDiff(path: "internal/auth/retry.go", added: 4, removed: 2)
    var e1 = ChatItem(id: "e1", turn: 1, kind: "turn")
    e1.end = ChatTurnEnd(durationMs: 72_000, stop: "done")
    var sw = ChatItem(id: "n1", turn: 1, kind: "note", text: "Switched from Claude Code to Codex · the conversation carried over")
    sw.meta = ["switch": "true"]
    var steer = ChatItem(id: "s2", turn: 2, kind: "user", text: "also docs")
    steer.meta = ["steer": "true"]
    var gone = ChatItem(id: "g", turn: 2, kind: "user", text: "rewound away")
    gone.meta = ["rewound": "true"]
    let u2 = ChatItem(id: "u2", turn: 2, kind: "user", text: "Fix it.")
    let a2 = ChatItem(id: "a2", turn: 2, kind: "assistant", text: "Fixed:\n\n```go\nclock.After(d)\n```")
    let md = chatMarkdown([u1, a1, d1, e1, sw, gone, u2, steer, a2], title: "fix-login-flake", agent: { $0 == "claude" ? "Claude Code" : "Codex" }, current: "codex")
    #expect(md == """
    # fix-login-flake

    ## 1

    **You:** Why is the test flaky?

    Attached: ci.log

    **Claude Code:** It waits on the real clock.

    Changed `internal/auth/retry.go` (+4 −2)

    *Worked for 1m 12s*

    > Switched from Claude Code to Codex · the conversation carried over

    ## 2

    **You:** Fix it.

    > Steered: also docs

    **Codex:** Fixed:

    ```go
    clock.After(d)
    ```

    """)
}

@Test func chatSearchHitsGroupAndMark() throws {
    let json = #"{"hits":[{"chat":"codex-s2","agent":"codex","turn":1,"item":"t1","kind":"tool","text":"go test -run TestRetry","time":"2026-11-29T15:50:00Z"},{"chat":"claude-s1","pane":"p4","agent":"claude","name":"fix-login-flake","cwd":"/src/api","turn":3,"item":"u3","kind":"user","text":"Check the retry and the clock."},{"chat":"claude-s1","pane":"p4","agent":"claude","turn":4,"item":"a4","kind":"assistant","text":"The Retry waits on the real CLOCK."}],"more":true}"#
    let r = try conchDecoder().decode(ChatSearchResult.self, from: Data(json.utf8))
    #expect(r.more == true && r.hits.count == 3)
    let groups = chatSearchGroups(r.hits, machine: "local")
    #expect(groups.map(\.chat) == ["codex-s2", "claude-s1"])
    #expect(groups[1].hits.count == 2 && groups[1].name == "fix-login-flake" && groups[1].pane == "local|p4" && groups[0].pane == nil)
    #expect(chatSearchWho(r.hits[0], agent: { _ in "Codex" }) == "Codex ran")
    #expect(chatSearchWho(r.hits[1], agent: { _ in "Claude Code" }) == "you asked")
    #expect(chatSearchWho(r.hits[2], agent: { _ in "Claude Code" }) == "Claude Code answered")
    // The words to mark, any case, each place they are.
    let text = "The Retry waits on the real CLOCK, retry again."
    let marks = chatSearchMarks(text, query: "retry clock")
    #expect(marks.map { String(text[$0]) } == ["Retry", "CLOCK", "retry"])
    #expect(chatSearchMarks(text, query: "  ").isEmpty)
}

@Test func chatFilesAddedOnce() {
    #expect(chatAddFiles(["/w/a.go"], ["/w/b.go", "/w/a.go", "/w/b.go", "/w/c.png"]) == ["/w/a.go", "/w/b.go", "/w/c.png"])
    #expect(chatAddFiles([], []) == [])
    // A folder dropped is not a file to attach.
    #expect(chatAddFiles([], ["/w/dir/"]) == [])
}

@Test func chatRemoteMediaFetchRule() {
    // Pictures come by themselves; the rest, bigger and costlier over a
    // link, wait to be asked for; links are not files on any machine.
    #expect(chatRemoteFetch(ChatMedia(path: "/srv/w/chart.png", kind: .image)) == .auto)
    for k: ChatMedia.Kind in [.video, .audio, .document, .table, .office, .json, .database, .page] {
        #expect(chatRemoteFetch(ChatMedia(path: "/srv/w/x", kind: k)) == .asked)
    }
    #expect(chatRemoteFetch(ChatMedia(path: "https://e.com/a.png", kind: .image, online: true)) == .never)
    #expect(chatRemoteFetch(ChatMedia(path: "https://i.imgur.com/x", kind: .unknown, online: true)) == .never)
}

@Test func chatSummaryAddsTheChatUp() {
    func turn(_ n: Int, ms: Int64, stop: String, cost: Double? = nil, ctx: Double? = nil) -> ChatItem {
        var e = ChatItem(id: "e\(n)", turn: n, kind: "turn")
        e.end = ChatTurnEnd(durationMs: ms, cost: cost, stop: stop)
        e.end?.context = ctx
        return e
    }
    func tool(_ id: String, _ n: Int, _ kind: String) -> ChatItem {
        var i = ChatItem(id: id, turn: n, kind: "tool")
        i.tool = ChatToolCall(kind: kind)
        return i
    }
    func diff(_ id: String, _ n: Int, _ path: String, _ a: Int, _ r: Int) -> ChatItem {
        var i = ChatItem(id: id, turn: n, kind: "diff")
        i.diff = ChatFileDiff(path: path, added: a, removed: r)
        return i
    }
    var rewound = diff("d9", 3, "gone.go", 9, 9)
    rewound.meta = ["rewound": "true"]
    let items = [
        ChatItem(id: "u1", turn: 1, kind: "user", text: "a"), tool("t1", 1, "execute"), tool("t2", 1, "read"),
        diff("d1", 1, "a.go", 4, 2), turn(1, ms: 60_000, stop: "done", cost: 0.10, ctx: 0.12),
        ChatItem(id: "u2", turn: 2, kind: "user", text: "b"), tool("t3", 2, "execute"),
        diff("d2", 2, "a.go", 1, 1), diff("d3", 2, "b.go", 7, 0), turn(2, ms: 30_000, stop: "failed"),
        ChatItem(id: "u3", turn: 3, kind: "user", text: "c"), rewound, turn(3, ms: 5_000, stop: "interrupted", cost: 0.05, ctx: 0.2),
    ]
    let s = chatSummary(items)
    #expect(s.turns == 3 && s.failed == 1 && s.stopped == 1)
    #expect(s.workedMs == 95_000 && s.commands == 2 && s.reads == 1)
    #expect(s.files == ["a.go", "b.go"] && s.added == 12 && s.removed == 3)
    #expect(abs((s.cost ?? 0) - 0.15) < 1e-9 && s.context == 0.2)
    // A chat on a plan says no cost.
    #expect(chatSummary([turn(1, ms: 1000, stop: "done")]).cost == nil)
    #expect(chatSummary([]).turns == 0)
}
