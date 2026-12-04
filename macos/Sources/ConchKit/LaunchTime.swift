import Foundation

// Window → Launch Time: how long a new terminal or agent takes to be
// ready, from asking to its screen settling, split where conch can say:
// the server's answer (pane.create), the first ink in Ghostty (conch
// attach -raw), and the program's own start-up after that — a shell
// reading its configuration, an agent loading itself — which is most of
// it, and what a warm spare ([shell] warm, [agents] warm) takes away. A
// pane made earlier than it was asked for came from a spare. What is
// testable without Ghostty — the figures, settling, the report — is here.

/// One launch: microseconds on the wall clock (latencyNow).
public struct LaunchSample: Equatable, Sendable, Codable {
    public var requested: Int64
    public var replied: Int64?
    public var firstInk: Int64?
    public var settled: Int64?
    /// The pane was started before it was asked for: a warm spare.
    public var fromSpare: Bool
    /// Asked for in a way no spare is taken for, on purpose: the half of
    /// a comparison measured without one (launchColdEnv).
    public var spareSkipped: Bool

    public init(requested: Int64, replied: Int64? = nil, firstInk: Int64? = nil, settled: Int64? = nil, fromSpare: Bool = false, spareSkipped: Bool = false) {
        self.requested = requested
        self.replied = replied
        self.firstInk = firstInk
        self.settled = settled
        self.fromSpare = fromSpare
        self.spareSkipped = spareSkipped
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        requested = try c.decode(Int64.self, forKey: .requested)
        replied = try c.decodeIfPresent(Int64.self, forKey: .replied)
        firstInk = try c.decodeIfPresent(Int64.self, forKey: .firstInk)
        settled = try c.decodeIfPresent(Int64.self, forKey: .settled)
        fromSpare = try c.decodeIfPresent(Bool.self, forKey: .fromSpare) ?? false
        spareSkipped = try c.decodeIfPresent(Bool.self, forKey: .spareSkipped) ?? false
    }

    private func ms(_ t: Int64?) -> Double? { t.map { Double($0 - requested) / 1000 } }
    /// Milliseconds from asking to the server's answer.
    public var createMs: Double? { ms(replied) }
    /// Milliseconds from asking to the first thing on screen.
    public var inkMs: Double? { ms(firstInk) }
    /// Milliseconds from asking to the screen settling: ready.
    public var readyMs: Double? { ms(settled) }
}

/// Whether a pane made at created, by the server's clock, was started
/// before it was asked for at requested: a warm spare. A margin, since a
/// pane made for the request is stamped a moment after it.
public func launchFromSpare(created: Date?, requested: Int64, margin: Int64 = 1000) -> Bool {
    guard let created else { return false }
    let at = Int64((created.timeIntervalSince1970 * 1_000_000).rounded())
    return at < requested - margin
}

/// Watches a screen for settling: given each look at it, says when it
/// last changed once it has stayed the same for quiet. A screen that has
/// shown nothing yet has not settled.
public struct ScreenSettle: Sendable {
    public let quiet: Int64
    public private(set) var last: String?
    public private(set) var changed: Int64?

    public init(quiet: Int64) { self.quiet = quiet }

    /// The time of the last change, once settled; nil while it still moves.
    public mutating func look(_ text: String?, at now: Int64) -> Int64? {
        let t = (text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if t != last {
            last = t
            changed = t.isEmpty ? nil : now
            return nil
        }
        guard let c = changed, now - c >= quiet else { return nil }
        return c
    }
}

/// Figures for each step of a set of launches; nil where none got there.
public struct LaunchStats: Equatable, Sendable {
    public var create: LatencyStats?
    public var ink: LatencyStats?
    public var ready: LatencyStats?
    public var count: Int
    public var spares: Int

    public init(_ s: [LaunchSample]) {
        create = LatencyStats(s.compactMap(\.createMs))
        ink = LatencyStats(s.compactMap(\.inkMs))
        ready = LatencyStats(s.compactMap(\.readyMs))
        count = s.count
        spares = s.filter(\.fromSpare).count
    }
}

/// The report Copy Report gives and -launchTime writes: each launch, and
/// the figures for those from a spare and those started when asked.
public func launchReport(kind: String, folder: String, samples: [LaunchSample]) -> String {
    func f(_ x: Double?) -> String { x.map { String(format: "%.0f", $0) } ?? "—" }
    var out = "Launch time: \(kind) in \(folder)\n"
    out += "launch  create ms  first ink ms  ready ms  spare\n"
    for (i, s) in samples.enumerated() {
        out += String(format: "%6d  ", i + 1)
        out += "\(f(s.createMs).padding(toLength: 9, withPad: " ", startingAt: 0))  "
        out += "\(f(s.inkMs).padding(toLength: 12, withPad: " ", startingAt: 0))  "
        out += "\(f(s.readyMs).padding(toLength: 8, withPad: " ", startingAt: 0))  "
        out += s.fromSpare ? "yes\n" : "no\n"
    }
    for (name, group) in [("From a spare", samples.filter(\.fromSpare)), ("Started when asked", samples.filter { !$0.fromSpare })] where !group.isEmpty {
        let st = LaunchStats(group)
        out += "\(name) (\(group.count)): ready p50 \(f(st.ready?.p50)) ms, max \(f(st.ready?.max)) ms; first ink p50 \(f(st.ink?.p50)) ms\n"
    }
    let lost = samples.filter { $0.settled == nil }.count
    if lost > 0 { out += "\(lost) never settled within the wait.\n" }
    return out
}

/// The environment a launch measured without a spare is asked with: a
/// pane asked for with an environment of its own is never given a spare
/// (spareKeyFor in internal/server/spares.go), so half of a comparison
/// needs no setting changed — and nothing reads the variable.
public let launchColdEnv = ["CONCH_LAUNCH_PROBE=cold"]

/// What the window's tiles say: ready from a spare and without one (each
/// the median), what a spare saves, and where the time of a launch
/// without one goes.
public struct LaunchSummary: Equatable, Sendable {
    /// Median ready time of the launches from a spare.
    public var spare: Double?
    /// Median ready time of the launches started when asked.
    public var asked: Double?
    /// The share of a launch without a spare spent in each step, the
    /// three adding up to 1: the server's answer, until first ink, and the
    /// program's own start-up after it. nil without such a launch.
    public var parts: (server: Double, ink: Double, startup: Double)?

    public init(_ samples: [LaunchSample]) {
        spare = LaunchStats(samples.filter(\.fromSpare)).ready?.p50
        let asked = samples.filter { !$0.fromSpare }
        self.asked = LaunchStats(asked).ready?.p50
        // Each step's median length, of launches that got all the way.
        let whole = asked.filter { $0.createMs != nil && $0.inkMs != nil && $0.readyMs != nil }
        func median(_ x: [Double]) -> Double { LatencyStats(x)?.p50 ?? 0 }
        let server = median(whole.map { $0.createMs! })
        let ink = median(whole.map { max($0.inkMs! - $0.createMs!, 0) })
        let startup = median(whole.map { max($0.readyMs! - $0.inkMs!, 0) })
        let total = server + ink + startup
        parts = total > 0 ? (server / total, ink / total, startup / total) : nil
    }

    /// Milliseconds a spare saves, when both were measured.
    public var saves: Double? {
        guard let spare, let asked else { return nil }
        return asked - spare
    }

    /// How many times sooner a launch from a spare is ready.
    public var sooner: Double? {
        guard let spare, let asked, spare > 0 else { return nil }
        return asked / spare
    }

    public static func == (a: LaunchSummary, b: LaunchSummary) -> Bool {
        a.spare == b.spare && a.asked == b.asked && a.parts?.server == b.parts?.server
            && a.parts?.ink == b.parts?.ink && a.parts?.startup == b.parts?.startup
    }
}

/// Save as CSV: a line a launch, milliseconds from asking, empty where a
/// step was never reached.
public func launchCSV(_ samples: [LaunchSample]) -> String {
    func f(_ x: Double?) -> String { x.map { String(format: "%.1f", $0) } ?? "" }
    var out = "launch,server_ms,first_ink_ms,ready_ms,from_spare,spare_skipped\n"
    for (i, s) in samples.enumerated() {
        out += "\(i + 1),\(f(s.createMs)),\(f(s.inkMs)),\(f(s.readyMs)),\(s.fromSpare),\(s.spareSkipped)\n"
    }
    return out
}

/// How long a measurement still has to run: the launches left, each
/// taking as long as those done did on average (the wait between them
/// included). nil before the first is done.
public func launchTimeLeft(done: Int, total: Int, elapsed: Double) -> Double? {
    guard done > 0, total >= done else { return nil }
    return elapsed / Double(done) * Double(total - done)
}

/// One measurement, kept in launch-history.json for Earlier Runs.
public struct LaunchRun: Codable, Equatable, Sendable, Identifiable {
    public var id: String
    public var started: Date
    /// "Terminal", or the agent started.
    public var kind: String
    public var folder: String
    /// The server's build, to tell a change in conch from noise.
    public var build: String?
    /// Whether a spare of this kind was kept while it ran.
    public var spareKept: Bool
    public var samples: [LaunchSample]

    public init(id: String = UUID().uuidString, started: Date, kind: String, folder: String, build: String?, spareKept: Bool, samples: [LaunchSample]) {
        self.id = id
        self.started = started
        self.kind = kind
        self.folder = folder
        self.build = build
        self.spareKept = spareKept
        self.samples = samples
    }

    /// Median ready time of its launches from a spare, and of those
    /// without one: never one median of both, which says neither.
    public var spareP50: Double? { LaunchSummary(samples).spare }
    public var askedP50: Double? { LaunchSummary(samples).asked }
    public var readyMax: Double? { LaunchStats(samples).ready?.max }
    public var inkP50: Double? { LaunchStats(samples).ink?.p50 }
}

/// The runs kept: newest last, at most launchHistoryMax.
public let launchHistoryMax = 100

/// Reads launch-history.json; a missing or unreadable file is no runs,
/// so a bad file never keeps the window from measuring.
public func launchHistory(_ data: Data?) -> [LaunchRun] {
    guard let data, let runs = try? launchDecoder.decode([LaunchRun].self, from: data) else { return [] }
    return runs
}

/// The history with run added, the oldest dropped past the limit.
public func launchHistory(_ runs: [LaunchRun], adding run: LaunchRun, max: Int = launchHistoryMax) -> [LaunchRun] {
    let all = runs + [run]
    return Array(all.suffix(Swift.max(max, 0)))
}

public func launchHistoryData(_ runs: [LaunchRun]) -> Data? {
    let e = JSONEncoder()
    e.dateEncodingStrategy = .iso8601
    e.outputFormatting = [.sortedKeys]
    return try? e.encode(runs)
}

private let launchDecoder: JSONDecoder = {
    let d = JSONDecoder()
    d.dateDecodingStrategy = .iso8601
    return d
}()

/// Compare Two Runs: how much later (positive) or sooner the second's
/// median ready time is than the first's, from a spare and without one;
/// nil where either run has no such launch.
public func launchDifference(_ a: LaunchRun, _ b: LaunchRun) -> (spare: Double?, asked: Double?) {
    func d(_ x: Double?, _ y: Double?) -> Double? { x.flatMap { x in y.map { $0 - x } } }
    return (d(a.spareP50, b.spareP50), d(a.askedP50, b.askedP50))
}

/// Whether config.toml (as the settings page gives it) keeps a spare for
/// this kind: [shell] warm for a terminal (agent ""), the agent named in
/// [agents] warm otherwise.
public func launchSpareKept(_ config: [String: JSONValue], agent: String) -> Bool {
    if agent.isEmpty {
        if case .object(let shell)? = config["shell"], case .bool(let on)? = shell["warm"] { return on }
        return false
    }
    guard case .object(let agents)? = config["agents"], case .array(let warm)? = agents["warm"] else { return false }
    return warm.contains(.string(agent))
}

/// config with a spare kept for this kind, everything else as it was.
public func launchKeepingSpare(_ config: [String: JSONValue], agent: String) -> [String: JSONValue] {
    var c = config
    if agent.isEmpty {
        var shell: [String: JSONValue] = [:]
        if case .object(let o)? = c["shell"] { shell = o }
        shell["warm"] = .bool(true)
        c["shell"] = .object(shell)
        return c
    }
    var agents: [String: JSONValue] = [:]
    if case .object(let o)? = c["agents"] { agents = o }
    var warm: [JSONValue] = []
    if case .array(let a)? = agents["warm"] { warm = a }
    if !warm.contains(.string(agent)) { warm.append(.string(agent)) }
    agents["warm"] = .array(warm)
    c["agents"] = .object(agents)
    return c
}
