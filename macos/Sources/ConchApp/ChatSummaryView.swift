import ConchKit
import SwiftUI

/// The chat header's usage line, opening what the whole chat has taken
/// (chatSummary): its turns and how they ended, time worked, commands and
/// reads, the files it changed, its context, and — on an API key — cost.
struct ChatUsageButton: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    let pane: String
    let line: String
    @State private var open = false

    var body: some View {
        let _ = look
        Button { open.toggle() } label: {
            Text(line).font(.chat(size: 11, design: .monospaced)).foregroundStyle(Theme.muted).lineLimit(1)
        }
        .buttonStyle(.plain)
        .help("What this chat has taken")
        .popover(isPresented: $open, arrowEdge: .bottom) {
            ChatSummaryCard(store: store, pane: pane)
        }
    }
}

struct ChatSummaryCard: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    let pane: String

    var body: some View {
        let _ = look
        let s = chatSummary(store.agentChat(for: pane).t.list)
        VStack(alignment: .leading, spacing: 10) {
            Text("This chat").font(.chat(size: 13, weight: .semibold)).foregroundStyle(Theme.text)
            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 6) {
                row("Turns", "\(s.turns)" + ends(s))
                row("Worked", s.workedMs > 0 ? chatDuration(Double(s.workedMs) / 1000) : "—")
                row("Commands", "\(s.commands) run · \(s.reads) file\(s.reads == 1 ? "" : "s") read")
                row("Changed", s.files.isEmpty ? "no files" : "\(s.files.count) file\(s.files.count == 1 ? "" : "s") · +\(s.added) −\(s.removed)")
                if let c = s.context { row("Context", "\(Int((c * 100).rounded()))% full") }
                if let c = s.cost { row("Cost", usd(c)) }
            }
            if !s.files.isEmpty {
                Divider()
                VStack(alignment: .leading, spacing: 3) {
                    ForEach(s.files.prefix(8), id: \.self) { f in
                        Text(f).font(.chat(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2).lineLimit(1).truncationMode(.middle)
                    }
                    if s.files.count > 8 {
                        Text("and \(s.files.count - 8) more").font(.chat(size: 11.5)).foregroundStyle(Theme.muted)
                    }
                }
            }
        }
        .padding(14)
        .frame(width: 300, alignment: .leading)
        .background(Theme.window)
    }

    func ends(_ s: ChatSummary) -> String {
        var parts: [String] = []
        if s.failed > 0 { parts.append("\(s.failed) failed") }
        if s.stopped > 0 { parts.append("\(s.stopped) stopped") }
        return parts.isEmpty ? "" : " · " + parts.joined(separator: ", ")
    }

    func row(_ k: String, _ v: String) -> some View {
        GridRow {
            Text(k).font(.chat(size: 12)).foregroundStyle(Theme.muted)
            Text(v).font(.chat(size: 12)).foregroundStyle(Theme.text)
        }
    }
}
