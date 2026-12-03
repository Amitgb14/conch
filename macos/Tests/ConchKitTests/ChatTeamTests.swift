import Foundation
import Testing
@testable import ConchKit

// Board 19: subagents, artifacts and several agents in a chat.

private let t0 = Date(timeIntervalSince1970: 1000)

private func call(_ id: String, name: String, kind: String = "other", title: String? = nil, input: String? = nil,
                  output: String? = nil, turn: Int = 1, parent: String? = nil, at: Date = t0) -> ChatItem {
    var tc = ChatToolCall(name: name, title: title ?? name, kind: kind, output: output, status: "completed", started: at, ended: at + 1)
    tc.input = input
    var it = ChatItem(id: id, turn: turn, kind: "tool", tool: tc)
    it.parent = parent
    return it
}

@Test func mailSentFromAChatIsFoundByItsID() {
    // The MCP tool, sent and not waited for, waited for and answered, or not in time.
    #expect(chatMailID(call("a", name: "mcp__conch__mail_send", output: "m3 delivered")) == "m3")
    #expect(chatMailID(call("a", name: "mcp__conch__mail_send", output: "m12 held: codex is working")) == "m12")
    #expect(chatMailID(call("a", name: "mcp__conch__mail_send", output: "the reply to m4: looks good")) == "m4")
    #expect(chatMailID(call("a", name: "mcp__conch__mail_send", output: "no reply to m5 in 2m0s; it stays open")) == "m5")
    // The command, as an agent without the MCP server sends it.
    #expect(chatMailID(call("a", name: "Bash", kind: "execute", title: "Bash conch mail send codex review it", output: "m6 delivered")) == "m6")
    #expect(chatMailID(call("a", name: "Bash", kind: "execute", title: "Bash ~/.local/bin/conch mail send -wait 5m codex hi", output: "m7 held")) == "m7")
    // Anything else is not mail, whatever its output says.
    #expect(chatMailID(call("a", name: "Bash", kind: "execute", title: "Bash echo m8 delivered", output: "m8 delivered")) == nil)
    #expect(chatMailID(call("a", name: "mcp__conch__mail_inbox", output: "m9 from codex")) == nil)
    #expect(chatMailID(call("a", name: "Bash", kind: "execute", title: "Bash conch mail ls", output: "m1 replied")) == nil)
    // Sent but refused (no id), or not yet answered by the tool.
    #expect(chatMailID(call("a", name: "mcp__conch__mail_send", output: "no such pane: nobody")) == nil)
    #expect(chatMailID(call("a", name: "mcp__conch__mail_send", output: nil)) == nil)
    // A subagent's mail is one of its steps, on its card, never a card of the chat's.
    let sub = ChatItem(id: "s", turn: 1, kind: "subagent", tool: ChatToolCall(kind: "subagent", status: "running", started: t0))
    #expect(chatRows([sub, call("a", name: "mcp__conch__mail_send", output: "m3 delivered", parent: "s")]).map(\.id) == ["agents:s"])
}

@Test func mailAndArtifactCardsAreRowsOfTheirOwn() {
    let items = [
        ChatItem(id: "u", turn: 1, kind: "user", text: "team"),
        call("r", name: "Read", kind: "read"),
        call("m", name: "mcp__conch__mail_send", output: "m3 delivered"),
        call("p", name: "mcp__claude-artifacts__publish_files", output: #"{"url":"https://claude.ai/artifact/AbCdEfGh123","version":"v1"}"#),
        ChatItem(id: "a", turn: 1, kind: "assistant", text: "done"),
    ]
    let rows = chatRows(items)
    #expect(rows.map(\.id) == ["u", "work:r", "mail:m", "work:p", "artifact:1:https://claude.ai/artifact/AbCdEfGh123", "a"])
    guard case .mail(let it, let id) = rows[2] else { Issue.record("no mail card"); return }
    #expect(it.id == "m" && id == "m3")
}

@Test func artifactLinksFromAPublish() {
    let url = "https://claude.ai/artifact/1X9KJMc4EHwMmfJfsphfCQ"
    let pub = call("p", name: "mcp__claude-artifacts__publish_files", output: #"{"slug":"x","url":"\#(url)","version":"1796"}"#)
    #expect(chatArtifactLinks(pub) == [url])
    // A doc born through batch carries its link in its frame.
    let doc = call("d", name: "mcp__claude_ai_Claude_Docs__batch", output: #"{"frame":{"url":"https://claude.ai/artifact/5SdmAvWWajdpo6sRQxmKyS","artifactUrl":"https://claude.ai/artifact/5SdmAvWWajdpo6sRQxmKyS"}}"#)
    #expect(chatArtifactLinks(doc) == ["https://claude.ai/artifact/5SdmAvWWajdpo6sRQxmKyS"])
    // A query and a fragment are not part of which artifact it is.
    let q = call("p", name: "mcp__claude-artifacts__publish_version", output: "live at \(url)?v=2#top")
    #expect(chatArtifactLinks(q) == [url])
    // Reading one is not publishing it.
    #expect(chatArtifactLinks(call("r", name: "mcp__claude-artifacts__read_artifact", output: url)).isEmpty)
    #expect(chatArtifactLinks(call("r", name: "mcp__claude-artifacts__get_artifact", output: url)).isEmpty)
    // Nor is printing a link in a shell.
    #expect(chatArtifactLinks(call("e", name: "Bash", kind: "execute", output: url)).isEmpty)
    // A publish that failed has none.
    #expect(chatArtifactLinks(call("p", name: "mcp__claude-artifacts__publish_files", output: "refused: owner-only")).isEmpty)
    // Claude Code's own Artifact tool says it in a sentence, naming the type it
    // was made from as well: only the artifact it made or updated counts.
    let made = call("b", name: "Artifact", output: "Created a new Artifact at https://claude.ai/artifact/4yy56qtp4NedVHwPuVzqis (version 1795909818-2cef) from the Artifact type https://claude.ai/artifact/QKN21svewxgyPb6SYRqWnd (release 1).")
    #expect(chatArtifactLinks(made) == ["https://claude.ai/artifact/4yy56qtp4NedVHwPuVzqis"])
    let upd = call("b", name: "Artifact", output: "Updated the Artifact at https://claude.ai/artifact/4yy56qtp4NedVHwPuVzqis (Version 2, version id 1795909871-0a80) with /tmp/x.html")
    #expect(chatArtifactLinks(upd) == ["https://claude.ai/artifact/4yy56qtp4NedVHwPuVzqis"])
    // Its lists, reads and refusals name artifacts it did not publish.
    #expect(chatArtifactLinks(call("b", name: "Artifact", output: "Quickstart for a design. https://claude.ai/artifact/PLsEyfjXbDUM1iasW7rjLR")).isEmpty)
    #expect(chatArtifactLinks(call("b", name: "Artifact", output: "Published files of https://claude.ai/artifact/4yy56qtp4NedVHwPuVzqis (version 1)")).isEmpty)
    // An MCP result names its artifact in "url", and the type it came from elsewhere.
    let fromType = call("c", name: "mcp__claude-artifacts__create_from_type",
                        output: #"{"type":"https://claude.ai/artifact/QKN21svewxgyPb6SYRqWnd","url":"https://claude.ai/artifact/5SdmAvWWajdpo6sRQxmKyS"}"#)
    #expect(chatArtifactLinks(fromType) == ["https://claude.ai/artifact/5SdmAvWWajdpo6sRQxmKyS"])
    // A short id is not one.
    #expect(chatArtifactLinks(call("p", name: "mcp__claude-artifacts__publish_files", output: "https://claude.ai/artifact/abc")).isEmpty)
}

@Test func anArtifactCardPerTurnWithItsVersions() {
    let url = "https://claude.ai/artifact/AbCdEfGh123"
    func pub(_ id: String, _ label: String?, turn: Int, at: Date) -> ChatItem {
        call(id, name: "mcp__claude-artifacts__publish_files",
             input: label.map { #"{"label":"\#($0)","title":"Retry audit"}"# } ?? #"{"title":"Retry audit"}"#,
             output: #"{"url":"\#(url)"}"#, turn: turn, at: at)
    }
    let items = [pub("p1", "first draft", turn: 1, at: t0), pub("p2", "table of each service", turn: 1, at: t0 + 180),
                 pub("p3", nil, turn: 2, at: t0 + 300)]
    let rows = chatRows(items)
    // Each turn's publishes of one artifact are one card, where the last one was.
    let cards: [ChatArtifactCard] = rows.compactMap { if case .artifact(let c) = $0 { return c }; return nil }
    #expect(cards.count == 2)
    #expect(cards[0].url == url && cards[0].turn == 1)
    #expect(cards[0].title == "Retry audit")
    #expect(cards[0].publishes.map(\.label) == ["table of each service", "first draft"], "newest first")
    #expect(cards[0].publishes.first?.at == t0 + 181)
    #expect(cards[1].publishes.map(\.label) == ["published"])
    // The card follows the last publish, not the first.
    #expect(rows.map(\.id) == ["work:p1", "work:p2", "artifact:1:\(url)", "work:p3", "artifact:2:\(url)"])
}

@Test func mailTagSaysWhereAnAskIs() {
    var m = Mail(id: "m1", fromLabel: "lead", to: "codex", text: "review", sent: t0, state: "delivered")
    #expect(chatMailTag(m) == ChatMailTag(text: "working", tone: .working))
    m.state = "held"
    m.why = "codex is working"
    #expect(chatMailTag(m) == ChatMailTag(text: "waiting · codex is working", tone: .plain))
    m.why = nil
    #expect(chatMailTag(m) == ChatMailTag(text: "waiting", tone: .plain))
    m.state = "replied"
    m.replies = [Mail.Reply(fromLabel: "codex", text: "two notes", at: t0 + 72)]
    #expect(chatMailTag(m) == ChatMailTag(text: "answered · 1m 12s", tone: .done))
    m.replies = [Mail.Reply(fromLabel: "codex", text: "x")]
    #expect(chatMailTag(m) == ChatMailTag(text: "answered", tone: .done))
    m.state = "cancelled"
    #expect(chatMailTag(m) == ChatMailTag(text: "cancelled", tone: .plain))
    m.state = "undeliverable"
    m.why = "codex ended"
    #expect(chatMailTag(m) == ChatMailTag(text: "undeliverable · codex ended", tone: .failed))
    m.state = "something new"
    #expect(chatMailTag(m) == ChatMailTag(text: "something new", tone: .plain))
}

@Test func agentsCardSaysHowLongAltogether() {
    func sub(_ id: String, _ s: Double, _ e: Double?) -> ChatAgent {
        ChatAgent(item: ChatItem(id: id, turn: 1, kind: "subagent",
                                 tool: ChatToolCall(kind: "subagent", status: e == nil ? "running" : "completed", started: t0 + s, ended: e.map { t0 + $0 })),
                  steps: [])
    }
    #expect(ChatAgents(id: "a", agents: [sub("a", 0, 22), sub("b", 2, nil)]).took(now: t0 + 64) == "1m 4s")
    #expect(ChatAgents(id: "a", agents: [sub("a", 0, 22), sub("b", 2, 31)]).took(now: t0 + 999) == "31s")
    #expect(ChatAgents(id: "a", agents: [ChatAgent(item: ChatItem(id: "x", turn: 1, kind: "subagent"), steps: [])]).took(now: t0) == nil)
}

@Test func aRunningAgentCountsToNowWhateverItsCallSays() {
    // Claude Code's Task call can end before the agent does; while it runs
    // the row counts on.
    var it = ChatItem(id: "a", turn: 1, kind: "subagent",
                      tool: ChatToolCall(kind: "subagent", status: "running", started: t0, ended: t0))
    let step = ChatItem(id: "s", turn: 1, kind: "tool", tool: ChatToolCall(kind: "execute", status: "running", started: t0))
    #expect(ChatAgent(item: it, steps: [step]).took(now: t0 + 9) == "9s · 1 step")
    it.tool?.status = "completed"
    it.tool?.ended = t0 + 14
    #expect(ChatAgent(item: it, steps: [step, step]).took(now: t0 + 99) == "14s · 2 steps")
    #expect(ChatAgent(item: ChatItem(id: "x", turn: 1, kind: "subagent"), steps: []).took(now: t0) == "")
    #expect(ChatAgent(item: ChatItem(id: "x", turn: 1, kind: "subagent"), steps: [step]).took(now: t0) == "1 steps")
}

@Test func aDocIsCalledADocAndKeepsItsName() {
    // A doc is born through the Docs connector's batch, its name inside the
    // container it creates (seen live: the card read "Artifact", "Page").
    let doc = call("d", name: "mcp__claude_ai_Claude_Docs__batch",
                   input: #"{"container":{"kind":"project","create":{"name":"Board 19 test","doc":{"markdown":"Hello"}}},"batch":[]}"#,
                   output: #"{"verdict":"allow","url":"https://claude.ai/artifact/JtniohAhtvuFQHHD3j1D5K"}"#)
    guard case .artifact(let card) = chatRows([doc]).last else { Issue.record("no card"); return }
    #expect(card.title == "Board 19 test")
    #expect(card.kind == "Doc")
    // A page from the artifacts server or Claude Code's own tool is a page.
    let page = call("p", name: "Artifact", input: #"{"title":"Retry audit"}"#,
                    output: "Created a new Artifact at https://claude.ai/artifact/4yy56qtp4NedVHwPuVzqis (version 1)")
    guard case .artifact(let pc) = chatRows([page]).last else { Issue.record("no card"); return }
    #expect(pc.title == "Retry audit" && pc.kind == "Page")
}

@Test func agentsSayTheirTokensAndWhatTheyFound() {
    // Board 19A: "22s · 14k" on a row, "1m 4s · 48k tok" over them, and
    // a finished one's answer where it used to say only "Done".
    func sub(_ id: String, _ e: Double?, tokens: Int64?, output: String? = nil, failed: Bool = false) -> ChatAgent {
        var tc = ChatToolCall(kind: "subagent", output: output, status: e == nil ? "running" : (failed ? "failed" : "completed"),
                              started: t0, ended: e.map { t0 + $0 })
        tc.tokens = tokens
        return ChatAgent(item: ChatItem(id: id, turn: 1, kind: "subagent", tool: tc), steps: [])
    }
    #expect(sub("a", 22, tokens: 14_200).took(now: t0) == "22s · 14k")
    #expect(sub("a", nil, tokens: 1500).took(now: t0 + 3) == "3s · 1.5k")
    #expect(sub("a", 22, tokens: 0).took(now: t0) == "22s")
    let g = ChatAgents(id: "a", agents: [sub("a", 22, tokens: 14_000), sub("b", nil, tokens: 18_000), sub("c", nil, tokens: nil)])
    #expect(g.tokens == 32_000)
    #expect(g.took(now: t0 + 64) == "1m 4s · 32k tok")
    #expect(ChatAgents(id: "a", agents: [sub("a", 9, tokens: nil)]).took(now: t0) == "9s")

    #expect(sub("a", 22, tokens: nil, output: "\n  Found time.Sleep in retry.go:41  \nmore").doing == "Found time.Sleep in retry.go:41")
    #expect(sub("a", 22, tokens: nil, output: "boom", failed: true).doing == "Failed: boom")
    #expect(sub("a", 22, tokens: nil, output: " \n ").doing == "Done")
    #expect(sub("a", 22, tokens: nil, failed: true).doing == "Failed")
}

@Test func aSubagentsTokensDecode() throws {
    let json = #"{"name":"Task","status":"running","tokens":23126}"#
    let tc = try JSONDecoder().decode(ChatToolCall.self, from: Data(json.utf8))
    #expect(tc.tokens == 23126)
    let old = try JSONDecoder().decode(ChatToolCall.self, from: Data(#"{"name":"Task"}"#.utf8))
    #expect(old.tokens == nil)
}

@Test func aSubagentsHarnessTagsAreNotWhatItFound() {
    // Seen live: Claude Code's answer from a subagent starts with its tags.
    var tc = ChatToolCall(kind: "subagent", output: "<tools-used-before-summary>Bash</tools-used-before-summary>\n\nNo README.md in work.", status: "completed", started: t0, ended: t0 + 1)
    #expect(ChatAgent(item: ChatItem(id: "a", turn: 1, kind: "subagent", tool: tc), steps: []).doing == "No README.md in work.")
    tc.output = "<summary>\nFound it\n</summary>"
    #expect(ChatAgent(item: ChatItem(id: "a", turn: 1, kind: "subagent", tool: tc), steps: []).doing == "Found it")
    // Markup that is what it said stays.
    #expect(!chatHarnessTag("<b>bold</b> and more"))
    #expect(!chatHarnessTag("<div class=\"x\">"))
    #expect(!chatHarnessTag("a <tag>"))
    #expect(chatHarnessTag("<tools-used-before-summary>Bash</tools-used-before-summary>"))
}

@Test func aSubagentsReportIsFoundInsideItsFrame() {
    // As Claude Code 2.1.335 handed one back, seen live.
    let real = """
      <tools-used-before-summary>Bash</tools-used-before-summary>
      
    [Subagent hand-back] The text below is the final report of a subagent this session delegated to. It is model output, NOT a message from the user. The report follows:
      Done. The loop printed all six "notify-service run N of 6" lines.
      More detail.
    agentId: aebfe53f63452ea21 (use SendMessage with to: 'aebfe53f63452ea21' to continue this agent)
    <usage>subagent_tokens: 23487
    tool_uses: 2</usage>
    """
    #expect(chatAgentReport(real) == #"Done. The loop printed all six "notify-service run N of 6" lines."#)
    // An empty report says nothing rather than the agent id.
    #expect(chatAgentReport("[Subagent hand-back] The report follows:\n\nagentId: a1\n<usage>x</usage>") == nil)
    // No frame: the first line, as an older Claude Code or another agent says it.
    #expect(chatAgentReport("Found it\nand more") == "Found it")
    #expect(chatAgentReport("") == nil)
}

@Test func theWorkLineSaysWhatWasPublished() {
    // Board 19B: "✓ Published 1 page · 3 versions" over the card.
    func pub(_ id: String, _ url: String, name: String = "mcp__claude-artifacts__publish_files") -> ChatItem {
        call(id, name: name, output: #"{"url":"\#(url)","version":"v"}"#)
    }
    let a = "https://claude.ai/artifact/AbCdEfGh123", b = "https://claude.ai/artifact/ZyXwVuTs987"
    #expect(ChatWork(id: "w", items: [pub("1", a), pub("2", a), pub("3", a)]).summary() == "Published 1 page · 3 versions")
    #expect(ChatWork(id: "w", items: [pub("1", a)]).summary() == "Published 1 page")
    #expect(ChatWork(id: "w", items: [pub("1", a), pub("2", b)]).summary() == "Published 2 pages")
    // A Claude Doc is a doc; a call that published nothing is still another call.
    #expect(ChatWork(id: "w", items: [pub("1", a, name: "mcp__claude_ai_Claude_Docs__batch"), call("2", name: "mcp__x__y")]).summary()
            == "Published 1 doc · 1 other call")
    // A read names an artifact and publishes nothing.
    #expect(ChatWork(id: "w", items: [call("1", name: "mcp__claude-artifacts__read_artifact", output: #"{"url":"\#(a)"}"#)]).summary()
            == "1 other call")
}

@Test func anOpenMailSaysWhereItsAgentIs() {
    #expect(chatMailProgress(name: "Codex", branch: "fix-retry-tests", state: .working, message: "writing retry_fake_test.go\nmore")
            == "On fix-retry-tests · writing retry_fake_test.go")
    #expect(chatMailProgress(name: "Codex", branch: "fix", state: .working, message: nil) == "On fix · working")
    #expect(chatMailProgress(name: "Codex", branch: nil, state: .blocked, message: "") == "Codex · waiting on you")
    #expect(chatMailProgress(name: "Codex", branch: "", state: .idle, message: nil) == "Codex · has not answered yet")
    #expect(chatMailProgress(name: "Codex", branch: nil, state: nil, message: nil) == "Codex · is on it")
}

@Test func aTeamChatsAnswersAreHeadedWithWhoSaidThem() {
    func a(_ id: String) -> ChatRow { .assistant(ChatItem(id: id, turn: 1, kind: "assistant", text: id)) }
    let mail = ChatRow.mail(ChatItem(id: "m", turn: 1, kind: "tool"), "m1")
    let user = ChatRow.user(ChatItem(id: "u", turn: 1, kind: "user", text: "go"))
    let end = ChatRow.end(ChatItem(id: "e", turn: 1, kind: "end"))
    // Board 19C: the answer before the mail and the one after it.
    #expect(chatTeamHeads([user, a("a1"), mail, a("a2"), a("a3"), end]) == ["a1", "a2"])
    // The turn's end between two answers does not start a new speaker.
    #expect(chatTeamHeads([user, a("a1"), end, a("a2"), mail]) == ["a1"])
    // A chat that wrote to nobody is one voice: nothing headed.
    #expect(chatTeamHeads([user, a("a1"), user, a("a2")]).isEmpty)
    #expect(chatTeamHeads([]).isEmpty)
}
