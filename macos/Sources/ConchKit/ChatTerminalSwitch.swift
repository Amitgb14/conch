import Foundation

/// What ⌘⇧J (and the Terminal / Chat button) does with an agent's pane.
///
/// A Terminal session is the agent's own interface; its chat is a reading
/// of the same conversation, so the two flip at once. A Chat session has
/// no interface of its own to flip to — the agent runs behind conch chat,
/// whose terminal is only conch's log of it — so going to the terminal
/// means continuing the conversation in the agent's own terminal, in the
/// same place, which from then on flips like any Terminal session. That
/// restarts the agent, so never in the middle of a turn.
public enum ChatTerminalStep: Equatable, Sendable {
    /// Show the other of a Terminal session's terminal and chat.
    case flip
    /// Leave conch chat's log for the chat.
    case leaveLog
    /// Continue the Chat session in the agent's own terminal, in place.
    case continueInTerminal
    /// The same, once the turn it is in ends.
    case afterTurn
    /// It has not said which conversation it is in, so there is nothing
    /// to resume yet.
    case noSessionYet
}

public func chatTerminalStep(chatSession: Bool, showingLog: Bool, busy: Bool, hasSession: Bool) -> ChatTerminalStep {
    guard chatSession else { return .flip }
    if showingLog { return .leaveLog }
    if !hasSession { return .noSessionYet }
    return busy ? .afterTurn : .continueInTerminal
}

/// What Continue as Chat does with a Terminal session.
public enum ContinueAsChatStep: Equatable, Sendable {
    /// Continue it as a chat now: its terminal closes.
    case now
    /// The same once its turn ends: closing the terminal mid-turn cuts off
    /// whatever it is running.
    case afterTurn
    /// It has not said which conversation it is in yet.
    case noSessionYet
}

public func continueAsChatStep(busy: Bool, hasSession: Bool) -> ContinueAsChatStep {
    if !hasSession { return .noSessionYet }
    return busy ? .afterTurn : .now
}

/// Whether a chat is in a turn as far as ⌘⇧J is concerned: the server
/// says so only once the agent starts, so a message just sent counts too —
/// switching then restarted the agent and lost the message (seen live).
public struct ChatTurnWatch: Equatable, Sendable {
    /// How long a sent message counts without the server saying it works.
    public static let patience: TimeInterval = 20
    private var sentAt: Date?

    public init() {}

    public mutating func sent(at t: Date) { sentAt = t }
    /// The send was refused.
    public mutating func failed() { sentAt = nil }
    /// A batch said whether it works: once it does, the server speaks for the turn.
    public mutating func saw(busy: Bool) { if busy { sentAt = nil } }

    public func inTurn(stateBusy: Bool, now: Date) -> Bool {
        if stateBusy { return true }
        guard let s = sentAt else { return false }
        return now.timeIntervalSince(s) < Self.patience
    }
}

/// The name a pane continued as the other kind keeps: its own given by
/// hand, else the title its agent set (without the spinner mark before
/// it), else none — the agent's default name, which the new pane has
/// anyway. A chat otherwise titles itself from the first message it reads.
public func continuedName(_ p: PaneInfo) -> String? {
    if p.customName == true { return p.name.isEmpty ? nil : p.name }
    guard p.agent != nil, let t = p.title else { return nil }
    let name = String(t.drop { !($0.isLetter || $0.isNumber) }).trimmingCharacters(in: .whitespaces)
    return name.isEmpty ? nil : name
}
