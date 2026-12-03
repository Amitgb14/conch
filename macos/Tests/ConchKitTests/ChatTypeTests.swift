import Foundation
import Testing
@testable import ConchKit

// Board 18: Agent Chat's type and its command cards.

@Test func chatFaceIsGeistWhereBundled() {
    let both: Set<String> = ["Geist", "Geist Mono"]
    #expect(chatFace(monospaced: false, terminalStyle: false, available: both) == "Geist")
    #expect(chatFace(monospaced: true, terminalStyle: false, available: both) == "Geist Mono")
    // The Terminal style is monospace everywhere, the chat's prose too.
    #expect(chatFace(monospaced: false, terminalStyle: true, available: both) == "Geist Mono")
    // Not bundled (swift run, an older bundle): the system's faces.
    #expect(chatFace(monospaced: false, terminalStyle: false, available: []) == nil)
    #expect(chatFace(monospaced: true, terminalStyle: false, available: ["Geist"]) == nil)
    #expect(chatFace(monospaced: false, terminalStyle: false, available: ["Geist Mono"]) == nil)
}

@Test func chatTypeScale() {
    // Prose 15, code 13, the lines about the work 12.5, a badge 11.
    #expect(ChatType.body == 15 && ChatType.code == 13 && ChatType.meta == 12.5 && ChatType.badge == 11)
    #expect(ChatType.column == 720)
    // Line height as a multiple, turned into the extra spacing SwiftUI wants.
    #expect(ChatType.spacing(size: 15, lineHeight: 1.65) == 9.75)
    #expect(ChatType.spacing(size: 13, lineHeight: 1.6) == 7.8)
    #expect(ChatType.spacing(size: 13, lineHeight: 1) == 0)
}

@Test func chatExitCodeFromItsOutput() {
    #expect(chatExitCode("Exit code 1\n--- FAIL: TestLogin") == 1)
    #expect(chatExitCode("Exit code 127") == 127)
    #expect(chatExitCode("  Exit code 2\nx") == 2)
    #expect(chatExitCode("ok  internal/auth") == nil)
    #expect(chatExitCode("") == nil)
    #expect(chatExitCode("Exit code") == nil)
    #expect(chatExitCode("Exit code abc") == nil)
    // Only the first line says it: a test printing the words later is not one.
    #expect(chatExitCode("running\nExit code 3") == nil)
    // The line the card already says is not printed twice.
    #expect(chatCommandOutput("Exit code 1\n--- FAIL: TestLogin\nFAIL") == "--- FAIL: TestLogin\nFAIL")
    #expect(chatCommandOutput("Exit code 1") == "")
    #expect(chatCommandOutput("ok") == "ok")
}

@Test func chatOutputLineTones() {
    #expect(chatOutputTone("--- FAIL: TestLoginRetry (1.02s)") == .fail)
    #expect(chatOutputTone("FAIL   internal/auth   3.204s") == .fail)
    #expect(chatOutputTone("error: cannot find module") == .fail)
    #expect(chatOutputTone("Error: boom") == .fail)
    #expect(chatOutputTone("panic: nil map") == .fail)
    #expect(chatOutputTone("ok   internal/auth   4.1s") == .pass)
    #expect(chatOutputTone("PASS") == .pass)
    #expect(chatOutputTone("    retry_test.go:41: attempt 2 at 1.0s") == .plain)
    #expect(chatOutputTone("") == .plain)
    // A word inside a line is not a verdict.
    #expect(chatOutputTone("checking for errors in okay files") == .plain)
}

@Test func chatCommandStatusLine() {
    let t0 = Date(timeIntervalSince1970: 1000)
    let ok = ChatToolCall(kind: "execute", output: "ok", status: "completed", started: t0, ended: t0 + 41)
    #expect(chatCommandStatus(ok) == ChatCommandStatus(text: "✓ 41s", tone: .pass))
    let bad = ChatToolCall(kind: "execute", output: "Exit code 1\nFAIL", status: "failed", started: t0, ended: t0 + 3.2)
    #expect(chatCommandStatus(bad) == ChatCommandStatus(text: "exit 1 · 3.2s", tone: .fail))
    let badNoCode = ChatToolCall(kind: "execute", output: "boom", status: "failed", started: t0, ended: t0 + 2)
    #expect(chatCommandStatus(badNoCode) == ChatCommandStatus(text: "failed · 2s", tone: .fail))
    let running = ChatToolCall(kind: "execute", status: "running", started: t0)
    #expect(chatCommandStatus(running, now: t0 + 42) == ChatCommandStatus(text: "running 42s", tone: .plain))
    // No times: just the outcome.
    #expect(chatCommandStatus(ChatToolCall(kind: "execute", status: "completed")) == ChatCommandStatus(text: "✓", tone: .pass))
    #expect(chatCommandStatus(ChatToolCall(kind: "execute", status: "running")) == ChatCommandStatus(text: "running", tone: .plain))
    // Under a second is said as such, not as 0s.
    let quick = ChatToolCall(kind: "execute", status: "completed", started: t0, ended: t0 + 0.3)
    #expect(chatCommandStatus(quick).text == "✓ <1s")
}

@Test func commandsAreCardsOnlyAtTheTop() {
    let t0 = Date(timeIntervalSince1970: 1000)
    func tool(_ id: String, _ kind: String, parent: String? = nil) -> ChatItem {
        var it = ChatItem(id: id, turn: 1, kind: "tool", tool: ChatToolCall(name: "Bash", title: "Bash go test", kind: kind, status: "completed", started: t0, ended: t0 + 1))
        it.parent = parent
        return it
    }
    // Two commands in a row are two cards; reading around them stays folded.
    let rows = chatRows([tool("r1", "read"), tool("c1", "execute"), tool("c2", "execute"), tool("r2", "search")])
    #expect(rows.map(\.id) == ["work:r1", "c1", "c2", "work:r2"])
    // Only commands: no empty work line.
    #expect(chatRows([tool("c1", "execute")]).map(\.id) == ["c1"])
    // A subagent's command is one of its steps, on its card, never a card in the chat.
    let sub = ChatItem(id: "s1", turn: 1, kind: "subagent", tool: ChatToolCall(kind: "subagent", status: "running", started: t0))
    let inner = tool("c3", "execute", parent: "s1")
    let r2 = chatRows([sub, inner])
    #expect(r2.map(\.id) == ["agents:s1"])
    guard case .agents(let g) = r2[0] else { Issue.record("no agents card"); return }
    #expect(g.agents[0].steps.map(\.id) == ["c3"])
}

@Test func workSummarySaysTheCountsOnceDone() {
    let t0 = Date(timeIntervalSince1970: 1000)
    func it(_ id: String, _ kind: String, status: String = "completed") -> ChatItem {
        ChatItem(id: id, turn: 1, kind: "tool", tool: ChatToolCall(kind: kind, status: status, started: t0, ended: status == "running" ? nil : t0 + 5))
    }
    #expect(ChatWork(id: "a", items: [it("a", "read"), it("b", "search")]).summary() == "Read 1 file · searched once")
    // Nothing to count: how long, as before.
    #expect(ChatWork(id: "a", items: [ChatItem(id: "x", turn: 1, kind: "tool", tool: ChatToolCall(status: "completed", started: t0, ended: t0 + 5))]).summary() == "1 other call")
    #expect(ChatWork(id: "a", items: []).summary() == "Worked")
    // While it works it still says for how long.
    #expect(ChatWork(id: "a", items: [it("a", "read", status: "running")]).summary(now: t0 + 9) == "Working for 9s · read 1 file")
}
