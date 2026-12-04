import Foundation
import Testing
@testable import ConchKit

@Test func launchSampleSteps() {
    let s = LaunchSample(requested: 1_000_000, replied: 1_002_000, firstInk: 1_025_000, settled: 1_480_000)
    #expect(s.createMs == 2)
    #expect(s.inkMs == 25)
    #expect(s.readyMs == 480)
    let never = LaunchSample(requested: 5)
    #expect(never.createMs == nil && never.inkMs == nil && never.readyMs == nil)
}

@Test func launchFromSpareByWhenItWasMade() {
    let asked: Int64 = 1_700_000_000_000_000
    let before = Date(timeIntervalSince1970: Double(asked - 2_000_000) / 1_000_000)
    let after = Date(timeIntervalSince1970: Double(asked + 3_000) / 1_000_000)
    let justBefore = Date(timeIntervalSince1970: Double(asked - 200) / 1_000_000)
    #expect(launchFromSpare(created: before, requested: asked))
    #expect(!launchFromSpare(created: after, requested: asked))
    // Within the margin: the clocks' rounding, not a spare.
    #expect(!launchFromSpare(created: justBefore, requested: asked))
    #expect(!launchFromSpare(created: nil, requested: asked))
}

@Test func screenSettlesAfterQuiet() {
    var w = ScreenSettle(quiet: 300)
    // Nothing on screen yet: never settled, however long.
    #expect(w.look(nil, at: 0) == nil)
    #expect(w.look("  \n ", at: 1000) == nil)
    #expect(w.look("", at: 5000) == nil)
    // Ink, then more of it: the clock starts again at each change.
    #expect(w.look("$", at: 6000) == nil)
    #expect(w.look("$ loading", at: 6100) == nil)
    #expect(w.look("$ loading", at: 6399) == nil)
    // Quiet long enough: settled at the last change, not now.
    #expect(w.look("$ loading", at: 6400) == 6100)
    #expect(w.look("$ loading", at: 9000) == 6100)
    // Trailing blanks are no change.
    #expect(w.look("$ loading\n  ", at: 9100) == 6100)
}

@Test func launchStatsAndReport() {
    let samples = [
        LaunchSample(requested: 0, replied: 3000, firstInk: 30000, settled: 600_000),
        LaunchSample(requested: 0, replied: 2000, firstInk: 20000, settled: 40000, fromSpare: true),
        LaunchSample(requested: 0, replied: 2000, firstInk: 22000, settled: nil, fromSpare: true),
    ]
    let st = LaunchStats(samples)
    #expect(st.count == 3 && st.spares == 2)
    #expect(st.ready?.count == 2)
    #expect(st.create?.max == 3)
    let r = launchReport(kind: "Terminal", folder: "/src", samples: samples)
    #expect(r.contains("Launch time: Terminal in /src"))
    #expect(r.contains("From a spare (2): ready p50 40 ms"))
    #expect(r.contains("Started when asked (1): ready p50 600 ms"))
    #expect(r.contains("1 never settled"))
    // No launches: the header alone, no figures.
    let empty = launchReport(kind: "claude", folder: "~", samples: [])
    #expect(!empty.contains("From a spare") && !empty.contains("Started when asked"))
    #expect(LaunchStats([]).ready == nil)
}

/// A launch with each step in milliseconds from asking.
private func launch(_ server: Double, _ ink: Double, _ ready: Double?, spare: Bool = false, skipped: Bool = false) -> LaunchSample {
    LaunchSample(requested: 0, replied: Int64(server * 1000), firstInk: Int64(ink * 1000),
                 settled: ready.map { Int64($0 * 1000) }, fromSpare: spare, spareSkipped: skipped)
}

@Test func launchSummaryTiles() {
    let s = LaunchSummary([
        launch(8, 40, 124, skipped: true), launch(9, 44, 123, skipped: true), launch(7, 37, 120, skipped: true),
        launch(8, 30, 571), // the first plain one: started when asked, seeding the spare
        launch(2, 20, 52, spare: true), launch(2, 20, 50, spare: true), launch(3, 25, 89, spare: true),
    ])
    #expect(s.spare == 52)
    // 120, 123, 124, 571: the nearest-rank median of four is the second.
    #expect(s.asked == 123)
    #expect(s.saves == 71)
    #expect(abs((s.sooner ?? 0) - 123.0 / 52) < 1e-9)
    let p = s.parts!
    #expect(abs(p.server + p.ink + p.startup - 1) < 1e-9)
    // The shell's start-up after first ink is most of it, as measured.
    #expect(p.startup > p.ink && p.ink > p.server)
}

@Test func launchSummaryWithOneSideOnly() {
    let cold = LaunchSummary([launch(8, 40, 120)])
    #expect(cold.spare == nil && cold.asked == 120 && cold.saves == nil && cold.sooner == nil)
    let warm = LaunchSummary([launch(2, 20, 50, spare: true)])
    #expect(warm.asked == nil && warm.parts == nil && warm.saves == nil)
    let none = LaunchSummary([])
    #expect(none.spare == nil && none.asked == nil && none.parts == nil)
    // Never settled: no ready time, and no share of it either.
    let lost = LaunchSummary([launch(8, 40, nil)])
    #expect(lost.asked == nil && lost.parts == nil)
    // All zero (a clock that did not move): no shares rather than NaN.
    #expect(LaunchSummary([launch(0, 0, 0)]).parts == nil)
}

@Test func launchCSVLines() {
    let csv = launchCSV([launch(8, 40, 124, skipped: true), LaunchSample(requested: 0, fromSpare: true)])
    let lines = csv.split(separator: "\n", omittingEmptySubsequences: false)
    #expect(lines[0] == "launch,server_ms,first_ink_ms,ready_ms,from_spare,spare_skipped")
    #expect(lines[1] == "1,8.0,40.0,124.0,false,true")
    #expect(lines[2] == "2,,,,true,false")
    #expect(lines.count == 4 && lines[3].isEmpty)
    #expect(launchCSV([]).split(separator: "\n").count == 1)
}

@Test func launchTimeLeftEstimates() {
    #expect(launchTimeLeft(done: 0, total: 6, elapsed: 0) == nil)
    #expect(launchTimeLeft(done: 2, total: 6, elapsed: 6) == 12)
    #expect(launchTimeLeft(done: 6, total: 6, elapsed: 18) == 0)
    #expect(launchTimeLeft(done: 7, total: 6, elapsed: 18) == nil)
}

@Test func launchHistoryKeepsAndReads() throws {
    let t = Date(timeIntervalSince1970: 1_800_000_000)
    let run = LaunchRun(id: "a", started: t, kind: "Terminal", folder: "/src", build: "abc", spareKept: true,
                        samples: [launch(8, 40, 124), launch(2, 20, 52, spare: true), launch(8, 40, nil)])
    #expect(run.spareP50 == 52 && run.askedP50 == 124 && run.readyMax == 124 && run.inkP50 == 40)
    let kept = launchHistory([], adding: run)
    let back = launchHistory(launchHistoryData(kept))
    #expect(back == kept)
    // Past the limit, the oldest go.
    var many: [LaunchRun] = []
    for i in 0..<5 { many = launchHistory(many, adding: LaunchRun(id: "\(i)", started: t, kind: "k", folder: "/", build: nil, spareKept: false, samples: []), max: 3) }
    #expect(many.map(\.id) == ["2", "3", "4"])
    #expect(launchHistory(many, adding: run, max: 0).isEmpty)
    // Missing, empty or broken files are no runs.
    #expect(launchHistory(nil).isEmpty)
    #expect(launchHistory(Data()).isEmpty)
    #expect(launchHistory(Data("[{\"id\":".utf8)).isEmpty)
}

@Test func launchHistoryReadsOlderSamples() throws {
    // A sample written before spareSkipped existed still reads.
    let json = #"[{"id":"x","started":"2027-01-15T08:00:00Z","kind":"claude","folder":"/","spareKept":false,"samples":[{"requested":0,"settled":90000}]}]"#
    let runs = launchHistory(Data(json.utf8))
    #expect(runs.count == 1 && runs[0].build == nil)
    #expect(runs[0].samples[0].readyMs == 90 && !runs[0].samples[0].fromSpare && !runs[0].samples[0].spareSkipped)
}

@Test func launchDifferenceBetweenRuns() {
    let t = Date()
    let a = LaunchRun(started: t, kind: "k", folder: "/", build: nil, spareKept: false, samples: [launch(8, 40, 120)])
    let b = LaunchRun(started: t, kind: "k", folder: "/", build: nil, spareKept: true,
                      samples: [launch(8, 40, 150), launch(2, 20, 50, spare: true)])
    let ab = launchDifference(a, b)
    #expect(ab.asked == 30 && ab.spare == nil) // a had no launch from a spare
    #expect(launchDifference(b, a).asked == -30)
    let c = LaunchRun(started: t, kind: "k", folder: "/", build: nil, spareKept: true, samples: [launch(2, 20, 40, spare: true)])
    #expect(launchDifference(b, c).spare == -10 && launchDifference(b, c).asked == nil)
    let empty = LaunchRun(started: t, kind: "k", folder: "/", build: nil, spareKept: false, samples: [])
    #expect(launchDifference(a, empty).asked == nil && launchDifference(a, empty).spare == nil)
}

@Test func launchSpareSetting() {
    var c: [String: JSONValue] = [:]
    #expect(!launchSpareKept(c, agent: "") && !launchSpareKept(c, agent: "claude"))
    // A terminal's spare: [shell] warm, the rest of [shell] left alone.
    c["shell"] = .object(["omz_theme": .string("robbyrussell")])
    c = launchKeepingSpare(c, agent: "")
    #expect(launchSpareKept(c, agent: ""))
    #expect(c["shell"] == .object(["omz_theme": .string("robbyrussell"), "warm": .bool(true)]))
    #expect(!launchSpareKept(c, agent: "claude"))
    // An agent's: added to [agents] warm once, the others kept.
    c["agents"] = .object(["warm": .array([.string("codex")]), "park": .bool(true)])
    c = launchKeepingSpare(c, agent: "claude")
    c = launchKeepingSpare(c, agent: "claude")
    #expect(c["agents"] == .object(["warm": .array([.string("codex"), .string("claude")]), "park": .bool(true)]))
    #expect(launchSpareKept(c, agent: "claude") && launchSpareKept(c, agent: "codex"))
    // Off, and the wrong shapes, are no spare.
    #expect(!launchSpareKept(["shell": .object(["warm": .bool(false)])], agent: ""))
    #expect(!launchSpareKept(["shell": .string("x"), "agents": .object(["warm": .string("claude")])], agent: "claude"))
    #expect(!launchSpareKept(["shell": .string("x")], agent: ""))
    // A table that was not one is made one.
    #expect(launchSpareKept(launchKeepingSpare(["agents": .string("x")], agent: "claude"), agent: "claude"))
}
