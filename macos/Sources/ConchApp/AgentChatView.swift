import AppKit
import ConchKit
import SwiftUI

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
    @Published private(set) var t = ChatTranscript()
    @Published private(set) var rows: [ChatRow] = []
    @Published var draft = ""
    @Published var error = ""
    /// Said under the composer: why a message was queued, a refusal.
    @Published var note = ""
    /// Work folds opened by hand, by their row's id.
    @Published var opened: Set<String> = []
    /// Turns whose work is folded away under their footer.
    @Published var folded: Set<Int> = []
    /// Files on the message being written: absolute paths on this Mac.
    @Published var files: [String] = []
    /// Whole outputs fetched with chat.output, by item.
    @Published var outputs: [String: String] = [:]
    /// A queued card being edited, and its text.
    @Published var editing: String?
    @Published var editText = ""
    /// The question panel's answers so far, by question index.
    @Published var picks: [Int: Set<String>] = [:]
    @Published var other: [Int: String] = [:]
    @Published var tab = 0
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

    func apply(_ b: ChatBatch) {
        var next = t
        guard next.apply(b) else { return }
        t = next
        rows = chatRows(t.list)
    }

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
        note = d.note ?? ""
        struct P: Encodable { var id: String; var text: String; var files: [String]?; var dispatch: String; var by: String }
        let p = P(id: pane, text: text.isEmpty ? "See the attached files." : text, files: sent.isEmpty ? nil : sent, dispatch: d.dispatch, by: "Mac")
        guard let c = conn else { return }
        Task {
            do {
                let r = try await c.chatCall("chat.send", p, as: ChatSendResult.self)
                if r.done == "queued" {
                    note = "Queued" + ((r.why ?? "").isEmpty ? "" : ": " + (r.why ?? ""))
                }
            } catch {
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

    /// Whether pane k shows its terminal rather than its chat (⌘⇧J).
    func showsChatTerminal(_ k: String) -> Bool { chatTerminals.contains(k) }

    /// ⌘⇧J: a Chat session's chat or its terminal, for the pane in focus.
    func flipChatTerminal() {
        guard let f = layout.focused, pane(f)?.chat == true else {
            say("⌘⇧J flips a Chat session between its chat and its terminal: focus one first", .err)
            return
        }
        if chatTerminals.contains(f) { chatTerminals.remove(f) } else { chatTerminals.insert(f) }
    }

    /// A chat.batch event, for the session on screen.
    func chatBatch(_ machine: String, _ data: Data) {
        guard let b = try? chatDecoder().decode(ChatBatch.self, from: data) else { return }
        agentChats[key(machine, b.id)]?.apply(b)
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

    /// The chat reads as a column, as the mock has it, however wide the pane.
    static let column: CGFloat = 760

    var body: some View {
        let st = model.state
        VStack(spacing: 0) {
            messages(st)
            VStack(spacing: 8) {
                pinned(st)
                if !model.t.queue.isEmpty || st.paused == true { queue(st) }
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
            case .diff(let it), .todos(let it), .ask(let it): return !model.folded.contains(it.turn)
            default: return true
            }
        }
    }

    func messages(_ st: ChatSessionState) -> some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if !model.error.isEmpty {
                        Text(model.error).font(.ui(size: 12)).foregroundStyle(Theme.err).textSelection(.enabled)
                    }
                    if model.rows.isEmpty && model.error.isEmpty {
                        VStack(spacing: 8) {
                            if !model.t.loaded || st.state == "starting" { ProgressView().controlSize(.small) }
                            Text(!model.t.loaded ? "Reading the conversation…"
                                 : st.state == "starting" ? "Starting \(st.label ?? "the agent")…"
                                 : "Nothing said yet. Write below.")
                                .font(.ui(size: 12)).foregroundStyle(Theme.muted)
                        }
                        .frame(maxWidth: .infinity).padding(.top, 60)
                    }
                    ForEach(shownRows) { r in row(r).id(r.id) }
                    if st.busy, !model.rows.contains(where: { if case .work(let w) = $0 { return w.running } else { return false } }) {
                        HStack(spacing: 6) {
                            ProgressView().controlSize(.mini)
                            Text(st.state == "blocked" ? "Waiting for you" : "Working…").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                        }
                    }
                    if st.state == "ended" { ended(st) }
                    Color.clear.frame(height: 1).id("end")
                        .onAppear { follow.set(true) }
                        .onDisappear { follow.set(false) }
                }
                .frame(maxWidth: Self.column)
                .padding(.horizontal, 16).padding(.vertical, 18)
                .frame(maxWidth: .infinity)
            }
            .overlay(alignment: .bottom) {
                LatestButton(follow: follow) { proxy.scrollTo("end", anchor: .bottom) }
            }
            .onChange(of: model.t.seq) { _ in if follow.atBottom { proxy.scrollTo("end", anchor: .bottom) } }
            .onChange(of: model.rows.count) { _ in if follow.atBottom { proxy.scrollTo("end", anchor: .bottom) } }
            .onAppear { proxy.scrollTo("end", anchor: .bottom) }
        }
    }

    @ViewBuilder
    func row(_ r: ChatRow) -> some View {
        switch r {
        case .user(let it):
            UserBubble(item: it, squared: squared, clock: clock(_:), copy: copy(_:))
        case .assistant(let it):
            ReplyText(item: it, latest: it.id == model.t.list.last(where: { $0.kind == "assistant" })?.id, copy: copy(_:))
        case .work(let w):
            work(w)
        case .diff(let it):
            if let d = it.diff { DiffCard(diff: d) }
        case .todos(let it):
            // The newest list, where the first one came: it updates in place.
            TodoCard(todos: (model.t.todos ?? it).todos ?? [])
        case .ask(let it):
            if !it.waiting { settledAsk(it) } // waiting ones are pinned above the composer
        case .plan(let it):
            PlanCard(item: it, model: model)
        case .end(let it):
            if let e = it.end { footer(it, e) }
        case .note(let it):
            HStack {
                Spacer()
                Text(it.text ?? "").font(.ui(size: 11)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 9).padding(.vertical, 2).background(Capsule().fill(Theme.raise))
                    .textSelection(.enabled)
                Spacer()
            }
        }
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
            return false
        }
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Button {
                    if folded { model.folded.remove(it.turn) } else { model.folded.insert(it.turn) }
                } label: {
                    HStack(spacing: 4) {
                        Text(chatTurnLine(e)).font(.ui(size: 12)).foregroundStyle(bad ? Theme.err : Theme.muted)
                            .lineLimit(2).multilineTextAlignment(.leading)
                        if hasWork { LucideIcon(folded ? "chevron-right" : "chevron-down", color: Theme.muted, size: 10) }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).disabled(!hasWork)
                .help(hasWork ? (folded ? "Show this turn's work" : "Fold this turn's work away") : "")
                Spacer(minLength: 8)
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
                HStack(spacing: 5) {
                    TimelineView(.periodic(from: .now, by: 1)) { ctx in
                        Text(w.summary(now: ctx.date)).font(.ui(size: 13)).foregroundStyle(w.running ? Theme.text2 : Theme.muted).lineLimit(1)
                    }
                    .modifier(Pulse(on: w.running))
                    if !w.running {
                        if w.failed > 0 {
                            Text("· \(w.failed) failed").font(.ui(size: 12)).foregroundStyle(Theme.err)
                        } else {
                            LucideIcon("check", color: Theme.muted, size: 11)
                        }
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

    /// One call on one line: its icon, a faint verb, what it acted on,
    /// and at the right how long it took; its output a click away.
    func callRow(_ it: ChatItem) -> some View {
        let tool = it.tool
        let (verb, target) = chatToolLine(it)
        let failed = tool?.status == "failed"
        let running = it.running
        let out = model.outputs[it.id] ?? (it.kind == "reasoning" ? it.text : tool?.output) ?? ""
        let open = model.opened.contains(it.id)
        return VStack(alignment: .leading, spacing: 4) {
            Button {
                if open { model.opened.remove(it.id) } else if !out.isEmpty { model.opened.insert(it.id) }
            } label: {
                HStack(spacing: 8) {
                    if running {
                        ProgressView().controlSize(.mini).frame(width: 14)
                    } else {
                        LucideIcon(toolIcon(it), color: failed ? Theme.err.opacity(0.7) : Theme.muted, size: 13).frame(width: 14)
                    }
                    Text(verb).font(.ui(size: 13)).foregroundStyle(Theme.muted)
                    if !target.isEmpty {
                        Text(target).font(.ui(size: 13)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
                    }
                    if it.endedAs == "agent_ended" {
                        Text("ended with the agent").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                    } else if failed {
                        Text("failed").font(.ui(size: 12)).foregroundStyle(Theme.err)
                    }
                    Spacer(minLength: 6)
                    if let s = tool?.started, let e = tool?.ended, e > s {
                        Text(chatDuration(e.timeIntervalSince(s))).font(.ui(size: 12).monospacedDigit()).foregroundStyle(Theme.muted)
                    }
                    if !out.isEmpty {
                        LucideIcon("chevron-right", color: Theme.muted, size: 10).rotationEffect(.degrees(open ? 90 : 0))
                    }
                }
                .frame(minHeight: 26)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if open, !out.isEmpty {
                ScrollView {
                    Text(out.count > 20000 ? String(out.suffix(20000)) : out)
                        .font(.ui(size: 12, design: .monospaced)).foregroundStyle(Theme.text2)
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
                        .buttonStyle(.link).font(.ui(size: 12)).padding(.leading, 22)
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
                .font(.ui(size: 12)).foregroundStyle(Theme.text2).lineLimit(1)
            if let s = chatAnswered(it) {
                Text("· " + s).font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            }
        }
    }

    /// The agent ended: why, and that the next message starts it again.
    func ended(_ st: ChatSessionState) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(st.stop == "too_old" ? "This agent cannot be spoken to as a chat here" : "The agent ended")
                .font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.err)
            if let e = st.error, !e.isEmpty {
                Text(e).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2).textSelection(.enabled).lineLimit(8)
            }
            if st.stop != "too_old" {
                Text("The conversation is kept: the next message starts it again.").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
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
        if let it = model.t.waiting.first(where: { $0.kind != "plan" }) {
            Group {
                if it.kind == "question", let q = it.question {
                    QuestionPanel(item: it, ask: q, model: model)
                } else if let a = it.approval {
                    ApprovalCard(item: it, ask: a, model: model)
                }
            }
            .background(RoundedRectangle(cornerRadius: 12).fill(Theme.spot.opacity(0.06)))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.spot.opacity(0.45)))
        }
    }

    // MARK: the queue

    func queue(_ st: ChatSessionState) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            if st.paused == true {
                HStack(spacing: 6) {
                    LucideIcon("pause", color: Theme.spot, size: 11)
                    Text("The queue is paused" + ((st.pausedWhy ?? "").isEmpty ? "" : ": " + (st.pausedWhy ?? "")))
                        .font(.ui(size: 12)).foregroundStyle(Theme.text2)
                    Spacer()
                    Button("Resume") { model.queue("chat.queue.resume") }.controlSize(.small)
                }
                .padding(.horizontal, 12).padding(.vertical, 4)
            }
            ForEach(Array(model.t.queue.enumerated()), id: \.element.id) { i, q in
                HStack(spacing: 8) {
                    Text("Queued").font(.ui(size: 10.5, weight: .semibold)).foregroundStyle(Theme.muted)
                        .padding(.horizontal, 6).padding(.vertical, 1).background(Capsule().fill(Theme.raise))
                    if model.editing == q.id {
                        TextField("", text: $model.editText).textFieldStyle(.roundedBorder).font(.ui(size: 12.5))
                            .onSubmit {
                                model.queue("chat.queue.edit", q.id, text: model.editText)
                                model.editing = nil
                            }
                    } else {
                        Text(q.text).font(.ui(size: 12.5)).foregroundStyle(Theme.text).lineLimit(2)
                        if let by = q.by, !by.isEmpty, by != "Mac" {
                            Text("· \(by)").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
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
            VStack(alignment: .leading, spacing: 8) {
                if !model.files.isEmpty {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(model.files, id: \.self) { f in
                                HStack(spacing: 4) {
                                    Image(systemName: "paperclip").font(.system(size: 10)).foregroundStyle(Theme.muted)
                                    Text((f as NSString).lastPathComponent).font(.ui(size: 12)).foregroundStyle(Theme.text).lineLimit(1)
                                    Button { model.files.removeAll { $0 == f } } label: { LucideIcon("x", color: Theme.muted, size: 9) }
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
                              guard st.busy else { return false }
                              model.stop()
                              return true
                          },
                          onPasteFiles: { urls in model.files += urls.filter(\.isFileURL).map(\.path).filter { !model.files.contains($0) } })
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
                    Text(model.note).font(.ui(size: 11)).foregroundStyle(Theme.text2).lineLimit(2)
                } else {
                    keyHint("⏎", st.busy ? (store.chatFollowUp == "steer" && st.caps?.steer == true ? "steer" : "queue") : "send")
                    if st.busy, st.caps?.steer == true { keyHint("⌘⏎", store.chatFollowUp == "steer" ? "queue" : "steer") }
                    keyHint("⇧⏎", "newline")
                    if st.busy { keyHint("esc", "stop") }
                    keyHint("⌘⇧J", "terminal")
                }
                Spacer(minLength: 6)
                Text(versionLine(st)).font(.ui(size: 11)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.tail)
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
                model.files += panel.urls.map(\.path).filter { !model.files.contains($0) }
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
                    if force { Text("Force stop").font(.ui(size: 12, weight: .semibold)).foregroundStyle(Color.white) }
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
            Text(key).font(.ui(size: 10.5, design: .monospaced)).foregroundStyle(Theme.text2)
            Text(what).font(.ui(size: 11)).foregroundStyle(Theme.muted)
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
        if let perms = st.caps?.permissions, !perms.isEmpty {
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
                     tint: tone, menu: true)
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
        case "full": return Theme.err
        default: return Theme.ok
        }
    }

    func pill(_ s: String, icon: String? = nil, tint: Color? = nil, filled: Bool = false, menu: Bool = false) -> some View {
        HStack(spacing: 4) {
            if let icon { LucideIcon(icon, color: tint ?? Theme.text2, size: 11) }
            Text(s).font(.ui(size: 12, weight: tint != nil ? .medium : .regular)).foregroundStyle(tint ?? Theme.text)
            if menu { LucideIcon("chevron-down", color: Theme.muted, size: 9) }
        }
        .padding(.horizontal, 8).padding(.vertical, 3)
        .background(RoundedRectangle(cornerRadius: 6).fill(filled ? (tint ?? Theme.accent).opacity(0.12) : Theme.window))
        .overlay(RoundedRectangle(cornerRadius: 6).stroke(tint.map { $0.opacity(filled ? 0.55 : 0.35) } ?? Theme.line))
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
    let clock: (Date) -> String
    let copy: (String) -> Void
    @State private var hover = false

    var body: some View {
        let _ = look
        HStack {
            Spacer(minLength: 60)
            VStack(alignment: .trailing, spacing: 3) {
                Text(item.text ?? "").font(.ui(size: 13)).foregroundStyle(Theme.text).textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 14).padding(.vertical, 10)
                    .background(RoundedRectangle(cornerRadius: squared ? 6 : 12).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: squared ? 6 : 12).stroke(Theme.line.opacity(0.6)))
                if !(item.files ?? []).isEmpty {
                    HStack(spacing: 4) {
                        ForEach(item.files ?? [], id: \.self) { f in
                            Label((f as NSString).lastPathComponent, systemImage: "paperclip")
                                .font(.ui(size: 11)).foregroundStyle(Theme.text2).lineLimit(1)
                        }
                    }
                }
                HStack(spacing: 8) {
                    if item.meta?["steer"] == "true" {
                        Text("steered into the turn").font(.ui(size: 11)).foregroundStyle(Theme.muted)
                    }
                    if let t = item.time { Text(clock(t)).font(.ui(size: 11).monospacedDigit()).foregroundStyle(Theme.muted) }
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
    @State private var hover = false

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 2) {
            MarkdownView(text: item.text ?? "").frame(maxWidth: .infinity, alignment: .leading)
                .opacity(item.partial == true ? 0.85 : 1)
            if item.partial != true {
                HStack { HoverButton(icon: "copy", label: nil, help: "Copy") { copy(item.text ?? "") } }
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
                if let label { Text(label).font(.ui(size: 12)).foregroundStyle(hover ? Theme.text : Theme.muted) }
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

// MARK: - cards

/// An edit: its path and counts, the first hunk with line numbers, and the
/// rest a click away.
struct DiffCard: View {
    @Environment(\.conchTheme) private var look
    let diff: ChatFileDiff
    @State private var all = false

    var body: some View {
        let _ = look
        let hunks = diff.hunks ?? []
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Text(diff.path).font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.head)
                if diff.created == true { Text("new").font(.ui(size: 11)).foregroundStyle(Theme.ok) }
                Text("+\(diff.added)").font(.ui(size: 12)).foregroundStyle(Theme.ok)
                Text("−\(diff.removed)").font(.ui(size: 12)).foregroundStyle(Theme.err)
                Spacer()
                Button("Copy") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(hunks.joined(), forType: .string)
                }
                .buttonStyle(.plain).font(.ui(size: 11.5)).foregroundStyle(Theme.text2)
            }
            .padding(.horizontal, 12).padding(.vertical, 8)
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
                        .font(.ui(size: 11.5, design: .monospaced))
                        .padding(.vertical, 1)
                        .background(l.mark == "+" ? Theme.ok.opacity(0.1) : l.mark == "-" ? Theme.err.opacity(0.1) : .clear)
                    }
                }
                .padding(.vertical, 4)
            }
            if hunks.count > 1, !all {
                Button("⋯ \(hunks.count - 1) more hunk\(hunks.count == 2 ? "" : "s")") { all = true }
                    .buttonStyle(.plain).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.muted)
                    .padding(.leading, 62).padding(.bottom, 8)
            }
        }
        .textSelection(.enabled)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.window))
        .clipShape(RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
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

struct TodoCard: View {
    @Environment(\.conchTheme) private var look
    let todos: [ChatTodo]

    var body: some View {
        let _ = look
        let done = todos.filter { $0.status == "completed" }.count
        VStack(alignment: .leading, spacing: 5) {
            Text("Todo · \(done) of \(todos.count)").font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text)
            ForEach(Array(todos.enumerated()), id: \.offset) { _, t in
                HStack(spacing: 6) {
                    switch t.status {
                    case "completed": Text("✓").foregroundStyle(Theme.muted)
                    case "in_progress": ProgressView().controlSize(.mini)
                    default: Text("○").foregroundStyle(Theme.muted)
                    }
                    Text(t.text).foregroundStyle(t.status == "completed" ? Theme.muted : Theme.text)
                        .strikethrough(t.status == "completed")
                        .fontWeight(t.status == "in_progress" ? .medium : .regular)
                }
                .font(.ui(size: 12.5))
            }
        }
        .padding(.horizontal, 14).padding(.vertical, 11).frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.window))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
    }
}

struct ApprovalCard: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let ask: ChatApprovalAsk
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                LucideIcon("shield-alert", color: Theme.spot, size: 13)
                Text(ask.title).font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(2)
            }
            if let d = ask.detail, !d.isEmpty, d != ask.title {
                Text(d).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text)
                    .padding(6).frame(maxWidth: .infinity, alignment: .leading)
                    .background(RoundedRectangle(cornerRadius: 5).fill(Theme.raise)).textSelection(.enabled)
            }
            if let w = ask.why, !w.isEmpty {
                Text(w).font(.ui(size: 11)).foregroundStyle(Theme.muted)
            }
            HStack(spacing: 6) {
                ForEach(Array(ask.options.enumerated()), id: \.element.id) { i, o in
                    Button {
                        let reason = o.allows ? nil : model.draft.trimmingCharacters(in: .whitespacesAndNewlines)
                        if !o.allows { model.draft = "" }
                        model.answer(item, ChatAnswer(option: o.id, reason: (reason ?? "").isEmpty ? nil : reason))
                    } label: {
                        Text(label(o))
                    }
                    .keyboardShortcut(i == 0 ? .defaultAction : .none)
                    .help(o.rule.map { "Adds the rule \($0)" } ?? o.label)
                }
            }
            .controlSize(.small)
            Text("Text in the box below is sent with a denial as the reason.").font(.ui(size: 10.5)).foregroundStyle(Theme.muted)
        }
        .padding(10)
    }

    func label(_ o: ChatOption) -> String {
        if let r = o.rule, o.kind == "allow_always" { return "\(o.label) · \(r)" }
        if !o.allows, !model.draft.trimmingCharacters(in: .whitespaces).isEmpty { return "\(o.label) and say why" }
        return o.label
    }
}

/// Questions, one tab each: single or several choices with their
/// descriptions, "Something else…" for free text, Skip and Answer all.
struct QuestionPanel: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let ask: ChatQuestionAsk
    @ObservedObject var model: AgentChatSession

    var body: some View {
        let _ = look
        let qs = ask.questions
        let i = min(model.tab, max(qs.count - 1, 0))
        VStack(alignment: .leading, spacing: 8) {
            if qs.count > 1 {
                HStack(spacing: 4) {
                    ForEach(Array(qs.enumerated()), id: \.offset) { j, q in
                        Button { model.tab = j } label: {
                            Text(q.header ?? "Question \(j + 1)").font(.ui(size: 11, weight: j == i ? .semibold : .regular))
                                .padding(.horizontal, 8).padding(.vertical, 2)
                                .background(Capsule().fill(j == i ? Theme.raise : .clear))
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            if let q = qs.indices.contains(i) ? qs[i] : nil {
                Text(q.question).font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text)
                ForEach(q.options ?? [], id: \.label) { o in
                    let on = model.picks[i]?.contains(o.label) == true
                    Button {
                        var s = model.picks[i] ?? []
                        if q.multi == true {
                            if on { s.remove(o.label) } else { s.insert(o.label) }
                        } else {
                            s = on ? [] : [o.label]
                        }
                        model.picks[i] = s
                    } label: {
                        HStack(alignment: .top, spacing: 6) {
                            LucideIcon(q.multi == true ? (on ? "square-check" : "square") : (on ? "circle-dot" : "circle"),
                                       color: on ? Theme.spot : Theme.muted, size: 12)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(o.label).font(.ui(size: 12)).foregroundStyle(Theme.text)
                                if let d = o.description, !d.isEmpty { Text(d).font(.ui(size: 11)).foregroundStyle(Theme.muted) }
                            }
                        }
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
                TextField("Something else…", text: Binding(get: { model.other[i] ?? "" }, set: { model.other[i] = $0 }))
                    .textFieldStyle(.roundedBorder).font(.ui(size: 12))
            }
            HStack {
                Button("Skip") { model.answer(item, ChatAnswer(skipped: true)) }
                Spacer()
                if qs.count > 1, i < qs.count - 1 { Button("Next") { model.tab = i + 1 } }
                Button(qs.count > 1 ? "Answer all" : "Answer") {
                    let answers = qs.indices.map { j in
                        ChatAskAnswer(choices: Array(model.picks[j] ?? []).sorted(), text: (model.other[j] ?? "").isEmpty ? nil : model.other[j])
                    }
                    model.answer(item, ChatAnswer(answers: answers))
                }
                .keyboardShortcut(.defaultAction)
            }
            .controlSize(.small)
        }
        .padding(10)
    }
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
                Text("Proposed plan").font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.text)
                Spacer()
                Button("Copy") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(item.text ?? "", forType: .string)
                }
                .buttonStyle(.link).font(.ui(size: 11))
            }
            MarkdownView(text: item.text ?? "")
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
                Text(s).font(.ui(size: 11)).foregroundStyle(Theme.muted)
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
    func continueOtherKind(_ k: String) {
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
                snapshots[m, default: Snapshot()].upsert(n)
                joinWorkspace(machine: m, pane: n)
                layout.open(key(m, n.id))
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
                Text("Asking this Mac which agents it has…").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 16).padding(.vertical, 12)
            }
            ForEach(Array(agents.enumerated()), id: \.element.name) { i, a in
                if i > 0 { Divider() }
                let can = !(a.chat ?? "").isEmpty
                let chat = can && set[a.name] == "chat"
                HStack(spacing: 10) {
                    Mark(agent: a.name).frame(width: 16)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(a.title).font(.ui(size: 13)).foregroundStyle(Theme.text)
                        if !can {
                            Text(a.noChat ?? "No protocol conch speaks: it opens in its terminal").font(.ui(size: 11)).foregroundStyle(Theme.muted)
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
                .font(.ui(size: 12)).foregroundStyle(Theme.muted)
                .padding(.horizontal, 16).padding(.vertical, 10)
        }
        .onAppear { if store.agentStatus["local"] == nil { store.checkAgents(on: "local") } }
    }
}
