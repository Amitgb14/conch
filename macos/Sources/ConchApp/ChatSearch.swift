import AppKit
import ConchKit
import SwiftUI

// Find in Chats (board 14): one search over every chat's journal on each
// machine (chat.search), grouped by chat, a hit opening its chat at the
// turn — a closed one continued from its journal.

extension Store {
    /// Opens a hit: its chat shown, found at the hit's words; a closed
    /// chat continued as a chat where it was. beside puts it next to the
    /// pane on screen.
    func openSearchHit(_ g: ChatSearchGroup, _ h: ChatSearchHit, query: String, beside: Bool) {
        chatSearchOpen = false
        if let k = g.pane, pane(k) != nil {
            if beside, let f = layout.focused, f != k { layout.split(.horizontal, with: k, beside: f) } else { open(k) }
            focus(k)
            findInChat(k, query: query, item: h.item)
            return
        }
        guard let c = conns[g.machine], !g.session.isEmpty, !g.agent.isEmpty else {
            say("That chat cannot be opened again: conch does not know its conversation", .err)
            return
        }
        Task {
            struct Create: Encodable { var agent: String; var cwd: String?; var chat: Bool; var chat_resume: String; var name: String? }
            do {
                let n = try await c.call("pane.create", Create(agent: g.agent, cwd: g.cwd, chat: true, chat_resume: g.session, name: g.name), as: PaneInfo.self)
                snapshots[g.machine, default: Snapshot()].upsert(n)
                joinWorkspace(machine: g.machine, pane: n)
                let k = key(g.machine, n.id)
                if beside, let f = layout.focused { layout.split(.horizontal, with: k, beside: f) } else { layout.open(k) }
                focus(k)
                findInChat(k, query: query, item: h.item)
            } catch {
                say("Could not open the chat: \(error)", .err)
            }
        }
    }

    /// The chat's own find, on the words, at the row holding item.
    func findInChat(_ k: String, query: String, item: String) {
        let chat = agentChat(for: k)
        Task { @MainActor in
            // Its items may still be arriving: find once they are there.
            for _ in 0..<20 where chat.t.items[item] == nil {
                try? await Task.sleep(nanoseconds: 150_000_000)
            }
            chat.findFrom = item // for the bar, should it open now
            chat.findQuery = query
            chat.findOpen = true
            if let i = chat.findIndex(of: item) { chat.findAt = i }
        }
    }
}

struct ChatSearchPanel: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    @State private var query = ""
    @State private var groups: [ChatSearchGroup] = []
    @State private var more = false
    @State private var searching = false
    @State private var thisProject = false
    @State private var agents: Set<String> = []
    @State private var kinds: Set<String> = ["user", "assistant"]
    @State private var selected = 0
    @State private var reads = 0
    @FocusState private var focused: Bool

    /// The project of the pane on screen, for This Project.
    var projectPath: String? {
        guard let f = store.layout.focused, let p = store.pane(f) else { return nil }
        let m = unkey(f).machine
        return store.snapshots[m]?.projects.first { $0.id == p.projectID }?.path ?? p.cwd
    }

    var shown: [ChatSearchGroup] {
        groups.filter { g in
            (agents.isEmpty || agents.contains(g.agent)) &&
                (!thisProject || projectPath.map { root in (g.cwd ?? "").hasPrefix(root) } == true)
        }
    }

    var flat: [(ChatSearchGroup, ChatSearchHit)] { shown.flatMap { g in g.hits.prefix(3).map { (g, $0) } } }

    var body: some View {
        let _ = look
        ZStack(alignment: .top) {
            Color.black.opacity(0.25).ignoresSafeArea().onTapGesture { store.chatSearchOpen = false }
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Image(systemName: "magnifyingglass").foregroundStyle(Theme.muted)
                    TextField("Find in every chat", text: $query)
                        .textFieldStyle(.plain).font(.ui(size: 16)).focused($focused)
                        .onSubmit { open(beside: NSEvent.modifierFlags.contains(.command)) }
                    if searching { ProgressView().controlSize(.small) }
                    Text("⌥⇧⌘F · every chat").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                }
                .padding(.horizontal, 16).padding(.vertical, 13)
                Divider()
                filters
                Divider()
                results
                Divider()
                HStack(spacing: 16) {
                    Text("↑↓ move"); Text("⏎ open at the turn"); Text("⌘⏎ open beside"); Text("esc close")
                    Spacer()
                    Text(more ? "the newest hits; say more to narrow it" : "closed chats open again from their journal")
                }
                .font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
                .padding(.horizontal, 16).padding(.vertical, 8)
            }
            .frame(width: 820)
            .background(RoundedRectangle(cornerRadius: 14).fill(Theme.window))
            .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
            .shadow(color: .black.opacity(0.35), radius: 30, y: 12)
            .padding(.top, 70)
        }
        .onAppear {
            focused = true
            if !store.chatSearchSeed.isEmpty {
                query = store.chatSearchSeed
                store.chatSearchSeed = ""
            }
        }
        .onChange(of: query) { _ in search() }
        .onChange(of: store.chatSearchSeed) { s in
            if !s.isEmpty { query = s; store.chatSearchSeed = "" }
        }
        .onChange(of: kinds) { _ in search() }
        .onExitCommand { store.chatSearchOpen = false }
        .onReceive(NotificationCenter.default.publisher(for: .conchFindInChatsOpen)) { _ in open(beside: false) }
        .background(SearchArrows { k in key(k) })
    }

    var filters: some View {
        let seen = Array(Set(groups.map(\.agent))).sorted()
        return HStack(spacing: 8) {
            ScrollView(.horizontal, showsIndicators: false) { HStack(spacing: 6) {
            chip("All chats", on: !thisProject) { thisProject = false }
            chip("This project", on: thisProject) { thisProject = true }
            if !seen.isEmpty {
                Text("agent:").font(.ui(size: 12)).foregroundStyle(Theme.muted).padding(.leading, 6)
                ForEach(seen, id: \.self) { a in
                    chip(store.agentTitle(a), on: agents.contains(a), mark: a) {
                        if agents.contains(a) { agents.remove(a) } else { agents.insert(a) }
                    }
                }
            }
            Text("in:").font(.ui(size: 12)).foregroundStyle(Theme.muted).padding(.leading, 6)
            ForEach([("user", "messages"), ("assistant", "answers"), ("tool", "commands")], id: \.0) { k, label in
                chip(label, on: kinds.contains(k)) {
                    if kinds.contains(k) { if kinds.count > 1 { kinds.remove(k) } } else { kinds.insert(k) }
                }
            }
            } }
            let n = shown.reduce(0) { $0 + $1.hits.count }
            if !query.trimmingCharacters(in: .whitespaces).isEmpty {
                Text("\(n)\(more ? "+" : "") in \(shown.count) chat\(shown.count == 1 ? "" : "s")").font(.ui(size: 12)).foregroundStyle(Theme.muted).fixedSize()
            }
        }
        .padding(.horizontal, 16).padding(.vertical, 9)
    }

    func chip(_ title: String, on: Bool, mark: String? = nil, _ act: @escaping () -> Void) -> some View {
        Button(action: act) {
            HStack(spacing: 4) {
                if let mark { Mark(agent: mark).frame(width: 12) }
                Text(title).font(.ui(size: 12))
            }
            .lineLimit(1).fixedSize()
            .padding(.horizontal, 9).padding(.vertical, 3)
            .foregroundStyle(on ? Theme.text : Theme.text2)
            .background(RoundedRectangle(cornerRadius: 7).fill(on ? Theme.accent.opacity(0.14) : Color.clear))
            .overlay(RoundedRectangle(cornerRadius: 7).stroke(on ? Theme.accent.opacity(0.5) : Theme.line))
        }
        .buttonStyle(.plain)
    }

    var results: some View {
        let all = flat
        return ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 2) {
                    if query.trimmingCharacters(in: .whitespaces).isEmpty {
                        Text("Words from a message, an answer or a command, in any chat — open or closed").font(.ui(size: 13)).foregroundStyle(Theme.muted).padding(16)
                    } else if all.isEmpty, !searching {
                        Text("Nothing found").font(.ui(size: 13)).foregroundStyle(Theme.muted).padding(16)
                    }
                    ForEach(shown) { g in
                        HStack(spacing: 8) {
                            Mark(agent: g.agent).frame(width: 14)
                            Text(g.name ?? store.agentTitle(g.agent)).font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                            if let c = g.cwd {
                                Text((c as NSString).lastPathComponent).font(.ui(size: 11, design: .monospaced)).foregroundStyle(Theme.muted)
                            }
                            Spacer()
                            Text("\(g.hits.count)\(g.pane == nil ? " · closed" : "")\(g.newest.map { " · " + $0.formatted(.relative(presentation: .named)) } ?? "")")
                                .font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
                        }
                        .padding(.horizontal, 8).padding(.top, 8).padding(.bottom, 2)
                        ForEach(g.hits.prefix(3)) { h in
                            let i = all.firstIndex { $0.1.id == h.id } ?? -1
                            hitRow(g, h, selected: i == selected)
                                .id(h.id)
                                .onTapGesture { selected = i; open(beside: NSEvent.modifierFlags.contains(.command)) }
                        }
                        if g.hits.count > 3 {
                            Text("+ \(g.hits.count - 3) more in this chat").font(.ui(size: 12)).foregroundStyle(Theme.muted).padding(.horizontal, 12).padding(.vertical, 4)
                        }
                    }
                }
                .padding(10)
            }
            .frame(maxHeight: 520)
            .onChange(of: selected) { i in if all.indices.contains(i) { proxy.scrollTo(all[i].1.id) } }
        }
    }

    func hitRow(_ g: ChatSearchGroup, _ h: ChatSearchHit, selected: Bool) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text("turn \(h.turn) · \(chatSearchWho(h) { store.agentTitle($0) })").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            Text(marked(h.text)).font(.ui(size: 13, design: h.kind == "tool" ? .monospaced : .default)).foregroundStyle(Theme.text)
                .lineLimit(3).frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: 8).fill(selected ? Theme.accent.opacity(0.14) : Color.clear))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(selected ? Theme.accent.opacity(0.5) : Color.clear))
        .contentShape(Rectangle())
    }

    func marked(_ text: String) -> AttributedString {
        var a = AttributedString(text)
        for r in chatSearchMarks(text, query: query) {
            if let lo = AttributedString.Index(r.lowerBound, within: a), let hi = AttributedString.Index(r.upperBound, within: a) {
                a[lo..<hi].backgroundColor = Theme.warn.opacity(0.35)
                a[lo..<hi].foregroundColor = Theme.text
            }
        }
        return a
    }

    func key(_ k: SearchArrows.Key) -> Bool {
        let n = flat.count
        switch k {
        case .up: selected = max(selected - 1, 0)
        case .down: selected = min(selected + 1, max(n - 1, 0))
        default: return false
        }
        return true
    }

    func open(beside: Bool) {
        let all = flat
        guard all.indices.contains(selected) else { return }
        let (g, h) = all[selected]
        store.openSearchHit(g, h, query: query, beside: beside)
    }

    /// Every machine that can, asked a moment after the typing stops.
    func search() {
        reads += 1
        let n = reads
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { groups = []; more = false; return }
        searching = true
        let ks = Array(kinds)
        Task { @MainActor in
            try? await Task.sleep(nanoseconds: 250_000_000)
            guard n == reads else { return }
            struct P: Encodable { var query: String; var kinds: [String]; var limit: Int }
            var found: [ChatSearchGroup] = []
            var anyMore = false
            for (m, c) in store.conns where c.hello?.capabilities?.contains("chat.search.v1") == true {
                if let r = try? await c.chatCall("chat.search", P(query: q, kinds: ks, limit: 150), as: ChatSearchResult.self) {
                    found += chatSearchGroups(r.hits, machine: m)
                    anyMore = anyMore || r.more == true
                }
            }
            guard n == reads else { return }
            groups = found.sorted { ($0.newest ?? .distantPast) > ($1.newest ?? .distantPast) }
            more = anyMore
            selected = 0
            searching = false
        }
    }
}

/// Arrow keys under a text field, which would otherwise take them.
struct SearchArrows: NSViewRepresentable {
    enum Key { case up, down, other }
    let handle: (Key) -> Bool

    func makeNSView(context: Context) -> NSView {
        let v = NSView()
        context.coordinator.monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { e in
            switch e.keyCode {
            case 126: return handle(.up) ? nil : e
            case 125: return handle(.down) ? nil : e
            default: return e
            }
        }
        return v
    }
    func updateNSView(_ v: NSView, context: Context) {}
    func makeCoordinator() -> Coordinator { Coordinator() }
    final class Coordinator {
        var monitor: Any?
        deinit { if let m = monitor { NSEvent.removeMonitor(m) } }
    }
}

extension Notification.Name {
    /// ⏎ in Find in Chats: the test drive's way to it.
    static let conchFindInChatsOpen = Notification.Name("conch.findInChatsOpen")
}

