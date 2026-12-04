import AppKit
import ConchKit
import SwiftUI

// Copy mode's view: the snapshot of a pane's history and screen drawn over
// its terminal in the terminal's font and colours, the cursor a block, the
// selection and search matches marked; the search bar bottom left. The
// keys are taken by the Store (watchCopyKeys); this only draws.

struct CopyModeView: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    let mode: CopyMode
    /// The pane's terminal, whose cells copy mode's text keeps to.
    var terminal: PaneTerminal?

    var body: some View {
        let _ = look
        let metrics = terminal?.cellMetrics
        let font = fitted(PaneTerminal.font(store.appLook.fontSize), to: metrics)
        let cell = metrics.map { CGSize(width: $0.cellWidth, height: $0.cellHeight) } ?? cellSize(font)
        let padY = metrics?.padY ?? 6
        let scale = terminal?.view.window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2
        GeometryReader { geo in
            // Where Ghostty put its first cell: the padding balanced round
            // the grid, so the text lies on the letters it copies.
            let origin = metrics?.gridOrigin(inBox: geo.size.width, height: geo.size.height, scale: scale) ?? (x: 8, y: 6)
            // The search bar covers the last lines: the cursor stays above it.
            let bar = mode.searching || !mode.query.isEmpty ? 2 : 0
            // As many rows as Ghostty's grid has, in the space inside the inset.
            let inset = TerminalInset.pane
            let grid = Int((geo.size.height - inset.top - inset.bottom - 2 * padY) / cell.height)
            let rows = max(1, grid - bar)
            let shown = mode.shown(rows: rows)
            VStack(alignment: .leading, spacing: 0) {
                if let r = shown {
                    ForEach(Array(r), id: \.self) { line in
                        row(line, font: font, cell: cell)
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(.leading, origin.x).padding(.top, origin.y)
            .frame(width: geo.size.width, height: geo.size.height, alignment: .topLeading)
            .background(Color(nsColor: Theme.terminal))
            .overlay(alignment: .topTrailing) {
                if let note = copyModeNote(mode, machine: unkey(mode.pane).machine) {
                    Text(note).font(.ui(size: 11)).foregroundStyle(mode.wholeHistory ? Theme.text2 : Theme.warn)
                        .padding(.horizontal, 8).padding(.vertical, 3)
                        .background(RoundedRectangle(cornerRadius: 6).fill(Theme.paneHeader))
                        .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.line))
                        .padding(8)
                }
            }
            .overlay(alignment: .bottomLeading) {
                if mode.searching || !mode.query.isEmpty { CopySearchBar(mode: mode).padding(14) }
            }
            .onAppear { fit(rows) }
            .onChange(of: rows) { _, n in fit(n) }
            .onChange(of: mode.cursor) { _, _ in fit(rows) }
            .onChange(of: mode.start) { _, _ in fit(rows) }
        }
        .clipped()
    }

    private func fit(_ rows: Int) {
        guard var m = store.copyMode, m.pane == mode.pane else { return }
        let before = m.top
        m.fit(rows: rows)
        if m.top != before || m.page != mode.page { store.copyMode = m }
    }

    /// One line: its text with the selection, the matches and the cursor
    /// marked; the line above the first read says how much more there is.
    @ViewBuilder private func row(_ line: Int, font: NSFont, cell: CGSize) -> some View {
        ZStack(alignment: .topLeading) {
            Text(attributed(line, font: font))
                .lineLimit(1).fixedSize()
            // The current match outlined, as the mock's.
            if let i = mode.current, mode.matches.indices.contains(i), mode.matches[i].line == line {
                let m = mode.matches[i]
                RoundedRectangle(cornerRadius: 2).stroke(Theme.text, lineWidth: 1.5)
                    .frame(width: CGFloat(m.width) * cell.width + 2, height: cell.height)
                    .offset(x: CGFloat(m.col) * cell.width - 1)
            }
        }
        .frame(maxWidth: .infinity, minHeight: cell.height, maxHeight: cell.height, alignment: .leading)
        .background(alignment: .leading) {
            // A selection that goes on to the next line runs to the edge.
            if let s = mode.selected(on: line), s.to == nil {
                Theme.accentDeep.padding(.leading, CGFloat(s.from) * cell.width)
            }
        }
        .overlay(alignment: .leading) {
            if line == mode.start, mode.moreAbove || mode.loading, mode.start > 0 {
                // Over the first line read: what is still to come.
                Text(mode.loading ? "  … reading \(mode.start) lines above" : "  … \(mode.start) lines above")
                    .font(Font(font)).foregroundStyle(Theme.muted)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color(nsColor: Theme.terminal))
                    .opacity(mode.cursor.line == line ? 0 : 1)
            }
        }
    }

    private func attributed(_ line: Int, font: NSFont) -> AttributedString {
        let text = mode.text(line)
        let sel = mode.selected(on: line)
        let marks = mode.matches.filter { $0.line == line }
        var out = AttributedString()
        var col = 0
        var chars = Array(text)
        // The cursor past the end of the line, or on an empty one: a blank
        // to draw it on, and a selection that runs to the edge shows.
        let width = cellWidth(of: text)
        if mode.cursor.line == line, mode.cursor.col >= width { chars += Array(repeating: " ", count: mode.cursor.col - width + 1) }
        for ch in chars {
            var a = AttributedString(String(ch))
            a.font = Font(font)
            a.foregroundColor = Color(nsColor: Theme.fg)
            let w = cellWidth(ch)
            // The selection over a match: ↩ selects the match it is on.
            if let s = sel, col >= s.from, s.to.map({ col < $0 }) ?? true {
                a.backgroundColor = Theme.accentDeep
                a.foregroundColor = Theme.selectedText
            } else if let m = marks.first(where: { col >= $0.col && col < $0.col + $0.width }) {
                let isCurrent = mode.current.map { mode.matches[$0] == m } ?? false
                a.backgroundColor = isCurrent ? Theme.warn : Theme.warn.opacity(0.75)
                a.foregroundColor = Theme.onWarn
            }
            if mode.cursor.line == line, mode.cursor.col == col {
                a.backgroundColor = Theme.text
                a.foregroundColor = Color(nsColor: Theme.terminal)
            }
            out += a
            col += w
        }
        if out.characters.isEmpty {
            var a = AttributedString(" ")
            a.font = Font(font)
            out = a
        }
        return out
    }

    private func cellSize(_ f: NSFont) -> CGSize {
        let w = ("M" as NSString).size(withAttributes: [.font: f]).width
        return CGSize(width: w, height: ceil(f.ascender - f.descender + f.leading))
    }

    /// The font at the size whose advance is the terminal's cell, so the
    /// text sits on its grid: Ghostty's cell is not quite the font's.
    private func fitted(_ f: NSFont, to m: CellMetrics?) -> NSFont {
        guard let m, m.cellWidth > 0 else { return f }
        let w = ("M" as NSString).size(withAttributes: [.font: f]).width
        guard w > 0 else { return f }
        return NSFont(descriptor: f.fontDescriptor, size: f.pointSize * m.cellWidth / w) ?? f
    }
}

/// The search bar at the bottom left: the query being typed, how many it
/// found and which, and the keys.
struct CopySearchBar: View {
    @Environment(\.conchTheme) private var look
    let mode: CopyMode

    var body: some View {
        let _ = look
        HStack(spacing: 8) {
            Text(mode.backward ? "?" : "/").font(.system(size: 12, weight: .semibold, design: .monospaced)).foregroundStyle(Theme.accent)
            HStack(spacing: 0) {
                Text(mode.query).font(.system(size: 12.5, design: .monospaced)).foregroundStyle(Theme.text)
                if mode.searching { Rectangle().fill(Theme.text).frame(width: 1, height: 14) }
            }
            Spacer(minLength: 12)
            Text(mode.matchNote).font(.ui(size: 12.5)).foregroundStyle(mode.matches.isEmpty && !mode.query.isEmpty ? Theme.err : Theme.text2)
            Keycap("n")
            Keycap("N")
            Text(mode.searching ? "↩ select match" : "esc clear").font(.ui(size: 12)).foregroundStyle(Theme.muted)
        }
        .padding(.horizontal, 10).padding(.vertical, 6)
        .frame(width: 520)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.paneHeader))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.accent))
        .shadow(color: .black.opacity(0.35), radius: 12, y: 6)
    }
}

/// "✓ Copied 7 lines · plain text", at the top of the pane for a moment.
struct CopyToast: View {
    @Environment(\.conchTheme) private var look
    let text: String

    var body: some View {
        let _ = look
        Text(text).font(.ui(size: 12.5)).foregroundStyle(Theme.ok)
            .padding(.horizontal, 14).padding(.vertical, 7)
            .background(Capsule().fill(Theme.paneHeader))
            .overlay(Capsule().stroke(Theme.ok.opacity(0.6)))
            .shadow(color: .black.opacity(0.35), radius: 12, y: 6)
    }
}

/// The pane header's COPY badge.
struct CopyBadge: View {
    @Environment(\.conchTheme) private var look

    var body: some View {
        let _ = look
        Text("COPY").font(.ui(size: 10.5, weight: .bold)).tracking(0.6)
            .foregroundStyle(Theme.window)
            .padding(.horizontal, 7).padding(.vertical, 1)
            .background(RoundedRectangle(cornerRadius: 4).fill(Theme.accent))
    }
}
