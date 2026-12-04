import Foundation
import Testing
@testable import ConchKit

@Test func aTerminalSessionFlipsAtOnce() {
    // Its own interface and the chat read from it: busy or not, no restart.
    #expect(chatTerminalStep(chatSession: false, showingLog: false, busy: true, hasSession: true) == .flip)
    #expect(chatTerminalStep(chatSession: false, showingLog: false, busy: false, hasSession: false) == .flip)
}

@Test func aChatSessionGoesOnInTheAgentsOwnTerminal() {
    // Not conch chat's log: the agent's terminal, on the same conversation.
    #expect(chatTerminalStep(chatSession: true, showingLog: false, busy: false, hasSession: true) == .continueInTerminal)
    // Mid-turn it waits for the turn to end rather than cut it off.
    #expect(chatTerminalStep(chatSession: true, showingLog: false, busy: true, hasSession: true) == .afterTurn)
    // With no conversation yet there is nothing to resume.
    #expect(chatTerminalStep(chatSession: true, showingLog: false, busy: false, hasSession: false) == .noSessionYet)
}

@Test func theLogGoesBackToTheChat() {
    #expect(chatTerminalStep(chatSession: true, showingLog: true, busy: true, hasSession: true) == .leaveLog)
}

@Test func aMessageJustSentIsPartOfTheTurn() {
    // Sent, the server not yet saying it works: still a turn, so ⌘⇧J waits.
    var w = ChatTurnWatch()
    let t0 = Date(timeIntervalSince1970: 1000)
    #expect(!w.inTurn(stateBusy: false, now: t0))
    w.sent(at: t0)
    #expect(w.inTurn(stateBusy: false, now: t0.addingTimeInterval(1.5)))
    // The server says it works, then that it is done: the turn has ended.
    w.saw(busy: true)
    #expect(w.inTurn(stateBusy: true, now: t0.addingTimeInterval(3)))
    w.saw(busy: false)
    #expect(!w.inTurn(stateBusy: false, now: t0.addingTimeInterval(9)))
}

@Test func aSendThatNeverStartsATurnIsForgotten() {
    var w = ChatTurnWatch()
    let t0 = Date(timeIntervalSince1970: 1000)
    w.sent(at: t0)
    w.failed()
    #expect(!w.inTurn(stateBusy: false, now: t0))
    // Never failed, never seen working: not held for ever.
    w.sent(at: t0)
    #expect(!w.inTurn(stateBusy: false, now: t0.addingTimeInterval(ChatTurnWatch.patience + 1)))
}

// Continue as Chat closes the agent's terminal: in the middle of a turn
// that cut off whatever it was running (seen live, a command left
// "running" under a "Worked for" line), so it waits for the turn.
@Test func continueAsChatWaitsForTheTurn() {
    #expect(continueAsChatStep(busy: false, hasSession: true) == .now)
    #expect(continueAsChatStep(busy: true, hasSession: true) == .afterTurn)
    #expect(continueAsChatStep(busy: false, hasSession: false) == .noSessionYet)
    #expect(continueAsChatStep(busy: true, hasSession: false) == .noSessionYet)
}

// Continuing as the other kind keeps the pane's name: a chat titles itself
// from the first message it reads, which in a long or compacted
// conversation is any message at all ("done?", seen live).
@Test func continuedPaneKeepsItsName() {
    let agent = AgentStatus(name: "claude", state: .idle)
    // A name given by hand stays as given.
    var p = PaneInfo(id: "p3", name: "reviewer", agent: agent)
    p.customName = true
    p.title = "✳ Something else"
    #expect(continuedName(p) == "reviewer")
    // The title the agent set, without its spinner mark.
    p = PaneInfo(id: "p3", name: "claude", agent: agent)
    p.title = "✳ Agent chat settings"
    #expect(continuedName(p) == "Agent chat settings")
    p.title = "⠂ Fix the login flake"
    #expect(continuedName(p) == "Fix the login flake")
    // Only the agent's own default name, or nothing but a mark: nothing
    // to keep, so the new pane names itself.
    p.title = nil
    #expect(continuedName(p) == nil)
    p.title = "✳ "
    #expect(continuedName(p) == nil)
}
