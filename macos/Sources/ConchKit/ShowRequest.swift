import Foundation

// What an agent asks the window for from the command line: panes put in
// front of the person (`conch show`, view.show) and a page opened in a
// browser (`conch browse`, browser.open). The server only carries both;
// the arrangement is the window's, so it is decided here, where it can
// be tested without AppKit.

/// The capability Conch.app names in its hello so the server passes it
/// browser.open (proto.ClientCapBrowser).
public let clientCapBrowser = "browser.show.v1"

/// A view.show or browser.open request as the server sends it.
public struct ShowRequest: Decodable, Equatable, Sendable {
    public var panes: [String]?
    public var url: String?
    public var name: String?
    /// "right", "down", or nothing for a tab of its own.
    public var split: String?
    /// The pane to split beside — the asking agent's, usually.
    public var beside: String?
    public var why: String?

    public init(panes: [String]? = nil, url: String? = nil, name: String? = nil, split: String? = nil, beside: String? = nil, why: String? = nil) {
        self.panes = panes
        self.url = url
        self.name = name
        self.split = split
        self.beside = beside
        self.why = why
    }

    /// The direction asked for: right is side by side, down stacked.
    /// Anything else — an older or newer word — is a tab of its own.
    public var axis: SplitNode.Axis? {
        switch split {
        case "right": return .horizontal
        case "down": return .vertical
        default: return nil
        }
    }
}

extension Layout {
    /// Puts panes in front of the person as asked. Without a direction, one
    /// pane is shown where it is (or in a tab of its own) and several are
    /// gathered side by side in a tab, named; with one, each is split in
    /// beside `beside` when this window shows it, else beside whatever has
    /// the keyboard — one after the other, so three asked for right make a
    /// row, not a pile on the first.
    public mutating func show(_ keys: [String], name: String?, axis: SplitNode.Axis?, beside: String?) {
        var seen = Set<String>()
        let keys = keys.filter { seen.insert($0).inserted }
        guard !keys.isEmpty else { return }
        guard let axis else {
            if keys.count == 1 { open(keys[0]) } else { gather(keys, name: name) }
            return
        }
        var at = beside.flatMap { tab(showing: $0) != nil ? $0 : nil } ?? focused
        for k in keys where k != at {
            split(axis, with: k, beside: at)
            at = k
        }
        if let n = name, !n.isEmpty, keys.count > 1, tabs.indices.contains(active) { tabs[active].name = n }
        if let last = keys.last { focus(last) }
    }
}
