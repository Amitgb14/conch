import Foundation

// The chat's git panel (#428): what its button says, when the base moved
// under the branch, and a conflicted file's conflicts one by one.

/// What the panel shows changes of: the turn (checkpoint to checkpoint),
/// the branch against its base, or what is not committed yet.
public enum ChatGitScope: String, CaseIterable, Sendable {
    case turn = "This Turn"
    /// Against the base: what is uncommitted and what is committed, each
    /// in its group, as the Git tab lists them.
    case branch = "Branch"
}

public struct ChatGitBadge: Equatable, Sendable {
    public enum Tone: Sendable { case plain, warn, err }
    public var text: String
    public var tone: Tone
    /// A dot for checks failing.
    public var ciFailing: Bool
}

/// The git button's words, the most pressing first: a rebase or merge
/// left unfinished, then conflicts with the base, then the lines changed
/// and the pull request.
public func chatGitBadge(added: Int, deleted: Int, pr: PRInfo?, conflicts: [String], operation: String?) -> ChatGitBadge {
    let failing = pr?.checks == "fail"
    let n = conflicts.count
    let pull = pr.map { " · #\($0.number)" } ?? ""
    if let op = operation, !op.isEmpty {
        let name = op.prefix(1).uppercased() + op.dropFirst()
        let left = n == 0 ? "ready to continue" : (n == 1 ? "1 conflict left" : "\(n) conflicts left")
        return ChatGitBadge(text: "\(name) · \(left)", tone: .err, ciFailing: false)
    }
    if n > 0 {
        return ChatGitBadge(text: (n == 1 ? "⚠ 1 conflict" : "⚠ \(n) conflicts") + pull, tone: .warn, ciFailing: failing)
    }
    if let pr, pr.conflicting == true, (pr.state ?? "OPEN") == "OPEN" {
        return ChatGitBadge(text: "⚠ #\(pr.number) conflicts", tone: .warn, ciFailing: failing)
    }
    var parts: [String] = []
    if added + deleted > 0 { parts.append("+\(added) −\(deleted)") }
    if let pr { parts.append("#\(pr.number)") }
    return ChatGitBadge(text: parts.isEmpty ? "Git" : parts.joined(separator: " · "), tone: .plain, ciFailing: failing)
}

/// "Rebase", "Cherry-pick": an operation's name for a button.
public func chatOpName(_ op: String) -> String { op.prefix(1).uppercased() + op.dropFirst() }

/// The card over an unfinished rebase or merge: "Rebase stopped · 2 files
/// in conflict", or ready to continue once none is left.
public func chatStoppedTitle(_ op: String, left: Int) -> String {
    let rest = left == 0 ? "ready to continue" : (left == 1 ? "1 file in conflict" : "\(left) files in conflict")
    return chatOpName(op) + " stopped · " + rest
}

/// A path an agent named, from the checkout's root when it is in it —
/// agents often name files whole, and /tmp is /private/tmp on a Mac.
public func chatRelativePath(_ path: String, root: String?) -> String {
    guard let root, !root.isEmpty, path.hasPrefix("/") else { return path }
    func bare(_ s: String) -> String {
        var s = s
        if s.hasPrefix("/private/") { s.removeFirst("/private".count) }
        while s.hasSuffix("/") && s.count > 1 { s.removeLast() }
        return s
    }
    let p = bare(path), r = bare(root)
    return p.hasPrefix(r + "/") ? String(p.dropFirst(r.count + 1)) : path
}

/// A conflict's two sides as a person reads them. git's "ours" is the
/// side being merged into — mid-rebase that is the base, and "theirs" the
/// branch's own commit being replayed — so in a rebase they are named
/// the other way round: the base, then the branch.
public func conflictSides(_ b: ConflictBlock, operation: String?, branch: String, base: String) -> (first: String, second: String) {
    if operation == "rebase" {
        let commit = b.theirsLabel.isEmpty ? "" : " · " + b.theirsLabel
        return (base + " (rebasing onto)", branch + commit)
    }
    return ((b.oursLabel.isEmpty || b.oursLabel == "HEAD" ? branch : b.oursLabel) + " (this branch)",
            b.theirsLabel.isEmpty ? base : b.theirsLabel)
}

/// Whether a pane's header carries the git button (lines changed, its pull
/// request, a conflict): an agent's or a Chat session's pane in a project's
/// checkout, drawn as a chat or as its terminal alike.
public func paneShowsGitButton(inProject: Bool, agent: Bool, chatSession: Bool) -> Bool {
    inProject && (agent || chatSession)
}

/// The git panel's width in a pane of total: 520 points, or most of the
/// pane when widened — the chat keeping 560, what its composer's row of
/// pills needs whole (measured: about 540), and the panel never under 300.
public func chatPanelWidth(total: Double, wide: Bool) -> Double {
    let room = max(total - 560, 300)
    return min(wide ? max(total * 0.62, 520) : 520, room)
}

/// A time as the chat says it: 14:05.
public func chatClock(_ at: Date, timeZone: TimeZone = .current) -> String {
    let f = DateFormatter()
    f.dateFormat = "HH:mm"
    f.timeZone = timeZone
    return f.string(from: at)
}

/// Whether conflicts with the base just appeared — the base moved under
/// the branch — rather than being there when first looked at.
public func chatBaseMoved(was: [String]?, now: [String]) -> Bool {
    guard let was else { return false }
    return was.isEmpty && !now.isEmpty
}

/// One conflict in a file git left markers in.
public struct ConflictBlock: Equatable, Sendable {
    /// The line its <<<<<<< is on, from 1.
    public var line: Int
    public var oursLabel: String
    public var theirsLabel: String
    public var ours: [String]
    public var theirs: [String]
}

public enum ConflictPick: Sendable { case ours, theirs, both }

private struct Marked {
    var block: ConflictBlock
    var start: Int, end: Int // line indexes of <<<<<<< and >>>>>>>
}

private func marked(_ lines: [Substring]) -> [Marked] {
    var out: [Marked] = []
    var i = 0
    while i < lines.count {
        guard lines[i].hasPrefix("<<<<<<<") else { i += 1; continue }
        let start = i
        var ours: [String] = [], theirs: [String] = []
        var part = 0 // 0 ours, 1 base, 2 theirs
        var j = i + 1
        var closed = false
        var theirsLabel = ""
        while j < lines.count {
            let l = lines[j]
            if l.hasPrefix("|||||||") && part == 0 { part = 1 }
            else if l.hasPrefix("=======") && part < 2 { part = 2 }
            else if l.hasPrefix(">>>>>>>") && part == 2 {
                theirsLabel = l.dropFirst(7).trimmingCharacters(in: .whitespaces)
                closed = true
                break
            } else if part == 0 { ours.append(String(l)) }
            else if part == 2 { theirs.append(String(l)) }
            j += 1
        }
        guard closed else { break }
        let oursLabel = lines[start].dropFirst(7).trimmingCharacters(in: .whitespaces)
        out.append(Marked(block: ConflictBlock(line: start + 1, oursLabel: oursLabel, theirsLabel: theirsLabel, ours: ours, theirs: theirs),
                          start: start, end: j))
        i = j + 1
    }
    return out
}

/// The conflicts git marked in a file's text, in order.
public func conflictBlocks(_ text: String) -> [ConflictBlock] {
    marked(text.split(separator: "\n", omittingEmptySubsequences: false)).map(\.block)
}

/// The text with conflict index resolved to one side or both, the others
/// left as they are; nil when there is no such conflict.
public func resolveConflict(_ text: String, index: Int, _ pick: ConflictPick) -> String? {
    var lines = text.split(separator: "\n", omittingEmptySubsequences: false)
    let all = marked(lines)
    guard index >= 0, index < all.count else { return nil }
    let m = all[index]
    let keep: [String]
    switch pick {
    case .ours: keep = m.block.ours
    case .theirs: keep = m.block.theirs
    case .both: keep = m.block.ours + m.block.theirs
    }
    lines.replaceSubrange(m.start...m.end, with: keep.map { Substring($0) })
    return lines.joined(separator: "\n")
}

/// A note left on a line of a turn's diff, for the chat's agent.
public struct ChatLineNote: Equatable, Sendable, Identifiable {
    public var path: String
    public var line: Int
    public var code: String
    public var text: String
    public init(path: String, line: Int, code: String, text: String) {
        self.path = path
        self.line = line
        self.code = code
        self.text = text
    }
    public var id: String { "\(path):\(line)" }
}

/// The notes on a turn's lines as one message to its agent: each with its
/// file, line and the code it is about, in file and line order; "" when
/// there is nothing to say.
public func chatNotesMessage(_ notes: [ChatLineNote], turn: Int) -> String {
    let real = notes.filter { !$0.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
        .sorted { ($0.path, $0.line) < ($1.path, $1.line) }
    guard !real.isEmpty else { return "" }
    func quote(_ code: String) -> String {
        var c = code.trimmingCharacters(in: .whitespaces).replacingOccurrences(of: "`", with: "'")
        if c.count > 80 { c = String(c.prefix(80)) + "…" }
        return "`" + c + "`"
    }
    let lines = real.map { "- \($0.path):\($0.line) \(quote($0.code)) — \($0.text.trimmingCharacters(in: .whitespacesAndNewlines))" }
    return "Notes on what you changed in turn \(turn):\n\n" + lines.joined(separator: "\n") + "\n\nMake these changes, then say what you did for each."
}

/// A pull request drafted from the commit and the chat: the commit's first
/// line its title (72 at most), its rest the body's first paragraph, then
/// the files it changes and what was asked in the chat — less the
/// "continue"s, which say nothing to a reviewer.
public func chatPRDraft(message: String, asked: [String], files: [FileChange]) -> (title: String, body: String) {
    let lines = message.trimmingCharacters(in: .whitespacesAndNewlines).split(separator: "\n", omittingEmptySubsequences: false)
    var title = String(lines.first ?? "").trimmingCharacters(in: .whitespaces)
    if title.count > 72 { title = String(title.prefix(71)) + "…" }
    var parts: [String] = []
    let rest = lines.dropFirst().joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
    if !rest.isEmpty { parts.append(rest) }
    if !files.isEmpty {
        let list = files.sorted { $0.path < $1.path }.map { f in
            "- `\(f.path)`" + (f.code == "A" ? " (new)" : f.code == "D" ? " (deleted)" : "") + " +\(f.added) −\(f.deleted)"
        }
        parts.append("## Changes\n\n" + list.joined(separator: "\n"))
    }
    let said = asked.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty && $0.lowercased() != "continue" }
    if !said.isEmpty {
        parts.append("## Asked in the chat\n\n" + said.map { "> " + $0.replacingOccurrences(of: "\n", with: "\n> ") }.joined(separator: "\n>\n"))
    }
    return (title, parts.joined(separator: "\n\n"))
}

/// What Fix Checks sends the chat's agent: the server's own message
/// (branch.ci_log's prompt, as conch branch fix-ci sends it), or from an
/// older server one made here — the run, the end of its log, the ask.
public func chatCIPrompt(prompt: String?, workflow: String?, job: String?, url: String?, log: String, branch: String) -> String {
    if let p = prompt, !p.isEmpty { return p }
    let what = [workflow, job].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
    let tail = log.split(separator: "\n", omittingEmptySubsequences: false).suffix(40).joined(separator: "\n")
    var s = "CI failed on \(branch)" + (what.isEmpty ? "" : " (\(what))") + "."
    if !tail.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
        s += " The end of its log:\n\n```\n" + tail + "\n```"
    }
    s += "\n\nFind why, fix it, and run that check again here."
    if let u = url, !u.isEmpty { s += "\n\nThe run: " + u }
    return s
}
