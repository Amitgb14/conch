import Foundation

// How the window is laid out and how a pane's terminal is sized, apart
// from drawing either: config.toml's [app] (internal/config AppCfg), the
// tabs grouped by machine for the sidebar, the letterbox a pane is drawn
// in while another window holds its size, the scratch layer's pane, and
// the ports a pane listens on.

// MARK: [app]

/// Where the tabs go.
public enum TabPlacement: String, Equatable, Sendable {
    /// Above the panes, as the TUI's tab bar.
    case top
    /// In the sidebar, above the tree, grouped under each machine.
    case left
    /// Down the far side of the panes.
    case right
}

/// config.toml's [app]: how Conch.app draws its window.
public struct AppLook: Equatable, Sendable {
    public var tabs: TabPlacement = .top
    public var compact = false
    public var glass = false
    public var ports = true
    public var scratchKey = false
    /// The TUI's prefix keys in the panes, on unless [app] prefix_keys is
    /// false.
    public var prefixKeys = true
    /// The window's own text, as a scale (text_size in percent), and the
    /// terminal's font size in points (font_size), each kept in range.
    public var textScale: Double = 1
    public var fontSize: Double = AppLook.fontDefault
    /// [app] icons and icon_style: the set and style Settings draws its
    /// sections with, which the window's sidebar follows too.
    public var iconSet: SettingsIconSet = .lucide
    public var iconStyle: SettingsIconStyle = .plain
    /// [app] background and the settings beside it: a scene behind the
    /// window (Backgrounds.swift).
    public var scene = SceneLook()
    /// [chat]: how a chat reads (ChatLook.swift).
    public var chat = ChatLook()

    public static let textRange = 0.8...1.6
    public static let fontRange = 9.0...28.0
    public static let fontDefault = 14.0
    /// The steps ⇧⌘+ and ⇧⌘− move the window's text through, and the
    /// settings page offers.
    public static let textSteps: [Double] = [0.8, 0.9, 1.0, 1.1, 1.25, 1.4, 1.6]

    public init(tabs: TabPlacement = .top, compact: Bool = false, glass: Bool = false, ports: Bool = true, scratchKey: Bool = false, prefixKeys: Bool = true) {
        self.tabs = tabs
        self.compact = compact
        self.glass = glass
        self.ports = ports
        self.scratchKey = scratchKey
        self.prefixKeys = prefixKeys
    }

    /// The next step of the window's text, bigger or smaller, from where it is.
    public static func textStep(from scale: Double, bigger: Bool) -> Double {
        if bigger { return textSteps.first { $0 > scale + 0.001 } ?? textSteps.last! }
        return textSteps.last { $0 < scale - 0.001 } ?? textSteps.first!
    }

    /// The terminal's font a point bigger or smaller, in range.
    public static func fontStep(from size: Double, bigger: Bool) -> Double {
        min(max((size + (bigger ? 1 : -1)).rounded(), fontRange.lowerBound), fontRange.upperBound)
    }

    /// Read from config.toml; what is missing or not understood is the
    /// default, as the Go side reads it.
    public init(toml: String?) {
        tabs = TabPlacement(rawValue: tomlSetting("app", "tabs", in: toml) ?? "") ?? .top
        compact = tomlSetting("app", "density", in: toml) == "compact"
        glass = tomlSetting("app", "sidebar", in: toml) == "glass"
        ports = tomlSetting("app", "ports", in: toml) != "false"
        scratchKey = tomlSetting("app", "scratch_key", in: toml) == "true"
        prefixKeys = tomlSetting("app", "prefix_keys", in: toml) != "false"
        // A whole number, as Go reads it (an int): 112.5 is not understood
        // there, so it is not here either, rather than the app quietly using
        // what conch's settings would refuse.
        if let v = tomlSetting("app", "text_size", in: toml).flatMap(Int.init).map(Double.init), v > 0 {
            textScale = min(max(v / 100, Self.textRange.lowerBound), Self.textRange.upperBound)
        }
        if let v = tomlSetting("app", "font_size", in: toml).flatMap(Double.init), v > 0 {
            fontSize = min(max(v, Self.fontRange.lowerBound), Self.fontRange.upperBound)
        }
        iconSet = SettingsIconSet(rawValue: tomlSetting("app", "icons", in: toml) ?? "") ?? .lucide
        iconStyle = SettingsIconStyle(rawValue: tomlSetting("app", "icon_style", in: toml) ?? "") ?? .plain
        scene = SceneLook(toml: toml)
        chat = ChatLook(toml: toml)
    }
}

// MARK: tabs by machine

/// One machine's tabs in the sidebar, by their place in the layout (for
/// ⌘1–9 and selecting one).
public struct TabGroup: Equatable, Sendable {
    public var machine: String
    public var indices: [Int]
    public init(machine: String, indices: [Int]) {
        self.machine = machine
        self.indices = indices
    }
}

/// The machine a tab belongs to: its focused pane's, or that of the
/// branch, project or files it shows.
public func machine(ofKey k: String) -> String {
    // A chat or a workbench's shell yet to start stands for an agent pane:
    // its machine, not "chat" or "benchshell" read off the key's front.
    if let p = parseChatKey(k) ?? parseBenchShellKey(k) { return unkey(p).machine }
    if let c = parseChangesKey(k) { return c.machine }
    if let s = parseSessionsKey(k) { return s.machine }
    if let s = parseMailKey(k) { return s.machine }
    if let c = parseCommitsKey(k) { return c.machine }
    if let f = parseFilesKey(k) { return f.machine }
    if let s = parseSetupKey(k) { return s.machine }
    if parseBrowserKey(k) != nil { return "local" } // a page is shown on this computer
    if let p = parseMobileKey(k) { return p.machine }
    if let t = parseTaskKey(k) { return t.machine }
    return unkey(k).machine
}

/// The tabs grouped by machine, machines in the order given (this computer
/// first, as the tree has them) and any not in it after, tabs in their
/// own order within each. A machine with no tabs has no group.
public func tabGroups(_ tabs: [Tab], machines order: [String]) -> [TabGroup] {
    var groups: [TabGroup] = []
    for (i, t) in tabs.enumerated() {
        let m = machine(ofKey: t.focused)
        if let g = groups.firstIndex(where: { $0.machine == m }) {
            groups[g].indices.append(i)
        } else {
            groups.append(TabGroup(machine: m, indices: [i]))
        }
    }
    let rank: (String) -> Int = { order.firstIndex(of: $0) ?? order.count }
    let firstSeen = groups.map(\.machine)
    return groups.sorted { a, b in
        let ra = rank(a.machine), rb = rank(b.machine)
        if ra != rb { return ra < rb }
        return (firstSeen.firstIndex(of: a.machine) ?? 0) < (firstSeen.firstIndex(of: b.machine) ?? 0)
    }
}

// MARK: letterbox

/// A pane's size in cells.
public struct CellSize: Equatable, Sendable {
    public var cols: Int
    public var rows: Int
    public init(cols: Int, rows: Int) {
        self.cols = cols
        self.rows = rows
    }
}

/// What a terminal's cells measure, and the padding round its grid, in
/// points.
public struct CellMetrics: Equatable, Sendable {
    public var cellWidth: Double
    public var cellHeight: Double
    public var padX: Double
    public var padY: Double
    public init(cellWidth: Double, cellHeight: Double, padX: Double, padY: Double) {
        self.cellWidth = cellWidth
        self.cellHeight = cellHeight
        self.padX = padX
        self.padY = padY
    }

    /// How many cells a space of this many points holds: what to ask the
    /// server for.
    public func room(width: Double, height: Double) -> CellSize? {
        guard cellWidth > 0, cellHeight > 0 else { return nil }
        let c = Int(((width - 2 * padX) / cellWidth).rounded(.down))
        let r = Int(((height - 2 * padY) / cellHeight).rounded(.down))
        guard c > 0, r > 0 else { return nil }
        return CellSize(cols: c, rows: r)
    }

    /// The points a terminal of exactly this many cells takes, padding
    /// included: the letterbox's terminal.
    public func points(for s: CellSize) -> (width: Double, height: Double) {
        (Double(s.cols) * cellWidth + 2 * padX, Double(s.rows) * cellHeight + 2 * padY)
    }

    /// Where Ghostty draws the first cell in a space of this many points:
    /// with window-padding-balance = true the space a whole cell does not
    /// fill is split each side rather than left on the right, and the top
    /// is capped at the side padding plus half a cell (Ghostty 1.4's
    /// balancePadding, worked in pixels and floored as it does). Whatever
    /// draws over the grid — copy mode — starts here.
    public func gridOrigin(width: Double, height: Double, scale: Double) -> (x: Double, y: Double) {
        guard scale > 0, cellWidth > 0, cellHeight > 0 else { return (padX, padY) }
        let px = { (v: Double) in Int((v * scale).rounded()) }
        let sw = px(width), sh = px(height), cw = max(1, px(cellWidth)), ch = max(1, px(cellHeight))
        let ex = px(padX), ey = px(padY)
        let cols = max(1, max(0, sw - 2 * ex) / cw), rows = max(1, max(0, sh - 2 * ey) / ch)
        let left = max(0, (sw - cols * cw) / 2)
        let top = min(max(0, (sh - rows * ch) / 2), (2 * ex + cw) / 2)
        return (Double(left) / scale, Double(top) / scale)
    }

    /// gridOrigin for a terminal inset in its pane's box, from the box's
    /// top left: what draws over the whole box (copy mode) starts here.
    public func gridOrigin(inBox width: Double, height: Double, scale: Double,
                           inset: TerminalInset = .pane) -> (x: Double, y: Double) {
        let g = gridOrigin(width: max(0, width - inset.left - inset.right),
                           height: max(0, height - inset.top - inset.bottom), scale: scale)
        return (inset.left + g.x, inset.top + g.y)
    }
}

/// The space round a pane's terminal in its box, in points: the box shows
/// the pane's colour there and the terminal's own padding starts inside.
public struct TerminalInset: Equatable, Sendable {
    public var left: Double
    public var right: Double
    public var top: Double
    public var bottom: Double
    public static let pane = TerminalInset(left: 8, right: 4, top: 6, bottom: 4)
}

/// The room a raw pane's space holds, kept up to date. The space is what
/// the last layout gave; the cells are what the terminal measures now.
/// A font size change alters the cells with no layout at all, so a room
/// worked out only when laid out went stale: the server was told 244
/// columns while Ghostty drew 231, and every repaint of an agent's screen
/// landed on the wrong rows — one reply piled on itself (2026-11-30).
public struct RoomWatch: Equatable, Sendable {
    public private(set) var width: Double?
    public private(set) var height: Double?
    /// The room last said to attach.
    public private(set) var said: CellSize?
    public init() {}

    /// A layout gave the pane this space: the room it holds with these
    /// cells, when that is not what was said — to be said now.
    public mutating func laidOut(width: Double, height: Double, metrics: CellMetrics?) -> CellSize? {
        self.width = width
        self.height = height
        guard let r = metrics?.room(width: width, height: height), r != said else { return nil }
        said = r
        return r
    }

    /// Whether the cells measured now make a different room of the same
    /// space: the pane is to be laid out again, which says it.
    public func stale(_ metrics: CellMetrics?) -> Bool {
        guard let width, let height, let r = metrics?.room(width: width, height: height) else { return false }
        return r != said
    }
}

/// Whether a pane is drawn letterboxed: its size is known and is not what
/// this window has room for — another window holds it. Unknown either way
/// is not a letterbox: the terminal fills its space, as before.
public func letterboxed(pane: CellSize?, room: CellSize?) -> Bool {
    guard let pane, let room, pane.cols > 0, pane.rows > 0 else { return false }
    return pane != room
}

/// What the letterbox says over the space it leaves.
public func letterboxNote(_ pane: CellSize) -> String {
    "Sized \(pane.cols)×\(pane.rows) for another window, which was typed in last · click or type here to take it"
}

/// A font size at which a pane of this many cells fits a space, for the
/// palette's preview, which shows a pane whole without resizing it: no
/// bigger than base, and no smaller than a size that can still be read.
public func fittingFontSize(base: Double, metrics: CellMetrics, pane: CellSize, width: Double, height: Double, smallest: Double = 6) -> Double {
    guard metrics.cellWidth > 0, metrics.cellHeight > 0, pane.cols > 0, pane.rows > 0 else { return base }
    let (w, h) = metrics.points(for: pane)
    let scale = min(1, width / w, height / h)
    return max(smallest, (base * scale * 2).rounded(.down) / 2)
}

// MARK: conch attach

/// Whether this conch's attach takes -raw: the program's own output for
/// the pane's terminal to draw (pane.raw.v1), rather than conch's screen.
public func attachRaws(_ usage: String) -> Bool { usage.contains("[-raw]") }

/// Whether a machine's server gives raw output.
public func serverRaws(_ capabilities: [String]?) -> Bool { capabilities?.contains("pane.raw.v1") == true }

// MARK: the scratch layer

/// The name a project's scratch layer pane is given, which is how it is
/// found again, by the TUI too.
public let scratchName = "Scratch"

/// The project's scratch pane if it has one running: named so, in that
/// project (nil: a machine's, outside every project), started by nobody —
/// an agent's helper is not one.
public func scratchPane(_ panes: [PaneInfo], project: String?) -> PaneInfo? {
    panes.first { $0.running && $0.projectID == project && $0.name == scratchName && $0.createdBy == nil && $0.agent == nil }
}

/// The scratch pane for the workspace on screen: one it shows. Each
/// workspace has its own — option-space in workspace 2 brought workspace
/// 1's up, a pane listed in 1's tree while it floated over 2's tabs — and
/// a new one joins the workspace it was started in. A project two
/// workspaces both show shares its scratch, as it shares its panes.
public func scratchPane(_ snap: Snapshot, in ws: Workspace?, machine: String, project: String?) -> PaneInfo? {
    scratchPane(snap.shown(in: ws, machine: machine), project: project)
}

/// Whether the scratch layer on screen has lost its pane — closed, its
/// shell exited, or gone while the machine was away — and so must come
/// down: left up, it showed "no pane p218" and Ghostty's failure over
/// the splits, and option-space hid it rather than starting a new one.
public func scratchLost(_ shown: String?, pane: PaneInfo?) -> Bool {
    guard shown != nil else { return false }
    guard let pane else { return true }
    return !pane.running
}

// MARK: ports

/// A listening port as a pane's header says it: ":4317" here, the machine
/// named for one elsewhere.
public func portLabel(_ port: Int, machine: String) -> String {
    machine == "local" ? ":\(port)" : "\(machine):\(port)"
}

/// What reaches a port on another machine from this one: an ssh tunnel,
/// to copy and run, then opened as this computer's own.
public func forwardCommand(host: String, port: Int) -> String {
    "ssh -N -L \(port):localhost:\(port) \(host)"
}

// MARK: quitting

/// What the Conch menu says under Quit: the panes go on without the app.
public func runOnNote(panes: Int) -> String {
    switch panes {
    case 0: return "Nothing is running in conch server."
    case 1: return "1 pane keeps running in conch server. Open Conch again, or the TUI, to see it."
    default: return "\(panes) panes keep running in conch server. Open Conch again, or the TUI, to see them."
    }
}

/// What a find bar says of Ghostty's search: which match of how many.
public func rawSearchNote(selected: Int?, total: Int) -> String {
    if total == 0 { return "Not found" }
    if let s = selected { return "\(s + 1) of \(total)" }
    return total == 1 ? "1 match" : "\(total) matches"
}

/// Whether this conch's attach takes -view: a raw view that never resizes
/// the pane or takes its size, for the palette's preview.
public func attachViews(_ usage: String) -> Bool { usage.contains("[-view]") }

// MARK: who a click gives the keyboard to

/// Who a click in the main window gives the keyboard to.
public enum ClickOwner: Equatable, Sendable {
    /// The terminal it landed in.
    case terminal
    /// The sidebar, whose keys then move its cursor.
    case sidebar
    /// Nobody new: the toolbar, the status bar's buttons (the monitor, the
    /// usage chip, Settings), a split's header — the keyboard stays where
    /// it was. Once every click outside a terminal gave it to the
    /// sidebar, which lit the sidebar's cursor on some row no one had
    /// touched, and took typing away from the pane.
    case unchanged
}

/// Who a click gives the keyboard to, from where it landed: inTerminal
/// when it hit a terminal's view; x and y in the window's points from its
/// bottom left; the sidebar's width when it is on screen (nil when not),
/// and the status bar's height along the bottom.
public func clickOwner(inTerminal: Bool, x: Double, y: Double, sidebarWidth: Double?, statusBar: Double, windowHeight: Double, toolbar: Double) -> ClickOwner {
    if inTerminal { return .terminal }
    guard let w = sidebarWidth, x >= 0, x <= w, y > statusBar, y < windowHeight - toolbar else { return .unchanged }
    return .sidebar
}

/// The room a scaled window's text needs in the sidebar on top of the width
/// dragged to: the default width's share of the scale, so a drag still
/// moves the edge with the pointer.
public func sidebarExtra(scale: Double, base: Double = 250) -> Double { max(0, (scale - 1) * base) }

/// The sidebar row a tab is shown by: a pane's own row, a branch's
/// changes its branch, a project's files or sessions their rows, its
/// commit graph or agent setup the project; nil for a tab with none (a
/// web page). The keyboard's cursor in the sidebar follows the tab in
/// front by this — it used to stay where it was last put, so the row lit
/// in the sidebar named a terminal while the window showed a branch.
public func treeRow(forTab k: String) -> String? {
    if parseBrowserKey(k) != nil { return nil }
    if let p = parseChatKey(k) ?? parseBenchShellKey(k) { return "pane:" + p }
    if let t = parseTaskKey(k) { return "gt:\(t.machine):\(t.group):\(t.branch)" }
    if let c = parseChangesKey(k) { return "b:\(key(c.machine, c.project)):\(c.branch)" }
    if let f = parseFilesKey(k) { return "s:\(key(f.machine, f.project)):files" }
    if let s = parseSessionsKey(k) { return "s:\(key(s.machine, s.project)):sessions" }
    if let s = parseMailKey(k) { return "p:\(key(s.machine, s.project))" }
    if let c = parseCommitsKey(k) { return "p:\(key(c.machine, c.project))" }
    if let s = parseSetupKey(k) { return "p:\(key(s.machine, s.project))" }
    if let p = parseMobileKey(k) { return "p:\(key(p.machine, p.project))" }
    return "pane:" + k
}
