import Foundation

// How a chat reads, from [chat] in config.toml (board 21 of the Agent
// Chat canvas): the pair of faces it is set in, its size, how wide the
// conversation runs and whether the agent's thinking is open.

/// A chat's faces: the sans for what is said, the mono beside it for
/// commands, paths and output. All bundled with the app (OFL).
public enum ChatStyle: String, CaseIterable, Sendable {
    case geist, plex, inter

    public var sans: String {
        switch self {
        case .geist: return "Geist"
        case .plex: return "IBM Plex Sans"
        case .inter: return "Inter"
        }
    }

    public var mono: String {
        switch self {
        case .geist: return "Geist Mono"
        case .plex: return "IBM Plex Mono"
        case .inter: return "JetBrains Mono"
        }
    }

    public var title: String {
        switch self {
        case .geist: return "Geist"
        case .plex: return "IBM Plex"
        case .inter: return "Inter + JetBrains Mono"
        }
    }

    public var detail: String {
        switch self {
        case .geist: return "Geist + Geist Mono · the default"
        case .plex: return "Plex Sans + Plex Mono · warmer"
        case .inter: return "close to the app before"
        }
    }

    /// What config.toml says for it: the default is written as nothing.
    public var setting: String { self == .geist ? "" : rawValue }
}

/// Small, Default, Large: answers at 14, 15 or 17 points.
public enum ChatTextSize: String, CaseIterable, Sendable {
    case small, normal = "default", large

    /// How much every size in a chat is multiplied by.
    public var scale: Double {
        switch self {
        case .small: return 14.0 / ChatType.body
        case .normal: return 1
        case .large: return 17.0 / ChatType.body
        }
    }

    public var setting: String { self == .normal ? "" : rawValue }
}

public struct ChatLook: Equatable, Sendable {
    public var style: ChatStyle = .geist
    public var size: ChatTextSize = .normal
    /// The conversation fills the pane rather than a centred column.
    public var wide = false
    /// The agent's thinking open as it comes, rather than folded.
    public var thinkingShown = false

    public init() {}

    public init(toml: String?) {
        style = ChatStyle(rawValue: tomlSetting("chat", "style", in: toml) ?? "") ?? .geist
        size = ChatTextSize(rawValue: tomlSetting("chat", "text_size", in: toml) ?? "") ?? .normal
        wide = tomlSetting("chat", "width", in: toml) == "wide"
        thinkingShown = tomlSetting("chat", "thinking", in: toml) == "shown"
    }

    /// The conversation's width: nil fills the pane.
    public var column: Double? { wide ? nil : ChatType.column }
}

/// The face a chat's text is set in: the style's sans, or its mono for
/// code and under the Terminal style — or, where the style's faces are not
/// there, Geist's, and nil for the system's own where those are not either,
/// as under `swift run`.
public func chatFace(monospaced: Bool, terminalStyle: Bool, available: Set<String>, style: ChatStyle = .geist) -> String? {
    let mono = monospaced || terminalStyle
    for s in [style, .geist] {
        let face = mono ? s.mono : s.sans
        if available.contains(face) { return face }
    }
    return nil
}
