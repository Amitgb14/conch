import Foundation

// Mail between agents (mail.v1, internal/server/mail.go): a message the
// server keeps for an agent and types in when its turn has ended. The Mail
// tab lists a project's, says what each is waiting for, and lets the
// person deliver one now, cancel it, answer it or send one of their own.
// What can be decided without AppKit is here.

public let mailCapability = "mail.v1"

/// One message, as the server sends it (proto.Mail).
public struct Mail: Decodable, Equatable, Sendable, Identifiable {
    public struct Reply: Decodable, Equatable, Sendable {
        public var from: String?
        public var fromLabel: String
        public var text: String
        public var at: Date?
        /// Taken from the agent's answer when its turn ended, rather than
        /// sent with conch mail reply; read off its screen when Screen.
        public var answer: Bool?
        public var screen: Bool?

        enum CodingKeys: String, CodingKey {
            case from, text, at, answer, screen
            case fromLabel = "from_label"
        }

        public init(from: String? = nil, fromLabel: String, text: String, at: Date? = nil, answer: Bool? = nil, screen: Bool? = nil) {
            self.from = from
            self.fromLabel = fromLabel
            self.text = text
            self.at = at
            self.answer = answer
            self.screen = screen
        }

        /// What the tab calls it: who it is from, and how conch got it.
        public var heading: String {
            if screen == true { return "Answer from \(fromLabel), read off its screen" }
            if answer == true { return "Answer from \(fromLabel)" }
            return "Reply from \(fromLabel)"
        }
    }

    public var id: String
    /// The sending pane; nil or empty for the person.
    public var from: String?
    public var fromLabel: String
    /// The address as the sender wrote it.
    public var to: String
    /// The recipient pane, once known.
    public var pane: String?
    public var run: String?
    public var task: String?
    public var text: String
    public var sent: Date?
    public var waitUntil: Date?
    public var state: String
    public var why: String?
    public var delivered: Date?
    public var unconfirmed: Bool?
    public var replies: [Reply]?
    public var replyTaken: Bool?
    public var replyDelivered: Bool?
    /// The recipient's turn whose answer comes back, while it is awaited.
    public var turn: Int?

    enum CodingKeys: String, CodingKey {
        case id, from, to, pane, run, task, text, sent, state, why, delivered, unconfirmed, replies, turn
        case fromLabel = "from_label"
        case waitUntil = "wait_until"
        case replyTaken = "reply_taken"
        case replyDelivered = "reply_delivered"
    }

    public init(id: String, from: String? = nil, fromLabel: String = "you", to: String, pane: String? = nil,
                run: String? = nil, task: String? = nil, text: String, sent: Date? = nil, waitUntil: Date? = nil,
                state: String = Mail.held, why: String? = nil, delivered: Date? = nil, unconfirmed: Bool? = nil,
                replies: [Reply]? = nil) {
        self.id = id
        self.from = from
        self.fromLabel = fromLabel
        self.to = to
        self.pane = pane
        self.run = run
        self.task = task
        self.text = text
        self.sent = sent
        self.waitUntil = waitUntil
        self.state = state
        self.why = why
        self.delivered = delivered
        self.unconfirmed = unconfirmed
        self.replies = replies
    }

    public static let held = "held"
    public static let deliveredState = "delivered"
    public static let replied = "replied"
    public static let cancelled = "cancelled"
    public static let undeliverable = "undeliverable"

    public var isHeld: Bool { state == Mail.held }
    /// Still to be delivered or answered.
    public var isOpen: Bool { state == Mail.held || state == Mail.deliveredState }
    /// Sent by the person rather than an agent.
    public var fromPerson: Bool { (from ?? "").isEmpty }
    /// For the person rather than an agent.
    public var toPerson: Bool { to == "you" }
    /// The sender waits for a reply now.
    public func waiting(at now: Date) -> Bool { isOpen && (mailDate(waitUntil).map { $0 > now } ?? false) }
    /// The order the panel lists: by number, as the server gave them.
    public var number: Int { Int(id.dropFirst()) ?? 0 }
}

public struct MailList: Decodable, Sendable {
    public var mail: [Mail]?
}

/// A date the server set: Go writes an unset one as year 1, which an
/// older server still sends.
public func mailDate(_ d: Date?) -> Date? {
    guard let d, d.timeIntervalSince1970 > 0 else { return nil }
    return d
}

/// The Mail tab's key in the layout: "mail|machine|project".
public func mailKey(_ machine: String, _ project: String) -> String { "mail|\(machine)|\(project)" }

public func parseMailKey(_ k: String) -> (machine: String, project: String)? {
    let parts = k.split(separator: "|", maxSplits: 2, omittingEmptySubsequences: false).map(String.init)
    guard parts.count == 3, parts[0] == "mail", !parts[1].isEmpty, !parts[2].isEmpty else { return nil }
    return (parts[1], parts[2])
}

/// Every machine's mail, kept by id and brought up to date by mail.changed.
public struct MailBook: Equatable, Sendable {
    public private(set) var byMachine: [String: [String: Mail]] = [:]
    /// Machines whose server has no mail, with what to say.
    public private(set) var unsupported: [String: String] = [:]

    public init() {}

    /// A machine's whole list, as mail.list gives it.
    public mutating func load(_ machine: String, _ list: [Mail]) {
        byMachine[machine] = Dictionary(list.map { ($0.id, $0) }, uniquingKeysWith: { _, b in b })
        unsupported[machine] = nil
    }

    /// One message changed (mail.changed). Returns whether anything did.
    @discardableResult
    public mutating func apply(_ machine: String, _ m: Mail) -> Bool {
        if byMachine[machine]?[m.id] == m { return false }
        byMachine[machine, default: [:]][m.id] = m
        return true
    }

    public mutating func markUnsupported(_ machine: String, _ why: String) {
        byMachine[machine] = nil
        unsupported[machine] = why
    }

    public mutating func forget(_ machine: String) {
        byMachine[machine] = nil
        unsupported[machine] = nil
    }

    public func get(_ machine: String, _ id: String) -> Mail? { byMachine[machine]?[id] }

    /// A project's mail: what its panes sent or were sent, and what the
    /// person sent them. Open ones first, then the newest.
    public func forProject(_ machine: String, panes: Set<String>) -> [Mail] {
        let all = byMachine[machine].map { Array($0.values) } ?? []
        let mine = all.filter { m in
            panes.contains(m.from ?? "") || panes.contains(m.pane ?? "")
        }
        return mine.sorted { a, b in
            if a.isOpen != b.isOpen { return a.isOpen }
            return a.number > b.number
        }
    }

    /// How many messages wait for a pane.
    public func held(_ machine: String, pane: String) -> Int {
        byMachine[machine]?.values.filter { $0.isHeld && $0.pane == pane }.count ?? 0
    }

    /// How many messages wait on a machine, for the status bar.
    public func held(_ machine: String) -> Int {
        byMachine[machine]?.values.filter(\.isHeld).count ?? 0
    }
}

/// A message's state as a chip: its words and how it is coloured.
public struct MailChip: Equatable, Sendable {
    public enum Tone: String, Sendable { case held, open, done, quiet, bad }
    public var text: String
    public var tone: Tone

    public init(text: String, tone: Tone) {
        self.text = text
        self.tone = tone
    }
}

public func mailChip(_ m: Mail, now: Date = Date()) -> MailChip {
    switch m.state {
    case Mail.held:
        return MailChip(text: "held", tone: .held)
    case Mail.deliveredState:
        if m.unconfirmed == true { return MailChip(text: "delivered?", tone: .held) }
        if (m.turn ?? 0) > 0 { return MailChip(text: "awaiting answer", tone: .open) }
        return MailChip(text: m.waiting(at: now) ? "delivered · awaiting reply" : "delivered", tone: .open)
    case Mail.replied:
        let n = m.replies?.count ?? 0
        return MailChip(text: n > 1 ? "\(n) replies" : "replied", tone: .done)
    case Mail.cancelled:
        return MailChip(text: "cancelled", tone: .quiet)
    case Mail.undeliverable:
        return MailChip(text: "undeliverable", tone: .bad)
    default:
        return MailChip(text: m.state, tone: .quiet)
    }
}

/// One line of a message's story.
public struct MailStep: Equatable, Sendable {
    public enum Tone: String, Sendable { case quiet, held, open, done, bad }
    public var at: Date?
    public var text: String
    public var tone: Tone
}

/// What happened to a message, in order: sent, held and why, delivered,
/// each reply, and how it ended if it did not.
public func mailSteps(_ m: Mail, now: Date = Date()) -> [MailStep] {
    var out: [MailStep] = []
    var sent = "Sent by \(m.fromLabel)"
    if let until = mailDate(m.waitUntil) {
        sent += until > now ? ", waiting for a reply" : ", who has stopped waiting for a reply"
    }
    out.append(MailStep(at: mailDate(m.sent), text: sent, tone: .quiet))
    if m.isHeld {
        out.append(MailStep(at: nil, text: "Held: " + (m.why?.isEmpty == false ? m.why! : "waiting for its turn to end"), tone: .held))
    }
    if let d = mailDate(m.delivered), m.state != Mail.held {
        if m.toPerson {
            out.append(MailStep(at: d, text: "For you, so shown here", tone: .open))
        } else if m.unconfirmed == true || (m.why ?? "").contains("may not have arrived") {
            out.append(MailStep(at: d, text: "Delivered, though the server stopped while typing it in: it may not have arrived", tone: .held))
        } else {
            out.append(MailStep(at: d, text: "Delivered at the end of the agent's turn", tone: .open))
        }
        if m.state == Mail.deliveredState, (m.turn ?? 0) > 0 {
            out.append(MailStep(at: nil, text: "Waiting for its answer: it comes back when the agent's turn ends", tone: .open))
        } else if m.state == Mail.deliveredState, let why = m.why, !why.isEmpty, m.unconfirmed != true, !why.contains("may not have arrived") {
            out.append(MailStep(at: nil, text: why.capitalizedFirst, tone: .held))
        }
    }
    for r in m.replies ?? [] {
        out.append(MailStep(at: mailDate(r.at), text: r.answer == true ? "Answered by \(r.fromLabel)" : "Replied by \(r.fromLabel)", tone: .done))
    }
    switch m.state {
    case Mail.cancelled:
        out.append(MailStep(at: nil, text: (m.why ?? "Cancelled").capitalizedFirst, tone: .bad))
    case Mail.undeliverable:
        out.append(MailStep(at: nil, text: "Undeliverable: " + (m.why ?? "its recipient ended"), tone: .bad))
    default:
        break
    }
    return out
}

/// What the person may do with a message from the Mail tab.
public struct MailActions: Equatable, Sendable {
    public var deliverNow: Bool
    public var cancel: Bool
    public var reply: Bool

    public init(deliverNow: Bool, cancel: Bool, reply: Bool) {
        self.deliverNow = deliverNow
        self.cancel = cancel
        self.reply = reply
    }
}

public func mailActions(_ m: Mail) -> MailActions {
    MailActions(
        // Typed in while the agent works; a task with no worker has nobody
        // to type it into yet.
        deliverNow: m.isHeld && !(m.pane ?? "").isEmpty,
        cancel: m.isHeld,
        // The person may answer anything open, as themselves.
        reply: m.state == Mail.held || m.state == Mail.deliveredState || m.state == Mail.replied)
}

/// The agents a message can be sent to from the tab: the project's running
/// agents, by name when they have one.
public struct MailRecipient: Equatable, Sendable, Identifiable {
    public var id: String
    public var label: String
}

public func mailRecipients(_ panes: [PaneInfo]) -> [MailRecipient] {
    panes.filter { $0.running && $0.agent != nil }
        .sorted { $0.id.count != $1.id.count ? $0.id.count < $1.id.count : $0.id < $1.id }
        .map { MailRecipient(id: $0.id, label: "\($0.displayName) (\($0.agent?.name ?? "agent"), \($0.id))") }
}

/// What the server's refusal says, without its error code in front.
public func mailRefusal(_ error: Error) -> String {
    let s = (error as? LocalizedError)?.errorDescription ?? "\(error)"
    return s.isEmpty ? "The server refused it" : s
}

extension String {
    var capitalizedFirst: String { prefix(1).uppercased() + dropFirst() }
}

/// How the Mail tab shares its room: the list beside the message when the
/// tab is wide, else above it, taking what its rows need but never so much
/// that the message — what is being read — is squeezed under it.
public struct MailLayout: Equatable, Sendable {
    public var sideBySide: Bool
    /// The list's height when stacked; its width when side by side.
    public var list: Double

    public init(sideBySide: Bool, list: Double) {
        self.sideBySide = sideBySide
        self.list = list
    }

    /// A row: two lines of the message under who sent it to whom.
    public static let rowHeight = 64.0
    public static let sideBySideFrom = 720.0
    public static let listWidth = 300.0
}

/// The layout for a tab's body of width × height (between its header and
/// its composer) showing rows messages.
public func mailLayout(width: Double, height: Double, rows: Int) -> MailLayout {
    if width >= MailLayout.sideBySideFrom {
        return MailLayout(sideBySide: true, list: min(MailLayout.listWidth, width * 0.42))
    }
    let wanted = Double(max(rows, 1)) * MailLayout.rowHeight + 12
    // At most 42% of the room, but always one row and a bit.
    let most = max(height * 0.42, MailLayout.rowHeight * 1.5)
    return MailLayout(sideBySide: false, list: min(wanted, most))
}

/// "now", "4m", "2h", "3d": how long ago, for a row.
public func mailAgo(_ d: Date?, now: Date = Date()) -> String {
    guard let d = mailDate(d) else { return "" }
    let s = max(0, now.timeIntervalSince(d))
    switch s {
    case ..<60: return "now"
    case ..<3600: return "\(Int(s / 60))m"
    case ..<86400: return "\(Int(s / 3600))h"
    default: return "\(Int(s / 86400))d"
    }
}
