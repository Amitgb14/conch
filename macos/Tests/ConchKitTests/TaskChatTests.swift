import Testing
@testable import ConchKit

// A task from the app opens as its agent's new sessions do: a chat when
// the agent's preference is Chat, it has a chat mode, and the machine's
// conch can start a task as one — otherwise a terminal, saying why when
// Chat was wanted.
struct TaskChatTests {
    private func agent(opensAs: String?, chat: String?, noChat: String? = nil) -> AgentAvailability {
        var a = AgentAvailability(name: "claude", label: "Claude Code", installed: true)
        a.opensAs = opensAs
        a.chat = chat
        a.noChat = noChat
        return a
    }
    private let caps = ["chat.v1", "chat.task.v1"]

    @Test func chatWhenEverythingSaysSo() {
        #expect(taskChat(agent(opensAs: "chat", chat: "claude"), capabilities: caps, machineName: "This Mac") == TaskChat(chat: true, why: nil))
    }

    @Test func terminalByPreference() {
        #expect(taskChat(agent(opensAs: "terminal", chat: "claude"), capabilities: caps, machineName: "This Mac") == TaskChat(chat: false, why: nil))
        #expect(taskChat(agent(opensAs: nil, chat: "claude"), capabilities: caps, machineName: "This Mac") == TaskChat(chat: false, why: nil))
        #expect(taskChat(nil, capabilities: caps, machineName: "This Mac") == TaskChat(chat: false, why: nil))
    }

    @Test func terminalSayingWhy() {
        let old = taskChat(agent(opensAs: "chat", chat: "claude"), capabilities: ["chat.v1"], machineName: "busybox")
        #expect(!old.chat && old.why?.contains("busybox") == true && old.why?.contains("terminal") == true)
        #expect(!taskChat(agent(opensAs: "chat", chat: "claude"), capabilities: nil, machineName: "busybox").chat)
        let none = taskChat(agent(opensAs: "chat", chat: nil, noChat: "it has no protocol"), capabilities: caps, machineName: "This Mac")
        #expect(!none.chat && none.why?.contains("it has no protocol") == true)
    }

    @Test func theCommandTakesChat() {
        let a = taskArgs(dir: "/c", prompt: "x", agent: "claude", branch: "", issue: 4, when: "", chat: true)
        #expect(a == ["task", "-cwd", "/c", "-agent", "claude", "-chat", "-issue", "4", "x"])
        #expect(!taskArgs(dir: "/c", prompt: "x", agent: "claude", branch: "", issue: nil, when: "").contains("-chat"))
    }
}

// A save in Settings that changes an agent's Opens as asks the server for
// its agents again: what a new session and a new task follow is read from
// there, and was kept from when the app connected.
@Test func opensAsChangedBySettings() {
    let before: [String: JSONValue] = ["agents": .object(["opens_as": .object(["opencode": .string("chat")])]), "ui": .object(["theme": .string("conch")])]
    #expect(savedOpensAsChanged(before, ["agents": .object(["opens_as": .object(["opencode": .string("terminal")])])]))
    #expect(savedOpensAsChanged(before, [:]))
    #expect(savedOpensAsChanged([:], ["agents": .object(["opens_as": .object(["claude": .string("chat")])])]))
    #expect(!savedOpensAsChanged(before, ["agents": .object(["opens_as": .object(["opencode": .string("chat")])]), "ui": .object(["theme": .string("meadow")])]))
    #expect(!savedOpensAsChanged([:], [:]))
}
