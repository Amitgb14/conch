import Foundation

// Window → Typing Latency: how long a key takes from this app's terminal
// to its echo on screen, through conch and without it. The window types
// keys into two Ghostty terminals running the same program — the
// terminal's own echo, so no program's time is in it — one directly and
// one through `conch attach -raw` and a conch pane, the way every pane in
// this app is shown, and times each key until Ghostty has it. The
// difference is what conch costs. `conch attach` and the pane write down
// when each key passes them (internal/latency), so the conch side is also
// split into its steps. What is testable without Ghostty — the trace,
// matching it to keys, the figures — is here.

/// The variable that names the trace file, for attach and the pane
/// (latency.Env), and what its name must end with (latency.Suffix).
public let latencyTraceEnv = "CONCH_LATENCY_TRACE"
public let latencyTraceSuffix = ".latency.jsonl"

/// What the probe's terminals run: the terminal's own echo, raw so each
/// key is echoed alone, and a marker once it is ready. The marker is built
/// by the shell so the command line cannot match it.
public let latencyProbeCommand = ["/bin/sh", "-c", "stty raw echo; echo; echo probe-ready-$((40+2)); exec cat >/dev/null"]
public let latencyProbeReady = "probe-ready-42"

/// The keys the probe types, in turn: printable, one byte each, and none
/// that a terminal or a shell would take for something else.
public let latencyProbeKeys = Array("abcdefghijklmnopqrstuvwxyz0123456789")

/// The wall clock in microseconds, as Go's time.Now().UnixMicro(): every
/// process on the machine reads the same one.
public func latencyNow() -> Int64 {
    var ts = timespec()
    clock_gettime(CLOCK_REALTIME, &ts)
    return Int64(ts.tv_sec) * 1_000_000 + Int64(ts.tv_nsec) / 1000
}

/// One step written down by attach or the server.
public struct LatencyStep: Decodable, Equatable, Sendable {
    public var t: Int64
    public var at: String
    public var n: Int?
    public var b: String?
    public var pane: String?

    public init(t: Int64, at: String, b: String? = nil, pane: String? = nil) {
        self.t = t
        self.at = at
        self.b = b
        self.pane = pane
    }
}

/// The steps in a trace file's text; a line that is not one (cut short
/// while it was being written) is skipped.
public func parseLatencyTrace(_ text: String) -> [LatencyStep] {
    let dec = JSONDecoder()
    return text.split(separator: "\n").compactMap { line in
        try? dec.decode(LatencyStep.self, from: Data(line.utf8))
    }
}

/// One key the probe typed: when, and when Ghostty had its echo (nil:
/// never, within the wait).
public struct LatencySample: Equatable, Sendable {
    public var key: Character
    public var typed: Int64
    public var shown: Int64?

    public init(key: Character, typed: Int64, shown: Int64?) {
        self.key = key
        self.typed = typed
        self.shown = shown
    }

    /// Milliseconds from typed to shown.
    public var ms: Double? { shown.map { Double($0 - typed) / 1000 } }
}

/// Figures for a set of times, in milliseconds.
public struct LatencyStats: Equatable, Sendable {
    public var count: Int
    public var min: Double
    public var p50: Double
    public var p95: Double
    public var p99: Double
    public var max: Double
    public var mean: Double

    /// nil for no times at all.
    public init?(_ ms: [Double]) {
        let s = ms.sorted()
        guard let lo = s.first, let hi = s.last else { return nil }
        count = s.count
        min = lo
        max = hi
        mean = s.reduce(0, +) / Double(s.count)
        // Nearest rank: the smallest time at least that share are within.
        func rank(_ p: Double) -> Double { s[Swift.max(Int((p * Double(s.count)).rounded(.up)) - 1, 0)] }
        p50 = rank(0.50)
        p95 = rank(0.95)
        p99 = rank(0.99)
    }
}

/// A part of a key's way, between two steps written down.
public struct LatencyStage: Equatable, Sendable {
    public var name: String
    public var from: String
    public var to: String
}

/// The conch side's parts, in order. "key" is when the app typed it and
/// "shown" when Ghostty had the echo; the rest are attach's and the
/// pane's steps.
public let latencyStages: [LatencyStage] = [
    LatencyStage(name: "Ghostty → attach (pty, process)", from: "key", to: "attach.in"),
    LatencyStage(name: "attach → server (socket, JSON)", from: "attach.in", to: "pane.typed"),
    LatencyStage(name: "server → pty (input pipe)", from: "pane.typed", to: "pane.write"),
    LatencyStage(name: "pty echo", from: "pane.write", to: "pane.read"),
    LatencyStage(name: "conch's emulator", from: "pane.read", to: "pane.raw"),
    LatencyStage(name: "server → attach (socket, JSON)", from: "pane.raw", to: "attach.out"),
    LatencyStage(name: "attach → Ghostty write", from: "attach.out", to: "attach.wrote"),
    LatencyStage(name: "Ghostty pty, parse, seen", from: "attach.wrote", to: "shown"),
]

/// The direct path's parts (a pane fed straight into Ghostty, no `conch
/// attach`): the link's steps are written by the app itself.
public let latencyLinkStages: [LatencyStage] = [
    LatencyStage(name: "Ghostty → app (IO thread callback)", from: "key", to: "link.in"),
    LatencyStage(name: "app → server (socket, JSON)", from: "link.in", to: "pane.typed"),
    LatencyStage(name: "server → pty (input pipe)", from: "pane.typed", to: "pane.write"),
    LatencyStage(name: "pty echo", from: "pane.write", to: "pane.read"),
    LatencyStage(name: "conch's emulator", from: "pane.read", to: "pane.raw"),
    LatencyStage(name: "server → app (socket, JSON)", from: "pane.raw", to: "link.out"),
    LatencyStage(name: "Ghostty parse (process_output)", from: "link.out", to: "link.fed"),
    LatencyStage(name: "seen", from: "link.fed", to: "shown"),
]

/// What stands in for the server's steps when it wrote none (a server
/// from before the measurement): its part, whole.
public let latencyServerWhole = LatencyStage(name: "attach → server → attach", from: "attach.in", to: "attach.out")

/// When each step saw each key: for a sample, the first step of each name
/// after it was typed and no later than it was shown, carrying the key,
/// from attach or from the probe's pane. The probe types one key at a time
/// and waits for it, so a key's steps lie between its typing and its echo.
public func latencySteps(_ samples: [LatencySample], _ steps: [LatencyStep], pane: String) -> [[String: Int64]] {
    let mine = steps.filter { $0.pane == nil || $0.pane == pane }.sorted { $0.t < $1.t }
    return samples.map { s in
        var at: [String: Int64] = ["key": s.typed]
        if let shown = s.shown { at["shown"] = shown }
        let end = s.shown ?? Int64.max
        for st in mine where st.t >= s.typed && st.t <= end && at[st.at] == nil {
            if let b = st.b, b.contains(s.key) { at[st.at] = st.t }
        }
        return at
    }
}

/// Each stage's figures, for the stages every shown key passed both ends
/// of; the server's part whole when its steps are missing. A stage some
/// keys lack (a step lost) is figured from those that have it.
public func latencyBreakdown(_ samples: [LatencySample], _ steps: [LatencyStep], pane: String,
                             link: Bool = false) -> [(LatencyStage, LatencyStats)] {
    let at = latencySteps(samples, steps, pane: pane).filter { $0["shown"] != nil }
    let server = at.contains { $0["pane.typed"] != nil }
    let stages: [LatencyStage]
    if link {
        stages = server ? latencyLinkStages
            : [latencyLinkStages[0], LatencyStage(name: "app → server → app", from: "link.in", to: "link.out"),
               latencyLinkStages[6], latencyLinkStages[7]]
    } else {
        stages = server ? latencyStages : [latencyStages[0], latencyServerWhole, latencyStages[6], latencyStages[7]]
    }
    return stages.compactMap { st in
        let ms = at.compactMap { a -> Double? in
            guard let f = a[st.from], let t = a[st.to], t >= f else { return nil }
            return Double(t - f) / 1000
        }
        return LatencyStats(ms).map { (st, $0) }
    }
}

/// The figures as text, for the clipboard or an issue.
public func latencyReport(direct: [LatencySample], conch: [LatencySample], breakdown: [(LatencyStage, LatencyStats)],
                          link: [LatencySample] = [], linkBreakdown: [(LatencyStage, LatencyStats)] = [],
                          typing: LatencyStats? = nil, note: String? = nil) -> String {
    func f(_ x: Double) -> String { String(format: "%.2f", x) }
    func row(_ name: String, _ s: LatencyStats?) -> String {
        guard let s else { return "\(name): no keys shown" }
        return "\(name): p50 \(f(s.p50)) · p95 \(f(s.p95)) · p99 \(f(s.p99)) · max \(f(s.max)) · mean \(f(s.mean)) ms (\(s.count) keys)"
    }
    let d = LatencyStats(direct.compactMap(\.ms))
    let c = LatencyStats(conch.compactMap(\.ms))
    var out = ["Typing latency, key to echo in Ghostty", row("Ghostty alone", d), row("Through conch", c)]
    if let d, let c {
        out.append("conch adds: p50 \(f(c.p50 - d.p50)) · p95 \(f(c.p95 - d.p95)) ms")
    }
    let l = LatencyStats(link.compactMap(\.ms))
    if !link.isEmpty {
        out.append(row("Through conch, direct (no attach)", l))
        if let d, let l { out.append("direct adds: p50 \(f(l.p50 - d.p50)) · p95 \(f(l.p95 - d.p95)) ms") }
    }
    let lostD = direct.filter { $0.shown == nil }.count, lostC = conch.filter { $0.shown == nil }.count
    if lostD + lostC > 0 { out.append("never shown: \(lostD) alone, \(lostC) through conch") }
    if !breakdown.isEmpty {
        out.append("")
        out.append("Through conch, step by step (p50 · p95 ms):")
        for (st, s) in breakdown { out.append("  \(st.name): \(f(s.p50)) · \(f(s.p95))") }
    }
    if !linkBreakdown.isEmpty {
        out.append("")
        out.append("Direct, step by step (p50 · p95 ms):")
        for (st, s) in linkBreakdown { out.append("  \(st.name): \(f(s.p50)) · \(f(s.p95))") }
    }
    if let typing {
        out.append("")
        out.append(row("Your own keys, waiting for the app's main thread", typing))
    }
    if let note { out += ["", note] }
    return out.joined(separator: "\n")
}

/// Counts what is printed in a terminal's text: the probe's echo is
/// seen when the count goes up.
public func latencyInk(_ text: String) -> Int {
    text.unicodeScalars.reduce(0) { $0 + ($1.properties.isWhitespace ? 0 : 1) }
}

/// How long each key the person really typed waited before the app
/// handled it: from the event's own time (when the system took the key)
/// to the pane's keyDown on the main thread. The probe starts its clock at
/// Ghostty, so it never sees this part — a main thread busy redrawing the
/// window is lag the person feels and the probe cannot. Kept for the last
/// `capacity` keys, in milliseconds; nothing is written anywhere.
@MainActor
public final class KeyDelays {
    public static let shared = KeyDelays()

    public let capacity: Int
    private var ring: [Double] = []
    private var next = 0

    public init(capacity: Int = 500) { self.capacity = max(capacity, 1) }

    /// event and now are seconds since the system started (NSEvent's
    /// timestamp, ProcessInfo's systemUptime: one clock). A time that goes
    /// back, or one of an event a minute old (one replayed or held by a
    /// sheet), says nothing about the main thread and is left out.
    public func record(event: TimeInterval, now: TimeInterval) {
        let ms = (now - event) * 1000
        guard ms >= 0, ms < 60_000 else { return }
        if ring.count < capacity {
            ring.append(ms)
        } else {
            ring[next] = ms
        }
        next = (next + 1) % capacity
    }

    public var count: Int { ring.count }
    public var stats: LatencyStats? { LatencyStats(ring) }
    public func reset() {
        ring = []
        next = 0
    }
}

/// Writes steps to a trace file, as internal/latency does in Go: one JSON
/// line each, appended whole, from any thread.
public final class LatencyTraceWriter: @unchecked Sendable {
    private let handle: FileHandle
    private let lock = NSLock()

    /// nil unless path is a trace file that can be opened.
    public init?(path: String) {
        guard path.hasSuffix(latencyTraceSuffix) else { return nil }
        if !FileManager.default.fileExists(atPath: path) {
            FileManager.default.createFile(atPath: path, contents: nil, attributes: [.posixPermissions: 0o600])
        }
        guard let h = FileHandle(forWritingAtPath: path) else { return nil }
        h.seekToEndOfFile()
        handle = h
    }

    public func mark(_ at: String, _ bytes: UnsafeRawBufferPointer) {
        struct Line: Encodable { var t: Int64; var at: String; var n: Int; var b: String }
        let head = bytes.prefix(32)
        let l = Line(t: latencyNow(), at: at, n: bytes.count, b: String(decoding: head, as: UTF8.self))
        guard var data = try? JSONEncoder().encode(l) else { return }
        data.append(0x0a)
        lock.lock()
        defer { lock.unlock() }
        handle.write(data)
    }

    public func mark(_ at: String, _ data: Data) { data.withUnsafeBytes { mark(at, $0) } }

    public func close() {
        lock.lock()
        defer { lock.unlock() }
        try? handle.close()
    }
}
