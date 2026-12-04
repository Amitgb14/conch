import AppKit
import ConchKit
import SwiftUI

// The chat's git panel (#428, the mock's screens 3–6): a button at the top
// right of a Chat session says what git has to say — lines changed, its
// pull request, a conflict — and opens a panel beside the chat with the
// changes (this turn, or the branch), the pull request and its checks,
// and conflicts with what to do about them. It is the Git tab's own
// model and calls brought beside the chat, plus what a turn changed
// (chat.changes) and a conflict resolved a side at a time.

@MainActor
final class ChatGitModel: ObservableObject {
    enum Tab { case changes, pr }

    let machine: String
    let pane: String
    weak var store: Store?
    weak var chat: AgentChatSession?

    @Published var tab: Tab = .changes
    /// The panel at twice its width, for a diff side by side.
    @Published var wide = false
    /// Notes on the turn's lines, for its agent; the line one is being
    /// written on, and what is written so far.
    @Published var notes: [ChatLineNote] = []
    @Published var composing: ChatLineNote?
    @Published var noteDraft = ""

    /// The notes sent to the chat's agent as one message, queued if it works.
    func sendNotes() {
        guard let chat else { return }
        let m = chatNotesMessage(notes, turn: turn)
        guard !m.isEmpty else { return }
        chat.draft = m
        chat.send(command: false)
        said = "Sent \(notes.count) note\(notes.count == 1 ? "" : "s") to \(chat.state.label ?? "the agent")"
        notes = []
    }

    /// Fix Checks: the failing check's log, as the server words it for an
    /// agent, sent to this chat's agent as a message (queued if it works).
    func fixChecks() {
        guard let c = connection, let p = project, let b = branch, let chat else { return }
        struct P: Encodable { var project_id: String; var branch: String }
        struct L: Decodable { var workflow: String?; var url: String?; var log: String?; var job: String?; var prompt: String? }
        busy = "Reading the failed check…"
        Task {
            defer { busy = nil }
            do {
                let l = try await c.call("branch.ci_log", P(project_id: p.id, branch: b), as: L.self)
                chat.draft = chatCIPrompt(prompt: l.prompt, workflow: l.workflow, job: l.job, url: l.url, log: l.log ?? "", branch: b)
                chat.send(command: false)
                said = "Sent the failed check to \(chat.state.label ?? "the agent")"
            } catch {
                said = "No failed check to send: \(error)"
            }
        }
    }

    /// A note begun on a line of the selected file.
    func note(on l: DiffLine) {
        guard let path = turnSelected, let n = l.new ?? l.old, l.kind != .hunk else { return }
        composing = ChatLineNote(path: path, line: n, code: l.text, text: "")
        noteDraft = notes.first { $0.id == "\(path):\(n)" }?.text ?? ""
    }

    func saveNote() {
        guard var n = composing else { return }
        n.text = noteDraft
        notes.removeAll { $0.id == n.id }
        if !noteDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { notes.append(n) }
        composing = nil
        noteDraft = ""
    }
    @Published var scope: ChatGitScope = .turn
    @Published var turn = 0
    @Published var turnFiles: [FileChange] = []
    @Published var turnSelected: String?
    @Published var turnLines: [DiffLine] = []
    @Published var turnWhy: String?
    /// A conflicted file opened, its text and fingerprint for the write.
    @Published var conflictFile: String?
    @Published var conflictText: String?
    var conflictHash: String?
    @Published var busy: String?
    @Published var said: String?
    /// The conflicts last seen, to tell when the base moved under the
    /// branch; nil until first seen.
    var seenConflicts: [String]?
    @Published var baseMoved = false
    private var reads = Latest()

    init(machine: String, pane: String, store: Store, chat: AgentChatSession) {
        self.machine = machine
        self.pane = pane
        self.store = store
        self.chat = chat
    }

    var info: PaneInfo? { store?.pane(ConchKit.key(machine, pane)) }
    var project: ProjectInfo? { info?.projectID.flatMap { store?.snapshots[machine]?.project($0) } }
    var branch: String? { info?.branch }
    var worktree: WorktreeInfo? {
        guard let p = project, let b = branch else { return nil }
        return branchWorktree(p, b)
    }
    var branchInfo: BranchInfo? { project?.branches?.first { $0.name == branch } }
    var pr: PRInfo? { branchInfo?.pr }
    var changes: ChangesModel? {
        guard let p = project, let b = branch else { return nil }
        return store?.changes(for: changesKey(machine, p.id, b))
    }
    var base: String { changes?.changes?.base ?? project?.base ?? "the base" }
    var conflicts: [String] { worktree?.conflicts ?? [] }
    var operation: String? { (worktree?.operation ?? "").isEmpty ? nil : worktree?.operation }
    var connection: Connection? { store?.connection(machine) }

    var badge: ChatGitBadge {
        let t = changes?.changes
        let files = (t?.files ?? []) + (t?.committedFiles ?? [])
        return chatGitBadge(added: files.reduce(0) { $0 + $1.added }, deleted: files.reduce(0) { $0 + $1.deleted },
                            pr: pr, conflicts: conflicts, operation: operation)
    }

    /// Notes the conflicts as they are now; true the moment they appear.
    func watchConflicts() {
        let now = conflicts
        if chatBaseMoved(was: seenConflicts, now: now), operation == nil { baseMoved = true }
        // Gone, or being dealt with: a rebase or merge under way says so itself.
        if now.isEmpty || operation != nil { baseMoved = false }
        seenConflicts = now
    }

    // MARK: this turn

    /// The newest turn with a checkpoint, the one shown first.
    func latestTurn(_ items: [ChatItem]) -> Int {
        items.last { $0.kind == "turn" && !($0.end?.checkpoint ?? "").isEmpty }?.turn ?? (chat?.state.turn ?? 0)
    }

    func loadTurn(_ t: Int) {
        turn = t
        turnSelected = nil
        turnLines = []
        guard t > 0, let c = connection else { turnFiles = []; turnWhy = "No turn yet"; return }
        struct P: Encodable { var id: String; var turn: Int; var file: String? }
        let n = reads.next()
        Task {
            do {
                let r = try await c.chatCall("chat.changes", P(id: pane, turn: t), as: ChatChangesResult.self)
                guard reads.isLatest(n) else { return }
                turnFiles = r.files ?? []
                turnWhy = turnFiles.isEmpty ? "Turn \(t) changed no files" : nil
                if let first = turnFiles.first { selectTurnFile(first.path) }
            } catch {
                guard reads.isLatest(n) else { return }
                turnFiles = []
                turnWhy = "\(error)"
            }
        }
    }

    func selectTurnFile(_ path: String) {
        turnSelected = path
        guard let c = connection else { return }
        struct P: Encodable { var id: String; var turn: Int; var file: String? }
        let t = turn
        Task {
            if let r = try? await c.chatCall("chat.changes", P(id: pane, turn: t, file: path), as: ChatChangesResult.self),
               turnSelected == path, turn == t {
                turnLines = parseDiff(r.diff ?? "").filter { $0.kind != .meta }
            }
        }
    }

    // MARK: git, in the branch's worktree

    func git(_ commands: [[String]], doing: String, done: String) {
        guard let c = connection, let p = project, let b = branch else { return }
        struct P: Encodable { var project_id: String; var branch: String; var commands: [[String]] }
        busy = doing
        Task {
            defer { busy = nil }
            do {
                let r = try await c.call("branch.git", P(project_id: p.id, branch: b, commands: commands), as: GitRun.self)
                said = r.exitCode == 0 || r.exitCode == nil ? done : lastLines(r.output ?? "")
            } catch {
                said = "\(error)"
            }
            store?.refreshProject(machine: machine, project: p.id)
            await changes?.load()
            // What the turn changed up to now moved with the files.
            if scope == .turn, turn > 0 { loadTurn(turn) }
        }
    }

    func rebase() { git([["rebase", base]], doing: "Rebasing onto \(base)…", done: "Rebased onto \(base)") }
    func mergeBase() { git([["merge", "--no-edit", base]], doing: "Merging \(base) in…", done: "Merged \(base) in") }
    func continueOp() {
        guard let op = operation else { return }
        git([[op, "--continue"]], doing: "Continuing…", done: "The \(op) went on")
    }
    func abortOp() {
        guard let op = operation else { return }
        git([[op, "--abort"]], doing: "Putting it back…", done: "The \(op) is undone: the branch is as it was")
    }

    /// The chat's own agent asked to resolve the conflict, in the chat.
    func resolveWithAgent() {
        guard let chat, let p = project, let b = branch else { return }
        chat.draft = resolvePrompt(branch: b, base: base, files: conflicts, stopped: operation != nil)
        chat.send(command: false)
        store?.noteResolving(machine: machine, project: p.id, branch: b, pane: pane)
        baseMoved = false
        said = "Asked \(chat.state.label ?? "the agent") to resolve it"
    }

    // MARK: one conflicted file, a side at a time

    func openConflict(_ file: String) {
        conflictFile = file
        conflictText = nil
        guard let c = connection, let root = worktree?.path else { return }
        struct P: Encodable { var root: String; var path: String; var whole: Bool }
        Task {
            if let r = try? await c.call("fs.read", P(root: root, path: file, whole: true), as: FSRead.self), conflictFile == file {
                conflictText = r.data
                conflictHash = r.hash
            }
        }
    }

    func take(_ index: Int, _ pick: ConflictPick) {
        guard let file = conflictFile, let text = conflictText, let next = resolveConflict(text, index: index, pick),
              let c = connection, let root = worktree?.path else { return }
        struct P: Encodable { var root: String; var path: String; var data: String; var base: String? }
        Task {
            do {
                let r = try await c.call("fs.write", P(root: root, path: file, data: next, base: conflictHash), as: FSWriteResult.self)
                conflictText = next
                conflictHash = r.hash
                if conflictBlocks(next).isEmpty {
                    git([["add", "--", file]], doing: "Marking \(file) resolved…", done: "\(file) resolved")
                }
            } catch {
                said = "Not written: \(error)"
            }
        }
    }

    private func lastLines(_ s: String) -> String {
        s.split(separator: "\n").suffix(3).joined(separator: "\n")
    }
}

/// What branch.git answers.
struct GitRun: Decodable {
    var output: String?
    var exitCode: Int?
    enum CodingKeys: String, CodingKey {
        case output
        case exitCode = "exit_code"
    }
}

/// What chat.changes answers.
struct ChatChangesResult: Decodable {
    var turn: Int
    var from: String?
    var to: String?
    var files: [FileChange]?
    var diff: String?
}

/// The button at the top right of a Chat session.
struct ChatGitButton: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var git: ChatGitModel
    let open: Bool
    let toggle: () -> Void

    var body: some View {
        let _ = look
        let b = git.badge
        let tone: Color = b.tone == .err ? Theme.err : b.tone == .warn ? Theme.warn : Theme.text2
        Button(action: toggle) {
            HStack(spacing: 6) {
                LucideIcon("git-branch", color: tone, size: 11)
                Text(b.text).font(.ui(size: 11.5, weight: .medium)).foregroundStyle(tone).lineLimit(1)
                if b.ciFailing { Circle().fill(Theme.err).frame(width: 6, height: 6) }
            }
            .padding(.horizontal, 8).padding(.vertical, 3)
            .background(RoundedRectangle(cornerRadius: 6).fill(open ? Theme.raise : (b.tone == .plain ? Color.clear : tone.opacity(0.12))))
            .overlay(RoundedRectangle(cornerRadius: 6).stroke(b.tone == .plain ? Theme.line2 : tone.opacity(0.5)))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help(open ? "Close the git panel" : "Changes, pull request and checks beside the chat or terminal")
    }
}

/// The panel beside the chat.
struct ChatGitPanel: View {
    @Environment(\.conchTheme) private var look
    /// This Turn's diff side by side, remembered as the Git tab's is not.
    @AppStorage("chatGitSplit") private var split = false
    @ObservedObject var store: Store
    @ObservedObject var git: ChatGitModel
    @ObservedObject var chat: AgentChatSession
    let close: () -> Void

    var body: some View {
        let _ = look
        VStack(spacing: 0) {
            HStack(spacing: 4) {
                tabButton("Changes", .changes, mark: !git.conflicts.isEmpty || git.operation != nil)
                tabButton("PR & CI", .pr, mark: git.pr?.checks == "fail" || git.pr?.conflicting == true)
                Spacer()
                if git.tab == .changes, !noTurns {
                    Picker("", selection: $git.scope) {
                        ForEach(ChatGitScope.allCases, id: \.self) { Text($0.rawValue).tag($0) }
                    }
                    .pickerStyle(.segmented).labelsHidden().frame(width: 150).controlSize(.small)
                }
                Button { git.wide.toggle() } label: {
                    LucideIcon(git.wide ? "minimize-2" : "maximize-2", color: Theme.muted, size: 11).padding(5).contentShape(Rectangle())
                }
                .buttonStyle(.plain).help(git.wide ? "The panel at its usual width" : "Widen the panel, for a diff side by side")
                Button(action: close) { LucideIcon("x", color: Theme.muted, size: 11).padding(5).contentShape(Rectangle()) }
                    .buttonStyle(.plain).help("Close the panel")
            }
            .padding(.horizontal, 10).frame(height: 38)
            Rectangle().fill(Theme.line).frame(height: 1)
            if let s = git.busy ?? git.said {
                HStack {
                    if git.busy != nil { ProgressView().controlSize(.mini) }
                    Text(s).font(.ui(size: 11.5)).foregroundStyle(Theme.text2).lineLimit(3).textSelection(.enabled)
                    Spacer()
                    if git.busy == nil { Button { git.said = nil } label: { LucideIcon("x", color: Theme.muted, size: 9) }.buttonStyle(.plain) }
                }
                .padding(.horizontal, 12).padding(.vertical, 6).background(Theme.raise)
            }
            if git.project == nil || git.branch == nil {
                Text("This chat is not in a project's checkout, so there is no git to show.")
                    .font(.ui(size: 12)).foregroundStyle(Theme.muted).padding(16)
                Spacer()
            } else if git.tab == .changes {
                changes
            } else {
                prTab
            }
        }
        .background(Theme.side)
        .onAppear {
            // A Terminal session keeps no checkpoints: its branch, not its turns.
            if noTurns { git.scope = .branch } else if git.turn == 0 { git.loadTurn(git.latestTurn(chat.t.list)) }
        }
        .onChange(of: git.scope) { s in if s == .turn { git.loadTurn(git.turn == 0 ? git.latestTurn(chat.t.list) : git.turn) } }
        // Opened before the conversation was read: its turn once it is.
        .onChange(of: chat.t.list.count) { _ in
            if git.turn == 0, !noTurns, git.scope == .turn, git.latestTurn(chat.t.list) > 0 { git.loadTurn(git.latestTurn(chat.t.list)) }
        }
    }

    /// A Terminal session keeps no checkpoints, drawn as a chat or as its
    /// terminal: its branch, not its turns.
    var noTurns: Bool { chat.terminal || store.pane(chat.key)?.chat != true }

    func tabButton(_ title: String, _ t: ChatGitModel.Tab, mark: Bool) -> some View {
        Button { git.tab = t } label: {
            HStack(spacing: 4) {
                Text(title).font(.ui(size: 12.5, weight: git.tab == t ? .semibold : .regular))
                    .lineLimit(1).fixedSize()
                if mark { Circle().fill(Theme.warn).frame(width: 6, height: 6) }
            }
            .foregroundStyle(git.tab == t ? Theme.text : Theme.muted)
            .padding(.horizontal, 9).padding(.vertical, 4)
            .background(RoundedRectangle(cornerRadius: 6).fill(git.tab == t ? Theme.raise : .clear))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    // MARK: Changes

    @ViewBuilder
    var changes: some View {
        VStack(spacing: 0) {
            if git.operation != nil {
                stopped
            } else if !git.conflicts.isEmpty || git.pr?.conflicting == true {
                wouldConflict
            }
            if let o = git.worktree?.overlaps, !o.isEmpty, git.operation == nil { overlaps(o) }
            if git.operation != nil, let f = git.conflictFile {
                conflictView(f)
            } else if git.scope == .turn {
                turnView
            } else if let m = git.changes {
                VStack(spacing: 0) {
                    GitFileList(model: m).frame(height: 190)
                    Rectangle().fill(Theme.line).frame(height: 1)
                    GitDiff(model: m)
                    Rectangle().fill(Theme.line).frame(height: 1)
                    GitSide(store: store, model: m, info: git.branchInfo, parts: [.commit]).frame(height: 250)
                    if git.pr == nil { ship(m) }
                }
            }
        }
    }

    /// Commit, push and open the pull request in one step, its title and
    /// body drafted from the commit message and what was asked here.
    func ship(_ m: ChangesModel) -> some View {
        let message = m.message.trimmingCharacters(in: .whitespacesAndNewlines)
        let uncommitted = !(m.changes?.files ?? []).isEmpty
        let files = (m.changes?.files ?? []) + (m.changes?.committedFiles ?? [])
        let asked = chat.t.list.filter { $0.kind == "user" }.compactMap(\.text)
        let draft = chatPRDraft(message: message.isEmpty ? (m.changes?.commits?.first?.subject ?? git.branch ?? "") : message, asked: asked, files: files)
        return HStack(spacing: 8) {
            Text(uncommitted && message.isEmpty ? "Write the commit message above first" : "PR: \(draft.title)")
                .font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.tail).layoutPriority(-1)
            Spacer(minLength: 6)
            Button("Commit, Push & Create PR") { m.commitPushPR(title: draft.title, body: draft.body) }
                .buttonStyle(.borderedProminent).controlSize(.small)
                .disabled(m.busy != nil || (uncommitted && message.isEmpty) || files.isEmpty)
                .help("Commits what is here, pushes \(git.branch ?? "the branch") and opens its pull request, titled and described from the commit and this chat")
        }
        .padding(.horizontal, 10).padding(.vertical, 7)
        .overlay(alignment: .top) { Rectangle().fill(Theme.line).frame(height: 1) }
    }

    var wouldConflict: some View {
        let files = git.conflicts
        return VStack(alignment: .leading, spacing: 7) {
            Text(files.isEmpty ? "⚠ #\(git.pr?.number ?? 0) can't merge: it conflicts with \(git.base)"
                 : "⚠ Would conflict with \(git.base) · \(files.count) file\(files.count == 1 ? "" : "s")")
                .font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.warn)
            if !files.isEmpty {
                Text(files.prefix(6).joined(separator: "\n")).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2)
                Text("Tried without merging; nothing is changed until you choose.").font(.ui(size: 11)).foregroundStyle(Theme.muted)
            }
            HStack(spacing: 8) {
                Button("Resolve with \(chat.state.label ?? "the Agent")") { git.resolveWithAgent() }.buttonStyle(.borderedProminent).controlSize(.small)
                Button("Rebase onto \(git.base)") { git.rebase() }.controlSize(.small).disabled(git.busy != nil || chat.state.busy)
                    .help(chat.state.busy ? "The agent is working in this checkout: stop it first" : "git rebase \(git.base): you resolve what stops it here")
                Button("Merge \(git.base) In") { git.mergeBase() }.controlSize(.small).disabled(git.busy != nil || chat.state.busy)
            }
        }
        .padding(11).frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 9).fill(Theme.warn.opacity(0.08)))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.warn.opacity(0.45)))
        .padding(10)
    }

    func overlaps(_ o: [WorktreeOverlap]) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text("Heading for a conflict · \(o.count) other branch\(o.count == 1 ? "" : "es")").font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.text2)
            ForEach(o, id: \.branch) { x in
                HStack(spacing: 6) {
                    Text(x.branch).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text)
                    Text("also changed " + (x.files ?? []).prefix(3).joined(separator: ", ")).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
                }
            }
            Text("Whichever merges second will conflict.").font(.ui(size: 11)).foregroundStyle(Theme.muted)
        }
        .padding(10).frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 9).stroke(Theme.line2))
        .padding(.horizontal, 10).padding(.bottom, 8)
    }

    var stopped: some View {
        let op = git.operation ?? ""
        let left = git.conflicts
        let resolver = git.worktree?.resolve
        return VStack(alignment: .leading, spacing: 8) {
            Text(chatStoppedTitle(op, left: left.count))
                .font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.err)
            if let r = resolver { resolving(r) }
            ForEach(left, id: \.self) { f in
                Button { git.openConflict(f) } label: {
                    HStack(spacing: 8) {
                        Text("C").font(.ui(size: 10, weight: .bold)).foregroundStyle(Theme.err)
                        Text(f).font(.ui(size: 12, design: .monospaced)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.head)
                        Spacer()
                    }
                    .padding(.horizontal, 6).padding(.vertical, 4)
                    .background(RoundedRectangle(cornerRadius: 5).fill(git.conflictFile == f ? Theme.raise : .clear))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
            HStack(spacing: 8) {
                if resolver == nil { Button("Resolve with \(chat.state.label ?? "the Agent")") { git.resolveWithAgent() }.buttonStyle(.borderedProminent).controlSize(.small) }
                Button("Continue " + chatOpName(op)) { git.continueOp() }.controlSize(.small).disabled(!left.isEmpty || git.busy != nil)
                    .help(left.isEmpty ? "git \(op) --continue" : "Continue once no file is left in conflict")
                Button("Abort") { git.abortOp() }.controlSize(.small).disabled(git.busy != nil)
                    .help("git \(op) --abort: the branch as it was before")
            }
        }
        .padding(11).frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 9).fill(Theme.err.opacity(0.07)))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.err.opacity(0.45)))
        .padding(10)
    }

    func resolving(_ r: ResolveAsk) -> some View {
        let mine = r.pane == git.pane
        let who: String = mine ? (chat.state.label ?? "The agent") : "Another agent"
        let since: String = r.at.map { " · since " + chatClock($0) } ?? ""
        return HStack(spacing: 6) {
            Spinner(color: agentColor(chat.state.agent).map(Theme.color) ?? Theme.spot, size: 11, still: !chat.state.busy || !mine)
            Text(who + " is resolving it" + since).font(.ui(size: 11.5)).foregroundStyle(Theme.text2)
        }
    }

    func conflictView(_ f: String) -> some View {
        let blocks = git.conflictText.map(conflictBlocks) ?? []
        return ScrollView {
            VStack(alignment: .leading, spacing: 10) {
                Text(f).font(.ui(size: 12, weight: .semibold, design: .monospaced))
                if git.conflictText == nil { ProgressView().controlSize(.small) }
                else if blocks.isEmpty { Text("No conflict left in it.").font(.ui(size: 12)).foregroundStyle(Theme.muted) }
                ForEach(Array(blocks.enumerated()), id: \.offset) { i, b in
                    let names = conflictSides(b, operation: git.operation, branch: git.branch ?? "this branch", base: git.base)
                    VStack(alignment: .leading, spacing: 0) {
                        side(names.first, b.ours, Theme.accent) { git.take(i, .ours) }
                        side(names.second, b.theirs, Theme.merged) { git.take(i, .theirs) }
                        HStack {
                            Text("line \(b.line)").font(.ui(size: 11)).foregroundStyle(Theme.muted)
                            Spacer()
                            Button("Take Both") { git.take(i, .both) }.buttonStyle(.link).font(.ui(size: 11.5))
                        }
                        .padding(.horizontal, 8).padding(.vertical, 4)
                    }
                    .background(RoundedRectangle(cornerRadius: 8).fill(Theme.window))
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
                }
            }
            .padding(10)
        }
    }

    func side(_ title: String, _ lines: [String], _ tone: Color, take: @escaping () -> Void) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(title).font(.ui(size: 11.5, weight: .medium)).foregroundStyle(tone)
                Spacer()
                Button("Take", action: take).buttonStyle(.link).font(.ui(size: 11.5))
            }
            .padding(.horizontal, 8).padding(.vertical, 3).background(tone.opacity(0.12))
            Text(lines.joined(separator: "\n")).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text)
                .padding(.horizontal, 8).padding(.vertical, 4).frame(maxWidth: .infinity, alignment: .leading)
                .background(tone.opacity(0.05)).textSelection(.enabled)
        }
    }

    // MARK: this turn

    var turnView: some View {
        let turns = chat.t.list.filter { $0.kind == "turn" && !($0.end?.checkpoint ?? "").isEmpty }.map(\.turn)
        return VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Menu("Turn \(git.turn)") {
                    ForEach(turns.reversed(), id: \.self) { t in Button("Turn \(t)") { git.loadTurn(t) } }
                }
                .menuStyle(.borderlessButton).fixedSize().font(.ui(size: 12))
                // Gives way first: the buttons beside it are what is used.
                Text(turnSince).font(.ui(size: 11)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.tail).layoutPriority(-1)
                Spacer(minLength: 4)
                Picker("", selection: $split) {
                    Text("Unified").tag(false)
                    Text("Split").tag(true)
                }
                .pickerStyle(.segmented).labelsHidden().frame(width: 120).controlSize(.small)
                Button("Restore Files") { chat.restoreFiles(turn: git.turn) }.controlSize(.small)
                    .disabled(chat.state.busy || git.turnFiles.isEmpty)
                    .help("The worktree as it was before turn \(git.turn); what is there now is kept aside first")
            }
            .padding(.horizontal, 10).frame(height: 34)
            if let w = git.turnWhy {
                Text(w).font(.ui(size: 12)).foregroundStyle(Theme.muted).padding(12)
            }
            ForEach(git.turnFiles, id: \.path) { f in
                Button { git.selectTurnFile(f.path) } label: {
                    HStack(spacing: 8) {
                        Text(f.code).font(.ui(size: 10, weight: .semibold)).foregroundStyle(f.code == "A" ? Theme.ok : f.code == "D" ? Theme.err : Theme.warn).frame(width: 10)
                        Text((f.path as NSString).lastPathComponent).font(.ui(size: 12.5, weight: git.turnSelected == f.path ? .medium : .regular)).foregroundStyle(Theme.text)
                        Text((f.path as NSString).deletingLastPathComponent).font(.ui(size: 11)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.head)
                        Spacer()
                        if git.conflicts.contains(f.path) { Text("⚠").font(.ui(size: 11)).foregroundStyle(Theme.warn) }
                        Text("+\(f.added)").font(.ui(size: 11.5)).foregroundStyle(Theme.ok)
                        Text("−\(f.deleted)").font(.ui(size: 11.5)).foregroundStyle(Theme.err)
                    }
                    .padding(.horizontal, 8).padding(.vertical, 5)
                    .background(RoundedRectangle(cornerRadius: 6).fill(git.turnSelected == f.path ? Theme.raise : .clear))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain).padding(.horizontal, 6)
            }
            Rectangle().fill(Theme.line).frame(height: 1).padding(.top, 6)
            GeometryReader { geo in
                ScrollView([.vertical, .horizontal]) {
                    VStack(alignment: .leading, spacing: 0) {
                        if split {
                            ForEach(Array(splitRows(git.turnLines).enumerated()), id: \.offset) { _, r in
                                HStack(spacing: 0) {
                                    TurnDiffRow(line: r.left, side: .removed).frame(width: max(geo.size.width / 2, 200), alignment: .leading)
                                    Rectangle().fill(Theme.line).frame(width: 1)
                                    TurnDiffRow(line: r.right, side: .added).frame(width: max(geo.size.width / 2, 200), alignment: .leading)
                                }
                                .fixedSize(horizontal: false, vertical: true)
                            }
                        } else {
                            ForEach(git.turnLines) { l in
                                TurnDiffRow(line: l, note: { git.note(on: l) })
                                noteUnder(l)
                            }
                        }
                    }
                    .padding(.vertical, 6)
                    // From the top left, however short: a ScrollView centres what is smaller than it.
                    .frame(minWidth: geo.size.width, minHeight: geo.size.height, alignment: .topLeading)
                }
            }
            .background(Theme.window)
            if !git.notes.isEmpty {
                Rectangle().fill(Theme.line).frame(height: 1)
                HStack(spacing: 8) {
                    Text("\(git.notes.count) note\(git.notes.count == 1 ? "" : "s") on turn \(git.turn)").font(.ui(size: 12)).foregroundStyle(Theme.text2)
                    Spacer()
                    Button("Send Notes to \(chat.state.label ?? "the Agent")") { git.sendNotes() }.buttonStyle(.borderedProminent).controlSize(.small)
                        .help("One message with each note and the line it is on: queued if it is working")
                }
                .padding(.horizontal, 10).padding(.vertical, 7)
            }
        }
    }

    /// Under a line: the note being written on it, or the one it has.
    @ViewBuilder
    func noteUnder(_ l: DiffLine) -> some View {
        let id = (git.turnSelected ?? "") + ":" + String(l.new ?? l.old ?? -1)
        if let c = git.composing, c.id == id {
            VStack(alignment: .leading, spacing: 6) {
                TextField("A note for \(chat.state.label ?? "the agent") on this line", text: $git.noteDraft, axis: .vertical)
                    .textFieldStyle(.plain).font(.ui(size: 12)).lineLimit(1...4)
                    .onSubmit { git.saveNote() }
                HStack {
                    Spacer()
                    Button("Cancel") { git.composing = nil; git.noteDraft = "" }.controlSize(.small)
                    Button("Add Note") { git.saveNote() }.buttonStyle(.borderedProminent).controlSize(.small)
                }
            }
            .padding(8).frame(width: 380, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 7).fill(Theme.window))
            .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.spot.opacity(0.5)))
            .padding(.leading, 44).padding(.vertical, 4)
        } else if let n = git.notes.first(where: { $0.id == id }) {
            HStack(spacing: 6) {
                Text(n.text).font(.ui(size: 12)).foregroundStyle(Theme.text).lineLimit(3)
                Text("· note").font(.ui(size: 11)).foregroundStyle(Theme.muted)
                Button { git.notes.removeAll { $0.id == id } } label: { LucideIcon("x", color: Theme.muted, size: 9) }.buttonStyle(.plain).help("Take the note away")
            }
            .padding(.horizontal, 9).padding(.vertical, 5).frame(width: 380, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 7).fill(Theme.spot.opacity(0.08)))
            .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.spot.opacity(0.35)))
            .onTapGesture { git.note(on: l) }
            .padding(.leading, 44).padding(.vertical, 3)
        }
    }

    var turnSince: String {
        guard let e = chat.t.list.first(where: { $0.kind == "turn" && $0.turn == git.turn }), let at = e.time else { return "" }
        return "since ◆ checkpoint · ended " + chatClock(at)
    }

    // MARK: PR & CI

    @ViewBuilder
    var prTab: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                if let pr = git.pr {
                    VStack(alignment: .leading, spacing: 5) {
                        HStack(spacing: 7) {
                            Text((pr.state ?? "OPEN").capitalized).font(.ui(size: 10.5, weight: .semibold)).foregroundStyle(pr.state == "MERGED" ? Theme.merged : pr.state == "CLOSED" ? Theme.err : Theme.ok)
                                .padding(.horizontal, 7).padding(.vertical, 1).overlay(Capsule().stroke(Theme.line2))
                            Text("#\(pr.number) " + (pr.title ?? "")).font(.ui(size: 13, weight: .semibold)).lineLimit(2)
                        }
                        Text("\(git.branch ?? "") → \(git.base)" + (pr.review.map { " · " + $0.lowercased().replacingOccurrences(of: "_", with: " ") } ?? ""))
                            .font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
                        if pr.conflicting == true, (pr.state ?? "OPEN") == "OPEN" {
                            HStack(spacing: 8) {
                                Text("⚠ can't merge: it conflicts with \(git.base)").font(.ui(size: 12)).foregroundStyle(Theme.warn)
                                Button("Resolve with \(chat.state.label ?? "the Agent")") { git.resolveWithAgent() }.controlSize(.small)
                            }
                        }
                    }
                    .padding(11).frame(maxWidth: .infinity, alignment: .leading)
                    .background(RoundedRectangle(cornerRadius: 9).fill(Theme.window))
                    .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
                } else {
                    // Opening one is the review card's, below.
                    Text("No pull request for \(git.branch ?? "this branch") yet: no checks to show.").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                }
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxHeight: git.pr == nil ? 44 : 150)
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
        if let m = git.changes {
            GitSide(store: store, model: m, info: git.branchInfo, parts: [.checks, .review])
        }
    }
}

/// One line of a turn's diff.
struct TurnDiffRow: View {
    @Environment(\.conchTheme) private var look
    let line: DiffLine?
    /// In a split, which side: its numbers are that side's, and a blank
    /// half is drawn empty.
    var side: DiffLine.Kind?

    /// A note begun on this line, from the + beside it.
    var note: (() -> Void)?
    @State private var hover = false

    init(line: DiffLine?, side: DiffLine.Kind? = nil, note: (() -> Void)? = nil) {
        self.line = line
        self.side = side
        self.note = note
    }

    var body: some View {
        let _ = look
        if let line { row(line) } else {
            Text(" ").font(.ui(size: 11.5, design: .monospaced)).frame(maxWidth: .infinity, alignment: .leading).padding(.vertical, 0.5)
        }
    }

    func row(_ line: DiffLine) -> some View {
        let (bg, fg): (Color, Color) = switch line.kind {
        case .added: (Theme.ok.opacity(0.13), Theme.text)
        case .removed: (Theme.err.opacity(0.13), Theme.text)
        case .hunk: (Theme.raise, Theme.muted)
        default: (.clear, Theme.text2)
        }
        let sign = line.kind == .added ? "+" : line.kind == .removed ? "−" : " "
        return HStack(spacing: 6) {
            let n = side == .removed ? line.old : side == .added ? line.new : (line.new ?? line.old)
            ZStack {
                Text(line.kind == .hunk ? "" : n.map(String.init) ?? "").frame(width: 30, alignment: .trailing).foregroundStyle(Theme.muted)
                    .opacity(hover && note != nil && line.kind != .hunk ? 0 : 1)
                if hover, let note, line.kind != .hunk {
                    Button(action: note) {
                        Text("+").font(.ui(size: 12, weight: .bold)).foregroundStyle(.white)
                            .frame(width: 18, height: 16).background(RoundedRectangle(cornerRadius: 4).fill(Theme.spot))
                    }
                    .buttonStyle(.plain).help("A note on this line, for the agent")
                }
            }
            .frame(width: 30)
            Text(sign).foregroundStyle(line.kind == .added ? Theme.ok : Theme.err)
            Text(line.text.isEmpty ? " " : line.text).foregroundStyle(fg).fixedSize()
            Spacer(minLength: 0)
        }
        .font(.ui(size: 11.5, design: .monospaced))
        .padding(.horizontal, 6).padding(.vertical, 0.5)
        .background(bg)
        .onHover { hover = $0 }
    }
}

/// A terminal with the git panel beside it, as a chat has it: opened by the
/// same button in the pane's header, at the same width.
struct GitBeside<Content: View>: View {
    @ObservedObject var store: Store
    @ObservedObject var chat: AgentChatSession
    let shown: Bool
    @ViewBuilder let content: () -> Content

    var body: some View {
        if shown {
            GitBesideOpen(store: store, chat: chat, git: chat.git, content: content)
        } else {
            content()
        }
    }
}

private struct GitBesideOpen<Content: View>: View {
    @ObservedObject var store: Store
    @ObservedObject var chat: AgentChatSession
    @ObservedObject var git: ChatGitModel
    let content: () -> Content

    var body: some View {
        GeometryReader { geo in
            HStack(spacing: 0) {
                content()
                if chat.gitOpen {
                    Rectangle().fill(Theme.line).frame(width: 1)
                    ChatGitPanel(store: store, git: git, chat: chat) { chat.gitOpen = false }
                        .frame(width: chatPanelWidth(total: geo.size.width, wide: git.wide))
                }
            }
        }
    }
}
