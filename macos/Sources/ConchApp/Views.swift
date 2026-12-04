import AppKit
import ConchKit
import SwiftUI

// Direction A of the design (the Conch Desktop Directions artifact): one
// toolbar with the workspaces, a search field and what is waiting; the
// tree in a sidebar; underlined tabs; splits as cards with gaps; a status
// bar — and C's answer buttons on an agent waiting for you.

/// The window's colours: the current conch theme's (ConchKit/Themes.swift),
/// so changing it repaints everything that reads these.
@MainActor
enum Theme {
    static var current = ConchTheme.conch
    /// conch's `[ui] icons`, which decides how agents are marked.
    static var icons = IconMode.text
    /// How the chrome is drawn (View → Style): standard, or Ink.
    static var style = AppStyle.standard
    /// The window's own text, as a scale ([app] text_size).
    static var textScale = 1.0
    /// How a chat reads ([chat] style, text_size, width, thinking).
    static var chat = ChatLook()

    static func ns(_ c: RGB) -> NSColor { NSColor(srgbRed: c.r, green: c.g, blue: c.b, alpha: 1) }
    static func color(_ c: RGB) -> Color { Color(nsColor: ns(c)) }

    static var terminal: NSColor { ns(current.bg) }
    static var fg: NSColor { ns(current.fg) }
    static var window: Color { color(current.bg) }
    static var chrome: Color { color(current.chrome) }
    static var side: Color { color(current.sidebar) }
    static var raise: Color { color(current.raised) }
    /// A step above raise: a control on a card (Settings' fields, segments).
    static var raise2: Color {
        Color(nsColor: ns(current.raised).blended(withFraction: 0.07, of: current.light ? .black : .white) ?? ns(current.raised))
    }
    static var paneHeader: Color { color(current.paneHeader) }
    static var well: Color { color(current.well) }
    static var line: Color { color(current.border) }
    static var line2: Color { color(current.border2) }
    static var text: Color { color(current.fg) }
    static var text2: Color { color(current.fg2) }
    static var muted: Color { color(current.muted) }
    static var accent: Color { color(current.line) }
    static var accentDeep: Color { color(current.accent) }
    static var selectedText: Color { color(current.selFG) }
    static var ok: Color { color(current.ok) }
    static var warn: Color { color(current.warn) }
    static var onWarn: Color { color(current.onWarn) }
    static var err: Color { color(current.err) }
    /// Full access in a chat (board 23, B): a deep red on a faint tint at
    /// regular weight — a setting, not an alarm, which keeps err for
    /// failures. A dark theme's dark red would vanish, so there a muted rose.
    static var full: Color { color(RGB(current.light ? "#8E2A21" : "#C9877F")) }
    static var fullTint: Color { color(RGB(current.light ? "#FBF3F1" : "#2B201F")) }
    static var work: Color { color(current.work) }
    /// A merge, and a range compared in the graph: the theme's own purple.
    static var merged: Color { color(RGB("#A371F7")) }

    /// An agent's own colour (agentColor), or muted for one it has none for.
    static func agent(_ name: String?) -> Color { markColor(name, on: current.bg, text: current.fg).map(color) ?? muted }
}

extension NSColor {
    convenience init(hex: UInt32) {
        self.init(srgbRed: CGFloat((hex >> 16) & 0xFF) / 255, green: CGFloat((hex >> 8) & 0xFF) / 255,
                  blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
    }
}

// MARK: - pieces

struct Pill: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let text: String
    let fg: Color
    let bg: Color
    /// A working agent's: the TUI's spinner turns in front of the text.
    var spins = false

    var body: some View {
        let _ = look
        Group {
            if spins {
                TimelineView(.periodic(from: spinnerEpoch, by: spinnerInterval)) { ctx in
                    Text(spinnerFrame(at: ctx.date) + (text.isEmpty ? "" : " " + text))
                }
            } else {
                Text(text)
            }
        }
        .font(.ui(size: 11, weight: .semibold)).foregroundStyle(fg)
        .padding(.horizontal, 7).padding(.vertical, 2)
        .background(RoundedRectangle(cornerRadius: Theme.ink ? 0 : 20).fill(bg))
        .overlay(RoundedRectangle(cornerRadius: 0).strokeBorder(Theme.ink ? Theme.inkLine : .clear, lineWidth: 1.5))
    }

    static func state(_ s: AgentState?) -> Pill? {
        switch s {
        case .working: return Pill(text: "working", fg: Theme.work, bg: Theme.work.opacity(0.16), spins: true)
        case .blocked: return Pill(text: "waiting", fg: Theme.onWarn, bg: Theme.warn)
        case .done: return Pill(text: "done", fg: Theme.ok, bg: Theme.ok.opacity(0.16))
        default: return nil
        }
    }
}

/// A row's name and its right side in the width there is, as the TUI
/// shares a tree line: both whole when they fit; otherwise the right side
/// keeps what the name leaves, but never less than its share (up to 40%),
/// so a long name and a long branch are both cut — the name at its end,
/// the branch at its start — rather than one squeezing the other away.
struct RowSplit: SwiftUI.Layout {
    var gap: CGFloat = 6
    var share: CGFloat = 0.4

    func sizeThatFits(proposal: ProposedViewSize, subviews: LayoutSubviews, cache: inout ()) -> CGSize {
        let h = subviews.map { $0.sizeThatFits(.unspecified).height }.max() ?? 0
        let ideal = subviews.reduce(0) { $0 + $1.sizeThatFits(.unspecified).width } + gap
        return CGSize(width: proposal.width ?? ideal, height: h)
    }

    func placeSubviews(in b: CGRect, proposal: ProposedViewSize, subviews: LayoutSubviews, cache: inout ()) {
        // A row with nothing at its right has only its name: all the room.
        guard subviews.count == 2 else {
            subviews.first?.place(at: CGPoint(x: b.minX, y: b.midY), anchor: .leading, proposal: ProposedViewSize(width: b.width, height: b.height))
            return
        }
        let name = subviews[0].sizeThatFits(.unspecified).width
        let right = subviews[1].sizeThatFits(.unspecified).width
        let room = max(b.width - gap, 0)
        let (nw, rw) = rowWidths(name: name, right: right, room: room, share: share)
        subviews[0].place(at: CGPoint(x: b.minX, y: b.midY), anchor: .leading, proposal: ProposedViewSize(width: nw, height: b.height))
        subviews[1].place(at: CGPoint(x: b.maxX, y: b.midY), anchor: .trailing, proposal: ProposedViewSize(width: rw, height: b.height))
    }
}

/// A checkout's port (CONCH_PORT) in a terminal's header, as the mock's
/// dev server shows ":4317". On this computer a click opens it in the
/// browser; elsewhere it is where the machine serves it.
struct PortLink: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let port: Int
    let local: Bool

    var body: some View {
        let _ = look
        Text(":\(port)").font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.muted)
            .help(local ? "CONCH_PORT of this checkout — click to open http://localhost:\(port)" : "CONCH_PORT of this checkout, on that machine")
            .onTapGesture {
                if local, let u = URL(string: "http://localhost:\(port)") { NSWorkspace.shared.open(u) }
            }
    }
}

/// The colours of the agents a folded machine holds: four, then how many
/// more.
struct FoldedAgents: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let names: [String]

    var body: some View {
        let _ = look
        HStack(spacing: 3) {
            ForEach(names.prefix(4), id: \.self) { Mark(agent: $0) }
            if names.count > 4 { Text("+\(names.count - 4)").font(.ui(size: 11)).foregroundStyle(Theme.muted) }
        }
    }
}

/// The sidebar's edge: a line, and a few points either side of it to drag
/// the sidebar wider or narrower, within sidebarRange.
struct SidebarEdge: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    @Binding var width: Double
    @State private var start: Double?

    var body: some View {
        let _ = look
        Rectangle().fill(Theme.ink ? Theme.inkLine : Theme.line.opacity(0.6)).frame(width: Theme.ink ? 3 : 1)
            .overlay(
                Color.clear.frame(width: 8).contentShape(Rectangle())
                    .onHover { inside in if inside { NSCursor.resizeLeftRight.push() } else { NSCursor.pop() } }
                    .gesture(DragGesture(minimumDistance: 1, coordinateSpace: .global)
                        .onChanged { g in
                            let from = start ?? width
                            start = from
                            width = clampSidebar(from + g.translation.width)
                        }
                        .onEnded { _ in start = nil })
            )
            // Only a width out of range is corrected: writing it back
            // unchanged would store the default as if it had been chosen.
            .onAppear { if clampSidebar(width) != width { width = clampSidebar(width) } }
    }
}

/// An agent's mark, as conch's `[ui] icons` says: with "nerd" the TUI's
/// glyph in the agent's colour (Claude's asterisk), from a Nerd Font on
/// this Mac or else an SF Symbol of the same shape; otherwise the mock's
/// coloured dot, or nothing for "off".
/// Which agents run over ACP, from every machine's agent list, so a mark
/// drawn anywhere — the tree, a menu, a card — knows one by its name.
@MainActor
enum ACPMarks {
    static var agents: [AgentAvailability] = []

    static func shown(_ agent: String) -> String { markAgent(agent, acp: agents) }
    static func isACP(_ agent: String?) -> Bool { isACPAgent(agent, acp: agents) }

    /// Takes a machine's agent list in, keeping the other machines' ACP agents.
    static func note(_ list: [AgentAvailability]) {
        let names = Set(list.map(\.name))
        agents = agents.filter { !names.contains($0.name) } + list.filter(\.isACP)
    }
}

struct Mark: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let agent: String?

    /// The agent whose mark is drawn: an agent over ACP takes the mark of
    /// the agent behind it (claude-agent-acp Claude's), or a plug.
    var shown: String? { agent.map { ACPMarks.shown($0) } }

    var body: some View {
        let _ = look
        let agent = shown
        if agent == acpPlugMark {
            if Theme.icons != .off {
                Image(systemName: "powerplug").font(.ui(size: 12, weight: .semibold))
                    .foregroundStyle(Theme.muted).frame(width: 16)
                    .accessibilityLabel("an agent over ACP")
            }
        } else if Theme.icons != .off, let logo = AgentLogos.ops(agent) {
            // The agent's own logo, filled in its colour, wherever one is
            // known — the same in either way of marking agents.
            Lucide(ops: logo).fill(Theme.agent(agent), style: FillStyle(eoFill: AgentLogos.logo(agent)?.evenOdd ?? false))
                .frame(width: 13, height: 13).frame(width: 16)
        } else {
            mark(agent)
        }
    }

    @ViewBuilder func mark(_ agent: String?) -> some View {
        switch Theme.icons {
        case .off:
            EmptyView()
        case .text:
            Dot(color: Theme.agent(agent))
        case .nerd:
            let mark = AgentMark.of(agent)
            Group {
                if let font = NerdFont.font(for: mark, size: 15) {
                    Text(mark.glyph).font(Font(font))
                } else if let sym = mark.symbol {
                    Image(systemName: sym).font(.ui(size: 13, weight: .bold))
                } else {
                    Text(mark.glyph).font(.ui(size: 15, weight: .bold))
                }
            }
            .foregroundStyle(Theme.agent(agent))
            .fontDesign(nil) // its own font, whatever design the window asks for
            .frame(width: 16)
        }
    }
}

/// The rounded system face for the window's own text, when asked for.
struct RoundedChrome: ViewModifier {
    let on: Bool
    func body(content: Content) -> some View {
        if on { content.fontDesign(.rounded) } else { content }
    }
}

/// A Nerd Font installed on this Mac, found once: the symbols-only one if
/// there is one, else any patched font, the monospaced cut first.
@MainActor
enum NerdFont {
    static let family: String? = {
        let all = NSFontManager.shared.availableFontFamilies
        for want in ["Symbols Nerd Font Mono", "Symbols Nerd Font"] where all.contains(want) { return want }
        return all.first { $0.hasSuffix("Nerd Font Mono") } ?? all.first { $0.contains("Nerd Font") }
    }()

    /// The font to draw a mark in, or nil when there is none or it lacks
    /// the glyph — a plain character (π) is left to the system.
    static func font(for mark: AgentMark, size: CGFloat) -> NSFont? {
        mark.glyphNeedsNerdFont ? font(glyph: mark.glyph, size: size) : nil
    }

    /// The Nerd Font, if it has every character of glyph.
    static func font(glyph: String, size: CGFloat) -> NSFont? {
        guard let family, let f = NSFontManager.shared.font(withFamily: family, traits: [], weight: 5, size: size) else { return nil }
        let have = f.coveredCharacterSet
        return glyph.unicodeScalars.allSatisfy { have.contains($0) } ? f : nil
    }
}

/// A key as a keycap: the key in a small outlined box, as macOS menus and
/// the mock's ⌘K draw them.
struct Keycap: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let key: String
    init(_ key: String) { self.key = key }

    var body: some View {
        let _ = look
        Text(key).font(.ui(size: 10.5, weight: .medium)).foregroundStyle(Theme.text2)
            .padding(.horizontal, 4.5).frame(minWidth: 17, minHeight: 15)
            .background(RoundedRectangle(cornerRadius: Theme.ink ? 0 : 3.5).fill(Theme.ink ? Theme.window : Theme.raise))
            .overlay(RoundedRectangle(cornerRadius: Theme.ink ? 0 : 3.5).strokeBorder(Theme.ink ? Theme.inkLine : Theme.line2, lineWidth: Theme.ink ? 1.5 : 0.5))
    }
}

struct Dot: View {
    let color: Color
    var body: some View { Circle().fill(color).frame(width: 8, height: 8) }
}

// MARK: - toolbar contents

/// Where each workspace's label is in the toolbar's hosting view, for its
/// right-click menu: the toolbar takes a right-click for its own menu, so
/// SwiftUI's context menu there never showed, and the hosting view asks
/// this which workspace the pointer is on (WorkspacesHost).
@MainActor final class WorkspaceHits {
    static let shared = WorkspaceHits()
    /// The switcher's own coordinates, whose origin is its hosting view's:
    /// `.global` is not that view's in a toolbar, so a right-click found
    /// no workspace under it and the switcher's menu never opened.
    static let space = "workspaces"
    var frames: [Int: CGRect] = [:]

    func index(at p: CGPoint) -> Int? { frames.first { $0.value.contains(p) }?.key }
}

/// The toolbar's view of the workspaces: a right-click on one is its menu
/// (rename, close), as the TUI has, in place of the toolbar's own.
///
/// Its width follows the workspaces: one added, closed or named arrives
/// after the toolbar has laid the control out, and a frame fixed at that
/// first size squeezed the names into it — "1 work" became "…" beside a
/// "2" and a "3" — so the toolbar sizes it by its intrinsic size instead.
final class WorkspacesHost: NSHostingView<WorkspacesControl> {
    required init(rootView: WorkspacesControl) {
        super.init(rootView: rootView)
        sizingOptions = .intrinsicContentSize
        translatesAutoresizingMaskIntoConstraints = false
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("not used") }

    /// The workspace's menu for a click at a point of the window, or nil
    /// when no workspace is under it.
    func workspaceMenu(at locationInWindow: CGPoint) -> NSMenu? {
        let p = convert(locationInWindow, from: nil)
        guard bounds.contains(p) else { return nil }
        let point = isFlipped ? p : CGPoint(x: p.x, y: bounds.height - p.y)
        guard let i = WorkspaceHits.shared.index(at: point), rootView.store.projectScope == nil else { return nil }
        let store = rootView.store
        let m = NSMenu()
        m.addItem(ClosureItem("Rename…") { store.renameWorkspace(i) })
        if let id = store.workspaces.indices.contains(i) ? store.workspaces[i].id : nil {
            m.addItem(ClosureItem("Open in New Window") { AppWindows.shared.openWindow(workspace: id) })
        }
        if i > 0 {
            m.addItem(.separator())
            m.addItem(ClosureItem("Close Workspace…") { store.closeWorkspace(i) })
        }
        return m
    }

    override func menu(for event: NSEvent) -> NSMenu? {
        workspaceMenu(at: event.locationInWindow) ?? super.menu(for: event)
    }

    /// A right-click (or a control-click) on a workspace, caught before it
    /// is dispatched: in the toolbar, the toolbar takes it first and shows
    /// its own Icon and Text / Icon Only menu, so neither menu(for:) nor
    /// rightMouseDown here ever saw a real one — only an event handed to
    /// the window directly did, which is how a test said it worked.
    private var monitor: Any?

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        if let m = monitor { NSEvent.removeMonitor(m); monitor = nil }
        guard window != nil else { return }
        monitor = NSEvent.addLocalMonitorForEvents(matching: [.rightMouseDown, .leftMouseDown]) { [weak self] e in
            guard let self, e.window === self.window,
                  e.type == .rightMouseDown || e.modifierFlags.contains(.control),
                  let m = self.workspaceMenu(at: e.locationInWindow) else { return e }
            NSMenu.popUpContextMenu(m, with: e, for: self)
            return nil
        }
    }
}

/// A menu item that runs a closure.
final class ClosureItem: NSMenuItem {
    private let run: () -> Void
    init(_ title: String, _ run: @escaping () -> Void) {
        self.run = run
        super.init(title: title, action: #selector(fire), keyEquivalent: "")
        target = self
    }
    required init(coder: NSCoder) { fatalError("not used") }
    @objc private func fire() { run() }
}

struct WorkspacesControl: View {
    @ObservedObject var store: Store

    /// Its own hosting view in the toolbar, outside the window's
    /// environment: given the theme here, for the views it holds.
    var body: some View { content.environment(\.conchTheme, store.themeLook).noFocusRings() }

    @ViewBuilder var content: some View {
        if let p = store.projectScope { projectLabel(p) } else { switcher }
    }

    /// A window showing one project: its name where the workspaces would
    /// be, since it is in none of them.
    func projectLabel(_ p: String) -> some View {
        Text(store.scopeName(p)).font(.ui(size: 12.5, weight: .semibold))
            .foregroundStyle(Theme.text)
            .lineLimit(1)
            .padding(.horizontal, 10)
            .frame(minHeight: 24)
            .padding(Theme.ink ? 1 : 3)
            .background(RoundedRectangle(cornerRadius: Theme.corner(9, meadow: 22)).fill(Theme.meadow ? Theme.frost : Theme.window))
            .overlay(RoundedRectangle(cornerRadius: Theme.corner(9, meadow: 22)).strokeBorder(Theme.ink ? Theme.inkLine : Theme.meadow ? .clear : Theme.line, lineWidth: Theme.ink ? 2 : 1))
            .fixedSize()
            .help("This window shows one project — File → New Window for a workspace")
            .accessibilityLabel("Project \(store.scopeName(p))")
    }

    @ViewBuilder var switcher: some View {
        HStack(spacing: 4) {
            ForEach(Array(store.workspaces.enumerated()), id: \.offset) { i, ws in
                WorkspaceTab(store: store, index: i, ws: ws)
            }
            // A new workspace, shared with the TUI through ui.json, set
            // apart from the tabs by a line.
            Rectangle().fill(Theme.line).frame(width: 1, height: 14).padding(.horizontal, 1)
            Text("+").font(.ui(size: 13)).foregroundStyle(Theme.muted)
                .frame(minWidth: 24, minHeight: 24)
                .contentShape(Rectangle())
                .onTapGesture { store.newWorkspace() }
                .accessibilityAddTraits(.isButton)
                .accessibilityLabel("New Workspace")
                .accessibilityAction { store.newWorkspace() }
                .help("New workspace — conch's TUI has it too")
        }
        .padding(Theme.ink ? 1 : 3)
        .background(RoundedRectangle(cornerRadius: Theme.corner(9, meadow: 22)).fill(Theme.meadow ? Theme.frost : Theme.window))
        .overlay(RoundedRectangle(cornerRadius: Theme.corner(9, meadow: 22)).strokeBorder(Theme.ink ? Theme.inkLine : Theme.meadow ? .clear : Theme.line, lineWidth: Theme.ink ? 2 : 1))
        // Every name whole: the toolbar gives the control the room it asks
        // for (WorkspacesHost), rather than squeezing a name to "…".
        .fixedSize()
        .coordinateSpace(name: WorkspaceHits.space)
    }
}

/// One workspace's tab. It switches on the press itself: a tap gesture
/// that also listened for a double-click held every single click back
/// until a double-click could no longer come — a third of a second, which
/// was the switcher's slowness. A double-click still names it, on top. The
/// pointer over it lights it, and a dot says an agent in it waits for you.
struct WorkspaceTab: View {
    @ObservedObject var store: Store
    let index: Int
    let ws: Workspace
    @State private var hovering = false
    @State private var pressed = false

    var body: some View {
        let i = index
        let on = i == store.workspace
        let summary = store.workspaceSummary(i)
        HStack(spacing: 5) {
            Text("\(i + 1)").font(.ui(size: 12.5, weight: Theme.ink || on ? .bold : .semibold))
            if !ws.name.isEmpty { Text(ws.name).font(.ui(size: 12.5, weight: Theme.ink ? .bold : .regular)) }
        }
        .foregroundStyle(Theme.ink && on ? Theme.window : on || hovering ? Theme.text : Theme.text2)
        .lineLimit(1)
        .padding(.horizontal, 10)
        .frame(minWidth: 30, minHeight: 24)
        .background(RoundedRectangle(cornerRadius: Theme.corner(6, meadow: 20)).fill(fill(on)))
        // An agent here waits for you: said on every tab but the one on
        // screen, whose Needs you list already says it.
        .overlay(alignment: .topTrailing) {
            if summary.waiting > 0 && !on {
                Circle().fill(Theme.warn).frame(width: 6, height: 6).offset(x: -3, y: 3)
                    .accessibilityHidden(true)
            }
        }
        .scaleEffect(pressed ? 0.96 : 1)
        .animation(.easeOut(duration: 0.08), value: pressed)
        .animation(.easeOut(duration: 0.08), value: hovering)
        .contentShape(Rectangle())
        .background(GeometryReader { g in
            Color.clear
                .onAppear { WorkspaceHits.shared.frames[i] = g.frame(in: .named(WorkspaceHits.space)) }
                .onChange(of: g.frame(in: .named(WorkspaceHits.space))) { WorkspaceHits.shared.frames[i] = $0 }
        })
        .onDisappear { WorkspaceHits.shared.frames[i] = nil }
        .onHover { hovering = $0 }
        .gesture(DragGesture(minimumDistance: 0)
            .onChanged { _ in
                guard !pressed else { return }
                pressed = true
                if store.workspace != i { store.workspace = i }
            }
            .onEnded { _ in pressed = false })
        .simultaneousGesture(TapGesture(count: 2).onEnded { store.renameWorkspace(i) })
        // A button to VoiceOver (and a script): pressed, it switches.
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isButton)
        .accessibilityLabel(Workspace.label(i, ws))
        .accessibilityAction { store.workspace = i }
        .help("Workspace \(i + 1) · \(summary.text) — " + (i > 0 ? "double-click to name it; right-click to rename or close it" : "double-click or right-click to name it"))
    }

    func fill(_ on: Bool) -> Color {
        if on { return Theme.ink ? Theme.inkLine : Theme.meadow ? Theme.window : Theme.raise }
        if pressed { return Theme.raise }
        return hovering ? Theme.raise.opacity(0.55) : .clear
    }
}

struct SearchField: View {
    @ObservedObject var store: Store

    /// Its own hosting view in the toolbar, outside the window's
    /// environment: given the theme here, for the views it holds.
    var body: some View { content.environment(\.conchTheme, store.themeLook).noFocusRings() }

    @ViewBuilder var content: some View {
        Button { store.paletteOpen = true } label: {
            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                Text("Search agents, branches, files, actions").font(.ui(size: 13)).foregroundStyle(Theme.muted)
                Spacer(minLength: 8)
                Text("⌘K").font(.ui(size: 11, weight: .medium)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 5).overlay(RoundedRectangle(cornerRadius: 5).stroke(Theme.line2))
            }
            .padding(.horizontal, Theme.meadow ? 14 : 10).frame(width: 420, height: Theme.meadow ? 30 : 28)
            .background(RoundedRectangle(cornerRadius: Theme.corner(8, meadow: 15)).fill(Theme.ink ? Theme.window : Theme.meadow ? Theme.window.opacity(0.92) : Theme.well))
            .overlay(RoundedRectangle(cornerRadius: Theme.corner(8, meadow: 15)).strokeBorder(Theme.ink ? Theme.inkLine : Theme.meadow ? .clear : Theme.line, lineWidth: Theme.ink ? 2 : 1))
        }
        .buttonStyle(.plain)
    }
}

struct Counts: View {
    @ObservedObject var store: Store
    @State private var reviewing = false

    /// Its own hosting view in the toolbar, outside the window's
    /// environment: given the theme here, for the views it holds.
    var body: some View { content.environment(\.conchTheme, store.themeLook).noFocusRings() }

    /// Waiting, working, done, parked and to review, always there — quieter at nothing, so the
    /// corner says "nothing needs you" rather than looking unfinished. Each
    /// is filled and none is disabled: AppKit dims a disabled toolbar
    /// control a second time, and text bare on the toolbar takes its glass's
    /// tint, which together left "0 waiting", "0 done", "N to review" and
    /// the machine's name unreadable, most of all in a light theme
    /// (2026-11-16). Waiting, working and done are one button: Activity
    /// (⇧⌘.), the list of them on every machine; ⌘. still goes straight
    /// to the next waiting agent. Their counts are Activity's own, so the
    /// pills and the list never disagree.
    @ViewBuilder var content: some View {
        let c = store.activity.counts
        let (w, k, d) = (c.waiting, c.working, c.done)
        let r = store.reviewItems.count
        let p = store.parkedCount
        HStack(spacing: 8) {
            // Its width is fixed: the toolbar sizes its item once, so a
            // chip that grew with a longer name would be cut off.
            MachineChip(place: store.selectedPlace, look: store.appLook)
                .frame(width: 190, alignment: .trailing)
            Button { store.activityOpen.toggle() } label: {
                HStack(spacing: 6) {
                    if Theme.ink {
                        BurstCount(text: "\(w) waiting\(w > 0 ? "!" : "")", loud: w > 0, ink: w > 0 ? Theme.inkLine : Theme.muted)
                        BurstCount(text: "\(k) working", loud: false, ink: k > 0 ? Theme.inkLine : Theme.muted)
                        BurstCount(text: "\(d) done", loud: false, ink: d > 0 ? Theme.inkLine : Theme.muted)
                    } else {
                        Pill(text: "\(Theme.meadow ? "☀" : "⚑") \(w) waiting", fg: w > 0 ? Theme.onWarn : Theme.text2, bg: w > 0 ? Theme.warn : Theme.raise)
                        Pill(text: "\(k) working", fg: k > 0 ? Theme.work : Theme.text2,
                             bg: k > 0 ? Theme.work.opacity(Theme.meadow ? 0.22 : 0.16) : Theme.raise)
                        Pill(text: "\(Theme.meadow ? "✿" : "✓") \(d) done", fg: d > 0 ? Theme.ok : Theme.text2,
                             bg: d > 0 ? Theme.ok.opacity(Theme.meadow ? 0.22 : 0.16) : Theme.raise)
                    }
                }
                .padding(2)
                .overlay(RoundedRectangle(cornerRadius: Theme.corner(20, meadow: 20, cel: 9))
                    .strokeBorder(store.activityOpen ? Theme.accent : .clear, lineWidth: 2))
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .help("Activity: \(w) waiting, \(k) working, \(d) done on every machine — what each is doing, answered from here (⇧⌘.)")
            .accessibilityLabel("Activity: \(w) waiting, \(k) working, \(d) done")
            .popover(isPresented: $store.activityOpen, arrowEdge: .bottom) {
                ActivityPopover(store: store) { store.activityOpen = false }
            }
            // Asleep, not waiting on anybody: nothing to click through,
            // since opening one wakes it.
            HStack(spacing: 3) {
                Image(systemName: "moon.zzz.fill").font(.system(size: 10, weight: .semibold))
                Text("\(p) parked").font(.ui(size: 11, weight: .semibold))
            }
            .foregroundStyle(p > 0 ? Theme.text : Theme.text2)
            .padding(.horizontal, 7).padding(.vertical, 2)
            .background(RoundedRectangle(cornerRadius: Theme.corner(20, meadow: 20, cel: 7)).fill(Theme.raise))
            .help(p > 0 ? "Agents parked to save memory: each wakes when you open it or send it anything"
                        : "No agent is parked (Settings → agents → Park idle agents)")
            Button { reviewing.toggle() } label: {
                Text("\(r) to review").font(.ui(size: 11, weight: .semibold))
                    .foregroundStyle(r > 0 ? Theme.text : Theme.text2)
                    .padding(.horizontal, 7).padding(.vertical, 2)
                    .background(RoundedRectangle(cornerRadius: Theme.corner(20, meadow: 20, cel: 7)).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: Theme.corner(20, meadow: 20, cel: 7)).strokeBorder(r > 0 ? Theme.line2 : Theme.line))
            }
            .buttonStyle(.plain)
            .help("What needs a decision, on every machine: agents waiting or finished, branches with work nobody has shipped")
            .popover(isPresented: $reviewing, arrowEdge: .bottom) { ReviewPopover(store: store) { reviewing = false } }
        }
    }
}

/// Which machine what is selected lives on — a folder, a file, a branch,
/// an agent — at the toolbar's top right, since they look the same on
/// every machine.
struct MachineChip: View {
    @Environment(\.conchTheme) private var look_
    let place: MachinePlace?
    var look = AppLook()

    var body: some View {
        let _ = look_
        if let p = place {
            HStack(spacing: 5) {
                TreeIcon(name: icon(p.kind), look: look, color: p.kind == .local ? Theme.muted : Theme.accent, size: 12)
                Text(p.title).font(.ui(size: 11, weight: .semibold)).lineLimit(1).truncationMode(.middle)
                    .foregroundStyle(p.kind == .local ? Theme.text2 : Theme.text)
                if !p.online { Circle().fill(Theme.muted).frame(width: 5, height: 5) }
            }
            .padding(.horizontal, 7).padding(.vertical, 2)
            .background(RoundedRectangle(cornerRadius: Theme.corner(20, meadow: 20, cel: 7))
                .fill(p.kind == .local ? Theme.raise : Theme.accent.opacity(0.12)))
            .help(p.help)
        }
    }

    func icon(_ k: MachineKind) -> LucideName {
        switch k {
        case .local: return .laptop
        case .remote: return .server
        case .cloud, .sandbox: return .cloud
        }
    }
}

/// The review queue: each row what needs a decision and why, the most
/// urgent first; a click opens the agent, or the branch's changes.
struct ReviewPopover: View {
    @ObservedObject var store: Store
    let close: () -> Void

    var body: some View {
        let items = store.reviewItems
        VStack(alignment: .leading, spacing: 0) {
            Text("To review").font(.ui(size: 13, weight: .semibold)).padding(.bottom, 8)
            if items.isEmpty {
                Text("Nothing needs a decision.").foregroundStyle(.secondary).padding(.vertical, 6)
            }
            ScrollView {
                VStack(alignment: .leading, spacing: 2) {
                    ForEach(items, id: \.key) { it in
                        HStack(spacing: 4) {
                            Button { open(it) } label: {
                                HStack(alignment: .firstTextBaseline, spacing: 8) {
                                    Text(glyph(it.band)).foregroundStyle(color(it.band)).frame(width: 14)
                                    VStack(alignment: .leading, spacing: 1) {
                                        Text([it.projectName, it.branch].filter { !$0.isEmpty }.joined(separator: " · "))
                                            .font(.ui(size: 12.5, weight: .medium)).lineLimit(1)
                                        Text(it.detail + (store.machines.count > 1 ? " · " + store.label(it.machine) : ""))
                                            .font(.ui(size: 11.5)).foregroundStyle(.secondary).lineLimit(1)
                                    }
                                    Spacer(minLength: 0)
                                }
                                .padding(.vertical, 4).padding(.horizontal, 4).contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            // The TUI's f and x, as buttons on the row.
                            if it.canFix && !it.branch.isEmpty {
                                Button("Fix") { store.fixCI(it) }.controlSize(.small)
                                    .help("Send CI's failure to the branch's agent (or start one in its worktree with it)")
                            }
                            Button { store.dismiss(it) } label: { LucideIcon("x", color: Theme.muted, size: 11) }
                                .buttonStyle(.plain).help("Dismiss: it comes back if it changes")
                        }
                        .contextMenu {
                            Button("Open") { open(it) }
                            if it.canFix && !it.branch.isEmpty { Button("Send CI's Failure to Its Agent") { store.fixCI(it) } }
                            Button("Dismiss") { store.dismiss(it) }
                        }
                    }
                }
            }
            .frame(minHeight: items.isEmpty ? 0 : min(CGFloat(items.count) * 40, 360), maxHeight: 360)
        }
        .padding(14).frame(width: 380)
    }

    func open(_ it: ReviewItem) {
        if !it.pane.isEmpty {
            store.open(key(it.machine, it.pane))
        } else {
            store.openChanges(project: key(it.machine, it.project), branch: it.branch)
        }
        close()
    }

    func glyph(_ b: ReviewItem.Band) -> String {
        switch b {
        case .waiting: return "⚑"
        case .failed: return "✗"
        case .done: return "✓"
        case .unshipped: return "↑"
        case .dirty: return "±"
        }
    }

    @MainActor func color(_ b: ReviewItem.Band) -> Color {
        switch b {
        case .waiting: return Theme.warn
        case .failed: return Theme.err
        case .done: return Theme.ok
        default: return Theme.muted
        }
    }
}

// MARK: - the window

struct MainView: View {
    @ObservedObject var store: Store
    /// The sidebar's width, dragged at its edge and remembered.
    @AppStorage("sidebarWidth") private var sidebarWidth: Double = sidebarDefault
    /// The width drawn: the one dragged to, and under a monospace style the
    /// room its wider names need (AppStyle.sidebarWidth), so switching
    /// styles never loses the width somebody chose.
    private var shownSidebar: Double { store.style.sidebarWidth(sidebarWidth) + sidebarExtra(scale: store.appLook.textScale) }
    /// The window's size, for what Cel folds in a small one.
    @State private var size = CGSize(width: 1320, height: 820)

    var body: some View {
        ZStack {
            VStack(spacing: 0) {
                // Ink: the toolbar ends on a rule, as a page's top panel.
                if Theme.ink { Rectangle().fill(Theme.inkLine).frame(height: AppStyle.ink.border) }
                // Cel: every agent as a card across the top.
                if Theme.style.roster { RosterBar(store: store, whole: AppStyle.celRosterWhole(height: size.height)) }
                HStack(spacing: 0) {
                    if store.sidebarVisible {
                        Sidebar(store: store).frame(width: shownSidebar)
                        SidebarEdge(width: $sidebarWidth)
                    } else if Theme.style.roster {
                        ProjectRail(store: store)
                    }
                    VStack(spacing: 0) {
                        // Tabs down a side ([app] tabs) leave a line saying
                        // which is on screen in the tab bar's place.
                        Group {
                            if store.appLook.tabs == .top { TabBar(store: store) } else { CrumbBar(store: store) }
                        }
                        // Over a scene, the tabs are frosted as the sidebar is.
                        .background { if store.appLook.scene.on { Frost(color: Theme.chrome) } }
                        ZStack {
                            if store.connected, let tab = store.layout.current {
                                if tab.benchAgent != nil {
                                    // A workbench: its bar above, or IntelliJ's strips.
                                    BenchFrame(store: store, tab: tab) {
                                        SplitArea(store: store, node: tab.zoomed ? .leaf(tab.focused) : tab.root).padding(store.gutter)
                                    }
                                } else {
                                    // Zoomed: the focused split alone, filling the tab.
                                    SplitArea(store: store, node: tab.zoomed ? .leaf(tab.focused) : tab.root).padding(store.gutter)
                                }
                            } else {
                                Empty(store: store)
                            }
                            // Floating panes, the scratch layer one of them,
                            // over the splits only: the tab bar, sidebar and
                            // status bar stay as they are.
                            if store.connected { FloatingLayer(store: store) }
                        }
                    }
                    // The gaps between splits: the scene's, when there is one.
                    .background(Theme.ground)
                    if store.appLook.tabs == .right {
                        Rectangle().fill(Theme.line).frame(width: 1)
                        ScrollView { SideTabs(store: store).padding(8) }.frame(width: 230).background(Frost(color: Theme.side))
                    }
                    if Theme.style.roster && AppStyle.celSideFits(width: size.width) { CelSide(store: store).background(Theme.window) }
                }
                StatusBar(store: store)
            }
            if let t = store.artifactToast {
                ArtifactToastView(store: store, toast: t)
                    .padding(.trailing, 18).padding(.bottom, 40)
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing)
            }
            if store.paletteOpen {
                Palette(store: store)
            }
            if store.chatSearchOpen {
                ChatSearchPanel(store: store)
            }
        }
        .background { GeometryReader { g in Color.clear.onAppear { size = g.size }.onChange(of: g.size) { size = $0 } } }
        .sheet(item: $store.taskDraft) { d in TaskSheet(store: store, draft: d) }
        .sheet(item: $store.moveAsk) { a in MoveAgentSheet(store: store, ask: a) }
        .sheet(item: $store.switchPick) { p in SwitchPickSheet(store: store, pick: p) }
        .sheet(item: $store.broadcastDraft) { d in BroadcastSheet(store: store, draft: d) }
        .sheet(item: $store.addProjectTarget) { t in AddProjectSheet(store: store, machine: t.id, cloud: t.cloud) }
        .sheet(item: $store.acpSheet) { t in ACPAgentSheet(store: store, target: t) }
        .sheet(item: $store.moveProjectTarget) { t in MoveProjectSheet(store: store, project: t.id, cloud: t.cloud, pick: t.pick) }
        .sheet(isPresented: $store.helpOpen) { ShortcutsSheet(store: store) }
        .sheet(isPresented: $store.welcomeOpen) { WelcomeSheet(store: store) }
        .sheet(isPresented: $store.doctorOpen) { DoctorSheet(store: store) }
        .sheet(isPresented: $store.updatesOpen) { UpdatesSheet(store: store) }
        .sheet(isPresented: $store.newSandboxOpen, onDismiss: { store.sandboxSheetClosed() }) { NewSandboxSheet(store: store) }
        // [app] background: the scene behind everything, up under the
        // title bar too (SceneView.swift).
        .background {
            // The window's scene, or the project's in front of it
            // ([app.project_backgrounds]), faded across when it changes.
            let shown = store.appLook.scene.showing(project: store.sceneProject)
            ZStack {
                if shown.scene != .none {
                    SceneView(scene: shown, departures: shown.scene == .board ? store.departures : [])
                        .id("\(shown.scene.rawValue)#\(store.sceneVersion)").transition(.opacity)
                } else {
                    Theme.window
                }
            }
            .ignoresSafeArea()
            .animation(.easeInOut(duration: 0.6), value: shown.scene)
        }
        // A pull request merged: fireworks over it all for a moment, and
        // a note saying which.
        .overlay {
            ZStack {
                if let c = store.celebration {
                    MergeFireworks(celebration: c).transition(.opacity)
                }
            }
            .ignoresSafeArea()
            .allowsHitTesting(false)
            .animation(.easeOut(duration: 0.3), value: store.celebration)
        }
        // Meadow paints the title bar itself: a sky behind the toolbar's
        // controls (AppKit's, so drawn over it), lifted into the title bar
        // by its height — over the backgrounds that reach up there too.
        .overlay(alignment: .top) {
            if store.appLook.scene.on {
                // A scene shows behind the toolbar, frosted as the sidebar
                // is; it takes the place of Meadow's sky.
                GeometryReader { g in Frost(color: Theme.chrome).frame(height: g.safeAreaInsets.top).offset(y: -g.safeAreaInsets.top) }
                    .allowsHitTesting(false)
            } else if Theme.meadow {
                GeometryReader { g in Sky().frame(height: g.safeAreaInsets.top).offset(y: -g.safeAreaInsets.top) }
                    .allowsHitTesting(false)
            } else if Theme.style.paintsTitleBar {
                // Terminal's title bar: the window's chrome colour, painted.
                // Made transparent so macOS's lighter band goes, the title
                // bar showed whatever scrolled under it — a sidebar scrolled
                // down drew its rows behind the traffic lights.
                GeometryReader { g in
                    Rectangle().fill(Theme.color(Theme.current.chrome))
                        .frame(height: g.safeAreaInsets.top).offset(y: -g.safeAreaInsets.top)
                }
                .allowsHitTesting(false)
            }
        }
        // Meadow's rounded face, and only Meadow's: a font design set over
        // the window, even .default, overrode the Nerd Font agents' marks
        // are drawn in, and every mark became a missing-glyph box.
        .modifier(RoundedChrome(on: Theme.meadow))
        // The face for text that sets none of its own (an empty pane's
        // hint, a sheet's body): the window's, so Terminal's monospace
        // reaches it too. A default font, not a design: a design set here
        // overrides the marks' own face (see RoundedChrome) and this does not.
        .font(.ui(size: 13))
        .preferredColorScheme(store.theme.light ? .light : .dark)
        // A new theme, style or way of marking agents repaints every view
        // in place: views that watch the store are drawn again as it
        // publishes, and the others read this. It once rebuilt the window
        // instead (.id), which a theme previewed in Settings did at every
        // card the pointer crossed — taking the terminals' keyboard and
        // whatever was typed in the palette or a new task with it.
        .environment(\.conchTheme, store.themeLook)
    }
}

struct Empty: View {
    @ObservedObject var store: Store

    var body: some View {
        VStack(spacing: 14) {
            Spacer()
            if store.connected {
                Text("Open an agent or a terminal from the sidebar, or press ⌘T.").foregroundStyle(Theme.text2)
            } else {
                Text(store.status).foregroundStyle(Theme.text2).multilineTextAlignment(.center).frame(maxWidth: 520)
                HStack {
                    Button("Start conch's Server") { store.startServer() }.disabled(store.binary == nil)
                    Button("Try Again") { store.connect() }
                }
                if store.binary == nil {
                    Text("conch is not installed where this app looks (~/.local/bin, Homebrew, PATH). Set CONCH_BIN to its path.")
                        .font(.ui(size: 12)).foregroundStyle(Theme.muted)
                }
            }
            Spacer()
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

// MARK: - sidebar

struct Sidebar: View {
    @ObservedObject var store: Store

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 1) {
                    // The tabs on the left ([app] tabs), grouped by machine,
                    // above everything else the sidebar holds.
                    if store.appLook.tabs == .left {
                        SideTabs(store: store)
                        Rectangle().fill(Theme.line).frame(height: 1).padding(.vertical, 8).padding(.horizontal, 6)
                    }
                    // Direction C's "Needs you": every waiting agent as a
                    // card, answered from here, above the tree.
                    let needs = store.needsYou
                    let moving = store.movingShown
                    let backs = store.moveBackGroups
                    if !needs.isEmpty || !moving.isEmpty || !backs.isEmpty {
                        HStack {
                            SectionHeading(text: "NEEDS YOU")
                            Spacer()
                            Text("\(needs.count + moving.count + backs.reduce(0) { $0 + $1.offers.count })").font(.ui(size: 11, weight: .semibold)).foregroundStyle(Theme.muted)
                        }
                        .padding(.horizontal, 8).padding(.top, 10).padding(.bottom, 2)
                        // Agents being moved to another account, and ones
                        // that can go back to theirs (AccountMoveViews.swift).
                        ForEach(moving, id: \.key) { m in MovingCard(store: store, key: m.key, moving: m.value) }
                        ForEach(backs, id: \.to) { g in
                            if g.offers.count > 1 {
                                MoveBackAllCard(store: store, to: g.to, machine: g.machine, offers: g.offers)
                            } else if let o = g.offers.first {
                                MoveBackCard(store: store, key: o.key, pane: o.pane, to: o.to)
                            }
                        }
                        ForEach(needs, id: \.key) { n in
                            NeedsYouCard(store: store, key: n.key, pane: n.pane, machine: n.machine)
                        }
                    }
                    SectionHeading(text: "MACHINES")
                        .padding(.horizontal, 8).padding(.top, 10).padding(.bottom, 4)
                    ForEach(store.tree) { node in
                        NodeView(store: store, node: node, depth: 0)
                    }
                }
                .padding(8)
            }
            // The keyboard's row stays in sight as it moves.
            .onChange(of: store.treeCursor) { id in
                if let id { withAnimation(.easeOut(duration: 0.1)) { proxy.scrollTo(id) } }
            }
        }
        .background {
            ZStack {
                if Theme.scene.on {
                    // [app] background: frosted over the scene.
                    Frost(color: Theme.side)
                } else if Theme.meadow {
                    // Warm paper, a shade deeper at the top.
                    LinearGradient(colors: [Theme.raise, Theme.side], startPoint: .top, endPoint: UnitPoint(x: 0.5, y: 0.4))
                } else if store.appLook.glass {
                    // [app] sidebar = "glass": the desktop through it,
                    // tinted with the theme so the rows still read.
                    Glass()
                    Theme.side.opacity(0.45)
                } else {
                    Theme.side
                }
                if Theme.ink { Screentone() }
            }
        }
    }
}

/// A heading in the sidebar: small capitals, or lettering on an Ink page.
struct SectionHeading: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let text: String
    var body: some View {
        let _ = look
        if Theme.ink {
            Lettering(text: text, size: 13, color: Theme.inkLine)
        } else {
            Text(text).font(.ui(size: 11, weight: .semibold)).tracking(Theme.meadow ? 1.2 : 0).foregroundStyle(Theme.muted)
        }
    }
}

struct NodeView: View {
    @ObservedObject var store: Store
    let node: TreeNode
    let depth: Int
    var open: Bool { store.isOpen(node) }
    /// The pointer is over the row: a tint under it, as the TUI's hover.
    @State private var hovering = false

    var paneID: String? {
        switch node.kind {
        case .agent(let id), .terminal(let id): return id
        default: return nil
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 1) {
            row
            if open, let kids = node.children {
                ForEach(kids) { NodeView(store: store, node: $0, depth: depth + 1) }
            }
        }
        // The fold animates this row's own subtree, and nothing else: a
        // withAnimation around store.toggle animated every change the
        // whole window drew in that update (#293).
        .animation(.easeOut(duration: 0.12), value: open)
    }

    /// The focused pane's row, filled only while a terminal has the
    /// keyboard: with the sidebar's own cursor on screen too, two rows were
    /// filled at once and neither read as the one the keys would move.
    var selected: Bool { paneID != nil && paneID == store.layout.focused && store.terminalHasKeyboard }
    /// On an Ink page the focused pane's row is solid ink, its name in paper.
    var inverted: Bool { Theme.ink && selected }
    /// Terminal on paper: the row is solid accent and its words the theme's
    /// selection text, as the light mock draws it. The usual wash of accent
    /// over white left a pale teal with dark text and a grey label that
    /// barely read on it.
    var solid: Bool { !Theme.ink && Theme.style.mono && Theme.current.light && (cursor || selected) }
    /// The row's quiet words (a branch, a count): muted, or on a solid row
    /// its selection text, softer.
    var dim: Color { solid ? Theme.selectedText.opacity(0.75) : Theme.muted }
    var rowFill: Color {
        if Theme.ink { return selected ? Theme.inkLine : hovering || cursor ? Theme.raise : .clear }
        if solid { return Theme.accentDeep }
        // Meadow: a soft wash of the accent, like a leaf's shadow.
        if Theme.meadow { return cursor ? Theme.accentDeep.opacity(0.32) : selected ? Theme.accentDeep.opacity(0.2) : hovering ? Theme.raise : .clear }
        return cursor ? Theme.accentDeep.opacity(0.75) : selected ? Theme.accentDeep.opacity(0.4) : hovering ? Theme.raise : .clear
    }
    /// The keyboard's row, while the sidebar has the keyboard.
    var cursor: Bool { !store.terminalHasKeyboard && store.treeCursor == node.id }
    /// A project's or machine's buttons, in place of its counts, while the
    /// pointer is on it or it is the keyboard's row — never on every row at
    /// once, so the tree stays as quiet as it was.
    var showButtons: Bool { node.showsButtons && (hovering || cursor) }

    /// A row as the mock draws it: a fold arrow, what it is (a machine's
    /// state, an agent's colour), its name, and at the right its state or
    /// counts as pills.
    var row: some View {
        HStack(spacing: 7) {
            if node.children != nil || isSessions {
                // Sessions folds like the sections beside it; it opens the
                // TUI's Sessions view.
                Text(open && !isSessions ? "▾" : "▸").font(.ui(size: 10)).foregroundStyle(inverted ? Theme.window : solid ? Theme.selectedText.opacity(0.8) : Theme.muted).frame(width: 10)
                    .contentShape(Rectangle().inset(by: -4))
                    // An agent's helpers and subagents fold at the arrow: a
                    // click on the row itself opens the agent.
                    .onTapGesture { if isPane { store.toggle(node) } else { activateRow() } }
            } else {
                Spacer().frame(width: 10)
            }
            icon
            RowSplit {
                HStack(spacing: 5) {
                    Text(node.title).font(isBranch ? .tree(size: 12, design: .monospaced) : .tree(size: 13, weight: inverted ? .semibold : .regular))
                        .foregroundStyle(inverted ? Theme.window : solid ? Theme.selectedText : isMore ? Theme.muted : isSection || isSessions ? Theme.text2 : Theme.text)
                        .lineLimit(1).truncationMode(.tail)
                    if acpTagged {
                        // It may wear another agent's mark (claude-agent-acp
                        // Claude's): the tag tells the two rows apart.
                        Text("ACP").font(.ui(size: 9, weight: .semibold))
                            .foregroundStyle(solid ? Theme.selectedText.opacity(0.8) : Theme.muted)
                            .padding(.horizontal, 4).padding(.vertical, 1)
                            .overlay(RoundedRectangle(cornerRadius: 3).stroke(solid ? Theme.selectedText.opacity(0.5) : Theme.muted.opacity(0.6), lineWidth: 0.8))
                            .fixedSize()
                            .help("runs over the Agent Client Protocol")
                    }
                }
                if showButtons, let b = store.rowButtons(for: node) {
                    RowButtonsView(store: store, node: node, buttons: b, color: solid ? Theme.selectedText : cursor ? Theme.text : Theme.text2)
                } else {
                    badge
                }
            }
        }
        .padding(.leading, CGFloat(depth) * 14 + 8).padding(.trailing, 8).frame(height: Theme.meadow ? 28 : 26)
        .background(RoundedRectangle(cornerRadius: Theme.corner(6, meadow: 10)).fill(rowFill))
        .overlay(RoundedRectangle(cornerRadius: Theme.corner(6, meadow: 10)).strokeBorder(cursor ? (Theme.ink ? Theme.spot : Theme.accent) : .clear, lineWidth: Theme.ink ? 2 : 1))
        .contentShape(Rectangle())
        .id(node.id)
        .onHover { over in
            hovering = over
            if over { store.prepareMenu(for: node) }
        }
        .onTapGesture { activateRow() }
        // A click is a tap gesture, which accessibility cannot see: the row
        // is a button to VoiceOver and the rest, pressed as a click is.
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isButton)
        .accessibilityAction { activateRow() }
        .contextMenu { RowMenu(store: store, node: node) }
        .modifier(FolderDragDrop(store: store, node: node, dragID: dragID))
    }

    /// What dragging this row carries, for a folder to take: a pane outside
    /// every project, or a saved host; an agent in a project goes to a
    /// team of its project instead. nil for a row that goes in none.
    var dragID: String? {
        switch node.kind {
        case .agent(let k), .terminal(let k):
            guard let p = store.pane(k) else { return nil }
            if let pr = p.projectID, store.snapshots[unkey(k).machine]?.project(pr) != nil {
                return p.agent != nil ? "team:" + k : nil
            }
            return k
        case .savedHost(let h): return "host:" + h
        // A project dropped on another groups them, on a group joins it.
        case .project(let pk): return "project:" + pk
        default: return nil
        }
    }

    /// A badge part's colour in the theme.
    func tone(_ t: BadgePart.Tone) -> Color {
        if solid { return Theme.selectedText.opacity(0.85) }
        switch t {
        case .muted: return Theme.muted
        case .ok, .added: return Theme.ok
        case .warn: return Theme.warn
        case .err, .removed: return Theme.err
        case .work: return Theme.work
        case .merged: return Theme.color(RGB("#A371F7")) // as the commit graph draws a merge
        }
    }

    func activateRow() {
        store.treeCursor = node.id
        // A pane's row opens the pane, which takes the keyboard: giving it
        // to the tree first and back a moment later changed the row's
        // highlight twice in one click, which read as a flash (#293).
        if isPane {
            activate()
            return
        }
        // Any other row gives the tree the keyboard, as in the TUI.
        store.focusSidebar()
        activate()
    }

    /// An agent row whose agent runs over ACP.
    var acpTagged: Bool {
        if case .agent(let id) = node.kind { return ACPMarks.isACP(store.pane(id)?.agent?.name) }
        return false
    }

    var isPane: Bool {
        switch node.kind {
        case .agent, .terminal: return true
        default: return false
        }
    }

    var isSection: Bool {
        switch node.kind {
        case .section, .cliSection: return true
        default: return false
        }
    }
    var isMore: Bool { if case .more = node.kind { return true }; return false }

    /// A section row's project, from its id ("s:machine|project:agents").
    func sectionProject(_ id: String) -> String? {
        guard id.hasPrefix("s:"), let colon = id.lastIndex(of: ":"), colon > id.index(id.startIndex, offsetBy: 2) else { return nil }
        return String(id[id.index(id.startIndex, offsetBy: 2)..<colon])
    }
    /// A row that opens a tab rather than folding: Sessions, Files.
    var isSessions: Bool {
        switch node.kind {
        case .sessions, .files: return true
        default: return false
        }
    }
    var isBranch: Bool { if case .branch = node.kind { return true }; return false }

    @ViewBuilder var icon: some View {
        switch node.kind {
        case .machine(let m):
            let link = store.machines.first { $0.id == m }
            MachineIcon(name: m == "local" ? .laptop : link?.sandbox == true ? .cloud : .server,
                        state: link?.online == true ? Theme.ok : link?.state == "connecting" ? Theme.warn : Theme.muted, app: store.appLook)
        case .project: TreeIcon(name: open ? .folderOpen : .folder, look: store.appLook)
        case .cli: TreeIcon(name: .squareTerminal, look: store.appLook)
        case .workspace: TreeIcon(name: .layers, look: store.appLook)
        case .agent(let id): Mark(agent: store.pane(id)?.agent?.name)
        case .terminal(let id): TreeIcon(store.pane(id)?.iconName ?? "terminal", look: store.appLook, color: Theme.muted, size: 12)
        case .branch(_, _, let checkedOut):
            // shadcn's way: the outline in the muted foreground, a shade
            // brighter for a branch checked out in a worktree of its own —
            // never the accent, which the selection and focus already use.
            TreeIcon(name: .gitBranch, look: store.appLook, color: checkedOut ? Theme.text2 : Theme.muted, size: 12)
                .help(checkedOut ? "checked out in a worktree of its own" : "a branch, not checked out")
        case .sessions: TreeIcon(name: .history, look: store.appLook, size: 12)
        case .files: TreeIcon("folder-open", look: store.appLook, color: Theme.muted, size: 12)
        case .subagent:
            // At work inside its agent, as the TUI draws it: the spinner.
            TimelineView(.periodic(from: spinnerEpoch, by: spinnerInterval)) { ctx in
                Text(spinnerFrame(at: ctx.date)).font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.work)
            }
            .frame(width: 16)
        case .more: Color.clear.frame(width: 14, height: 12) // the names line up with the branches'
        case .savedHost: TreeIcon(sshHostIcon, look: store.appLook, color: Theme.muted, size: 12)
        case .cliSection(_, let sec):
            TreeIcon(sec == .agents ? "bot" : sec == .ssh ? sshHostIcon : "square-terminal", look: store.appLook, color: Theme.muted, size: 12)
        case .folder:
            TreeIcon(open ? "folder-open" : "folder", look: store.appLook, color: Theme.text2, size: 12)
        case .group: TreeIcon("layout-grid", look: store.appLook)
        case .groupTask: TreeIcon("git-branch", look: store.appLook, color: Theme.text2, size: 12)
        case .team(_, let name):
            // Its colour, as the tabs and the status bar give it.
            RoundedRectangle(cornerRadius: 3)
                .fill(name.isEmpty ? Color.clear : Theme.color(store.teamColor(name)))
                .overlay(RoundedRectangle(cornerRadius: 3).strokeBorder(name.isEmpty ? Theme.muted : Color.clear, style: StrokeStyle(lineWidth: 1, dash: [2, 2])))
                .frame(width: 10, height: 10).frame(width: 14)
        case .section(let name):
            // Each group with an icon of its own, as Files and Sessions have.
            TreeIcon(name == "Agents" ? "bot" : name == "Branches" ? "git-branch" : name == "Worktrees" ? "git-fork" : "square-terminal",
                     look: store.appLook, color: Theme.muted, size: 12)
        }
    }

    /// A machine or project row's counts as the mock's pills: working in
    /// blue, waiting in amber, done in green.
    func counts(_ badge: String) -> some View {
        HStack(spacing: 4) {
            ForEach(badge.split(separator: " ").map(String.init), id: \.self) { part in
                if part.hasPrefix("⚑") {
                    Pill(text: String(part.dropFirst()), fg: Theme.onWarn, bg: Theme.warn)
                } else if part.hasPrefix("⠋") {
                    // Turning while they work, as an agent's own row does.
                    TimelineView(.periodic(from: spinnerEpoch, by: spinnerInterval)) { ctx in
                        Pill(text: spinnerFrame(at: ctx.date) + " " + String(part.dropFirst()), fg: Theme.work, bg: Theme.work.opacity(0.18))
                    }
                } else if part.hasPrefix("✓") {
                    Pill(text: String(part.dropFirst()), fg: Theme.ok, bg: Theme.ok.opacity(0.16))
                }
            }
        }
    }

    func muted(_ text: String) -> some View {
        Text(text).font(.tree(size: 12)).foregroundStyle(dim).lineLimit(1)
    }

    /// The row's right side, as the mock has it.
    /// Whether an ssh row's host logs in with a key (a green key) or asks
    /// for a password each time (an amber lock) — once the app has asked it
    /// (Store.keyLogin). Icons, so a saved host's "saved" still fits.
    @ViewBuilder var keyMark: some View {
        let host: String? = {
            switch node.kind {
            case .savedHost(let h): return h
            case .terminal(let id): return store.pane(id)?.sshTarget
            default: return nil
            }
        }()
        if let host, let key = store.keyLogin[host] {
            if key {
                LucideIcon("key-round", color: solid ? Theme.selectedText : Theme.ok, size: 11)
                    .frame(width: 11, height: 11)
                    .help("Logs in with your ssh key")
            } else {
                LucideIcon("lock", color: solid ? Theme.selectedText : Theme.warn, size: 11)
                    .frame(width: 11, height: 11)
                    .help("Asks for a password each time: right-click → Set Up Login Without a Password…")
            }
        }
    }

    @ViewBuilder var badge: some View {
        HStack(spacing: 6) {
            badgeOnly
            keyMark
        }
    }

    @ViewBuilder var badgeOnly: some View {
        switch node.kind {
        case .agent(let id), .terminal(let id):
            if let p = store.pane(id) {
                HStack(spacing: 6) {
                    // Its branch, muted, as the TUI's row has it: what it is
                    // working on, cut in the middle before the state gives
                    // way — the state is what a glance is for. Settings →
                    // Agents can leave it off an agent's row ([agents] hide_branch).
                    if let b = p.branch, !b.isEmpty, store.showAgentBranch || p.agent == nil {
                        Text(b).font(.tree(size: 11, design: .monospaced)).foregroundStyle(dim)
                            .lineLimit(1).truncationMode(.middle)
                            .help(b)
                    }
                    // A Chat session says so: its kind, beside the agent's mark.
                    if p.chat == true {
                        LucideIcon("message-square", color: dim, size: 10).help("A Chat session: drawn as a chat, its terminal ⌘⇧J away")
                    }
                    // What it has spent, as the TUI's row says it.
                    let (m, pid) = unkey(id)
                    let c = store.costChip(machine: m, pane: pid)
                    if !c.isEmpty {
                        Text(c).font(.tree(size: 11)).foregroundStyle(dim).fixedSize()
                            .help(p.agent?.tokens.map(tokenSummary) ?? c)
                    }
                    if let end = paneEndBadge(p) {
                        // exited, exit N or failed in red, a terminal's # / ~ alert.
                        Text(end.text).font(.tree(size: 11.5, weight: end.tone == .err ? .semibold : .regular)).foregroundStyle(tone(end.tone))
                            .fixedSize().layoutPriority(1)
                    } else if let pill = Pill.state(p.agent?.state) {
                        pill.fixedSize().layoutPriority(1)
                    }
                    if paneEndBadge(p) == nil { BackgroundPill(store: store, pane: id).layoutPriority(1) }
                    if p.agent != nil { ArtifactCount(store: store, pane: id, dim: dim).layoutPriority(1) }
                    if p.agent != nil { MailCount(store: store, pane: id, dim: dim).layoutPriority(1) }
                }
            }
        case .machine(let m):
            if let link = store.machines.first(where: { $0.id == m }), !link.online {
                Text(link.state).font(.tree(size: 12)).foregroundStyle(link.state == "offline" ? Theme.err : dim)
                    .padding(.trailing, 2)
                    .help(link.why.isEmpty ? link.state : link.why)
                    .fixedSize()
            } else {
                HStack(spacing: 4) {
                    let c = store.costChip(machine: m)
                    if !c.isEmpty { muted(c).padding(.trailing, 2) }
                    if let link = store.machines.first(where: { $0.id == m }), !link.behind.isEmpty {
                        // Its server is older than this app's conch: what
                        // it lacks, and what brings it.
                        Text("behind").font(.tree(size: 11.5)).foregroundStyle(Theme.warn)
                            .help("conch there is from an older build and lacks \(link.behind.joined(separator: ", ")). Right-click → \(m == "local" ? "Reload server" : "Upgrade conch there").")
                    }
                    counts(node.badge)
                    // Folded, it says which agents it holds, as the mock's
                    // busybox row does.
                    if !open { FoldedAgents(names: store.snapshots[m]?.agentNames(in: store.ws, machine: m) ?? []) }
                }.fixedSize()
            }
        case .project(let pk):
            HStack(spacing: 6) {
                let c = store.costChip(machine: unkey(pk).machine, project: unkey(pk).id)
                if !c.isEmpty { muted(c) }
                counts(node.badge)
            }.fixedSize()
        case .groupTask:
            HStack(spacing: 6) {
                muted(node.detail)
                counts(node.badge)
            }.fixedSize()
        case .group(let m, let name):
            // How many repos, what they have cost, then what their agents
            // are doing; each repo said in full in the tooltip.
            HStack(spacing: 6) {
                muted(node.detail)
                let ids = store.group(m, name)?.projects ?? []
                let c = store.costChip(machine: m, projects: ids)
                if !c.isEmpty { muted(c) }
                counts(node.badge)
            }
            .fixedSize()
            .help(store.groupTip(m, name))
        case .section(let name) where name == "Agents":
            HStack(spacing: 6) {
                if let pk = sectionProject(node.id) {
                    let c = store.costChip(machine: unkey(pk).machine, project: unkey(pk).id, agentsOnly: true)
                    if !c.isEmpty { muted(c) }
                }
                if !node.badge.isEmpty { muted(node.badge) }
            }.fixedSize()
        case .section(let name) where name == "Worktrees":
            // What copy-on-write saved across them, in green, then how many.
            HStack(spacing: 6) {
                if !node.detail.isEmpty {
                    Text(node.detail).font(.tree(size: 11.5, design: .monospaced)).foregroundStyle(Theme.ok)
                        .help("\(node.detail) saved on disk: these worktrees share their files with the main checkout through copy-on-write clones, as each was made")
                }
                if !node.badge.isEmpty { muted(node.badge) }
            }.fixedSize()
        case .branch:
            // Each part in its own colour, as the TUI draws a branch row.
            node.parts.enumerated().reduce(Text("")) { acc, e in
                acc + Text((e.offset == 0 ? "" : " ") + e.element.text).foregroundColor(tone(e.element.tone))
            }
            .font(.tree(size: 11.5, design: .monospaced))
            .lineLimit(1).truncationMode(.head)
        default:
            if !node.badge.isEmpty { muted(node.badge).fixedSize() }
        }
    }

    func activate() {
        switch node.kind {
        case .agent(let id), .terminal(let id): store.open(id)
        case .branch(let pr, let name, _): store.openChanges(project: pr, branch: name)
        case .sessions(let pk): store.openSessions(project: pk)
        case .files(let pk): store.openFiles(project: pk)
        case .more(let pk, _): store.toggleAllBranches(pk)
        case .savedHost(let h): store.connectSaved(h)
        // A task across repos: its page, every repo on it.
        case .groupTask(let m, let g, let b): store.openTask(m, g, b)
        // A subagent has no screen of its own: its agent's is shown.
        case .subagent(let pane, _): store.open(pane)
        default: store.toggle(node) // animated by its NodeView, not the whole window
        }
    }
}

/// A project's or machine's buttons, as Orca's project row has them: + (a
/// new task in a project, a project on a machine), an agent or a terminal
/// started there, and ⋯, the row's whole menu — the one right-click opens.
struct RowButtonsView: View {
    @ObservedObject var store: Store
    let node: TreeNode
    let buttons: RowButtons
    let color: Color

    var body: some View {
        HStack(spacing: 1) {
            if let p = buttons.primary, !p.children.isEmpty {
                Menu { RowMenuItems(store: store, node: node, items: p.children, startable: node.machine.map { store.startable(on: $0) } ?? []) } label: { glyph(buttons.primaryIcon) }
                    .menuStyle(.button).buttonStyle(RowButtonStyle()).menuIndicator(.hidden).fixedSize()
                    .help(p.title + "…")
                    .accessibilityLabel(p.title)
            } else if let p = buttons.primary {
                Button { store.perform(p.action, on: node) } label: { glyph(buttons.primaryIcon) }
                    .buttonStyle(RowButtonStyle())
                    .help(p.title)
                    .accessibilityLabel(p.title)
            }
            if !buttons.tasks.isEmpty {
                Menu { RowMenuItems(store: store, node: node, items: buttons.tasks, startable: node.machine.map { store.startable(on: $0) } ?? []) } label: { glyph("bot") }
                    .menuStyle(.button).buttonStyle(RowButtonStyle()).menuIndicator(.hidden).fixedSize()
                    .help("New Task in a Project")
                    .accessibilityLabel("New Task in a Project")
            } else if let m = buttons.agentMachine {
                Menu {
                    AgentMenuList(agents: store.startable(on: m)) { a in
                        // ⌥ held: the other kind than its setting, Chat or Terminal.
                        store.otherKind = NSEvent.modifierFlags.contains(.option)
                        if let act = buttons.start(a) { store.perform(act, on: node, agent: a) }
                        store.otherKind = false
                    }
                    if buttons.offersTerminal {
                        Divider()
                        Button("Terminal") { if let act = buttons.start(nil) { store.perform(act, on: node) } }
                    }
                    if buttons.ssh { Button("SSH to a Host…") { store.perform(.sshToHost, on: node) } }
                    if store.addsACPAgents(on: m) {
                        Divider()
                        Button("Add an ACP Agent…") { store.askAddACP(on: m) }
                    }
                } label: { glyph("bot") }
                    .menuStyle(.button).buttonStyle(RowButtonStyle()).menuIndicator(.hidden).fixedSize()
                    .help(buttons.team == nil ? "Start an Agent" : "Start an Agent in This Team")
                    .accessibilityLabel(buttons.team == nil ? "Start an Agent" : "Start an Agent in This Team")
            }
            Menu { RowMenu(store: store, node: node) } label: { glyph("ellipsis") }
                .menuStyle(.button).buttonStyle(RowButtonStyle()).menuIndicator(.hidden).fixedSize()
                .help("More")
                .accessibilityLabel("More")
        }
        .fixedSize()
    }

    func glyph(_ name: String) -> some View {
        LucideIcon(name, color: color, size: 13).frame(width: 20, height: 18).contentShape(Rectangle())
    }
}

/// A tree row dragged onto a folder goes in it, and onto its section comes
/// out of its folder (Store.drop). Only those rows take a drop, and only
/// panes outside projects and saved hosts are dragged.
struct FolderDragDrop: ViewModifier {
    static let prefix = "conch-row:"
    @ObservedObject var store: Store
    let node: TreeNode
    let dragID: String?
    @State private var over = false

    var target: Bool {
        switch node.kind {
        case .folder, .cliSection, .group, .project, .team: return true
        default: return false
        }
    }

    func body(content: Content) -> some View {
        dropping(dragging(content))
    }

    @ViewBuilder func dragging(_ content: Content) -> some View {
        if let id = dragID {
            content.onDrag { NSItemProvider(object: (Self.prefix + id) as NSString) }
        } else {
            content
        }
    }

    @ViewBuilder func dropping(_ content: some View) -> some View {
        if target {
            content
                .overlay(RoundedRectangle(cornerRadius: Theme.corner(6, meadow: 10)).strokeBorder(over ? Theme.accent : .clear, lineWidth: 1.5))
                .onDrop(of: [.text], isTargeted: $over) { items in
                    guard let item = items.first else { return false }
                    _ = item.loadObject(ofClass: NSString.self) { obj, _ in
                        guard let s = obj as? String, s.hasPrefix(Self.prefix) else { return }
                        let id = String(s.dropFirst(Self.prefix.count))
                        DispatchQueue.main.async { _ = store.drop(id, on: node) }
                    }
                    return true
                }
        } else {
            content
        }
    }
}

/// A row button's look: nothing until the pointer is on it, then a shade.
struct RowButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View { Shaded(pressed: configuration.isPressed) { configuration.label } }

    /// A view of its own, so the pointer's being on it is state a view
    /// holds: a style's own state is not kept between bodies.
    struct Shaded<Label: View>: View {
        let pressed: Bool
        @ViewBuilder let label: Label
        @State private var over = false
        var body: some View {
            label
                .background(RoundedRectangle(cornerRadius: 4).fill(Theme.text.opacity(pressed ? 0.16 : over ? 0.08 : 0)))
                .onHover { over = $0 }
        }
    }
}

/// A row's right-click menu: the TUI's row menu (m), for what the app does
/// itself. Starting an agent is a submenu of the agents installed there.
struct RowMenu: View {
    @ObservedObject var store: Store
    let node: TreeNode

    var body: some View {
        // Equatable, so the store's every change — a frame, an agent's
        // state — redraws an open menu only when what it says has changed:
        // redrawing it each time made its open submenus flicker.
        RowMenuItems(store: store, node: node, items: store.menu(for: node),
                     startable: node.machine.map { store.startable(on: $0) } ?? [])
            .equatable()
    }
}

/// A menu's items, a submenu for one that has its own.
struct RowMenuItems: View, Equatable {
    // Not observed: RowMenu is, and hands down what the items show.
    let store: Store
    let node: TreeNode
    let items: [RowMenuItem]
    let startable: [AgentAvailability]

    nonisolated static func == (a: RowMenuItems, b: RowMenuItems) -> Bool {
        a.node.id == b.node.id && a.items == b.items && a.startable == b.startable
    }

    var body: some View {
        ForEach(Array(items.enumerated()), id: \.offset) { _, it in
            if !it.children.isEmpty {
                Menu(it.title) { RowMenuItems(store: store, node: node, items: it.children, startable: startable) }
            } else if it.action == .divider {
                Divider()
            } else if it.action == .disabled {
                if let a = it.agent {
                    AgentMenuButton(agent: a, title: it.title) {}.disabled(true)
                } else {
                    Button(it.title) {}.disabled(true)
                }
            } else if it.picksAgent {
                Menu(it.title) {
                    AgentMenuList(agents: startable) { a in
                        store.otherKind = NSEvent.modifierFlags.contains(.option)
                        store.perform(it.action, on: node, agent: a)
                        store.otherKind = false
                    }
                }
            } else if let a = it.agent {
                AgentMenuButton(agent: a, title: it.title) { store.perform(it.action, on: node) }
            } else {
                Button(it.title) { store.perform(it.action, on: node) }
            }
        }
    }
}

/// One message to several panes, as the TUI's broadcast: who it goes to,
/// ticked as the TUI ticks them, and what it says. ⌘↩ sends.
struct BroadcastSheet: View {
    @ObservedObject var store: Store
    @State var draft: BroadcastDraft
    @FocusState private var typing: Bool

    var body: some View {
        let n = draft.targets.filter(\.ticked).count
        let shells = draft.targets.contains { $0.ticked && $0.agent == nil }
        VStack(alignment: .leading, spacing: 12) {
            Text("Broadcast · \(draft.title)").font(.ui(size: 15, weight: .semibold))
            Text("An agent takes it as its next message; a terminal runs it as a command.")
                .font(.ui(size: 12)).foregroundStyle(.secondary)
            TextEditor(text: $draft.text)
                .font(.ui(size: 13)).frame(minHeight: 90)
                .scrollContentBackground(.hidden).padding(6)
                .background(RoundedRectangle(cornerRadius: 6).fill(Color(nsColor: .textBackgroundColor)))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(Color.secondary.opacity(0.3)))
                .focused($typing)
            ScrollView {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach($draft.targets) { $t in
                        HStack(spacing: 8) {
                            Toggle("", isOn: $t.ticked).toggleStyle(.checkbox).labelsHidden()
                            if let a = t.agent { Mark(agent: a) } else { LucideIcon(name: .terminal, color: Theme.muted, size: 12) }
                            Text(t.name).font(.ui(size: 12.5)).lineLimit(1)
                            if t.waiting {
                                Text("waiting on an answer: this would answer it").font(.ui(size: 11)).foregroundStyle(Theme.warn)
                            }
                            Spacer()
                        }
                    }
                }
            }
            .frame(maxHeight: 220)
            HStack {
                if shells { Text("Terminals ticked run it as a command.").font(.ui(size: 11.5)).foregroundStyle(Theme.warn) }
                Spacer()
                Button("Cancel") { store.broadcastDraft = nil }.keyboardShortcut(.cancelAction)
                Button("Send to \(n)") { store.sendBroadcast(draft) }
                    .keyboardShortcut(.return, modifiers: .command)
                    .disabled(n == 0 || draft.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(18)
        .frame(width: 520)
        .onAppear { typing = true }
    }
}

/// A new task: a prompt, the agent to give it to, and, if wanted, the
/// branch's name — `conch task`, from a sheet. The server makes the branch
/// and its worktree and starts the agent there.
struct TaskSheet: View {
    @ObservedObject var store: Store
    @State var draft: TaskDraft
    @State private var issues: [IssueInfo] = []
    @State private var tickets: [TicketInfo] = []
    @FocusState private var promptFocused: Bool

    var project: ProjectInfo? {
        let (m, id) = unkey(draft.project)
        return store.snapshots[m]?.project(id)
    }

    var body: some View {
        let (m, _) = unkey(draft.project)
        VStack(alignment: .leading, spacing: 12) {
            Text("New task").font(.ui(size: 15, weight: .semibold))
            Text([project?.name ?? "", m == "local" ? "" : store.label(m)].filter { !$0.isEmpty }.joined(separator: " · ")
                 + (project?.git == false ? " — not a git repository yet: Start asks whether to make it one" : " — on a branch and worktree of its own"))
                .font(.ui(size: 12)).foregroundStyle(.secondary)
            if !draft.base.isEmpty {
                Text("Starts from \(draft.baseLabel.isEmpty ? String(draft.base.prefix(8)) : draft.baseLabel)")
                    .font(.ui(size: 12)).foregroundStyle(.secondary).lineLimit(1)
            }
            TextEditor(text: $draft.prompt)
                .font(.ui(size: 13)).frame(minHeight: 120)
                .scrollContentBackground(.hidden).padding(6)
                .background(RoundedRectangle(cornerRadius: 6).fill(Color(nsColor: .textBackgroundColor)))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(Color.secondary.opacity(0.3)))
                .focused($promptFocused)
            HStack(spacing: 12) {
                Picker("Agent", selection: $draft.agent) {
                    let g = agentMenuGroups(store.startable(on: m))
                    ForEach(g.native, id: \.name) { a in AgentPickerRow(agent: a).tag(a.name) }
                    if !g.acp.isEmpty {
                        Section("Over ACP") {
                            ForEach(g.acp, id: \.name) { a in AgentPickerRow(agent: a).tag(a.name) }
                        }
                    }
                }
                .frame(maxWidth: 240)
                if project?.git != false {
                    TextField("Branch (conch names one)", text: $draft.branch).frame(maxWidth: 260)
                }
                // Which team it joins: its rules' by default, said by name.
                if !store.teams.isEmpty, taskWhenArgs(draft.when).isEmpty {
                    let ruled = teamFor(store.teams, set: nil, project: project?.name, branch: draft.branch)
                    Picker("Team", selection: $draft.team) {
                        Text(ruled.map { "By rule: \($0)" } ?? "By rule: none").tag("")
                        ForEach(store.teams.map(\.name), id: \.self) { Text($0).tag($0) }
                        Text("No team").tag(AgentTeam.none)
                    }
                    .frame(maxWidth: 220)
                }
            }
            HStack(spacing: 12) {
                if !issues.isEmpty {
                    Picker("Issue", selection: Binding(get: { draft.issue ?? 0 }, set: { draft.issue = $0 == 0 ? nil : $0 })) {
                        Text("None").tag(0)
                        ForEach(issues) { Text("#\($0.number) \($0.title)").lineLimit(1).tag($0.number) }
                    }
                    .frame(maxWidth: 300)
                    .help("Work on a GitHub issue: its title and body are the prompt, and anything typed above is added")
                }
                if !tickets.isEmpty {
                    Picker("Ticket", selection: Binding(get: { draft.ticket }, set: { draft.ticket = $0; if !$0.isEmpty { draft.issue = nil } })) {
                        Text("None").tag("")
                        ForEach(tickets) { Text($0.label).lineLimit(1).tag($0.ref) }
                    }
                    .frame(maxWidth: 300)
                    .help("Work on a Linear or Jira ticket: its title, body and comments are the prompt, and anything typed above is added")
                }
                TextField("When: now, 14:05, +30m, every 1d, queue, after BRANCH", text: $draft.when)
                    .frame(maxWidth: 360)
                    .help("Later is kept by the server, and starts with conch closed too")
            }
            HStack {
                Spacer()
                Button("Cancel") { store.taskDraft = nil }.keyboardShortcut(.cancelAction)
                Button(taskWhenArgs(draft.when).isEmpty ? "Start" : "Schedule") { store.startTask(draft) }
                    .keyboardShortcut(.return, modifiers: .command)
                    .disabled(draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && (draft.issue ?? 0) == 0 && draft.ticket.isEmpty)
            }
            Text("⌘↩ starts it").font(.ui(size: 11)).foregroundStyle(.secondary)
        }
        .padding(18)
        .frame(width: 560)
        .onAppear { promptFocused = true }
        .task {
            async let i = store.issues(for: draft.project)
            async let t = store.tickets(for: draft.project)
            (issues, tickets) = await (i, t)
        }
    }
}

/// A waiting agent as direction C's card: its mark and name with what it
/// wants as a pill, the question in a line or two, where it is, and its
/// choices as buttons — the agent's own cursor's in amber. A click on the
/// card, not a button, opens the agent.
struct NeedsYouCard: View {
    @ObservedObject var store: Store
    let key: String
    let pane: PaneInfo
    let machine: String
    @State private var hovering = false

    var body: some View {
        let q = store.questions[key]
        // Its text stays the question's while an answer is on its way,
        // rather than falling back to the agent's message for a moment.
        let shown = q ?? store.answered.question(key)
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                Mark(agent: pane.agent?.name)
                Text(pane.displayName).font(.ui(size: 13, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                Spacer(minLength: 4)
                Pill(text: questionKind(pane.agent?.message), fg: Theme.onWarn, bg: Theme.warn)
            }
            let text = cardText(shown?.text.isEmpty == false ? shown!.text : (pane.agent?.message ?? ""), choices: shown?.choices ?? [])
            if !text.isEmpty {
                Text(text).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2).lineLimit(2)
            }
            let place = [store.snapshots[machine]?.place(of: pane) ?? "", machine == "local" ? "" : store.label(machine)]
                .filter { !$0.isEmpty }.joined(separator: " · ")
            if !place.isEmpty {
                Text(place).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
            }
            if let q, !q.choices.isEmpty {
                ChoiceButtons(store: store, pane: key, question: q)
            } else if store.answered.answering(key) {
                // Answered from here; the card goes once the agent moves on.
                Text("Sending your answer…").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            } else {
                Button("Open to Answer") { store.open(key) }.buttonStyle(.plain)
                    .font(.ui(size: 11.5, weight: .medium)).foregroundStyle(Theme.accent)
            }
        }
        .padding(.horizontal, Theme.ink ? 16 : 11).padding(.top, Theme.ink ? 12 : 10).padding(.bottom, Theme.ink ? 24 : 10)
        .background {
            if Theme.ink {
                InkBubble()
            } else if Theme.meadow {
                // A note pinned in the tree.
                Color.clear.meadowNote()
            } else {
                RoundedRectangle(cornerRadius: 10).fill(hovering ? Theme.raise : Theme.raise.opacity(0.7))
            }
        }
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.ink || Theme.meadow ? .clear : Theme.warn.opacity(0.55)))
        .contentShape(RoundedRectangle(cornerRadius: 10))
        .onHover { hovering = $0 }
        .onTapGesture { store.open(key) }
        .padding(.bottom, 6)
    }
}

/// A question's choices as C's buttons: side by side when they are short
/// (Allow · Always · Deny), one under another when they are not; the one
/// the agent's cursor is on in amber.
struct ChoiceButtons: View {
    @ObservedObject var store: Store
    let pane: String
    let question: Question

    var body: some View {
        let short = question.choices.count <= 3 && question.choices.map(\.label.count).reduce(0, +) <= 30
        let layout = short ? AnyLayout(HStackLayout(spacing: 6)) : AnyLayout(VStackLayout(alignment: .leading, spacing: 5))
        layout {
            ForEach(question.choices, id: \.choice) { c in
                let on = c.default == true
                Button { store.answer(pane, question, c) } label: {
                    Text(c.label).font(.ui(size: 11.5, weight: on ? .semibold : .regular)).lineLimit(1).truncationMode(.tail)
                        .foregroundStyle(Theme.ink ? (on ? Theme.window : Theme.inkLine) : on ? Theme.onWarn : Theme.text)
                        .padding(.horizontal, 9).padding(.vertical, 3)
                        .frame(maxWidth: short ? nil : .infinity, alignment: .leading)
                        .modifier(AnswerLook(on: on))
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("Answer “\(c.label)” without opening the agent")
            }
        }
    }
}

// MARK: - tabs

struct TabBar: View {
    @ObservedObject var store: Store
    /// How far the scrolling strip fades out at each end.
    static let fade: CGFloat = 24

    var tabs: some View {
        HStack(alignment: .bottom, spacing: 2) {
            ForEach(Array(store.layout.tabs.enumerated()), id: \.element.id) { i, tab in
                TabButton(store: store, index: i, tab: tab).id(tab.id)
            }
        }
    }

    var plus: some View {
        // A terminal, a browser, or a browser beside what is in front.
        Menu {
            Button("New Terminal Tab") { store.newTerminal(split: nil) }.keyboardShortcut("t", modifiers: .command)
            Button("New Browser Tab") { store.openBrowser(nil) }.keyboardShortcut("b", modifiers: [.command, .shift])
            Divider()
            Button("Split Right with Browser") { store.openBrowser(nil, split: .horizontal) }.keyboardShortcut("d", modifiers: [.command, .option])
            Button("Split Down with Browser") { store.openBrowser(nil, split: .vertical) }.keyboardShortcut("d", modifiers: [.command, .option, .shift])
        } label: {
            Text("+").font(.ui(size: 15)).foregroundStyle(Theme.muted).frame(width: 26, height: 30)
        }
        .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
        .focusable(false).help("New terminal or browser tab (⌘T, ⇧⌘B), or a browser in a split")
    }

    var body: some View {
        HStack(alignment: .bottom, spacing: 2) {
            // The tabs as a row while they fit, + just after them; when
            // there are more than fit, a strip that scrolls sideways with the
            // one on screen kept in sight. Where it is stays put at the
            // right, so nothing is pushed out of the window.
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .bottom, spacing: 2) { tabs; plus }
                HStack(alignment: .bottom, spacing: 2) {
                    ScrollViewReader { proxy in
                        ScrollView(.horizontal, showsIndicators: false) {
                            // Padded by the fade, so a tab scrolled to the
                            // very end is whole and clear; only one the
                            // edge cuts fades out.
                            tabs.padding(.bottom, 1).padding(.horizontal, TabBar.fade)
                        }
                        .mask(HStack(spacing: 0) {
                            LinearGradient(colors: [.clear, .black], startPoint: .leading, endPoint: .trailing).frame(width: TabBar.fade)
                            Rectangle()
                            LinearGradient(colors: [.black, .clear], startPoint: .leading, endPoint: .trailing).frame(width: TabBar.fade)
                        })
                        .onChange(of: store.layout.active) { i in
                            if store.layout.tabs.indices.contains(i) {
                                withAnimation(.easeOut(duration: 0.15)) { proxy.scrollTo(store.layout.tabs[i].id) }
                            }
                        }
                        .onAppear {
                            if store.layout.tabs.indices.contains(store.layout.active) { proxy.scrollTo(store.layout.tabs[store.layout.active].id) }
                        }
                    }
                    plus
                }
            }
            .layoutPriority(1)
            Spacer(minLength: 8)
            // Where the tab on screen is: its project and machine, as the
            // TUI's tab bar ends — cut, never pushed out.
            if let k = store.layout.focused {
                Text(store.scope(of: k)).font(.ui(size: 12)).foregroundStyle(Theme.muted)
                    .lineLimit(1).truncationMode(.head)
                    .frame(maxWidth: 220, alignment: .trailing).fixedSize(horizontal: true, vertical: false)
                    .layoutPriority(2) // its room before the tabs': they scroll, it cannot
                    .padding(.bottom, 9)
            }
        }
        .padding(.horizontal, 10).frame(height: 36)
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.ink ? Theme.inkLine : Theme.line).frame(height: Theme.ink ? AppStyle.ink.border : 1) }
    }
}

struct TabButton: View {
    @ObservedObject var store: Store
    let index: Int
    let tab: ConchKit.Tab

    /// What the tab is called: a branch's changes as the mock names them,
    /// a project's sessions or commits by the project, else the pane.
    func title(changes: (machine: String, project: String, branch: String)?, pane p: PaneInfo?) -> String {
        if let n = tab.name { return n }
        if let a = tab.benchAgent { return "Workbench · " + (store.pane(a)?.displayName ?? "agent") }
        if let c = changes { return "\(c.branch) changes" }
        func project(_ m: String, _ id: String) -> String { store.snapshots[m]?.project(id)?.name ?? id }
        if let s = parseSessionsKey(tab.focused) { return "Sessions · " + project(s.machine, s.project) }
        if let s = parseMailKey(tab.focused) { return "Mail · " + project(s.machine, s.project) }
        if let c = parseCommitsKey(tab.focused) { return "Commits · " + project(c.machine, c.project) }
        if let f = parseFilesKey(tab.focused) { return "Files · " + project(f.machine, f.project) }
        if let s = parseSetupKey(tab.focused) { return "Agent setup · " + project(s.machine, s.project) }
        if let p = parseMobileKey(tab.focused) { return "Preview · " + project(p.machine, p.project) }
        if let t = parseTaskKey(tab.focused) { return "\(t.branch) · \(t.group)" }
        if let u = parseBrowserKey(tab.focused), let a = parseArtifactsAddress(u) {
            // An Artifacts tab is named by its agent, whichever tab is in front.
            return "Artifacts · " + (store.pane(a)?.displayName ?? "agent")
        }
        if let u = parseBrowserKey(tab.focused) {
            let t = store.browserViews[tab.focused]?.title ?? ""
            if !t.isEmpty { return t }
            let a = store.browserViews[tab.focused]?.address ?? u
            return a.isEmpty || a.hasPrefix("about:") ? "New Tab" : (URL(string: a)?.host.map { h in URL(string: a)?.port.map { "\(h):\($0)" } ?? h } ?? a)
        }
        return p?.displayName ?? tab.focused
    }

    /// Another tab as its menu names it: its number and its title.
    func tabLabel(_ j: Int) -> String {
        let t = store.layout.tabs[j]
        let other = TabButton(store: store, index: j, tab: t)
        return "\(j + 1)  " + other.title(changes: parseChangesKey(t.focused), pane: store.pane(t.benchAgent ?? t.focused))
    }

    var body: some View {
        let on = index == store.layout.active
        // A workbench is named and marked by its agent, whatever has focus.
        let p = store.pane(tab.benchAgent ?? tab.focused)
        HStack(spacing: 7) {
            let changes = parseChangesKey(tab.focused)
            // Its number, for ⌘1–⌘9.
            if index < 9 {
                Text("\(index + 1)").font(.ui(size: 10.5, weight: .medium, design: .monospaced)).foregroundStyle(Theme.muted)
            }
            if let a = p?.agent {
                Mark(agent: a.name)
            } else {
                if parseSessionsKey(tab.focused) != nil {
                    LucideIcon("history", color: Theme.accent, size: 12)
                } else if parseMailKey(tab.focused) != nil {
                    LucideIcon("mail", color: Theme.accent, size: 12)
                } else if parseCommitsKey(tab.focused) != nil {
                    LucideIcon("git-commit-horizontal", color: Theme.accent, size: 12)
                } else if parseSetupKey(tab.focused) != nil {
                    LucideIcon("bot", color: Theme.accent, size: 12)
                } else if parseFilesKey(tab.focused) != nil {
                    LucideIcon("folder-open", color: Theme.accent, size: 12)
                } else if parseBrowserKey(tab.focused).flatMap(parseArtifactsAddress) != nil {
                    LucideIcon("layers", color: Theme.accent, size: 12)
                } else if parseBrowserKey(tab.focused) != nil {
                    LucideIcon(browserIcon, color: Theme.accent, size: 12)
                } else if parseMobileKey(tab.focused) != nil {
                    LucideIcon("smartphone", color: Theme.accent, size: 12)
                } else if parseTaskKey(tab.focused) != nil {
                    LucideIcon("layout-grid", color: Theme.accent, size: 12)
                } else if changes == nil {
                    LucideIcon(p?.iconName ?? "terminal", color: Theme.muted, size: 12)
                } else {
                    LucideIcon(name: .gitBranch, color: Theme.muted, size: 12)
                }
            }
            // A branch's changes are named as the mock names them; a
            // project's sessions by the project.
            Text(title(changes: changes, pane: p))
                .font(.ui(size: 12.5)).lineLimit(1).truncationMode(.tail)
                .frame(maxWidth: 200, alignment: .leading).fixedSize(horizontal: true, vertical: false)
            if tab.root.panes.count > 1 {
                // More than one split in it, as the TUI's tab bar marks it.
                Text("⊞").font(.ui(size: 11)).foregroundStyle(Theme.muted).help("\(tab.root.panes.count) splits")
            }
            if tab.root.panes.contains(where: { store.pane($0)?.agent?.state == .blocked }) {
                // The mock's waiting badge: a round amber one with a bold !.
                Text("!").font(.ui(size: 10.5, weight: .heavy)).foregroundStyle(Theme.onWarn)
                    .frame(width: 15, height: 15).background(Circle().fill(Theme.warn))
                    .help("waiting for you")
            } else if tab.root.panes.contains(where: { store.pane($0)?.agent?.state == .working }) {
                // An agent at work in it: the TUI's spinner, turning.
                TimelineView(.periodic(from: spinnerEpoch, by: spinnerInterval)) { ctx in
                    Text(spinnerFrame(at: ctx.date)).font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.work)
                }
            }
            if on {
                Button { store.closeSplit() } label: { Image(systemName: "xmark").font(.ui(size: 9, weight: .semibold)) }
                    .buttonStyle(.plain).foregroundStyle(Theme.muted)
            }
        }
        .foregroundStyle(Theme.ink && on ? Theme.window : on ? Theme.text : Theme.text2)
        .font(.ui(size: 12.5, weight: Theme.ink ? .semibold : .regular))
        .padding(.horizontal, 12).frame(height: 30)
        .background {
            if Theme.ink {
                // A paper tab, inked; the one on screen solid ink.
                Rectangle().fill(on ? Theme.inkLine : Theme.window)
                    .overlay(Rectangle().strokeBorder(Theme.inkLine, lineWidth: 2))
            } else {
                UnevenRoundedRectangle(topLeadingRadius: Theme.meadow ? 12 : 7, topTrailingRadius: Theme.meadow ? 12 : 7).fill(on ? Theme.raise : .clear)
            }
        }
        .overlay(alignment: .topTrailing) {
            // Meadow: a leaf on the tab on screen, where the others have none.
            if on && Theme.meadow { Text("❧").font(.ui(size: 11)).foregroundStyle(Theme.accentDeep).rotationEffect(.degrees(-20)).offset(x: 1, y: -1) }
        }
        .overlay(alignment: .bottom) {
            if on && !Theme.ink && !Theme.meadow { RoundedRectangle(cornerRadius: 1).fill(Theme.accent).frame(height: 2).padding(.horizontal, 8).offset(y: 1) }
        }
        .contentShape(Rectangle())
        .onTapGesture {
            store.layout.select(index)
            store.focusTerminal()
        }
        // Beside the click, not ahead of it: a double-click gesture placed
        // first held every single click back for the double-click interval.
        .simultaneousGesture(TapGesture(count: 2).onEnded { store.renameTab(index) })
        // Pressed as a click is, its close button still its own.
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isButton)
        .accessibilityAction {
            store.layout.select(index)
            store.focusTerminal()
        }
        .contextMenu {
            Button("Rename Tab…") { store.renameTab(index) }
            if tab.name != nil { Button("Name It by Its Pane") { store.layout.rename(index, to: "") } }
            let others = store.layout.tabs.indices.filter { store.layout.canJoin(index, into: $0) }
            if !others.isEmpty {
                Divider()
                Menu("Move Beside") {
                    ForEach(others, id: \.self) { j in
                        Button(tabLabel(j)) { store.joinTab(index, into: j, .horizontal) }
                    }
                }
                Menu("Move Below") {
                    ForEach(others, id: \.self) { j in
                        Button(tabLabel(j)) { store.joinTab(index, into: j, .vertical) }
                    }
                }
            }
            if tab.bench == nil, tab.root.panes.count > 1 {
                // The focused split back out, keeping its page (#323).
                Button("Move Split to Its Own Tab") { store.detachSplit(tab.focused) }
            }
            if let ref = store.paneRef(key: tab.focused) {
                Divider()
                Button("Copy Pane ID (\(ref))") { store.copyPaneRef(ref) }
            }
        }
        .help(store.paneRef(key: tab.focused).map { "\($0) — conch read \($0); right-click to copy it" } ?? "")
        // Dragged onto another tab, it takes that one's place.
        .onDrag { NSItemProvider(object: tab.id.uuidString as NSString) }
        .onDrop(of: [.text], isTargeted: nil) { items in
            guard let item = items.first else { return false }
            _ = item.loadObject(ofClass: NSString.self) { obj, _ in
                guard let id = obj as? String else { return }
                DispatchQueue.main.async {
                    if let from = store.layout.tabs.firstIndex(where: { $0.id.uuidString == id }) {
                        store.layout.moveTab(from: from, to: index)
                    }
                }
            }
            return true
        }
    }
}

// MARK: - type

extension Font {
    /// The window's face at a size: the system face, or under the Terminal
    /// style the monospace one (SF Mono) a little smaller, so a label takes
    /// the room it did. Every label in the window is set through this —
    /// a fixed .system font would stay proportional under Terminal.
    @MainActor static func ui(size: CGFloat, weight: Font.Weight = .regular, design: Font.Design = .default) -> Font {
        let st = Theme.style
        return .system(size: CGFloat(st.fontSize(Double(size)) * Theme.textScale), weight: weight, design: st.mono ? .monospaced : design)
    }

    /// ui in a chat: its text larger than the window's (chatFontSize),
    /// with the style and the window's Text Size on top as everywhere —
    /// set in Geist (or Geist Mono for code) where the app bundles them.
    @MainActor static func chat(size: CGFloat, weight: Font.Weight = .regular, design: Font.Design = .default) -> Font {
        .chatFace(size: CGFloat(chatFontSize(Double(size)) * Theme.chat.size.scale), weight: weight, design: design)
    }

    /// A chat's lines about its work — what it ran, a turn's line, what was
    /// allowed, a reply's actions — at the window's size, under the body.
    @MainActor static func chatMeta(size: CGFloat, weight: Font.Weight = .regular, design: Font.Design = .default) -> Font {
        .chatFace(size: CGFloat(chatFontSize(Double(size), .meta) * Theme.chat.size.scale), weight: weight, design: design)
    }

    /// Commands, paths and output in a chat, at the size given: board 18's
    /// sizes are already a chat's (ChatType), so no scale on top.
    @MainActor static func chatCode(size: Double, weight: Font.Weight = .regular) -> Font {
        .chatFace(size: CGFloat(size * Theme.chat.size.scale), weight: weight, design: .monospaced)
    }

    /// The families installed, read once: the bundled Geist faces are
    /// there from launch (ATSApplicationFontsPath) or not at all.
    @MainActor static let families = Set(NSFontManager.shared.availableFontFamilies)

    @MainActor static func chatFace(size: CGFloat, weight: Font.Weight, design: Font.Design) -> Font {
        let st = Theme.style
        guard let face = ConchKit.chatFace(monospaced: design == .monospaced, terminalStyle: st.mono, available: families, style: Theme.chat.style) else {
            return .ui(size: size, weight: weight, design: design)
        }
        return .custom(face, fixedSize: CGFloat(st.fontSize(Double(size)) * Theme.textScale)).weight(weight)
    }

    /// The face at its full size even in monospace: the tree's names and
    /// labels, which the sidebar widens for (AppStyle.sidebarWidth) — set a
    /// size smaller they read as too small, an agent's name at 12 points
    /// and a branch's at 11.
    @MainActor static func tree(size: CGFloat, weight: Font.Weight = .regular, design: Font.Design = .default) -> Font {
        .system(size: size * Theme.textScale, weight: weight, design: Theme.style.mono ? .monospaced : design)
    }
}

// MARK: - splits

struct SplitArea: View {
    @ObservedObject var store: Store
    let node: SplitNode
    /// The node's path from the tab's root, which its sizes are kept by.
    var path = ""

    var body: some View {
        switch node {
        case .leaf(let id):
            if parseChangesKey(id) != nil {
                ChangesView(store: store, model: store.changes(for: id)).id(id)
            } else if parseSessionsKey(id) != nil {
                SessionsView(model: store.sessions(for: id), store: store).id(id)
            } else if parseMailKey(id) != nil {
                MailView(store: store, key: id).id(id)
            } else if parseCommitsKey(id) != nil {
                CommitsView(model: store.commits(for: id), store: store).id(id)
            } else if parseSetupKey(id) != nil {
                SetupView(model: store.setup(for: id), store: store).id(id)
            } else if parseFilesKey(id) != nil {
                FilesView(model: store.files(for: id), store: store).id(id)
            } else if parseBrowserKey(id) != nil {
                if let model = store.browser(for: id) {
                    BrowserView(model: model,
                                close: { store.closeBrowser(id) },
                                ownTab: (store.layout.tab(showing: id).map { store.layout.tabs[$0].root.panes.count > 1 } ?? false)
                                    ? { store.browserToItsOwnTab(id) } : nil).id(id)
                } else {
                    Color.clear // closed, and drawn once more on its way out
                }
            } else if parseMobileKey(id) != nil {
                MobilePreviewView(model: store.mobilePreview(for: id), store: store).id(id)
            } else if parseTaskKey(id) != nil {
                TaskPageView(store: store, key: id).id(id)
            } else if let pk = parseChatKey(id), store.readsAsChat(pk) || store.pane(pk)?.chat == true {
                // Beside the agent's terminal in a workbench: the same
                // chat a Chat session draws, read from its transcript.
                BenchAgentChat(store: store, pane: pk).id(id)
            } else if parseChatKey(id) != nil {
                ChatView(store: store, model: store.chat(for: id)).id(id)
            } else if let agent = parseBenchShellKey(id) {
                BenchShellPlaceholder(store: store, agent: agent).id(id)
            } else {
                // Its own card for each pane, so moving to another tab
                // never shows one pane's terminal under another's header.
                PaneCard(store: store, pane: id, terminal: store.terminal(for: id)).id(id)
            }
        case .split(let axis, let kids):
            SplitStack(store: store, axis: axis, kids: kids, path: path)
        }
    }
}

/// A split's children side by side or stacked, each its share of the
/// length (Tab.shares), and between each two a gap that drags to move the
/// boundary — tmux's resize, by the mouse.
struct SplitStack: View {
    @ObservedObject var store: Store
    let axis: SplitNode.Axis
    let kids: [SplitNode]
    let path: String
    @State private var dragged: CGFloat = 0

    var body: some View {
        GeometryReader { g in
            let gap = store.gutter
            // A workbench's hidden parts take no room: the shown ones share
            // it in proportion (shownShares).
            let hidden = store.layout.current?.hidden ?? []
            let shown = shownKids(kids, hidden: hidden)
            let total = (axis == .horizontal ? g.size.width : g.size.height) - gap * CGFloat(max(shown.count - 1, 0))
            let all = store.layout.current?.shares(path, kids.count) ?? Array(repeating: 1 / Double(kids.count), count: kids.count)
            let w = shownShares(all, shown: shown)
            let layout = axis == .horizontal ? AnyLayout(HStackLayout(spacing: 0)) : AnyLayout(VStackLayout(spacing: 0))
            layout {
                ForEach(Array(shown.enumerated()), id: \.element) { j, i in
                    let len = max(total * CGFloat(w[j]), 0)
                    SplitArea(store: store, node: kids[i], path: path.isEmpty ? "\(i)" : "\(path).\(i)")
                        .frame(width: axis == .horizontal ? len : nil, height: axis == .vertical ? len : nil)
                    if j < shown.count - 1 { handle(between: i, and: shown[j + 1], shown: shown, gap: gap, total: total) }
                }
            }
        }
    }

    func handle(between i: Int, and next: Int, shown: [Int], gap: CGFloat, total: CGFloat) -> some View {
        Color.clear
            .frame(width: axis == .horizontal ? gap : nil, height: axis == .vertical ? gap : nil)
            .contentShape(Rectangle())
            .onHover { inside in
                if inside { (axis == .horizontal ? NSCursor.resizeLeftRight : NSCursor.resizeUpDown).push() } else { NSCursor.pop() }
            }
            .gesture(DragGesture(minimumDistance: 1)
                .onChanged { v in
                    let now = axis == .horizontal ? v.translation.width : v.translation.height
                    guard total > 0 else { return }
                    if shown.count == kids.count {
                        store.resizeSplit(path, n: kids.count, after: i, by: Double((now - dragged) / total))
                    } else {
                        store.resizeSplit(path, n: kids.count, between: i, and: next, shown: shown, by: Double((now - dragged) / total))
                    }
                    dragged = now
                }
                .onEnded { _ in dragged = 0 })
            .help("Drag to resize the splits")
    }
}

/// A pane's ID in its header, as conch's commands take it (p12, or
/// busybox:p12 on another machine): small and outlined, and a click copies
/// it.
struct PaneIDChip: View {
    @ObservedObject var store: Store
    let ref: String
    @State private var hover = false
    @State private var copied = false

    var body: some View {
        Text(paneIDChipText(ref, copied: copied))
            .font(.ui(size: 10.5, design: .monospaced))
            .foregroundStyle(copied ? Theme.ok : hover ? Theme.text : Theme.muted)
            .lineLimit(1)
            .padding(.horizontal, 5).padding(.vertical, 1)
            .background(RoundedRectangle(cornerRadius: 4).fill(hover ? Theme.raise : .clear))
            .overlay(RoundedRectangle(cornerRadius: 4).stroke(copied ? Theme.ok : Theme.line, lineWidth: 1))
            .contentShape(Rectangle())
            .onHover { hover = $0 }
            .onTapGesture { copy() }
            .help("Copy \(ref) — conch read \(ref), conch send \(ref) …")
            .accessibilityAddTraits(.isButton)
            .accessibilityLabel("Copy pane ID \(ref)")
            .accessibilityAction { copy() }
            .animation(.easeOut(duration: 0.15), value: copied)
    }

    /// Copies the ID and says so on the chip itself for a moment; a second
    /// click inside that moment starts it again rather than ending early.
    private func copy() {
        store.copyPaneRef(ref)
        copied = true
        let at = Date()
        clickedAt = at
        DispatchQueue.main.asyncAfter(deadline: .now() + paneIDCopiedFor) {
            if clickedAt == at { copied = false }
        }
    }

    @State private var clickedAt = Date.distantPast
}

struct PaneCard: View {
    @ObservedObject var store: Store
    let pane: String
    @ObservedObject var terminal: PaneTerminal

    var body: some View {
        let p = store.pane(pane)
        let focused = store.layout.focused == pane
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                if let a = p?.agent { Mark(agent: a.name) } else { LucideIcon(p?.iconName ?? "terminal", color: Theme.muted, size: 12) }
                Text(p?.agent?.name ?? p?.name ?? pane).font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.text)
                if let b = p?.branch, !b.isEmpty {
                    Text(b).font(.ui(size: 11, design: .monospaced)).foregroundStyle(Theme.text2)
                        .padding(.horizontal, 6).padding(.vertical, 1).background(RoundedRectangle(cornerRadius: 5).fill(Theme.raise))
                }
                // Copy mode (⌘⇧C): the badge, and where its cursor is.
                if let m = store.copyMode, m.pane == pane {
                    CopyBadge()
                    Text(m.status).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
                }
                // Its context against the model's window, output and cost,
                // as the TUI's pane header has them.
                if store.showCost, let t = p?.agent?.tokens {
                    if p?.chat == true {
                        // A chat's: what the whole chat has taken, a click away.
                        ChatUsageButton(store: store, pane: pane, line: tokenSummary(t))
                    } else {
                        Text(tokenSummary(t)).font(.ui(size: 11, design: .monospaced)).foregroundStyle(Theme.muted).lineLimit(1)
                    }
                }
                Spacer()
                if store.appLook.ports, let ports = p?.listening, !ports.isEmpty {
                    // What its programs listen on, a click away (pane.listening.v1).
                    ForEach(ports.prefix(3), id: \.self) { port in
                        ListeningPort(store: store, port: port, machine: unkey(pane).machine, pane: pane)
                    }
                } else if let p, p.agent == nil, let port = store.port(of: pane) {
                    PortLink(port: port, local: unkey(pane).machine == "local")
                }
                if p?.running == false {
                    Text("exited \(p?.exitCode ?? 0)").font(.ui(size: 11)).foregroundStyle(Theme.muted)
                }
                // In a workbench where the chat and this terminal share a
                // place, the way back to the chat — unless the chat is off.
                if store.offersChat, let t = store.layout.current, t.benchAgent == pane, t.bench != .agent {
                    ChatTerminalSwitch(store: store, chat: false)
                }
                // A Chat session flips between its chat and its terminal;
                // an agent in a terminal can be continued as a chat.
                if p?.chat == true {
                    let terminalShown = store.showsChatTerminal(pane)
                    Button {
                        store.flipChat(pane)
                    } label: {
                        HStack(spacing: 3) {
                            LucideIcon(terminalShown ? "message-square" : "terminal", color: Theme.text2, size: 11)
                            Text(terminalShown ? "Chat" : store.terminalAfterTurn.contains(pane) ? "Terminal when this turn ends" : "Terminal").font(.ui(size: 11))
                        }
                    }
                    .buttonStyle(.plain).foregroundStyle(Theme.text2).help(terminalShown ? "Show the chat (⌘⇧J)" : "Go on in the agent's own terminal, on this conversation (⌘⇧J); ⋯ → Show Its Log for conch's log")
                    Menu {
                        Button("Continue in Terminal") { store.continueOtherKind(pane) }
                        Button("Show Its Log") { store.chatTerminals.insert(pane) }
                        Divider()
                        Button("Copy as Markdown") { store.copyChatMarkdown(pane) }
                        Button("Save as Markdown…") { store.saveChatMarkdown(pane) }
                    } label: { LucideIcon("ellipsis", color: Theme.text2, size: 11) }
                        .menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
                } else if let why = store.chatUnsupportedReason(pane) {
                    // An agent conch cannot speak to as a chat: the option
                    // is there, greyed out, and says why.
                    Button { store.say(why, .err) } label: {
                        HStack(spacing: 3) {
                            LucideIcon("message-square", color: Theme.muted, size: 11)
                            Text("Chat").font(.ui(size: 11))
                        }
                        .opacity(0.45)
                    }
                    .buttonStyle(.plain).foregroundStyle(Theme.muted)
                    .help(why)
                } else if store.readsAsChat(pane) {
                    // A Terminal session: its chat, read from what it
                    // saves, in place of the terminal and back (⌘⇧J).
                    let shown = store.showsChat(pane)
                    Button { store.flipChat(pane) } label: {
                        HStack(spacing: 3) {
                            LucideIcon(shown ? "terminal" : "message-square", color: Theme.text2, size: 11)
                            Text(shown ? "Terminal" : "Chat").font(.ui(size: 11))
                        }
                    }
                    .buttonStyle(.plain).foregroundStyle(Theme.text2)
                    .help(shown ? "Show its terminal (⌘⇧J)" : "Show it as a chat, read from its conversation (⌘⇧J)")
                }
                // Git beside the chat or the terminal: changes, pull
                // request, conflicts.
                if paneShowsGitButton(inProject: p?.projectID != nil, agent: p?.agent != nil, chatSession: p?.chat == true) {
                    ChatGitHeader(store: store, chat: store.agentChat(for: pane))
                }
                // What a Claude agent published, beside it (artifact.list.v1),
                // once it has published something.
                if p?.agent?.name == "claude", store.listsArtifacts(unkey(pane).machine),
                   store.artifactShelf.showsChip(unkey(pane).machine, pane: unkey(pane).id) {
                    ArtifactsChip(store: store, pane: pane)
                }
                // What conch's commands call it — conch read p12 — a click away.
                if let ref = store.paneRef(key: pane) { PaneIDChip(store: store, ref: ref) }
                if Theme.ink, let a = p?.agent, let word = inkState(a) {
                    // Ink: the state as lettering, and a working agent's
                    // sound effect beside it.
                    if a.state == .working {
                        Lettering(text: "tap tap", size: 12, color: Theme.spot).rotationEffect(.degrees(-6))
                    }
                    if a.state == .working, let since = a.since {
                        TimelineView(.periodic(from: spinnerEpoch, by: 1)) { ctx in
                            Lettering(text: "\(word) \(elapsed(since, ctx.date))", size: 12, color: Theme.work)
                        }
                    } else {
                        Lettering(text: word, size: 12, color: a.state == .blocked ? Theme.spot : Theme.ok)
                    }
                } else if let a = p?.agent, a.state == .working, let since = a.since {
                    // How long it has been at it, as the mock's "working · 41s".
                    TimelineView(.periodic(from: spinnerEpoch, by: spinnerInterval)) { ctx in
                        Pill(text: "\(spinnerFrame(at: ctx.date)) working · \(elapsed(since, ctx.date))", fg: Theme.work, bg: Theme.work.opacity(0.18))
                    }
                } else {
                    Pill.state(p?.agent?.state)
                }
                BackgroundPill(store: store, pane: pane)
            }
            .padding(.horizontal, store.appLook.compact ? 8 : 10).frame(height: store.appLook.compact ? 22 : 30)
            .font(.ui(size: store.appLook.compact ? 11 : 12))
            .background(Theme.ink ? Theme.window : Theme.paneHeader.opacity(max(Theme.scene.paneOpacity, 0.8)))
            .overlay(alignment: .bottom) { Rectangle().fill(Theme.ink ? Theme.inkLine : Theme.line).frame(height: Theme.ink ? 2 : 1) }
            .contentShape(Rectangle())
            .contextMenu { SplitMenu(store: store, pane: pane) }
            .modifier(TabDrop(store: store, pane: pane))
            // A Chat session's chat has its own card for what it asks.
            if let q = store.questions[pane], !q.choices.isEmpty, p?.chat != true || store.showsChatTerminal(pane) {
                AnswerStrip(store: store, pane: pane, question: q)
            }
            // Where its conversation came from, after a switch.
            // A chat says it with its own divider, in the conversation.
            if !store.showsChat(pane), let text = store.switchBannerText(pane) {
                SwitchBannerView(store: store, pane: pane, text: text)
            }
            if store.showsChat(pane) {
                // A Chat session: the chat, its terminal (the host's log) ⌘⇧J away.
                AgentChatView(store: store, model: store.agentChat(for: pane))
            } else {
            GitBeside(store: store, chat: store.agentChat(for: pane),
                      shown: paneShowsGitButton(inProject: p?.projectID != nil, agent: p?.agent != nil, chatSession: p?.chat == true)) {
            TerminalHost(terminal: terminal, paneSize: p.flatMap { i in i.cols.flatMap { c in i.rows.map { CellSize(cols: c, rows: $0) } } })
                .overlay(alignment: .topTrailing) {
                    if store.find?.pane == pane { FindBar(store: store, terminal: terminal).padding(8) }
                }
                .overlay {
                    // Copy mode's snapshot over the terminal, which goes on
                    // underneath.
                    if let m = store.copyMode, m.pane == pane { CopyModeView(store: store, mode: m, terminal: terminal) }
                }
                .overlay(alignment: .top) {
                    if let t = store.copyToast, t.pane == pane { CopyToast(text: t.text).padding(.top, 40) }
                }
                .onChange(of: focused) { _, now in
                    // Copy mode is the focused pane's: it ends when focus moves on.
                    if !now, store.copyMode?.pane == pane { store.closeCopyMode() }
                }
                .overlay(alignment: .bottomTrailing) {
                    if let size = terminal.letterbox { LetterboxNote(size: size) { terminal.take() }.padding(10) }
                }
                .overlay(alignment: .bottom) {
                    if terminal.linesBelow > 0, terminal.letterbox == nil {
                        LinesBelow(count: terminal.linesBelow) { terminal.scrollToBottom() }.padding(.bottom, 12)
                    }
                }
                .overlay(alignment: .bottom) {
                    if let ask = store.switchCard, ask.pane == pane { SwitchCardView(store: store, ask: ask) }
                    if let offer = store.limitCard, offer.pane == pane { LimitCardView(store: store, card: offer) }
                }
            }
            }
        }
        // As far as [app] background_through lets the scene in: solid
        // unless a scene is on and through is set.
        .background(Theme.paneFill)
        .clipShape(RoundedRectangle(cornerRadius: CGFloat(Theme.style.corner)))
        .modifier(CardFrame(focused: focused))
        .onTapGesture { store.focus(pane) }
    }
}

/// A pane's find bar, as a terminal's ⌘F: the query, which way to look,
/// and what the last look said. Return looks older, as the TUI's / does —
/// what was just printed is usually what is wanted — and the arrows both
/// ways; esc closes it.
struct FindBar: View {
    @ObservedObject var store: Store
    /// The pane's terminal: a raw one's search is Ghostty's, which says
    /// how many it found and which is in view.
    @ObservedObject var terminal: PaneTerminal
    @FocusState private var typing: Bool

    var body: some View {
        let f = store.find
        HStack(spacing: 6) {
            LucideIcon("search", color: Theme.muted, size: 12)
            TextField("Find in pane", text: Binding(get: { store.find?.query ?? "" }, set: { store.find?.query = $0 }))
                .textFieldStyle(.plain).font(.ui(size: 12)).frame(width: 170)
                .focused($typing)
                .onSubmit { store.findNext(back: true); typing = true }
                .onExitCommand { store.closeFind() }
            if terminal.raw, store.rawSearched != nil, let n = terminal.searchTotal {
                Text(rawSearchNote(selected: terminal.searchSelected, total: n)).font(.ui(size: 11))
                    .foregroundStyle(n == 0 ? Theme.err : Theme.muted).lineLimit(1)
            } else if let note = f?.note, !note.isEmpty {
                Text(note).font(.ui(size: 11)).foregroundStyle(note == "Not found" || note.hasPrefix("conch") ? Theme.err : Theme.muted)
                    .lineLimit(1).frame(maxWidth: 180)
            }
            Button { store.findNext(back: true) } label: { LucideIcon("chevron-up", size: 12) }
                .buttonStyle(.plain).help("Older (⌘G)").disabled(f?.query.isEmpty ?? true)
            Button { store.findNext(back: false) } label: { LucideIcon("chevron-down", size: 12) }
                .buttonStyle(.plain).help("Newer (⇧⌘G)").disabled(f?.query.isEmpty ?? true)
            Button { store.closeFind() } label: { LucideIcon("x", size: 12) }
                .buttonStyle(.plain).help("Close (esc)")
        }
        .padding(.horizontal, 10).padding(.vertical, 6)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.paneHeader))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
        .shadow(color: .black.opacity(0.25), radius: 6, y: 2)
        .onAppear { typing = true }
        .onChange(of: store.findFocus) { _ in typing = true }
    }
}

/// Over the dots of a letterbox: whose size the pane is, and the way to
/// take it — a click, as typing would.
struct LetterboxNote: View {
    @Environment(\.conchTheme) private var look
    let size: CellSize
    let take: () -> Void

    var body: some View {
        let _ = look
        Button(action: take) {
            HStack(spacing: 6) {
                Text("Sized \(size.cols)×\(size.rows) for another window").foregroundStyle(Theme.text2)
                Text("Take it").fontWeight(.semibold).foregroundStyle(Theme.accent)
            }
            .font(.ui(size: 11.5))
            .padding(.horizontal, 10).padding(.vertical, 5)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.paneHeader))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line2))
        }
        .buttonStyle(.plain)
        .help(letterboxNote(size))
    }
}

/// A raw pane scrolled back into Ghostty's history: how much is below,
/// and the way back down.
struct LinesBelow: View {
    @Environment(\.conchTheme) private var look
    let count: Int
    let down: () -> Void

    var body: some View {
        let _ = look
        Button(action: down) {
            Text("↓ \(count) line\(count == 1 ? "" : "s") below · End").font(.ui(size: 11.5, weight: .medium)).foregroundStyle(Theme.text)
                .padding(.horizontal, 11).padding(.vertical, 4)
                .background(Capsule().fill(Theme.raise))
                .overlay(Capsule().stroke(Theme.line2))
                .shadow(color: .black.opacity(0.35), radius: 6, y: 2)
        }
        .buttonStyle(.plain)
    }
}

/// A port a pane's programs listen on: here a click opens it; on another
/// machine it copies the ssh tunnel that brings it here.
struct ListeningPort: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    let port: Int
    let machine: String
    /// The pane listening on it, so its page opens beside it.
    var pane: String? = nil

    var body: some View {
        let _ = look
        let local = machine == "local"
        Text(portLabel(port, machine: local ? "local" : store.label(machine)) + (local ? " ↗" : ""))
            .font(.ui(size: 11, weight: .medium, design: .monospaced)).foregroundStyle(Theme.accent)
            .padding(.horizontal, 6).padding(.vertical, 1)
            .background(RoundedRectangle(cornerRadius: 5).fill(Theme.accent.opacity(0.14)))
            .overlay(RoundedRectangle(cornerRadius: 5).stroke(Theme.accent.opacity(0.35)))
            .help(local ? "Listening on \(port) — click to open it beside this pane, ⌘-click in a tab of its own, ⌥-click in your browser"
                        : "Listening on \(port) on \(store.label(machine)) — click to copy an ssh tunnel to it")
            .onTapGesture {
                let mods = NSEvent.modifierFlags
                store.openPort(port, machine: machine, outside: mods.contains(.option),
                               beside: mods.contains(.command) ? nil : pane)
            }
    }
}

/// The same answers along the top of the agent's own card.
struct AnswerStrip: View {
    @ObservedObject var store: Store
    let pane: String
    let question: Question

    var body: some View {
        HStack(spacing: 6) {
            Text(Theme.ink ? "!?" : Theme.meadow ? "☀" : "⚑").font(.ui(size: 12, weight: Theme.ink ? .black : .regular)).foregroundStyle(Theme.ink ? Theme.spot : Theme.warn)
            Text(question.text.isEmpty ? "Waiting for your answer" : question.text).font(.ui(size: 12))
                .foregroundStyle(Theme.text).lineLimit(1)
            Spacer(minLength: 8)
            ForEach(question.choices.prefix(4), id: \.choice) { c in
                // The box is the button's label, so all of it takes the
                // click: drawn around a plain button, only the word did,
                // and a click beside it went to the card and focused it.
                Button { store.answer(pane, question, c) } label: {
                    Text(c.label).font(.ui(size: 12, weight: c.default == true ? .semibold : .regular))
                        .lineLimit(1).frame(maxWidth: 200)
                        .foregroundStyle(Theme.ink ? (c.default == true ? Theme.window : Theme.inkLine) : c.default == true ? Theme.onWarn : Theme.text)
                        .padding(.horizontal, 9).padding(.vertical, 3)
                        .modifier(AnswerLook(on: c.default == true, edged: false))
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("Answer “\(c.label)” without opening the agent")
            }
        }
        .padding(.horizontal, Theme.ink ? 18 : Theme.meadow ? 16 : 10).padding(.top, Theme.ink ? 8 : Theme.meadow ? 10 : 6).padding(.bottom, Theme.ink ? 20 : Theme.meadow ? 10 : 6)
        .background {
            if Theme.ink {
                // Ink: the question in a speech bubble, its tail down into
                // the agent that asked.
                InkBubble().padding(.horizontal, 6).padding(.top, 4)
            } else if Theme.meadow {
                // Meadow: a note pinned along the top of the card.
                Color.clear.meadowNote().padding(.horizontal, 6).padding(.vertical, 4)
            } else {
                Theme.warn.opacity(0.10)
            }
        }
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.ink || Theme.meadow ? .clear : Theme.warn.opacity(0.4)).frame(height: 1) }
    }
}

// MARK: - status bar

struct StatusBar: View {
    @ObservedObject var store: Store
    @State private var showLimits = false
    /// The machine whose usage window is open.
    @State private var usageWindowOf: String?
    @State private var showMonitor = false
    @State private var monitorHover = false

    static let treeKeys = [("⏎", "open"), ("t", "task"), ("c", "agent"), ("n", "terminal"), ("⌘D", "split")]
    static let paneKeys = [("⌘D", "split"), ("⌥Space", "layer"), ("⌥⌘L", "float"), ("⌘F", "find"), ("⌘K", "go to"), ("⌘.", "next waiting")]
    /// While a floating pane's title bar is dragged: with ⌘, where it docks.
    static let dockKeys = [("drop", "dock here"), ("esc", "keep floating")]
    static let moveKeys = [("⌘", "show where to dock"), ("esc", "put it back")]

    var body: some View {
        HStack(spacing: 16) {
            // Where the keyboard is, as the TUI's chip says: a pane, or the
            // window around it.
            let inPane = store.layout.focused != nil && store.terminalHasKeyboard
            // The mode as a small chip, as the TUI's: the accent's for the
            // tree, green for a pane.
            let armed = store.prefixKeys.armed
            // Copy mode (⌘⇧C) has the keyboard while it is on.
            let copying = store.copyMode != nil && store.copyMode?.pane == store.layout.focused
            let mode = armed ? Theme.warn : copying ? Theme.accent : inPane ? Theme.ok : Theme.accent
            Text(armed ? "PREFIX" : copying ? "COPY" : inPane ? "PANE" : "TREE").font(.ui(size: 10.5, weight: .bold)).tracking(0.6)
                .foregroundStyle(mode)
                .padding(.horizontal, 6).padding(.vertical, 1.5)
                .background(RoundedRectangle(cornerRadius: 4).fill(mode.opacity(0.16)))
            if !store.connected { Text("○ not connected").foregroundStyle(Theme.err) }
            // The keys for where the keyboard is: each a keycap, then what
            // it does, muted.
            // What was just done, or why not, in place of the keys while
            // it is said; a click puts the keys back.
            if armed {
                // The TUI's PREFIX row: the keys that follow, read from the
                // table so a rebound or unbound one shows as it is.
                HStack(spacing: 12) {
                    ForEach(prefixRow(store.prefixKeys.table), id: \.0) { key, what in
                        HStack(spacing: 5) {
                            Keycap(key)
                            Text(what).foregroundStyle(Theme.muted)
                        }
                        .fixedSize()
                    }
                }
            } else if let d = store.floatDrag, !d.cancelled {
                // A floating pane dragged: what a drop does, ahead of
                // anything else said.
                HStack(spacing: 12) {
                    ForEach(d.docking ? Self.dockKeys : Self.moveKeys, id: \.0) { key, what in
                        HStack(spacing: 5) {
                            Keycap(key)
                            Text(what).foregroundStyle(Theme.muted)
                        }
                        .fixedSize()
                    }
                }
            } else if copying {
                HStack(spacing: 12) {
                    ForEach(copyModeKeys, id: \.0) { key, what in
                        HStack(spacing: 5) {
                            Keycap(key)
                            Text(what).foregroundStyle(Theme.muted)
                        }
                        .fixedSize()
                    }
                }
                .lineLimit(1)
            } else if let f = store.flash {
                Text(f.text).foregroundStyle(f.tone == .err ? Theme.err : f.tone == .ok ? Theme.ok : Theme.text2)
                    .lineLimit(1).truncationMode(.tail)
                    .onTapGesture { store.dismissFlash() }
                    .help(f.text)
            } else if store.jobs.isEmpty {
                // A job has the keys' place: its words can be long.
                HStack(spacing: 12) {
                    ForEach(inPane ? Self.paneKeys : Self.treeKeys, id: \.0) { key, what in
                        HStack(spacing: 5) {
                            Keycap(key)
                            Text(what).foregroundStyle(Theme.muted)
                        }
                        .fixedSize()
                    }
                }
                .lineLimit(1)
            }
            if let j = jobSummary(store.jobs.map(\.what)) {
                HStack(spacing: 6) {
                    ProgressView().controlSize(.mini)
                    Text(j).foregroundStyle(Theme.text2).lineLimit(1).truncationMode(.middle)
                }
                .help(j)
            }
            Spacer()
            // The plan the agents run on, as the TUI's status bar shows it;
            // a click lists every window, as the TUI's limits view does.
            let usageOn = store.machineInView
            if !chipMarks(store.accountsWithUsage(on: usageOn)).isEmpty {
                // One chip for every account: a mark each, and the account
                // in view's windows; a click opens a tab per account
                // (UsagePanel.swift), which maximizes into a window.
                Button { showLimits.toggle() } label: { AccountUsageChip(store: store, machine: usageOn).contentShape(Rectangle()) }
                    .buttonStyle(.plain).focusEffectDisabled()
                    .help("Click for each account's usage")
                    .barPopover(isPresented: $showLimits) {
                        UsagePanel(store: store, machine: usageOn) { showLimits = false; usageWindowOf = usageOn }
                    }
            } else if store.connected {
                // No plan reported yet: what was used is still a click away.
                Button { showLimits.toggle() } label: { Text("Usage").foregroundStyle(Theme.muted) }
                    .buttonStyle(.plain).help("Tokens used in the last day, week and month, by model")
                    .barPopover(isPresented: $showLimits) { LimitsPopover(store: store, machine: usageOn) }
                    .onChange(of: showLimits) { if $0 { store.refreshLimits(on: usageOn); store.refreshUsageHistory() } }
            }
            // ✦ Ask, report a problem and pair a phone, as the TUI's bar has.
            StatusExtras(store: store)
            if let k = store.layout.focused, let t = store.terminals[k], !t.raw {
                // Only the exception is said: a pane repainted from conch's
                // screen rather than drawn by Ghostty from the program.
                Text("repainted").foregroundStyle(Theme.muted).lineLimit(1).fixedSize()
                    .help("This pane is conch's screen repainted into the terminal — its machine's conch predates pane.raw.v1, or the app was built without Ghostty — so its history and search are conch's")
            }
            // Settings, as the TUI's bar ends: conch's settings page.
            Button { store.openSettings() } label: {
                Text("⚙ Settings").font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.selectedText)
                    .padding(.horizontal, 7).padding(.vertical, 1)
                    .background(RoundedRectangle(cornerRadius: Theme.corner(4, meadow: 9)).fill(Theme.accentDeep))
                    .overlay(Rectangle().strokeBorder(Theme.ink ? Theme.inkLine : .clear, lineWidth: 1.5))
            }
            .buttonStyle(.plain).help("conch's settings (⌘,); an open TUI takes in what you save")
            // A newer Conch.app, or one just installed (AppUpdater.swift).
            AppUpdateBarItem(updater: store.updater, store: store)
            // The version is where updates are said: in the warn colour, with
            // how many machines are behind, when any are — a click lists them
            // and does the ones picked.
            if let say = versionLabel(store.serverVersion, updates: store.updates.count) {
                if store.updates.isEmpty {
                    Text(say).foregroundStyle(Theme.muted)
                        .help("conch \(store.serverVersion) · panes drawn with \(PaneTerminal.engine)")
                } else {
                    Button { store.updatesOpen = true } label: {
                        HStack(spacing: 4) {
                            Image(systemName: "arrow.up.circle.fill").font(.ui(size: 11))
                            Text(say)
                        }
                        .font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.onWarn)
                        .padding(.horizontal, 7).padding(.vertical, 1)
                        .background(Capsule().fill(Theme.warn))
                    }
                    .buttonStyle(.plain)
                    .help("conch on " + store.updates.map(\.label).joined(separator: ", ") + " is behind this app's — click to bring it up to date")
                }
            }
            // What conch uses on this computer, in the corner as in the TUI.
            Button { showMonitor.toggle() } label: {
                MonitorIcon(color: showMonitor ? Theme.accent : Theme.muted)
                    .frame(width: 22, height: 18)
                    .background(RoundedRectangle(cornerRadius: 4).fill(showMonitor || monitorHover ? Theme.raise : .clear))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain).help("Memory and CPU conch uses on this computer")
            .onHover { monitorHover = $0 }
            .barPopover(isPresented: $showMonitor) { MonitorPopover(store: store, close: { showMonitor = false }) }
            .onChange(of: showMonitor) { if $0 { store.startMonitor() } else { store.stopMonitor() } }
        }
        // On the bar, not the chip: the chip goes when the machine in view
        // has no plan, and would take the window with it.
        .sheet(isPresented: Binding(get: { usageWindowOf != nil }, set: { if !$0 { usageWindowOf = nil } })) {
            UsageWindow(store: store, machine: usageWindowOf ?? "local")
        }
        .font(.ui(size: 12, weight: Theme.ink ? .semibold : .regular))
        .padding(.horizontal, 12).frame(height: Theme.ink ? 28 : 26)
        .background { ZStack { Frost(color: Theme.side); if Theme.ink { Screentone() } } }
        .overlay(alignment: .top) {
            if Theme.meadow {
                // A strip of grass the bar sits under.
                GrassEdge().fill(LinearGradient(colors: [Theme.grass, Theme.grassDeep], startPoint: .top, endPoint: .bottom))
                    .frame(height: 7).offset(y: -4)
            } else {
                Rectangle().fill(Theme.ink ? Theme.inkLine : Theme.line).frame(height: Theme.ink ? AppStyle.ink.border : 1)
            }
        }
    }
}

/// Every window of every agent's plan, with when it resets: the TUI's
/// limits view.
struct LimitsPopover: View {
    @ObservedObject var store: Store
    let machine: String

    var body: some View {
        let limits = store.plans.on(machine)
        VStack(alignment: .leading, spacing: 12) {
            Text("Plan limits · \(store.usageName(machine))").font(.ui(size: 13, weight: .semibold))
            if limits.isEmpty {
                Text(store.usageGap(on: machine, needs: agentLimitsCapability) ?? "No agent has reported its plan yet.")
                    .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            ForEach(limits, id: \.usageKey) { l in
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Mark(agent: l.agent)
                        Text(l.agent.prefix(1).uppercased() + l.agent.dropFirst()).font(.ui(size: 12.5, weight: .semibold))
                        Spacer()
                        if let at = l.at, at.timeIntervalSince1970 > 0 {
                            TimelineView(.periodic(from: .now, by: 30)) { ctx in
                                Text("reported \(elapsed(at, ctx.date)) ago").font(.ui(size: 11)).foregroundStyle(.secondary)
                            }
                        }
                    }
                    ForEach(l.allWindows, id: \.key) { w in
                        TimelineView(.periodic(from: .now, by: 30)) { ctx in
                            let live = windowLive(w.resetsAt, now: ctx.date)
                            HStack(spacing: 8) {
                                Text(PlanLimits.label(w.key)).frame(width: 110, alignment: .leading)
                                Meter(fraction: live ? w.usedPct / 100 : 0)
                                Text(live ? "\(Int(w.usedPct.rounded()))%" : "—").frame(width: 38, alignment: .trailing).monospacedDigit()
                                if let r = w.resetsAt {
                                    Text(live ? "resets in \(elapsed(ctx.date, r))" : "reset").foregroundStyle(.secondary)
                                }
                            }
                        }
                        .font(.ui(size: 12))
                    }
                }
            }
            Text("What the agents last reported.").font(.ui(size: 11)).foregroundStyle(.secondary)
            Divider()
            UsageDetails(store: store)
        }
        .padding(14).frame(width: 460)
    }
}

/// Tokens the agents used in the last day, week or month, and by which
/// model (usage.history.v1), read by each machine's conch from the
/// conversations the agents saved.
struct UsageDetails: View {
    @ObservedObject var store: Store
    @State private var hours = 24

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("Tokens used").font(.ui(size: 13, weight: .semibold))
                if store.usageLoading { ProgressView().controlSize(.mini) }
                Spacer()
                Picker("", selection: $hours) {
                    ForEach(usagePeriods, id: \.self) { Text(usagePeriodLabel($0)).tag($0) }
                }
                .pickerStyle(.segmented).labelsHidden().frame(width: 230)
            }
            let many = store.usageHistory.count > 1
            ForEach(store.usageHistory, id: \.machine) { entry in
                if many {
                    Text(store.label(entry.machine)).font(.ui(size: 11, weight: .semibold)).foregroundStyle(.secondary)
                }
                if entry.history.agents.isEmpty {
                    Text("No agent saved a conversation in the last 30 days.").font(.ui(size: 12)).foregroundStyle(.secondary)
                }
                ForEach(entry.history.agents, id: \.agent) { a in
                    if let p = a.period(hours) { AgentUsageRows(agent: a.agent, period: p) }
                }
            }
            if store.usageHistory.isEmpty && !store.usageLoading && store.usageTooOld.isEmpty {
                Text("Nothing to show yet.").font(.ui(size: 12)).foregroundStyle(.secondary)
            }
            if !store.usageTooOld.isEmpty {
                Text("conch on \(store.usageTooOld.map(store.label).joined(separator: ", ")) is too old to say what was used: reload its server.")
                    .font(.ui(size: 11)).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            Text("Read from the conversations the agents saved, so it counts sessions outside conch too. Cache reads are input the model read back from its prompt cache.")
                .font(.ui(size: 11)).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        }
    }
}

/// One agent's period: its total, then each model's share.
struct AgentUsageRows: View {
    @Environment(\.conchTheme) private var look
    let agent: String
    let period: UsagePeriod

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Mark(agent: agent)
                Text(agent.prefix(1).uppercased() + agent.dropFirst()).font(.ui(size: 12.5, weight: .semibold))
                Spacer()
                Text("\(humanCount(period.tokens.total)) tokens · \(period.tokens.messages) response\(period.tokens.messages == 1 ? "" : "s")")
                    .font(.ui(size: 11.5)).foregroundStyle(.secondary).monospacedDigit()
            }
            Text(usageLine(period.tokens)).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2)
            if period.models.isEmpty {
                Text("Nothing in the last \(period.label).").font(.ui(size: 11.5)).foregroundStyle(.secondary)
            }
            ForEach(period.models, id: \.model) { m in
                HStack(spacing: 8) {
                    Text(m.model).font(.ui(size: 11.5, design: .monospaced)).lineLimit(1).truncationMode(.middle)
                        .frame(width: 170, alignment: .leading)
                    Meter(fraction: usageShare(m.tokens, of: period.tokens))
                    Text(humanCount(m.tokens.total)).font(.ui(size: 11.5)).monospacedDigit().frame(width: 52, alignment: .trailing)
                }
                .help("\(m.model): \(usageLine(m.tokens)) · \(m.tokens.messages) responses")
            }
        }
    }
}

/// The TUI's monitor icon, ▁▃▆, drawn as three bars rising from one
/// baseline rather than as characters a font sets at uneven heights.
struct MonitorIcon: View {
    let color: Color

    var body: some View {
        HStack(alignment: .bottom, spacing: 1.5) {
            ForEach([3.0, 6.5, 10.5], id: \.self) { h in
                RoundedRectangle(cornerRadius: 0.8).fill(color).frame(width: 3, height: h)
            }
        }
    }
}

/// The memory and CPU conch uses on this computer, every two seconds
/// while open: the TUI's monitor box, line for line — this window, the
/// server, the panes with each one's tree under them, the total.
struct MonitorPopover: View {
    @ObservedObject var store: Store
    var close: () -> Void = {}

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 8) {
                Text("monitor").font(.ui(size: 11, weight: .semibold)).foregroundStyle(Theme.accent)
                Spacer()
                // The whole machine, every process and the history: the
                // System Monitor window.
                Button {
                    close()
                    store.openSystemMonitor()
                } label: {
                    LucideIcon("maximize-2", color: Theme.text2, size: 12)
                        .frame(width: 24, height: 24)
                        .background(RoundedRectangle(cornerRadius: 5).fill(Theme.raise))
                }
                .buttonStyle(.plain)
                .help("Open System Monitor (⌥⌘M)")
                .accessibilityLabel("Open System Monitor")
            }
            .padding(.bottom, 4)
            if let s = store.systemStats["local"], s.cpu != nil || s.memory != nil {
                systemStrip(s).padding(.bottom, 6)
            }
            if let r = store.resources {
                line(name: "", mem: "memory", cpu: Text("    cpu").foregroundStyle(Theme.muted), bold: false, header: true)
                ForEach(Array(r.rows.enumerated()), id: \.offset) { _, row in
                    line(name: (row.indent ? "  " : "") + row.name, mem: formatMemory(row.rssKiB), cpu: cpu(row.cpuPct), bold: false,
                         muted: row.indent)
                }
                line(name: r.total.name, mem: formatMemory(r.total.rssKiB), cpu: cpu(r.total.cpuPct), bold: true)
            } else {
                Text("reading processes…").foregroundStyle(Theme.muted)
            }
            Text("this computer · every 2s · cpu 100% = one core").foregroundStyle(Theme.muted).padding(.top, 8)
        }
        .font(.ui(size: 12, design: .monospaced))
        .fixedSize() // as wide as its lines: the CPU bars are never cut
        .padding(12)
        .background(Theme.chrome)
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.accent.opacity(0.6)))
    }

    /// The whole computer, above what conch uses of it.
    func systemStrip(_ s: SystemStats) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            if let c = s.cpu {
                HStack(spacing: 8) {
                    Text("system cpu").foregroundStyle(Theme.muted).frame(width: 116, alignment: .leading)
                    stripBar(c.total / 100, Color(red: 0.30, green: 0.55, blue: 1.0))
                    Text(String(format: "%5.1f%%", c.total)).foregroundStyle(Theme.text)
                }
            }
            if let m = s.memory, m.total > 0 {
                HStack(spacing: 8) {
                    Text("system memory").foregroundStyle(Theme.muted).frame(width: 116, alignment: .leading)
                    stripBar(m.usedFraction, Color(red: 0.95, green: 0.64, blue: 0.23))
                    Text("\(formatBytes(m.used)) / \(formatBytes(m.total, whole: true))").foregroundStyle(Theme.text)
                }
            }
        }
    }

    /// A share as a bar in the System Monitor's colours: a machine busy is
    /// not a fault, so not the green-to-red of a plan's use.
    func stripBar(_ f: Double, _ color: Color) -> some View {
        ZStack(alignment: .leading) {
            Capsule().fill(Theme.line2)
            Capsule().fill(color).frame(width: 160 * min(max(f, 0), 1))
        }
        .frame(width: 160, height: 6)
    }

    func line(name: String, mem: String, cpu: Text, bold: Bool, muted: Bool = false, header: Bool = false) -> some View {
        HStack(spacing: 8) {
            Text(name).lineLimit(1).truncationMode(.tail).frame(width: 220, alignment: .leading)
                .foregroundStyle(header || muted ? Theme.muted : Theme.text).fontWeight(bold ? .bold : .regular)
            Text(mem).frame(width: 72, alignment: .trailing).foregroundStyle(header ? Theme.muted : Theme.accent)
            cpu.lineLimit(1).fixedSize()
        }
    }

    /// "  3.2% ██░░░░░░░░" in the TUI's colours; "…" before a second sample.
    func cpu(_ pct: Double?) -> Text {
        guard let pct else { return Text("      …").foregroundStyle(Theme.muted) + Text(" " + String(repeating: "░", count: 10)).foregroundStyle(Theme.muted) }
        let color: Color = cpuLevel(pct) == .hot ? Theme.err : cpuLevel(pct) == .busy ? Theme.warn : Theme.ok
        let n = cpuCells(pct)
        return Text(String(format: "%6.1f%%", pct)).foregroundStyle(color)
            + Text(" " + String(repeating: "█", count: n)).foregroundStyle(color)
            + Text(String(repeating: "░", count: 10 - n)).foregroundStyle(Theme.muted)
    }
}

/// One agent's plan in the status bar: its mark, then each window — 5h,
/// 7d — as a label, a short bar and the share used, the bar and figure
/// coloured by how near the limit it is. A capsule, so it reads as one
/// thing to click.
struct UsageChip: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let limits: PlanLimits

    var body: some View {
        let _ = look
        HStack(spacing: 8) {
            Mark(agent: limits.agent)
            if let a = limits.account, !a.isEmpty {
                Text(a).font(.ui(size: 11, weight: .semibold)).foregroundStyle(Theme.text)
            }
            if let w = limits.fiveHour {
                window("5h", w.usedPct)
            }
            if let w = limits.week {
                if limits.fiveHour != nil { Rectangle().fill(Theme.line).frame(width: 1, height: 10) }
                window("7d", w.usedPct)
            }
        }
        .padding(.horizontal, 8).padding(.vertical, 2)
        .background(Capsule().fill(Theme.raise.opacity(0.7)))
    }

    @ViewBuilder func window(_ name: String, _ pct: Double?) -> some View {
        let p = pct ?? 0
        HStack(spacing: 5) {
            Text(name).foregroundStyle(Theme.muted)
            Meter(fraction: p / 100, width: 36, track: Theme.line2)
            Text("\(Int(p.rounded()))%").monospacedDigit().foregroundStyle(usageColor(p))
        }
    }
}

/// How near its limit a window is: fine, getting there from 80%, at it.
@MainActor func usageColor(_ pct: Double) -> Color { pct >= 100 ? Theme.err : pct >= 80 ? Theme.warn : Theme.text2 }

/// An agent's windows and when each resets, for the chip's tooltip.
@MainActor func usageHelp(_ l: PlanLimits, now: Date) -> String {
    var name = l.agent.prefix(1).uppercased() + l.agent.dropFirst()
    if let a = l.account, !a.isEmpty { name += " (\(a))" }
    let parts = l.allWindows.map { w -> String in
        var s = planWindowText(w, now: now)
        if let r = w.resetsAt, r > now { s += ", resets in \(elapsed(now, r))" }
        return s
    }
    return "\(name): " + parts.joined(separator: " · ")
}

/// A plan's use, as a bar: green, amber from 80%, red past it.
struct Meter: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let fraction: Double
    var width: CGFloat = 60
    /// The empty part's colour: the raised one, or a line's on a raised
    /// background, where the raised one would vanish.
    var track: Color = Theme.raise

    var body: some View {
        let _ = look
        ZStack(alignment: .leading) {
            Capsule().fill(track)
            Capsule().fill(fraction >= 1 ? Theme.err : fraction >= 0.8 ? Theme.warn : Theme.ok)
                .frame(width: width * min(max(fraction, 0), 1))
        }
        .frame(width: width, height: 6)
    }
}

/// "41s", "6m", "2h 5m": how long ago a time was.
func elapsed(_ since: Date, _ now: Date) -> String {
    let s = max(Int(now.timeIntervalSince(since)), 0)
    if s < 60 { return "\(s)s" }
    if s < 3600 { return "\(s / 60)m" }
    if s < 86400 { return "\(s / 3600)h \(s % 3600 / 60)m" }
    return "\(s / 86400)d \(s % 86400 / 3600)h"
}

// MARK: - palette

struct Palette: View {
    @ObservedObject var store: Store
    @State private var query = ""
    @State private var sel = 0
    @FocusState private var focused: Bool
    /// The live preview of the pane the selection is on (Preview.swift).
    @State private var preview: PanePreview?
    @State private var previewing: String?

    /// The pane the selection is on, if it is one.
    var selectedPane: String? {
        let list = items
        guard list.indices.contains(sel), case .pane(let k) = list[sel].action, isPaneKey(k) else { return nil }
        return k
    }

    static let previewSize = CGSize(width: 480, height: 330)

    /// A new preview when the selection moves to another pane, the old one
    /// ended: one more connection to the server at a time, never a pile.
    func follow(_ k: String?) {
        guard k != previewing else { return }
        preview?.stop()
        preview = nil
        previewing = k
        guard let k else { return }
        let size = Self.previewSize
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.12) {
            // Moved on again meanwhile: not this one.
            guard previewing == k, preview == nil else { return }
            preview = PanePreview(pane: k, store: store, width: size.width - 20, height: size.height - 20)
        }
    }

    /// Agents, panes and places, then the files found, then the commands —
    /// the mock's order.
    var items: [PaletteItem] {
        let found = filterPalette(store.paletteItems, query: query)
        let isCommand = { (it: PaletteItem) -> Bool in if case .command = it.action { return true }; return false }
        return found.filter { !isCommand($0) } + (query.isEmpty ? [] : store.fileHits) + found.filter(isCommand)
    }

    var body: some View {
        ZStack(alignment: .top) {
            Color.black.opacity(0.35).ignoresSafeArea().onTapGesture { store.paletteOpen = false }
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Image(systemName: "magnifyingglass").foregroundStyle(Theme.accent)
                    TextField("Agents, branches, files, projects, commands", text: $query)
                        .textFieldStyle(.plain).font(.ui(size: 16)).focused($focused)
                        .onSubmit(run)
                        .onChange(of: query) { q in
                            sel = 0
                            store.searchFiles(q)
                        }
                    Text(query.isEmpty ? "" : "\(items.count) results").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                }
                .padding(.horizontal, 16).padding(.vertical, 14)
                Rectangle().fill(Theme.line).frame(height: 1)
                HStack(alignment: .top, spacing: 0) {
                    ScrollViewReader { proxy in
                        ScrollView {
                            VStack(spacing: 0) {
                                ForEach(Array(items.prefix(60).enumerated()), id: \.offset) { i, it in
                                    PaletteRow(item: it, selected: i == sel).id(i)
                                        .onTapGesture { sel = i; run() }
                                }
                                if items.isEmpty {
                                    Text("Nothing matches “\(query)”").foregroundStyle(Theme.muted).padding(16)
                                }
                            }
                        }
                        .frame(maxHeight: selectedPane == nil ? 380 : Self.previewSize.height + 72)
                        .onChange(of: sel) { proxy.scrollTo($0) }
                    }
                    .frame(width: selectedPane == nil ? 620 : 420, height: selectedPane == nil ? nil : Self.previewSize.height + 72)
                    if let k = selectedPane {
                        Rectangle().fill(Theme.line).frame(width: 1, height: Self.previewSize.height + 72)
                        PalettePreview(store: store, pane: k, preview: preview?.pane == k ? preview : nil)
                            .frame(width: Self.previewSize.width, height: Self.previewSize.height + 72)
                    }
                }
                Rectangle().fill(Theme.line).frame(height: 1)
                HStack(spacing: 14) {
                    Text("↑↓ move"); Text("⏎ open")
                    if selectedPane != nil { Text("⇥ type into the preview") }
                    Text("esc close")
                    Spacer()
                    if store.filesUnsearchable {
                        Text("files: conch's server predates searching them — reload it").help("In the TUI: m on the machine → Reload server")
                    }
                }
                .font(.ui(size: 11.5)).foregroundStyle(Theme.muted).padding(.horizontal, 16).padding(.vertical, 8)
            }
            .frame(width: selectedPane == nil ? 620 : 420 + 1 + Self.previewSize.width)
            .background(RoundedRectangle(cornerRadius: 12).fill(Theme.chrome))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line2))
            .shadow(color: .black.opacity(0.6), radius: 30, y: 20)
            .padding(.top, 60)
        }
        .onAppear {
            focused = true
            store.searchFiles("")
            follow(selectedPane)
        }
        .onChange(of: selectedPane) { follow($0) }
        .onDisappear {
            preview?.stop()
            preview = nil
        }
        .onExitCommand { store.paletteOpen = false }
        .background(KeyCatcher(up: { sel = max(sel - 1, 0) }, down: { sel = min(sel + 1, max(items.count - 1, 0)) },
                               tab: { if let p = preview { p.type(); return true }; return false }))
    }

    func run() {
        let list = items
        guard list.indices.contains(sel) else { return }
        store.run(list[sel].action)
    }
}

struct PaletteRow: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let item: PaletteItem
    let selected: Bool

    var body: some View {
        let _ = look
        HStack(spacing: 10) {
            if item.waiting { Text("⚑").foregroundStyle(Theme.warn) }
            Text(item.title).font(.ui(size: 13.5)).foregroundStyle(Theme.text).lineLimit(1)
            if !item.detail.isEmpty { Text(item.detail).font(.ui(size: 12)).foregroundStyle(Theme.text2).lineLimit(1) }
            Spacer()
            Text(item.kind).font(.ui(size: 12)).foregroundStyle(Theme.muted)
        }
        .padding(.horizontal, 16).padding(.vertical, 7)
        .background(selected ? Theme.accentDeep.opacity(0.7) : .clear)
        .contentShape(Rectangle())
    }
}

/// Arrow keys for the palette while its text field has the keyboard.
struct KeyCatcher: NSViewRepresentable {
    let up: () -> Void
    let down: () -> Void
    /// ⇥, taken when it says so (the palette's preview).
    var tab: () -> Bool = { false }

    final class Coordinator {
        var monitor: Any?
    }

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeNSView(context: Context) -> NSView {
        context.coordinator.monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { e in
            // Only while the search field types (its field editor): once ⇥
            // has given the preview the keyboard, its arrows are the pane's.
            guard e.window?.firstResponder is NSTextView else { return e }
            switch e.keyCode {
            case 126: up(); return nil
            case 125: down(); return nil
            case 48 where e.modifierFlags.intersection([.shift, .command, .option, .control]).isEmpty: return tab() ? nil : e
            default: return e
            }
        }
        return NSView()
    }

    func updateNSView(_ nsView: NSView, context: Context) {}

    static func dismantleNSView(_ nsView: NSView, coordinator: Coordinator) {
        if let m = coordinator.monitor { NSEvent.removeMonitor(m) }
    }
}

// MARK: - the Ink style's frames

/// A pane's frame: the accent's hairline round a card, or on an Ink page a
/// square inked panel, the focused one with its spot-colour shadow.
struct CardFrame: ViewModifier {
    /// Read so this is drawn again when the theme changes: a modifier
    /// whose own properties are unchanged is otherwise not.
    @Environment(\.conchTheme) private var look
    let focused: Bool
    func body(content: Content) -> some View {
        let _ = look
        if Theme.ink {
            content.inkPanel(focused: focused)
        } else if Theme.meadow {
            content.meadowCard(focused: focused)
        } else if Theme.cel {
            // A cel: outlined, its hard shadow in the accent when focused.
            let shape = RoundedRectangle(cornerRadius: AppStyle.cel.corner)
            content
                .overlay(shape.strokeBorder(Theme.celLine, lineWidth: AppStyle.cel.border))
                .background(shape.fill(focused ? Theme.accentDeep : Theme.celLine).offset(x: 5, y: 5))
        } else {
            content
                .overlay(RoundedRectangle(cornerRadius: 9).stroke(focused ? Theme.accent : Theme.line, lineWidth: 1))
                .shadow(color: focused ? Theme.accent.opacity(0.25) : .clear, radius: 0.5)
        }
    }
}

/// An answer button: amber for the one the agent's cursor is on, or on an
/// Ink page a square inked box, that one solid ink.
struct AnswerLook: ViewModifier {
    /// Read so this is drawn again when the theme changes: a modifier
    /// whose own properties are unchanged is otherwise not.
    @Environment(\.conchTheme) private var look
    let on: Bool
    /// The tree's buttons have an edge; the strip's, on its amber wash, none.
    var edged = true
    func body(content: Content) -> some View {
        let _ = look
        if Theme.ink {
            content.inkBox(fill: on ? Theme.inkLine : Theme.window)
        } else if Theme.meadow {
            content.background(Capsule().fill(on ? Theme.warn : Theme.raise))
        } else if Theme.cel {
            content.celBox(7, fill: on ? Theme.warn : Theme.window, shadow: on ? 2 : 0)
        } else {
            content
                .background(RoundedRectangle(cornerRadius: 6).fill(on ? Theme.warn : Theme.raise))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(edged ? (on ? Theme.warn : Theme.line2) : .clear))
        }
    }
}

/// An agent's state as Ink letters it; nil for one with nothing to say.
@MainActor func inkState(_ a: AgentStatus) -> String? {
    switch a.state {
    case .working: return "working"
    case .blocked: return "waiting!"
    case .done: return "done"
    default: return nil
    }
}

/// What can be brought up to date, each with a box, ticked to begin with:
/// this computer's server reloaded, other machines given this build.
struct UpdatesSheet: View {
    @ObservedObject var store: Store
    @State private var picked: Set<String> = []
    @State private var seeded = false

    var body: some View {
        let list = store.updates
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 10) {
                Image(systemName: "arrow.up.circle.fill").font(.ui(size: 22)).foregroundStyle(Theme.warn)
                VStack(alignment: .leading, spacing: 2) {
                    Text("Bring conch up to date").font(.ui(size: 15, weight: .semibold))
                    Text("These machines run an older conch than this app's, so some features are missing there.")
                        .font(.ui(size: 12)).foregroundStyle(.secondary)
                }
            }
            if list.isEmpty {
                Text("Everything is up to date.").font(.ui(size: 13)).foregroundStyle(.secondary)
            }
            ForEach(list) { u in
                HStack(alignment: .top, spacing: 10) {
                    Toggle("", isOn: Binding(get: { picked.contains(u.machine) },
                                             set: { if $0 { picked.insert(u.machine) } else { picked.remove(u.machine) } }))
                        .toggleStyle(.checkbox).labelsHidden()
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            LucideIcon(name: u.machine == "local" ? .laptop : .server, color: Theme.muted, size: 12)
                            Text(u.label).font(.ui(size: 13, weight: .semibold))
                        }
                        Text(u.doing).font(.ui(size: 12))
                        Text("Lacks " + u.lacks).font(.ui(size: 11.5)).foregroundStyle(.secondary)
                            .lineLimit(2).help(u.missing.joined(separator: ", "))
                    }
                }
                .padding(10)
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise.opacity(0.6)))
            }
            Text("A remote machine is given this build, built from conch's source on this Mac; this Mac's server is reloaded onto the conch it runs from. Panes keep running either way.")
                .font(.ui(size: 11.5)).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            HStack {
                Spacer()
                Button("Not Now") { store.updatesOpen = false }.keyboardShortcut(.cancelAction)
                Button(picked.isEmpty ? "Upgrade" : "Upgrade \(picked.count)") {
                    store.applyUpdates(picked)
                    store.updatesOpen = false
                }
                .keyboardShortcut(.defaultAction).disabled(picked.isEmpty)
            }
        }
        .padding(20).frame(width: 480)
        .onAppear {
            if !seeded { picked = Set(list.map(\.machine)); seeded = true }
        }
    }
}

/// A split's own menu, on its header (a terminal's right-click is the
/// program's): what a new split beside it holds — a terminal, a browser,
/// an agent (#323) — and taking it out to a tab of its own.
struct SplitMenu: View {
    @ObservedObject var store: Store
    let pane: String

    var body: some View {
        ForEach(splitCommands, id: \.id) { c in
            Button(c.title) {
                store.focus(pane)
                store.command(c.id)
            }
        }
        if let t = store.layout.tab(showing: pane), store.layout.tabs[t].bench == nil, store.layout.tabs[t].root.panes.count > 1 {
            Divider()
            Button("Move to Its Own Tab") { store.detachSplit(pane) }
            Button("Close Split") {
                store.focus(pane)
                store.closeSplit()
            }
        }
    }
}

/// A tab dragged onto a split's header goes beside it, on the side it was
/// dropped: the left half ahead of it, the right after. Only the header
/// takes the drop: a terminal and a page take what is dragged onto them
/// as text of their own.
struct TabDrop: ViewModifier {
    @ObservedObject var store: Store
    let pane: String
    @State private var width: CGFloat = 0
    @State private var over = false

    func body(content: Content) -> some View {
        content
            .background(GeometryReader { g in Color.clear.onAppear { width = g.size.width }.onChange(of: g.size.width) { _, w in width = w } })
            .overlay { if over { RoundedRectangle(cornerRadius: 4).stroke(Theme.accent, lineWidth: 2) } }
            .onDrop(of: [.text], isTargeted: $over) { items, at in
                guard let item = items.first else { return false }
                let before = width > 0 && at.x < width / 2
                _ = item.loadObject(ofClass: NSString.self) { obj, _ in
                    guard let id = obj as? String else { return }
                    DispatchQueue.main.async {
                        if let from = store.layout.tabs.firstIndex(where: { $0.id.uuidString == id }) {
                            store.moveTab(from, beside: pane, .horizontal, before: before)
                        }
                    }
                }
                return true
            }
    }
}
