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
    /// browser.open on a browser already open: "go", "reload", "close";
    /// nil opens one.
    public var action: String?
    /// The browser it is for, by browserID: the server has picked it.
    public var browser: String?

    public init(panes: [String]? = nil, url: String? = nil, name: String? = nil, split: String? = nil, beside: String? = nil, why: String? = nil,
                action: String? = nil, browser: String? = nil) {
        self.panes = panes
        self.url = url
        self.name = name
        self.split = split
        self.beside = beside
        self.why = why
        self.action = action
        self.browser = browser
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

/// The capability a server names when it keeps the browsers windows hold
/// (proto.CapBrowserList).
public let capBrowserList = "browser.list.v1"

/// One browser a window holds, as told to a server (browser.state).
public struct BrowserInfo: Codable, Equatable, Sendable {
    public var id: String
    public var url: String
    public var title: String?
    public var panes: [String]?
    public var window: String?
    public var shown: Bool?

    public init(id: String, url: String, title: String? = nil, panes: [String]? = nil, window: String? = nil, shown: Bool? = nil) {
        self.id = id
        self.url = url
        self.title = title
        self.panes = panes
        self.window = window
        self.shown = shown
    }
}

/// A browser's ID for commands: short, the same for as long as the browser
/// is open in that window — so `conch browse ls` and the next command
/// agree — and different in another window that happens to hold the same
/// address. FNV-1a, since Swift's own hash changes every launch.
public func browserID(window: String, key: String) -> String {
    var h: UInt64 = 0xcbf2_9ce4_8422_2325
    for b in (window + "\u{0}" + key).utf8 {
        h ^= UInt64(b)
        h = h &* 0x100_0000_01b3
    }
    return "b" + String(String(h, radix: 16).suffix(6))
}

extension Layout {
    /// The browsers in these tabs as one machine's server is told of them:
    /// each with the panes of that machine in the same tab, which is what
    /// "the browser beside an agent" means there. `page` gives a browser's
    /// address and title when it has loaded one.
    public func browsers(window: String, machine: String, page: (String) -> (url: String, title: String)?) -> [BrowserInfo] {
        var out: [BrowserInfo] = []
        for (i, t) in tabs.enumerated() {
            let leaves = t.root.panes
            let panes = leaves.compactMap { k -> String? in
                guard isPaneKey(k) else { return nil }
                let (m, id) = unkey(k)
                return m == machine ? id : nil
            }
            for k in leaves {
                guard let address = parseBrowserKey(k) else { continue }
                let p = page(k)
                let url = p.map { $0.url.isEmpty ? address : $0.url } ?? address
                let title = p?.title ?? ""
                out.append(BrowserInfo(id: browserID(window: window, key: k), url: url, title: title.isEmpty ? nil : title,
                                       panes: panes.isEmpty ? nil : panes, window: window, shown: i == active ? true : nil))
            }
        }
        return out
    }

    /// The browser key in these tabs with that ID, if this window holds it.
    public func browserKey(id: String, window: String) -> String? {
        tabs.flatMap(\.root.panes).first { parseBrowserKey($0) != nil && browserID(window: window, key: $0) == id }
    }
}
