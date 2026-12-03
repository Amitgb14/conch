import Foundation

// Agent Chat (chat.v1, #428): a Chat session is a pane whose program is
// `conch chat`, speaking the agent's own protocol; the server sends its
// items to every client that subscribes. Everything here is what can be
// decided without AppKit: the wire types (optional wherever the server's
// are omitempty), the client's copy of a chat kept from its batches, the
// rows a chat draws as, and which key sends a message how.

/// The capability a server needs for Chat sessions.
public let chatCapability = "chat.v1"
/// task.create's chat: a task started as a Chat session.
public let chatTaskCapability = "chat.task.v1"

/// Decodes the chat.* payloads, whose keys are snake_case.
public func chatDecoder() -> JSONDecoder {
    let d = conchDecoder()
    d.keyDecodingStrategy = .convertFromSnakeCase
    return d
}

/// Encodes chat.* params.
public func chatEncoder() -> JSONEncoder {
    let e = JSONEncoder()
    e.keyEncodingStrategy = .convertToSnakeCase
    return e
}

public struct ChatToolCall: Codable, Equatable, Sendable {
    public var name: String?
    public var title: String?
    /// read, edit, execute, search, fetch, think, subagent, other.
    public var kind: String?
    public var input: String?
    public var output: String?
    public var outputSize: Int64?
    public var more: Bool?
    /// running, completed or failed.
    public var status: String?
    public var started: Date?
    public var ended: Date?
    /// A subagent's tokens so far; nil from a server that does not say.
    public var tokens: Int64?

    public init(name: String? = nil, title: String? = nil, kind: String? = nil, output: String? = nil, status: String? = nil,
                started: Date? = nil, ended: Date? = nil) {
        self.name = name
        self.title = title
        self.kind = kind
        self.output = output
        self.status = status
        self.started = started
        self.ended = ended
    }
}

public struct ChatFileDiff: Codable, Equatable, Sendable {
    public var path: String
    public var added: Int
    public var removed: Int
    public var created: Bool?
    public var hunks: [String]?

    public init(path: String, added: Int, removed: Int, hunks: [String]? = nil) {
        self.path = path
        self.added = added
        self.removed = removed
        self.hunks = hunks
    }
}

public struct ChatOption: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var label: String
    /// allow_once, allow_always, reject_once, reject_always.
    public var kind: String?
    public var rule: String?

    public init(id: String, label: String, kind: String? = nil, rule: String? = nil) {
        self.id = id
        self.label = label
        self.kind = kind
        self.rule = rule
    }

    public var allows: Bool { kind?.hasPrefix("allow") ?? !id.hasPrefix("deny") }
}

public struct ChatApprovalAsk: Codable, Equatable, Sendable {
    public var title: String
    public var detail: String?
    public var why: String?
    public var options: [ChatOption]

    public init(title: String, detail: String? = nil, why: String? = nil, options: [ChatOption]) {
        self.title = title
        self.detail = detail
        self.why = why
        self.options = options
    }
}

public struct ChatChoice: Codable, Equatable, Sendable {
    public var label: String
    public var description: String?

    public init(label: String, description: String? = nil) {
        self.label = label
        self.description = description
    }
}

public struct ChatAsk: Codable, Equatable, Sendable {
    public var id: String?
    public var header: String?
    public var question: String
    public var multi: Bool?
    public var options: [ChatChoice]?

    public init(id: String? = nil, header: String? = nil, question: String, multi: Bool? = nil, options: [ChatChoice]? = nil) {
        self.id = id
        self.header = header
        self.question = question
        self.multi = multi
        self.options = options
    }
}

public struct ChatQuestionAsk: Codable, Equatable, Sendable {
    public var questions: [ChatAsk]
    public init(questions: [ChatAsk]) { self.questions = questions }
}

public struct ChatAskAnswer: Codable, Equatable, Sendable {
    public var choices: [String]?
    public var text: String?

    public init(choices: [String]? = nil, text: String? = nil) {
        self.choices = choices
        self.text = text
    }
}

public struct ChatAnswer: Codable, Equatable, Sendable {
    public var option: String?
    public var reason: String?
    public var answers: [ChatAskAnswer]?
    public var skipped: Bool?

    public init(option: String? = nil, reason: String? = nil, answers: [ChatAskAnswer]? = nil, skipped: Bool? = nil) {
        self.option = option
        self.reason = reason
        self.answers = answers
        self.skipped = skipped
    }
}

public struct ChatTodo: Codable, Equatable, Sendable {
    public var text: String
    /// pending, in_progress, completed.
    public var status: String
    public init(text: String, status: String) {
        self.text = text
        self.status = status
    }
}

public struct ChatTurnEnd: Codable, Equatable, Sendable {
    public var durationMs: Int64?
    public var cost: Double?
    public var files: Int?
    /// done, interrupted, failed, agent_ended.
    public var stop: String?
    public var error: String?
    /// The ref the turn's checkpoint — the files before it — is kept under.
    public var checkpoint: String?
    /// The agent's own name for the turn, which rewinding and forking use.
    public var ref: String?
    /// How full the agent's context was as the turn ended, 0 to 1.
    public var context: Double?

    public init(durationMs: Int64? = nil, cost: Double? = nil, files: Int? = nil, stop: String? = nil, error: String? = nil) {
        self.durationMs = durationMs
        self.cost = cost
        self.files = files
        self.stop = stop
        self.error = error
    }
}

/// One thing in a conversation (proto.ChatItem). An update has the same
/// ID and a newer Ver.
public struct ChatItem: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var turn: Int
    public var kind: String
    public var ver: Int64
    public var time: Date?
    public var text: String?
    public var partial: Bool?
    public var parent: String?
    public var tool: ChatToolCall?
    public var diff: ChatFileDiff?
    public var approval: ChatApprovalAsk?
    public var question: ChatQuestionAsk?
    public var todos: [ChatTodo]?
    public var end: ChatTurnEnd?
    public var files: [String]?
    public var meta: [String: String]?
    /// turn_ended, interrupted or agent_ended: settled without finishing.
    public var endedAs: String?
    public var answer: ChatAnswer?
    public var answeredBy: String?
    public var answeredAt: Date?

    public init(id: String, turn: Int = 0, kind: String, ver: Int64 = 1, text: String? = nil, tool: ChatToolCall? = nil,
                diff: ChatFileDiff? = nil, approval: ChatApprovalAsk? = nil, question: ChatQuestionAsk? = nil,
                todos: [ChatTodo]? = nil, end: ChatTurnEnd? = nil) {
        self.id = id
        self.turn = turn
        self.kind = kind
        self.ver = ver
        self.text = text
        self.tool = tool
        self.diff = diff
        self.approval = approval
        self.question = question
        self.todos = todos
        self.end = end
    }

    /// Asks the person something: an approval, a question, a plan to build.
    public var asks: Bool {
        kind == "approval" || kind == "question" || (kind == "plan" && approval != nil)
    }

    /// Asks and has not been answered or settled.
    public var waiting: Bool { asks && answer == nil && (endedAs ?? "").isEmpty }

    /// A tool or subagent still running.
    public var running: Bool {
        (kind == "tool" || kind == "subagent") && tool?.status == "running" && (endedAs ?? "").isEmpty
    }
}

public struct ChatCaps: Codable, Equatable, Sendable {
    public var steer: Bool?
    public var interrupt: Bool?
    public var rewind: Bool?
    public var fork: Bool?
    public var plan: Bool?
    public var images: Bool?
    public var compact: Bool?
    /// A fork only from the newest turn (Claude Code's whole conversation).
    public var forkLatest: Bool?
    public var subagents: Bool?
    public var setModel: Bool?
    public var models: [String]?
    public var efforts: [String]?
    public var permissions: [String]?
    public var commands: [String]?
    public var why: [String: String]?

    public init(steer: Bool? = nil, plan: Bool? = nil, setModel: Bool? = nil, models: [String]? = nil,
                permissions: [String]? = nil, why: [String: String]? = nil) {
        self.steer = steer
        self.plan = plan
        self.setModel = setModel
        self.models = models
        self.permissions = permissions
        self.why = why
    }
}

/// A chat's state (proto.ChatState).
public struct ChatSessionState: Codable, Equatable, Sendable {
    public var agent: String?
    public var label: String?
    public var backend: String?
    public var session: String?
    public var version: String?
    /// starting, idle, working, blocked, ended.
    public var state: String
    public var turn: Int?
    public var stop: String?
    public var error: String?
    public var unresponsive: Bool?
    public var model: String?
    public var effort: String?
    public var permission: String?
    public var plan: Bool?
    public var caps: ChatCaps?
    public var context: Double?
    public var attached: Bool?
    public var paused: Bool?
    public var pausedWhy: String?

    public init(state: String = "starting", caps: ChatCaps? = nil) {
        self.state = state
        self.caps = caps
    }

    public var busy: Bool { state == "working" || state == "blocked" }
}

public struct ChatQueued: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var text: String
    public var files: [String]?
    public var time: Date?
    public var by: String?

    public init(id: String, text: String, by: String? = nil) {
        self.id = id
        self.text = text
        self.by = by
    }
}

/// chat.subscribe's reply, and each chat.batch event.
public struct ChatBatch: Codable, Equatable, Sendable {
    public var id: String
    public var epoch: String
    public var seq: Int64
    public var reset: Bool?
    public var items: [ChatItem]?
    public var state: ChatSessionState?
    public var queue: [ChatQueued]?
    public var queueSet: Bool?

    public init(id: String, epoch: String, seq: Int64, reset: Bool? = nil, items: [ChatItem]? = nil,
                state: ChatSessionState? = nil, queue: [ChatQueued]? = nil, queueSet: Bool? = nil) {
        self.id = id
        self.epoch = epoch
        self.seq = seq
        self.reset = reset
        self.items = items
        self.state = state
        self.queue = queue
        self.queueSet = queueSet
    }
}

public struct ChatSendResult: Codable, Equatable, Sendable {
    /// sent, queued or steered.
    public var done: String
    public var queued: String?
    public var why: String?
}

// MARK: - the client's copy

/// A chat as a client has it: kept from chat.subscribe and chat.batch.
/// Items replace those of the same ID when their Ver is newer, so batches
/// arriving out of order leave the newest; a reset (the journal was
/// compacted, or the client's copy was from another) starts again.
public struct ChatTranscript: Equatable, Sendable {
    public private(set) var epoch: String?
    public private(set) var seq: Int64 = 0
    public private(set) var items: [String: ChatItem] = [:]
    /// Item IDs in the order each first appeared, save one moved to
    /// another turn, which goes to that turn's start.
    public private(set) var order: [String] = []
    public private(set) var state = ChatSessionState()
    public private(set) var queue: [ChatQueued] = []
    /// A reply to chat.subscribe has been applied.
    public private(set) var loaded = false

    public init() {}

    // What a redraw reads, kept as items arrive rather than worked out at
    // every read: a long chat streaming into its newest turn changes one
    // item at a time, and reading thousands at each change made it stall.

    /// The items in order.
    public private(set) var list: [ChatItem] = []
    private var pos: [String: Int] = [:]
    /// What waits on the person, oldest first: pinned above the composer.
    public private(set) var waiting: [ChatItem] = []
    /// The newest todo list.
    public private(set) var todos: ChatItem?
    /// Each turn's newest todo list, for its closing line.
    public private(set) var todosByTurn: [Int: ChatItem] = [:]
    /// How full the context was at each turn's end, where the agent said.
    public private(set) var contexts: [Int: Double] = [:]
    /// The chat has changed hands (a switch's note): its answers say who.
    public private(set) var switched = false

    /// How full the context was at the end of the turn before turn, if
    /// any turn before it said.
    public func context(before turn: Int) -> Double? {
        var n = turn - 1
        while n >= 0 {
            if let c = contexts[n] { return c }
            if n < turn - 50 { break } // far enough: none said
            n -= 1
        }
        return nil
    }
    /// The rows the chat draws (chatRows of list).
    public private(set) var rows: [ChatRow] = []
    /// Equal when they hold the same: what is kept from it is not compared.
    public static func == (a: ChatTranscript, b: ChatTranscript) -> Bool {
        a.epoch == b.epoch && a.seq == b.seq && a.items == b.items && a.order == b.order &&
            a.state == b.state && a.queue == b.queue && a.loaded == b.loaded
    }

    /// Where the newest turn starts, in list and in rows, when its rows
    /// can be grouped again alone; nil when every change regroups all.
    private var tail: (item: Int, row: Int)?

    /// Applies a batch for this chat; true when anything changed.
    @discardableResult
    public mutating func apply(_ b: ChatBatch) -> Bool {
        var changed = false
        var whole = false // the order changed: everything is worked out again
        var touched: [Int] = []
        var waitingDirty = false, todosDirty = false
        if b.reset == true {
            if !items.isEmpty { changed = true }
            items = [:]
            order = []
            whole = true
        }
        if b.reset == true || epoch != b.epoch {
            (epoch, seq) = (b.epoch, b.seq)
        } else {
            seq = max(seq, b.seq)
        }
        for it in b.items ?? [] {
            if let old = items[it.id] {
                guard it.ver >= old.ver, it != old else { continue }
                if old.turn != it.turn, let at = order.firstIndex(of: it.id) {
                    // Moved to another turn (a steer the agent answered as
                    // a turn of its own): drawn at that turn's start.
                    order.remove(at: at)
                    let to = order.firstIndex { (items[$0]?.turn ?? 0) >= it.turn } ?? order.count
                    order.insert(it.id, at: to)
                    whole = true
                } else if !whole, let i = pos[it.id] {
                    list[i] = it
                    touched.append(i)
                }
                if old.waiting || it.waiting { waitingDirty = true }
            } else if b.reset == true, let last = order.last, (items[last]?.turn ?? 0) > it.turn {
                // A whole load in the journal's order, where a moved item
                // is where it was first written: into its turn, after
                // what that turn has so far.
                let to = order.firstIndex { (items[$0]?.turn ?? 0) > it.turn } ?? order.count
                order.insert(it.id, at: to)
                whole = true
            } else {
                order.append(it.id)
                if !whole {
                    pos[it.id] = list.count
                    touched.append(list.count)
                    list.append(it)
                }
                if it.waiting { waitingDirty = true }
            }
            if it.kind == "todos" { todosDirty = true }
            if it.kind == "turn", let c = it.end?.context { contexts[it.turn] = c }
            if it.kind == "note", it.meta?["switch"] == "true" { switched = true }
            items[it.id] = it
            changed = true
        }
        if b.reset == true {
            contexts = [:]
            switched = false
            for it in items.values {
                if it.kind == "turn", let c = it.end?.context { contexts[it.turn] = c }
                if it.kind == "note", it.meta?["switch"] == "true" { switched = true }
            }
        }
        if whole {
            list = order.compactMap { items[$0] }
            pos = Dictionary(uniqueKeysWithValues: list.enumerated().map { ($1.id, $0) })
        }
        if whole || waitingDirty { waiting = list.filter(\.waiting) }
        if whole || todosDirty {
            todos = list.last { $0.kind == "todos" }
            todosByTurn = [:]
            for it in list where it.kind == "todos" { todosByTurn[it.turn] = it }
        }
        if whole || !touched.isEmpty { regroup(whole: whole, from: touched.min() ?? 0) }
        if let s = b.state, s != state {
            state = s
            changed = true
        }
        if b.queueSet == true, (b.queue ?? []) != queue {
            queue = b.queue ?? []
            changed = true
        }
        if !loaded {
            loaded = true
            changed = true
        }
        return changed
    }

    /// Rows again after a change: only the newest turn's when nothing
    /// before it changed and it is the turn the change was in, else all.
    private mutating func regroup(whole: Bool, from: Int) {
        if !whole, let t = tail, from >= t.item, t.item < list.count, list[t.item].turn == list[list.count - 1].turn {
            rows.removeSubrange(t.row...)
            rows.append(contentsOf: chatRows(Array(list[t.item...])))
            return
        }
        rows = chatRows(list)
        tail = splitTail()
    }

    /// Where the newest turn can be grouped on its own: its items are the
    /// last ones together, the run of work before it has ended (a turn's
    /// line ends one), none of it belongs to anything before it, and no
    /// earlier item is of its turn — so grouping it alone gives the rows
    /// grouping everything would.
    private func splitTail() -> (item: Int, row: Int)? {
        guard let last = list.last else { return nil }
        var s = list.count - 1
        while s > 0, list[s - 1].turn == last.turn { s -= 1 }
        if s == 0 { return (0, 0) }
        if let before = list[..<s].last(where: { $0.kind != "todos" }), ["tool", "reasoning", "subagent"].contains(before.kind) { return nil }
        let earlier = Set(list[..<s].map(\.id))
        if list[s...].contains(where: { ($0.parent).map(earlier.contains) ?? false }) { return nil }
        if list[..<s].contains(where: { $0.turn == last.turn }) { return nil }
        return (s, rows.count - chatRows(Array(list[s...])).count)
    }
}

// MARK: - the rows a chat draws as

/// A run of an agent's work between two things said: its tool calls, its
/// thinking, its subagents, folded into one line that opens.
public struct ChatWork: Equatable, Sendable {
    public var id: String
    public var items: [ChatItem]

    /// "Worked for 3m 12s · read 6 files · ran 4 commands · 1 subagent", or
    /// "Working for 42s · …" while a call runs: Orca's wording, the
    /// verbs in the order the work usually goes.
    public func summary(now: Date = Date()) -> String {
        var parts: [String] = []
        let tools = items.compactMap(\.tool)
        let starts = tools.compactMap(\.started)
        let ends = tools.compactMap(\.ended)
        let running = items.contains(where: \.running)
        // While it works, for how long; once done the turn's line says how
        // long, and this one only what was done: "Read 2 files · searched once".
        if running {
            parts.append(starts.min().map { "Working for " + chatDuration(now.timeIntervalSince($0)) } ?? "Working")
        }
        func count(_ n: Int, _ one: String, _ many: (Int) -> String) {
            if n > 0 { parts.append(n == 1 ? one : many(n)) }
        }
        let kinds = items.filter { $0.kind == "tool" }.map { $0.tool?.kind ?? "other" }
        count(kinds.filter { $0 == "read" }.count, "read 1 file") { "read \($0) files" }
        count(kinds.filter { $0 == "search" }.count, "searched once") { "searched \($0) times" }
        count(kinds.filter { $0 == "edit" }.count, "edited once") { "edited \($0) times" }
        count(kinds.filter { $0 == "execute" }.count, "ran 1 command") { "ran \($0) commands" }
        count(kinds.filter { $0 == "fetch" }.count, "fetched 1 page") { "fetched \($0) pages" }
        // What it published, as board 19B says it: "published 1 page · 3
        // versions"; those calls are not "other calls".
        let published = items.filter { !chatArtifactLinks($0).isEmpty }
        let urls = published.flatMap(chatArtifactLinks)
        var pages: [String] = [], docs: [String] = []
        for it in published {
            for u in chatArtifactLinks(it) where !pages.contains(u) && !docs.contains(u) {
                if (it.tool?.name ?? "").hasPrefix("mcp__claude_ai_Claude_Docs__") { docs.append(u) } else { pages.append(u) }
            }
        }
        count(pages.count, "published 1 page") { "published \($0) pages" }
        count(docs.count, "published 1 doc") { "published \($0) docs" }
        if urls.count > pages.count + docs.count { parts.append("\(urls.count) versions") }
        let others = items.filter { $0.kind == "tool" && chatArtifactLinks($0).isEmpty }
            .map { $0.tool?.kind ?? "other" }
            .filter { !["read", "edit", "execute", "search", "fetch"].contains($0) }
        count(others.count, "1 other call") { "\($0) other calls" }
        count(items.filter { $0.kind == "subagent" }.count, "ran 1 agent") { "ran \($0) agents" }
        count(items.filter { $0.kind == "reasoning" }.count, "thought once") { "thought \($0) times" }
        if parts.isEmpty {
            if let first = starts.min(), let last = ends.max() { return "Worked for " + chatDuration(last.timeIntervalSince(first)) }
            return "Worked"
        }
        if !running, let head = parts.first { parts[0] = head.prefix(1).uppercased() + head.dropFirst() }
        return parts.joined(separator: " · ")
    }

    public var running: Bool { items.contains(where: \.running) }
    public var failed: Int { items.filter { $0.tool?.status == "failed" }.count }
}

/// A subagent and its own steps.
public struct ChatAgent: Equatable, Sendable, Identifiable {
    public var item: ChatItem
    public var steps: [ChatItem]
    public init(item: ChatItem, steps: [ChatItem]) {
        self.item = item
        self.steps = steps
    }
    public var id: String { item.id }
    public var running: Bool { item.running }
    public var failed: Bool { item.tool?.status == "failed" }
    /// What it is doing now: its step running, else how it ended.
    public var doing: String {
        if !running {
            // What it found, as board 19 says it: its answer's first line.
            let first = chatAgentReport(item.tool?.output ?? "")
            if let f = first { return failed ? "Failed: " + f : f }
            return failed ? "Failed" : "Done"
        }
        if let s = steps.last(where: \.running) ?? steps.last { return chatDoing(s) }
        return "Starting"
    }
}

/// The subagents a turn started, as one card.
public struct ChatAgents: Equatable, Sendable {
    public var id: String
    public var agents: [ChatAgent]
    public init(id: String, agents: [ChatAgent]) {
        self.id = id
        self.agents = agents
    }
    public var running: Bool { agents.contains(where: \.running) }

    /// "3 agents · 2 working · 1 done", or once all are: "3 agents · done in 1m 31s".
    public func summary(now: Date = Date()) -> String {
        let n = agents.count
        var parts = [n == 1 ? "1 agent" : "\(n) agents"]
        let working = agents.filter(\.running).count
        let failed = agents.filter(\.failed).count
        if working > 0 {
            parts.append("\(working) working")
            if n - working > 0 { parts.append("\(n - working) done") }
        } else {
            let starts = agents.compactMap { $0.item.tool?.started }
            let ends = agents.compactMap { $0.item.tool?.ended }
            if let a = starts.min(), let b = ends.max() {
                parts.append((failed > 0 ? "ended in " : "done in ") + chatDuration(b.timeIntervalSince(a)))
            } else {
                parts.append("done")
            }
            if failed > 0 { parts.append("\(failed) failed") }
        }
        return parts.joined(separator: " · ")
    }
}

/// A step as the live line says it, in the -ing: "Running go test",
/// "Reading a.go".
public func chatDoing(_ it: ChatItem) -> String {
    if it.kind == "reasoning" { return "Thinking" }
    let (verb, target) = chatToolLine(it)
    let ing = ["Read": "Reading", "Ran": "Running", "Searched": "Searching", "Edited": "Editing", "Fetched": "Fetching", "Agent": "Starting an agent"][verb]
    let head = ing ?? (it.tool?.name).map { "Calling " + $0 } ?? "Working"
    return target.isEmpty ? head : head + " " + target
}

/// What a turn is doing while it runs: the line pinned over the box.
public struct ChatLive: Equatable, Sendable {
    public var doing: String
    public var since: Date?
    public var todos: [ChatTodo]
}

/// The live line for turn, when it is working: the step it is in (its own
/// tools, not its subagents'), else thinking or writing, and the turn's
/// task list.
public func chatLive(_ items: [ChatItem], turn: Int, working: Bool, blocked: Bool) -> ChatLive? {
    guard working || blocked else { return nil }
    let mine = items.filter { $0.turn == turn }
    let top = mine.filter { ($0.parent ?? "").isEmpty }
    var doing = "Working"
    if blocked {
        doing = "Waiting for you"
    } else if let t = top.last(where: { $0.kind == "tool" && $0.running }) {
        doing = chatDoing(t)
    } else if case let agents = top.filter({ $0.kind == "subagent" && $0.running }), !agents.isEmpty {
        doing = agents.count == 1 ? "Waiting on 1 agent" : "Waiting on \(agents.count) agents"
    } else if let last = top.last(where: { $0.partial == true }) {
        doing = last.kind == "reasoning" ? "Thinking" : "Writing"
    }
    let since = mine.first(where: { $0.kind == "user" })?.time ?? mine.compactMap(\.time).min()
    let todos = mine.last(where: { $0.kind == "todos" })?.todos ?? []
    return ChatLive(doing: doing, since: since, todos: todos)
}

/// A turn's task list for its closing line: "Tasks 2 of 3", or nil when it
/// kept none.
public func chatTurnTasks(_ items: [ChatItem], turn: Int) -> (label: String, todos: [ChatTodo])? {
    guard let todos = items.last(where: { $0.turn == turn && $0.kind == "todos" })?.todos, !todos.isEmpty else { return nil }
    let done = todos.filter { $0.status == "completed" }.count
    return ("Tasks \(done) of \(todos.count)", todos)
}

public enum ChatRow: Equatable, Sendable, Identifiable {
    case user(ChatItem)
    case assistant(ChatItem)
    case work(ChatWork)
    /// A command it ran, as a card of its own (board 18).
    case command(ChatItem)
    /// A message it sent another agent through conch mail, and its id (board 19).
    case mail(ChatItem, String)
    /// An artifact it published, once a turn (board 19).
    case artifact(ChatArtifactCard)
    case agents(ChatAgents)
    case diff(ChatItem)
    /// An approval, a question or a proposed plan.
    case ask(ChatItem)
    case plan(ChatItem)
    case end(ChatItem)
    case note(ChatItem)

    public var id: String {
        switch self {
        case .user(let i), .assistant(let i), .command(let i), .diff(let i), .ask(let i), .plan(let i), .end(let i), .note(let i):
            return i.id
        case .work(let w):
            return "work:" + w.id
        case .agents(let a):
            return "agents:" + a.id
        case .mail(let i, _):
            return "mail:" + i.id
        case .artifact(let c):
            return c.id
        }
    }
}

/// The rows a chat draws: what was said in order, each run of work folded
/// into one, edits as diff cards, a turn's subagents as one card where the
/// first came (their own steps theirs), and anything of a kind this build
/// does not know drawn as a note. The task list is not a row: it is pinned
/// while the turn runs and on the turn's line after (chatLive,
/// chatTurnTasks).
public func chatRows(_ items: [ChatItem]) -> [ChatRow] {
    var rows: [ChatRow] = []
    var work: [ChatItem] = []
    func flush() {
        guard let first = work.first else { return }
        rows.append(.work(ChatWork(id: first.id, items: work)))
        work = []
    }
    let subagents = Set(items.filter { $0.kind == "subagent" }.map(\.id))
    var steps: [String: [ChatItem]] = [:]
    for it in items {
        if let p = it.parent, subagents.contains(p) { steps[p, default: []].append(it) }
    }
    // Where each turn's agents card is, by turn.
    var agentsAt: [Int: Int] = [:]
    for it in items {
        if let p = it.parent, subagents.contains(p), it.kind != "approval", it.kind != "question", it.kind != "plan" {
            continue // a subagent's own step: on its card
        }
        if it.kind == "subagent", (it.parent ?? "").isEmpty || !subagents.contains(it.parent ?? "") {
            let a = ChatAgent(item: it, steps: steps[it.id] ?? [])
            if let at = agentsAt[it.turn], case .agents(var g) = rows[at] {
                g.agents.append(a)
                rows[at] = .agents(g)
            } else {
                flush()
                agentsAt[it.turn] = rows.count
                rows.append(.agents(ChatAgents(id: it.id, agents: [a])))
            }
            continue
        }
        if let id = chatMailID(it) {
            flush()
            rows.append(.mail(it, id))
            continue
        }
        let links = chatArtifactLinks(it)
        if !links.isEmpty {
            // The call stays in the work; its artifact is a card after it,
            // one a turn, moved down to follow the turn's last publish.
            work.append(it)
            flush()
            for u in links {
                var card = ChatArtifactCard(url: u, turn: it.turn, title: nil, publishes: [], items: [])
                if let at = rows.lastIndex(where: { if case .artifact(let c) = $0 { return c.url == u && c.turn == it.turn }; return false }),
                   case .artifact(let c) = rows.remove(at: at) {
                    card = c
                }
                card.add(it)
                rows.append(.artifact(card))
            }
            continue
        }
        switch it.kind {
        case "tool" where it.tool?.kind == "execute":
            flush()
            rows.append(.command(it))
            continue
        case "tool", "reasoning", "subagent":
            work.append(it)
            continue
        case "todos":
            continue
        default:
            break
        }
        flush()
        switch it.kind {
        case "user": rows.append(.user(it))
        case "assistant": rows.append(.assistant(it))
        case "diff": rows.append(.diff(it))
        case "approval", "question": rows.append(.ask(it))
        case "plan": rows.append(.plan(it))
        case "turn": rows.append(.end(it))
        default:
            if !(it.text ?? "").isEmpty { rows.append(.note(it)) }
        }
    }
    flush()
    return rows
}

/// A tool call as its row says it: a verb, drawn faint, and what it acted
/// on — "Ran" "go test ./...", "Read" "internal/auth/retry.go".
public func chatToolLine(_ it: ChatItem) -> (verb: String, target: String) {
    if it.kind == "reasoning" { return ("Thought", "") }
    let t = it.tool
    let title = (t?.title ?? "").trimmingCharacters(in: .whitespaces)
    let name = t?.name ?? ""
    // The title often starts with the tool's own name: "Bash go test".
    var target = title
    if !name.isEmpty, title.hasPrefix(name + " ") { target = String(title.dropFirst(name.count + 1)) }
    else if !name.isEmpty, title == name { target = "" }
    let verb: String
    switch t?.kind {
    case "read": verb = "Read"
    case "execute": verb = "Ran"
    case "search": verb = "Searched"
    case "edit": verb = "Edited"
    case "fetch": verb = "Fetched"
    case "subagent": verb = "Agent"
    default: verb = name.isEmpty ? "Called" : name
    }
    if target.isEmpty, verb == name { return (name, "") }
    return (verb, target)
}

/// A turn's line under its reply: "Worked for 3m 24s · $0.38 · 2 files",
/// "Interrupted after 12s", "Failed after 4s: why".
public func chatTurnLine(_ e: ChatTurnEnd) -> String {
    let took = (e.durationMs ?? 0) > 0 ? chatDuration(Double(e.durationMs ?? 0) / 1000) : ""
    var head: String
    switch e.stop {
    case "interrupted": head = took.isEmpty ? "Interrupted" : "Interrupted after " + took
    case "failed": head = took.isEmpty ? "Failed" : "Failed after " + took
    case "agent_ended": head = "The agent ended" + (took.isEmpty ? "" : " after " + took)
    default: head = took.isEmpty ? "Done" : "Worked for " + took
    }
    var parts = [head]
    if let c = e.cost, c > 0 { parts.append(usd(c)) }
    if let f = e.files, f > 0 { parts.append(f == 1 ? "1 file" : "\(f) files") }
    var line = parts.joined(separator: " · ")
    if (e.stop == "failed" || e.stop == "agent_ended"), let err = e.error, !err.isEmpty { line += ": " + err }
    return line
}

/// A duration as a chat says it: 42s, 3m 12s, 1h 4m.
public func chatDuration(_ s: TimeInterval) -> String {
    let n = max(Int(s.rounded()), 0)
    if n < 60 { return "\(n)s" }
    if n < 3600 { return "\(n / 60)m \(n % 60)s" }
    return "\(n / 3600)h \((n % 3600) / 60)m"
}

/// A turn's footer: "1m 4s · $0.04 · 3 files", and why it stopped when it
/// did not finish.
public func chatTurnFooter(_ e: ChatTurnEnd) -> String {
    var parts: [String] = []
    if let ms = e.durationMs, ms > 0 { parts.append(chatDuration(Double(ms) / 1000)) }
    if let c = e.cost, c > 0 { parts.append(usd(c)) }
    if let f = e.files, f > 0 { parts.append(f == 1 ? "1 file" : "\(f) files") }
    switch e.stop {
    case "interrupted": parts.append("stopped")
    case "failed": parts.append("failed" + ((e.error ?? "").isEmpty ? "" : ": " + (e.error ?? "")))
    case "agent_ended": parts.append("the agent ended")
    default: break
    }
    return parts.joined(separator: " · ")
}

/// Who answered and when, as every other device's card says it:
/// "Allowed · on iPhone · 14:05".
public func chatAnswered(_ it: ChatItem, timeZone: TimeZone = .current) -> String? {
    guard let a = it.answer else {
        switch it.endedAs {
        case "interrupted": return "Stopped before it was answered"
        case "agent_ended": return "Ended with the agent"
        case "turn_ended": return "The turn ended first"
        default: return nil
        }
    }
    var what = "Answered"
    if a.skipped == true {
        what = "Skipped"
    } else if let opt = a.option, let o = it.approval?.options.first(where: { $0.id == opt }) {
        what = o.allows ? (o.kind == "allow_always" ? "Always allowed" : "Allowed") : "Denied"
        if it.kind == "plan" { what = o.allows ? o.label : "Kept planning" }
    }
    var parts = [what]
    if let by = it.answeredBy, !by.isEmpty { parts.append("on " + by) }
    if let at = it.answeredAt, at.timeIntervalSince1970 > 0 {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        f.timeZone = timeZone
        parts.append(f.string(from: at))
    }
    return parts.joined(separator: " · ")
}

// MARK: - sending

/// How a message is sent: "queue" (the server sends it once the agent is
/// free, at once when it already is), "steer", or "now".
public struct ChatDispatch: Equatable, Sendable {
    public var dispatch: String
    /// Said under the composer when the choice was not the one asked for.
    public var note: String?
}

/// Which way a message goes: Enter does the follow-up default from
/// Settings ([chat] follow_up) while the agent works, and ⌘Enter the
/// other. An agent that cannot be steered is queued, saying why — never
/// stopped and started again in its place.
public func chatDispatch(followUp: String?, command: Bool, state: ChatSessionState) -> ChatDispatch {
    guard state.busy else { return ChatDispatch(dispatch: "queue") }
    let steerByDefault = followUp == "steer"
    let steer = command ? !steerByDefault : steerByDefault
    guard steer else { return ChatDispatch(dispatch: "queue") }
    if state.caps?.steer != true {
        let why = state.caps?.why?["steer"] ?? "this agent cannot be steered"
        return ChatDispatch(dispatch: "queue", note: "Queued: \(why)")
    }
    return ChatDispatch(dispatch: "steer")
}

/// A paste past this many bytes becomes a file attachment rather than text.
public let chatPasteLimit = 32 * 1024

public func chatPasteIsFile(_ s: String) -> Bool { s.utf8.count > chatPasteLimit }

/// The name a long paste, or a pasted picture, is saved under.
public func chatPasteName(_ at: Date, ext: String, timeZone: TimeZone = .current) -> String {
    let f = DateFormatter()
    f.dateFormat = "yyyyMMdd-HHmmss"
    f.timeZone = timeZone
    f.locale = Locale(identifier: "en_US_POSIX")
    return "pasted-\(f.string(from: at)).\(ext)"
}

/// A size as a chip says it: 40 KB, 1.2 MB.
public func chatSize(_ bytes: Int) -> String {
    if bytes < 1024 * 1024 { return "\(max(bytes / 1024, 1)) KB" }
    return String(format: "%.1f MB", Double(bytes) / 1024 / 1024)
}

/// Stop's escalation: the agent's own interrupt, then — when the server
/// says it has not stopped (unresponsive) — Force stop, which ends its
/// process and keeps the conversation.
public func chatStopLabel(_ s: ChatSessionState) -> String? {
    guard s.busy else { return nil }
    return s.unresponsive == true ? "Force stop" : "Stop"
}

/// The permissions a chat can run with, by the names the server uses,
/// with what people call them.
public let chatPermissions: [(id: String, label: String)] = [
    ("ask", "Ask"), ("accept_edits", "Accept edits"), ("auto", "Auto"), ("full", "Full access"),
]

/// What the permission menu calls each, at more length than the pill.
public func chatPermissionTitle(_ id: String?) -> String {
    switch id {
    case "accept_edits": return "Accept edits"
    case "auto": return "Approve for me"
    case "full": return "Full access"
    default: return "Ask for approval"
    }
}

/// What each permission lets the agent do unasked, as the menu says it.
public func chatPermissionDetail(_ id: String?) -> String {
    switch id {
    case "accept_edits": return "edits files, asks before commands"
    case "auto": return "decides for itself what to ask"
    case "full": return "asks nothing"
    default: return "asks before edits and commands"
    }
}

public func chatPermissionLabel(_ id: String?) -> String {
    chatPermissions.first { $0.id == id }?.label ?? "Ask"
}

/// The option ids a proposed plan is answered with (internal/chat).
public let chatPlanBuild: [(id: String, label: String)] = [
    ("build_ask", "Ask"), ("build_accept_edits", "Accept edits"), ("build_auto", "Auto"),
]
public let chatPlanKeep = "keep_planning"

// MARK: - finding and keeping place

/// The rows whose text has query in it, any case, in order: what Find in
/// chat steps through. A run of work matches on what each call acted on
/// and its output; a card on its title, its question or its plan.
public func chatFind(_ rows: [ChatRow], _ query: String) -> [String] {
    // Every word, anywhere in what the row shows, in any order — as Find
    // in Chats matches, so a search opened from there finds what it found.
    let words = query.split(whereSeparator: \.isWhitespace).map(String.init)
    guard !words.isEmpty else { return [] }
    func texts(_ r: ChatRow) -> [String?] {
        switch r {
        case .user(let i), .assistant(let i), .note(let i), .plan(let i):
            return [i.text]
        case .ask(let i):
            return [i.approval?.title, i.approval?.detail] + (i.question?.questions.map(\.question) ?? [])
        case .diff(let i):
            return [i.diff?.path] + (i.diff?.hunks ?? [])
        case .agents(let g):
            return g.agents.flatMap { a in [a.item.text] + a.steps.flatMap { [$0.tool?.title, $0.tool?.output] } }
        case .work(let w):
            return w.items.flatMap { [$0.tool?.title, $0.tool?.output, $0.text] }
        case .command(let i), .mail(let i, _):
            return [i.tool?.title, i.tool?.output]
        case .artifact(let c):
            return [c.title, c.url] + c.publishes.map(\.label)
        case .end:
            return []
        }
    }
    return rows.filter { r in
        let all = texts(r).compactMap { $0 }.joined(separator: "\n")
        return !all.isEmpty && words.allSatisfy { all.range(of: $0, options: [.caseInsensitive, .diacriticInsensitive]) != nil }
    }.map(\.id)
}

/// Where the "New" divider goes: before the first row that came while the
/// reader was scrolled back, or nil when they were following along.
/// before is the rows' ids when they stopped following.
public func chatNewMarker(before: [String], now: [String]) -> String? {
    let seen = Set(before)
    return now.first { !seen.contains($0) }
}


// MARK: - rewind and fork

/// What Edit from here can do with a turn: take the conversation back
/// (where the agent can), restore the files (where the turn has a
/// checkpoint), and why not each.
public struct ChatEditChoice: Equatable, Sendable {
    public var rewind: Bool
    public var files: Bool
    public var why: String?
}

public func chatEditChoice(turn: Int, items: [ChatItem], caps: ChatCaps?) -> ChatEditChoice {
    let checkpoint = items.contains { $0.kind == "turn" && $0.turn == turn && !($0.end?.checkpoint ?? "").isEmpty }
    let named = items.contains { $0.kind == "turn" && $0.turn == turn && !($0.end?.ref ?? "").isEmpty }
    let rewind = caps?.rewind == true && named
    var why: String?
    if caps?.rewind != true {
        why = caps?.why?["rewind"] ?? "this agent cannot take its conversation back"
    } else if !named {
        why = "the agent did not name this turn, so it cannot be rewound to"
    }
    return ChatEditChoice(rewind: rewind, files: checkpoint, why: why)
}

/// Whether Fork from here is offered on turn's reply, or why not.
public func chatForkWhy(turn: Int, latest: Int, busy: Bool, caps: ChatCaps?) -> String? {
    guard caps?.fork == true else { return caps?.why?["fork"] ?? "this agent cannot fork its conversation" }
    if caps?.forkLatest == true, turn != latest {
        return caps?.why?["fork_latest"] ?? "only from the latest turn"
    }
    if busy, turn == latest { return "it is still working on this turn" }
    return nil
}

/// Whether a row is of a turn the conversation was rewound past: every
/// item of it marked so by the server.
public func chatRowRewound(_ r: ChatRow) -> Bool {
    switch r {
    case .work(let w): return !w.items.isEmpty && w.items.allSatisfy { $0.meta?["rewound"] == "true" }
    case .agents(let g): return g.agents.allSatisfy { $0.item.meta?["rewound"] == "true" }
    case .artifact(let c): return !c.items.isEmpty && c.items.allSatisfy { $0.meta?["rewound"] == "true" }
    case .mail(let i, _): return i.meta?["rewound"] == "true"
    case .user(let i), .assistant(let i), .command(let i), .diff(let i), .ask(let i), .plan(let i), .end(let i), .note(let i):
        return i.meta?["rewound"] == "true"
    }
}

// MARK: - the composer's / and @ menus

public enum ChatMenuKind: String, Equatable, Sendable {
    case slash = "/"
    case at = "@"
    case skill = "$"
    case pr = "#"
}

/// The menu word being typed: its kind, where it is (UTF-16, from the /
/// or @ to the cursor) and what follows the mark.
public struct ChatMenuToken: Equatable, Sendable {
    public var kind: ChatMenuKind
    public var location: Int
    public var length: Int
    public var query: String
}

/// The / or @ word the cursor is at the end of, if any. A / counts only
/// as the first word of a line — "a/b" or a path mid-sentence is not a
/// command — and an @ only at the start of a word.
public func chatMenuToken(_ text: String, cursor: Int) -> ChatMenuToken? {
    let u = Array(text.utf16)
    guard cursor >= 1, cursor <= u.count else { return nil }
    var start = cursor
    while start > 0 {
        let c = u[start - 1]
        if c == 32 || c == 10 || c == 9 { break }
        start -= 1
    }
    guard start < cursor else { return nil }
    let word = String(utf16CodeUnits: Array(u[start..<cursor]), count: cursor - start)
    guard let first = word.first else { return nil }
    let query = String(word.dropFirst())
    switch first {
    case "@":
        return ChatMenuToken(kind: .at, location: start, length: cursor - start, query: query)
    case "$":
        // A skill's name: letters, digits, - _ . : — "$5" or "$(cmd)" is no skill.
        guard query.allSatisfy({ $0.isLetter || $0.isNumber || "-_.:".contains($0) }), query.first.map({ !$0.isNumber }) ?? true else { return nil }
        return ChatMenuToken(kind: .skill, location: start, length: cursor - start, query: query)
    case "#":
        // A pull request by its number or a word of its title; "##" is a heading.
        guard !query.hasPrefix("#") else { return nil }
        return ChatMenuToken(kind: .pr, location: start, length: cursor - start, query: query)
    case "/":
        // The first word of its line.
        var i = start
        while i > 0, u[i - 1] == 32 || u[i - 1] == 9 { i -= 1 }
        guard i == 0 || u[i - 1] == 10, !query.contains("/") else { return nil }
        return ChatMenuToken(kind: .slash, location: start, length: cursor - start, query: query)
    default:
        return nil
    }
}

/// One choice in a menu.
public struct ChatMenuItem: Equatable, Sendable, Identifiable {
    public enum Action: Equatable, Sendable {
        /// Put this text in place of the word: an agent's command, a file.
        case insert(String)
        /// conch's own command, done at once and not sent.
        case set(model: String?, plan: Bool?, permission: String?)
        /// Mention another session: its last answer goes with the message.
        case session(key: String, name: String)
        /// Put word in, and with the message — while word is still in it —
        /// the line that says what it means: a skill to use, a pull
        /// request.
        case mention(word: String, line: String)
    }
    public var id: String
    public var title: String
    public var detail: String
    public var icon: String
    public var action: Action

    public init(id: String, title: String, detail: String, icon: String, action: Action) {
        self.id = id
        self.title = title
        self.detail = detail
        self.icon = icon
        self.action = action
    }
}

/// How well title matches query: its start best, then a word's start,
/// then anywhere; nil for no match. An empty query matches everything.
func chatMatch(_ title: String, _ query: String) -> Int? {
    let t = title.lowercased(), q = query.lowercased()
    if q.isEmpty { return 0 }
    if t.hasPrefix(q) { return 0 }
    if t.contains(" " + q) || t.contains("-" + q) || t.contains("/" + q) { return 1 }
    if t.contains(q) { return 2 }
    return nil
}

/// The / menu: the agent's own commands, typed for it to run, then
/// conch's — the model, plan mode, the permission — which change what it
/// runs with at once. Only what the agent can do is offered.
public func chatSlashItems(caps: ChatCaps?, state: ChatSessionState, query: String) -> [ChatMenuItem] {
    var items: [(Int, Int, ChatMenuItem)] = []
    var order = 0
    func add(_ it: ChatMenuItem, _ key: String) {
        if let m = chatMatch(key, query) {
            items.append((m, order, it))
            order += 1
        }
    }
    for c in caps?.commands ?? [] {
        let name = c.hasPrefix("/") ? String(c.dropFirst()) : c
        add(ChatMenuItem(id: "cmd:" + name, title: "/" + name, detail: "\(state.label ?? "the agent")'s command",
                         icon: "terminal", action: .insert("/" + name + " ")), name)
    }
    if caps?.setModel == true {
        for m in caps?.models ?? [] where m != state.model {
            add(ChatMenuItem(id: "model:" + m, title: "/model " + m, detail: "use \(m) from the next turn", icon: "cpu",
                             action: .set(model: m, plan: nil, permission: nil)), "model " + m)
        }
    }
    if caps?.plan == true {
        let on = state.plan != true
        add(ChatMenuItem(id: "plan", title: "/plan " + (on ? "on" : "off"),
                         detail: on ? "propose a plan before building" : "leave plan mode", icon: "map",
                         action: .set(model: nil, plan: on, permission: nil)), "plan")
    }
    for p in chatPermissions where caps?.permissions?.contains(p.id) == true && p.id != (state.permission ?? "ask") {
        add(ChatMenuItem(id: "perm:" + p.id, title: "/permission " + p.label.lowercased(),
                         detail: chatPermissionDetail(p.id), icon: "shield",
                         action: .set(model: nil, plan: nil, permission: p.id)), "permission " + p.label)
    }
    return items.sorted { ($0.0, $0.1) < ($1.0, $1.1) }.prefix(12).map(\.2)
}

/// The @ menu: the agent sessions named like the query, then files the
/// checkout's search found.
public func chatAtItems(files: [String], sessions: [(key: String, name: String, agent: String)], query: String) -> [ChatMenuItem] {
    var out: [ChatMenuItem] = []
    let ranked = sessions.compactMap { s in chatMatch(s.name, query).map { ($0, s) } }.sorted { $0.0 < $1.0 }
    for (_, s) in ranked.prefix(4) {
        out.append(ChatMenuItem(id: "session:" + s.key, title: "@" + s.name, detail: "\(s.agent) session · its last answer goes with the message",
                                icon: "message-square", action: .session(key: s.key, name: s.name)))
    }
    for f in files.prefix(8) {
        out.append(ChatMenuItem(id: "file:" + f, title: (f as NSString).lastPathComponent, detail: f, icon: "file-text", action: .insert("@" + f + " ")))
    }
    return out
}

/// The word in a mention of a session: its name with each run of
/// anything but letters, digits, _ and . made one -, so it ends at the
/// next space.
public func chatMentionName(_ name: String) -> String {
    var out = ""
    for c in name {
        if c.isLetter || c.isNumber || c == "_" || c == "." {
            out.append(c)
        } else if !out.hasSuffix("-") {
            out.append("-")
        }
    }
    let s = out.trimmingCharacters(in: CharacterSet(charactersIn: "-"))
    return s.isEmpty ? "session" : s
}

/// The sessions an @ can name, each by a word of its own: its name, and
/// where two share one, the pane's id after it.
public func chatMentionables(_ panes: [(key: String, id: String, name: String, agent: String)]) -> [(key: String, name: String, agent: String)] {
    var count: [String: Int] = [:]
    for p in panes { count[chatMentionName(p.name), default: 0] += 1 }
    return panes.map { p in
        let n = chatMentionName(p.name)
        return (key: p.key, name: count[n, default: 0] > 1 ? n + "-" + p.id : n, agent: p.agent)
    }
}

/// The $ menu: the skills the agent loads in its checkout, by name.
public func chatSkillItems(_ skills: [(name: String, path: String?, detail: String?)], query: String) -> [ChatMenuItem] {
    let ranked = skills.enumerated().compactMap { i, s in chatMatch(s.name, query).map { ($0, i, s) } }
        .sorted { ($0.0, $0.1) < ($1.0, $1.1) }
    return ranked.prefix(10).map { _, _, s in
        let word = "$" + chatMentionName(s.name)
        var line = "Use the \(s.name) skill"
        if let p = s.path, !p.isEmpty { line += " (\(p))" }
        return ChatMenuItem(id: "skill:" + s.name, title: word, detail: s.detail.flatMap { $0.isEmpty ? nil : $0 } ?? "a skill",
                            icon: "wrench", action: .mention(word: word, line: line + "."))
    }
}

/// A pull request as the # menu offers it.
public struct ChatPR: Equatable, Sendable {
    public var number: Int
    public var title: String
    public var branch: String
    public var state: String
    public var url: String
    public init(number: Int, title: String, branch: String, state: String, url: String) {
        self.number = number
        self.title = title
        self.branch = branch
        self.state = state
        self.url = url
    }
}

/// The # menu: the project's pull requests, open ones first, newest
/// first, matched by number or by a word of the title.
public func chatPRItems(_ prs: [ChatPR], query: String) -> [ChatMenuItem] {
    let q = query.trimmingCharacters(in: .whitespaces)
    let matched = prs.filter { p in
        q.isEmpty || String(p.number).hasPrefix(q) || chatMatch(p.title, q) != nil || chatMatch(p.branch, q) != nil
    }
    let sorted = matched.sorted { a, b in
        let ao = a.state.uppercased() == "OPEN", bo = b.state.uppercased() == "OPEN"
        return ao != bo ? ao : a.number > b.number
    }
    return sorted.prefix(10).map { p in
        let word = "#\(p.number)"
        let state = p.state.isEmpty ? "" : " · " + p.state.lowercased()
        return ChatMenuItem(id: "pr:\(p.number)", title: word + " " + p.title, detail: p.branch + state, icon: "git-pull-request",
                            action: .mention(word: word, line: "\(word) is the pull request “\(p.title)” on \(p.branch): \(p.url)"))
    }
}

/// The lines that go with a message for what it still mentions.
public func chatMentionLines(_ text: String, _ mentions: [String: String]) -> String {
    mentions.keys.sorted().filter { w in
        // The word whole: #12 is not mentioned by #123.
        var from = text.startIndex
        while let r = text.range(of: w, range: from..<text.endIndex) {
            let after = r.upperBound == text.endIndex ? nil : text[r.upperBound]
            if after == nil || !(after!.isLetter || after!.isNumber || "-_.".contains(after!)) { return true }
            from = r.upperBound
        }
        return false
    }.map { "\n" + mentions[$0]! }.joined()
}

/// The last lines of a running command's output, as plain text: what its
/// row shows while it runs. Terminal escapes are taken out, a line redrawn
/// with \r is its newest, and the line being written is kept.
public func chatOutputTail(_ out: String, lines: Int = 6) -> String {
    var s = out
    // CSI sequences (colours, erases, cursor moves) and other escapes.
    if let re = try? NSRegularExpression(pattern: "\u{1B}\\[[0-9;?]*[ -/]*[@-~]|\u{1B}[@-Z\\\\-_]") {
        s = re.stringByReplacingMatches(in: s, range: NSRange(s.startIndex..., in: s), withTemplate: "")
    }
    var out: [String] = []
    for raw in s.split(separator: "\n", omittingEmptySubsequences: false) {
        let line = raw.split(separator: "\r", omittingEmptySubsequences: false).last(where: { !$0.isEmpty }).map(String.init) ?? ""
        out.append(line)
    }
    while let last = out.last, last.trimmingCharacters(in: .whitespaces).isEmpty { out.removeLast() }
    return out.suffix(lines).joined(separator: "\n")
}

/// What ⌘↑ in an empty composer edits: the newest queued message where it
/// waits, else the newest message sent (by Edit from here) — not one a
/// rewind took back, nor one from before the chat began.
public enum ChatLastEdit: Equatable, Sendable {
    case queued(String, String) // its id and text
    case sent(String) // the item's id
}

public func chatLastEdit(queue: [ChatQueued], items: [ChatItem]) -> ChatLastEdit? {
    if let q = queue.last { return .queued(q.id, q.text) }
    if let u = items.last(where: { $0.kind == "user" && $0.turn >= 1 && $0.meta?["rewound"] != "true" }) { return .sent(u.id) }
    return nil
}

/// How full the context was at a turn's end, and by how much the turn
/// changed it: "12% of context (+3%)". nil where the agent does not say.
public func chatContextLine(_ c: Double?, previous: Double?) -> String? {
    guard let c, c > 0 else { return nil }
    let pct = Int((c * 100).rounded())
    var s = pct < 1 ? "<1% of context" : "\(pct)% of context"
    if let p = previous, p > 0 {
        let d = Int(((c - p) * 100).rounded())
        if d >= 1 { s += " (+\(d)%)" } else if d <= -1 { s += " (−\(-d)%)" }
    }
    return s
}

/// Said over the box once the context is 80% full.
public func chatContextWarning(_ c: Double?) -> String? {
    guard let c, c >= 0.8 else { return nil }
    return "Context \(Int((c * 100).rounded()))% full: compact it before it fills, or the agent compacts on its own"
}

/// Why an agent cannot open as a chat, said where the option is greyed
/// out — on hover and when it is clicked; nil when it can.
public func chatUnsupported(title: String, chat: String?, noChat: String?) -> String? {
    guard (chat ?? "").isEmpty else { return nil }
    let why = (noChat ?? "").trimmingCharacters(in: .whitespaces)
    return "\(title) can't open as a chat: " + (why.isEmpty ? "it has no protocol conch speaks, so it runs in its terminal" : why)
}

/// Whether an attached file is a picture, shown on its message as one
/// rather than by its name.
public func chatIsImage(_ path: String) -> Bool {
    let ext = (path as NSString).pathExtension.lowercased()
    return ["png", "jpg", "jpeg", "gif", "webp", "heic", "tif", "tiff", "bmp"].contains(ext)
}

/// A file a reply names that the chat can show: a picture inline, other
/// media (a video, a recording, a PDF) a click away.
public struct ChatMedia: Equatable, Sendable {
    /// unknown: a link on a media host with nothing to say what it is,
    /// asked of its server only when the person asks to see it.
    /// page: an HTML file on this disk — an interactive chart (Plotly,
    /// Bokeh, Vega) as tools save one — shown live.
    /// table: CSV or TSV; office: what Quick Look draws (spreadsheets,
    /// documents, slides); json; database: SQLite.
    public enum Kind: Equatable, Sendable { case image, video, audio, document, unknown, page, table, office, json, database }
    /// A file's path, or a URL when online.
    public var path: String
    public var kind: Kind
    /// A link rather than a file on this disk.
    public var online = false
    /// A video site's own player for it (YouTube, Vimeo), which a page
    /// plays and a media player cannot.
    public var embed: String?

    public init(path: String, kind: Kind, online: Bool = false, embed: String? = nil) {
        self.path = path
        self.kind = kind
        self.online = online
        self.embed = embed
    }
}

/// What an online link is to the chat: a video site's video, or a media
/// file by its extension; nil for any other page.
func chatOnlineMedia(_ link: String) -> ChatMedia? {
    guard let u = URLComponents(string: link), let host = u.host?.lowercased() else { return nil }
    let parts = u.path.split(separator: "/").map(String.init)
    func ok(_ id: String) -> Bool { !id.isEmpty && id.allSatisfy { $0.isLetter || $0.isNumber || $0 == "_" || $0 == "-" } }
    if host.hasSuffix("youtube.com") {
        let id = parts.first == "watch" ? (u.queryItems?.first { $0.name == "v" }?.value ?? "")
            : (parts.count >= 2 && ["shorts", "embed", "live"].contains(parts[0]) ? parts[1] : "")
        if ok(id) { return ChatMedia(path: link, kind: .video, online: true, embed: "https://www.youtube-nocookie.com/embed/" + id) }
        return nil
    }
    if host == "youtu.be", let id = parts.first, ok(id) {
        return ChatMedia(path: link, kind: .video, online: true, embed: "https://www.youtube-nocookie.com/embed/" + id)
    }
    if host.hasSuffix("vimeo.com"), let id = parts.last, !id.isEmpty, id.allSatisfy(\.isNumber) {
        return ChatMedia(path: link, kind: .video, online: true, embed: "https://player.vimeo.com/video/" + id)
    }
    switch (u.path as NSString).pathExtension.lowercased() {
    case "mp4", "mov", "m4v", "webm", "m3u8": return ChatMedia(path: link, kind: .video, online: true)
    case "mp3", "wav", "m4a", "aac", "ogg", "flac": return ChatMedia(path: link, kind: .audio, online: true)
    case "png", "jpg", "jpeg", "gif", "webp", "heic", "bmp", "avif": return ChatMedia(path: link, kind: .image, online: true)
    case "pdf": return ChatMedia(path: link, kind: .document, online: true)
    default: break
    }
    // Hosts that serve pictures and videos under names that do not say so.
    let mediaHosts = ["gstatic.com", "googleusercontent.com", "imgur.com", "twimg.com", "giphy.com", "fbcdn.net",
                      "cdninstagram.com", "redd.it", "unsplash.com", "pexels.com", "githubusercontent.com"]
    if mediaHosts.contains(where: { host == $0 || host.hasSuffix("." + $0) }) {
        return ChatMedia(path: link, kind: .unknown, online: true)
    }
    return nil
}

/// What a server's Content-Type says a link is; nil for anything the chat
/// does not show (a page).
public func chatMediaKind(contentType: String?) -> ChatMedia.Kind? {
    guard let t = contentType?.split(separator: ";").first?.trimmingCharacters(in: .whitespaces).lowercased() else { return nil }
    if t.hasPrefix("image/") { return .image }
    if t.hasPrefix("video/") || t == "application/vnd.apple.mpegurl" || t == "application/x-mpegurl" { return .video }
    if t.hasPrefix("audio/") { return .audio }
    if t == "application/pdf" { return .document }
    return nil
}

/// The media files a reply names — an agent that made a chart or a
/// screenshot says where it put it — in the order named, each once: whole
/// paths, ~/ ones, and words with a media file's extension taken from cwd.
/// A URL is not a file here.
public func chatMedia(in text: String, cwd: String?, home: String) -> [ChatMedia] {
    let kinds: [String: ChatMedia.Kind] = [
        "png": .image, "jpg": .image, "jpeg": .image, "gif": .image, "webp": .image, "heic": .image, "bmp": .image, "tif": .image, "tiff": .image, "svg": .image,
        "mp4": .video, "mov": .video, "m4v": .video, "webm": .video,
        "mp3": .audio, "wav": .audio, "m4a": .audio,
        "pdf": .document,
        "html": .page, "htm": .page,
        "csv": .table, "tsv": .table,
        "xlsx": .office, "xls": .office, "numbers": .office, "docx": .office, "doc": .office, "pages": .office,
        "pptx": .office, "ppt": .office, "key": .office, "rtf": .office, "odt": .office, "ods": .office,
        "json": .json, "jsonl": .json, "ndjson": .json,
        "sqlite": .database, "sqlite3": .database, "db": .database,
    ]
    guard let re = try? NSRegularExpression(pattern: #"(?:!\[[^\]]*\]\(([^)\s]+)\))|((?:~/|/|\.{0,2}/?)?[A-Za-z0-9_@%+.\-/]+\.[A-Za-z0-9]{2,7})"#) else { return [] }
    var found: [(at: Int, media: ChatMedia)] = []
    var seen = Set<String>()
    let ns = text as NSString
    // Links first: a video site's, or a media file's.
    var links: [NSRange] = []
    if let web = try? NSRegularExpression(pattern: #"https?://[^\s<>"'`)\]]+"#) {
        for m in web.matches(in: text, range: NSRange(location: 0, length: ns.length)) {
            links.append(m.range)
            var link = ns.substring(with: m.range)
            while let c = link.last, ".,;:!?".contains(c) { link.removeLast() }
            if let media = chatOnlineMedia(link), seen.insert(link).inserted { found.append((m.range.location, media)) }
        }
    }
    for m in re.matches(in: text, range: NSRange(location: 0, length: ns.length)) {
        let r = m.range(at: 1).location != NSNotFound ? m.range(at: 1) : m.range(at: 2)
        if links.contains(where: { NSIntersectionRange($0, r).length > 0 }) { continue }
        var word = ns.substring(with: r)
        // A URL's host or path: not a file on this disk.
        if r.location >= 3, ns.substring(with: NSRange(location: r.location - 3, length: 3)) == "://" { continue }
        if r.location > 0, ["/", ":"].contains(ns.substring(with: NSRange(location: r.location - 1, length: 1))) { continue }
        if word.contains("//") { continue }
        while word.hasSuffix(".") { word.removeLast() }
        guard let kind = kinds[(word as NSString).pathExtension.lowercased()] else { continue }
        let path: String
        if word.hasPrefix("/") {
            path = word
        } else if word.hasPrefix("~/") {
            path = home + "/" + word.dropFirst(2)
        } else if let cwd, !cwd.isEmpty {
            path = ((cwd as NSString).appendingPathComponent(word) as NSString).standardizingPath
        } else {
            continue
        }
        if seen.insert(path).inserted { found.append((r.location, ChatMedia(path: path, kind: kind))) }
    }
    return found.sorted { $0.at < $1.at }.map(\.media)
}

/// Zooming a picture: fit to the box, steps in and out, 10% to 800%.
public enum ChatZoom {
    public static let steps: [Double] = [0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4, 6, 8]

    /// The scale that shows all of the picture in box, at most its own size.
    public static func fit(image: CGSize, box: CGSize) -> Double {
        guard image.width > 0, image.height > 0, box.width > 0, box.height > 0 else { return 1 }
        return min(1, Double(min(box.width / image.width, box.height / image.height)))
    }

    public static func clamp(_ z: Double) -> Double { min(max(z, steps.first!), steps.last!) }
    public static func zoomIn(_ z: Double) -> Double { steps.first { $0 > z + 0.001 } ?? steps.last! }
    public static func zoomOut(_ z: Double) -> Double { steps.last { $0 < z - 0.001 } ?? steps.first! }
    public static func label(_ z: Double) -> String { "\(Int((z * 100).rounded()))%" }
}

/// CSV (or TSV) as rows: quoted fields may hold the separator, newlines
/// and doubled quotes; a trailing newline adds no row.
public func chatCSV(_ text: String, separator: Character) -> [[String]] {
    var rows: [[String]] = []
    var row: [String] = []
    var field = ""
    var quoted = false
    var chars = Array(text)
    // "\r\n" is one Character to Swift.
    if chars.last == "\n" || chars.last == "\r\n" { chars.removeLast() }
    if chars.last == "\r" { chars.removeLast() }
    if chars.isEmpty { return [] }
    var i = 0
    while i < chars.count {
        let c = chars[i]
        if quoted {
            if c == "\"" {
                if i + 1 < chars.count, chars[i + 1] == "\"" { field.append("\""); i += 1 } else { quoted = false }
            } else {
                field.append(c)
            }
        } else if c == "\"" && field.isEmpty {
            quoted = true
        } else if c == separator {
            row.append(field); field = ""
        } else if c == "\n" || c == "\r\n" {
            row.append(field); field = ""
            rows.append(row); row = []
        } else if c == "\r" {
            // a lone CR, or the CR of CRLF read as two
        } else {
            field.append(c)
        }
        i += 1
    }
    row.append(field)
    rows.append(row)
    return rows
}

/// The rows under the header sorted by a column: numbers as numbers, then
/// the rest as text.
public func chatSortRows(_ rows: [[String]], column: Int, ascending: Bool) -> [[String]] {
    guard let head = rows.first, column >= 0, column < head.count else { return rows }
    let body = rows.dropFirst().sorted { a, b in
        let x = column < a.count ? a[column] : "", y = column < b.count ? b[column] : ""
        let less: Bool
        switch (Double(x), Double(y)) {
        case let (p?, q?): less = p < q
        case (.some, nil): less = true
        case (nil, .some): less = false
        default: less = x.localizedStandardCompare(y) == .orderedAscending
        }
        return ascending ? less : !less && x != y
    }
    return [head] + body
}

/// A JSON value as a tree to fold: its key, a one-line summary, and its
/// children, in the file's own order. JSON Lines (one value a line) is a
/// list of lines.
public struct ChatJSONNode: Identifiable, Sendable {
    public var id: String
    public var key: String
    public var summary: String
    public var children: [ChatJSONNode]

    public static func parse(_ data: Data) -> ChatJSONNode? {
        let bytes = [UInt8](data)
        var r = JSONReader(b: bytes)
        if let n = r.value(key: "", path: "$"), r.atEnd() { return n }
        // JSON Lines.
        var kids: [ChatJSONNode] = []
        var lineNo = 0
        for line in bytes.split(separator: UInt8(ascii: "\n")) {
            var lr = JSONReader(b: Array(line))
            lr.space()
            if lr.atEnd() { continue }
            lineNo += 1
            guard let n = lr.value(key: String(lineNo), path: "$\(lineNo)"), lr.atEnd() else { return nil }
            kids.append(n)
        }
        guard !kids.isEmpty else { return nil }
        return ChatJSONNode(id: "$", key: "", summary: "[\(kids.count) lines]", children: kids)
    }
}

/// A small JSON reader that keeps an object's keys in order.
struct JSONReader {
    let b: [UInt8]
    var i = 0
    var depth = 0

    mutating func space() { while i < b.count, [0x20, 0x09, 0x0A, 0x0D].contains(b[i]) { i += 1 } }
    mutating func atEnd() -> Bool { space(); return i >= b.count }

    mutating func value(key: String, path: String) -> ChatJSONNode? {
        space()
        guard i < b.count, depth < 200 else { return nil }
        switch b[i] {
        case UInt8(ascii: "{"):
            i += 1; depth += 1; defer { depth -= 1 }
            var kids: [ChatJSONNode] = []
            space()
            if i < b.count, b[i] == UInt8(ascii: "}") { i += 1; return ChatJSONNode(id: path, key: key, summary: "{0 keys}", children: []) }
            while true {
                space()
                guard let k = string() else { return nil }
                space()
                guard i < b.count, b[i] == UInt8(ascii: ":") else { return nil }
                i += 1
                guard let v = value(key: k, path: path + "." + k) else { return nil }
                kids.append(v)
                space()
                guard i < b.count else { return nil }
                if b[i] == UInt8(ascii: ",") { i += 1; continue }
                if b[i] == UInt8(ascii: "}") { i += 1; break }
                return nil
            }
            return ChatJSONNode(id: path, key: key, summary: "{\(kids.count) \(kids.count == 1 ? "key" : "keys")}", children: kids)
        case UInt8(ascii: "["):
            i += 1; depth += 1; defer { depth -= 1 }
            var kids: [ChatJSONNode] = []
            space()
            if i < b.count, b[i] == UInt8(ascii: "]") { i += 1; return ChatJSONNode(id: path, key: key, summary: "[0 items]", children: []) }
            while true {
                guard let v = value(key: String(kids.count), path: path + "[\(kids.count)]") else { return nil }
                kids.append(v)
                space()
                guard i < b.count else { return nil }
                if b[i] == UInt8(ascii: ",") { i += 1; continue }
                if b[i] == UInt8(ascii: "]") { i += 1; break }
                return nil
            }
            return ChatJSONNode(id: path, key: key, summary: "[\(kids.count) \(kids.count == 1 ? "item" : "items")]", children: kids)
        case UInt8(ascii: "\""):
            guard let s = string() else { return nil }
            return ChatJSONNode(id: path, key: key, summary: "\"" + (s.count > 200 ? String(s.prefix(200)) + "…" : s) + "\"", children: [])
        default:
            let start = i
            while i < b.count, !",]} \t\r\n".utf8.contains(b[i]) { i += 1 }
            guard let word = String(bytes: b[start..<i], encoding: .utf8), !word.isEmpty else { return nil }
            guard ["true", "false", "null"].contains(word) || Double(word) != nil else { return nil }
            return ChatJSONNode(id: path, key: key, summary: word, children: [])
        }
    }

    /// A string at i, its escapes read.
    mutating func string() -> String? {
        guard i < b.count, b[i] == UInt8(ascii: "\"") else { return nil }
        let start = i
        i += 1
        var escaped = false
        while i < b.count {
            if escaped { escaped = false } else if b[i] == UInt8(ascii: "\\") { escaped = true } else if b[i] == UInt8(ascii: "\"") { break }
            i += 1
        }
        guard i < b.count else { return nil }
        i += 1
        return (try? JSONSerialization.jsonObject(with: Data(b[start..<i]), options: [.fragmentsAllowed])) as? String
    }
}

/// A fenced block drawn as a diagram rather than code: Mermaid's.
public func chatIsDiagram(_ fence: String) -> Bool { fence.lowercased() == "mermaid" }

/// The page that draws a Mermaid diagram: its text escaped so it cannot
/// be markup of the page, mermaid pinned and strict.
public func chatDiagramHTML(_ code: String, dark: Bool) -> String {
    let esc = code.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(of: "<", with: "&lt;").replacingOccurrences(of: ">", with: "&gt;")
    return """
    <!doctype html><meta charset="utf-8">
    <style>html,body{margin:0;background:transparent}body{display:flex;justify-content:center;padding:12px}</style>
    <pre class="mermaid">\(esc)</pre>
    <script src="https://cdn.jsdelivr.net/npm/mermaid@11.4.1/dist/mermaid.min.js"></script>
    <script>mermaid.initialize({ startOnLoad: true, theme: '\(dark ? "dark" : "default")', securityLevel: 'strict' });</script>
    """
}

// MARK: - comparing two answers (Ask Another Agent)

/// The turn a chat answered a race's question on: the asking chat's own
/// (asked), or the other's — where the question came with what was
/// carried — else none yet.
public func chatRaceTurn(_ items: [ChatItem], question: String?, asked: Int) -> Int? {
    if let u = items.first(where: { $0.kind == "user" && $0.meta?["context"] == "carried" && ($0.text == question || question == nil) }) {
        return u.turn
    }
    if items.contains(where: { $0.kind == "user" && $0.turn == asked && ($0.text == question || question == nil) }) {
        return asked
    }
    return nil
}

/// One side of a comparison: what the agent answered on its turn, and
/// what it took.
public struct ChatRaceSummary: Equatable, Sendable {
    public enum State: Equatable, Sendable { case waiting, working, done, failed, stopped }
    public var state: State
    public var answer: String
    public var durationMs: Int64?
    public var reads: Int
    public var commands: Int
    public var context: Double?
    public var error: String?
}

public func chatRaceSummary(_ items: [ChatItem], turn: Int, working: Bool) -> ChatRaceSummary {
    let mine = items.filter { $0.turn == turn }
    let end = mine.last { $0.kind == "turn" }?.end
    let kinds = mine.filter { $0.kind == "tool" }.map { $0.tool?.kind ?? "" }
    var state: ChatRaceSummary.State
    switch end?.stop {
    case "done"?: state = .done
    case "failed"?, "agent_ended"?: state = .failed
    case "interrupted"?: state = .stopped
    default: state = mine.isEmpty ? .waiting : (working ? .working : .waiting)
    }
    return ChatRaceSummary(state: state, answer: mine.last { $0.kind == "assistant" }?.text ?? "",
                           durationMs: end?.durationMs, reads: kinds.filter { $0 == "read" }.count,
                           commands: kinds.filter { $0 == "execute" }.count, context: end?.context, error: end?.error)
}

/// A file one side or both changed, for the comparison's rows.
public struct ChatRaceFile: Equatable, Sendable {
    public enum Who: Equatable, Sendable { case both, left, right }
    public var path: String
    public var who: Who
    public var left: FileChange?
    public var right: FileChange?
}

/// The two sides' files: those both changed first, then each one's own,
/// by path.
public func chatRaceFiles(left: [FileChange], right: [FileChange]) -> [ChatRaceFile] {
    let l = Dictionary(left.map { ($0.path, $0) }, uniquingKeysWith: { a, _ in a })
    let r = Dictionary(right.map { ($0.path, $0) }, uniquingKeysWith: { a, _ in a })
    let paths = Set(l.keys).union(r.keys)
    let rows = paths.map { p in
        ChatRaceFile(path: p, who: l[p] != nil && r[p] != nil ? .both : (l[p] != nil ? .left : .right), left: l[p], right: r[p])
    }
    let rank: (ChatRaceFile.Who) -> Int = { $0 == .both ? 0 : ($0 == .right ? 1 : 2) }
    return rows.sorted { (rank($0.who), $0.path) < (rank($1.who), $1.path) }
}

/// Whether both sides changed a file the same way: the same lines taken
/// out and put in, whatever the hunks' headers say.
public func chatRaceSame(left: String, right: String) -> Bool {
    func body(_ d: String) -> [String] {
        d.split(separator: "\n").map(String.init).filter { ($0.hasPrefix("+") || $0.hasPrefix("-")) && !$0.hasPrefix("+++") && !$0.hasPrefix("---") }
    }
    return body(left) == body(right)
}

/// What Retry sends again for a turn that failed or was stopped: its own
/// message (not a steer into it) and the files it carried; nil for a turn
/// that went well, or one with no message to send.
public func chatRetry(_ items: [ChatItem], turn: Int) -> (text: String, files: [String])? {
    guard let stop = items.last(where: { $0.kind == "turn" && $0.turn == turn })?.end?.stop,
          stop == "failed" || stop == "interrupted" || stop == "agent_ended",
          let u = items.first(where: { $0.kind == "user" && $0.turn == turn && $0.meta?["steer"] != "true" }),
          !(u.text ?? "").isEmpty || !(u.files ?? []).isEmpty else { return nil }
    return (u.text ?? "", u.files ?? [])
}

/// What is half-written in a chat's box.
public struct ChatDraft: Codable, Equatable, Sendable {
    public var text: String
    public var files: [String]
    public var at: Date?

    public init(text: String, files: [String], at: Date? = nil) {
        self.text = text
        self.files = files
        self.at = at
    }

    public static func == (a: ChatDraft, b: ChatDraft) -> Bool { a.text == b.text && a.files == b.files }
}

/// Drafts kept across the app starting again, by the conversation they
/// belong to (the chat's agent and session) — a pane's id is the server's
/// and is given again after it restarts. Old ones are forgotten.
public struct ChatDrafts {
    let defaults: UserDefaults
    static let key = "chatDrafts"

    public init(defaults: UserDefaults = .standard) { self.defaults = defaults }

    private func all() -> [String: ChatDraft] {
        guard let d = defaults.data(forKey: Self.key) else { return [:] }
        return (try? JSONDecoder().decode([String: ChatDraft].self, from: d)) ?? [:]
    }

    private func put(_ m: [String: ChatDraft]) {
        defaults.set(try? JSONEncoder().encode(m), forKey: Self.key)
    }

    public func draft(for conversation: String) -> ChatDraft? { all()[conversation] }

    /// Kept, or forgotten when empty.
    public mutating func save(_ d: ChatDraft, for conversation: String, now: Date = Date()) {
        var m = all()
        if d.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && d.files.isEmpty {
            guard m.removeValue(forKey: conversation) != nil else { return }
        } else {
            var d = d
            d.at = now
            m[conversation] = d
        }
        put(m)
    }

    /// The chat took another conversation (a switch, /clear): its draft
    /// goes with it.
    public mutating func move(from: String, to: String) {
        var m = all()
        guard from != to, let d = m.removeValue(forKey: from) else { return }
        m[to] = d
        put(m)
    }

    /// Forgets drafts older than keep, and all but the newest max.
    public mutating func prune(now: Date = Date(), keep: TimeInterval = 30 * 86400, max: Int = 200) {
        var m = all().filter { now.timeIntervalSince($0.value.at ?? now) <= keep }
        if m.count > max {
            let newest = m.sorted { ($0.value.at ?? .distantPast) > ($1.value.at ?? .distantPast) }.prefix(max).map(\.key)
            m = m.filter { newest.contains($0.key) }
        }
        put(m)
    }
}

/// A chat as Markdown, to copy or save: each turn's message, its files,
/// what each agent answered, the files it changed and how the turn went,
/// with the notes between (a switch, a cleared context). Steers are
/// quoted under the message; what was rewound is left out.
public func chatMarkdown(_ items: [ChatItem], title: String, agent: (String) -> String, current: String?) -> String {
    var out = "# \(title)\n\n"
    var turn = -1
    for it in items where it.meta?["rewound"] != "true" {
        if it.kind == "user", it.meta?["steer"] != "true", it.turn != turn, it.turn >= 1 {
            turn = it.turn
            out += "## \(it.turn)\n\n"
        }
        switch it.kind {
        case "user":
            let text = (it.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if it.meta?["steer"] == "true" {
                out += "> Steered: \(text)\n\n"
            } else {
                out += "**You:** \(text)\n\n"
                let files = (it.files ?? []).map { ($0 as NSString).lastPathComponent }
                if !files.isEmpty { out += "Attached: \(files.joined(separator: ", "))\n\n" }
            }
        case "assistant":
            let who = agent(it.meta?["agent"] ?? current ?? "")
            out += "**\(who.isEmpty ? "Agent" : who):** \((it.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines))\n\n"
        case "diff":
            if let d = it.diff { out += "Changed `\(d.path)` (+\(d.added) −\(d.removed))\n\n" }
        case "turn":
            if let e = it.end { out += "*\(chatTurnLine(e))*\n\n" }
        case "note":
            if let t = it.text, !t.isEmpty { out += "> \(t)\n\n" }
        default:
            break
        }
    }
    // One newline at the end, as a file has.
    while out.hasSuffix("\n\n") { out.removeLast() }
    return out
}

// MARK: - find across every chat (chat.search)

public struct ChatSearchHit: Decodable, Equatable, Sendable, Identifiable {
    public var chat: String
    public var pane: String?
    public var agent: String?
    public var session: String?
    public var name: String?
    public var cwd: String?
    public var turn: Int
    public var item: String
    public var kind: String
    public var text: String
    public var time: Date?
    public var id: String { chat + "#" + item }
}

public struct ChatSearchResult: Decodable, Sendable {
    public var hits: [ChatSearchHit]
    public var more: Bool?
}

/// One chat's hits, under its name: the machine's pane key where it is
/// open, nil where it is closed.
public struct ChatSearchGroup: Identifiable, Sendable {
    public var chat: String
    public var machine: String
    public var pane: String?
    public var agent: String
    public var session: String
    public var name: String?
    public var cwd: String?
    public var newest: Date?
    public var hits: [ChatSearchHit]
    public var id: String { machine + "|" + chat }
}

/// Hits by chat, in the order the server gave them (newest chat first).
public func chatSearchGroups(_ hits: [ChatSearchHit], machine: String) -> [ChatSearchGroup] {
    var out: [ChatSearchGroup] = []
    var at: [String: Int] = [:]
    for h in hits {
        if let i = at[h.chat] {
            out[i].hits.append(h)
            if out[i].name == nil { out[i].name = h.name }
            if let t = h.time, t > (out[i].newest ?? .distantPast) { out[i].newest = t }
            continue
        }
        at[h.chat] = out.count
        out.append(ChatSearchGroup(chat: h.chat, machine: machine, pane: h.pane.map { key(machine, $0) }, agent: h.agent ?? "",
                                   session: h.session ?? "", name: h.name, cwd: h.cwd, newest: h.time, hits: [h]))
    }
    return out
}

/// Who a hit is: "you asked", "Claude Code answered", "Codex ran".
public func chatSearchWho(_ h: ChatSearchHit, agent: (String) -> String) -> String {
    switch h.kind {
    case "user": return "you asked"
    case "tool": return agent(h.agent ?? "") + " ran"
    default: return agent(h.agent ?? "") + " answered"
    }
}

/// Where the query's words are in text, any case, each place, in order.
public func chatSearchMarks(_ text: String, query: String) -> [Range<String.Index>] {
    var out: [Range<String.Index>] = []
    for w in query.split(whereSeparator: \.isWhitespace) {
        var from = text.startIndex
        while let r = text.range(of: w, options: [.caseInsensitive], range: from..<text.endIndex) {
            out.append(r)
            from = r.upperBound
        }
    }
    return out.sorted { $0.lowerBound < $1.lowerBound }
}

/// Files put on a message (the + button, a drop): each once, in the order
/// given, a folder left out.
public func chatAddFiles(_ existing: [String], _ new: [String]) -> [String] {
    var out = existing
    for p in new where !p.hasSuffix("/") && !out.contains(p) { out.append(p) }
    return out
}

/// How a file named in a chat on another machine reaches this Mac: fetched
/// through that machine's conch (fs.download) by itself (a picture), when
/// asked for (anything bigger), or not at all (a link, which is no file
/// there).
public enum ChatRemoteFetch: Equatable, Sendable { case auto, asked, never }

public func chatRemoteFetch(_ m: ChatMedia) -> ChatRemoteFetch {
    if m.online { return .never }
    return m.kind == .image ? .auto : .asked
}

/// What a whole chat has taken: its turns and how they ended, time worked,
/// commands and reads, the files it changed (each once) and by how much,
/// what it cost where the agent said (an API key; nil on a plan), and its
/// context now. What was rewound is left out.
public struct ChatSummary: Equatable, Sendable {
    public var turns = 0
    public var failed = 0
    public var stopped = 0
    public var workedMs: Int64 = 0
    public var commands = 0
    public var reads = 0
    public var files: [String] = []
    public var added = 0
    public var removed = 0
    public var cost: Double?
    public var context: Double?
}

public func chatSummary(_ items: [ChatItem]) -> ChatSummary {
    var s = ChatSummary()
    for it in items where it.meta?["rewound"] != "true" {
        switch it.kind {
        case "turn":
            guard let e = it.end else { continue }
            s.turns += 1
            s.workedMs += e.durationMs ?? 0
            if e.stop == "failed" || e.stop == "agent_ended" { s.failed += 1 }
            if e.stop == "interrupted" { s.stopped += 1 }
            if let c = e.cost, c > 0 { s.cost = (s.cost ?? 0) + c }
            if let c = e.context, c > 0 { s.context = c }
        case "tool":
            if it.tool?.kind == "execute" { s.commands += 1 }
            if it.tool?.kind == "read" { s.reads += 1 }
        case "diff":
            guard let d = it.diff else { continue }
            if !s.files.contains(d.path) { s.files.append(d.path) }
            s.added += d.added
            s.removed += d.removed
        default:
            break
        }
    }
    return s
}

/// How a task from the app opens: a chat or a terminal, and why not a
/// chat when one was wanted.
public struct TaskChat: Equatable, Sendable {
    public var chat: Bool
    public var why: String?
    public init(chat: Bool, why: String?) { self.chat = chat; self.why = why }
}

/// taskChat follows the agent's own choice for its new sessions (Settings
/// → Agents, Opens as): a chat only where the agent has a chat mode and
/// the machine's conch starts a task as one (chat.task.v1) — an older one
/// would start a terminal and say nothing, so it is said here.
public func taskChat(_ agent: AgentAvailability?, capabilities: [String]?, machineName: String) -> TaskChat {
    guard let agent, agent.opensAs == "chat" else { return TaskChat(chat: false, why: nil) }
    let title = agent.label ?? agent.name
    if let why = chatUnsupported(title: title, chat: agent.chat, noChat: agent.noChat) {
        return TaskChat(chat: false, why: why + ". The task starts in a terminal")
    }
    let caps = capabilities ?? []
    guard caps.contains(chatCapability), caps.contains(chatTaskCapability) else {
        return TaskChat(chat: false, why: "conch on \(machineName) can't start a task as a chat; upgrade it (conch machine upgrade). The task starts in a terminal")
    }
    return TaskChat(chat: true, why: nil)
}

/// How much larger a chat's text is than the window's around it: a
/// conversation is read rather than glanced at, so its 13-point body is
/// 15. The window's own Text Size ([app] text_size) still scales both.
public let chatTextScale = 15.0 / 13.0

/// What a piece of a chat's text is: what it says (a message, an answer,
/// a question) or what it says about itself (what it ran, how long a turn
/// took, what was allowed), which sits under the body at the window's size.
public enum ChatTextRole: Sendable { case body, meta }

/// chatFontSize is size in a chat, to the half point: the body larger
/// than the window's text, the lines about the work as the window's.
public func chatFontSize(_ size: Double, _ role: ChatTextRole = .body) -> Double {
    role == .meta ? size : (size * chatTextScale * 2).rounded() / 2
}
