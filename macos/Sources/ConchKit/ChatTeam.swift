import Foundation

// Board 19 of the Agent Chat canvas: what an agent publishes and who it
// asks, as cards in its chat. An artifact it published (claude.ai's
// artifacts and docs) is a card with its versions, and a message it sent
// another agent through conch mail is a card with where that ask is and
// the answer inside. Both are read from the agent's own tool calls: the
// publish's output names the link, the send's output the message's id.

/// The message a tool call sent through conch mail, by the id its output
/// begins with: the MCP tool's mail_send, or `conch mail send` run as a
/// command. nil for anything else, and for a send that was refused.
public func chatMailID(_ it: ChatItem) -> String? {
    guard it.kind == "tool", let t = it.tool else { return nil }
    let name = t.name ?? ""
    let sends: Bool
    if name == "mail_send" || name.hasSuffix("__mail_send") {
        sends = true
    } else if t.kind == "execute" {
        let cmd = chatToolLine(it).target
        sends = cmd.range(of: #"(^|[\s/])conch(\s+-m\s+\S+)?\s+mail\s+send\b"#, options: .regularExpression) != nil
    } else {
        sends = false
    }
    guard sends, let out = t.output else { return nil }
    let first = String(out.split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false).first ?? "")
    func isID(_ s: Substring) -> Bool { s.count > 1 && s.first == "m" && s.dropFirst().allSatisfy(\.isNumber) }
    if let w = first.split(separator: " ").first, isID(w) { return String(w) }
    for lead in ["the reply to ", "no reply to "] where first.hasPrefix(lead) {
        let rest = first.dropFirst(lead.count)
        let w = rest.prefix { $0 != ":" && $0 != " " }
        if isID(w) { return String(w) }
    }
    return nil
}

/// The tools that publish an artifact or a doc, by the end of their name;
/// reading one is not publishing it.
private let artifactPublishers = ["publish_files", "publish_version", "edit_version", "create_from_type", "copy_file"]

/// The claude.ai artifact a tool call published, as a one-link list (or
/// none): Claude Code's own Artifact tool, which says "Created a new
/// Artifact at URL" or "Updated the Artifact at URL" and names the type it
/// came from too, and the artifacts and docs servers' publishing tools,
/// whose reply names it in "url". Reads and lists name artifacts too, and
/// are not publishing.
public func chatArtifactLinks(_ it: ChatItem) -> [String] {
    guard it.kind == "tool", let t = it.tool, let out = t.output, !out.isEmpty else { return [] }
    let name = t.name ?? ""
    let link = #"https://claude\.ai/(?:code/)?artifact/[A-Za-z0-9_-]{8,}"#
    func first(_ pattern: String) -> String? {
        guard let re = try? NSRegularExpression(pattern: pattern),
              let m = re.firstMatch(in: out, range: NSRange(out.startIndex..., in: out)),
              let r = Range(m.range(at: m.numberOfRanges > 1 ? 1 : 0), in: out) else { return nil }
        return artifactBase(String(out[r]))
    }
    if name == "Artifact" {
        return first(#"^(?:Created a new|Updated the) Artifact at ("# + link + ")").map { [$0] } ?? []
    }
    let publishes = (name.hasPrefix("mcp__claude-artifacts__") && artifactPublishers.contains { name.hasSuffix("__" + $0) })
        || (name.hasPrefix("mcp__claude_ai_Claude_Docs__") && name.hasSuffix("__batch"))
    guard publishes else { return [] }
    return (first(#""url"\s*:\s*"("# + link + ")") ?? first(link)).map { [$0] } ?? []
}

/// One publish of an artifact: the label it was given, or "published".
public struct ChatArtifactPublish: Equatable, Sendable {
    public var item: String
    public var label: String
    public var at: Date?
}

/// An artifact a turn published, as one card where its last publish was.
public struct ChatArtifactCard: Equatable, Sendable {
    public var url: String
    public var turn: Int
    /// The title it was published under, when the call said one.
    public var title: String?
    /// "Doc" for one the Docs connector made, else "Page".
    public var kind = "Page"
    /// Newest first.
    public var publishes: [ChatArtifactPublish]
    public var items: [ChatItem]
    public var id: String { "artifact:\(turn):\(url)" }
}

/// A string field of a call's JSON input, by its path ("container.create.name").
func chatInputField(_ input: String?, _ path: String) -> String? {
    guard let d = input?.data(using: .utf8), var o: Any = try? JSONSerialization.jsonObject(with: d) else { return nil }
    for k in path.split(separator: ".") {
        guard let m = o as? [String: Any], let next = m[String(k)] else { return nil }
        o = next
    }
    guard let v = o as? String else { return nil }
    let s = v.trimmingCharacters(in: .whitespacesAndNewlines)
    return s.isEmpty ? nil : s
}

extension ChatArtifactCard {
    mutating func add(_ it: ChatItem) {
        let label = chatInputField(it.tool?.input, "label") ?? "published"
        publishes.insert(ChatArtifactPublish(item: it.id, label: label, at: it.tool?.ended ?? it.tool?.started ?? it.time), at: 0)
        items.append(it)
        let input = it.tool?.input
        if let t = chatInputField(input, "title") ?? chatInputField(input, "name") ?? chatInputField(input, "container.create.name") { title = t }
        if (it.tool?.name ?? "").hasPrefix("mcp__claude_ai_Claude_Docs__") { kind = "Doc" }
    }
}

/// Where an ask sent by conch mail is, for its card: "answered · 1m 12s",
/// "working", "waiting · codex is working".
public struct ChatMailTag: Equatable, Sendable {
    public enum Tone: Sendable, Equatable { case plain, working, done, failed }
    public var text: String
    public var tone: Tone
    public init(text: String, tone: Tone) {
        self.text = text
        self.tone = tone
    }
}

public func chatMailTag(_ m: Mail) -> ChatMailTag {
    func with(_ head: String) -> String { (m.why ?? "").isEmpty ? head : head + " · " + (m.why ?? "") }
    switch m.state {
    case Mail.replied:
        if let s = m.sent, let at = m.replies?.first?.at, at >= s {
            return ChatMailTag(text: "answered · " + chatDuration(at.timeIntervalSince(s)), tone: .done)
        }
        return ChatMailTag(text: "answered", tone: .done)
    case Mail.deliveredState: return ChatMailTag(text: "working", tone: .working)
    case Mail.held: return ChatMailTag(text: with("waiting"), tone: .plain)
    case Mail.cancelled: return ChatMailTag(text: "cancelled", tone: .plain)
    case Mail.undeliverable: return ChatMailTag(text: with("undeliverable"), tone: .failed)
    default: return ChatMailTag(text: m.state, tone: .plain)
    }
}

extension ChatAgents {
    /// How long the agents have taken altogether, first start to the last
    /// end (or now, while any runs); nil when none has started.
    public func took(now: Date = Date()) -> String? {
        let starts = agents.compactMap { $0.item.tool?.started }
        guard let first = starts.min() else { return nil }
        let last = running ? now : (agents.compactMap { $0.item.tool?.ended }.max() ?? first)
        let took = chatDuration(last.timeIntervalSince(first))
        return tokens > 0 ? "\(took) · \(humanCount(tokens)) tok" : took
    }

    /// Every agent's tokens added up; 0 when the server says none.
    public var tokens: Int { agents.reduce(0) { $0 + Int($1.item.tool?.tokens ?? 0) } }
}

/// A line that is only a harness's tag, as Claude Code heads a subagent's
/// answer with: "<tools-used-before-summary>Bash</tools-used-before-summary>",
/// "<summary>". Not a line that merely starts with one.
public func chatHarnessTag(_ line: String) -> Bool {
    line.range(of: #"^<([a-z][a-z0-9_-]*)>(.*</\1>)?$"#, options: .regularExpression) != nil
        || line.range(of: #"^</[a-z][a-z0-9_-]*>$"#, options: .regularExpression) != nil
}

/// The first line of what a subagent reported. Claude Code frames the
/// report: its tags, a "[Subagent hand-back] … The report follows:" line,
/// the report indented, then "agentId: …" and <usage>; only the report is
/// what it found.
public func chatAgentReport(_ output: String) -> String? {
    var lines = output.split(whereSeparator: \.isNewline).map { $0.trimmingCharacters(in: .whitespaces) }
    if let frame = lines.firstIndex(where: { $0.hasPrefix("[Subagent hand-back]") }) {
        lines = Array(lines[(frame + 1)...])
    }
    return lines.first { !$0.isEmpty && !chatHarnessTag($0) && !$0.hasPrefix("agentId: ") }
}

extension ChatAgent {
    /// How long it has taken and what it used: "22s · 14k" as board 19
    /// has it, or "9s · 1 step" from a server that does not count tokens.
    /// A running agent counts to now even when its call says it ended,
    /// which Claude Code's Task call can before the agent has.
    public func took(now: Date = Date()) -> String {
        guard let s = item.tool?.started else { return steps.isEmpty ? "" : "\(steps.count) steps" }
        let end = running ? now : (item.tool?.ended ?? now)
        let took = chatDuration(end.timeIntervalSince(s))
        if let t = item.tool?.tokens, t > 0 { return "\(took) · \(humanCount(Int(t)))" }
        let n = steps.filter { $0.kind == "tool" }.count
        return n == 0 ? took : "\(took) · \(n) step\(n == 1 ? "" : "s")"
    }
}

/// What an agent written to is doing while the message is open, as board
/// 19C says it under its mark: "On fix-retry-tests · writing the test",
/// from its branch and what it last reported, else its state.
public func chatMailProgress(name: String, branch: String?, state: AgentState?, message: String?) -> String {
    var doing = (message ?? "").split(whereSeparator: \.isNewline).first.map { $0.trimmingCharacters(in: .whitespaces) } ?? ""
    if doing.isEmpty {
        switch state {
        case .working: doing = "working"
        case .blocked: doing = "waiting on you"
        case .done, .idle: doing = "has not answered yet"
        default: doing = "is on it"
        }
    }
    if let b = branch, !b.isEmpty { return "On \(b) · \(doing)" }
    return "\(name) · \(doing)"
}

/// The answers to head with the chat's own mark and name: in a chat that
/// has written to other agents, each answer that follows something else,
/// so a conversation of several reads as who said what (board 19C). A
/// chat that wrote to nobody heads nothing.
public func chatTeamHeads(_ rows: [ChatRow]) -> Set<String> {
    guard rows.contains(where: { if case .mail = $0 { return true } else { return false } }) else { return [] }
    var out = Set<String>()
    var after = false
    for r in rows {
        if case .assistant(let it) = r {
            if !after { out.insert(it.id) }
            after = true
        } else if case .end = r {
            continue
        } else {
            after = false
        }
    }
    return out
}
