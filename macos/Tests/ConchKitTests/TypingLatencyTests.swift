import Foundation
import Testing
@testable import ConchKit

@Test func latencyTraceParsesAndSkipsBadLines() {
    let text = """
    {"t":100,"at":"attach.in","n":1,"b":"a"}
    {"t":150,"at":"pane.typed","n":1,"b":"a","pane":"p1"}
    {"t":160,"at":"pane.wr
    not json

    {"t":170,"at":"pane.write","n":0}
    """
    let s = parseLatencyTrace(text)
    #expect(s.count == 3)
    #expect(s[0].t == 100 && s[0].at == "attach.in" && s[0].n == 1 && s[0].b == "a" && s[0].pane == nil)
    #expect(s[1].pane == "p1")
    #expect(s[2].b == nil)
    #expect(parseLatencyTrace("").isEmpty)
}

@Test func latencyStatsFigures() {
    #expect(LatencyStats([]) == nil)
    let one = LatencyStats([4])!
    #expect(one.count == 1 && one.min == 4 && one.p50 == 4 && one.p99 == 4 && one.max == 4 && one.mean == 4)
    // 1…100: nearest rank.
    let s = LatencyStats((1...100).map(Double.init).shuffled())!
    #expect(s.min == 1 && s.max == 100)
    #expect(s.p50 == 50 && s.p95 == 95 && s.p99 == 99)
    #expect(s.mean == 50.5)
    let two = LatencyStats([10, 2])!
    #expect(two.p50 == 2 && two.p95 == 10)
}

@Test func latencySampleMs() {
    #expect(LatencySample(key: "a", typed: 1000, shown: 3500).ms == 2.5)
    #expect(LatencySample(key: "a", typed: 1000, shown: nil).ms == nil)
}

private func steps(_ key: String, from t0: Int64, pane: String = "p1", server: Bool = true) -> [LatencyStep] {
    var out = [LatencyStep(t: t0 + 300, at: "attach.in", b: key)]
    if server {
        out += [LatencyStep(t: t0 + 500, at: "pane.typed", b: key, pane: pane),
                LatencyStep(t: t0 + 550, at: "pane.write", b: key, pane: pane),
                LatencyStep(t: t0 + 560, at: "pane.read", b: key, pane: pane),
                LatencyStep(t: t0 + 700, at: "pane.raw", b: key, pane: pane)]
    }
    out += [LatencyStep(t: t0 + 900, at: "attach.out", b: key),
            LatencyStep(t: t0 + 950, at: "attach.wrote", b: key),
            LatencyStep(t: t0 + 600, at: "attach.sent", b: key)]
    return out
}

@Test func latencyStepsMatchEachKeyInItsWindow() {
    let samples = [LatencySample(key: "a", typed: 10_000, shown: 11_200),
                   LatencySample(key: "b", typed: 20_000, shown: 21_200)]
    // Another pane's steps carrying the same key are not the probe's.
    let trace = steps("a", from: 10_000) + steps("b", from: 20_000)
        + [LatencyStep(t: 10_100, at: "pane.read", b: "a", pane: "other")]
    let at = latencySteps(samples, trace.shuffled(), pane: "p1")
    #expect(at.count == 2)
    #expect(at[0]["key"] == 10_000 && at[0]["shown"] == 11_200)
    #expect(at[0]["attach.in"] == 10_300 && at[0]["pane.read"] == 10_560)
    #expect(at[1]["attach.out"] == 20_900)
    // A step outside the key's window, or not carrying it, is not its.
    let late = latencySteps([LatencySample(key: "a", typed: 10_000, shown: 10_200)], trace, pane: "p1")
    #expect(late[0]["attach.in"] == nil)
    let other = latencySteps([LatencySample(key: "z", typed: 10_000, shown: 11_200)], trace, pane: "p1")
    #expect(other[0].keys.sorted() == ["key", "shown"])
}

@Test func latencyBreakdownWithTheServersSteps() {
    let samples = [LatencySample(key: "a", typed: 10_000, shown: 11_200),
                   LatencySample(key: "b", typed: 20_000, shown: 21_200),
                   LatencySample(key: "c", typed: 30_000, shown: nil)] // never shown: left out
    let b = latencyBreakdown(samples, steps("a", from: 10_000) + steps("b", from: 20_000), pane: "p1")
    #expect(b.map(\.0.name) == latencyStages.map(\.name))
    let byName = Dictionary(uniqueKeysWithValues: b.map { ($0.0.name, $0.1) })
    #expect(byName["Ghostty → attach (pty, process)"]?.p50 == 0.3)
    #expect(byName["conch's emulator"]?.p50 == 0.14)
    #expect(byName["Ghostty pty, parse, seen"]?.p50 == 0.25)
    #expect(byName["Ghostty pty, parse, seen"]?.count == 2)
    // The stages add up to the whole.
    let sum = b.reduce(0.0) { $0 + $1.1.p50 }
    #expect(abs(sum - 1.2) < 1e-9)
}

@Test func latencyBreakdownWithoutTheServersSteps() {
    // A server from before the measurement writes nothing: its part is
    // one stage.
    let samples = [LatencySample(key: "a", typed: 10_000, shown: 11_200)]
    let b = latencyBreakdown(samples, steps("a", from: 10_000, server: false), pane: "p1")
    #expect(b.map(\.0.name) == ["Ghostty → attach (pty, process)", "attach → server → attach",
                                 "attach → Ghostty write", "Ghostty pty, parse, seen"])
    #expect(b[1].1.p50 == 0.6)
    // No trace at all: the stages from the app's own two ends only.
    #expect(latencyBreakdown(samples, [], pane: "p1").isEmpty)
    #expect(latencyBreakdown([], steps("a", from: 0), pane: "p1").isEmpty)
}

@Test func latencyReportText() {
    let d = [LatencySample(key: "a", typed: 0, shown: 2000), LatencySample(key: "b", typed: 0, shown: 4000)]
    let c = [LatencySample(key: "a", typed: 0, shown: 5000), LatencySample(key: "b", typed: 0, shown: nil)]
    let r = latencyReport(direct: d, conch: c, breakdown: [], note: "server from before")
    #expect(r.contains("Ghostty alone: p50 2.00"))
    #expect(r.contains("Through conch: p50 5.00"))
    #expect(r.contains("conch adds: p50 3.00"))
    #expect(r.contains("never shown: 0 alone, 1 through conch"))
    #expect(r.hasSuffix("server from before"))
    #expect(!r.contains("step by step"))
    #expect(!r.contains("Your own keys"))
    let typed = latencyReport(direct: d, conch: c, breakdown: [], typing: LatencyStats([1, 3]))
    #expect(typed.contains("Your own keys, waiting for the app's main thread: p50 1.00"))
    let none = latencyReport(direct: [], conch: [], breakdown: [])
    #expect(none.contains("Ghostty alone: no keys shown"))
    #expect(!none.contains("conch adds"))
}

@Test func latencyInkCounts() {
    #expect(latencyInk("") == 0)
    #expect(latencyInk("  \n\t ") == 0)
    #expect(latencyInk("probe-ready-42\n ab c\n") == 17)
}

@Test func latencyNowIsWallClockMicros() {
    let now = latencyNow()
    let ref = Int64(Date().timeIntervalSince1970 * 1_000_000)
    #expect(abs(now - ref) < 1_000_000)
}

@Test func latencyProbeKeysAreSingleBytes() {
    #expect(!latencyProbeKeys.isEmpty)
    #expect(latencyProbeKeys.allSatisfy { $0.utf8.count == 1 && !$0.isWhitespace })
    #expect(Set(latencyProbeKeys).count == latencyProbeKeys.count)
    #expect(!latencyProbeCommand.joined(separator: " ").contains(latencyProbeReady))
}

@MainActor @Test func keyDelaysKeepTheLastKeys() {
    let d = KeyDelays(capacity: 3)
    #expect(d.stats == nil && d.count == 0)
    d.record(event: 10, now: 10.002)
    #expect(d.count == 1)
    #expect(abs(d.stats!.p50 - 2) < 1e-6)
    // Back in time, or a minute old: left out.
    d.record(event: 10, now: 9.9)
    d.record(event: 0, now: 61)
    #expect(d.count == 1)
    for ms in [4.0, 6, 8] { d.record(event: 100, now: 100 + ms / 1000) }
    // Only the last three: 2 was pushed out.
    #expect(d.count == 3)
    #expect(abs(d.stats!.min - 4) < 1e-6 && abs(d.stats!.max - 8) < 1e-6)
    d.reset()
    #expect(d.count == 0 && d.stats == nil)
    #expect(KeyDelays(capacity: 0).capacity == 1)
}

@Test func latencyBreakdownForTheDirectLink() {
    let samples = [LatencySample(key: "a", typed: 10_000, shown: 11_000)]
    let steps: [LatencyStep] = [
        LatencyStep(t: 10_100, at: "link.in", b: "a"),
        LatencyStep(t: 10_300, at: "pane.typed", b: "a", pane: "p1"),
        LatencyStep(t: 10_350, at: "pane.write", b: "a", pane: "p1"),
        LatencyStep(t: 10_360, at: "pane.read", b: "a", pane: "p1"),
        LatencyStep(t: 10_400, at: "pane.raw", b: "a", pane: "p1"),
        LatencyStep(t: 10_600, at: "link.out", b: "a"),
        LatencyStep(t: 10_700, at: "link.fed", b: "a"),
    ]
    let b = latencyBreakdown(samples, steps, pane: "p1", link: true)
    #expect(b.map(\.0.name) == latencyLinkStages.map(\.name))
    #expect(abs(b.reduce(0.0) { $0 + $1.1.p50 } - 1.0) < 1e-9)
    // Without the server's steps: its part whole.
    let short = latencyBreakdown(samples, steps.filter { $0.pane == nil }, pane: "p1", link: true)
    #expect(short.map(\.0.name) == ["Ghostty → app (IO thread callback)", "app → server → app",
                                      "Ghostty parse (process_output)", "seen"])
    #expect(short[1].1.p50 == 0.5)
}

@Test func latencyReportWithTheLink() {
    let d = [LatencySample(key: "a", typed: 0, shown: 1000)]
    let l = [LatencySample(key: "a", typed: 0, shown: 1500)]
    let r = latencyReport(direct: d, conch: [], breakdown: [], link: l)
    #expect(r.contains("Through conch, direct (no attach): p50 1.50"))
    #expect(r.contains("direct adds: p50 0.50"))
    #expect(!latencyReport(direct: d, conch: [], breakdown: []).contains("direct"))
}

@Test func latencyTraceWriterLines() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    #expect(LatencyTraceWriter(path: dir.appendingPathComponent("x.txt").path) == nil)
    let path = dir.appendingPathComponent("t" + latencyTraceSuffix).path
    let w = try #require(LatencyTraceWriter(path: path))
    w.mark("link.in", Data("q".utf8))
    w.mark("link.out", Data(String(repeating: "z", count: 100).utf8))
    w.close()
    let steps = parseLatencyTrace(try String(contentsOfFile: path, encoding: .utf8))
    #expect(steps.count == 2)
    #expect(steps[0].at == "link.in" && steps[0].b == "q" && steps[0].n == 1)
    #expect(steps[1].n == 100 && steps[1].b?.count == 32)
}
