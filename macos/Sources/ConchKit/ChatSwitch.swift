import Foundation

// Switching agents in a chat (#428, the mock's screens 7–11): which
// agents the composer's pill offers, the moving card's steps, the
// character that carries the conversation, and which answers say who
// gave them once a chat has changed hands.

public struct ChatSwitchTarget: Equatable, Sendable {
    public var name: String
    public var title: String
    public var detail: String
    public var current: Bool
    /// Why it cannot be chosen; nil when it can.
    public var why: String?
}

/// The agents a chat can be carried to, the one it runs first, then those
/// it can go to, then those it cannot with why. Agents not installed are
/// left out: they are installed from the agent menu, not here.
public func chatSwitchTargets(_ agents: [AgentAvailability], current: String) -> [ChatSwitchTarget] {
    var now: [ChatSwitchTarget] = [], can: [ChatSwitchTarget] = [], cannot: [ChatSwitchTarget] = []
    for a in agents where a.installed || a.name == current {
        let title = agentTitle(a.name, among: agents)
        if a.name == current {
            now.append(ChatSwitchTarget(name: a.name, title: title, detail: "this one", current: true, why: nil))
            continue
        }
        if a.chat == nil {
            cannot.append(ChatSwitchTarget(name: a.name, title: title, detail: "", current: false,
                                           why: a.noChat ?? "\(title) runs in its terminal only"))
        } else if a.switchTo == "never" {
            cannot.append(ChatSwitchTarget(name: a.name, title: title, detail: "", current: false,
                                           why: "conch can't carry a conversation to \(title)"))
        } else {
            let over = a.chat == "acp" ? "as a chat over ACP" : "as a chat"
            let how = a.switchTo == "handoff" ? "gets a summary of the conversation" : "resumes the whole conversation"
            can.append(ChatSwitchTarget(name: a.name, title: title, detail: over + " · " + how, current: false, why: nil))
        }
    }
    return now + can + cannot
}

/// The strip over the box while a switch waits: for the turn, or for the
/// background commands the agent left running — said as the server says.
public func chatSwitchWaiting(to: String, waits: [String]) -> String {
    let jobs = waits.first { $0.contains("background command") }
    if let jobs, !waits.contains("the turn to end") {
        return "Switching to \(to) once its \(jobs.components(separatedBy: ",").first ?? jobs) end — the conversation goes with it."
    }
    return "Switching to \(to) when this turn ends — the conversation goes with it."
}

/// A switch on its way, as the chat shows it.
public struct ChatMove: Equatable, Sendable {
    public var from: String
    public var to: String
    public var began: Date
    /// Waiting for the turn to end.
    public var pending: Bool
    /// The server said it switched (agent.switched).
    public var switched = false
    /// Handed over as a summary rather than the whole conversation.
    public var handoff = false
    public init(from: String, to: String, began: Date, pending: Bool) {
        self.from = from
        self.to = to
        self.began = began
        self.pending = pending
    }
}

/// How many of the four steps are done: the turn ended, the conversation
/// written for the new agent, the new agent there, and it picking up.
public func chatMoveDone(_ m: ChatMove, state: ChatSessionState, pickedUp: Bool) -> Int {
    if m.pending { return 0 }
    if !m.switched { return 1 }
    guard state.agent == m.to, state.attached == true else { return 2 }
    return pickedUp ? 4 : 3
}

public func chatMoveLabels(from: String, to: String, handoff: Bool = false) -> [String] {
    ["\(from)'s turn ended",
     handoff ? "A summary written for \(to)" : "Written as a \(to) session, read back",
     "\(to) started in this pane",
     "\(to) picking up where it was"]
}

/// Who carries the conversation across while a chat switches.
public enum ChatCharacter: String, CaseIterable, Sendable {
    case crab, octopus, turtle, pufferfish, snail, bot

    public var title: String {
        switch self {
        case .crab: "Hermit Crab"
        case .octopus: "Octopus"
        case .turtle: "Turtle"
        case .pufferfish: "Pufferfish"
        case .snail: "Snail"
        case .bot: "Courier Bot"
        }
    }

    public var blurb: String {
        switch self {
        case .crab: "moves house, scroll on its back"
        case .octopus: "swims it over, tentacles waving"
        case .turtle: "slow and sure, for the long ones"
        case .pufferfish: "puffs up when a step lands"
        case .snail: "brings its own house, repainted"
        case .bot: "for those who'd rather not have the sea"
        }
    }
}

/// The character chosen in Settings; "surprise" a different one each time.
public func chatCharacter(_ setting: String?, seed: Int) -> ChatCharacter {
    if setting == "surprise" { return ChatCharacter.allCases[abs(seed) % ChatCharacter.allCases.count] }
    return setting.flatMap(ChatCharacter.init(rawValue:)) ?? .crab
}

/// Once a chat has changed hands, the answers that say who gave them: the
/// first of each agent's run, by item id. None in a chat never switched.
public func chatAgentMarks(_ items: [ChatItem], current: String?) -> [String: String] {
    guard items.contains(where: { $0.kind == "note" && $0.meta?["switch"] == "true" }) else { return [:] }
    var out: [String: String] = [:]
    var last: String?
    for it in items where it.kind == "assistant" {
        guard let who = it.meta?["agent"] ?? current else { continue }
        if who != last { out[it.id] = who }
        last = who
    }
    return out
}
