import AppKit
import ConchKit
import Quartz
import SwiftUI

// Files a reply names that developers look at: tables (CSV, TSV),
// spreadsheets and documents (Quick Look), JSON, SQLite. Read from this
// Mac's disk, capped, and never written to.

/// The first part of a file, at most max bytes.
func chatRead(_ path: String, max: Int) -> Data? {
    guard let h = FileHandle(forReadingAtPath: path) else { return nil }
    defer { try? h.close() }
    return try? h.read(upToCount: max)
}

/// A file's name, size and the ways out of the chat for it.
struct ChatFileBar: View {
    @Environment(\.conchTheme) private var look
    let path: String
    var detail = ""
    var larger: (() -> Void)?

    var body: some View {
        let _ = look
        HStack(spacing: 12) {
            Text((path as NSString).lastPathComponent).font(.ui(size: 12.5)).foregroundStyle(Theme.text).lineLimit(1)
            if !detail.isEmpty { Text(detail).font(.ui(size: 11.5).monospacedDigit()).foregroundStyle(Theme.muted) }
            Spacer(minLength: 6)
            if let larger { Button("Larger") { larger() }.buttonStyle(.link).font(.ui(size: 12)) }
            Button("Open") { NSWorkspace.shared.open(URL(fileURLWithPath: path)) }.buttonStyle(.link).font(.ui(size: 12))
                .help("Open it in its app")
            Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)]) }
                .buttonStyle(.link).font(.ui(size: 12))
        }
    }
}

/// Rows and columns, the header sticky, a column sorted by a click on it.
struct ChatGrid: View {
    @Environment(\.conchTheme) private var look
    let rows: [[String]]
    var filter = ""
    @State private var sortColumn: Int?
    @State private var sortUp = true

    func shown() -> [[String]] {
        var r = rows
        if let c = sortColumn { r = chatSortRows(r, column: c, ascending: sortUp) }
        guard !filter.isEmpty, let head = r.first else { return r }
        let body = r.dropFirst().filter { row in row.contains { $0.localizedCaseInsensitiveContains(filter) } }
        return [head] + body
    }

    /// The height that shows n rows, the header among them, up to 260.
    static func height(rows n: Int) -> CGFloat { min(260, CGFloat(max(n - 1, 1)) * 21 + 32) }

    /// A column's width from its widest text in the first rows.
    static func widths(_ rows: [[String]]) -> [CGFloat] {
        let n = rows.first?.count ?? 0
        var out: [CGFloat] = []
        for c in 0..<n {
            var longest = 4
            for r in rows.prefix(60) where c < r.count { longest = max(longest, r[c].count) }
            let w = CGFloat(longest) * 7.4 + 18
            out.append(min(320, max(60, w)))
        }
        return out
    }

    var body: some View {
        let _ = look
        let all = shown()
        let head = all.first ?? []
        let widths = Self.widths(all)
        return GeometryReader { geo in ScrollView([.horizontal, .vertical]) {
            LazyVStack(alignment: .leading, spacing: 0, pinnedViews: [.sectionHeaders]) {
                Section {
                    ForEach(Array(all.dropFirst().enumerated()), id: \.offset) { i, r in
                        GridRowView(row: r, widths: widths, striped: i % 2 == 1)
                    }
                } header: {
                    header(head, widths)
                }
            }
            // At the left, however narrow: a scroll view centres what is smaller.
            .frame(minWidth: geo.size.width, minHeight: geo.size.height, alignment: .topLeading)
        } }
    }

    func header(_ head: [String], _ widths: [CGFloat]) -> some View {
        HStack(spacing: 0) {
            ForEach(0..<head.count, id: \.self) { c in
                Button {
                    if sortColumn == c { sortUp.toggle() } else { sortColumn = c; sortUp = true }
                } label: {
                    HStack(spacing: 3) {
                        Text(head[c]).font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                        if sortColumn == c { Image(systemName: sortUp ? "chevron.up" : "chevron.down").font(.system(size: 8, weight: .bold)) }
                    }
                    .frame(width: widths[c], alignment: .leading)
                    .padding(.horizontal, 6).padding(.vertical, 5)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).help("Sort by \(head[c])")
            }
        }
        .background(Theme.window)
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
    }
}

struct GridRowView: View {
    @Environment(\.conchTheme) private var look
    let row: [String]
    let widths: [CGFloat]
    let striped: Bool

    var body: some View {
        let _ = look
        HStack(spacing: 0) {
            ForEach(0..<widths.count, id: \.self) { c in
                let v = c < row.count ? row[c] : ""
                Text(v).font(.ui(size: 12, design: .monospaced)).foregroundStyle(Theme.text)
                    .lineLimit(1).truncationMode(.tail).textSelection(.enabled)
                    .frame(width: widths[c], alignment: Double(v) != nil ? .trailing : .leading)
                    .padding(.horizontal, 6).padding(.vertical, 3)
            }
        }
        .background(striped ? Theme.raise.opacity(0.6) : Color.clear)
    }
}

/// A CSV or TSV file as a table: its first rows here, all of them larger,
/// with a filter.
struct ChatTableView: View {
    @Environment(\.conchTheme) private var look
    let path: String
    @State private var rows: [[String]] = []
    @State private var cut = false
    @State private var large = false
    @State private var filter = ""

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            ChatFileBar(path: path, detail: rows.isEmpty ? "" : "\(rows.count - 1)\(cut ? "+" : "") rows × \(rows.first?.count ?? 0) columns") { large = true }
            ChatGrid(rows: Array(rows.prefix(51)))
                .frame(maxWidth: 680).frame(height: ChatGrid.height(rows: min(rows.count, 51)))
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.window))
                .clipShape(RoundedRectangle(cornerRadius: 8))
                .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
        }
        .onAppear(perform: load)
        .sheet(isPresented: $large) {
            VStack(spacing: 8) {
                HStack {
                    Text((path as NSString).lastPathComponent).font(.ui(size: 13)).foregroundStyle(Theme.text)
                    TextField("Filter rows", text: $filter).textFieldStyle(.roundedBorder).frame(width: 220)
                    Spacer()
                    Button("Open") { NSWorkspace.shared.open(URL(fileURLWithPath: path)) }
                    Button("Close") { large = false }.keyboardShortcut(.cancelAction)
                }
                ChatGrid(rows: rows, filter: filter)
            }
            .padding(12).frame(minWidth: 900, idealWidth: 1200, minHeight: 560, idealHeight: 800)
            .background(Theme.window).noFocusRings()
        }
    }

    func load() {
        guard rows.isEmpty, let d = chatRead(path, max: 8 << 20) else { return }
        cut = d.count >= 8 << 20
        let sep: Character = (path as NSString).pathExtension.lowercased() == "tsv" ? "\t" : ","
        rows = Array(chatCSV(String(decoding: d, as: UTF8.self), separator: sep).prefix(20001))
    }
}

/// A spreadsheet, document or slides as Quick Look draws them, run only
/// when asked.
struct ChatQuickLook: View {
    @Environment(\.conchTheme) private var look
    let path: String
    @State private var shown = false
    @State private var large = false

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            ChatFileBar(path: path, larger: shown ? { large = true } : nil)
            if shown {
                QuickLookBox(url: URL(fileURLWithPath: path)).frame(width: 640, height: 420)
                    .clipShape(RoundedRectangle(cornerRadius: 8))
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
            } else {
                Button { shown = true } label: {
                    HStack(spacing: 10) {
                        Image(nsImage: NSWorkspace.shared.icon(forFile: path)).resizable().frame(width: 32, height: 32)
                        Text("Show Here").font(.ui(size: 12.5)).foregroundStyle(Theme.accent)
                        Spacer(minLength: 0)
                    }
                    .padding(10).frame(maxWidth: 420)
                    .background(RoundedRectangle(cornerRadius: 9).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
                }
                .buttonStyle(.plain).help("Preview it in the chat, as Quick Look does")
            }
        }
        .onAppear { if ChatMediaPlayer.drivePlay.remove(path) != nil { shown = true } }
        .sheet(isPresented: $large) {
            VStack(spacing: 0) {
                HStack {
                    Text((path as NSString).lastPathComponent).font(.ui(size: 13)).foregroundStyle(Theme.text)
                    Spacer()
                    Button("Open") { NSWorkspace.shared.open(URL(fileURLWithPath: path)) }
                    Button("Close") { large = false }.keyboardShortcut(.cancelAction)
                }
                .padding(12)
                QuickLookBox(url: URL(fileURLWithPath: path))
            }
            .frame(minWidth: 900, idealWidth: 1200, minHeight: 600, idealHeight: 820)
            .background(Theme.window).noFocusRings()
        }
    }
}

struct QuickLookBox: NSViewRepresentable {
    let url: URL
    func makeNSView(context: Context) -> QLPreviewView {
        let v = QLPreviewView(frame: .zero, style: .normal)!
        v.autostarts = true
        v.previewItem = url as NSURL
        return v
    }
    func updateNSView(_ v: QLPreviewView, context: Context) {}
    static func dismantleNSView(_ v: QLPreviewView, coordinator: ()) { v.close() }
}

/// A JSON file as a tree, its top level open.
struct ChatJSONView: View {
    @Environment(\.conchTheme) private var look
    let path: String
    @State private var root: ChatJSONNode?
    @State private var failed = false
    @State private var large = false

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            ChatFileBar(path: path, detail: root?.summary ?? (failed ? "not JSON this can read" : "")) { large = true }
            if let root {
                ScrollView {
                    JSONRows(node: root, depth: 0, open: true).padding(8)
                }
                .frame(maxWidth: 680, maxHeight: 280, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise.opacity(0.5)))
                .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
            }
        }
        .onAppear {
            guard root == nil, let d = chatRead(path, max: 4 << 20) else { return }
            root = ChatJSONNode.parse(d)
            failed = root == nil
        }
        .sheet(isPresented: $large) {
            VStack(spacing: 8) {
                HStack {
                    Text((path as NSString).lastPathComponent).font(.ui(size: 13)).foregroundStyle(Theme.text)
                    Spacer()
                    Button("Close") { large = false }.keyboardShortcut(.cancelAction)
                }
                if let root { ScrollView([.vertical, .horizontal]) { JSONRows(node: root, depth: 0, open: true).padding(8) } }
            }
            .padding(12).frame(minWidth: 800, idealWidth: 1000, minHeight: 560, idealHeight: 780)
            .background(Theme.window).noFocusRings()
        }
    }
}

struct JSONRows: View {
    @Environment(\.conchTheme) private var look
    let node: ChatJSONNode
    let depth: Int
    @State var open: Bool

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 1) {
            HStack(spacing: 4) {
                if node.children.isEmpty {
                    Color.clear.frame(width: 10)
                } else {
                    Image(systemName: "chevron.right").font(.system(size: 8, weight: .bold)).foregroundStyle(Theme.muted)
                        .rotationEffect(.degrees(open ? 90 : 0)).frame(width: 10)
                }
                if !node.key.isEmpty {
                    Text(node.key + ":").font(.ui(size: 12, design: .monospaced)).foregroundStyle(Theme.accent)
                }
                Text(node.summary).font(.ui(size: 12, design: .monospaced))
                    .foregroundStyle(node.children.isEmpty ? Theme.text : Theme.muted).lineLimit(1).textSelection(.enabled)
            }
            .padding(.leading, CGFloat(depth) * 14)
            .contentShape(Rectangle())
            .onTapGesture { if !node.children.isEmpty { open.toggle() } }
            if open {
                ForEach(node.children.prefix(500)) { c in JSONRows(node: c, depth: depth + 1, open: false) }
                if node.children.count > 500 {
                    Text("… \(node.children.count - 500) more").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
                        .padding(.leading, CGFloat(depth + 1) * 14 + 14)
                }
            }
        }
    }
}

/// A SQLite database: its tables, and the first rows of the one chosen.
struct ChatDatabaseView: View {
    @Environment(\.conchTheme) private var look
    let path: String
    @State private var tables: [String] = []
    @State private var table = ""
    @State private var rows = ChatSQLite.Rows(columns: [], rows: [], total: 0)
    @State private var failed = false

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            ChatFileBar(path: path, detail: failed ? "not a database this can read" : "\(tables.count) tables")
            if !tables.isEmpty {
                HStack(spacing: 8) {
                    Picker("", selection: $table) { ForEach(tables, id: \.self) { Text($0).tag($0) } }
                        .labelsHidden().fixedSize()
                    Text("\(rows.total) row\(rows.total == 1 ? "" : "s")\(rows.total > rows.rows.count ? " · the first \(rows.rows.count)" : "")")
                        .font(.ui(size: 11.5).monospacedDigit()).foregroundStyle(Theme.muted)
                }
                ChatGrid(rows: [rows.columns] + rows.rows)
                    .frame(maxWidth: 680).frame(height: ChatGrid.height(rows: rows.rows.count + 1))
                    .background(RoundedRectangle(cornerRadius: 8).fill(Theme.window))
                    .clipShape(RoundedRectangle(cornerRadius: 8))
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
            }
        }
        .onAppear {
            guard tables.isEmpty, !failed else { return }
            guard let db = try? ChatSQLite(path: path) else { failed = true; return }
            tables = db.tables()
            table = tables.first ?? ""
        }
        .onChange(of: table) { t in
            rows = (try? ChatSQLite(path: path))?.rows(table: t, limit: 200) ?? ChatSQLite.Rows(columns: [], rows: [], total: 0)
        }
    }
}
