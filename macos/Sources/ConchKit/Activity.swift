import Foundation

// The Activity list (⇧⌘., or the toolbar's waiting · working · done):
// what every agent is doing, on every machine the window shows, in one
// place. Built here from the window's snapshots so the grouping, the
// order, the counts and the keyboard's moves are tested without a window;
// the popover in ConchApp only draws it.

/// A machine as the list needs it: its name, and whether it answers.
public struct ActivityMachine: Equatable, Sendable {
    public var id: String
    public var label: String
    /// "" online, "connecting", else why not ("offline", "stopped"…), as
    /// the window's machine row says it.
    public var state: String
    /// When it last answered; nil if it never has.
    public var lastSeen: Date?

    public init(id: String, label: String, state: String = "", lastSeen: Date? = nil) {
        self.id = id
        self.label = label
        self.state = state
        self.lastSeen = lastSeen
    }

    /// Online, or on its way: its snapshot is the truth, or soon will be.
    /// One that is offline holds the last snapshot it sent, which is not
    /// shown as if it were current.
    public var reachable: Bool { state.isEmpty || state == "connecting" }
}

/// The list's groups, in the order they are shown.
public enum ActivityGroup: Int, CaseIterable, Comparable, Sendable {
    case waiting, working, done
    /// An agent whose server says no state this app knows — an older
    /// server's — listed rather than hidden.
    case unknown

    public static func < (a: ActivityGroup, b: ActivityGroup) -> Bool { a.rawValue < b.rawValue }

    public var title: String {
        switch self {
        case .waiting: return "WAITING"
        case .working: return "WORKING"
        case .done: return "DONE · NOT SEEN"
        case .unknown: return "STATE UNKNOWN"
        }
    }

    init?(_ s: AgentState) {
        switch s {
        case .blocked: self = .waiting
        case .working: self = .working
        case .done: self = .done
        case .unknown: self = .unknown
        case .idle: return nil
        }
    }
}

/// The chips across the top.
public enum ActivityFilter: String, CaseIterable, Sendable {
    case all, waiting, working, done

    public func admits(_ g: ActivityGroup) -> Bool {
        switch self {
        case .all: return true
        case .waiting: return g == .waiting
        case .working: return g == .working
        case .done: return g == .done
        }
    }

    /// The chip's words: "All", "Waiting 2".
    public func chip(_ c: ActivityCounts) -> String {
        switch self {
        case .all: return "All"
        case .waiting: return "Waiting \(c.waiting)"
        case .working: return "Working \(c.working)"
        case .done: return "Done \(c.done)"
        }
    }
}

public struct ActivityCounts: Equatable, Sendable {
    public var waiting = 0, working = 0, done = 0, unknown = 0

    public init(waiting: Int = 0, working: Int = 0, done: Int = 0, unknown: Int = 0) {
        self.waiting = waiting
        self.working = working
        self.done = done
        self.unknown = unknown
    }

    public func count(_ f: ActivityFilter) -> Int {
        switch f {
        case .all: return waiting + working + done + unknown
        case .waiting: return waiting
        case .working: return working
        case .done: return done
        }
    }
}

/// One agent on the list.
public struct ActivityRow: Equatable, Identifiable, Sendable {
    /// "machine|pane".
    public var key: String
    public var machine: String
    public var pane: PaneInfo
    public var group: ActivityGroup
    /// "project · machine", or the machine alone.
    public var place: String

    public var id: String { key }
    public var since: Date? { pane.agent?.since }
    /// A working agent's reported progress, 0–100.
    public var progress: Int? { group == .working ? pane.agent?.progress.map { min(max($0, 0), 100) } : nil }

    /// What the right of its row says: what it waits for and how long, how
    /// long it has worked, when it finished.
    public func detail(now: Date = Date()) -> String {
        let age = activityDuration(since, now: now)
        switch group {
        case .waiting: return [activityKind(pane.agent), age].filter { !$0.isEmpty }.joined(separator: " · ")
        case .working: return age
        case .done: return agoText(since, now: now)
        case .unknown: return "state unknown"
        }
    }
}

/// A run of rows under one heading.
public struct ActivitySection: Equatable, Sendable {
    public var group: ActivityGroup
    public var rows: [ActivityRow]
}

/// A machine the window shows that cannot be reached, and how many agents
/// it was running when it last answered.
public struct ActivityAway: Equatable, Sendable {
    public var id: String
    public var label: String
    public var state: String
    public var lastSeen: Date?
    public var agents: Int

    public init(id: String, label: String, state: String, lastSeen: Date?, agents: Int) {
        self.id = id
        self.label = label
        self.state = state
        self.lastSeen = lastSeen
        self.agents = agents
    }

    /// "can't be reached · last seen 4m ago"; a stopped sandbox or an
    /// asleep machine says that instead.
    public func headline(now: Date = Date()) -> String {
        let what = state == "offline" || state.isEmpty ? "can't be reached" : "is " + state
        guard let seen = lastSeen else { return what }
        return what + " · last seen " + agoText(seen, now: now)
    }

    /// Its agents are not lost: they run on there.
    public var detail: String {
        switch agents {
        case 0: return "What runs there shows here once it answers."
        case 1: return "Its agent keeps running there; it shows here again once it answers."
        default: return "Its \(agents) agents keep running there; they show here again once it answers."
        }
    }
}

public struct ActivityBoard: Equatable, Sendable {
    /// Every row, grouped and each group oldest first.
    public var rows: [ActivityRow] = []
    /// The machines that cannot be reached, in the window's order.
    public var away: [ActivityAway] = []
    public var counts = ActivityCounts()

    /// machines in the window's order, this computer first; ws narrows
    /// each machine to what the workspace shows, as the toolbar's counts.
    public init(machines: [ActivityMachine], snapshots: [String: Snapshot], in ws: Workspace? = nil) {
        var found: [(row: ActivityRow, order: Int)] = []
        for (i, m) in machines.enumerated() {
            // One never reached has no snapshot: still said, with no agents.
            let snap = snapshots[m.id] ?? Snapshot()
            let agents = snap.shown(in: ws, machine: m.id).filter { $0.running && $0.agent != nil }
            guard m.reachable else {
                away.append(ActivityAway(id: m.id, label: m.label, state: m.state, lastSeen: m.lastSeen, agents: agents.count))
                continue
            }
            for p in agents {
                guard let a = p.agent, let g = ActivityGroup(a.state) else { continue }
                let place = [p.projectID.flatMap { snap.project($0)?.name } ?? "", m.label].filter { !$0.isEmpty }.joined(separator: " · ")
                found.append((ActivityRow(key: key(m.id, p.id), machine: m.id, pane: p, group: g, place: place), i))
                switch g {
                case .waiting: counts.waiting += 1
                case .working: counts.working += 1
                case .done: counts.done += 1
                case .unknown: counts.unknown += 1
                }
            }
        }
        // By group, then the longest waiting (working, finished) first —
        // one that never said when last — then this computer before others.
        rows = found.sorted { a, b in
            if a.row.group != b.row.group { return a.row.group < b.row.group }
            switch (a.row.since, b.row.since) {
            case let (x?, y?) where x != y: return x < y
            case (.some, nil): return true
            case (nil, .some): return false
            default: break
            }
            if a.order != b.order { return a.order < b.order }
            return a.row.pane.id < b.row.pane.id
        }.map(\.row)
    }

    public func rows(_ f: ActivityFilter) -> [ActivityRow] { rows.filter { f.admits($0.group) } }

    public func sections(_ f: ActivityFilter) -> [ActivitySection] {
        ActivityGroup.allCases.filter(f.admits).compactMap { g in
            let r = rows.filter { $0.group == g }
            return r.isEmpty ? nil : ActivitySection(group: g, rows: r)
        }
    }

    /// What Mark all seen marks.
    public var doneKeys: [String] { rows.filter { $0.group == .done }.map(\.key) }

    /// The row the keyboard is on: the one picked while it is still shown,
    /// else the first.
    public func selected(_ current: String?, filter: ActivityFilter) -> String? {
        let shown = rows(filter)
        if let c = current, shown.contains(where: { $0.key == c }) { return c }
        return shown.first?.key
    }

    /// ↑ and ↓: across group edges as one list, holding at the ends. With
    /// nothing picked, down takes the first and up the last.
    public func move(from current: String?, by step: Int, filter: ActivityFilter) -> String? {
        let shown = rows(filter)
        guard !shown.isEmpty else { return nil }
        guard let c = current else { return step < 0 ? shown.last?.key : shown.first?.key }
        guard let i = shown.firstIndex(where: { $0.key == c }) else { return shown.first?.key }
        return shown[min(max(i + step, 0), shown.count - 1)].key
    }
}

/// The choice the keys 1, 2, 3… answer with; nil past the question's own.
public func activityChoice(_ q: Question?, number: Int) -> Choice? {
    guard let q, number >= 1, number <= q.choices.count else { return nil }
    return q.choices[number - 1]
}

/// How long, as the list says it: "40s", "1m 12s", "6m", "1h 5m", "3d".
public func activityDuration(_ since: Date?, now: Date = Date()) -> String {
    guard let since, since.timeIntervalSince1970 > 0 else { return "" }
    let s = max(Int(now.timeIntervalSince(since)), 0)
    switch s {
    case ..<60: return "\(s)s"
    case ..<600: return s % 60 == 0 ? "\(s / 60)m" : "\(s / 60)m \(s % 60)s"
    case ..<3600: return "\(s / 60)m"
    case ..<86400:
        let m = (s % 3600) / 60
        return m == 0 ? "\(s / 3600)h" : "\(s / 3600)h \(m)m"
    default: return "\(s / 86400)d"
    }
}

/// What a waiting agent wants: what it said itself when it reports its
/// own state (OSC 7501's blocked kind), else read from its message as the
/// Needs you card does.
public func activityKind(_ a: AgentStatus?) -> String {
    if let r = a?.reason, r.hasPrefix("program:") {
        let k = String(r.dropFirst("program:".count))
        if ["permission", "question", "auth"].contains(k) { return k }
    }
    return questionKind(a?.message)
}
