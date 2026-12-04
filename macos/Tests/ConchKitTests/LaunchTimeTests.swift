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
