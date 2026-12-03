import Foundation

// Agent Chat's type and command cards, as board 18 of the Agent Chat
// canvas draws them: prose in Geist, every command, path and output in
// Geist Mono, the lines about the work small and grey under the answer,
// and each command a card of its own — the command after its $, how it
// ended and how long it took, and a failure's output open with the lines
// that say why in red.

/// The sizes a chat is set in, in points, before the window's Text Size.
public enum ChatType {
    /// Messages and answers.
    public static let body = 15.0
    /// Commands, paths, output and code.
    public static let code = 13.0
    /// What a turn did, how long it took, what was allowed.
    public static let meta = 12.5
    /// BASH, EDIT: a card's kind.
    public static let badge = 11.0
    /// The conversation's column, centred in the pane.
    public static let column = 720.0

    /// SwiftUI adds spacing between lines rather than taking a line
    /// height, so 15 points at 1.65 is 9.75 points between lines.
    public static func spacing(size: Double, lineHeight: Double) -> Double {
        max(((size * lineHeight - size) * 100).rounded() / 100, 0)
    }
}

/// The face a chat's text is set in: Geist for what is said and Geist
/// Mono for code — both bundled with the app (OFL) — or nil for the
/// system's own where they are not there, as under `swift run`. The
/// Terminal style is monospace everywhere, the chat included.
public func chatFace(monospaced: Bool, terminalStyle: Bool, available: Set<String>) -> String? {
    if monospaced || terminalStyle { return available.contains("Geist Mono") ? "Geist Mono" : nil }
    return available.contains("Geist") ? "Geist" : nil
}

/// A failed command's exit code, from the line Claude Code puts first in
/// its output ("Exit code 1"); nil when the first line says nothing of it.
public func chatExitCode(_ output: String) -> Int? {
    let first = output.split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false).first ?? ""
    let line = first.trimmingCharacters(in: .whitespaces)
    guard line.hasPrefix("Exit code ") else { return nil }
    return Int(line.dropFirst("Exit code ".count).trimmingCharacters(in: .whitespaces))
}

/// A command's output without the exit-code line its card already says.
public func chatCommandOutput(_ output: String) -> String {
    guard chatExitCode(output) != nil else { return output }
    let parts = output.split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false)
    return parts.count > 1 ? String(parts[1]) : ""
}

/// How a line of output reads: a failure, a pass, or neither.
public enum ChatOutputTone: Sendable, Equatable { case plain, pass, fail }

/// A line of a command's output by how it starts — a test's FAIL or ok,
/// an error, a panic — never by a word somewhere inside it.
public func chatOutputTone(_ line: String) -> ChatOutputTone {
    let l = line.trimmingCharacters(in: .whitespaces)
    for p in ["--- FAIL", "FAIL", "error:", "Error:", "ERROR", "panic:", "fatal:"] where l.hasPrefix(p) { return .fail }
    if l == "PASS" || l.hasPrefix("ok ") || l.hasPrefix("--- PASS") { return .pass }
    return .plain
}

/// A command card's status: "✓ 41s", "exit 1 · 3.2s", "running 42s".
public struct ChatCommandStatus: Sendable, Equatable {
    public var text: String
    public var tone: ChatOutputTone
    public init(text: String, tone: ChatOutputTone) {
        self.text = text
        self.tone = tone
    }
}

public func chatCommandStatus(_ t: ChatToolCall, now: Date = Date()) -> ChatCommandStatus {
    let end = t.status == "running" ? now : t.ended
    let took = t.started.flatMap { s in end.map { chatCommandTook($0.timeIntervalSince(s)) } }
    switch t.status {
    case "running":
        return ChatCommandStatus(text: took.map { "running " + $0 } ?? "running", tone: .plain)
    case "failed":
        let head = chatExitCode(t.output ?? "").map { "exit \($0)" } ?? "failed"
        return ChatCommandStatus(text: took.map { head + " · " + $0 } ?? head, tone: .fail)
    default:
        return ChatCommandStatus(text: took.map { "✓ " + $0 } ?? "✓", tone: .pass)
    }
}

/// How long a command took, to the tenth under ten seconds, where a
/// test run's 3.2s and 0.4s are worth telling apart.
func chatCommandTook(_ s: TimeInterval) -> String {
    if s < 1 { return "<1s" }
    if s < 10 {
        let tenths = (s * 10).rounded() / 10
        return tenths == tenths.rounded() ? "\(Int(tenths))s" : String(format: "%.1fs", tenths)
    }
    return chatDuration(s)
}
