import AppKit
import ConchKit
import SwiftUI
import UniformTypeIdentifiers

// A Chat session (#428): an agent spoken to in its own protocol by
// `conch chat` in its pane, drawn here as a chat. The server sends every
// item to every client (chat.subscribe, then chat.batch), decides what is
// sent, queued or steered, keeps the queue, and lets the first answer to
// an approval win on every device; this view draws what it is told and
// asks for those things. The pane's terminal — the plain log the host
// draws — is ⌘⇧J away.

/// One Chat session as this window has it.
@MainActor
final class AgentChatSession: ObservableObject {
    let key: String
    unowned let store: Store
    /// Not @Published: changing a published value copies it whole, which a
    /// chat of thousands of items paid at every streamed word. apply says
    /// when it changed.
    private(set) var t = ChatTranscript()
    var rows: [ChatRow] { t.rows }
    /// Which answers say who gave them (chatAgentMarks), worked out once a
    /// change rather than at each row.
    private(set) var marks: [String: String] = [:]
    @Published var draft = "" { didSet { keepDraft() } }
    /// Counts messages sent from here: the view takes each one as the
    /// person asking to follow the chat again (AgentChatView.messages).
    @Published private(set) var sends = 0
    @Published var error = ""
    /// Said under the composer: why a message was queued, a refusal.
    @Published var note = ""
    /// Work folds opened by hand, by their row's id.
    @Published var opened: Set<String> = []
    /// Turns whose work is folded away under their footer.
    @Published var folded: Set<Int> = []
    /// Files on the message being written: absolute paths on this Mac.
    @Published var files: [String] = [] { didSet { keepDraft() } }
    /// The conversation a draft is kept under, once the chat names it, and
    /// whether its draft was put back.
    private var draftKey: String?
    private var draftRestored = false

    /// Keeps what is half-written, by conversation, for the app's next run.
    private func keepDraft() {
        guard let k = draftKey, draftRestored else { return }
        var d = ChatDrafts()
        d.save(ChatDraft(text: draft, files: files), for: k)
    }

    /// Once the chat names its conversation: the draft kept for it, unless
    /// something is typed already.
    private func restoreDraft() {
        guard let s = t.state.session, !s.isEmpty else { return }
        let k = (t.state.agent ?? "") + "-" + s
        if draftRestored, let old = draftKey, old != k {
            // The chat took another conversation (a switch, /clear): the
            // draft goes with it rather than staying with the one it left.
            var d = ChatDrafts()
            d.move(from: old, to: k)
            draftKey = k
            return
        }
        guard !draftRestored else { return }
        draftKey = k
        draftRestored = true
        if draft.isEmpty, files.isEmpty, let d = ChatDrafts().draft(for: draftKey!) {
            draft = d.text
            files = d.files
        }
    }
    /// Of those, the long pastes made files, with their text, so a chip
    /// can put one back as text.
    @Published var pastes: [String: String] = [:]
    /// A switch to another agent on its way, while the chat shows it.
    @Published var move: ChatMove?
    /// The git panel beside the chat, and whether it is open.
    @Published var gitOpen = false
    lazy var git = ChatGitModel(machine: machine, pane: pane, store: store, chat: self)
    /// Whole outputs fetched with chat.output, by item.
    @Published var outputs: [String: String] = [:]
    /// A queued card being edited, and its text.
    @Published var editing: String?
    @Published var editText = ""
    /// The question panel's answers so far, by question index.
    @Published var picks: [Int: Set<String>] = [:]
    @Published var other: [Int: String] = [:]
    @Published var tab = 0
    /// The choice highlighted in what is pinned above the composer: an
    /// approval's option or a question's, moved with the arrows.
    @Published var cursor = 0
    /// Find in chat: open, what is looked for, the rows that have it and
    /// which of them is shown.
    @Published var findOpen = false
    @Published var findQuery = "" {
        didSet {
            // The bar's field writes the same text back as it appears:
            // that is no new search, and must not move off the match.
            guard findQuery != oldValue else { return }
            refind()
            findAt = max(findHits.count - 1, 0) // the newest match first
        }
    }
    @Published private(set) var findHits: [String] = []
    @Published var findAt = 0
    /// The item find starts at when its bar opens (a hit from Find in
    /// Chats), rather than the newest match.
    var findFrom: String?

    /// Which match holds item: its own row, or the run of work it is in.
    func findIndex(of item: String) -> Int? {
        findHits.firstIndex { id in
            id == item || rows.first { $0.id == id }.map { r in
                if case .work(let w) = r { return w.items.contains { $0.id == item } }
                return false
            } == true
        }
    }
    private var subscribed = false
    /// Drawn from fixtures (--render-chat): no server to ask.
    var offline = false

    init(key: String, store: Store) {
        self.key = key
        self.store = store
    }

    var machine: String { unkey(key).machine }
    var pane: String { unkey(key).id }
    var state: ChatSessionState { t.state }

    private var conn: Connection? { store.connection(machine) }

    /// Whether the machine's server has Chat sessions.
    var supported: Bool { conn?.hello?.capabilities?.contains(chatCapability) == true }

    /// Subscribes, or asks again for what changed since what this window
    /// has — after a reconnect, the server's reply is only what is new.
    func subscribe() {
        guard !offline else { return }
        guard let c = conn else {
            error = "Not connected to \(store.label(machine))"
            return
        }
        guard supported else {
            error = "conch on \(store.label(machine)) has no Chat sessions: upgrade it (conch machine upgrade), or start the agent in a terminal."
            return
        }
        struct P: Encodable { var id: String; var epoch: String?; var seq: Int64? }
        let p = P(id: pane, epoch: t.epoch, seq: t.epoch == nil ? nil : t.seq)
        Task {
            do {
                let b = try await c.chatCall("chat.subscribe", p, as: ChatBatch.self)
                apply(b)
                subscribed = true
                error = ""
            } catch {
                self.error = "\(error)"
            }
        }
    }

    func unsubscribe() {
        guard subscribed, let c = conn else { return }
        subscribed = false
        struct P: Encodable { var id: String }
        Task { try? await c.chatCall("chat.unsubscribe", P(id: pane)) }
    }

    /// A message sent counts as a turn before the server says it works (⌘⇧J waits for it).
    private(set) var turn = ChatTurnWatch()
    var inTurn: Bool { turn.inTurn(stateBusy: state.busy, now: Date()) }

    func apply(_ b: ChatBatch) {
        let waitingBefore = t.waiting.first?.id
        guard t.apply(b) else { return }
        turn.saw(busy: t.state.busy)
        objectWillChange.send()
        restoreDraft()
        marks = t.switched ? chatAgentMarks(t.list, current: t.state.agent) : [:]
        if t.waiting.first?.id != waitingBefore {
            // Something new asks: its first choice highlighted, its first question shown.
            cursor = 0
            tab = 0
        }
        if findOpen { refind() }
    }

    /// A Terminal session: read from its transcript, typed into, its
    /// questions answered with its keys off its screen.
    var terminal: Bool { state.backend == "terminal" }

    /// What a Terminal session's agent asks on its screen, as the app
    /// reads it for any agent.
    var screenQuestion: Question? {
        guard terminal, let q = store.questions[key], !q.choices.isEmpty else { return nil }
        return q
    }

    // MARK: keys for what is pinned

    /// The pinned item and the choices the arrows move over: an approval's
    /// options, or the shown question's.
    var pinnedChoices: (item: ChatItem, count: Int)? {
        guard let it = t.waiting.first(where: { $0.kind != "plan" }) else { return nil }
        if let q = it.question?.questions, !q.isEmpty {
            return (it, q[min(tab, q.count - 1)].options?.count ?? 0)
        }
        return (it, it.approval?.options.count ?? 0)
    }

    /// A key from the empty composer while something asks: ↑↓ move the
    /// highlight, ⏎ picks it, ←→ change question, ⌘⏎ submits every
    /// answer. False leaves the key to the composer.
    func pinnedKey(_ k: ChatModel.PickerKey) -> Bool {
        if draft.isEmpty, let q = screenQuestion {
            let n = q.choices.count
            switch k {
            case .up: cursor = (cursor + n - 1) % n
            case .down: cursor = (cursor + 1) % n
            case .choose:
                if q.choices.indices.contains(cursor) { store.answer(key, q, q.choices[cursor]); cursor = 0 }
            default: return false
            }
            return true
        }
        guard draft.isEmpty, let (it, n) = pinnedChoices else { return false }
        switch k {
        case .up:
            guard n > 0 else { return false }
            cursor = (cursor + n - 1) % n
        case .down:
            guard n > 0 else { return false }
            cursor = (cursor + 1) % n
        case .left, .right:
            guard let qs = it.question?.questions, qs.count > 1 else { return false }
            tab = min(max(tab + (k == .left ? -1 : 1), 0), qs.count - 1)
            cursor = 0
        case .choose:
            if let qs = it.question?.questions, !qs.isEmpty {
                pick(question: tab, of: qs)
            } else if let o = it.approval?.options, o.indices.contains(cursor) {
                answer(it, ChatAnswer(option: o[cursor].id))
            }
        case .submit:
            guard let qs = it.question?.questions else { return false }
            submit(it, qs)
        case .editLast:
            return false
        case .close:
            return false
        }
        return true
    }

    /// ⏎ on a question: the highlighted choice taken — toggled where
    /// several may be — and, for one, on to the next question, or the
    /// answers sent after the last.
    func pick(question i: Int, of qs: [ChatAsk]) {
        guard let it = t.waiting.first(where: { $0.kind == "question" }), qs.indices.contains(i) else { return }
        let opts = qs[i].options ?? []
        if opts.indices.contains(cursor) {
            let label = opts[cursor].label
            var set = picks[i] ?? []
            if qs[i].multi == true {
                if set.contains(label) { set.remove(label) } else { set.insert(label) }
                picks[i] = set
                return
            }
            picks[i] = [label]
        }
        if i < qs.count - 1 {
            tab = i + 1
            cursor = 0
        } else {
            submit(it, qs)
        }
    }

    func submit(_ it: ChatItem, _ qs: [ChatAsk]) {
        let answers = qs.indices.map { j in
            ChatAskAnswer(choices: Array(picks[j] ?? []).sorted(), text: (other[j] ?? "").isEmpty ? nil : other[j])
        }
        answer(it, ChatAnswer(answers: answers))
    }

    /// Whether question i has an answer yet.
    func answered(_ i: Int) -> Bool { !(picks[i] ?? []).isEmpty || !(other[i] ?? "").isEmpty }

    // MARK: find

    func refind() {
        findHits = chatFind(rows, findQuery)
        if findAt >= findHits.count { findAt = max(findHits.count - 1, 0) }
    }

    /// The next match, older (back) or newer, round the ends.
    func findNext(back: Bool) {
        guard !findHits.isEmpty else { return }
        findAt = (findAt + (back ? findHits.count - 1 : 1)) % findHits.count
    }

    var findCurrent: String? { findHits.indices.contains(findAt) ? findHits[findAt] : nil }

    private func run(_ what: String, _ f: @escaping (Connection) async throws -> Void) {
        guard let c = conn else { return }
        Task {
            do {
                try await f(c)
            } catch {
                note = "\(what): \(error)"
            }
        }
    }

    /// The draft sent: Enter's way or ⌘Enter's (chatDispatch).
    func send(command: Bool) {
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        let sent = files
        guard !text.isEmpty || !sent.isEmpty else { return }
        let d = chatDispatch(followUp: store.chatFollowUp, command: command, state: state)
        draft = ""
        files = []
        sends += 1
        turn.sent(at: Date())
        note = d.note ?? ""
        struct P: Encodable { var id: String; var text: String; var files: [String]?; var dispatch: String; var by: String }
        guard let c = conn else { return }
        Task {
            do {
                let extra = (mentions.isEmpty ? "" : await mentioned(text)) + (refs.isEmpty ? "" : "\n" + chatMentionLines(text, refs))
                let p = P(id: pane, text: (text.isEmpty ? "See the attached files." : text) + extra, files: sent.isEmpty ? nil : sent, dispatch: d.dispatch, by: "Mac")
                let r = try await c.chatCall("chat.send", p, as: ChatSendResult.self)
                if r.done == "queued" {
                    note = "Queued" + ((r.why ?? "").isEmpty ? "" : ": " + (r.why ?? ""))
                }
            } catch {
                turn.failed()
                draft = text // not lost
                files = sent
                note = "Not sent: \(error)"
            }
        }
    }

    /// Answers an approval, a question or a plan: first wins on every
    /// device; losing says whose answer it was.
    func answer(_ it: ChatItem, _ a: ChatAnswer) {
        struct P: Encodable { var id: String; var item: String; var ver: Int64; var answer: ChatAnswer; var by: String }
        let p = P(id: pane, item: it.id, ver: it.ver, answer: a, by: "Mac")
        picks = [:]
        other = [:]
        tab = 0
        run("Not answered") { c in try await c.chatCall("chat.answer", p) }
    }

    /// Stop, or Force stop once the server says the agent did not.
    /// Retry: a failed or stopped turn's message and files, sent again.
    @discardableResult
    func retry(_ turn: Int) -> Bool {
        guard let again = chatRetry(t.list, turn: turn) else { return false }
        draft = again.text
        files = again.files
        send(command: false)
        return true
    }

    func stop() {
        struct P: Encodable { var id: String; var force: Bool }
        let p = P(id: pane, force: state.unresponsive == true)
        run("Not stopped") { c in try await c.chatCall("chat.interrupt", p) }
    }

    func set(permission: String? = nil, plan: Bool? = nil, model: String? = nil, effort: String? = nil) {
        struct P: Encodable { var id: String; var permission: String?; var plan: Bool?; var planSet: Bool?; var model: String?; var effort: String? }
        let p = P(id: pane, permission: permission, plan: plan, planSet: plan == nil ? nil : true, model: model, effort: effort)
        run("Not changed") { c in try await c.chatCall("chat.set", p) }
    }

    func queue(_ method: String, _ item: String? = nil, text: String? = nil, delta: Int? = nil) {
        struct P: Encodable { var id: String; var item: String?; var text: String?; var delta: Int? }
        let p = P(id: pane, item: item, text: text, delta: delta)
        run("The queue was not changed") { c in try await c.chatCall(method, p) }
    }

    // MARK: long pastes and pictures

    /// A paste past 32 KB goes on the message as a file, not into the box:
    /// written into the checkout's attachments folder, which the server
    /// keeps out of git. False leaves it to go in as text.
    func pasteText(_ text: String) -> Bool {
        guard chatPasteIsFile(text) else { return false }
        guard machine == "local" else {
            note = "A long paste stays text here: a file reaches an agent on this Mac only, for now"
            return false
        }
        save(Data(text.utf8), ext: "txt", text: text)
        return true
    }

    /// A pasted picture, on the message as a file.
    func pasteImage(_ png: Data) {
        guard machine == "local" else {
            note = "A picture reaches an agent on this Mac only, for now"
            return
        }
        save(png, ext: "png", text: nil)
    }

    struct AttachDir: Decodable { var dir: String }

    private func save(_ data: Data, ext: String, text: String?) {
        guard let c = conn else { return }
        struct P: Encodable { var id: String }
        Task {
            do {
                let d = try await c.call("agent.attach", P(id: pane), as: AttachDir.self)
                let path = (d.dir as NSString).appendingPathComponent(chatPasteName(Date(), ext: ext))
                try FileManager.default.createDirectory(atPath: d.dir, withIntermediateDirectories: true)
                try data.write(to: URL(fileURLWithPath: path))
                files.append(path)
                if let text { pastes[path] = text }
                note = ""
            } catch {
                // Not lost: back in the box as text, and why.
                if let text { draft += text }
                note = "Not attached: \(error)"
            }
        }
    }

    /// A long paste's chip, put back into the box as text.
    func unpaste(_ path: String) {
        guard let text = pastes[path] else { return }
        files.removeAll { $0 == path }
        pastes.removeValue(forKey: path)
        try? FileManager.default.removeItem(atPath: path)
        draft += text
        input?.string = draft
    }

    // MARK: the / and @ menus

    struct Menu: Equatable {
        var token: ChatMenuToken
        var items: [ChatMenuItem]
        var selected = 0
        var note: String?
    }
    @Published var menu: Menu?
    /// The composer's text view, to put the cursor after what a menu put in.
    weak var input: NSTextView?
    /// Sessions mentioned with @, by the word that names them: their last
    /// answer goes with the message while the word is still in it.
    var mentions: [String: String] = [:]
    /// Skills and pull requests mentioned with $ and #, by their word: the
    /// line each sends with a message that still names it.
    var refs: [String: String] = [:]
    /// The skills the agent loads here, asked once (agent.setup).
    private var skills: [(name: String, path: String?, detail: String?)]?
    private var finds = 0

    /// The text or the cursor moved: the menu for the word at the cursor,
    /// or none.
    func cursorMoved(_ text: String, _ at: Int) {
        guard let tok = chatMenuToken(text, cursor: at) else {
            menu = nil
            return
        }
        switch tok.kind {
        case .slash:
            let items = chatSlashItems(caps: state.caps, state: state, query: tok.query)
            menu = items.isEmpty ? nil : Menu(token: tok, items: items)
        case .skill:
            guard let skills else {
                menu = Menu(token: tok, items: [], note: nil)
                loadSkills(then: text, at)
                return
            }
            let items = chatSkillItems(skills, query: tok.query)
            menu = items.isEmpty ? (skills.isEmpty ? Menu(token: tok, items: [], note: "\(state.label ?? "The agent") loads no skills here") : nil) : Menu(token: tok, items: items)
        case .pr:
            let prs = projectPRs()
            let items = chatPRItems(prs, query: tok.query)
            menu = items.isEmpty ? (prs.isEmpty ? Menu(token: tok, items: [], note: "No pull requests for this project yet (they need gh)") : nil) : Menu(token: tok, items: items)
        case .at:
            let others = chatMentionables((store.snapshots[machine]?.panes ?? []).filter { $0.agent != nil && $0.id != pane && $0.running }
                .map { (key: ConchKit.key(machine, $0.id), id: $0.id, name: $0.displayName, agent: agentDisplayName($0.agent?.name ?? "")) })
            let was = menu?.token.kind == .at ? menu : nil
            menu = Menu(token: tok, items: chatAtItems(files: [], sessions: others, query: tok.query), selected: 0, note: was?.note)
            findFiles(tok.query, sessions: others)
        }
    }

    /// The skills the agent loads in its folder, from agent.setup's
    /// Skills group, then the menu again for what is typed now.
    private func loadSkills(then text: String, _ at: Int) {
        guard let c = conn, let dir = store.pane(key)?.cwd else {
            skills = []
            return
        }
        struct P: Encodable { var dir: String; var agent: String? }
        let agent = state.agent
        Task {
            let r = try? await c.call("agent.setup", P(dir: dir, agent: agent), as: AgentSetupResult.self)
            let setup = r?.agents?.first { $0.agent == agent } ?? r?.agents?.first
            let items = (setup?.groups ?? []).filter { $0.title == "Skills" }.flatMap { $0.items ?? [] }.filter { $0.missing != true }
            skills = items.map { (name: $0.name, path: $0.path, detail: $0.detail) }
            if draft == text { cursorMoved(text, at) }
        }
    }

    /// The pull requests of the project the chat's agent works in, as the
    /// app already has them with its branches.
    func projectPRs() -> [ChatPR] {
        guard let pid = store.pane(key)?.projectID, let proj = store.snapshots[machine]?.project(pid) else { return [] }
        return (proj.branches ?? []).compactMap { b in
            guard let pr = b.pr else { return nil }
            return ChatPR(number: pr.number, title: pr.title ?? b.name, branch: b.name, state: pr.state ?? "", url: pr.url ?? "")
        }
    }

    private func findFiles(_ q: String, sessions: [(key: String, name: String, agent: String)]) {
        guard let root = store.pane(key)?.cwd, let c = conn,
              c.hello?.capabilities?.contains("fs.find.v1") == true else { return }
        finds += 1
        let n = finds
        struct P: Encodable { var root: String; var query: String; var limit: Int }
        Task {
            let r = try? await c.call("fs.find", P(root: root, query: q, limit: 8), as: FindResult.self)
            guard n == finds, var m = menu, m.token.kind == .at else { return }
            m.items = chatAtItems(files: r?.paths ?? [], sessions: sessions, query: m.token.query)
            m.selected = min(m.selected, max(m.items.count - 1, 0))
            m.note = m.items.isEmpty ? "Nothing called that in \((root as NSString).lastPathComponent)" : nil
            menu = m
        }
    }

    /// The arrows, ⏎ and tab while a menu is open; false leaves the key.
    func menuKey(_ k: ChatModel.PickerKey) -> Bool {
        guard var m = menu, !m.items.isEmpty || k == .close else { return false }
        switch k {
        case .up: m.selected = (m.selected + m.items.count - 1) % m.items.count
        case .down: m.selected = (m.selected + 1) % m.items.count
        case .choose: choose(m.items[m.selected]); return true
        case .close: menu = nil; return true
        default: return false
        }
        menu = m
        return true
    }

    /// A menu's choice: its text in place of the word, or conch's own
    /// command done there and then.
    func choose(_ item: ChatMenuItem) {
        guard let m = menu else { return }
        let ns = draft as NSString
        let range = NSRange(location: m.token.location, length: min(m.token.length, ns.length - m.token.location))
        var insert = ""
        switch item.action {
        case .insert(let s):
            insert = s
        case .session(let k, let name):
            insert = "@" + name + " "
            mentions[name] = k
        case .mention(let word, let line):
            insert = word + " "
            refs[word] = line
        case .set(let model, let plan, let permission):
            set(permission: permission, plan: plan, model: model)
            note = item.title + " — " + item.detail
        }
        draft = ns.replacingCharacters(in: range, with: insert)
        menu = nil
        if let tv = input {
            tv.string = draft
            tv.setSelectedRange(NSRange(location: range.location + (insert as NSString).length, length: 0))
        }
    }

    /// What the mentioned sessions last answered, to go with a message
    /// that still names them.
    func mentioned(_ text: String) async -> String {
        var out = ""
        for (word, k) in mentions where text.contains("@" + word) {
            let (m, id) = unkey(k)
            guard let c = store.connection(m) else { continue }
            struct P: Encodable { var id: String }
            struct R: Decodable { var text: String? }
            if let r = try? await c.call("agent.reply", P(id: id), as: R.self), let t = r.text, !t.isEmpty {
                out += "\n\n— @\(word), another agent's session, last answered:\n" + t
            }
        }
        return out
    }

    // MARK: rewind and fork

    struct TurnP: Encodable { var id: String; var turn: Int; var files: Bool? }
    struct Restored: Decodable { var stash: String? }

    /// Edit from here: the conversation taken back to before turn (where
    /// the agent can) and, with files, the files too; or the files alone.
    /// The message goes back into the composer, to be changed and sent.
    func edit(_ it: ChatItem, rewind: Bool, files: Bool) {
        guard let c = conn else { return }
        let p = TurnP(id: pane, turn: it.turn, files: files ? true : nil)
        Task {
            do {
                let r = try await c.chatCall(rewind ? "chat.rewind" : "chat.restore", p, as: Restored.self)
                draft = it.text ?? ""
                var said = rewind ? (files ? "Rewound, and the files put back" : "Rewound; your files are as they are") : "The files are as they were before this message"
                if let s = r.stash, !s.isEmpty { said += " · what was there is saved at \(s)" }
                note = said + ". Change the message and send it."
            } catch {
                note = "Not done: \(error)"
            }
        }
    }

    /// Carries the conversation to another agent: when the turn ends, the
    /// server says if it waits; the moving card shows it on its way.
    func switchTo(_ agent: String) {
        guard let c = conn, let from = state.agent, agent != from else { return }
        move = ChatMove(from: from, to: agent, began: Date(), pending: state.busy)
        Task {
            do {
                let r = try await c.call("agent.switch", AgentSwitchParams(id: pane, to: agent), as: AgentSwitchResult.self)
                if r.pending == true {
                    store.switchingAgents[key] = AgentSwitching(pane: pane, from: r.from, to: agent, waits: r.waits)
                    move?.pending = true
                } else {
                    moved(r)
                }
            } catch {
                move = nil
                note = "Not switched: \(error.localizedDescription)"
            }
        }
    }

    /// The server's word that it switched (agent.switched, or the answer).
    func moved(_ r: AgentSwitchResult) {
        guard move != nil || r.to != state.agent else { return }
        if move == nil { move = ChatMove(from: r.from, to: r.to, began: Date(), pending: false) }
        move?.pending = false
        move?.switched = true
        move?.handoff = r.crossed == SwitchWay.handoff
        if let e = r.error {
            move = nil
            note = "The switch to \(store.agentTitle(r.to)) failed: \(e)"
        }
    }

    /// A waiting switch called off.
    func cancelMove() {
        store.cancelSwitch(key)
        move = nil
    }

    /// The files back to before turn, the conversation as it is.
    func restoreFiles(turn: Int) {
        guard let c = conn else { return }
        Task {
            do {
                let r = try await c.chatCall("chat.restore", TurnP(id: pane, turn: turn, files: nil), as: Restored.self)
                note = "The files are as they were before turn \(turn)" + ((r.stash ?? "").isEmpty ? "" : " · what was there is saved at \(r.stash ?? "")")
            } catch {
                note = "Not restored: \(error)"
            }
        }
    }

    /// Fork from here: a new Chat session on a new branch, opened.
    func fork(_ turn: Int) {
        guard let c = conn else { return }
        let m = machine
        Task {
            do {
                let p = try await c.chatCall("chat.fork", TurnP(id: pane, turn: turn, files: nil), as: PaneInfo.self)
                store.snapshots[m, default: Snapshot()].upsert(p)
                store.joinWorkspace(machine: m, pane: p)
                store.layout.open(ConchKit.key(m, p.id))
                store.say("Forked onto \(p.branch ?? "a new branch")")
            } catch {
                note = "Not forked: \(error)"
            }
        }
    }

    func fetchOutput(_ it: ChatItem) {
        struct P: Encodable { var id: String; var item: String }
        let p = P(id: pane, item: it.id)
        guard let c = conn else { return }
        Task {
            if let o = try? await c.chatCall("chat.output", p, as: ChatOutputText.self) { outputs[it.id] = o.text }
        }
    }

    struct ChatOutputText: Decodable { var text: String }
}

extension Store {
    func agentChat(for k: String) -> AgentChatSession {
        if let s = agentChats[k] { return s }
        let s = AgentChatSession(key: k, store: self)
        agentChats[k] = s
        return s
    }

    /// [chat] follow_up from config.toml: what Enter does while the agent
    /// works.
    var chatFollowUp: String? {
        tomlSetting("chat", "follow_up", in: try? String(contentsOfFile: configFile, encoding: .utf8))
    }

    /// The agent in focus drawn as a chat: what ⌘F finds in.
    var focusedChat: AgentChatSession? {
        guard let f = layout.focused else { return nil }
        if let pk = parseChatKey(f), readsAsChat(pk) { return agentChat(for: pk) }
        guard showsChat(f) else { return nil }
        return agentChat(for: f)
    }

    /// Whether pane k shows its terminal rather than its chat (⌘⇧J).
    func showsChatTerminal(_ k: String) -> Bool { chatTerminals.contains(k) }

    /// ⌘⇧J: the pane in focus as a chat or as its terminal — a Chat
    /// session's or a Terminal session's alike.
    func flipChatTerminal() {
        guard let f = layout.focused, pane(f)?.chat == true || readsAsChat(f) else {
            say("⌘⇧J shows an agent as a chat or as its terminal: focus an agent first", .err)
            return
        }
        flipChat(f)
    }

    /// The chat or the agent's own terminal (ChatTerminalStep): a Terminal
    /// session flips; a Chat session goes on in the agent's terminal in the
    /// same place — conch chat's log was all its terminal showed, which is
    /// not where anybody switching to the terminal means to go.
    func flipChat(_ k: String) {
        let st = agentChats[k]?.state
        let step = chatTerminalStep(chatSession: pane(k)?.chat == true, showingLog: chatTerminals.contains(k),
                                    busy: agentChats[k]?.inTurn ?? false, hasSession: !(st?.session ?? "").isEmpty)
        switch step {
        case .flip:
            if chatsShown.contains(k) { chatsShown.remove(k) } else { chatsShown.insert(k) }
        case .leaveLog:
            chatTerminals.remove(k)
        case .continueInTerminal:
            terminalAfterTurn.remove(k)
            continueOtherKind(k, inPlace: true)
        case .afterTurn:
            if terminalAfterTurn.contains(k) {
                terminalAfterTurn.remove(k)
                say("It stays a chat")
            } else {
                terminalAfterTurn.insert(k)
                say("It goes on in \(agentTitle(st?.agent ?? "the agent"))'s terminal when this turn ends. ⌘⇧J again to stay a chat.")
            }
        case .noSessionYet:
            say("It has not said which conversation it is in yet; try again once it has answered", .err)
        }
    }

    /// Continue as Chat on a Terminal session: at once when it is at rest,
    /// else once its turn ends — closing its terminal mid-turn cut off the
    /// command it was running. Asked again while it waits, it stays.
    func continueAsChat(_ k: String) {
        // The pane's own state too: a chat just opened has not heard yet.
        let st = pane(k)?.agent?.state
        let busy = (agentChats[k]?.inTurn ?? false) || st == .working || st == .blocked
        switch continueAsChatStep(busy: busy, hasSession: !(pane(k)?.agent?.sessionID ?? "").isEmpty) {
        case .now:
            terminalAfterTurn.remove(k)
            continueOtherKind(k, inPlace: true)
        case .afterTurn:
            if terminalAfterTurn.contains(k) {
                terminalAfterTurn.remove(k)
                say("It stays in its terminal")
            } else {
                terminalAfterTurn.insert(k)
                say("It continues as a chat when this turn ends. Click again to stay in its terminal.")
            }
        case .noSessionYet:
            say("It has not said which conversation it is in yet; try again once it has answered", .err)
        }
    }

    /// A chat whose switch to its terminal waited for its turn: the turn
    /// has ended (chat.batch with it no longer busy).
    func chatTurnEnded(_ k: String) {
        guard terminalAfterTurn.contains(k), let chat = agentChats[k], !chat.inTurn else { return }
        terminalAfterTurn.remove(k)
        continueOtherKind(k, inPlace: true)
    }

    /// Whether pane k draws its chat rather than its terminal: a Chat
    /// session unless flipped to its terminal, a Terminal session only
    /// when flipped to its chat.
    func showsChat(_ k: String) -> Bool {
        guard let p = pane(k) else { return false }
        if p.chat == true { return !chatTerminals.contains(k) }
        return chatsShown.contains(k) && readsAsChat(k)
    }

    /// Whether pane k is a Terminal session whose chat its server can
    /// read: an agent, on a server with chat.v1.
    func readsAsChat(_ k: String) -> Bool {
        guard let p = pane(k), p.chat != true, p.agent != nil else { return false }
        return conns[unkey(k).machine]?.hello?.capabilities?.contains(chatCapability) == true
    }

    /// A chat.batch event, for the session on screen.
    func chatBatch(_ machine: String, _ data: Data) {
        guard let b = try? chatDecoder().decode(ChatBatch.self, from: data) else { return }
        agentChats[key(machine, b.id)]?.apply(b)
        chatTurnEnded(key(machine, b.id))
    }

    /// A machine connected again: each of its chats asks for what changed.
    func resubscribeChats(_ machine: String) {
        for (k, s) in agentChats where unkey(k).machine == machine { s.subscribe() }
    }
}

// MARK: - the view

struct AgentChatView: View {
    @ObservedObject var store: Store
    @ObservedObject var model: AgentChatSession
    @StateObject private var follow = FollowState()
    /// The rows there were when the reader scrolled back, and the first
    /// row since: where the "New" divider goes.
    @State private var seen: [String]?
    /// Files held over the chat, to drop on the next message.
    @State private var dropping = 0
    @State private var marker: String?

    /// The chat reads as a column, as the mock has it, however wide the
    /// pane — unless [chat] width is wide.
    static var column: CGFloat { Theme.chat.column.map { CGFloat($0) } ?? .infinity }

    var body: some View {
        GeometryReader { geo in
            HStack(spacing: 0) {
                chat
                if model.gitOpen {
                    Rectangle().fill(Theme.line).frame(width: 1)
                    ChatGitPanel(store: store, git: model.git, chat: model) { model.gitOpen = false }
                        .frame(width: chatPanelWidth(total: geo.size.width, wide: model.git.wide))
                }
            }
        }
        .onAppear { model.git.watchConflicts() }
        .onChange(of: model.git.conflicts) { _ in model.git.watchConflicts() }
        .onChange(of: model.git.operation) { _ in model.git.watchConflicts() }
    }

    /// The strip over the box while a switch waits for the turn to end.
    func switchWaiting(_ w: AgentSwitching) -> some View {
        HStack(spacing: 10) {
            Text("⇄").foregroundStyle(Theme.spot)
            Text(chatSwitchWaiting(to: store.agentTitle(w.to), waits: w.waits ?? []))
                .font(.chat(size: 12.5)).foregroundStyle(Theme.text)
            Spacer(minLength: 6)
            if model.state.busy {
                Button("Now (Stop First)") { model.stop() }.buttonStyle(.link).font(.chat(size: 12))
                    .help("Stop this turn: the switch is made as it ends")
            }
            Button("Cancel") { model.cancelMove() }.buttonStyle(.link).font(.chat(size: 12))
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: 9).fill(Theme.spot.opacity(0.08)))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.spot.opacity(0.45)))
    }

    /// The card over the chat while it changes agents, gone a moment
    /// after the new one has picked up.
    func movingCard(_ m: ChatMove) -> some View {
        let picked = model.t.list.contains { $0.kind == "user" && $0.text == "continue" && ($0.time ?? .distantPast) > m.began }
            || (model.state.agent == m.to && model.state.state == "working")
        let done = chatMoveDone(m, state: model.state, pickedUp: picked || (m.handoff && model.state.agent == m.to && model.state.attached == true))
        // The conversation's own count: the agent coming in says 0 until it has one.
        let turns = max(model.t.list.map(\.turn).max() ?? 0, model.state.turn ?? 0)
        let mm = model.machine
        return ChatMovingCard(move: m, done: done, turns: turns, fromTitle: store.agentTitle(m.from), toTitle: store.agentTitle(m.to),
                              fromColor: agentColor(m.from).map(Theme.color) ?? Theme.muted, toColor: agentColor(m.to).map(Theme.color) ?? Theme.spot,
                              cancel: nil)
            .frame(maxWidth: 640).padding(24)
            .onChange(of: done) { d in
                if d >= 4 { DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { if model.move == m || model.move?.began == m.began { model.move = nil } } }
            }
            .task(id: m.began) {
                // Never stuck: a minute on, the chat says what it has.
                // A card taken away (the switch now waiting) cancels this:
                // a cancelled sleep returns at once, and is no minute.
                guard (try? await Task.sleep(nanoseconds: 60_000_000_000)) != nil, !Task.isCancelled else { return }
                if model.move?.began == m.began {
                    model.move = nil
                    if model.state.agent != m.to { model.note = "The switch to \(store.agentTitle(m.to)) has not shown here yet: see \(store.label(mm))'s log" }
                }
            }
            .transition(.opacity)
    }

    /// The git panel on a turn's changes, at a file.
    func openInPanel(turn: Int, path: String?) {
        model.gitOpen = true
        model.git.tab = .changes
        model.git.scope = .turn
        model.git.loadTurn(turn)
        if let path { DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { model.git.selectTurnFile(path) } }
    }

    /// Which answers say who gave them, once the chat has changed hands.
    var marks: [String: String] { model.marks }

    var chat: some View {
        let st = model.state
        return VStack(spacing: 0) {
            RaceStrip(store: store, pane: model.key)
            messages(st)
                .overlay {
                    if dropping > 0 {
                        RoundedRectangle(cornerRadius: 12).strokeBorder(Theme.accent, style: StrokeStyle(lineWidth: 2, dash: [6, 4]))
                            .background(RoundedRectangle(cornerRadius: 12).fill(Theme.accent.opacity(0.06)))
                            .overlay(Text(model.machine == "local" ? "Drop to attach \(dropping == 1 ? "it" : "\(dropping) files") to your next message"
                                : "Attaching files reaches an agent on this Mac only, for now")
                                .font(.chat(size: 14, weight: .medium)).foregroundStyle(Theme.text))
                            .padding(12).allowsHitTesting(false)
                    }
                }
                .onDrop(of: [.fileURL, .image], delegate: AgentChatDrop(count: $dropping, model: model))
                .overlay {
                    if let m = model.move, !m.pending { movingCard(m) }
                }
            VStack(spacing: 8) {
                BaseMovedLine(git: model.git) { model.gitOpen = true; model.git.tab = .changes }
                if let w = store.switchingAgents[model.key] { switchWaiting(w) }
                if !st.busy, let warn = chatContextWarning(st.context ?? model.t.list.last(where: { $0.kind == "turn" })?.end?.context) {
                    HStack(spacing: 10) {
                        Text("◔").foregroundStyle(Theme.warn)
                        Text(warn).font(.chat(size: 12.5)).foregroundStyle(Theme.text).lineLimit(2)
                        Spacer(minLength: 6)
                        if st.caps?.commands?.contains("compact") == true {
                            Button("Compact") { model.draft = "/compact"; model.send(command: false) }.buttonStyle(.link).font(.chat(size: 12))
                                .help("/compact: the agent sums the conversation up so far to make room")
                        }
                    }
                    .padding(.horizontal, 12).padding(.vertical, 8)
                    .background(RoundedRectangle(cornerRadius: 9).fill(Theme.warn.opacity(0.08)))
                    .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.warn.opacity(0.45)))
                }
                if let offer = store.limitCard, offer.pane == model.key { LimitCardView(store: store, card: offer).padding(-16) }
                if let live = chatLive(model.t.list, turn: st.turn ?? 0, working: st.state == "working", blocked: st.state == "blocked") {
                    LiveLine(live: live, color: agentColor(st.agent).map(Theme.color) ?? Theme.spot, waiting: st.state == "blocked")
                }
                pinned(st)
                if !model.t.queue.isEmpty || st.paused == true { queue(st) }
                // The agents this chat has asked, and what each is doing (board 19).
                let mails = model.rows.compactMap { r -> (item: ChatItem, id: String)? in
                    if case .mail(let it, let id) = r { return (it, id) }
                    return nil
                }
                if !mails.isEmpty {
                    TeamStrip(mails: mails, machine: unkey(model.key).machine, selfAgent: st.agent, selfBusy: st.busy, store: store)
                }
                composer(st)
            }
            .frame(maxWidth: Self.column)
            .padding(.horizontal, 16).padding(.bottom, 8)
            .frame(maxWidth: .infinity)
        }
        .background(Theme.window)
        .onAppear { model.subscribe() }
        .onDisappear { model.unsubscribe() }
    }

    var squared: Bool { Theme.style == .jetbrains }

    /// The rows, without the work of turns folded under their footer: what
    /// was said stays.
    var shownRows: [ChatRow] {
        guard !model.folded.isEmpty else { return model.rows }
        return model.rows.filter { r in
            switch r {
            case .work(let w): return !model.folded.contains(w.items.first?.turn ?? -1)
            case .diff(let it), .ask(let it), .command(let it), .mail(let it, _): return !model.folded.contains(it.turn)
            case .artifact(let c): return !model.folded.contains(c.turn)
            case .agents(let g): return !model.folded.contains(g.agents.first?.item.turn ?? -1)
            default: return true
            }
        }
    }

    func messages(_ st: ChatSessionState) -> some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if !model.error.isEmpty {
                        Text(model.error).font(.chat(size: 12)).foregroundStyle(Theme.err).textSelection(.enabled)
                    }
                    if model.rows.isEmpty && model.error.isEmpty {
                        VStack(spacing: 8) {
                            if !model.t.loaded || st.state == "starting" { ProgressView().controlSize(.small) }
                            Text(!model.t.loaded ? "Reading the conversation…"
                                 : st.state == "starting" ? "Starting \(st.label ?? "the agent")…"
                                 : "Nothing said yet. Write below.")
                                .font(.chat(size: 12)).foregroundStyle(Theme.muted)
                        }
                        .frame(maxWidth: .infinity).padding(.top, 60)
                    }
                    ForEach(shownRows) { r in
                        VStack(alignment: .leading, spacing: 14) {
                            if r.id == marker { NewDivider() }
                            row(r).modifier(FoundMark(state: model.findHits.contains(r.id) ? (model.findCurrent == r.id ? 2 : 1) : 0))
                                // A turn rewound past stays, dimmed.
                                .opacity(chatRowRewound(r) ? 0.45 : 1)
                        }
                        .id(r.id)
                    }
                    if st.state == "ended" { ended(st) }
                    Color.clear.frame(height: 1).id("end")
                        .onAppear { follow.endShown() }
                        .onDisappear { follow.endHidden() }
                }
                .frame(maxWidth: Self.column)
                .padding(.horizontal, 16).padding(.vertical, 18)
                .frame(maxWidth: .infinity)
                // On the content, which the lazy stack never unloads.
                .background(FollowsPersonScrolling(follow: follow))
            }
            .overlay(alignment: .bottom) {
                JumpToLatest(follow: follow, new: marker != nil) { follow.jump(); withAnimation(.easeOut(duration: 0.2)) { proxy.scrollTo("end", anchor: .bottom) } }
            }
            .overlay(alignment: .topTrailing) {
                if model.findOpen { ChatFindBar(model: model).padding(10) }
            }
            .onChange(of: model.t.seq) { _ in if follow.atBottom { proxy.scrollTo("end", anchor: .bottom) } }
            // Sending is reading the end: back to it, and followed from
            // there, so the message and the agent's answer are on screen.
            // Whether the end was "seen" is the lazy stack's guess (its
            // last row appearing), and after a send it was often wrong —
            // the reply streamed in below the fold, to be scrolled to.
            .onChange(of: model.sends) { _ in
                follow.jump()
                proxy.scrollTo("end", anchor: .bottom)
            }
            .onChange(of: model.rows.count) { _ in
                if follow.atBottom {
                    proxy.scrollTo("end", anchor: .bottom)
                } else if marker == nil, let s = seen {
                    marker = chatNewMarker(before: s, now: model.rows.map(\.id))
                }
            }
            .onChange(of: follow.atBottom) { at in
                if at {
                    // Read: the divider goes a moment after the end is reached.
                    let was = marker
                    DispatchQueue.main.asyncAfter(deadline: .now() + 3) { if follow.atBottom, marker == was { marker = nil; seen = nil } }
                } else if model.t.loaded {
                    seen = model.rows.map(\.id)
                }
            }
            .onChange(of: model.findCurrent) { id in
                if let id { withAnimation(.easeOut(duration: 0.2)) { proxy.scrollTo(id, anchor: .center) } }
            }
            .onAppear { proxy.scrollTo("end", anchor: .bottom) }
        }
    }

    @ViewBuilder
    func row(_ r: ChatRow) -> some View {
        switch r {
        case .user(let it):
            UserBubble(item: it, squared: squared, local: unkey(model.key).machine == "local",
                       machine: unkey(model.key).machine, fetch: store.chatMediaFetcher(unkey(model.key).machine), clock: clock(_:), copy: copy(_:),
                       edit: model.terminal || it.turn < 1 ? nil : { editFromHere(it) },
                       asks: model.terminal || it.turn < 1 || it.meta?["steer"] == "true" || !store.canAskAnother(model.key) ? []
                           : store.askTargets(model.key, current: model.state.agent),
                       ask: { to in store.askAnother(model.key, turn: it.turn, to: to) })
        case .assistant(let it):
            let latest = it.id == model.t.list.last(where: { $0.kind == "assistant" })?.id
            if let who = marks[it.id] {
                HStack(spacing: 6) {
                    Mark(agent: who)
                    Text(store.agentTitle(who)).font(.chat(size: 12)).foregroundStyle(Theme.muted)
                }
                .padding(.bottom, -8)
            } else if let who = model.state.agent, chatTeamHeads(model.rows).contains(it.id) {
                // A chat that wrote to other agents: who said this (19C).
                HStack(spacing: 7) {
                    Mark(agent: who)
                    Text(store.agentTitle(who)).font(.chatMeta(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text)
                }
                .padding(.bottom, -8)
            }
            ReplyText(item: it, latest: latest, copy: copy(_:),
                      fork: model.terminal || it.turn < 1 ? nil : { forkFromHere(it.turn) },
                      forkWhy: chatForkWhy(turn: it.turn, latest: model.state.turn ?? 0, busy: model.state.busy, caps: model.state.caps))
            // What it made — a chart, a screenshot, a recording — shown
            // here rather than only named.
            ChatReplyMedia(item: it, cwd: store.pane(model.key)?.cwd, local: unkey(model.key).machine == "local",
                           machine: unkey(model.key).machine, fetch: store.chatMediaFetcher(unkey(model.key).machine))
        case .work(let w):
            work(w)
        case .command(let it):
            CommandCard(item: it, model: model)
        case .mail(let it, let id):
            MailCard(item: it, id: id, machine: unkey(model.key).machine, selfAgent: model.state.agent, store: store)
        case .artifact(let c):
            ArtifactCard(card: c, pane: model.key, store: store)
        case .diff(let it):
            if let d = it.diff {
                let root = store.pane(model.key)?.cwd
                DiffCard(diff: d, root: root, open: model.terminal || it.turn < 1 ? nil : { openInPanel(turn: it.turn, path: chatRelativePath(d.path, root: root)) })
            }
        case .agents(let g):
            agents(g)
        case .ask(let it):
            if !it.waiting { settledAsk(it) } // waiting ones are pinned above the composer
        case .plan(let it):
            PlanCard(item: it, model: model)
        case .end(let it):
            if let e = it.end { footer(it, e) }
        case .note(let it) where it.meta?["switch"] == "true":
            SwitchDivider(item: it, store: store, back: model.move == nil && model.state.agent == it.meta?["to"] && !model.state.busy
                          ? { model.switchTo(it.meta?["from"] ?? "") } : nil)
        case .note(let it) where it.meta?["cleared"] == "true":
            // The agent remembers nothing above this line.
            HStack(spacing: 10) {
                Rectangle().fill(Theme.warn.opacity(0.5)).frame(height: 1)
                HStack(spacing: 6) {
                    LucideIcon("eraser", color: Theme.warn, size: 11)
                    Text(it.text ?? "Context cleared").font(.chat(size: 12)).foregroundStyle(Theme.text2).lineLimit(1)
                }
                .padding(.horizontal, 10).padding(.vertical, 3)
                .background(Capsule().fill(Theme.warn.opacity(0.08)))
                .overlay(Capsule().stroke(Theme.warn.opacity(0.4)))
                .fixedSize()
                Rectangle().fill(Theme.warn.opacity(0.5)).frame(height: 1)
            }
            .padding(.vertical, 6)
            .help("A new session: what is above is still here to read, but the agent no longer has it")
        case .note(let it):
            HStack {
                Spacer()
                Text(it.text ?? "").font(.chat(size: 11)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 9).padding(.vertical, 2).background(Capsule().fill(Theme.raise))
                    .textSelection(.enabled)
                Spacer()
            }
        }
    }

    /// ⌘↑ in an empty box: the newest queued message, edited where it
    /// waits, or the newest one sent, by Edit from here.
    func editLast() -> Bool {
        switch chatLastEdit(queue: model.t.queue, items: model.t.list) {
        case .queued(let id, let text)?:
            model.editing = id
            model.editText = text
            return true
        case .sent(let id)?:
            guard !model.terminal, let it = model.t.items[id] else { return false }
            editFromHere(it)
            return true
        case nil:
            return false
        }
    }

    /// Edit from here, asked in plain words: what can be undone for this
    /// turn, and why not the rest.
    func editFromHere(_ it: ChatItem) {
        let choice = chatEditChoice(turn: it.turn, items: model.t.list, caps: model.state.caps)
        guard choice.rewind || choice.files else {
            model.note = "Nothing to undo here: \(choice.why ?? "no checkpoint was saved before this message")"
            return
        }
        if model.state.busy {
            model.note = "Stop the agent first: it is working"
            return
        }
        let a = NSAlert()
        a.messageText = "Edit from this message?"
        var text = "Later turns stay in the chat, dimmed. Uncommitted work is saved under refs/conch/stash before any file is put back."
        if !choice.rewind, let why = choice.why { text = "The conversation stays as it is: \(why). " + text }
        a.informativeText = text
        var actions: [() -> Void] = []
        if choice.rewind {
            a.addButton(withTitle: "Rewind, Keep My Files")
            actions.append { model.edit(it, rewind: true, files: false) }
            if choice.files {
                a.addButton(withTitle: "Rewind and Restore Files")
                actions.append { model.edit(it, rewind: true, files: true) }
            }
        } else if choice.files {
            a.addButton(withTitle: "Restore Files")
            actions.append { model.edit(it, rewind: false, files: true) }
        }
        a.addButton(withTitle: "Cancel")
        quiet(a)
        let r = a.runModal().rawValue - NSApplication.ModalResponse.alertFirstButtonReturn.rawValue
        if r >= 0, r < actions.count { actions[r]() }
    }

    /// Fork from here, after saying what it makes.
    func forkFromHere(_ turn: Int) {
        let a = NSAlert()
        a.messageText = "Fork from this reply?"
        a.informativeText = "A new Chat session on a new branch, in a worktree of its own: the conversation up to here, and the files as this turn left them. This one carries on as it is."
        a.addButton(withTitle: "Fork")
        a.addButton(withTitle: "Cancel")
        quiet(a)
        if a.runModal() == .alertFirstButtonReturn { model.fork(turn) }
    }

    /// No focus ring on a dialog's buttons: Cancel took the keyboard's
    /// focus and wore a ring, looking chosen beside the default button.
    /// Return still does the default and Esc cancels.
    func quiet(_ a: NSAlert) {
        for b in a.buttons { b.focusRingType = .none }
        a.window.initialFirstResponder = a.buttons.first
    }

    func clock(_ d: Date) -> String {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f.string(from: d)
    }

    func copyButton(_ s: String) -> some View {
        Button("Copy") { copy(s) }
    }

    func copy(_ s: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
    }

    /// A turn's line under its reply — "Worked for 3m 24s · $0.38 · 2
    /// files" — which folds the turn's work away and back, and a dashed
    /// rule before the next turn. Copy is the reply's own.
    func footer(_ it: ChatItem, _ e: ChatTurnEnd) -> some View {
        let bad = e.stop == "failed" || e.stop == "agent_ended"
        let folded = model.folded.contains(it.turn)
        let hasWork = model.rows.contains { r in
            if case .work(let w) = r { return w.items.first?.turn == it.turn }
            if case .command(let c) = r { return c.turn == it.turn }
            return false
        }
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Button {
                    if folded { model.folded.remove(it.turn) } else { model.folded.insert(it.turn) }
                } label: {
                    HStack(spacing: 4) {
                        Text(chatTurnLine(e)).font(.chatMeta(size: 12)).foregroundStyle(bad ? Theme.err : Theme.muted)
                            .lineLimit(2).multilineTextAlignment(.leading)
                        if let c = chatContextLine(e.context, previous: model.t.context(before: it.turn)) {
                            Text("· " + c).font(.chatMeta(size: 12)).foregroundStyle(Theme.muted)
                                .help("How much of the model's context the conversation fills as this turn ended, and what the turn added")
                        }
                        if !(e.checkpoint ?? "").isEmpty {
                            Text("· ◆ checkpoint").font(.chatMeta(size: 12)).foregroundStyle(Theme.muted)
                                .help("The files before this turn are saved (\(e.checkpoint ?? "")): Edit from here on its message can put them back")
                        }
                        if hasWork { LucideIcon(folded ? "chevron-right" : "chevron-down", color: Theme.muted, size: 10) }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).disabled(!hasWork)
                .help(hasWork ? (folded ? "Show this turn's work" : "Fold this turn's work away") : "")
                // The latest turn failed or was stopped: its message again.
                if !model.terminal, it.turn == (model.state.turn ?? 0), !model.state.busy,
                   let again = chatRetry(model.t.list, turn: it.turn) {
                    Button { model.retry(it.turn) } label: {
                        HStack(spacing: 3) {
                            LucideIcon("rotate-ccw", color: Theme.accent, size: 11)
                            Text("Retry").font(.chatMeta(size: 12)).foregroundStyle(Theme.accent)
                        }
                    }
                    .buttonStyle(.plain)
                    .help("Send “\(again.text.prefix(60))” again\(again.files.isEmpty ? "" : ", its files with it")")
                }
                if !(e.checkpoint ?? "").isEmpty, !model.terminal {
                    Button { openInPanel(turn: it.turn, path: nil) } label: {
                        Text("· Review Changes").font(.chatMeta(size: 12)).foregroundStyle(Theme.text2).contentShape(Rectangle())
                    }
                    .buttonStyle(.plain).help("What this turn changed, file by file, beside the chat")
                }
                if let tasks = chatTurnTasks(model.t.todosByTurn[it.turn].map { [$0] } ?? [], turn: it.turn) {
                    let key = "tasks:\(it.turn)"
                    Button {
                        if model.opened.contains(key) { model.opened.remove(key) } else { model.opened.insert(key) }
                    } label: {
                        HStack(spacing: 4) {
                            Text("· " + tasks.label).font(.chatMeta(size: 12)).foregroundStyle(Theme.text2)
                            LucideIcon(model.opened.contains(key) ? "chevron-down" : "chevron-right", color: Theme.muted, size: 10)
                        }
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain).help("The agent's task list for this turn")
                }
                Spacer(minLength: 8)
            }
            if let tasks = chatTurnTasks(model.t.todosByTurn[it.turn].map { [$0] } ?? [], turn: it.turn), model.opened.contains("tasks:\(it.turn)") {
                TaskList(todos: tasks.todos, live: false)
            }
            Line().stroke(Theme.line, style: StrokeStyle(lineWidth: 1, dash: [4, 3])).frame(height: 1)
        }
        .padding(.top, 2)
    }

    struct Line: Shape {
        func path(in r: CGRect) -> Path {
            var p = Path()
            p.move(to: CGPoint(x: 0, y: r.midY))
            p.addLine(to: CGPoint(x: r.maxX, y: r.midY))
            return p
        }
    }

    /// A run of work as one faint line — "Worked for 3m 12s · read 6
    /// files · ran 4 commands" — that pulses while a call runs, is ticked
    /// when it is done, and opens to a line for each call.
    func work(_ w: ChatWork) -> some View {
        let id = "work:" + w.id
        let open = model.opened.contains(id) || w.running
        return VStack(alignment: .leading, spacing: 2) {
            Button {
                if model.opened.contains(id) { model.opened.remove(id) } else { model.opened.insert(id) }
            } label: {
                HStack(spacing: 6) {
                    // Done and nothing failed: ticked first, as board 18 has it.
                    if !w.running, w.failed == 0 { LucideIcon("check", color: Theme.muted, size: 11) }
                    TimelineView(.periodic(from: .now, by: 1)) { ctx in
                        Text(w.summary(now: ctx.date)).font(.chatMeta(size: ChatType.meta)).foregroundStyle(w.running ? Theme.text2 : Theme.muted).lineLimit(1)
                    }
                    .modifier(Pulse(on: w.running))
                    if !w.running, w.failed > 0 {
                        Text("· \(w.failed) failed").font(.chatMeta(size: 12)).foregroundStyle(Theme.err)
                    }
                    LucideIcon("chevron-right", color: Theme.muted, size: 10).rotationEffect(.degrees(open ? 90 : 0))
                    Spacer(minLength: 0)
                }
                .padding(.vertical, 3)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if open {
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(w.items) { it in callRow(it) }
                }
                .padding(.leading, 2)
            }
        }
    }

    /// A turn's subagents as one card: each one's state, what it is doing
    /// and for how long; a click shows its own steps. Open while any runs,
    /// one line once all are done.
    func agents(_ g: ChatAgents) -> some View {
        let id = "agents:" + g.id
        let open = g.running || model.opened.contains(id)
        return VStack(alignment: .leading, spacing: 0) {
            Button {
                // Open while they work; folding is for once they are done.
                guard !g.running else { return }
                if model.opened.contains(id) { model.opened.remove(id) } else { model.opened.insert(id) }
            } label: {
                HStack(spacing: 8) {
                    // As board 19: a ring turning while any works, the
                    // count in bold, and at the right their time and tokens.
                    if g.running {
                        RingSpinner(size: 11)
                    } else {
                        LucideIcon("bot", color: Theme.muted, size: 13)
                    }
                    TimelineView(.periodic(from: .now, by: 1)) { ctx in
                        let parts = g.summary(now: ctx.date).components(separatedBy: " · ")
                        HStack(spacing: 8) {
                            (Text(parts.first ?? "").font(.chatMeta(size: 12.5, weight: .semibold)).foregroundColor(Theme.text)
                                + Text(parts.dropFirst().map { " · " + $0 }.joined()).font(.chatMeta(size: 12.5)).foregroundColor(Theme.text2))
                                .lineLimit(1)
                            Spacer(minLength: 0)
                            // Once done the summary says how long ("done in
                            // 29s"), so only the tokens are left to say.
                            if g.running, let took = g.took(now: ctx.date) {
                                Text(took).font(.chatCode(size: 11)).foregroundStyle(Theme.muted)
                            } else if !g.running, g.tokens > 0 {
                                Text(humanCount(g.tokens) + " tok").font(.chatCode(size: 11)).foregroundStyle(Theme.muted)
                            }
                        }
                    }
                    if !g.running { LucideIcon("chevron-right", color: Theme.muted, size: 10).rotationEffect(.degrees(open ? 90 : 0)) }
                }
                .padding(.horizontal, 12).padding(.vertical, 9)
                .background(Theme.side)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if open {
                ForEach(g.agents) { a in
                    Rectangle().fill(Theme.line).frame(height: 1)
                    agentRow(a)
                }
            }
        }
        .background(RoundedRectangle(cornerRadius: 11).fill(Theme.window))
        .clipShape(RoundedRectangle(cornerRadius: 11))
        .overlay(RoundedRectangle(cornerRadius: 11).stroke(Theme.line))
        .overlay(alignment: .bottomLeading) {
            if g.running {
                Text("Each runs in its own context; click one for its steps. esc stops them all.")
                    .font(.chatMeta(size: 12)).foregroundStyle(Theme.muted)
                    .offset(y: 22)
            }
        }
        .padding(.bottom, g.running ? 22 : 0)
    }

    func agentRow(_ a: ChatAgent) -> some View {
        let id = "agent:" + a.id
        let open = model.opened.contains(id)
        return VStack(alignment: .leading, spacing: 0) {
            Button {
                if open { model.opened.remove(id) } else { model.opened.insert(id) }
            } label: {
                HStack(alignment: .top, spacing: 9) {
                    Group {
                        if a.running {
                            RingSpinner(size: 11)
                        } else if a.failed {
                            Text("✕").font(.chatMeta(size: 13, weight: .semibold)).foregroundStyle(Theme.err)
                        } else {
                            Text("✓").font(.chatMeta(size: 14, weight: .semibold)).foregroundStyle(Theme.ok)
                        }
                    }
                    .frame(width: 18, height: 18)
                    // Its name, and under it what it is doing or found.
                    VStack(alignment: .leading, spacing: 2) {
                        Text(a.item.text ?? chatToolLine(a.item).target).font(.chatMeta(size: 13.5, weight: .medium)).foregroundStyle(Theme.text)
                            .lineLimit(1)
                        Text(a.doing).font(.chatMeta(size: 12.5)).foregroundStyle(Theme.text2)
                            .lineLimit(1).truncationMode(.tail)
                    }
                    Spacer(minLength: 6)
                    TimelineView(.periodic(from: .now, by: 1)) { ctx in
                        Text(agentTook(a, now: ctx.date)).font(.chatCode(size: 11)).foregroundStyle(Theme.muted)
                    }
                    .padding(.top, 2)
                }
                .padding(.horizontal, 12).padding(.vertical, 9)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain).disabled(a.steps.isEmpty)
            .help(a.steps.isEmpty ? "" : (open ? "Hide its steps" : "Show its steps"))
            if open {
                // Its steps under a rule, as board 19 draws them.
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(a.steps.filter { $0.kind == "tool" || $0.kind == "reasoning" }) { st in
                        agentStep(st)
                    }
                }
                .padding(.leading, 10)
                .overlay(alignment: .leading) { Rectangle().fill(Theme.line).frame(width: 2) }
                .padding(.leading, 39).padding(.trailing, 12).padding(.bottom, 9).padding(.top, -2)
            }
        }
    }

    /// One of a subagent's steps: "✓ Read billing/client.go"; a command
    /// with its badge, and what it printed in a well.
    @ViewBuilder func agentStep(_ it: ChatItem) -> some View {
        let tool = it.tool ?? ChatToolCall()
        let (verb, target) = chatToolLine(it)
        if it.kind == "reasoning" {
            stepMark(it, Text("Thought").font(.chatMeta(size: 12)).foregroundColor(Theme.text2))
        } else if tool.kind == "execute" {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text((tool.name ?? "run").uppercased()).font(.chatCode(size: 10.5, weight: .semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 6).padding(.vertical, 2)
                        .background(RoundedRectangle(cornerRadius: 5).fill(it.running ? Theme.work : (tool.status == "failed" ? Theme.err : Theme.text)))
                    Text(target).font(.chatCode(size: 11.5)).foregroundStyle(it.running ? Theme.work : Theme.text2)
                        .lineLimit(1).truncationMode(.middle)
                }
                if case let tail = chatOutputTail(tool.output ?? "", lines: it.running ? 2 : 1), !tail.isEmpty {
                    Text(tail).font(.chatCode(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 8).padding(.vertical, 5)
                        // Board 19's grey, on a light theme or a dark one.
                        .background(RoundedRectangle(cornerRadius: 6).fill(Theme.text.opacity(0.045)))
                }
            }
        } else {
            stepMark(it, Text(verb + " ").font(.chatMeta(size: 12)).foregroundColor(Theme.text2)
                + Text(target).font(.chatCode(size: 11.5)).foregroundColor(Theme.text2))
        }
    }

    func stepMark(_ it: ChatItem, _ text: Text) -> some View {
        HStack(spacing: 5) {
            if it.running { RingSpinner(size: 9) } else if it.tool?.status == "failed" {
                Text("✕").font(.chatMeta(size: 12)).foregroundStyle(Theme.err)
            } else {
                Text("✓").font(.chatMeta(size: 12)).foregroundStyle(Theme.text2)
            }
            text.lineLimit(1).truncationMode(.middle)
        }
    }

    func agentTook(_ a: ChatAgent, now: Date) -> String { a.took(now: now) }

    /// One call on one line: its icon, a faint verb, what it acted on,
    /// and at the right how long it took; its output a click away.
    func callRow(_ it: ChatItem) -> some View {
        let tool = it.tool
        let (verb, target) = chatToolLine(it)
        let failed = tool?.status == "failed"
        let running = it.running
        let out = model.outputs[it.id] ?? (it.kind == "reasoning" ? it.text : tool?.output) ?? ""
        // [chat] thinking = "shown" opens thinking unless it was closed:
        // opened then holds the rows flipped from how they start.
        let starts = Theme.chat.thinkingShown && it.kind == "reasoning"
        let open = model.opened.contains(it.id) != starts
        return VStack(alignment: .leading, spacing: 4) {
            Button {
                if model.opened.contains(it.id) { model.opened.remove(it.id) } else if open || !out.isEmpty { model.opened.insert(it.id) }
            } label: {
                HStack(spacing: 8) {
                    if running {
                        ProgressView().controlSize(.mini).frame(width: 14)
                    } else {
                        LucideIcon(toolIcon(it), color: failed ? Theme.err.opacity(0.7) : Theme.muted, size: 13).frame(width: 14)
                    }
                    Text(verb).font(.chatMeta(size: 13)).foregroundStyle(Theme.muted)
                    if !target.isEmpty {
                        Text(target).font(.chatMeta(size: 13)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
                    }
                    if it.endedAs == "agent_ended" {
                        Text("ended with the agent").font(.chatMeta(size: 12)).foregroundStyle(Theme.muted)
                    } else if failed {
                        Text("failed").font(.chatMeta(size: 12)).foregroundStyle(Theme.err)
                    }
                    Spacer(minLength: 6)
                    if let s = tool?.started, let e = tool?.ended, e > s {
                        Text(chatDuration(e.timeIntervalSince(s))).font(.chatMeta(size: 12).monospacedDigit()).foregroundStyle(Theme.muted)
                    }
                    if !out.isEmpty {
                        LucideIcon("chevron-right", color: Theme.muted, size: 10).rotationEffect(.degrees(open ? 90 : 0))
                    }
                }
                .frame(minHeight: 26)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if running, !open, it.kind != "reasoning", case let tail = chatOutputTail(out), !tail.isEmpty {
                // Its output as it comes: the newest lines, folded away
                // once it ends (a click shows all of it then).
                Text(tail)
                    .font(.chatMeta(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2)
                    .lineLimit(6).truncationMode(.head)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 8).padding(.vertical, 5)
                    .background(RoundedRectangle(cornerRadius: 7).fill(Theme.raise.opacity(0.7)))
                    .padding(.leading, 22)
                    .transition(.opacity)
            }
            if open, !out.isEmpty {
                ScrollView {
                    Text(out.count > 20000 ? String(out.suffix(20000)) : out)
                        .font(.chatMeta(size: 12, design: .monospaced)).foregroundStyle(Theme.text2)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(8)
                }
                .frame(maxHeight: 256)
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
                .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
                .padding(.leading, 22)
                if tool?.more == true, model.outputs[it.id] == nil {
                    Button("Show all \(ByteCountFormatter.string(fromByteCount: tool?.outputSize ?? 0, countStyle: .file))") { model.fetchOutput(it) }
                        .buttonStyle(.link).font(.chatMeta(size: 12)).padding(.leading, 22)
                }
            }
        }
    }

    func toolIcon(_ it: ChatItem) -> String {
        if it.kind == "reasoning" { return "lightbulb" }
        switch it.tool?.kind {
        case "read": return "file-text"
        case "edit": return "pencil"
        case "execute": return "terminal"
        case "search": return "search"
        case "fetch": return "globe"
        case "subagent": return "bot"
        default: return "wrench"
        }
    }

    /// An approval or question already answered or ended: one line.
    func settledAsk(_ it: ChatItem) -> some View {
        HStack(spacing: 6) {
            LucideIcon(it.kind == "question" ? "message-circle-question" : "shield-check", color: Theme.muted, size: 11)
            Text(it.approval?.title ?? it.question?.questions.first?.question ?? "Asked")
                .font(.chatMeta(size: 12)).foregroundStyle(Theme.text2).lineLimit(1)
            if let s = chatAnswered(it) {
                Text("· " + s).font(.chatMeta(size: 11.5)).foregroundStyle(Theme.muted)
            }
        }
    }

    /// The agent ended: why, and that the next message starts it again.
    func ended(_ st: ChatSessionState) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(st.stop == "too_old" ? "This agent cannot be spoken to as a chat here" : "The agent ended")
                .font(.chat(size: 12.5, weight: .semibold)).foregroundStyle(Theme.err)
            if let e = st.error, !e.isEmpty {
                Text(e).font(.chat(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2).textSelection(.enabled).lineLimit(8)
            }
            if st.stop != "too_old" {
                Text("The conversation is kept: the next message starts it again.").font(.chat(size: 11.5)).foregroundStyle(Theme.muted)
            }
            HStack {
                if let a = st.agent {
                    Button("Open in Terminal Instead") { store.startTerminalSession(of: model.key, agent: a, session: st.session) }
                }
                Button("Show Its Log") { store.chatTerminals.insert(model.key) }
            }
            .controlSize(.small)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.err.opacity(0.07)))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.err.opacity(0.25)))
    }

    // MARK: needs you

    @ViewBuilder
    func pinned(_ st: ChatSessionState) -> some View {
        if let q = model.screenQuestion {
            ScreenQuestionCard(question: q, model: model)
                .background(RoundedRectangle(cornerRadius: 12).fill(Theme.spot.opacity(0.06)))
                .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.spot.opacity(0.45)))
        } else if let it = model.t.waiting.first(where: { $0.kind != "plan" }) {
            let tint = it.kind == "question" ? Theme.spot : Theme.warn
            Group {
                if it.kind == "question", let q = it.question {
                    QuestionPanel(item: it, ask: q, model: model)
                } else if let a = it.approval {
                    ApprovalCard(item: it, ask: a, model: model)
                }
            }
            .background(RoundedRectangle(cornerRadius: 12).fill(tint.opacity(0.07)))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(tint.opacity(0.4)))
        }
    }

    // MARK: the queue

    func queue(_ st: ChatSessionState) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            if st.paused == true {
                HStack(spacing: 6) {
                    LucideIcon("pause", color: Theme.spot, size: 11)
                    Text("The queue is paused" + ((st.pausedWhy ?? "").isEmpty ? "" : ": " + (st.pausedWhy ?? "")))
                        .font(.chat(size: 12)).foregroundStyle(Theme.text2)
                    Spacer()
                    Button("Resume") { model.queue("chat.queue.resume") }.controlSize(.small)
                }
                .padding(.horizontal, 12).padding(.vertical, 4)
            }
            ForEach(Array(model.t.queue.enumerated()), id: \.element.id) { i, q in
                HStack(spacing: 8) {
                    Text("Queued").font(.chat(size: 10.5, weight: .semibold)).foregroundStyle(Theme.muted)
                        .padding(.horizontal, 6).padding(.vertical, 1).background(Capsule().fill(Theme.raise))
                    if model.editing == q.id {
                        TextField("", text: $model.editText).textFieldStyle(.roundedBorder).font(.chat(size: 12.5))
                            .onSubmit {
                                model.queue("chat.queue.edit", q.id, text: model.editText)
                                model.editing = nil
                            }
                    } else {
                        Text(q.text).font(.chat(size: 12.5)).foregroundStyle(Theme.text).lineLimit(2)
                        if let by = q.by, !by.isEmpty, by != "Mac" {
                            Text("· \(by)").font(.chat(size: 11.5)).foregroundStyle(Theme.muted)
                        }
                    }
                    Spacer(minLength: 4)
                    Button { model.editing = q.id; model.editText = q.text } label: { LucideIcon("pencil", size: 11) }
                        .buttonStyle(.plain).help("Edit")
                    Button { model.queue("chat.queue.move", q.id, delta: -1) } label: { LucideIcon("arrow-up", size: 11) }
                        .buttonStyle(.plain).disabled(i == 0).help("Move up")
                    Button { model.queue("chat.queue.move", q.id, delta: 1) } label: { LucideIcon("arrow-down", size: 11) }
                        .buttonStyle(.plain).disabled(i == model.t.queue.count - 1).help("Move down")
                    Button { model.queue("chat.queue.move", q.id, delta: -1000) } label: { LucideIcon("chevrons-up", size: 11) }
                        .buttonStyle(.plain).disabled(i == 0).help("Send next")
                    Button { model.queue("chat.queue.drop", q.id) } label: { LucideIcon("x", size: 11) }
                        .buttonStyle(.plain).help("Drop")
                }
                .foregroundStyle(Theme.text2)
                .padding(.horizontal, 12).padding(.vertical, 6)
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise.opacity(0.6)))
            }
        }
    }

    // MARK: the composer

    /// The mock's composer: a rounded box, the text at the top and the
    /// pills that set what the agent runs with along its foot, the
    /// context meter and send at its right; the keys and the agent's
    /// version under it.
    func composer(_ st: ChatSessionState) -> some View {
        let empty = model.draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && model.files.isEmpty
        return VStack(alignment: .leading, spacing: 5) {
            if let m = model.menu { ChatMenuList(menu: m, model: model) }
            VStack(alignment: .leading, spacing: 8) {
                if !model.files.isEmpty {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(model.files, id: \.self) { f in
                                HStack(spacing: 4) {
                                    if chatIsImage(f), unkey(model.key).machine == "local", ChatPicture.image(f) != nil {
                                        ChatPictureThumb(path: f, height: 22)
                                    } else {
                                        Image(systemName: model.pastes[f] != nil ? "doc.plaintext" : "paperclip").font(.system(size: 10)).foregroundStyle(Theme.muted)
                                    }
                                    if let text = model.pastes[f] {
                                        Text("Pasted text · \(chatSize(text.utf8.count))").font(.chat(size: 12)).foregroundStyle(Theme.text).lineLimit(1)
                                        Button("As Text") { model.unpaste(f) }
                                            .buttonStyle(.link).font(.chat(size: 11)).help("Put it back in the box as text")
                                    } else {
                                        Text((f as NSString).lastPathComponent).font(.chat(size: 12)).foregroundStyle(Theme.text).lineLimit(1)
                                    }
                                    Button { model.files.removeAll { $0 == f }; model.pastes.removeValue(forKey: f) } label: { LucideIcon("x", color: Theme.muted, size: 9) }
                                        .buttonStyle(.plain).help("Take it off")
                                }
                                .padding(.horizontal, 7).padding(.vertical, 3)
                                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.raise))
                                .help(f)
                            }
                        }
                    }
                }
                ChatInput(text: $model.draft, placeholder: placeholder(st),
                          onSend: { model.send(command: NSEvent.modifierFlags.contains(.command)) },
                          onEscape: {
                              if model.menu != nil { model.menu = nil; return true }
                              guard st.busy else { return false }
                              model.stop()
                              return true
                          },
                          onCursor: { text, at in model.cursorMoved(text, at) },
                          onPicker: { k in k == .editLast ? editLast() : (model.menuKey(k) || model.pinnedKey(k)) },
                          onPasteFiles: { urls in model.files += urls.filter(\.isFileURL).map(\.path).filter { !model.files.contains($0) } },
                          onPasteImage: { model.pasteImage($0) },
                          onPasteText: { model.pasteText($0) },
                          onMake: { model.input = $0 })
                    .frame(minHeight: 36, maxHeight: 160).fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 4)
                HStack(spacing: 6) {
                    attachButton
                    pills(st)
                    Spacer(minLength: 6)
                    if let c = st.context, c > 0 {
                        ZStack {
                            Circle().stroke(Theme.line, lineWidth: 2.5)
                            Circle().trim(from: 0, to: min(c, 1)).stroke(c > 0.8 ? Theme.err : Theme.accent, style: StrokeStyle(lineWidth: 2.5, lineCap: .round))
                                .rotationEffect(.degrees(-90))
                        }
                        .frame(width: 14, height: 14)
                        .help("Context: \(Int(c * 100))% used")
                    }
                    sendOrStop(st, empty: empty)
                }
            }
            .padding(.horizontal, 8).padding(.top, 8).padding(.bottom, 7)
            .background(RoundedRectangle(cornerRadius: 12).fill(Theme.window))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line2))
            .shadow(color: .black.opacity(0.04), radius: 3, y: 1)
            HStack(spacing: 12) {
                if !model.note.isEmpty {
                    Text(model.note).font(.chat(size: 11)).foregroundStyle(Theme.text2).lineLimit(2)
                } else {
                    keyHint("⏎", model.terminal ? (st.busy ? "send when it is free" : "send") : st.busy ? (store.chatFollowUp == "steer" && st.caps?.steer == true ? "steer" : "queue") : "send")
                    if st.busy, st.caps?.steer == true { keyHint("⌘⏎", store.chatFollowUp == "steer" ? "queue" : "steer") }
                    keyHint("⇧⏎", "newline")
                    if st.busy { keyHint("esc", "stop") }
                    keyHint("⌘⇧J", model.terminal ? "its terminal" : "terminal")
                }
                Spacer(minLength: 6)
                Text(versionLine(st)).font(.chat(size: 11)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.tail)
            }
            .padding(.horizontal, 4)
        }
    }

    /// + : files on the message, by their paths — this Mac's files, so
    /// only for an agent on this Mac; a remote one cannot read them there.
    var attachButton: some View {
        let local = model.machine == "local"
        return Button {
            let panel = NSOpenPanel()
            panel.allowsMultipleSelection = true
            panel.canChooseDirectories = false
            panel.directoryURL = store.pane(model.key)?.cwd.map { URL(fileURLWithPath: $0) }
            if panel.runModal() == .OK {
                model.files = chatAddFiles(model.files, panel.urls.map(\.path))
            }
        } label: {
            Image(systemName: "plus").font(.system(size: 12, weight: .medium)).foregroundStyle(local ? Theme.text2 : Theme.muted.opacity(0.5))
                .frame(width: 24, height: 24).contentShape(Rectangle())
        }
        .buttonStyle(.plain).disabled(!local)
        .help(local ? "Attach files" : "Attaching files reaches an agent on this Mac only, for now")
    }

    /// One button: the arrow sends what is written; with nothing written
    /// while the agent works it is Stop (a filled square), and red Force
    /// stop once the server says the agent did not stop.
    @ViewBuilder
    func sendOrStop(_ st: ChatSessionState, empty: Bool) -> some View {
        if empty, st.busy {
            let force = st.unresponsive == true
            Button { model.stop() } label: {
                HStack(spacing: 5) {
                    Image(systemName: "square.fill").font(.system(size: 9)).foregroundStyle(Color.white)
                    if force { Text("Force stop").font(.chat(size: 12, weight: .semibold)).foregroundStyle(Color.white) }
                }
                .frame(minWidth: 26, minHeight: 26).padding(.horizontal, force ? 9 : 0)
                .background(Capsule().fill(force ? Theme.err : Theme.text))
            }
            .buttonStyle(.plain)
            .help(force ? "It has not stopped: Force stop ends its process; the conversation is kept and resumes on the next message"
                  : "Stop the agent (esc)")
        } else {
            Button { model.send(command: false) } label: {
                Image(systemName: "arrow.up").font(.system(size: 12, weight: .bold)).foregroundStyle(Color.white)
                    .frame(width: 26, height: 26)
                    .background(Circle().fill(empty ? Theme.muted.opacity(0.45) : Theme.accent))
            }
            .buttonStyle(.plain).disabled(empty)
            .help(st.busy ? sendHint(st) : "Send (⏎)")
        }
    }

    func keyHint(_ key: String, _ what: String) -> some View {
        HStack(spacing: 4) {
            Text(key).font(.chat(size: 10.5, design: .monospaced)).foregroundStyle(Theme.text2)
            Text(what).font(.chat(size: 11)).foregroundStyle(Theme.muted)
        }
    }

    func versionLine(_ st: ChatSessionState) -> String {
        var parts: [String] = []
        if let a = st.agent { parts.append(a + ((st.version ?? "").isEmpty ? "" : " " + (st.version ?? ""))) }
        if let s = st.session, !s.isEmpty { parts.append("session " + String(s.prefix(8)) + "…") }
        return parts.joined(separator: " · ")
    }

    /// Model, effort, plan and permission: each set where the agent can
    /// change it, and left off where it cannot — never faked. Each menu
    /// ticks what is chosen now, and the permission pill takes the mode's
    /// colour, so what the agent may do unasked shows at a glance.
    @ViewBuilder
    func pills(_ st: ChatSessionState) -> some View {
        if !model.terminal, let a = st.agent { agentPill(a) }
        if model.terminal {
            // A Terminal session's model, plan mode and permissions are its
            // own interface's: the way to them here is a Chat session.
            if store.canContinueAsChat(model.key) {
                let waits = store.terminalAfterTurn.contains(model.key)
                Button { store.continueAsChat(model.key) } label: {
                    pill(waits ? "Chat After This Turn" : "Continue as Chat", icon: "message-square", menu: false)
                }
                .buttonStyle(.plain)
                .help(waits ? "It continues as a chat when this turn ends; click to stay in its terminal"
                            : "The same conversation as a Chat session: steering, a queue, plan mode, approvals as cards. Its terminal closes, after the turn if it is working")
            } else if let why = store.chatUnsupportedReason(model.key) {
                Button { store.say(why, .err) } label: {
                    pill("Chat Not Supported", icon: "message-square", menu: false).opacity(0.45)
                }
                .buttonStyle(.plain)
                .help(why)
            } else {
                Text("Typed into its terminal").font(.chat(size: 12)).foregroundStyle(Theme.muted)
            }
        } else if let perms = st.caps?.permissions, !perms.isEmpty {
            let current = st.permission ?? "ask"
            Menu {
                Picker("Permissions", selection: Binding(get: { current }, set: { model.set(permission: $0) })) {
                    ForEach(chatPermissions.filter { perms.contains($0.id) }, id: \.id) { p in
                        Text(chatPermissionTitle(p.id) + " — " + chatPermissionDetail(p.id)).tag(p.id)
                    }
                }
                .pickerStyle(.inline).labelsHidden()
            } label: {
                let tone = permissionTone(current)
                pill(chatPermissionLabel(current), icon: current == "ask" ? "shield-check" : current == "full" ? "shield-alert" : "shield",
                     tint: tone, menu: true, quiet: current == "full")
            }
            .menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
            .help("What the agent may do without asking: \(chatPermissionDetail(current))")
        }
        if st.caps?.plan == true {
            Button { model.set(plan: !(st.plan ?? false)) } label: {
                pill("Plan", icon: "map", tint: st.plan == true ? Theme.accent : nil, filled: st.plan == true)
            }
            .buttonStyle(.plain).help(st.plan == true ? "In plan mode: it proposes before it builds" : "Plan mode: it proposes a plan before building")
        }
        if let models = st.caps?.models, !models.isEmpty, st.caps?.setModel == true {
            Menu {
                Picker("Model", selection: Binding(get: { st.model ?? "" }, set: { model.set(model: $0) })) {
                    ForEach(models, id: \.self) { m in Text(m).tag(m) }
                }
                .pickerStyle(.inline).labelsHidden()
            } label: { pill(st.model ?? "Model", menu: true) }
            .menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
            .help("The model, for the next turn")
        } else if let m = st.model, !m.isEmpty {
            pill(m)
        }
        if let efforts = st.caps?.efforts, !efforts.isEmpty {
            Menu {
                Picker("Effort", selection: Binding(get: { st.effort ?? "" }, set: { model.set(effort: $0) })) {
                    ForEach(efforts, id: \.self) { e in Text(e).tag(e) }
                }
                .pickerStyle(.inline).labelsHidden()
            } label: { pill("effort " + (st.effort ?? "default"), menu: true) }
            .menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
        }
    }

    /// The permission pill's colour: the more the agent may do unasked,
    /// the warmer.
    func permissionTone(_ p: String) -> Color? {
        switch p {
        case "accept_edits": return Theme.accent
        case "auto": return Theme.warn
        case "full": return Theme.full
        default: return Theme.ok
        }
    }

    func pill(_ s: String, icon: String? = nil, tint: Color? = nil, filled: Bool = false, menu: Bool = false, quiet: Bool = false) -> some View {
        HStack(spacing: 4) {
            if let icon { LucideIcon(icon, color: tint ?? Theme.text2, size: 11) }
            Text(s).font(.chat(size: 12, weight: tint != nil && !quiet ? .medium : .regular)).foregroundStyle(tint ?? Theme.text)
            if menu { LucideIcon("chevron-down", color: Theme.muted, size: 9) }
        }
        .padding(.horizontal, 8).padding(.vertical, 3)
        // quiet: Full access, told apart by its fill rather than its colour (board 23, B).
        .background(RoundedRectangle(cornerRadius: 6).fill(quiet ? Theme.fullTint : filled ? (tint ?? Theme.accent).opacity(0.12) : Theme.window))
        .overlay(RoundedRectangle(cornerRadius: 6).stroke(tint.map { $0.opacity(quiet ? 0.22 : filled ? 0.55 : 0.35) } ?? Theme.line))
        // A pill is its words whole: in a narrow chat the row is the one to
        // give, not Plan's text (it went blank beside the git panel).
        .fixedSize()
    }

    /// The agent it runs, and the others the conversation could go to.
    func agentPill(_ a: String) -> some View {
        let m = model.machine
        let targets = chatSwitchTargets(store.agentStatus[m] ?? [], current: a)
        let canSwitch = store.canSwitchAgents(on: m)
        return Menu {
            Section("Carry This Conversation To") {
                ForEach(targets, id: \.name) { t in
                    if t.current {
                        Button("✓ \(t.title) — this one") {}.disabled(true)
                    } else if let why = t.why {
                        Button("\(t.title) — \(why)") {}.disabled(true)
                    } else {
                        Button("\(t.title) — \(t.detail)") { model.switchTo(t.name) }.disabled(!canSwitch || model.move != nil)
                    }
                }
            }
            if !canSwitch { Text("conch on \(store.label(m)) can't switch agents: reload its server") }
            if targets.count <= 1 { Text("No other agent here can carry it as a chat") }
        } label: {
            HStack(spacing: 5) {
                Mark(agent: a)
                Text(store.agentTitle(a)).font(.chat(size: 12, weight: .medium)).foregroundStyle(Theme.text)
                LucideIcon("chevron-down", color: Theme.muted, size: 9)
            }
            .padding(.horizontal, 8).padding(.vertical, 3)
            .background(RoundedRectangle(cornerRadius: 6).fill(Theme.window))
            .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.line))
        }
        .menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
        .help("Carry this conversation to another agent, when this turn ends")
        .onAppear { if (store.agentStatus[m] ?? []).isEmpty { store.checkAgents(on: m) } }
    }

    func placeholder(_ st: ChatSessionState) -> String {
        // The pane's agent is known before the chat has loaded, and the
        // text view takes its placeholder once, when it is made.
        let who = st.label ?? store.pane(model.key)?.agent.map { store.agentTitle($0.name) } ?? "the agent"
        // / for its commands, said only where it has some to offer.
        let slash = (st.caps?.commands ?? []).isEmpty ? "" : ", / for its commands"
        switch st.state {
        case "working", "blocked": return "Queue a message for \(who)\(slash)"
        case "ended": return "Write to start \(who) again"
        default: return "Ask \(who) anything\(slash)"
        }
    }

    func sendHint(_ st: ChatSessionState) -> String {
        let steerFirst = store.chatFollowUp == "steer"
        guard st.caps?.steer == true else {
            return "⏎ queue · \(st.caps?.why?["steer"] ?? "it cannot be steered")"
        }
        return steerFirst ? "⏎ steer the turn · ⌘⏎ queue" : "⏎ queue · ⌘⏎ steer the turn"
    }
}

// MARK: - rows

/// A message of the person's: a bubble at the right, its time and Copy
/// under it while the pointer is over it, as Orca's has them.
struct UserBubble: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let squared: Bool
    /// The pane is on this Mac, so its files can be read here and a
    /// picture shown; on another machine they are fetched through its conch.
    var local = true
    var machine = "local"
    var fetch: ((String, @escaping (Int64, Int64) -> Void) async throws -> URL)?
    let clock: (Date) -> String
    let copy: (String) -> Void
    /// Edit from here; nil where the session cannot (a Terminal session).
    var edit: (() -> Void)?
    /// The agents its question can be put to too (Ask Another Agent).
    var asks: [AgentAvailability] = []
    var ask: (String) -> Void = { _ in }
    @State private var hover = false

    var body: some View {
        let _ = look
        HStack {
            Spacer(minLength: 60)
            VStack(alignment: .trailing, spacing: 3) {
                Text(item.text ?? "").font(.chat(size: 13)).foregroundStyle(Theme.text).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 14).padding(.vertical, 10)
                    .background(RoundedRectangle(cornerRadius: squared ? 6 : 12).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: squared ? 6 : 12).stroke(Theme.line.opacity(0.6)))
                if !(item.files ?? []).isEmpty {
                    let files = item.files ?? []
                    let pictures = local ? files.filter { chatIsImage($0) && ChatPicture.image($0) != nil } : []
                    if !pictures.isEmpty {
                        HStack(spacing: 6) {
                            ForEach(pictures, id: \.self) { f in ChatPictureThumb(path: f, height: 110, gallery: pictures) }
                        }
                    }
                    let played = local ? files.compactMap { f in
                        chatMedia(in: f, cwd: nil, home: NSHomeDirectory()).first { ($0.kind == .video || $0.kind == .audio) && $0.path == f }
                    } : []
                    ForEach(played, id: \.path) { m in ChatMediaPlayer(media: m) }
                    // On another machine: its pictures fetched from there.
                    let remote = !local && fetch != nil ? files.filter(chatIsImage) : []
                    if let fetch, !remote.isEmpty {
                        HStack(spacing: 6) {
                            ForEach(remote, id: \.self) { f in RemoteChatMedia(machine: machine, media: ChatMedia(path: f, kind: .image), fetch: fetch) }
                        }
                    }
                    let named = files.filter { f in !pictures.contains(f) && !remote.contains(f) && !played.contains { $0.path == f } }
                    if !named.isEmpty {
                        HStack(spacing: 4) {
                            ForEach(named, id: \.self) { f in
                                Label((f as NSString).lastPathComponent, systemImage: "paperclip")
                                    .font(.chat(size: 11)).foregroundStyle(Theme.text2).lineLimit(1)
                            }
                        }
                    }
                }
                // What the message itself links to or names.
                if !(item.text ?? "").isEmpty {
                    ChatReplyMedia(item: item, cwd: nil, local: local, machine: machine, fetch: fetch)
                        .frame(maxWidth: 480, alignment: .trailing)
                }
                HStack(spacing: 8) {
                    if item.meta?["steer"] == "true" {
                        Text("steered into the turn").font(.chat(size: 11)).foregroundStyle(Theme.muted)
                    }
                    if let t = item.time { Text(clock(t)).font(.chat(size: 11).monospacedDigit()).foregroundStyle(Theme.muted) }
                    if let edit { HoverButton(icon: "pencil", label: "Edit from here", help: "Take it back to this message, and change it") { edit() } }
                    if !asks.isEmpty {
                        Menu {
                            ForEach(asks, id: \.name) { a in
                                Button(a.label ?? a.name) { ask(a.name) }
                            }
                        } label: {
                            HStack(spacing: 3) {
                                Image(systemName: "arrow.triangle.branch").font(.system(size: 10))
                                Text("Ask Another Agent").font(.chat(size: 11))
                            }
                        }
                        .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
                        .foregroundStyle(Theme.text2)
                        .help("The same question to another agent too, on a branch of its own from the files before it; the two side by side")
                    }
                    HoverButton(icon: "copy", label: nil, help: "Copy") { copy(item.text ?? "") }
                }
                .frame(height: 18)
                .opacity(hover || item.meta?["steer"] == "true" ? 1 : 0)
            }
            .frame(maxWidth: 580, alignment: .trailing)
        }
        .contentShape(Rectangle())
        .onHover { h in withAnimation(.easeOut(duration: 0.12)) { hover = h } }
        .contextMenu { Button("Copy") { copy(item.text ?? "") } }
    }
}

/// The agent's reply: plain text, Copy under it — always on the latest,
/// on the others while the pointer is over them.
struct ReplyText: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let latest: Bool
    let copy: (String) -> Void
    /// Fork from here, and why it cannot be where it cannot.
    var fork: (() -> Void)?
    var forkWhy: String?
    @State private var hover = false

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 2) {
            MarkdownView(text: item.text ?? "", chat: true).frame(maxWidth: .infinity, alignment: .leading)
                .opacity(item.partial == true ? 0.85 : 1)
            if item.partial != true {
                HStack(spacing: 2) {
                    HoverButton(icon: "copy", label: nil, help: "Copy") { copy(item.text ?? "") }
                    if let fork {
                        HoverButton(icon: "git-fork", label: "Fork from here", help: forkWhy.map { "Cannot fork here: \($0)" } ?? "A new Chat session on a new branch, from this reply") { fork() }
                            .disabled(forkWhy != nil).opacity(forkWhy == nil ? 1 : 0.45)
                    }
                }
                    .frame(height: 20)
                    .opacity(latest || hover ? 1 : 0)
            }
        }
        .contentShape(Rectangle())
        .onHover { h in withAnimation(.easeOut(duration: 0.12)) { hover = h } }
        .contextMenu { Button("Copy") { copy(item.text ?? "") } }
    }
}

/// A small faint button that darkens under the pointer.
struct HoverButton: View {
    @Environment(\.conchTheme) private var look
    let icon: String
    let label: String?
    let help: String
    let action: () -> Void
    @State private var hover = false

    var body: some View {
        let _ = look
        Button(action: action) {
            HStack(spacing: 3) {
                LucideIcon(icon, color: hover ? Theme.text : Theme.muted, size: 11)
                if let label { Text(label).font(.chatMeta(size: 12)).foregroundStyle(hover ? Theme.text : Theme.muted) }
            }
            .padding(.horizontal, 4).padding(.vertical, 2)
            .background(RoundedRectangle(cornerRadius: 5).fill(hover ? Theme.raise : .clear))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain).help(help)
        .onHover { hover = $0 }
    }
}

/// Live work breathes, as Orca's does; still work does not.
struct Pulse: ViewModifier {
    let on: Bool
    @State private var dim = false

    func body(content: Content) -> some View {
        content
            .opacity(on && dim ? 0.45 : 1)
            .onAppear { start() }
            .onChange(of: on) { _ in start() }
    }

    func start() {
        guard on else { dim = false; return }
        withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) { dim = true }
    }
}

// MARK: - the / and @ menus

/// The menu over the composer: each choice's icon, name and what it does,
/// the one the arrows are on shaded; a click chooses it.
struct ChatMenuList: View {
    @Environment(\.conchTheme) private var look
    let menu: AgentChatSession.Menu
    @ObservedObject var model: AgentChatSession

    var menuTitle: String {
        switch menu.token.kind {
        case .slash: return "COMMANDS"
        case .at: return "FILES AND SESSIONS"
        case .skill: return "SKILLS"
        case .pr: return "PULL REQUESTS"
        }
    }

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 1) {
            Text(menuTitle)
                .font(.chat(size: 10, weight: .semibold)).tracking(0.6).foregroundStyle(Theme.muted)
                .padding(.horizontal, 10).padding(.top, 7).padding(.bottom, 3)
            ForEach(Array(menu.items.enumerated()), id: \.element.id) { i, it in
                Button { model.choose(it) } label: {
                    HStack(spacing: 9) {
                        LucideIcon(it.icon, color: Theme.muted, size: 13).frame(width: 16)
                        Text(it.title).font(.chat(size: 13, weight: i == menu.selected ? .medium : .regular)).foregroundStyle(Theme.text).lineLimit(1)
                        Text(it.detail).font(.chat(size: 12)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.middle)
                        Spacer(minLength: 0)
                        if i == menu.selected { Text("⏎").font(.chat(size: 11)).foregroundStyle(Theme.muted) }
                    }
                    .padding(.horizontal, 10).padding(.vertical, 5)
                    .background(RoundedRectangle(cornerRadius: 6).fill(i == menu.selected ? Theme.raise : .clear))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
            if let note = menu.note, menu.items.isEmpty {
                Text(note).font(.chat(size: 12)).foregroundStyle(Theme.muted).padding(.horizontal, 10).padding(.vertical, 6)
            } else if menu.items.isEmpty {
                Text("Looking…").font(.chat(size: 12)).foregroundStyle(Theme.muted).padding(.horizontal, 10).padding(.vertical, 6)
            }
        }
        .padding(.bottom, 5)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.window))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line2))
        .shadow(color: .black.opacity(0.08), radius: 8, y: 3)
    }
}

// MARK: - a Terminal session

/// A Terminal session's chat beside its terminal in a workbench: its
/// header, then the chat.
struct BenchAgentChat: View {
    @ObservedObject var store: Store
    let pane: String

    var body: some View {
        let p = store.pane(pane)
        let focused = store.layout.focused == chatKey(pane)
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                if let a = p?.agent { Mark(agent: a.name) }
                Text(p?.agent.map { agentDisplayName($0.name) } ?? "Agent").font(.chat(size: 12, weight: .semibold)).foregroundStyle(Theme.text)
                if let b = p?.branch, !b.isEmpty {
                    Text(b).font(.chat(size: 11, design: .monospaced)).foregroundStyle(Theme.text2).lineLimit(1)
                        .padding(.horizontal, 6).padding(.vertical, 1).background(RoundedRectangle(cornerRadius: 5).fill(Theme.raise))
                }
                Spacer(minLength: 4)
                Pill.state(p?.agent?.state)
                if store.layout.current?.benchAgent == pane {
                    ChatTerminalSwitch(store: store, chat: true)
                }
            }
            .padding(.horizontal, 10).frame(height: 30)
            .background(Theme.paneHeader)
            .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
            if p == nil {
                Text("This agent has ended. Its conversation is saved: open it from Sessions to resume.")
                    .font(.chat(size: 12)).foregroundStyle(Theme.muted).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                AgentChatView(store: store, model: store.agentChat(for: pane))
            }
        }
        .background(Theme.window)
        .clipShape(RoundedRectangle(cornerRadius: CGFloat(Theme.style.corner)))
        .modifier(CardFrame(focused: focused))
        .contentShape(Rectangle())
        .onTapGesture { store.focus(chatKey(pane)) }
    }
}

/// What a Terminal session's agent asks on its screen, drawn as the
/// chat's question: its choices answered with the agent's own keys.
struct ScreenQuestionCard: View {
    @Environment(\.conchTheme) private var look
    let question: Question
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 0) {
            Text(question.text.isEmpty ? "It asks" : question.text)
                .font(.chat(size: 14, weight: .semibold)).foregroundStyle(Theme.text)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 14).padding(.vertical, 11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Theme.accent.opacity(0.09))
            VStack(alignment: .leading, spacing: 2) {
                ForEach(Array(question.choices.enumerated()), id: \.offset) { j, c in
                    Button { model.store.answer(model.key, question, c) } label: {
                        HStack(spacing: 9) {
                            Text(c.choice).font(.chat(size: 12, design: .monospaced)).foregroundStyle(Theme.muted).frame(minWidth: 14)
                            Text(c.label).font(.chat(size: 13, weight: c.default == true ? .medium : .regular)).foregroundStyle(Theme.text)
                            Spacer(minLength: 0)
                        }
                        .padding(.horizontal, 8).padding(.vertical, 6)
                        .background(RoundedRectangle(cornerRadius: 7).fill(model.cursor == j ? Theme.raise : .clear))
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(8)
            Text("↑↓ choose · ⏎ pick — answered with its own keys, in its terminal")
                .font(.chat(size: 11)).foregroundStyle(Theme.muted)
                .padding(.horizontal, 14).padding(.bottom, 10)
        }
    }
}

// MARK: - finding and keeping place

/// "New", before what came while the reader was scrolled back.
struct NewDivider: View {
    @Environment(\.conchTheme) private var look

    var body: some View {
        let _ = look
        HStack(spacing: 8) {
            Text("NEW").font(.chat(size: 10, weight: .semibold)).tracking(0.6).foregroundStyle(Theme.accent)
            Rectangle().fill(Theme.accent.opacity(0.5)).frame(height: 1)
        }
        .transition(.opacity)
    }
}

/// A row Find in chat found: tinted, and the one shown more so.
struct FoundMark: ViewModifier {
    @Environment(\.conchTheme) private var look
    let state: Int // 0 none, 1 a match, 2 the match shown

    func body(content: Content) -> some View {
        let _ = look
        content
            .padding(state == 0 ? 0 : 4)
            .background(RoundedRectangle(cornerRadius: 8).fill(state == 0 ? .clear : Theme.warn.opacity(state == 2 ? 0.16 : 0.07)))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(state == 2 ? Theme.warn.opacity(0.6) : .clear))
            .padding(state == 0 ? 0 : -4)
    }
}

/// The round, frosted way back to the end of the chat, with a dot when
/// something new has come.
struct JumpToLatest: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var follow: FollowState
    let new: Bool
    let action: () -> Void

    var body: some View {
        let _ = look
        if !follow.atBottom {
            Button(action: action) {
                Image(systemName: "arrow.down").font(.system(size: 13, weight: .semibold)).foregroundStyle(Theme.text)
                    .frame(width: 32, height: 32)
                    .background(Circle().fill(.ultraThinMaterial))
                    .overlay(Circle().stroke(Theme.line2))
                    .overlay(alignment: .topTrailing) {
                        if new { Circle().fill(Theme.accent).frame(width: 8, height: 8).offset(x: 1, y: -1) }
                    }
                    .shadow(color: .black.opacity(0.12), radius: 4, y: 2)
            }
            .buttonStyle(.plain).padding(.bottom, 10)
            .help(new ? "Jump to the latest — something new came" : "Jump to the latest")
            .transition(.opacity)
        }
    }
}

/// Find in chat: ⌘F in a Chat session, ⌘G and ⇧⌘G or the arrows to step
/// through the rows that have it, esc to close.
struct ChatFindBar: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var model: AgentChatSession
    @FocusState private var typing: Bool

    var body: some View {
        let _ = look
        HStack(spacing: 6) {
            LucideIcon("search", color: Theme.muted, size: 12)
            TextField("Find in chat", text: $model.findQuery)
                .textFieldStyle(.plain).font(.chat(size: 12)).frame(width: 170)
                .focused($typing)
                .onSubmit { model.findNext(back: true); typing = true }
                .onExitCommand { close() }
            if !model.findQuery.trimmingCharacters(in: .whitespaces).isEmpty {
                Text(model.findHits.isEmpty ? "No results" : "\(model.findAt + 1) of \(model.findHits.count)")
                    .font(.chat(size: 11).monospacedDigit()).foregroundStyle(model.findHits.isEmpty ? Theme.err : Theme.muted)
            }
            Button { model.findNext(back: true) } label: { LucideIcon("chevron-up", size: 12) }
                .buttonStyle(.plain).help("Older (⌘G)").disabled(model.findHits.isEmpty)
            Button { model.findNext(back: false) } label: { LucideIcon("chevron-down", size: 12) }
                .buttonStyle(.plain).help("Newer (⇧⌘G)").disabled(model.findHits.isEmpty)
            Button { close() } label: { LucideIcon("x", size: 12) }.buttonStyle(.plain).help("Close (esc)")
        }
        .foregroundStyle(Theme.text2)
        .padding(.horizontal, 10).padding(.vertical, 6)
        .background(RoundedRectangle(cornerRadius: 8).fill(.regularMaterial))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line2))
        .shadow(color: .black.opacity(0.1), radius: 6, y: 2)
        .onAppear {
            typing = true
            // The newest match first, as a terminal's find starts — or the
            // one it was opened at.
            if let id = model.findFrom, let i = model.findIndex(of: id) {
                model.findAt = i
            } else if !model.findHits.isEmpty {
                model.findAt = model.findHits.count - 1
            }
            model.findFrom = nil
        }
    }

    func close() {
        model.findOpen = false
        model.findQuery = ""
    }
}

// MARK: - cards

/// An edit: its path and counts, the first hunk with line numbers, and the
/// rest a click away.
struct DiffCard: View {
    @Environment(\.conchTheme) private var look
    let diff: ChatFileDiff
    /// The checkout's root, to name the file from it.
    var root: String?
    /// Opens the file in the git panel, this turn's diff.
    var open: (() -> Void)?
    @State private var all = false

    var body: some View {
        let _ = look
        let hunks = diff.hunks ?? []
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 9) {
                // As board 18's EDIT card: its kind, the path in mono, the count.
                Text(diff.created == true ? "NEW" : "EDIT").font(.chatCode(size: ChatType.badge, weight: .semibold)).tracking(0.2)
                    .foregroundStyle(Theme.window)
                    .padding(.horizontal, 7).padding(.vertical, 2)
                    .background(RoundedRectangle(cornerRadius: 5).fill(Theme.text2))
                Text(chatRelativePath(diff.path, root: root)).font(.chatCode(size: ChatType.code)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.head)
                    .help(diff.path)
                HStack(spacing: 4) {
                    Text("+\(diff.added)").foregroundStyle(Theme.ok)
                    Text("−\(diff.removed)").foregroundStyle(diff.removed > 0 ? Theme.err : Theme.muted)
                }
                .font(.chatCode(size: 11.5))
                .padding(.horizontal, 7).padding(.vertical, 2)
                .background(RoundedRectangle(cornerRadius: 5).fill(Theme.ok.opacity(0.1)))
                Spacer()
                if let open {
                    Button("Open in Panel", action: open).buttonStyle(.plain).font(.chat(size: 11.5)).foregroundStyle(Theme.spot)
                        .help("This turn's changes beside the chat")
                }
                Button("Copy") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(hunks.joined(), forType: .string)
                }
                .buttonStyle(.plain).font(.chat(size: 11.5)).foregroundStyle(Theme.text2)
            }
            .padding(.horizontal, 12).padding(.vertical, 8)
            .background(Theme.raise)
            Rectangle().fill(Theme.line).frame(height: 1)
            ForEach(Array((all ? hunks : Array(hunks.prefix(1))).enumerated()), id: \.offset) { _, h in
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(Array(diffLines(h).prefix(all ? 400 : 12).enumerated()), id: \.offset) { _, l in
                        HStack(spacing: 0) {
                            Text(l.number.map(String.init) ?? "").frame(width: 38, alignment: .trailing).padding(.trailing, 10)
                                .foregroundStyle(Theme.muted)
                            Text(l.mark).frame(width: 14, alignment: .leading).foregroundStyle(l.mark == "+" ? Theme.ok : l.mark == "-" ? Theme.err : Theme.muted)
                            Text(l.text.isEmpty ? " " : l.text).foregroundStyle(Theme.text).lineLimit(1)
                            Spacer(minLength: 0)
                        }
                        .font(.chatCode(size: 12.5))
                        .padding(.vertical, 1)
                        .background(l.mark == "+" ? Theme.ok.opacity(0.1) : l.mark == "-" ? Theme.err.opacity(0.1) : .clear)
                    }
                }
                .padding(.vertical, 4)
            }
            if hunks.count > 1, !all {
                Button("⋯ \(hunks.count - 1) more hunk\(hunks.count == 2 ? "" : "s")") { all = true }
                    .buttonStyle(.plain).font(.chat(size: 11.5, design: .monospaced)).foregroundStyle(Theme.muted)
                    .padding(.leading, 62).padding(.bottom, 8)
            }
        }
        .textSelection(.enabled)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.window))
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
    }

    struct DiffLine { var number: Int?; var mark: String; var text: String }

    /// A hunk's lines with the number each has: the new file's for a line
    /// kept or added, the old one's for a line taken out.
    func diffLines(_ hunk: String) -> [DiffLine] {
        var old = 0, new = 0
        var out: [DiffLine] = []
        for raw in hunk.split(separator: "\n", omittingEmptySubsequences: false) {
            let l = String(raw)
            if l.hasPrefix("@@") {
                let nums = l.split(separator: " ")
                if nums.count > 2 {
                    old = Int(nums[1].dropFirst().split(separator: ",").first ?? "") ?? 0
                    new = Int(nums[2].dropFirst().split(separator: ",").first ?? "") ?? 0
                }
                continue
            }
            if l.isEmpty { continue }
            let mark = String(l.prefix(1)), text = String(l.dropFirst())
            switch mark {
            case "+": out.append(DiffLine(number: new, mark: "+", text: text)); new += 1
            case "-": out.append(DiffLine(number: old, mark: "-", text: text)); old += 1
            default: out.append(DiffLine(number: new, mark: " ", text: text)); old += 1; new += 1
            }
        }
        return out
    }
}

/// A command the agent ran, as board 18 draws it: its kind as a badge,
/// the command after a $, how it ended and how long it took; the output
/// a click away — open already when it failed, with the lines that say
/// why in red — and its newest lines while it runs.
struct CommandCard: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        let tool = item.tool ?? ChatToolCall()
        let failed = tool.status == "failed"
        let running = item.running
        let raw = model.outputs[item.id] ?? tool.output ?? ""
        let out = chatCommandOutput(raw)
        // A failure opens with its output; anything else on a click.
        let open = !out.isEmpty && (failed ? !model.opened.contains(item.id) : model.opened.contains(item.id))
        VStack(alignment: .leading, spacing: 0) {
            Button {
                if model.opened.contains(item.id) { model.opened.remove(item.id) } else { model.opened.insert(item.id) }
            } label: {
                HStack(spacing: 9) {
                    Text(badge(tool)).font(.chatCode(size: ChatType.badge, weight: .semibold)).tracking(0.2)
                        .foregroundStyle(Theme.window)
                        .padding(.horizontal, 7).padding(.vertical, 2)
                        .background(RoundedRectangle(cornerRadius: 5).fill(Theme.text))
                    HStack(spacing: 6) {
                        Text("$").foregroundStyle(Theme.spot)
                        Text(chatToolLine(item).target).foregroundStyle(Theme.text)
                    }
                    .font(.chatCode(size: ChatType.code)).lineLimit(1).truncationMode(.tail)
                    .help(chatToolLine(item).target)
                    Spacer(minLength: 8)
                    TimelineView(.periodic(from: .now, by: 1)) { ctx in
                        let st = chatCommandStatus(tool, now: ctx.date)
                        Text(st.text).font(.chatCode(size: 11.5).monospacedDigit())
                            .foregroundStyle(tone(st.tone, plain: Theme.text2))
                            .padding(.horizontal, 7).padding(.vertical, 2)
                            .background(RoundedRectangle(cornerRadius: 5).fill(tone(st.tone, plain: Theme.text2).opacity(0.1)))
                    }
                    if !out.isEmpty, !running {
                        LucideIcon("chevron-right", color: Theme.muted, size: 10).rotationEffect(.degrees(open ? 90 : 0))
                    }
                }
                .padding(.horizontal, 12).padding(.vertical, 8)
                .background(Theme.raise)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if running, case let tail = chatOutputTail(raw), !tail.isEmpty {
                Rectangle().fill(Theme.line).frame(height: 1)
                lines(tail).padding(.horizontal, 14).padding(.vertical, 8)
            } else if open {
                Rectangle().fill(Theme.line).frame(height: 1)
                ScrollView {
                    lines(out.count > 20000 ? String(out.suffix(20000)) : out)
                        .textSelection(.enabled)
                        .padding(.horizontal, 14).padding(.vertical, 10)
                }
                .frame(maxHeight: 280)
                if tool.more == true, model.outputs[item.id] == nil {
                    Button("Show all \(ByteCountFormatter.string(fromByteCount: tool.outputSize ?? 0, countStyle: .file))") { model.fetchOutput(item) }
                        .buttonStyle(.link).font(.chatMeta(size: 12)).padding(.horizontal, 14).padding(.bottom, 8)
                }
            }
        }
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.window))
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
    }

    /// The tool's own name as the badge: BASH for Claude Code, SHELL for Codex.
    func badge(_ t: ChatToolCall) -> String {
        let n = (t.name ?? "").trimmingCharacters(in: .whitespaces)
        return n.isEmpty || n.count > 10 ? "RUN" : n.uppercased()
    }

    func tone(_ t: ChatOutputTone, plain: Color) -> Color {
        switch t {
        case .fail: return Theme.err
        case .pass: return Theme.ok
        case .plain: return plain
        }
    }

    /// The output a line at a time, each in its tone.
    func lines(_ s: String) -> some View {
        let ls = s.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        return VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(ls.enumerated()), id: \.offset) { _, l in
                Text(l.isEmpty ? " " : l).font(.chatCode(size: 12.5)).foregroundStyle(tone(chatOutputTone(l), plain: Theme.text2))
                    .lineSpacing(CGFloat(ChatType.spacing(size: 12.5, lineHeight: 1.6)))
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// A task list as Claude Code's terminal draws it: ✓ done, ◐ the one it
/// is on (pulsing while it works), ○ to do.
struct TaskList: View {
    @Environment(\.conchTheme) private var look
    let todos: [ChatTodo]
    let live: Bool

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 3) {
            ForEach(Array(todos.enumerated()), id: \.offset) { _, t in
                HStack(spacing: 8) {
                    switch t.status {
                    case "completed": Text("✓").foregroundStyle(Theme.ok)
                    case "in_progress": Text("◐").foregroundStyle(Theme.spot).modifier(Pulse(on: live))
                    default: Text("○").foregroundStyle(Theme.muted)
                    }
                    Text(t.text)
                        .foregroundStyle(t.status == "completed" ? Theme.muted : t.status == "in_progress" ? Theme.text : Theme.text2)
                        .strikethrough(t.status == "completed" && live)
                        .fontWeight(t.status == "in_progress" ? .medium : .regular)
                        .lineLimit(2)
                }
                .font(.chat(size: 12.5))
            }
        }
        .padding(.leading, 6)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// ✻ turning, in the agent's colour: it is working.
/// Board 19's spinner: a ring in the working colour, its top darker.
struct RingSpinner: View {
    @Environment(\.conchTheme) private var look
    var size: CGFloat = 11
    @State private var turn = false

    var body: some View {
        let _ = look
        return ZStack {
            Circle().stroke(Theme.work.opacity(0.18), lineWidth: 2)
            Circle().trim(from: 0, to: 0.25).stroke(Theme.work, style: StrokeStyle(lineWidth: 2, lineCap: .round))
        }
        .frame(width: size, height: size)
        .rotationEffect(.degrees(turn ? 360 : 0))
        .onAppear { withAnimation(.linear(duration: 0.9).repeatForever(autoreverses: false)) { turn = true } }
        .accessibilityHidden(true)
    }
}

struct Spinner: View {
    let color: Color
    var size: CGFloat = 14
    var still = false
    @State private var turn = false

    var body: some View {
        Text("✻").font(.system(size: size, weight: .semibold)).foregroundStyle(color)
            .rotationEffect(.degrees(turn ? 360 : 0))
            .onAppear {
                guard !still else { return }
                withAnimation(.linear(duration: 2.4).repeatForever(autoreverses: false)) { turn = true }
            }
            .accessibilityHidden(true)
    }
}

/// The line over the box while a turn runs: what the agent is doing now,
/// for how long, and its task list under it.
struct LiveLine: View {
    @Environment(\.conchTheme) private var look
    let live: ChatLive
    let color: Color
    let waiting: Bool

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 9) {
                Spinner(color: color, still: waiting)
                Text(live.doing).font(.chat(size: 13.5, weight: .medium)).foregroundStyle(Theme.text)
                    .lineLimit(1).truncationMode(.middle)
                TimelineView(.periodic(from: .now, by: 1)) { ctx in
                    Text(tail(ctx.date)).font(.chat(size: 12.5)).foregroundStyle(Theme.muted).lineLimit(1)
                }
                Spacer(minLength: 0)
            }
            if !live.todos.isEmpty { TaskList(todos: live.todos, live: true) }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 2)
    }

    func tail(_ now: Date) -> String {
        var parts: [String] = []
        if let s = live.since { parts.append(chatDuration(now.timeIntervalSince(s))) }
        parts.append(waiting ? "answer below" : "esc to stop")
        return "· " + parts.joined(separator: " · ")
    }
}

/// An approval, as Orca draws one: a shield and what it wants to do, the
/// command, why it asks, and the choices — Allow on ⏎, the arrows moving
/// the highlight, Deny taking the composer's text as the reason, and Stop
/// for the whole turn.
struct ApprovalCard: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let ask: ChatApprovalAsk
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        let reason = model.draft.trimmingCharacters(in: .whitespacesAndNewlines)
        VStack(alignment: .leading, spacing: 0) {
            // As board 18: who it waits for, then exactly what it wants to run.
            HStack(spacing: 7) {
                Circle().fill(Theme.warn).frame(width: 7, height: 7)
                Text("WAITING FOR YOU").font(.chatMeta(size: 11, weight: .semibold)).tracking(0.9).foregroundStyle(Theme.warn)
            }
            if let d = ask.detail, !d.isEmpty {
                HStack(alignment: .firstTextBaseline, spacing: 9) {
                    Text(tool.uppercased()).font(.chatCode(size: ChatType.badge, weight: .semibold)).tracking(0.2)
                        .foregroundStyle(Theme.window)
                        .padding(.horizontal, 7).padding(.vertical, 2)
                        .background(RoundedRectangle(cornerRadius: 5).fill(Theme.text))
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        if command { Text("$").foregroundStyle(Theme.spot) }
                        Text(d).foregroundStyle(Theme.text).lineLimit(6).textSelection(.enabled)
                    }
                    .font(.chatCode(size: 13.5))
                }
                .padding(.top, 10)
            } else {
                Text(title).font(.chat(size: 13, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(2).padding(.top, 10)
            }
            if let w = ask.why, !w.isEmpty {
                Text(w).font(.chatMeta(size: ChatType.meta)).foregroundStyle(Theme.muted).padding(.top, 6)
            }
            HStack(spacing: 8) {
                ForEach(Array(ask.options.enumerated()), id: \.element.id) { i, o in
                    let on = model.cursor == i
                    Button {
                        model.answer(item, ChatAnswer(option: o.id, reason: !o.allows && !reason.isEmpty ? reason : nil))
                        if !o.allows, !reason.isEmpty { model.draft = "" }
                    } label: {
                        HStack(spacing: 5) {
                            if let r = o.rule, o.kind == "allow_always", reason.isEmpty || o.allows {
                                Text("Always allow")
                                // A rule can be a whole command: one line, its middle cut.
                                Text(r).font(.chatCode(size: 11.5)).foregroundStyle(i == 0 ? Theme.window.opacity(0.8) : Theme.muted)
                                    .lineLimit(1).truncationMode(.middle).frame(maxWidth: 220, alignment: .leading)
                            } else {
                                Text(label(o, reason: reason))
                            }
                            if i == 0 { Text("⏎").font(.chatMeta(size: 11)).opacity(0.7) }
                        }
                        .font(.chatMeta(size: 13, weight: .medium))
                        .foregroundStyle(i == 0 ? Theme.window : Theme.text)
                        .padding(.horizontal, 14).padding(.vertical, 7)
                        .background(RoundedRectangle(cornerRadius: 8).fill(i == 0 ? Theme.text : Theme.window))
                        .overlay(RoundedRectangle(cornerRadius: 8).stroke(on ? Theme.spot : i == 0 ? Theme.text : Theme.line, lineWidth: on ? 2 : 1))
                    }
                    .buttonStyle(.plain)
                    .help(o.rule.map { "Allows \($0) from now on" } ?? o.label)
                }
                Spacer(minLength: 6)
                Button { model.stop() } label: {
                    Text("Stop").font(.chatMeta(size: 12.5)).foregroundStyle(Theme.text2)
                        .padding(.horizontal, 10).padding(.vertical, 6)
                }
                .buttonStyle(.plain).help("Stop the turn")
            }
            .padding(.top, 12)
            Text("↑↓ choose · ⏎ pick" + (reason.isEmpty ? " · text in the box below goes with Deny as the reason" : ""))
                .font(.chatMeta(size: 11)).foregroundStyle(Theme.muted).padding(.top, 8)
        }
        .padding(.horizontal, 16).padding(.vertical, 14)
    }

    /// The tool asking, from its title: "Bash" of "Bash git push".
    var tool: String {
        let t = ask.title.trimmingCharacters(in: .whitespaces)
        if let d = ask.detail, !d.isEmpty, t.hasSuffix(d) {
            let name = t.dropLast(d.count).trimmingCharacters(in: .whitespaces)
            if !name.isEmpty, name.count <= 12 { return name }
        }
        return "Tool"
    }

    /// A command to run is shown after a $, as its card would show it.
    var command: Bool { ["bash", "shell", "exec", "execute"].contains(tool.lowercased()) }

    /// "Allow Bash?" with the command beneath, rather than the command twice.
    var title: String {
        let t = ask.title.trimmingCharacters(in: .whitespaces)
        if let d = ask.detail, !d.isEmpty, t.hasSuffix(d) {
            let tool = t.dropLast(d.count).trimmingCharacters(in: .whitespaces)
            if !tool.isEmpty { return "Allow \(tool)?" }
        }
        return t
    }

    func label(_ o: ChatOption, reason: String) -> String {
        if let r = o.rule, o.kind == "allow_always" { return "Always allow \(r)" }
        if !o.allows, !reason.isEmpty { return "Deny and say why" }
        return o.label
    }
}

/// Questions, as Orca draws them: the question in a band at the top with
/// "1 of 3" and arrows between them, the choices as rows the arrows move
/// over, a field for an answer of one's own, and Skip, Back and Submit.
struct QuestionPanel: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let ask: ChatQuestionAsk
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        let qs = ask.questions
        let i = min(model.tab, max(qs.count - 1, 0))
        let last = i == qs.count - 1
        VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                VStack(alignment: .leading, spacing: 2) {
                    if let h = qs[safe: i]?.header, !h.isEmpty {
                        Text(h.uppercased()).font(.chat(size: 10, weight: .semibold)).tracking(0.5).foregroundStyle(Theme.muted)
                    }
                    Text(qs[safe: i]?.question ?? "").font(.chat(size: 15, weight: .semibold)).foregroundStyle(Theme.text)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Spacer(minLength: 8)
                if qs.count > 1 {
                    if model.answered(i) {
                        HStack(spacing: 3) { LucideIcon("check", color: Theme.ok, size: 11); Text("Answered") }
                            .font(.chat(size: 11)).foregroundStyle(Theme.ok)
                    }
                    Text("\(i + 1) of \(qs.count)").font(.chat(size: 12).monospacedDigit()).foregroundStyle(Theme.muted)
                    Button { model.tab = max(i - 1, 0); model.cursor = 0 } label: { LucideIcon("chevron-left", color: Theme.text2, size: 12) }
                        .buttonStyle(.plain).disabled(i == 0).help("Previous question (←)")
                    Button { model.tab = min(i + 1, qs.count - 1); model.cursor = 0 } label: { LucideIcon("chevron-right", color: Theme.text2, size: 12) }
                        .buttonStyle(.plain).disabled(last).help("Next question (→)")
                }
            }
            .padding(.horizontal, 14).padding(.vertical, 11)
            .background(Theme.accent.opacity(0.09))
            VStack(alignment: .leading, spacing: 2) {
                if let q = qs[safe: i] {
                    ForEach(Array((q.options ?? []).enumerated()), id: \.offset) { j, o in
                        let picked = model.picks[i]?.contains(o.label) == true
                        let on = model.cursor == j
                        Button {
                            model.cursor = j
                            var set = model.picks[i] ?? []
                            if q.multi == true {
                                if picked { set.remove(o.label) } else { set.insert(o.label) }
                            } else {
                                set = picked ? [] : [o.label]
                            }
                            model.picks[i] = set
                        } label: {
                            HStack(alignment: .top, spacing: 9) {
                                LucideIcon(q.multi == true ? (picked ? "square-check" : "square") : (picked ? "circle-dot" : "circle"),
                                           color: picked ? Theme.accent : Theme.muted, size: 14).padding(.top, 1)
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(o.label).font(.chat(size: 13, weight: picked ? .medium : .regular)).foregroundStyle(Theme.text)
                                    if let d = o.description, !d.isEmpty { Text(d).font(.chat(size: 12)).foregroundStyle(Theme.muted) }
                                }
                                Spacer(minLength: 0)
                            }
                            .padding(.horizontal, 8).padding(.vertical, 6)
                            .background(RoundedRectangle(cornerRadius: 7).fill(on ? Theme.raise : .clear))
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                    TextField("Type your answer", text: Binding(get: { model.other[i] ?? "" }, set: { model.other[i] = $0 }))
                        .textFieldStyle(.roundedBorder).font(.chat(size: 13))
                        .padding(.horizontal, 6).padding(.top, 6)
                        .onSubmit { model.pick(question: i, of: qs) }
                }
            }
            .padding(.horizontal, 8).padding(.vertical, 8)
            HStack(spacing: 8) {
                if i > 0 {
                    Button("Back") { model.tab = i - 1; model.cursor = 0 }.controlSize(.small)
                }
                Text("↑↓ choose · ⏎ pick" + (qs.count > 1 ? " · ←→ questions · ⌘⏎ submit all" : ""))
                    .font(.chat(size: 11)).foregroundStyle(Theme.muted).lineLimit(1)
                Spacer(minLength: 6)
                Button(qs.count > 1 ? "Skip and Submit" : "Skip") {
                    if qs.count > 1 { model.submit(item, qs) } else { model.answer(item, ChatAnswer(skipped: true)) }
                }
                .controlSize(.small)
                Button {
                    if last { model.submit(item, qs) } else { model.tab = i + 1; model.cursor = 0 }
                } label: { Text(last ? "Submit ↵" : "Next ↵").font(.chat(size: 12, weight: .semibold)) }
                    .buttonStyle(.borderedProminent).controlSize(.small)
            }
            .padding(.horizontal, 14).padding(.bottom, 11)
        }
    }
}

extension Array {
    subscript(safe i: Int) -> Element? { indices.contains(i) ? self[i] : nil }
}

/// A proposed plan: its text, and Build it with a permission, or Keep
/// planning.
struct PlanCard: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                LucideIcon("map", color: Theme.spot, size: 12)
                Text("Proposed plan").font(.chat(size: 12, weight: .semibold)).foregroundStyle(Theme.text)
                Spacer()
                Button("Copy") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(item.text ?? "", forType: .string)
                }
                .buttonStyle(.link).font(.chat(size: 11))
            }
            MarkdownView(text: item.text ?? "", chat: true)
            if item.waiting {
                HStack(spacing: 8) {
                    Menu("Build It") {
                        ForEach(chatPlanBuild, id: \.id) { b in
                            Button("Build It · \(b.label)") { model.answer(item, ChatAnswer(option: b.id)) }
                        }
                    }
                    .fixedSize()
                    Button("Keep Planning") {
                        let why = model.draft.trimmingCharacters(in: .whitespacesAndNewlines)
                        model.draft = ""
                        model.answer(item, ChatAnswer(option: chatPlanKeep, reason: why.isEmpty ? nil : why))
                    }
                    .help("What is in the box below goes with it")
                }
                .controlSize(.small)
            } else if let s = chatAnswered(item) {
                Text(s).font(.chat(size: 11)).foregroundStyle(Theme.muted)
            }
        }
        .padding(10)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.spot.opacity(0.05)))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.spot.opacity(0.35)))
    }
}

// MARK: - opening as one kind or the other

extension Store {
    /// Whether a new session of agent opens as a Chat session on machine:
    /// its setting there ([agents.opens_as]), the other way round when the
    /// menu was chosen with ⌥ held. Asked for and impossible — no protocol
    /// conch speaks, or an older conch there — it opens in a terminal, and
    /// says why.
    func opensAsChat(_ agent: String, on machine: String, flip: Bool) -> Bool {
        let av = (agentStatus[machine] ?? agents[machine] ?? []).first { $0.name == agent }
        let want = (av?.opensAsChat ?? false) != flip
        guard want else { return false }
        if conns[machine]?.hello?.capabilities?.contains(chatCapability) != true {
            say("conch on \(label(machine)) has no Chat sessions; upgrade it (conch machine upgrade). Started in a terminal", .err)
            return false
        }
        if (av?.chat ?? "").isEmpty {
            say((av?.noChat ?? "\(agentTitle(agent)) cannot open as a chat") + ". Started in a terminal", .err)
            return false
        }
        return true
    }

    /// Why pane k's agent cannot be a chat at all — no protocol conch
    /// speaks — for the greyed-out Chat option; nil when it can, when the
    /// pane is no agent's, or while its machine's agents are not known.
    func chatUnsupportedReason(_ k: String) -> String? {
        let m = unkey(k).machine
        guard let p = pane(k), p.chat != true, let a = p.agent,
              let av = (agentStatus[m] ?? agents[m])?.first(where: { $0.name == a.name }) else { return nil }
        return chatUnsupported(title: agentTitle(a.name), chat: av.chat, noChat: av.noChat)
    }

    /// Whether pane k's agent could be continued as a Chat session: one
    /// conch speaks the protocol of, in a conversation it has named, on a
    /// machine with Chat sessions.
    func canContinueAsChat(_ k: String) -> Bool {
        let m = unkey(k).machine
        guard let p = pane(k), p.chat != true, let a = p.agent, !(a.sessionID ?? "").isEmpty,
              conns[m]?.hello?.capabilities?.contains(chatCapability) == true else { return false }
        return !(((agentStatus[m] ?? agents[m] ?? []).first { $0.name == a.name })?.chat ?? "").isEmpty
    }

    /// Continue as Chat / Continue in Terminal: the same conversation —
    /// Claude Code's session, Codex's thread, an ACP agent's
    /// session/load — opened the other way in a new pane, which takes the
    /// old one's place; the old one is closed, so two programs never write
    /// one conversation.
    /// inPlace: the new pane takes the old one's place in its tab, as ⌘⇧J
    /// does; otherwise it opens in front, as the menu's Continue does.
    func continueOtherKind(_ k: String, inPlace: Bool = false) {
        let (m, id) = unkey(k)
        guard let c = conns[m], let p = pane(k) else { return }
        let toChat = p.chat != true
        let session = toChat ? p.agent?.sessionID : agentChats[k]?.state.session
        guard let agent = p.agent?.name ?? agentChats[k]?.state.agent, let session, !session.isEmpty else {
            say("It has not said which conversation it is in yet; try again once it has answered", .err)
            return
        }
        Task {
            do {
                let n: PaneInfo
                if toChat {
                    struct Create: Encodable {
                        var agent: String; var cwd: String?; var chat: Bool; var chat_resume: String; var cols: Int?; var rows: Int?
                    }
                    let size = newPaneSize()
                    n = try await c.call("pane.create", Create(agent: agent, cwd: p.cwd, chat: true, chat_resume: session,
                                                              cols: size?.cols, rows: size?.rows), as: PaneInfo.self)
                } else {
                    struct Ref: Encodable { var agent: String; var id: String; var dir: String? }
                    n = try await c.call("session.resume", Ref(agent: agent, id: session, dir: p.cwd), as: PaneInfo.self)
                }
                // Under the name it had: a chat would title itself from
                // the first message it reads, which may be any message.
                if let name = continuedName(p), name != n.displayName {
                    struct R: Encodable { var id: String; var name: String }
                    try? await c.call("pane.rename", R(id: n.id, name: name))
                }
                snapshots[m, default: Snapshot()].upsert(n)
                joinWorkspace(machine: m, pane: n)
                if inPlace, layout.tab(showing: k) != nil {
                    layout.replace(k, with: key(m, n.id))
                    terminalHasKeyboard = !toChat
                } else {
                    layout.open(key(m, n.id))
                }
                try? await c.call("pane.close", PaneRefParams(id: id))
                say(toChat ? "Continued as a chat" : "Continued in its terminal")
            } catch {
                say("Could not continue it: \(error)", .err)
            }
        }
    }

    /// Open in Terminal instead: the agent in its own terminal, on the
    /// conversation the chat had where there was one.
    func startTerminalSession(of k: String, agent: String, session: String?) {
        let m = unkey(k).machine
        if let s = session, !s.isEmpty, pane(k) != nil {
            continueOtherKind(k)
            return
        }
        newPane(machine: m, cwd: pane(k)?.cwd, inProject: pane(k)?.projectID != nil, agent: agent)
    }
}

// MARK: - Settings › Agents

/// Open new sessions as: Terminal or Chat for each agent on this Mac
/// ([agents.opens_as]); Chat is dimmed, and says why, for an agent with
/// no protocol conch speaks. ⌥ in an agent menu opens the other kind.
struct OpensAsCard: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var model: SettingsModel
    let section: SettingsSection
    let field: SettingsField

    var body: some View {
        let _ = look
        let store = model.store
        let agents = (store.agentStatus["local"] ?? store.agents["local"] ?? []).filter(\.installed)
        let set = Dictionary(uniqueKeysWithValues: (model.form?.mapEntries(section, field) ?? []).map { ($0.key, $0.value) })
        SettingsCard(title: "Open new sessions as") {
            if agents.isEmpty {
                Text("Asking this Mac which agents it has…").font(.chat(size: 12)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 16).padding(.vertical, 12)
            }
            ForEach(Array(agents.enumerated()), id: \.element.name) { i, a in
                if i > 0 { Divider() }
                let can = !(a.chat ?? "").isEmpty
                let chat = can && set[a.name] == "chat"
                HStack(spacing: 10) {
                    Mark(agent: a.name).frame(width: 16)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(a.title).font(.chat(size: 13)).foregroundStyle(Theme.text)
                        if !can {
                            Text(a.noChat ?? "No protocol conch speaks: it opens in its terminal").font(.chat(size: 11)).foregroundStyle(Theme.muted)
                        }
                    }
                    Spacer()
                    Picker("", selection: Binding(get: { chat ? "chat" : "terminal" }, set: { v in
                        model.form?.setMapEntry(section, field, a.name, v == "chat" ? "chat" : nil)
                    })) {
                        Text("Terminal").tag("terminal")
                        Text("Chat").tag("chat")
                    }
                    .pickerStyle(.segmented).frame(width: 150).labelsHidden()
                    .disabled(!can)
                    .help(can ? "Chat: conch speaks its own protocol — approvals as cards, a queue, steering, plan mode" : (a.noChat ?? ""))
                }
                .padding(.horizontal, 16).padding(.vertical, 9)
            }
            Divider()
            Text("For Conch.app on this Mac; the TUI and the phone open terminals either way. Hold ⌥ when choosing an agent from a menu to open the other kind.")
                .font(.chat(size: 12)).foregroundStyle(Theme.muted)
                .padding(.horizontal, 16).padding(.vertical, 10)
        }
        .onAppear { if store.agentStatus["local"] == nil { store.checkAgents(on: "local") } }
    }
}

/// Said in the chat the moment the base moved under the branch: it would
/// now conflict.
struct BaseMovedLine: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var git: ChatGitModel
    let show: () -> Void

    var body: some View {
        let _ = look
        if git.baseMoved {
            HStack(spacing: 9) {
                Text("⚠").foregroundStyle(Theme.warn)
                Text("\(git.base) moved: this branch would now conflict in \(git.conflicts.count) file\(git.conflicts.count == 1 ? "" : "s").")
                    .font(.chat(size: 12.5)).foregroundStyle(Theme.text)
                Spacer(minLength: 6)
                Button("Resolve with \(git.chat?.state.label ?? "the Agent")") { git.resolveWithAgent() }.buttonStyle(.link).font(.chat(size: 12))
                Button("Show", action: show).buttonStyle(.link).font(.chat(size: 12))
                Button { git.baseMoved = false } label: { LucideIcon("x", color: Theme.muted, size: 9) }.buttonStyle(.plain).help("Dismiss")
            }
            .padding(.horizontal, 12).padding(.vertical, 8)
            .background(RoundedRectangle(cornerRadius: 9).fill(Theme.warn.opacity(0.09)))
            .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.warn.opacity(0.45)))
        }
    }
}

/// The git button in a Chat session's header.
struct ChatGitHeader: View {
    @ObservedObject var store: Store
    @ObservedObject var chat: AgentChatSession

    var body: some View {
        let git = chat.git
        HStack(spacing: 6) {
            if git.badge.ciFailing {
                // The red dot's one click: the failure to this chat's agent.
                Button { git.fixChecks() } label: {
                    HStack(spacing: 4) {
                        LucideIcon("x", color: Theme.err, size: 9)
                        Text("Fix Checks").font(.chat(size: 11.5, weight: .medium)).foregroundStyle(Theme.err)
                    }
                    .padding(.horizontal, 7).padding(.vertical, 3)
                    .background(RoundedRectangle(cornerRadius: 6).fill(Theme.err.opacity(0.1)))
                    .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.err.opacity(0.5)))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).help("Send the failing check's log to \(chat.state.label ?? "the agent") in this chat")
                .disabled(git.busy != nil)
            }
            ChatGitButton(git: git, open: chat.gitOpen) { chat.gitOpen.toggle() }
        }
        .onAppear { git.changes?.fixCIHandler = { [weak git] in git?.fixChecks() } }
    }
}

/// Where a chat changed hands: who it went from and to, how, and the way
/// back.
struct SwitchDivider: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    @ObservedObject var store: Store
    let back: (() -> Void)?

    var body: some View {
        let _ = look
        HStack(spacing: 10) {
            Rectangle().fill(Theme.spot.opacity(0.45)).frame(height: 1)
            // Whole where there is room; in a narrow chat (the git panel
            // open) the how and when go before Switch Back would.
            ViewThatFits(in: .horizontal) {
                capsule(full: true)
                capsule(full: false)
            }
            Rectangle().fill(Theme.spot.opacity(0.45)).frame(height: 1)
        }
        .padding(.vertical, 6)
    }

    func capsule(full: Bool) -> some View {
        let from = item.meta?["from"] ?? "", to = item.meta?["to"] ?? ""
        return HStack(spacing: 6) {
            Text("⇄").foregroundStyle(Theme.spot)
            Text(full ? "Switched from" : "From").foregroundStyle(Theme.text2)
            Mark(agent: from)
            Text(store.agentTitle(from)).foregroundStyle(Theme.text)
            Text("to").foregroundStyle(Theme.text2)
            Mark(agent: to)
            Text(store.agentTitle(to)).foregroundStyle(Theme.text)
            if full {
                Text(item.meta?["crossed"] == SwitchWay.handoff ? "· handed over as a summary" : "· the conversation carried over").foregroundStyle(Theme.muted)
                if let at = item.time { Text("· " + chatClock(at)).foregroundStyle(Theme.muted) }
            }
            if let back { Button("Switch Back", action: back).buttonStyle(.link) }
        }
        .font(.chat(size: 12)).lineLimit(1)
        .padding(.horizontal, 12).padding(.vertical, 4)
        .background(Capsule().fill(Theme.spot.opacity(0.08)))
        .overlay(Capsule().stroke(Theme.spot.opacity(0.45)))
        .fixedSize()
        .help(full ? "" : (item.text ?? ""))
    }
}

/// Files and pictures dropped on a chat: on the next message, as + puts
/// them (a picture with no file saved as a paste is).
struct AgentChatDrop: DropDelegate {
    @Binding var count: Int
    let model: AgentChatSession

    func validateDrop(info: DropInfo) -> Bool { info.hasItemsConforming(to: [.fileURL, .image]) }
    func dropEntered(info: DropInfo) { count = max(info.itemProviders(for: [.fileURL, .image]).count, 1) }
    func dropExited(info: DropInfo) { count = 0 }

    func performDrop(info: DropInfo) -> Bool {
        count = 0
        guard model.machine == "local" else {
            model.note = "Attaching files reaches an agent on this Mac only, for now"
            return false
        }
        let providers = info.itemProviders(for: [.fileURL, .image])
        for p in providers {
            if p.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
                _ = p.loadObject(ofClass: URL.self) { url, _ in
                    guard let url else { return }
                    let path = url.hasDirectoryPath ? url.path + "/" : url.path
                    Task { @MainActor in model.files = chatAddFiles(model.files, [path]) }
                }
            } else if p.canLoadObject(ofClass: NSImage.self) {
                _ = p.loadObject(ofClass: NSImage.self) { img, _ in
                    guard let png = (img as? NSImage).flatMap(pngData) else { return }
                    Task { @MainActor in model.pasteImage(png) }
                }
            }
        }
        return !providers.isEmpty
    }
}
