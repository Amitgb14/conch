import Foundation

// Copy mode (⌘⇧C), as tmux's: the keyboard moves a cursor over a pane's
// whole history and selects from it. The text is conch's own — the
// server's history read as plain text (pane.read with history, the same
// lines pane.search counts) — so it reaches what a full-screen agent said
// pages ago, which Ghostty's own scrollback never held. It is a snapshot:
// the program goes on underneath, and what it prints meanwhile is not in
// it. The view draws this model; everything it decides is here.

/// pane.read's parameters: the screen alone, as it always was, or with
/// history a part of the history and screen (pane.read.history.v1).
public struct PaneReadParams: Encodable, Equatable, Sendable {
    public var id: String
    public var history: Bool?
    public var before: Int?
    public var limit: Int?

    public init(id: String, history: Bool = false, before: Int = 0, limit: Int = 0) {
        self.id = id
        self.history = history ? true : nil
        self.before = before > 0 ? before : nil
        self.limit = limit > 0 ? limit : nil
    }
}

/// A cell of a pane's screen, counted from 0 at the top left.
public struct PaneCursor: Decodable, Equatable, Sendable {
    public var row: Int
    public var col: Int
    public init(row: Int, col: Int) {
        self.row = row
        self.col = col
    }
}

/// pane.read's answer. An older server, or a read without history, gives
/// the screen's lines alone; the rest are left out when they are 0.
public struct PaneReadResult: Decodable, Equatable, Sendable {
    public var lines: [String]?
    public var start: Int?
    public var total: Int?
    public var history: Int?
    public var alt: Bool?
    public var cursor: PaneCursor?

    public init(lines: [String], start: Int = 0, total: Int? = nil, history: Int = 0, alt: Bool = false, cursor: PaneCursor? = nil) {
        self.lines = lines
        self.start = start
        self.total = total ?? (start + lines.count)
        self.history = history
        self.alt = alt
        self.cursor = cursor
    }
}

/// The capability a server has to have for the whole history.
public let copyModeCapability = "pane.read.history.v1"

/// What copy mode asks for at a time: the server's own default part.
public let copyModeChunk = 2000

/// A place in the text: a line, numbered as the server numbers them (from
/// the oldest kept line), and a column in cells.
public struct CopyPoint: Equatable, Comparable, Sendable {
    public var line: Int
    public var col: Int
    public init(line: Int, col: Int) {
        self.line = line
        self.col = col
    }
    public static func < (a: CopyPoint, b: CopyPoint) -> Bool { (a.line, a.col) < (b.line, b.col) }
}

/// What a press selects: nothing, characters (v) or whole lines (V).
public enum CopySelect: Equatable, Sendable { case none, chars, lines }

/// A search match, in cells.
public struct CopyMatch: Equatable, Sendable {
    public var line: Int
    public var col: Int
    public var width: Int
    public init(line: Int, col: Int, width: Int) {
        self.line = line
        self.col = col
        self.width = width
    }
}

/// A key as copy mode reads it.
public enum CopyKey: Equatable, Sendable {
    case left, right, up, down, pageUp, pageDown, halfUp, halfDown
    case top, bottom, lineStart, lineEnd, wordNext, wordBack
    case selectChars, selectLines, copy, leave
    case search, searchBack, next, previous
    /// While typing a search: a character, backspace, return.
    case text(String), backspace, enter

    /// The key's meaning, by key code (arrows, pages, esc, return,
    /// delete) or character; nil for a key copy mode leaves alone — ⌘'s,
    /// which are the menus' (⌘C excepted: it copies, as y does).
    public init?(keyCode: UInt16, characters: String?, control: Bool = false, command: Bool = false, typing: Bool = false) {
        if command {
            guard characters?.lowercased() == "c", !typing else { return nil }
            self = .copy
            return
        }
        switch keyCode {
        case 53: self = .leave; return // esc
        case 36, 76: self = .enter; return
        case 51, 117: self = .backspace; return
        case 123: self = .left; return
        case 124: self = .right; return
        case 125: self = .down; return
        case 126: self = .up; return
        case 116: self = .pageUp; return
        case 121: self = .pageDown; return
        case 115: self = .top; return // home
        case 119: self = .bottom; return // end
        default: break
        }
        guard let c = characters, !c.isEmpty else { return nil }
        if control {
            switch c {
            case "u": self = .halfUp
            case "d": self = .halfDown
            case "b": self = .pageUp
            case "f": self = .pageDown
            default: return nil
            }
            return
        }
        if typing {
            self = .text(c)
            return
        }
        switch c {
        case "h": self = .left
        case "l": self = .right
        case "j": self = .down
        case "k": self = .up
        case "g": self = .top
        case "G": self = .bottom
        case "0", "^": self = .lineStart
        case "$": self = .lineEnd
        case "w", "W": self = .wordNext
        case "b", "B": self = .wordBack
        case "v": self = .selectChars
        case "V": self = .selectLines
        case "y": self = .copy
        case "q": self = .leave
        case "/": self = .search
        case "?": self = .searchBack
        case "n": self = .next
        case "N": self = .previous
        default: return nil
        }
    }
}

/// What a press asks of the app.
public enum CopyEffect: Equatable, Sendable {
    case none
    /// Copy mode ends.
    case leave
    /// The text to put on the clipboard, and how many lines it is; copy
    /// mode ends with it.
    case copy(String, lines: Int)
    /// The part of the history before what is here.
    case loadEarlier
    /// Every part before what is here (g, and a search).
    case loadAll
}

/// The keys the status bar and Help show while copy mode is on.
public let copyModeKeys: [(String, String)] = [
    ("hjkl ↑↓", "move"), ("v", "select"), ("V", "lines"), ("y", "copy"), ("/", "search"), ("g G", "top/bottom"), ("esc", "leave"),
]

/// Every key, for Help → Keyboard Shortcuts.
public let copyModeHelp: [(String, String)] = [
    ("⌘⇧C", "copy mode on the focused pane: its whole history, from the keyboard"),
    ("h j k l  ← ↓ ↑ →", "move"),
    ("w  b", "the next word, the one before"),
    ("0  $", "the line's start and end"),
    ("PgUp PgDn  ⌃B ⌃F  ⌃U ⌃D", "a page, half a page"),
    ("g  G", "the oldest line, the newest"),
    ("v  V", "select characters, whole lines"),
    ("y  ⌘C", "copy the selection as plain text and leave"),
    ("/  ?  n  N", "search older or newer, the next match, the one before; ⏎ selects it"),
    ("esc  q", "leave copy mode"),
]

public struct CopyMode: Equatable, Sendable {
    /// key(machine, pane).
    public let pane: String
    /// The lines read so far, the first numbered start.
    public private(set) var lines: [String]
    public private(set) var start: Int
    /// How many lines the pane had in all when it was read, and how many of
    /// them were history.
    public private(set) var total: Int
    public private(set) var history: Int
    /// Whether the server gave its history: an older one gives the screen.
    public let wholeHistory: Bool
    public private(set) var cursor: CopyPoint
    public private(set) var anchor: CopyPoint?
    public private(set) var select = CopySelect.none
    /// The column up and down keep to, as vim's.
    private var wantCol: Int
    /// Rows the view shows, for a page.
    public var page = 24
    /// A part is being read; g or a search wanting all of it waits for it.
    public var loading = false
    private var wantTop = false
    /// Nothing more can be read before start.
    private var exhausted = false
    /// The pane printed something since the snapshot.
    public var newOutput = false
    /// What was read of its screen, to tell new output by.
    public let screen: [String]

    // The search: the query typed so far, which way, every match in what
    // is read and which is current.
    public private(set) var searching = false
    public private(set) var query = ""
    public private(set) var backward = false
    public private(set) var matches: [CopyMatch] = []
    public private(set) var current: Int?
    /// Where the cursor was when the search began: each letter typed
    /// looks again from there.
    private var searchFrom = CopyPoint(line: 0, col: 0)

    /// From a first read: with history (wholeHistory), the cursor on the
    /// pane's cursor; from an older server's screen, on its last line with
    /// text.
    public init(pane: String, read r: PaneReadResult, wholeHistory: Bool) {
        self.pane = pane
        let ls = r.lines ?? []
        lines = ls
        start = wholeHistory ? r.start ?? 0 : 0
        total = wholeHistory ? max(r.total ?? 0, start + ls.count) : ls.count
        history = wholeHistory ? r.history ?? 0 : 0
        self.wholeHistory = wholeHistory
        let screenFrom = max(0, history - start)
        screen = screenFrom < ls.count ? Array(ls[screenFrom...]) : []
        var at: CopyPoint
        if wholeHistory, let c = r.cursor {
            at = CopyPoint(line: history + c.row, col: c.col)
        } else {
            let last = ls.lastIndex { !$0.trimmingCharacters(in: .whitespaces).isEmpty } ?? max(0, ls.count - 1)
            at = CopyPoint(line: start + last, col: 0)
        }
        at.line = min(max(at.line, start), max(start, start + ls.count - 1))
        cursor = at
        wantCol = at.col
        cursor.col = snap(at.col, on: at.line)
    }

    // MARK: what the view reads

    /// The first line in view. The view keeps the cursor in sight: rows
    /// is how many lines it has room for, and it shows the bottom of what
    /// is read until the cursor goes above it.
    public private(set) var top: Int?

    public mutating func fit(rows: Int) {
        let rows = max(1, rows)
        page = rows
        var t = top ?? (lastLine - rows + 1)
        if cursor.line < t { t = cursor.line }
        if cursor.line > t + rows - 1 { t = cursor.line - rows + 1 }
        top = max(start, min(t, lastLine - rows + 1))
    }

    /// The lines in view, from top, for rows of room.
    public func shown(rows: Int) -> ClosedRange<Int>? {
        guard !lines.isEmpty else { return nil }
        let t = max(start, top ?? (lastLine - rows + 1))
        return t...min(lastLine, t + max(1, rows) - 1)
    }

    public var lastLine: Int { start + max(0, lines.count - 1) }
    /// Lines before the first one read, not read yet.
    public var moreAbove: Bool { start > 0 && !exhausted }

    public func text(_ line: Int) -> String {
        let i = line - start
        return lines.indices.contains(i) ? lines[i] : ""
    }

    /// The header's words: "line 228 of 241 · 7 lines selected", or the
    /// search's count.
    public var status: String {
        if searching {
            let n = matches.count
            return "searching · \(n) match\(n == 1 ? "" : "es")"
        }
        var s = "line \(cursor.line + 1) of \(total)"
        if select != .none { s += " · \(selectedLines) line\(selectedLines == 1 ? "" : "s") selected" }
        return s
    }

    /// The search bar's "2 of 9", or what there is instead.
    public var matchNote: String {
        if query.isEmpty { return "" }
        if matches.isEmpty { return loading ? "searching…" : "no matches" }
        return "\(((current ?? 0) + 1)) of \(matches.count)"
    }

    /// The ends of the selection, in order, or nil.
    public var range: (CopyPoint, CopyPoint)? {
        guard select != .none, let a = anchor else { return nil }
        return a <= cursor ? (a, cursor) : (cursor, a)
    }

    public var selectedLines: Int { range.map { $0.1.line - $0.0.line + 1 } ?? 0 }

    /// The cells of line selected, as a half-open range, or nil: whole
    /// lines in line mode (to the edge of the view, end nil), the
    /// characters between the ends — the last one whole, wide or not — in
    /// character mode.
    public func selected(on line: Int) -> (from: Int, to: Int?)? {
        guard let (a, b) = range, line >= a.line, line <= b.line else { return nil }
        if select == .lines { return (0, nil) }
        let from = line == a.line ? a.col : 0
        if line == b.line { return (from, b.col + charWidth(at: b.col, on: line)) }
        return (from, nil)
    }

    /// The text selected, as plain text: whole lines in line mode,
    /// characters in character mode; a line's trailing blanks dropped.
    public var selectedText: String? {
        guard let (a, b) = range else { return nil }
        var out: [String] = []
        for l in a.line...b.line {
            let t = text(l)
            if select == .lines {
                out.append(t)
                continue
            }
            let from = l == a.line ? a.col : 0
            let to = l == b.line ? b.col + charWidth(at: b.col, on: l) : Int.max
            out.append(cut(t, from: from, to: to))
        }
        return out.map { $0.replacingOccurrences(of: "\\s+$", with: "", options: .regularExpression) }.joined(separator: "\n")
    }

    // MARK: keys

    public mutating func press(_ k: CopyKey) -> CopyEffect {
        if searching { return typeSearch(k) }
        switch k {
        case .left: moveCol(-1)
        case .right: moveCol(1)
        case .up: return moveLine(-1)
        case .down: return moveLine(1)
        case .pageUp: return moveLine(-max(1, page - 1))
        case .pageDown: return moveLine(max(1, page - 1))
        case .halfUp: return moveLine(-max(1, page / 2))
        case .halfDown: return moveLine(max(1, page / 2))
        case .top:
            if moreAbove {
                wantTop = true
                return loading ? .none : .loadAll
            }
            go(CopyPoint(line: start, col: 0))
        case .bottom: go(CopyPoint(line: lastLine, col: 0))
        case .lineStart: go(CopyPoint(line: cursor.line, col: 0))
        case .lineEnd: go(CopyPoint(line: cursor.line, col: lastCol(cursor.line)))
        case .wordNext: return wordNext()
        case .wordBack: return wordBack()
        case .selectChars: toggle(.chars)
        case .selectLines: toggle(.lines)
        case .copy:
            if let t = selectedText { return .copy(t, lines: selectedLines) }
            // Nothing selected: the cursor's line, as V y would.
            return .copy(text(cursor.line).replacingOccurrences(of: "\\s+$", with: "", options: .regularExpression), lines: 1)
        case .leave:
            if !query.isEmpty, !matches.isEmpty {
                // The first esc puts the marks away; the next one leaves.
                clearSearch()
                return .none
            }
            if select != .none {
                select = .none
                anchor = nil
                return .none
            }
            return .leave
        case .search, .searchBack:
            searching = true
            backward = k == .searchBack
            query = ""
            matches = []
            current = nil
            searchFrom = cursor
            return moreAbove && !loading ? .loadAll : .none
        case .next: step(backward ? -1 : 1)
        case .previous: step(backward ? 1 : -1)
        case .text, .backspace, .enter: break
        }
        return .none
    }

    private mutating func typeSearch(_ k: CopyKey) -> CopyEffect {
        switch k {
        case .text(let c):
            query += c
            findAll(from: searchFrom)
        case .backspace:
            if query.isEmpty { searching = false } else {
                query.removeLast()
                findAll(from: searchFrom)
            }
        case .enter:
            searching = false
            // ↩ selects the match, as a drag over it would.
            if let i = current {
                let m = matches[i]
                anchor = CopyPoint(line: m.line, col: m.col)
                select = .chars
                go(CopyPoint(line: m.line, col: m.col + max(0, m.width - 1)))
            }
        case .leave:
            clearSearch()
        case .halfUp, .halfDown, .pageUp, .pageDown, .up, .down:
            searching = false
            return press(k)
        default: break
        }
        return .none
    }

    private mutating func clearSearch() {
        searching = false
        query = ""
        matches = []
        current = nil
    }

    private mutating func toggle(_ s: CopySelect) {
        if select == s {
            select = .none
            anchor = nil
        } else {
            if select == .none { anchor = cursor }
            select = s
        }
    }

    // MARK: earlier parts

    /// Lines read before the first one here: put in front, the cursor and
    /// the selection staying on the lines they were on (lines are numbered
    /// from the oldest, so nothing here is renumbered). Only lines before
    /// the first one here are taken: a part that overlaps — the history
    /// moved on between the reads — gives the rest. A part with nothing
    /// before says there is nothing more to read.
    public mutating func merge(earlier r: PaneReadResult) -> CopyEffect {
        loading = false
        let ls = r.lines ?? []
        let keep = max(0, min(ls.count, start - (r.start ?? 0)))
        if keep == 0 {
            exhausted = true
        } else {
            lines = Array(ls.prefix(keep)) + lines
            start -= keep
        }
        if !query.isEmpty { findAll(from: searchFrom, keepCurrent: true) }
        if moreAbove, wantTop || searching || !query.isEmpty { return .loadAll }
        if wantTop {
            wantTop = false
            go(CopyPoint(line: start, col: 0))
        }
        return .none
    }

    /// A read of an earlier part failed: no more is asked for.
    public mutating func noEarlier() {
        loading = false
        exhausted = true
        if wantTop {
            wantTop = false
            go(CopyPoint(line: start, col: 0))
        }
    }

    // MARK: moving

    private mutating func go(_ p: CopyPoint) {
        let line = min(max(p.line, start), lastLine)
        cursor = CopyPoint(line: line, col: snap(p.col, on: line))
        wantCol = cursor.col
    }

    private mutating func moveCol(_ by: Int) {
        let starts = charStarts(cursor.line)
        guard !starts.isEmpty else { return }
        let i = starts.lastIndex { $0 <= cursor.col } ?? 0
        let j = min(max(i + by, 0), starts.count - 1)
        cursor.col = starts[j]
        wantCol = cursor.col
    }

    private mutating func moveLine(_ by: Int) -> CopyEffect {
        let target = cursor.line + by
        let line = min(max(target, start), lastLine)
        cursor = CopyPoint(line: line, col: snap(wantCol, on: line))
        // At the top of what is read, with more before it: the next part.
        if by < 0, line == start, moreAbove, !loading { return .loadEarlier }
        return .none
    }

    private mutating func wordNext() -> CopyEffect {
        var p = cursor
        var chars = charsOf(p.line)
        var i = chars.lastIndex { $0.col <= p.col } ?? -1
        let cls = i >= 0 ? kind(chars[i].ch) : 0
        // Past the rest of this word, then past blanks, to a new line if need be.
        i += 1
        if cls != 0 { while i < chars.count, kind(chars[i].ch) == cls { i += 1 } }
        while true {
            while i < chars.count, kind(chars[i].ch) == 0 { i += 1 }
            if i < chars.count { break }
            guard p.line < lastLine else {
                go(CopyPoint(line: p.line, col: lastCol(p.line)))
                return .none
            }
            p.line += 1
            chars = charsOf(p.line)
            i = 0
        }
        go(CopyPoint(line: p.line, col: chars[i].col))
        return .none
    }

    private mutating func wordBack() -> CopyEffect {
        var line = cursor.line
        var chars = charsOf(line)
        // From the character before the cursor's: back over blanks, a line
        // up if need be, then to the start of the word there.
        var i = chars.lastIndex { $0.col < cursor.col } ?? -1
        while true {
            while i >= 0, kind(chars[i].ch) == 0 { i -= 1 }
            if i >= 0 { break }
            guard line > start else {
                go(CopyPoint(line: line, col: 0))
                return moreAbove && !loading ? .loadEarlier : .none
            }
            line -= 1
            chars = charsOf(line)
            i = chars.count - 1
        }
        let cls = kind(chars[i].ch)
        while i > 0, kind(chars[i - 1].ch) == cls { i -= 1 }
        go(CopyPoint(line: line, col: chars[i].col))
        return .none
    }

    /// 0 blank, 1 a word's letters, 2 punctuation — vim's word classes.
    private func kind(_ c: Character) -> Int {
        if c.isWhitespace { return 0 }
        if c.isLetter || c.isNumber || c == "_" { return 1 }
        return 2
    }

    // MARK: search

    private mutating func step(_ by: Int) {
        guard !matches.isEmpty else { return }
        let i = ((current ?? 0) + by + matches.count) % matches.count // round at either end
        current = i
        go(CopyPoint(line: matches[i].line, col: matches[i].col))
    }

    /// Every match in what is read; current the first from `from` in the
    /// search's direction, going round. A query without capitals matches
    /// either case, as pane.search's.
    private mutating func findAll(from: CopyPoint, keepCurrent: Bool = false) {
        let was = current.map { matches[$0] }
        matches = []
        current = nil
        guard !query.isEmpty else { return }
        let fold = query == query.lowercased()
        let q = Array(fold ? query.lowercased() : query)
        for (i, l) in lines.enumerated() {
            let cs = charsOf(start + i)
            let hay = cs.map { fold ? Character($0.ch.lowercased()) : $0.ch }
            guard hay.count >= q.count else { continue }
            var j = 0
            while j + q.count <= hay.count {
                if Array(hay[j..<(j + q.count)]) == q {
                    let end = j + q.count < cs.count ? cs[j + q.count].col : cellWidth(of: l)
                    matches.append(CopyMatch(line: start + i, col: cs[j].col, width: end - cs[j].col))
                    j += q.count
                } else { j += 1 }
            }
        }
        guard !matches.isEmpty else { return }
        if keepCurrent, let w = was, let i = matches.firstIndex(of: w) {
            current = i
            return
        }
        let at = CopyPoint(line: from.line, col: from.col)
        if backward {
            current = matches.lastIndex { CopyPoint(line: $0.line, col: $0.col) < at } ?? matches.count - 1
        } else {
            current = matches.firstIndex { CopyPoint(line: $0.line, col: $0.col) > at } ?? 0
        }
        if let i = current { go(CopyPoint(line: matches[i].line, col: matches[i].col)) }
    }

    // MARK: cells

    /// A line's characters and the cell each starts at.
    private func charsOf(_ line: Int) -> [(ch: Character, col: Int)] {
        var out: [(Character, Int)] = []
        var col = 0
        for ch in text(line) {
            out.append((ch, col))
            col += cellWidth(ch)
        }
        return out
    }

    private func charStarts(_ line: Int) -> [Int] { charsOf(line).map(\.col) }

    /// The cell of the line's last character, 0 on an empty line.
    private func lastCol(_ line: Int) -> Int { charStarts(line).last ?? 0 }

    /// col moved onto the start of a character, and no further than the
    /// line's last one.
    private func snap(_ col: Int, on line: Int) -> Int {
        min(startOfChar(col, on: line), lastCol(line))
    }

    private func startOfChar(_ col: Int, on line: Int) -> Int {
        charStarts(line).last { $0 <= col } ?? 0
    }

    private func charWidth(at col: Int, on line: Int) -> Int {
        charsOf(line).first { $0.col == col }.map { cellWidth($0.ch) } ?? 1
    }

    /// The characters of t between cells from and to.
    private func cut(_ t: String, from: Int, to: Int) -> String {
        var out = ""
        var col = 0
        for ch in t {
            if col >= to { break }
            if col >= from { out.append(ch) }
            col += cellWidth(ch)
        }
        return out
    }
}

/// How many cells a character takes in a terminal: two for East Asian
/// wide characters and emoji, one for the rest.
public func cellWidth(_ ch: Character) -> Int {
    guard let s = ch.unicodeScalars.first else { return 1 }
    if s.properties.isEmojiPresentation || ch.unicodeScalars.contains(where: { $0.value == 0xFE0F }) { return 2 }
    switch s.value {
    case 0x1100...0x115F, 0x2E80...0x303E, 0x3041...0x33FF, 0x3400...0x4DBF, 0x4E00...0x9FFF,
         0xA000...0xA4CF, 0xAC00...0xD7A3, 0xF900...0xFAFF, 0xFE30...0xFE4F, 0xFF00...0xFF60,
         0xFFE0...0xFFE6, 0x20000...0x3FFFD:
        return 2
    default:
        return 1
    }
}

public func cellWidth(of s: String) -> Int { s.reduce(0) { $0 + cellWidth($1) } }

/// What a copy says, as the mock's toast: "✓ Copied 7 lines · plain text".
public func copiedToast(lines: Int, chars: Int) -> String {
    if chars == 0 { return "Nothing to copy" }
    return "✓ Copied \(lines) line\(lines == 1 ? "" : "s") · plain text"
}

/// Whether a pane's screen read now differs from the one copy mode began
/// with: the program printed, or the pane was resized.
public func copyScreenChanged(was: [String], now: [String]) -> Bool { was != now }

/// The note over copy mode's text: the older server's, else what the
/// snapshot leaves out.
public func copyModeNote(_ m: CopyMode, machine: String) -> String? {
    if !m.wholeHistory { return "this machine's conch is older — upgrade it for the whole history" }
    if m.newOutput { return "snapshot · new output below" }
    return nil
}
