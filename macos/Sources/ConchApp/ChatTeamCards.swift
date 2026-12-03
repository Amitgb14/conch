import AppKit
import ConchKit
import SwiftUI

// Board 19 of the Agent Chat canvas, drawn: an artifact the agent
// published as a card with its versions and where to open it, and a
// message it sent another agent through conch mail as a card with where
// that ask is and the answer inside; under the chat, a strip of the
// agents it has asked and what each is doing.

/// An artifact a turn published: a tile for its kind, its title, kind,
/// version and when, Open beside (the agent's Artifacts tab), In browser,
/// Copy link, and each version this turn published with its label.
struct ArtifactCard: View {
    @Environment(\.conchTheme) private var look
    let card: ChatArtifactCard
    /// The chat's pane, whose Artifacts tab Open beside uses.
    let pane: String
    @ObservedObject var store: Store

    var body: some View {
        let _ = look
        let known = store.artifactShelf.find(card.url)?.artifact
        let kind = (known?.kind ?? "").isEmpty ? (card.url.contains("Docs") ? "Doc" : "Page") : (known?.kind ?? "")
        let versions = max(known?.versions ?? 0, card.publishes.count)
        VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .top, spacing: 14) {
                RoundedRectangle(cornerRadius: 8).fill(Theme.raise)
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
                    .overlay(LucideIcon(kind.lowercased().contains("doc") ? "file-text" : "layout-panel-top", color: Theme.muted, size: 22))
                    .frame(width: 92, height: 68)
                VStack(alignment: .leading, spacing: 3) {
                    Text(known?.title ?? card.title ?? "Artifact").font(.chat(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(2)
                    Text(subline(kind: kind, versions: versions, updated: known?.updated ?? card.publishes.first?.at))
                        .font(.chatMeta(size: ChatType.meta)).foregroundStyle(Theme.muted).lineLimit(1)
                    HStack(spacing: 6) {
                        button("Open beside", primary: true) {
                            store.showArtifacts(pane: pane)?.openArtifact(card.url)
                        }
                        .help("In this agent's Artifacts tab, next to the chat; new versions show there as they are published")
                        button("In browser") { if let u = URL(string: card.url) { NSWorkspace.shared.open(u) } }
                        button("Copy link") { copyArtifactLink(card.url) }
                    }
                    .padding(.top, 7)
                }
                Spacer(minLength: 0)
            }
            .padding(12)
            ForEach(Array(card.publishes.enumerated()), id: \.offset) { i, p in
                Rectangle().fill(Theme.line).frame(height: 1)
                HStack(spacing: 8) {
                    Text("v\(versions - i)").font(.chatCode(size: 11.5)).foregroundStyle(Theme.muted)
                    Text(p.label).font(.chatMeta(size: 12.5)).foregroundStyle(Theme.text2).lineLimit(1)
                    Spacer(minLength: 6)
                    if let at = p.at { Text(clock(at)).font(.chatCode(size: 11.5)).foregroundStyle(Theme.muted) }
                }
                .padding(.horizontal, 12).padding(.vertical, 6)
            }
        }
        .background(RoundedRectangle(cornerRadius: 12).fill(Theme.window))
        .clipShape(RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
    }

    func subline(kind: String, versions: Int, updated: Date?) -> String {
        var parts = [kind.prefix(1).uppercased() + kind.dropFirst(), "v\(max(versions, 1))"]
        if let u = updated { parts.append("updated " + (Date().timeIntervalSince(u) < 60 ? "just now" : clock(u))) }
        return parts.joined(separator: " · ")
    }

    func clock(_ d: Date) -> String {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f.string(from: d)
    }

    func button(_ title: String, primary: Bool = false, _ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title).font(.chatMeta(size: 12.5, weight: .medium))
                .foregroundStyle(primary ? Theme.window : Theme.text)
                .padding(.horizontal, 11).padding(.vertical, 5)
                .background(RoundedRectangle(cornerRadius: 8).fill(primary ? Theme.text : Theme.window))
                .overlay(RoundedRectangle(cornerRadius: 8).stroke(primary ? Theme.text : Theme.line))
        }
        .buttonStyle(.plain)
    }
}

/// A message the agent sent another through conch mail: to whom and what,
/// where it is (answered, working, waiting), and the answer inside once
/// there is one, under the answering agent's mark.
struct MailCard: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let id: String
    let machine: String
    /// The chat's own agent: one written to of the same kind is told
    /// apart by its pane.
    let selfAgent: String?
    @ObservedObject var store: Store

    var body: some View {
        let _ = look
        let m = store.mailBook.get(machine, id)
        let to = m.flatMap { recipient($0) }
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 7) {
                LucideIcon("mail", color: Theme.muted, size: 12)
                Text("To").font(.chatMeta(size: 12.5)).foregroundStyle(Theme.muted)
                Text(to?.name ?? m?.to ?? "an agent").font(.chatMeta(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                if let m {
                    Text("· " + firstLine(m.text)).font(.chatMeta(size: 12.5)).foregroundStyle(Theme.text2).lineLimit(1).truncationMode(.tail)
                }
                Spacer(minLength: 6)
                if let m {
                    let tag = chatMailTag(m)
                    Text(tag.text).font(.chatMeta(size: 11.5, weight: .medium)).foregroundStyle(colour(tag.tone))
                        .padding(.horizontal, 7).padding(.vertical, 2)
                        .background(RoundedRectangle(cornerRadius: 6).fill(colour(tag.tone).opacity(0.1)))
                        .lineLimit(1)
                } else {
                    Text(id).font(.chatCode(size: 11.5)).foregroundStyle(Theme.muted)
                }
            }
            .padding(.horizontal, 12).padding(.vertical, 8)
            .background(Theme.raise)
            if let m, let r = m.replies?.last {
                Rectangle().fill(Theme.line).frame(height: 1)
                VStack(alignment: .leading, spacing: 5) {
                    HStack(spacing: 6) {
                        Mark(agent: to?.agent)
                        Text(to?.name ?? r.fromLabel).font(.chatMeta(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text)
                        Text(r.heading.hasPrefix("Answer") ? "answered" : "replied").font(.chatMeta(size: 12)).foregroundStyle(Theme.muted)
                    }
                    MarkdownView(text: r.text, chat: true)
                }
                .padding(.horizontal, 14).padding(.vertical, 10)
            } else if let m, m.isOpen {
                Rectangle().fill(Theme.line).frame(height: 1)
                HStack(spacing: 7) {
                    Mark(agent: to?.agent)
                    Text(m.isHeld ? "Waiting to reach \(to?.name ?? m.to)" + ((m.why ?? "").isEmpty ? "" : ": " + (m.why ?? ""))
                         : "\(to?.name ?? m.to) is on it" + (to?.branch.map { " · on \($0)" } ?? ""))
                        .font(.chatMeta(size: 12.5)).foregroundStyle(Theme.text2).lineLimit(1)
                }
                .padding(.horizontal, 14).padding(.vertical, 8)
            } else if m == nil {
                Rectangle().fill(Theme.line).frame(height: 1)
                Text(store.sendsMail(machine) ? "Not in this machine's mail now" : "This machine's conch keeps no mail")
                    .font(.chatMeta(size: 12)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 14).padding(.vertical, 8)
            }
        }
        .background(RoundedRectangle(cornerRadius: 12).fill(Theme.window))
        .clipShape(RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
        .onAppear { if m == nil { store.loadMail(machine) } }
    }

    struct Who { var name: String; var agent: String?; var branch: String? }

    func recipient(_ m: Mail) -> Who? {
        guard let p = m.pane, !p.isEmpty, let pane = store.pane(key(machine, p)) else { return nil }
        let agent = pane.agent?.name
        var name = agent.map { store.agentTitle($0) } ?? pane.displayName
        if agent != nil, agent == selfAgent { name += " · \(p)" }
        return Who(name: name, agent: agent, branch: pane.branch)
    }

    func firstLine(_ s: String) -> String {
        String(s.split(separator: "\n", maxSplits: 1).first ?? "")
    }

    func colour(_ t: ChatMailTag.Tone) -> Color {
        switch t {
        case .done: return Theme.ok
        case .working: return Theme.work
        case .failed: return Theme.err
        case .plain: return Theme.text2
        }
    }
}

/// Who this chat has asked through conch mail, and what each is doing:
/// one chip an agent, under the conversation.
struct TeamStrip: View {
    @Environment(\.conchTheme) private var look
    let mails: [(item: ChatItem, id: String)]
    let machine: String
    let selfAgent: String?
    let selfBusy: Bool
    @ObservedObject var store: Store

    var body: some View {
        let _ = look
        let panes = recipients()
        if !panes.isEmpty {
            HStack(spacing: 6) {
                chip("This chat", state: selfBusy ? .working : .done)
                ForEach(panes, id: \.self) { p in
                    if let pane = store.pane(key(machine, p)) {
                        let same = pane.agent?.name != nil && pane.agent?.name == selfAgent
                        chip((pane.agent.map { store.agentTitle($0.name) } ?? pane.displayName) + (same ? " · \(p)" : ""), state: pane.agent?.state ?? .unknown)
                            .onTapGesture { store.open(key(machine, p)) }
                            .help("Show \(pane.displayName)")
                    }
                }
                Spacer(minLength: 0)
            }
        }
    }

    func recipients() -> [String] {
        var out: [String] = []
        for (_, id) in mails {
            if let p = store.mailBook.get(machine, id)?.pane, !p.isEmpty, !out.contains(p) { out.append(p) }
        }
        return out
    }

    func chip(_ name: String, state: AgentState) -> some View {
        let (word, c): (String, Color) = {
            switch state {
            case .working: return ("working", Theme.work)
            case .blocked: return ("waiting", Theme.warn)
            case .done: return ("done", Theme.ok)
            default: return ("idle", Theme.muted)
            }
        }()
        return HStack(spacing: 5) {
            Circle().fill(c).frame(width: 7, height: 7)
            Text("\(name) · \(word)").font(.chatMeta(size: 12)).foregroundStyle(Theme.text2)
        }
        .padding(.horizontal, 9).padding(.vertical, 4)
        .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.line))
    }
}
