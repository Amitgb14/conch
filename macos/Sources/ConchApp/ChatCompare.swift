import AppKit
import ConchKit
import SwiftUI

/// Two chats' answers to one question side by side (board 13): each its
/// branch, how it went, its answer, the files it changed with their diffs
/// — marked where both changed the same file — and Keep under each.
struct ChatCompareSheet: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    /// This chat, on the left; the other, on the right.
    let left: String
    let right: String
    let race: ChatRace
    let close: () -> Void

    enum Focus: String { case answers, changes }
    @State private var focus = Focus.answers
    @State private var files: [String: [FileChange]] = [:]
    @State private var diffs: [String: String] = [:] // "pane#path"

    var body: some View {
        let _ = look
        VStack(spacing: 0) {
            HStack(spacing: 12) {
                Image(systemName: "arrow.triangle.branch").foregroundStyle(Theme.accent)
                Text("Compare the answers").font(.chat(size: 14, weight: .semibold)).foregroundStyle(Theme.text)
                if let q = race.question {
                    Text("“\(q)”").font(.chat(size: 13)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.tail)
                }
                Spacer(minLength: 8)
                Picker("", selection: $focus) {
                    Text("Answers").tag(Focus.answers)
                    Text("Changes").tag(Focus.changes)
                }
                .pickerStyle(.segmented).labelsHidden().fixedSize()
                Button("Close") { close() }.keyboardShortcut(.cancelAction)
            }
            .padding(.horizontal, 18).padding(.vertical, 12)
            Divider()
            let pairs = chatRaceFiles(left: files[left] ?? [], right: files[right] ?? [])
            HStack(alignment: .top, spacing: 0) {
                column(left, pairs: pairs, side: .left)
                Divider()
                column(right, pairs: pairs, side: .right)
            }
        }
        .frame(minWidth: 1000, idealWidth: 1320, minHeight: 620, idealHeight: 860)
        .background(Theme.window)
        .noFocusRings()
        .task { load(left); load(right) }
    }

    func chat(_ k: String) -> AgentChatSession { store.agentChat(for: k) }
    func turn(_ k: String) -> Int? { chatRaceTurn(chat(k).t.list, question: race.question, asked: race.turn) }

    @ViewBuilder
    func column(_ k: String, pairs: [ChatRaceFile], side: ChatRaceFile.Who) -> some View {
        let model = chat(k)
        let agent = store.pane(k)?.agent?.name ?? model.state.agent ?? ""
        let t = turn(k)
        let s = t.map { chatRaceSummary(model.t.list, turn: $0, working: model.state.state == "working") }
        let mine = pairs.filter { $0.who == .both || $0.who == side }
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Mark(agent: agent).frame(width: 16)
                Text(store.agentTitle(agent)).font(.chat(size: 14, weight: .semibold)).foregroundStyle(Theme.text)
                if let b = store.pane(k)?.branch {
                    Text(b).font(.chat(size: 11, design: .monospaced)).foregroundStyle(Theme.muted)
                        .padding(.horizontal, 6).padding(.vertical, 2).background(RoundedRectangle(cornerRadius: 4).fill(Theme.raise))
                }
                Spacer()
                stateLabel(s?.state ?? .waiting)
            }
            if let s {
                stats(s, files: mine.compactMap { side == .left ? $0.left : $0.right })
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    if let s, !s.answer.isEmpty {
                        Text((try? AttributedString(markdown: s.answer, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))) ?? AttributedString(s.answer))
                            .font(.chat(size: 13.5)).foregroundStyle(Theme.text).textSelection(.enabled)
                            .lineLimit(focus == .changes ? 3 : nil)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(12)
                            .background(RoundedRectangle(cornerRadius: 9).fill(Theme.raise.opacity(0.6)))
                            .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
                    } else if let e = s?.error {
                        Text(e).font(.chat(size: 13)).foregroundStyle(Theme.err)
                    } else {
                        Text(t == nil ? "It has not taken the question yet" : "No answer yet").font(.chat(size: 13)).foregroundStyle(Theme.muted)
                    }
                    if !mine.isEmpty {
                        Text("FILES IT CHANGED").font(.chat(size: 11, weight: .semibold)).foregroundStyle(Theme.muted).padding(.top, 4)
                        ForEach(mine, id: \.path) { f in fileCard(k, f, side: side) }
                    } else if t != nil, files[k] != nil {
                        Text("It changed no files").font(.chat(size: 12)).foregroundStyle(Theme.muted)
                    }
                }
            }
            HStack {
                Spacer()
                Button("Keep \(store.agentTitle(agent))'s") { store.keepRace(k); if store.race(k) == nil { close() } }
                    .buttonStyle(.borderedProminent)
                    .help("Keep this chat on its branch; the other closes, its branch kept")
                Spacer()
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }

    func stateLabel(_ s: ChatRaceSummary.State) -> some View {
        let (text, color): (String, Color) = {
            switch s {
            case .done: return ("✓ done", Theme.ok)
            case .working: return ("◌ working", Theme.accent)
            case .failed: return ("failed", Theme.err)
            case .stopped: return ("stopped", Theme.warn)
            case .waiting: return ("waiting", Theme.muted)
            }
        }()
        return Text(text).font(.chat(size: 12)).foregroundStyle(color)
    }

    func stats(_ s: ChatRaceSummary, files: [FileChange]) -> some View {
        let added = files.reduce(0) { $0 + $1.added }, deleted = files.reduce(0) { $0 + $1.deleted }
        return HStack(spacing: 14) {
            if let ms = s.durationMs { stat(chatDuration(Double(ms) / 1000), "") }
            stat("\(s.reads)", s.reads == 1 ? "file read" : "files read")
            stat("\(s.commands)", s.commands == 1 ? "command" : "commands")
            HStack(spacing: 4) {
                stat("\(files.count)", files.count == 1 ? "file changed" : "files changed")
                if !files.isEmpty {
                    Text("+\(added)").foregroundStyle(Theme.ok)
                    Text("−\(deleted)").foregroundStyle(Theme.err)
                }
            }
            .font(.chat(size: 12))
            if let c = s.context, c > 0 { stat("\(Int((c * 100).rounded()))%", "of context") }
        }
    }

    func stat(_ n: String, _ what: String) -> some View {
        HStack(spacing: 3) {
            Text(n).font(.chat(size: 12, weight: .medium)).foregroundStyle(Theme.text)
            if !what.isEmpty { Text(what).font(.chat(size: 12)).foregroundStyle(Theme.muted) }
        }
    }

    @ViewBuilder
    func fileCard(_ k: String, _ f: ChatRaceFile, side: ChatRaceFile.Who) -> some View {
        let mine = side == .left ? f.left : f.right
        let other = side == .left ? right : left
        let d = diffs[k + "#" + f.path]
        let od = diffs[other + "#" + f.path]
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Text(f.path).font(.chat(size: 12, design: .monospaced)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
                if f.who == .both {
                    if let d, let od {
                        Text(chatRaceSame(left: d, right: od) ? "● both changed it, the same way" : "● both changed it, differently")
                            .font(.chat(size: 11.5)).foregroundStyle(chatRaceSame(left: d, right: od) ? Theme.ok : Theme.warn)
                    } else {
                        Text("● both changed it").font(.chat(size: 11.5)).foregroundStyle(Theme.warn)
                    }
                } else {
                    Text("only this one changed it").font(.chat(size: 11.5)).foregroundStyle(Theme.muted)
                }
                Spacer(minLength: 6)
                if let m = mine {
                    Text("+\(m.added)").font(.chat(size: 11.5)).foregroundStyle(Theme.ok)
                    Text("−\(m.deleted)").font(.chat(size: 11.5)).foregroundStyle(Theme.err)
                }
            }
            .padding(.horizontal, 12).padding(.vertical, 8)
            if focus == .changes, let d {
                Divider()
                ForEach(parseDiff(d).filter { $0.kind != .meta }.prefix(400)) { l in
                    Text(l.text.isEmpty ? " " : l.text).font(.chat(size: 11.5, design: .monospaced))
                        .foregroundStyle(l.kind == .added ? Theme.ok : l.kind == .removed ? Theme.err : l.kind == .hunk ? Theme.muted : Theme.text2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 10).padding(.vertical, 0.5)
                        .background(l.kind == .added ? Theme.ok.opacity(0.10) : l.kind == .removed ? Theme.err.opacity(0.10) : .clear)
                }
            }
        }
        .background(RoundedRectangle(cornerRadius: 9).fill(Theme.raise.opacity(0.4)))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
    }

    /// One side's turn: its files, then each file's diff.
    func load(_ k: String) {
        let model = chat(k)
        if model.t.list.isEmpty { model.subscribe() }
        let (m, id) = unkey(k)
        guard let c = store.connection(m) else { return }
        struct P: Encodable { var id: String; var turn: Int; var file: String? }
        Task {
            // The other chat's turn may not be known until its items are in.
            var t = turn(k)
            for _ in 0..<20 where t == nil {
                try? await Task.sleep(nanoseconds: 250_000_000)
                t = turn(k)
            }
            guard let t else { files[k] = []; return }
            guard let r = try? await c.chatCall("chat.changes", P(id: id, turn: t), as: ChatChangesResult.self) else { files[k] = []; return }
            files[k] = r.files ?? []
            for f in r.files ?? [] {
                if let d = try? await c.chatCall("chat.changes", P(id: id, turn: t, file: f.path), as: ChatChangesResult.self) {
                    diffs[k + "#" + f.path] = d.diff ?? ""
                }
            }
        }
    }
}
