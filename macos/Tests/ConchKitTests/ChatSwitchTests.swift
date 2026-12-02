import Foundation
import Testing
@testable import ConchKit

private func agent(_ name: String, chat: String?, noChat: String? = nil, switchTo: String? = "native", installed: Bool = true) -> AgentAvailability {
    var a = AgentAvailability(name: name, installed: installed, switchTo: switchTo)
    a.chat = chat
    a.noChat = noChat
    return a
}

@Test func chatSwitchTargetsOfferOnlyChats() {
    let agents = [agent("qwen", chat: nil, noChat: "conch speaks no protocol of Qwen Code's: it runs in its terminal"),
                  agent("gemini", chat: "acp", switchTo: "handoff"),
                  agent("codex", chat: "codex"),
                  agent("claude", chat: "claude"),
                  agent("goose", chat: "acp", switchTo: "native", installed: false),
                  agent("cline", chat: "acp", switchTo: "never")]
    let t = chatSwitchTargets(agents, current: "claude")
    // The one it runs, those it can go to, those it cannot: each in the server's order.
    #expect(t.map(\.name) == ["claude", "gemini", "codex", "qwen", "cline"])
    #expect(t[0].current && t[0].why == nil)
    #expect(t[1].detail == "as a chat over ACP · gets a summary of the conversation" && t[1].why == nil)
    #expect(t[2].detail == "as a chat · resumes the whole conversation")
    #expect(t[3].why == "conch speaks no protocol of Qwen Code's: it runs in its terminal")
    #expect(t[4].why?.hasPrefix("conch can't carry a conversation to ") == true)
    // Nothing to switch to: only itself.
    #expect(chatSwitchTargets([agent("claude", chat: "claude")], current: "claude").count == 1)
}

@Test func chatMoveStepsFollowTheSwitch() {
    var st = ChatSessionState(state: "idle")
    st.agent = "claude"
    st.attached = true
    var m = ChatMove(from: "claude", to: "codex", began: Date(), pending: true)
    #expect(chatMoveDone(m, state: st, pickedUp: false) == 0)
    m.pending = false
    #expect(chatMoveDone(m, state: st, pickedUp: false) == 1)
    m.switched = true
    #expect(chatMoveDone(m, state: st, pickedUp: false) == 2)
    st.agent = "codex"
    st.attached = false
    #expect(chatMoveDone(m, state: st, pickedUp: false) == 2)
    st.attached = true
    #expect(chatMoveDone(m, state: st, pickedUp: false) == 3)
    #expect(chatMoveDone(m, state: st, pickedUp: true) == 4)
    #expect(chatMoveLabels(from: "Claude Code", to: "Codex") == ["Claude Code's turn ended", "Written as a Codex session, read back", "Codex started in this pane", "Codex picking up where it was"])
    #expect(chatMoveLabels(from: "Claude Code", to: "Gemini CLI", handoff: true)[1] == "A summary written for Gemini CLI")
}

@Test func chatSwitchWaitingSaysWhatFor() {
    #expect(chatSwitchWaiting(to: "Codex", waits: ["the turn to end"]) == "Switching to Codex when this turn ends — the conversation goes with it.")
    #expect(chatSwitchWaiting(to: "Codex", waits: ["2 background command(s), up to 10m0s: npm run dev; pytest"])
            == "Switching to Codex once its 2 background command(s) end — the conversation goes with it.")
    #expect(chatSwitchWaiting(to: "Codex", waits: []).contains("when this turn ends"))
}

@Test func chatCharactersAndSurprise() {
    #expect(chatCharacter("octopus", seed: 0) == .octopus)
    #expect(chatCharacter(nil, seed: 3) == .crab)
    #expect(chatCharacter("nonsense", seed: 3) == .crab)
    #expect(chatCharacter("surprise", seed: 7) == ChatCharacter.allCases[7 % ChatCharacter.allCases.count])
    #expect(ChatCharacter.allCases.map(\.title) == ["Hermit Crab", "Octopus", "Turtle", "Pufferfish", "Snail", "Courier Bot"])
}

@Test func chatAgentMarksOnlyAfterASwitch() {
    var a1 = ChatItem(id: "a1", turn: 1, kind: "assistant", text: "hi")
    a1.meta = ["agent": "claude"]
    var a2 = ChatItem(id: "a2", turn: 2, kind: "assistant", text: "more")
    a2.meta = ["agent": "claude"]
    var note = ChatItem(id: "n", turn: 2, kind: "note", text: "Switched")
    note.meta = ["switch": "true", "from": "claude", "to": "codex"]
    let a3 = ChatItem(id: "a3", turn: 3, kind: "assistant", text: "codex here")
    let a4 = ChatItem(id: "a4", turn: 4, kind: "assistant", text: "again")
    // No switch: no marks.
    #expect(chatAgentMarks([a1, a2], current: "claude").isEmpty)
    // A mark on the first answer of each agent's run.
    #expect(chatAgentMarks([a1, a2, note, a3, a4], current: "codex") == ["a1": "claude", "a3": "codex"])
}
