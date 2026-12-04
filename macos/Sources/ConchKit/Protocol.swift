import Foundation

// The parts of conch's wire protocol (internal/proto) the Mac app reads.
// Fields are optional wherever the server marks them omitempty, so an
// older or newer server still decodes; anything unknown is ignored.

public enum AgentState: String, Decodable, Sendable {
    case idle, working, blocked, done
    case unknown

    public init(from decoder: Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = AgentState(rawValue: raw) ?? .unknown
    }
}

/// What an agent has used, as the server reports it (proto.Tokens).
public struct Tokens: Decodable, Equatable, Sendable {
    public var input = 0, cacheWrite = 0, cacheRead = 0, output = 0
    public var costUSD: Double?
    /// The latest request's context, and the model's window when the
    /// agent reports it.
    public var context = 0, contextSize = 0

    enum CodingKeys: String, CodingKey {
        case input, output, context
        case contextSize = "context_size"
        case cacheWrite = "cache_write"
        case cacheRead = "cache_read"
        case costUSD = "cost_usd"
    }

    public init(input: Int = 0, cacheWrite: Int = 0, cacheRead: Int = 0, output: Int = 0, costUSD: Double? = nil) {
        self.input = input
        self.cacheWrite = cacheWrite
        self.cacheRead = cacheRead
        self.output = output
        self.costUSD = costUSD
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        input = try c.decodeIfPresent(Int.self, forKey: .input) ?? 0
        cacheWrite = try c.decodeIfPresent(Int.self, forKey: .cacheWrite) ?? 0
        cacheRead = try c.decodeIfPresent(Int.self, forKey: .cacheRead) ?? 0
        output = try c.decodeIfPresent(Int.self, forKey: .output) ?? 0
        costUSD = try c.decodeIfPresent(Double.self, forKey: .costUSD)
        context = try c.decodeIfPresent(Int.self, forKey: .context) ?? 0
        contextSize = try c.decodeIfPresent(Int.self, forKey: .contextSize) ?? 0
    }
}

/// An agent running inside another agent's process, known from the hooks
/// that say it started and stopped.
public struct Subagent: Decodable, Equatable, Sendable {
    public var id: String
    public var type: String?
    /// The task it was given, when known.
    public var description: String?
    public var since: Date?

    public init(id: String, type: String? = nil, description: String? = nil) {
        self.id = id
        self.type = type
        self.description = description
    }

    /// What its row says: the task, else its kind, else its id.
    public var title: String {
        if let d = description, !d.isEmpty { return d }
        if let t = type, !t.isEmpty { return t }
        return id
    }
}

public struct AgentStatus: Decodable, Equatable, Sendable {
    public var name: String
    public var state: AgentState
    public var message: String?
    public var failed: Bool?
    public var since: Date?
    public var tokens: Tokens?
    /// The agents this one runs inside its own process (Claude Code's
    /// Agent tool), which have no pane of their own; none from an older
    /// server.
    public var subagents: [Subagent]?
    /// What it left running while it is not working — a dev server, a
    /// watcher — counted, and each said (agent.background.v1); none from
    /// an older server.
    public var background: Int?
    public var jobs: [BackgroundJob]?
    /// The conversation it is in, once it has said: what Continue as Chat
    /// and Continue in Terminal resume (#428).
    public var sessionID: String?
    /// How far along a working agent said it is, 0 to 100 (OSC 7501's
    /// progress); nil when it gave none, and from an older server.
    public var progress: Int?
    /// Why conch decided its state: "program:permission" when the program
    /// said so itself (OSC 7501), a hook's or a screen rule's otherwise.
    public var reason: String?

    enum CodingKeys: String, CodingKey {
        case name, state, message, failed, since, tokens, subagents, background, jobs, progress, reason
        case sessionID = "session_id"
    }

    public init(name: String, state: AgentState, message: String? = nil, failed: Bool? = nil, since: Date? = nil,
                tokens: Tokens? = nil) {
        self.name = name
        self.state = state
        self.message = message
        self.failed = failed
        self.since = since
        self.tokens = tokens
    }

    public static func == (a: AgentStatus, b: AgentStatus) -> Bool {
        a.name == b.name && a.state == b.state && a.message == b.message && a.failed == b.failed && a.tokens == b.tokens
            && a.background == b.background && a.jobs == b.jobs && a.progress == b.progress
    }
}

public struct PaneInfo: Decodable, Identifiable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var cwd: String?
    public var cols: Int?
    public var rows: Int?
    public var state: String
    public var exitCode: Int?
    public var agent: AgentStatus?
    public var title: String?
    public var customName: Bool?
    /// The team it was put in by hand (pane.team.v1), "-" for none on
    /// purpose; nil leaves it to config.toml's [[teams]] rules (Teams.swift).
    public var team: String?
    public var projectID: String?
    public var branch: String?
    /// The program's process on its machine.
    public var pid: Int?
    /// The pane this one was started from: an agent's helper.
    public var createdBy: String?
    /// The program and its arguments.
    public var command: [String]?
    /// When it was started.
    public var created: Date?

    /// An ssh session, as the TUI tells one (sshPane): no agent, and the
    /// program is ssh.
    public var isSSH: Bool {
        agent == nil && (command?.first.map { ($0 as NSString).lastPathComponent == "ssh" } ?? false)
    }
    /// The Lucide icon it is drawn with where no agent's mark is: a
    /// machine for an ssh session, a prompt for any other.
    public var iconName: String { isSSH ? sshHostIcon : "terminal" }
    /// What happened since someone last looked: "activity" or "silence".
    public var alert: String?
    /// How it is watched for those (pane.monitor.v1).
    public var monitor: PaneMonitor?
    /// The TCP ports its programs listen on, lowest first (pane.listening.v1).
    /// The agent account it was started on (agent.accounts.v1); nil or
    /// empty for the agent's own.
    public var account: String?
    /// The account its agent was moved off, so the move back can be
    /// offered, and the pane it took the place of (agent.move.v1).
    public var movedFrom: String?
    public var replaces: String?
    public var listening: [Int]?
    /// The agent its conversation was switched from, and what crossed
    /// (agent.switch.v1), for the banner with Switch back.
    public var switchedFrom: SwitchOrigin?
    /// The chat answering the same question as this one (chat.ask.v1):
    /// the two shown side by side, one kept.
    public var chatRace: ChatRace?
    /// A Chat session (chat.v1): its program is `conch chat`, and the app
    /// draws it as a chat, its terminal a key away.
    public var chat: Bool?

    /// Set while its agent is parked (agent.park.v1): its program ended to
    /// save memory, resumed in this pane when it is opened or sent anything.
    public var parked: ParkedAgent?

    /// An agent's pane: one detected, or a Chat session, which is an
    /// agent's from its start — before its agent is seen, as when a new
    /// one starts or a switch puts another in.
    public var isAgentPane: Bool { agent != nil || chat == true }

    enum CodingKeys: String, CodingKey {
        case id, name, cwd, cols, rows, state, agent, title, branch, alert, pid, command, created, monitor, listening, team, account, replaces, chat, parked
        case movedFrom = "moved_from"
        case switchedFrom = "switched_from"
        case chatRace = "chat_race"
        case exitCode = "exit_code"
        case customName = "custom_name"
        case projectID = "project_id"
        case createdBy = "created_by"
    }

    public init(id: String, name: String, state: String = "running", agent: AgentStatus? = nil,
                title: String? = nil, projectID: String? = nil, branch: String? = nil, cwd: String? = nil) {
        self.id = id
        self.name = name
        self.state = state
        self.agent = agent
        self.title = title
        self.projectID = projectID
        self.branch = branch
        self.cwd = cwd
    }

    /// What the tree calls a pane: an agent's own title for its work, unless
    /// the person renamed it (proto.PaneInfo.DisplayName).
    public var displayName: String {
        if customName != true, agent != nil, let t = title, !t.isEmpty { return t }
        return name
    }

    public var running: Bool { state == "running" }
}

/// The agent a parked pane will resume (PaneInfo.parked).
public struct ParkedAgent: Decodable, Equatable, Sendable {
    public var agent: String
    public var session: String?
    public var since: Date?

    public init(agent: String, session: String? = nil, since: Date? = nil) {
        self.agent = agent
        self.session = session
        self.since = since
    }
}

public struct GitStatus: Decodable, Equatable, Sendable {
    public var files: Int?
    public var added: Int?
    public var deleted: Int?
    public var conflicts: Int?

    public init(files: Int? = nil, added: Int? = nil, deleted: Int? = nil, conflicts: Int? = nil) {
        self.files = files
        self.added = added
        self.deleted = deleted
        self.conflicts = conflicts
    }
}

public struct WorktreeInfo: Decodable, Equatable, Sendable {
    public var path: String
    public var branch: String?
    public var main: Bool?
    public var status: GitStatus?
    /// The first port the checkout is given, as CONCH_PORT in its panes.
    public var port: Int?
    /// The files merging the branch into the base would conflict in,
    /// tried without merging (git 2.38 and later).
    public var conflicts: [String]?
    /// What git left unfinished here: "rebase", "merge", "cherry-pick",
    /// "revert" or "am". Mid-rebase, branch is the branch being rebased,
    /// though git has detached HEAD (worktree.operation.v1).
    public var operation: String?
    /// The branch a rebase left unfinished here is rewriting: git detaches
    /// HEAD meanwhile. A server with worktree.operation.v1 names it as
    /// branch too; an older one leaves branch nil. nil from older still.
    public var rebasing: String?
    /// The agent asked to resolve the branch's conflict, while it is
    /// there (branch.resolving.v1). nil from an older server.
    public var resolve: ResolveAsk?
    /// Other checkouts of the project that changed files this one has
    /// too: two agents heading for the same conflict. nil from an older
    /// server.
    public var overlaps: [WorktreeOverlap]?
    /// The bytes this checkout shares with the main one through
    /// copy-on-write clones, as it was made. nil from an older server,
    /// for the main checkout, and where nothing clones.
    public var saved: Int64?

    public init(path: String, branch: String?, main: Bool? = nil, port: Int? = nil, saved: Int64? = nil) {
        self.path = path
        self.branch = branch
        self.main = main
        self.port = port
        self.saved = saved
    }
}

/// An agent asked to resolve a branch's conflict: its pane, who asked
/// ("autopilot", or nil for the person), when, and the files then.
public struct WorktreeOverlap: Decodable, Equatable, Sendable {
    public var branch: String
    public var files: [String]?
    public init(branch: String, files: [String]? = nil) {
        self.branch = branch
        self.files = files
    }
}

public struct ResolveAsk: Decodable, Equatable, Sendable {
    public var pane: String
    public var by: String?
    public var at: Date?
    public var files: [String]?

    public init(pane: String, by: String? = nil, at: Date? = nil, files: [String]? = nil) {
        self.pane = pane
        self.by = by
        self.at = at
        self.files = files
    }
}

/// One check of a pull request: state is pass, fail or pending.
/// Not Identifiable by name: a name can repeat across workflows.
public struct PRCheck: Decodable, Equatable, Sendable {
    public var name: String
    public var state: String
    public var url: String?
    /// The service it ran on ("github-actions", "circleci", …) and whether
    /// conch can read its log (pr.check.source.v1); nil from older servers.
    public var source: String?
    public var readable: Bool?
    /// Whether conch can run it again: Actions, or an integration whose
    /// file has a re-run (pr.check.rerun.v1); nil from older servers.
    public var rerun: Bool?

    public init(name: String, state: String, url: String? = nil, source: String? = nil, readable: Bool? = nil, rerun: Bool? = nil) {
        self.name = name
        self.state = state
        self.url = url
        self.source = source
        self.readable = readable
        self.rerun = rerun
    }
}

public struct PRInfo: Decodable, Equatable, Sendable {
    public var number: Int
    public var state: String?
    public var checks: String?
    public var draft: Bool?
    public var url: String?
    public var title: String?
    /// APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED.
    public var review: String?
    /// Checks finished passing, of all of them.
    public var passed: Int?
    public var total: Int?
    public var head: String?
    /// GitHub says it cannot merge into its base as it stands.
    public var conflicting: Bool?
    /// Its checks one by one, from a server that names them.
    public var runs: [PRCheck]?

    public init(number: Int, state: String? = nil, checks: String? = nil, draft: Bool? = nil, url: String? = nil) {
        self.number = number
        self.state = state
        self.checks = checks
        self.draft = draft
        self.url = url
    }
}

public struct BranchInfo: Decodable, Equatable, Sendable {
    public var name: String
    public var baseAhead: Int?
    public var baseBehind: Int?
    public var worktree: String?
    public var pr: PRInfo?
    /// Its upstream, and how far ahead of it; when it was last committed to.
    public var upstream: String?
    public var ahead: Int?
    public var behind: Int?
    public var committed: Date?
    /// Its upstream is gone (deleted on the remote, say after a merge).
    public var gone: Bool?

    enum CodingKeys: String, CodingKey {
        case name, worktree, pr, upstream, ahead, behind, committed, gone
        case baseAhead = "base_ahead"
        case baseBehind = "base_behind"
    }

    public init(name: String, baseAhead: Int? = nil, worktree: String? = nil) {
        self.name = name
        self.baseAhead = baseAhead
        self.worktree = worktree
    }
}

public struct ProjectInfo: Decodable, Identifiable, Equatable, Sendable {
    public var id: String
    public var name: String
    public var path: String
    public var git: Bool?
    public var base: String?
    public var worktrees: [WorktreeInfo]?
    public var branches: [BranchInfo]?
    /// Its origin's URL, when it has one: a move to another machine joins
    /// the project there cloned from the same.
    public var remote: String?

    public init(id: String, name: String, path: String, worktrees: [WorktreeInfo]? = nil, branches: [BranchInfo]? = nil) {
        self.id = id
        self.name = name
        self.path = path
        self.worktrees = worktrees
        self.branches = branches
    }
}

/// A project group (project.groups.v1): projects kept together because
/// they change together, each still a project of its own, in the order
/// the person gave them.
public struct GroupInfo: Decodable, Equatable, Sendable {
    public var name: String
    public var projects: [String]
    public var notes: String?
    /// Tasks across its repos (group.task.v1), the newest last.
    public var tasks: [GroupTask]?

    public init(name: String, projects: [String], notes: String? = nil, tasks: [GroupTask]? = nil) {
        self.name = name
        self.projects = projects
        self.notes = notes
        self.tasks = tasks
    }
}

/// A task across a group's repos: the branch in each of its projects, the
/// folder linking their worktrees, and the panes it started.
public struct GroupTask: Decodable, Equatable, Sendable {
    public var branch: String
    public var folder: String
    public var projects: [String]
    public var panes: [String]?
    public var each: Bool?
    /// Merge All When Green, once armed (group.task.merge.v1).
    public var merge: GroupTaskMerge?

    public init(branch: String, folder: String, projects: [String], panes: [String]? = nil, each: Bool? = nil, merge: GroupTaskMerge? = nil) {
        self.branch = branch
        self.folder = folder
        self.projects = projects
        self.panes = panes
        self.each = each
        self.merge = merge
    }
}

/// Where a task's Merge All When Green stands: its repos in the order they
/// merge, those merged, its state (waiting, merging, merged, stopped) and
/// why it waits or stopped.
public struct GroupTaskMerge: Decodable, Equatable, Sendable {
    public var order: [String]
    public var merged: [String]?
    public var state: String
    public var why: String?
    public var removeTask: Bool?

    enum CodingKeys: String, CodingKey {
        case order, merged, state, why
        case removeTask = "remove_task"
    }

    public init(order: [String], merged: [String]? = nil, state: String, why: String? = nil, removeTask: Bool? = nil) {
        self.order = order
        self.merged = merged
        self.state = state
        self.why = why
        self.removeTask = removeTask
    }

    /// Armed: waiting for every pull request to be green, or merging them.
    public var armed: Bool { state == "waiting" || state == "merging" }
}

public struct GroupList: Decodable { public var groups: [GroupInfo]? }

public struct PaneList: Decodable { public var panes: [PaneInfo] }
public struct ProjectList: Decodable { public var projects: [ProjectInfo] }

public struct HelloResult: Decodable, Sendable {
    public var version: String?
    /// The server's process, for what conch uses on this computer.
    public var pid: Int?
    public var build: String?
    public var capabilities: [String]?
    public var home: String?
}

/// A choice of a waiting agent's menu, as `conch agent question` reads it.
public struct Choice: Decodable, Equatable, Sendable {
    public var choice: String
    public var label: String
    public var `default`: Bool?

    public init(choice: String, label: String, default: Bool? = nil) {
        self.choice = choice
        self.label = label
        self.default = `default`
    }
}

/// What a waiting agent asks (internal/phone.Question).
public struct Question: Decodable, Equatable, Sendable {
    public var id: String
    public var text: String
    public var choices: [Choice]

    public init(id: String, text: String, choices: [Choice]) {
        self.id = id
        self.text = text
        self.choices = choices
    }
}

/// A time as Go writes it (RFC 3339), with or without fractional seconds
/// and at any offset; nil for anything else.
public func parseRFC3339(_ s: String) -> Date? {
    let frac = ISO8601DateFormatter()
    frac.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    let plain = ISO8601DateFormatter()
    plain.formatOptions = [.withInternetDateTime]
    // Foundation takes at most milliseconds; Go writes nanoseconds.
    var trimmed = s
    if let dot = s.firstIndex(of: "."), let end = s[dot...].firstIndex(where: { $0 == "Z" || $0 == "z" || $0 == "+" || $0 == "-" }) {
        let digits = s[s.index(after: dot)..<end]
        trimmed = String(s[..<dot]) + "." + String(digits.prefix(3)) + String(s[end...])
    }
    return frac.date(from: trimmed) ?? plain.date(from: s)
}

/// The server's times are Go's RFC 3339, with nanoseconds when it has them.
public func conchDecoder() -> JSONDecoder {
    let d = JSONDecoder()
    d.dateDecodingStrategy = .custom { decoder in
        let s = try decoder.singleValueContainer().decode(String.self)
        if let date = parseRFC3339(s) { return date }
        return Date(timeIntervalSince1970: 0)
    }
    return d
}

/// How much of an agent account's plan is used (proto.PlanLimits).
public struct PlanLimits: Decodable, Equatable, Sendable {
    public struct Window: Decodable, Equatable, Sendable {
        public var usedPct: Double
        public var resetsAt: Date?
        enum CodingKeys: String, CodingKey {
            case usedPct = "used_pct"
            case resetsAt = "resets_at"
        }
        public init(usedPct: Double, resetsAt: Date? = nil) {
            self.usedPct = usedPct
            self.resetsAt = resetsAt
        }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            usedPct = try c.decode(Double.self, forKey: .usedPct)
            resetsAt = knownTime(try c.decodeIfPresent(Date.self, forKey: .resetsAt))
        }
    }
    /// One window under the name its agent gave it (five_hour, seven_day,
    /// seven_day_opus, spend_limit…).
    public struct Named: Decodable, Equatable, Sendable {
        public var key: String
        public var usedPct: Double
        public var resetsAt: Date?
        enum CodingKeys: String, CodingKey {
            case key
            case usedPct = "used_pct"
            case resetsAt = "resets_at"
        }
        public init(key: String, usedPct: Double, resetsAt: Date? = nil) {
            self.key = key
            self.usedPct = usedPct
            self.resetsAt = resetsAt
        }
        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            key = try c.decode(String.self, forKey: .key)
            usedPct = try c.decode(Double.self, forKey: .usedPct)
            resetsAt = knownTime(try c.decodeIfPresent(Date.self, forKey: .resetsAt))
        }
    }
    public var agent: String
    /// The agent's account it is for; empty or nil for the agent's own.
    public var account: String?
    public var fiveHour: Window?
    public var week: Window?
    public var spend: Window?
    public var windows: [Named]?
    /// When the agent reported it.
    public var at: Date?
    enum CodingKeys: String, CodingKey {
        case agent, account, week, spend, windows, at
        case fiveHour = "five_hour"
    }
    public init(agent: String, account: String? = nil, fiveHour: Window? = nil, week: Window? = nil, spend: Window? = nil, windows: [Named]? = nil, at: Date? = nil) {
        self.agent = agent
        self.account = account
        self.fiveHour = fiveHour
        self.week = week
        self.spend = spend
        self.windows = windows
        self.at = at
    }

    /// Which agent's which account this is: one entry each in the status
    /// bar, so a report for one account never replaces another's.
    public var usageKey: String { agent + "|" + (account ?? "") }

    /// Whether it says anything to show: any window at all. Codex on some
    /// plans reports a week and no five hours.
    public var reportsUse: Bool { !allWindows.isEmpty }

    /// Every window, as the limits view lists them: the agent's own list
    /// when it gave one, else the three every server sends.
    public var allWindows: [Named] {
        if let w = windows, !w.isEmpty { return w }
        var out: [Named] = []
        if let w = fiveHour { out.append(Named(key: "five_hour", usedPct: w.usedPct, resetsAt: w.resetsAt)) }
        if let w = week { out.append(Named(key: "seven_day", usedPct: w.usedPct, resetsAt: w.resetsAt)) }
        if let w = spend { out.append(Named(key: "spend_limit", usedPct: w.usedPct, resetsAt: w.resetsAt)) }
        return out
    }

    /// What a window is called: "5 hours", "7 days", "7 days · opus", "Spend".
    public static func label(_ key: String) -> String {
        switch key {
        case "five_hour": return "5 hours"
        case "seven_day": return "7 days"
        case "spend_limit", "spend": return "Spend"
        default:
            if key.hasPrefix("seven_day_") { return "7 days · " + key.dropFirst("seven_day_".count).replacingOccurrences(of: "_", with: " ") }
            return key.replacingOccurrences(of: "_", with: " ")
        }
    }
}

public struct AgentLimitsResult: Decodable { public var limits: [PlanLimits]? }

/// A session list, counted rather than read: the sidebar says how many.
public struct SessionCount: Decodable {
    struct Any_: Decodable {}
    var sessions: [Any_]?
    public var count: Int { sessions?.count ?? 0 }
}

/// What fs.find found in a checkout: paths relative to it.
public struct FindResult: Decodable, Sendable {
    public var root: String
    public var paths: [String]?
    public var truncated: Bool?
}

/// A pane watched as tmux's monitor-activity and monitor-silence: an alert
/// when it prints while nobody looks (activity), or goes quiet for silence
/// seconds after printing — a build or a test run ending.
public struct PaneMonitor: Codable, Equatable, Sendable {
    public var activity: Bool?
    public var silence: Int?

    public init(activity: Bool? = nil, silence: Int? = nil) {
        self.activity = activity
        self.silence = silence
    }

    /// The same, one kind turned the other way: silence (after seconds)
    /// when quiet is true, else activity.
    public func toggled(quiet: Bool, seconds: Int) -> PaneMonitor {
        var m = self
        if quiet {
            m.silence = (silence ?? 0) > 0 ? nil : seconds
        } else {
            m.activity = activity == true ? nil : true
        }
        return m
    }
}

/// How long a pane must be quiet to raise its alert: [notify] silence, as
/// the TUI reads it (config.NotifyCfg.SilenceAfter), 30 when unset or not a
/// whole number above zero.
public func silenceAfter(toml: String) -> Int {
    guard let v = tomlSetting("notify", "silence", in: toml), let n = Int(v), n >= 1 else { return 30 }
    return n
}

/// Two chats answering one question (chat.ask): With is the other pane,
/// Turn the asking chat's turn, Question what was asked.
public struct ChatRace: Codable, Equatable, Sendable {
    public var with: String
    public var turn: Int
    public var question: String?

    public init(with: String, turn: Int, question: String? = nil) {
        self.with = with
        self.turn = turn
        self.question = question
    }
}

/// The agents a chat's question can be put to: installed, able to be a
/// chat, and not the one answering it already.
public func chatAskTargets(_ agents: [AgentAvailability], current: String?) -> [AgentAvailability] {
    agents.filter { $0.installed && !($0.chat ?? "").isEmpty && $0.name != current }
}
