import AppKit
import ConchKit
import SwiftUI

// Ask Another Agent (chat.ask): a message's question put to another agent
// too, on a branch of its own, the two chats side by side, one kept.

extension Store {
    /// Fetches a file a chat on machine names into this Mac's cache, once
    /// an app run (an agent that redraws a chart has it fetched anew the
    /// next), through fs.download; nil where that conch cannot.
    func chatMediaFetcher(_ machine: String) -> ((String, @escaping (Int64, Int64) -> Void) async throws -> URL)? {
        guard machine != "local", let c = conns[machine], c.hello?.capabilities?.contains("fs.transfer.v1") == true else { return nil }
        return { path, progress in
            let dest = mediaCache(machine: machine, path: path)
            let k = machine + "|" + path
            if Store.fetchedMedia.contains(k), FileManager.default.fileExists(atPath: dest.path) { return dest }
            // One fetch a file: the same file named twice (a message and the
            // answer quoting it) would otherwise be fetched twice into one
            // place, the second removing what the first had put there.
            if let running = Store.fetchingMedia[k] { return try await running.value }
            let task = Task { @MainActor () throws -> URL in
                defer { Store.fetchingMedia[k] = nil }
                try await fetchFile(c, path, to: dest) { done, total in progress(done, total); return true }
                Store.fetchedMedia.insert(k)
                ChatPicture.forget(dest.path) // a picture fetched again is read again
                // Every other place the chat names it shows it too.
                NotificationCenter.default.post(name: .conchRemoteMediaFetched, object: k)
                return dest
            }
            Store.fetchingMedia[k] = task
            return try await task.value
        }
    }

    /// Pane k's chat as Markdown (chatMarkdown).
    func chatMarkdownOf(_ k: String) -> String {
        let chat = agentChat(for: k)
        return chatMarkdown(chat.t.list, title: pane(k)?.displayName ?? "Chat", agent: { self.agentTitle($0) }, current: chat.state.agent)
    }

    func copyChatMarkdown(_ k: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(chatMarkdownOf(k), forType: .string)
        say("The chat is copied as Markdown")
    }

    func saveChatMarkdown(_ k: String) {
        let panel = NSSavePanel()
        let name = (pane(k)?.displayName ?? "chat").replacingOccurrences(of: "/", with: "-")
        panel.nameFieldStringValue = name + ".md"
        panel.allowedContentTypes = [.init(filenameExtension: "md") ?? .plainText]
        guard panel.runModal() == .OK, let url = panel.url else { return }
        do {
            try chatMarkdownOf(k).write(to: url, atomically: true, encoding: .utf8)
            say("Saved \(url.lastPathComponent)")
        } catch {
            say("Not saved: \(error.localizedDescription)", .err)
        }
    }

    /// The machine's conch can put a question to another agent.
    func canAskAnother(_ k: String) -> Bool {
        conns[unkey(k).machine]?.hello?.capabilities?.contains("chat.ask.v1") == true
    }

    /// The agents a question in pane k can be put to.
    func askTargets(_ k: String, current: String?) -> [AgentAvailability] {
        let m = unkey(k).machine
        return chatAskTargets(agentStatus[m] ?? agents[m] ?? [], current: current)
    }

    /// Puts turn's question to agent `to` too, and shows the two chats side
    /// by side.
    func askAnother(_ k: String, turn: Int, to: String) {
        let (m, id) = unkey(k)
        guard let c = conns[m] else { return }
        struct P: Encodable { var id: String; var turn: Int; var to: String }
        Task {
            do {
                let other = try await c.call("chat.ask", P(id: id, turn: turn, to: to), as: PaneInfo.self)
                let ok = key(m, other.id)
                layout.gather([k, ok], name: "Two Answers")
                focus(ok)
                say("Asked \(agentTitle(to)) too, on \(other.branch ?? "a branch of its own")", .ok)
            } catch {
                say("\(agentTitle(to)) was not asked: \(error)", .err)
            }
        }
    }

    /// The chat answering the same question as pane k, while it is there.
    func race(_ k: String) -> (other: String, race: ChatRace)? {
        guard let r = pane(k)?.chatRace else { return nil }
        let other = key(unkey(k).machine, r.with)
        guard pane(other)?.running == true else { return nil }
        return (other, r)
    }

    /// Keeps pane k's answer: the other chat closes, its branch kept.
    func keepRace(_ k: String) {
        guard let (other, _) = race(k), let o = pane(other) else { return }
        let a = NSAlert()
        a.messageText = "Keep this answer?"
        a.informativeText = "\(o.displayName) closes. Its branch \(o.branch ?? "") stays, to look at or delete later."
        a.addButton(withTitle: "Keep This One")
        a.addButton(withTitle: "Cancel")
        guard a.runModal() == .alertFirstButtonReturn else { return }
        let (m, id) = unkey(other)
        layout.close(other)
        focus(k)
        struct Ref: Encodable { var id: String }
        Task { try? await conns[m]?.call("pane.close", Ref(id: id)) }
    }

    /// The two chats beside each other again, in a tab of their own.
    func showRace(_ k: String) {
        guard let (other, _) = race(k) else { return }
        showTogether([k, other], name: "Two Answers")
    }

    /// Whether the other chat is in the tab pane k is shown in.
    func raceSideBySide(_ k: String, _ other: String) -> Bool {
        layout.tabs.contains { $0.root.panes.contains(k) && $0.root.panes.contains(other) }
    }

    /// Stops both chats' turns.
    func stopRace(_ k: String) {
        guard let (other, _) = race(k) else { return }
        agentChat(for: k).stop()
        agentChat(for: other).stop()
    }

}

/// Across the top of a chat answering the same question as another: what
/// was asked, who else answers it, and the ways to settle it.
struct RaceStrip: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    let pane: String
    @State private var comparing = false

    /// The other chat's agent as its menu names it.
    func label(_ other: String) -> String {
        let m = unkey(other).machine
        guard let name = store.pane(other)?.agent?.name else { return store.pane(other)?.displayName ?? "" }
        return (store.agentStatus[m] ?? store.agents[m])?.first { $0.name == name }?.label ?? store.agentTitle(name)
    }

    var body: some View {
        let _ = look
        if let (other, r) = store.race(pane) {
            // Whole where the pane is wide; the buttons alone, short, where
            // it is half a window.
            ViewThatFits(in: .horizontal) {
                row(other, r, compact: false)
                row(other, r, compact: true)
            }
            .padding(.horizontal, 12).padding(.vertical, 7)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.raise)
            .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
        }
    }

    func row(_ other: String, _ r: ChatRace, compact: Bool) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "arrow.triangle.branch").foregroundStyle(Theme.accent)
            Text(compact ? "vs \(label(other))" : "Two answers").font(.chat(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text)
                .lineLimit(1).fixedSize()
                .help(r.question.map { "“\($0)”, asked of \(label(other)) too" } ?? "")
            if !compact {
                if let q = r.question {
                    Text("“\(q)”").font(.chat(size: 12)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.tail)
                        .frame(maxWidth: 260, alignment: .leading)
                }
                Text("with \(label(other))").font(.chat(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1).fixedSize()
            }
            Spacer(minLength: 8)
            if !store.raceSideBySide(pane, other) {
                Button(compact ? "Beside" : "Side by Side") { store.showRace(pane) }.font(.chat(size: 12)).fixedSize()
                    .help("The two chats beside each other again")
            }
            Button(compact ? "Compare" : "Compare Answers") { comparing = true }.font(.chat(size: 12)).fixedSize()
                .help("The two answers side by side: how each went, what it said, the files it changed")
                .onReceive(NotificationCenter.default.publisher(for: .conchCompareRace)) { n in
                    if n.object as? String == pane { comparing = true }
                }
                .sheet(isPresented: $comparing) {
                    ChatCompareSheet(store: store, left: pane, right: other, race: r) { comparing = false }
                }
            Button(compact ? "Stop" : "Stop Both") { store.stopRace(pane) }.font(.chat(size: 12)).fixedSize()
                .help("Stop both chats' turns")
            Button(compact ? "Keep" : "Keep This One") { store.keepRace(pane) }.font(.chat(size: 12)).buttonStyle(.borderedProminent).fixedSize()
                .help("Keep this chat; the other closes, its branch kept")
        }
    }
}

extension Notification.Name {
    /// Opens a racing chat's comparison: the test drive's way to the button.
    static let conchCompareRace = Notification.Name("conch.compareRace")
}

extension Store {
    /// Remote chat media fetched this app run (chatMediaFetcher).
    @MainActor static var fetchedMedia: Set<String> = []
    /// Fetches under way, so a file named twice is fetched once.
    @MainActor static var fetchingMedia: [String: Task<URL, Error>] = [:]
}

extension Notification.Name {
    /// A remote chat's file is in the cache now (machine|path).
    static let conchRemoteMediaFetched = Notification.Name("conch.remoteMediaFetched")
}
