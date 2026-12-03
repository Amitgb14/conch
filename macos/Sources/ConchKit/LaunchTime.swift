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
public struct LaunchSample: Equatable, Sendable {
    public var requested: Int64
    public var replied: Int64?
    public var firstInk: Int64?
    public var settled: Int64?
    /// The pane was started before it was asked for: a warm spare.
    public var fromSpare: Bool

    public init(requested: Int64, replied: Int64? = nil, firstInk: Int64? = nil, settled: Int64? = nil, fromSpare: Bool = false) {
        self.requested = requested
        self.replied = replied
        self.firstInk = firstInk
        self.settled = settled
        self.fromSpare = fromSpare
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
