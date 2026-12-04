import Foundation
import Testing
@testable import ConchKit

struct CopyModeTests {
    /// Lines numbered from start, history of them before the screen, the
    /// cursor on the screen.
    func mode(_ lines: [String], start: Int = 0, total: Int? = nil, history: Int = 0, cursor: PaneCursor? = nil, whole: Bool = true) -> CopyMode {
        CopyMode(pane: "local|p1", read: PaneReadResult(lines: lines, start: start, total: total, history: history, cursor: cursor), wholeHistory: whole)
    }

    func press(_ m: inout CopyMode, _ keys: CopyKey...) -> CopyEffect {
        var last = CopyEffect.none
        for k in keys { last = m.press(k) }
        return last
    }

    @Test func paramsLeaveOutWhatOlderServersNeverSaw() throws {
        let enc = JSONEncoder()
        enc.outputFormatting = .sortedKeys
        #expect(String(decoding: try enc.encode(PaneReadParams(id: "p1")), as: UTF8.self) == #"{"id":"p1"}"#)
        #expect(String(decoding: try enc.encode(PaneReadParams(id: "p1", history: true, before: 40, limit: 10)), as: UTF8.self)
            == #"{"before":40,"history":true,"id":"p1","limit":10}"#)
    }

    @Test func decodesAnAnswerWithZerosLeftOut() throws {
        let r = try JSONDecoder().decode(PaneReadResult.self, from: Data(#"{"lines":["a","b"],"total":2,"cursor":{"row":1,"col":0}}"#.utf8))
        #expect(r.start == nil && r.history == nil && r.cursor == PaneCursor(row: 1, col: 0))
        let m = CopyMode(pane: "p", read: r, wholeHistory: true)
        #expect(m.start == 0 && m.cursor == CopyPoint(line: 1, col: 0))
    }

    @Test func startsOnThePanesCursor() {
        let m = mode(["old", "older", "$ ls", "a b", "$ "], start: 10, total: 15, history: 12, cursor: PaneCursor(row: 2, col: 2))
        #expect(m.cursor == CopyPoint(line: 14, col: 1)) // past the text: on its last character
        #expect(m.status == "line 15 of 15")
        #expect(m.moreAbove)
    }

    @Test func anOlderServersScreenStartsOnItsLastText() {
        let m = mode(["$ ls", "a b", "", ""], whole: false)
        #expect(m.cursor == CopyPoint(line: 1, col: 0))
        #expect(!m.moreAbove && m.total == 4)
    }

    @Test func emptyReadIsHarmless() {
        var m = mode([])
        #expect(m.cursor == CopyPoint(line: 0, col: 0))
        for k: CopyKey in [.up, .down, .left, .right, .wordNext, .wordBack, .top, .bottom, .lineEnd, .selectChars] {
            #expect(m.press(k) == .none)
        }
        #expect(m.selectedText == "")
    }

    @Test func movesClampAtEveryEdge() {
        var m = mode(["abc", "", "defgh"], cursor: PaneCursor(row: 0, col: 0))
        #expect(press(&m, .up, .left) == .none)
        #expect(m.cursor == CopyPoint(line: 0, col: 0))
        _ = press(&m, .right, .right, .right, .right)
        #expect(m.cursor.col == 2)
        _ = press(&m, .down) // an empty line
        #expect(m.cursor == CopyPoint(line: 1, col: 0))
        _ = press(&m, .down) // back to the column it wanted
        #expect(m.cursor == CopyPoint(line: 2, col: 2))
        _ = press(&m, .down, .down, .lineEnd)
        #expect(m.cursor == CopyPoint(line: 2, col: 4))
        _ = press(&m, .lineStart)
        #expect(m.cursor.col == 0)
        _ = press(&m, .top)
        #expect(m.cursor == CopyPoint(line: 0, col: 0))
        _ = press(&m, .bottom)
        #expect(m.cursor.line == 2)
    }

    @Test func pagesMoveByTheView() {
        var m = mode((0..<100).map { "l\($0)" }, cursor: PaneCursor(row: 99, col: 0))
        m.page = 20
        _ = press(&m, .pageUp)
        #expect(m.cursor.line == 80)
        _ = press(&m, .halfUp)
        #expect(m.cursor.line == 70)
        _ = press(&m, .halfDown, .pageDown, .pageDown)
        #expect(m.cursor.line == 99)
    }

    @Test func wordMotionsCrossLines() {
        var m = mode(["foo bar.baz", "  next", ""], cursor: PaneCursor(row: 0, col: 0))
        _ = press(&m, .wordNext)
        #expect(m.cursor.col == 4) // bar
        _ = press(&m, .wordNext)
        #expect(m.cursor.col == 7) // .
        _ = press(&m, .wordNext)
        #expect(m.cursor.col == 8) // baz
        _ = press(&m, .wordNext)
        #expect(m.cursor == CopyPoint(line: 1, col: 2)) // next line's word
        _ = press(&m, .wordNext) // nothing after: stays on the last line
        #expect(m.cursor.line == 2)
        _ = press(&m, .wordBack)
        #expect(m.cursor == CopyPoint(line: 1, col: 2))
        _ = press(&m, .wordBack)
        #expect(m.cursor == CopyPoint(line: 0, col: 8))
        _ = press(&m, .right, .wordBack) // inside a word: its start
        #expect(m.cursor.col == 8)
        _ = press(&m, .wordBack, .wordBack, .wordBack)
        #expect(m.cursor.col == 0)
        #expect(press(&m, .wordBack) == .none)
    }

    @Test func charSelectionBothWays() {
        var m = mode(["hello world", "second line"], cursor: PaneCursor(row: 0, col: 6))
        _ = press(&m, .selectChars, .down, .lineStart, .right)
        #expect(m.selectedText == "world\nse")
        #expect(m.status == "line 2 of 2 · 2 lines selected")
        // Backwards: the anchor stays, the cursor's end comes first.
        var n = mode(["hello world", "second line"], cursor: PaneCursor(row: 1, col: 3))
        _ = press(&n, .selectChars, .up, .lineStart)
        #expect(n.selectedText == "hello world\nseco")
        #expect(n.selected(on: 0)! == (0, nil))
        #expect(n.selected(on: 1)! == (0, 4))
        #expect(n.selected(on: 2) == nil)
    }

    @Test func lineSelectionAndSwitching() {
        var m = mode(["one   ", "two", "three"], cursor: PaneCursor(row: 0, col: 2))
        _ = press(&m, .selectLines, .down)
        #expect(m.selectedText == "one\ntwo") // trailing blanks dropped
        _ = press(&m, .selectChars) // to characters, from the same anchor
        #expect(m.select == .chars && m.selectedText == "e\ntwo")
        _ = press(&m, .selectChars) // off
        #expect(m.select == .none && m.selectedText == nil)
        #expect(m.status == "line 2 of 3")
    }

    @Test func wideCharactersAreCutWhole() {
        var m = mode(["日本 wide", "x"], cursor: PaneCursor(row: 0, col: 0))
        _ = press(&m, .right)
        #expect(m.cursor.col == 2) // a wide character is two cells
        _ = press(&m, .selectChars)
        #expect(m.selectedText == "本")
        #expect(m.selected(on: 0)! == (2, 4))
        _ = press(&m, .right, .right)
        #expect(m.selectedText == "本 w")
        _ = press(&m, .selectChars, .down, .up)
        #expect(m.cursor.col == 5) // kept to the column it wanted
        #expect(cellWidth(of: "日本 wide") == 9)
        #expect(cellWidth("😀") == 2 && cellWidth("a") == 1 && cellWidth("é") == 1)
    }

    @Test func yCopiesAndLeaves() {
        var m = mode(["a", "b", "c"], cursor: PaneCursor(row: 0, col: 0))
        _ = press(&m, .selectLines, .down, .down)
        #expect(m.press(.copy) == .copy("a\nb\nc", lines: 3))
        var n = mode(["just this  "], cursor: PaneCursor(row: 0, col: 0))
        #expect(n.press(.copy) == .copy("just this", lines: 1)) // nothing selected: the line
    }

    @Test func escStepsBack() {
        var m = mode(["abc"], cursor: PaneCursor(row: 0, col: 0))
        _ = press(&m, .selectChars)
        #expect(m.press(.leave) == .none && m.select == .none)
        #expect(m.press(.leave) == .leave)
    }

    @Test func keysFromTheKeyboard() {
        #expect(CopyKey(keyCode: 0, characters: "j") == .down)
        #expect(CopyKey(keyCode: 0, characters: "G") == .bottom)
        #expect(CopyKey(keyCode: 53, characters: "\u{1b}") == .leave)
        #expect(CopyKey(keyCode: 116, characters: nil) == .pageUp)
        #expect(CopyKey(keyCode: 0, characters: "u", control: true) == .halfUp)
        #expect(CopyKey(keyCode: 0, characters: "c", command: true) == .copy)
        #expect(CopyKey(keyCode: 0, characters: "t", command: true) == nil) // the menus'
        #expect(CopyKey(keyCode: 0, characters: "j", typing: true) == .text("j"))
        #expect(CopyKey(keyCode: 36, characters: "\r", typing: true) == .enter)
        #expect(CopyKey(keyCode: 0, characters: "z") == nil)
    }

    // MARK: search

    func typed(_ m: inout CopyMode, _ s: String) {
        for c in s { _ = m.press(.text(String(c))) }
    }

    @Test func searchFindsEveryMatchAndGoesRound() {
        var m = mode(["tokenAllows x", "nothing", "func tokenAllows(", "TokenAllows"], cursor: PaneCursor(row: 1, col: 0))
        #expect(m.press(.search) == .none)
        typed(&m, "tokenallows") // no capitals: either case
        #expect(m.matches.count == 3)
        #expect(m.current == 1 && m.cursor == CopyPoint(line: 2, col: 5)) // the first after the cursor
        #expect(m.matchNote == "2 of 3" && m.status == "searching · 3 matches")
        _ = press(&m, .enter)
        #expect(!m.searching && m.selectedText == "tokenAllows")
        _ = press(&m, .next, .next)
        #expect(m.current == 0 && m.cursor.line == 0) // round from the bottom
        _ = press(&m, .previous)
        #expect(m.current == 2)
        // A capital matches its case alone.
        _ = press(&m, .leave, .leave) // marks, then the selection
        _ = press(&m, .search)
        typed(&m, "Token")
        #expect(m.matches == [CopyMatch(line: 3, col: 0, width: 5)])
    }

    @Test func searchBackwardAndTyping() {
        var m = mode(["ab", "ab", "ab"], cursor: PaneCursor(row: 1, col: 0))
        _ = press(&m, .searchBack)
        typed(&m, "ab")
        #expect(m.current == 0) // the one before the cursor
        _ = press(&m, .backspace)
        #expect(m.query == "a" && m.current == 0)
        _ = press(&m, .backspace, .backspace) // empty, then out of the bar
        #expect(!m.searching)
        _ = press(&m, .search)
        typed(&m, "zz")
        #expect(m.matches.isEmpty && m.matchNote == "no matches")
        _ = press(&m, .leave)
        #expect(!m.searching && m.query.isEmpty)
    }

    @Test func searchWideCharactersCountCells() {
        var m = mode(["日本 target"], cursor: PaneCursor(row: 0, col: 0))
        _ = press(&m, .search)
        typed(&m, "target")
        #expect(m.matches == [CopyMatch(line: 0, col: 5, width: 6)])
        _ = press(&m, .leave, .search)
        typed(&m, "本")
        #expect(m.matches == [CopyMatch(line: 0, col: 2, width: 2)])
    }

    // MARK: paging

    @Test func reachingTheTopAsksForTheEarlierPart() {
        var m = mode(["c", "d", "e"], start: 2, total: 5, history: 2, cursor: PaneCursor(row: 0, col: 0))
        #expect(m.press(.up) == .loadEarlier)
        m.loading = true
        #expect(m.press(.up) == .none) // already asked
        #expect(m.merge(earlier: PaneReadResult(lines: ["a", "b"], start: 0, total: 5)) == .none)
        #expect(m.start == 0 && m.lines == ["a", "b", "c", "d", "e"] && !m.loading)
        #expect(m.cursor == CopyPoint(line: 2, col: 0) && m.text(m.cursor.line) == "c") // the same line
        #expect(!m.moreAbove)
    }

    @Test func mergeKeepsTheSelectionOnItsLines() {
        var m = mode(["c", "d"], start: 2, total: 4, history: 2, cursor: PaneCursor(row: 1, col: 0))
        _ = press(&m, .selectLines, .up)
        _ = m.merge(earlier: PaneReadResult(lines: ["a", "b"], start: 0, total: 4))
        #expect(m.selectedText == "c\nd")
    }

    @Test func anOverlappingPartGivesOnlyWhatIsBefore() {
        var m = mode(["c", "d"], start: 2, total: 4)
        _ = m.merge(earlier: PaneReadResult(lines: ["a", "b", "c"], start: 0, total: 4))
        #expect(m.lines == ["a", "b", "c", "d"])
    }

    @Test func anEmptyPartEndsTheAsking() {
        var m = mode(["c", "d"], start: 2, total: 4, cursor: PaneCursor(row: 0, col: 0))
        _ = m.merge(earlier: PaneReadResult(lines: [], start: 2, total: 4))
        #expect(!m.moreAbove)
        #expect(m.press(.up) == .none)
    }

    @Test func gReadsEverythingThenGoesToTheTop() {
        var m = mode(["e", "f"], start: 4, total: 6, history: 4, cursor: PaneCursor(row: 1, col: 0))
        #expect(m.press(.top) == .loadAll)
        #expect(m.merge(earlier: PaneReadResult(lines: ["c", "d"], start: 2)) == .loadAll)
        #expect(m.cursor.line == 5) // not yet
        #expect(m.merge(earlier: PaneReadResult(lines: ["a", "b"], start: 0)) == .none)
        #expect(m.cursor == CopyPoint(line: 0, col: 0))
    }

    @Test func searchReadsEverythingAndFindsInIt() {
        var m = mode(["x", "y"], start: 2, total: 4, history: 2, cursor: PaneCursor(row: 1, col: 0))
        #expect(m.press(.search) == .loadAll)
        typed(&m, "a")
        #expect(m.matches.isEmpty)
        #expect(m.merge(earlier: PaneReadResult(lines: ["a", "b"], start: 0)) == .none)
        #expect(m.matches == [CopyMatch(line: 0, col: 0, width: 1)])
    }

    @Test func aFailedReadStopsTheTopWaiting() {
        var m = mode(["e", "f"], start: 4, total: 6, cursor: PaneCursor(row: 1, col: 0))
        _ = press(&m, .top)
        m.noEarlier()
        #expect(m.cursor == CopyPoint(line: 4, col: 0) && !m.moreAbove)
    }

    // MARK: the view

    @Test func theViewFollowsTheCursor() {
        var m = mode((0..<50).map { "l\($0)" }, cursor: PaneCursor(row: 49, col: 0))
        m.fit(rows: 10)
        #expect(m.shown(rows: 10) == 40...49) // the bottom
        _ = press(&m, .halfUp, .halfUp)
        m.fit(rows: 10)
        #expect(m.cursor.line == 39 && m.shown(rows: 10) == 39...48)
        _ = press(&m, .top)
        m.fit(rows: 10)
        #expect(m.shown(rows: 10) == 0...9)
        // Fewer lines than rows: all of them, from the first.
        var few = mode(["a", "b"])
        few.fit(rows: 10)
        #expect(few.shown(rows: 10) == 0...1)
        #expect(mode([]).shown(rows: 5) == nil)
    }

    @Test func anEarlierPartKeepsTheViewWhereItWas() {
        var m = mode((10..<20).map { "l\($0)" }, start: 10, total: 20, history: 10, cursor: PaneCursor(row: 0, col: 0))
        m.fit(rows: 5)
        #expect(m.shown(rows: 5) == 10...14)
        _ = m.merge(earlier: PaneReadResult(lines: (0..<10).map { "l\($0)" }, start: 0))
        m.fit(rows: 5)
        #expect(m.shown(rows: 5) == 10...14 && m.text(10) == "l10")
    }

    @Test func toastsAndNotes() {
        #expect(copiedToast(lines: 7, chars: 120) == "✓ Copied 7 lines · plain text")
        #expect(copiedToast(lines: 1, chars: 3) == "✓ Copied 1 line · plain text")
        #expect(copiedToast(lines: 1, chars: 0) == "Nothing to copy")
        #expect(copyScreenChanged(was: ["a"], now: ["a", ""]))
        #expect(!copyScreenChanged(was: ["a"], now: ["a"]))
        var m = mode(["a"])
        #expect(copyModeNote(m, machine: "local") == nil)
        m.newOutput = true
        #expect(copyModeNote(m, machine: "local") == "snapshot · new output below")
        #expect(copyModeNote(mode(["a"], whole: false), machine: "local")?.contains("older") == true)
    }
}
