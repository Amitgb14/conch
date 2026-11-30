import Foundation
import Testing
@testable import ConchKit

// A raw pane's room follows the cells the terminal measures now, not only
// the ones it had when last laid out: a font size change (⌘+) alters them
// with no layout, and the server kept the old width — 244 columns said,
// 231 drawn, an agent's reply piled on itself.
@Suite struct RoomWatchTests {
    let small = CellMetrics(cellWidth: 8, cellHeight: 16, padX: 8, padY: 6)
    let big = CellMetrics(cellWidth: 8.5, cellHeight: 17, padX: 8, padY: 6)

    @Test func aLayoutSaysTheRoomOnce() {
        var w = RoomWatch()
        // 8 + 244×8 + 8 wide, 6 + 43×16 + 6 high.
        #expect(w.laidOut(width: 1968, height: 700, metrics: small) == CellSize(cols: 244, rows: 43))
        #expect(w.said == CellSize(cols: 244, rows: 43))
        // Laid out again the same: nothing new to say.
        #expect(w.laidOut(width: 1968, height: 700, metrics: small) == nil)
        #expect(!w.stale(small))
    }

    @Test func biggerCellsInTheSameSpaceAreSeen() {
        var w = RoomWatch()
        _ = w.laidOut(width: 1968, height: 700, metrics: small)
        // The font grew; the space did not.
        #expect(w.stale(big))
        let r = w.laidOut(width: 1968, height: 700, metrics: big)
        #expect(r == CellSize(cols: 229, rows: 40))
        #expect(!w.stale(big))
        // And back.
        #expect(w.stale(small))
        #expect(w.laidOut(width: 1968, height: 700, metrics: small) == CellSize(cols: 244, rows: 43))
    }

    @Test func nothingKnownIsNeverStale() {
        var w = RoomWatch()
        #expect(!w.stale(small))                 // never laid out
        #expect(w.laidOut(width: 1968, height: 700, metrics: nil) == nil)
        #expect(!w.stale(nil))                   // cells not measured yet
        #expect(w.stale(small))                  // laid out before cells were known: say it
        // A space too small for one cell holds no room, and is not stale.
        var tiny = RoomWatch()
        #expect(tiny.laidOut(width: 10, height: 10, metrics: small) == nil)
        #expect(!tiny.stale(big))
    }
}
