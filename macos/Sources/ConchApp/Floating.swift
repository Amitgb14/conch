import AppKit
import ConchKit
import SwiftUI

// Floating panes (ConchKit/Floating.swift): any pane taken out of its split
// to float over the splits in a window of its own inside the window — a
// title bar to drag, edges to resize, buttons to dock it as a split, make
// it a tab or hide it — several at once, with a taskbar of them at the
// bottom left. The scratch layer (Scratch.swift) is one of them. Dragging
// one with ⌘ held shows where it can be docked; dropping it there docks it,
// and esc leaves it floating where it was.

/// A floating pane being dragged by its title bar.
struct FloatDrag: Equatable {
    var pane: String
    /// Where the pointer is, in the pane area.
    var point: CGPoint
    /// ⌘ held: the drop zones are shown, and a drop docks it.
    var docking = false
    /// esc pressed: it goes back where it was, still floating.
    var cancelled = false
}

extension Store {
    /// ⌥⌘L, the taskbar's +: the focused pane floats, taken out of its
    /// split.
    func floatPane() {
        if let f = layout.floatFocus {
            say("\(pane(f)?.displayName ?? "This pane") is floating already", .info)
            return
        }
        guard let k = layout.current?.focused else { NSSound.beep(); return }
        guard isPaneKey(k) else {
            say("Only a terminal or an agent floats", .info)
            return
        }
        guard layout.current?.bench == nil else {
            say("A workbench's parts stay in it: open the pane in a tab of its own to float it", .info)
            return
        }
        floatHere(k)
        focusTerminal()
    }

    /// Floats pane k in this window, where a new one goes, taking it from
    /// another window that showed it: a pane is in one place.
    func floatHere(_ k: String) {
        AppWindows.shared.holder(of: k, except: self)?.release(k)
        let frame = layout.isFloating(k) || floatArea.width < 1 ? nil : defaultFloatFrame(index: layout.floats.count, area: floatArea)
        layout.float(k, frame: frame)
    }

    /// ⌥⌘↩, the title bar's first button: a floating pane docked as a
    /// split beside the focused one (or the one it was dropped on).
    func dockFloat(_ k: String? = nil, beside: String? = nil, before: Bool = false) {
        guard let k = k ?? layout.frontFloat else { NSSound.beep(); return }
        layout.dock(k, beside: beside, before: before)
        focusTerminal()
    }

    /// ⌥⌘T, the title bar's second button: a floating pane made a tab.
    func floatToTab(_ k: String? = nil) {
        guard let k = k ?? layout.frontFloat else { NSSound.beep(); return }
        layout.floatToTab(k)
        focusTerminal()
    }

    /// The title bar's last button: put away, still running, its chip in
    /// the taskbar to bring it back.
    func hideFloat(_ k: String? = nil) {
        guard let k = k ?? layout.frontFloat else { NSSound.beep(); return }
        layout.hideFloat(k)
        focusTerminal()
    }

    /// A taskbar chip clicked: shown, brought forward or hidden.
    func toggleFloat(_ k: String) {
        layout.toggleFloat(k)
        focusTerminal()
    }

    /// A floating pane clicked: in front, with the keyboard.
    func focusFloat(_ k: String) {
        guard layout.floatFocus != k || layout.shownFloats.last?.pane != k else { return }
        layout.showFloat(k)
        focusTerminal()
    }

    /// Where a dragged floating pane may be docked, for the pointer at p:
    /// the splits of the tab on screen as they are drawn — a zoomed tab its
    /// one split, a workbench none, since it draws its own arrangement.
    func dockZonesHere(at p: CGPoint) -> DockZones {
        var splits: [String: CGRect] = [:]
        if let t = layout.current, t.bench == nil {
            splits = t.zoomed ? [t.focused: CGRect(x: 0, y: 0, width: 1, height: 1)] : t.frames()
        }
        return dockZones(area: floatArea, splits: splits, focused: layout.current?.focused, at: p)
    }

    /// A drag of a floating pane's title bar begun: esc cancels it, and
    /// ⌘ pressed or let go while the mouse stays still shows or hides
    /// where it can dock.
    func beginFloatDrag(_ k: String, at p: CGPoint) {
        floatDrag = FloatDrag(pane: k, point: p, docking: NSEvent.modifierFlags.contains(.command))
        guard floatDragMonitor == nil else { return }
        floatDragMonitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .flagsChanged]) { [weak self] e in
            let esc = e.type == .keyDown && e.keyCode == 53
            let command = e.modifierFlags.contains(.command)
            let isKey = e.type == .keyDown
            let taken = MainActor.assumeIsolated { () -> Bool in
                guard let self, self.floatDrag != nil else { return false }
                if esc {
                    self.floatDrag?.cancelled = true
                    self.floatDrag?.docking = false
                    return true
                }
                if !isKey, self.floatDrag?.cancelled == false { self.floatDrag?.docking = command }
                return false
            }
            return taken ? nil : e
        }
    }

    /// The drag ended: dropped on a zone, docked there.
    func endFloatDrag() {
        floatDrag = nil
        if let m = floatDragMonitor { NSEvent.removeMonitor(m) }
        floatDragMonitor = nil
    }

    /// A dragged floating pane dropped at p.
    func dropFloat(_ k: String, at p: CGPoint) {
        switch dockZonesHere(at: p).target(at: p) {
        case .tab: floatToTab(k)
        case .beside(let s, let before): dockFloat(k, beside: s, before: before)
        case nil: break
        }
    }
}

/// The floating panes over the splits, the drop zones while one is dragged
/// to dock, and the taskbar.
struct FloatingLayer: View {
    @ObservedObject var store: Store

    var body: some View {
        GeometryReader { g in
            let area = g.size
            ZStack(alignment: .topLeading) {
                if let d = store.floatDrag, d.docking, !d.cancelled {
                    DropZones(zones: store.dockZonesHere(at: d.point), at: d.point)
                }
                ForEach(Array(store.layout.floats.enumerated()), id: \.element.pane) { i, f in
                    if !f.hidden {
                        FloatingCard(store: store, float: f, frame: placedFloatFrame(f, index: i, area: area), area: area,
                                     terminal: store.terminal(for: f.pane))
                            .zIndex(Double(i) + 1)
                    }
                }
                if !store.layout.floats.isEmpty {
                    FloatTaskbar(store: store)
                        .padding(.leading, 12).padding(.bottom, 10)
                        .frame(width: area.width, height: area.height, alignment: .bottomLeading)
                        .allowsHitTesting(true)
                        .zIndex(Double(store.layout.floats.count) + 2)
                }
            }
            .frame(width: area.width, height: area.height, alignment: .topLeading)
            .coordinateSpace(name: "floatArea")
            .onAppear { store.floatArea = area }
            .onChange(of: area) { store.floatArea = $0 }
        }
    }
}

/// A floating pane's mark: an agent's own, the scratch layer's layers, or
/// its program's icon.
struct FloatMark: View {
    @ObservedObject var store: Store
    let pane: String

    var body: some View {
        let p = store.pane(pane)
        if let a = p?.agent {
            Mark(agent: a.name)
        } else if store.isScratch(pane) {
            LucideIcon("layers", color: Theme.accent, size: 12)
        } else {
            LucideIcon(p?.iconName ?? "terminal", color: Theme.muted, size: 12)
        }
    }
}

/// One floating pane: a title bar with its mark, name and branch and its
/// buttons, its terminal, and edges that resize it.
struct FloatingCard: View {
    @ObservedObject var store: Store
    let float: FloatingPane
    /// Where it is drawn: placedFloatFrame's, in the pane area.
    let frame: CGRect
    let area: CGSize
    @ObservedObject var terminal: PaneTerminal
    /// Its frame while it is moved or resized, kept to the end of the drag.
    @State private var live: CGRect?
    @State private var start: CGRect?

    var body: some View {
        let k = float.pane
        let p = store.pane(k)
        let r = live ?? frame
        let focused = store.layout.floatFocus == k
        let drag = store.floatDrag?.pane == k ? store.floatDrag : nil
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                FloatMark(store: store, pane: k)
                Text(p?.displayName ?? k).font(.ui(size: 12, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                if let b = p?.branch, !b.isEmpty {
                    Text(b).font(.ui(size: 11, design: .monospaced)).foregroundStyle(Theme.text2).lineLimit(1)
                        .padding(.horizontal, 6).padding(.vertical, 1).background(RoundedRectangle(cornerRadius: 5).fill(Theme.raise))
                }
                // Copy mode (⇧⌘C) works on a floating pane as on a split.
                if let m = store.copyMode, m.pane == k {
                    CopyBadge()
                    Text(m.status).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
                }
                if let d = drag, d.docking {
                    Text("drop to dock · esc to cancel").font(.ui(size: 11)).foregroundStyle(Theme.muted).lineLimit(1)
                } else if p?.running == false {
                    Text("exited \(p?.exitCode ?? 0)").font(.ui(size: 11)).foregroundStyle(Theme.muted)
                }
                Spacer(minLength: 4)
                if let a = p?.agent { Pill.state(a.state) }
                HStack(spacing: 10) {
                    titleButton("panel-left", "Dock as a split ⌥⌘↩") { store.dockFloat(k) }
                    titleButton("app-window", "Make it a tab ⌥⌘T") { store.floatToTab(k) }
                    titleButton("chevron-down", "Hide — its chip in the taskbar brings it back") { store.hideFloat(k) }
                }
            }
            .padding(.horizontal, 10).frame(height: 30)
            .background(Theme.paneHeader)
            .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
            .contentShape(Rectangle())
            .gesture(moving(k))
            .contextMenu {
                Button("Dock as a Split") { store.dockFloat(k) }
                Button("Make It a Tab") { store.floatToTab(k) }
                Button("Hide") { store.hideFloat(k) }
            }
            TerminalHost(terminal: terminal, paneSize: p.flatMap { i in i.cols.flatMap { c in i.rows.map { CellSize(cols: c, rows: $0) } } })
                .overlay(alignment: .topTrailing) {
                    if store.find?.pane == k { FindBar(store: store, terminal: terminal).padding(8) }
                }
                .overlay {
                    if let m = store.copyMode, m.pane == k { CopyModeView(store: store, mode: m, terminal: terminal) }
                }
                .overlay(alignment: .top) {
                    if let t = store.copyToast, t.pane == k { CopyToast(text: t.text).padding(.top, 40) }
                }
                .onChange(of: focused) { _, now in
                    // As on a split: copy mode ends when focus moves on.
                    if !now, store.copyMode?.pane == k { store.closeCopyMode() }
                }
                .overlay(alignment: .bottomTrailing) {
                    if let size = terminal.letterbox { LetterboxNote(size: size) { terminal.take() }.padding(10) }
                }
        }
        .background(Theme.paneFill)
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(focused ? Theme.accent : Theme.line2, lineWidth: focused ? 1.5 : 1))
        .shadow(color: .black.opacity(0.45), radius: 24, y: 14)
        .overlay { edges(k, r) }
        .frame(width: r.width, height: r.height)
        .simultaneousGesture(TapGesture().onEnded { store.focusFloat(k) })
        // Placed rather than offset, so its terminal's own view is where
        // it is drawn.
        .position(x: r.midX, y: r.midY)
    }

    func titleButton(_ icon: String, _ help: String, _ act: @escaping () -> Void) -> some View {
        Button(action: act) { LucideIcon(icon, color: Theme.text2, size: 12).contentShape(Rectangle()) }
            .buttonStyle(.plain).help(help).accessibilityLabel(help)
    }

    /// The title bar dragged: moved, or with ⌘ held, docked where it is
    /// dropped.
    func moving(_ k: String) -> some Gesture {
        DragGesture(minimumDistance: 2, coordinateSpace: .named("floatArea"))
            .onChanged { v in
                if start == nil {
                    start = frame
                    store.focusFloat(k)
                    store.beginFloatDrag(k, at: v.location)
                }
                guard let s = start else { return }
                store.floatDrag?.point = v.location
                if store.floatDrag?.cancelled == true {
                    live = nil
                    return
                }
                live = clampFloatFrame(s.offsetBy(dx: v.translation.width, dy: v.translation.height), to: area)
            }
            .onEnded { v in
                let d = store.floatDrag
                let moved = live
                live = nil
                start = nil
                store.endFloatDrag()
                guard let d, !d.cancelled else { return }
                if d.docking {
                    store.dropFloat(k, at: v.location)
                } else if let moved {
                    store.layout.moveFloat(k, to: moved)
                }
            }
    }

    /// Strips along its edges and corners that resize it.
    func edges(_ k: String, _ r: CGRect) -> some View {
        let t: CGFloat = 5
        return ZStack {
            edge(k, [.left], cursor: .resizeLeftRight).frame(width: t).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            edge(k, [.right], cursor: .resizeLeftRight).frame(width: t).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .trailing)
            edge(k, [.top], cursor: .resizeUpDown).frame(height: t).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
            edge(k, [.bottom], cursor: .resizeUpDown).frame(height: t).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottom)
            edge(k, [.bottom, .right], cursor: .crosshair).frame(width: 12, height: 12).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing)
            edge(k, [.bottom, .left], cursor: .crosshair).frame(width: 12, height: 12).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomLeading)
        }
    }

    func edge(_ k: String, _ e: FloatEdges, cursor: NSCursor) -> some View {
        Color.clear.contentShape(Rectangle())
            .onHover { if $0 { cursor.push() } else { NSCursor.pop() } }
            .gesture(DragGesture(minimumDistance: 1, coordinateSpace: .named("floatArea"))
                .onChanged { v in
                    if start == nil {
                        start = frame
                        store.focusFloat(k)
                    }
                    guard let s = start else { return }
                    // Live, so its terminal is resized as a split's is while
                    // its edge is dragged; the server settles the size.
                    live = resizeFloatFrame(s, edges: e, by: v.translation, area: area)
                }
                .onEnded { _ in
                    if let r = live { store.layout.moveFloat(k, to: r) }
                    live = nil
                    start = nil
                })
    }
}

/// Where a dragged floating pane can go: the halves of the split under the
/// pointer, and its own tab in the middle — the one it would go to lit.
struct DropZones: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let zones: DockZones
    let at: CGPoint

    var body: some View {
        let _ = look
        let on = zones.target(at: at)
        ZStack(alignment: .topLeading) {
            // A half's name in its middle, as the mock has it, unless the
            // tab's zone — drawn over the halves, hiding what it covers —
            // is there: then high in it.
            if let l = zones.left, let s = zones.split { zone(l, "Left half", on == .beside(s, before: true), labelAt: clear(l) ? .center : .top) }
            if let r = zones.right, let s = zones.split { zone(r, "Right half", on == .beside(s, before: false), labelAt: clear(r) ? .center : .top) }
            zone(zones.tab, "As its own tab", on == .tab, solid: true)
        }
        .allowsHitTesting(false)
    }

    /// Whether a half's name, in its middle, is clear of the tab's zone.
    func clear(_ r: CGRect) -> Bool {
        !CGRect(x: r.midX - 50, y: r.midY - 10, width: 100, height: 20).intersects(zones.tab)
    }

    func zone(_ r: CGRect, _ label: String, _ lit: Bool, labelAt: Alignment = .center, solid: Bool = false) -> some View {
        RoundedRectangle(cornerRadius: 9)
            .fill(Theme.accent.opacity(lit ? 0.28 : 0.08))
            .background(RoundedRectangle(cornerRadius: 9).fill(solid ? Theme.window.opacity(0.92) : .clear))
            .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(Theme.accent.opacity(lit ? 1 : 0.6), style: StrokeStyle(lineWidth: lit ? 2 : 1.5, dash: lit ? [] : [6, 4])))
            .overlay(alignment: labelAt) {
                Text(label).font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(lit ? Theme.text : Theme.accent)
                    .padding(.top, labelAt == .top ? min(r.height * 0.18, 120) : 0)
            }
            .frame(width: max(r.width, 0), height: max(r.height, 0))
            .position(x: r.midX, y: r.midY)
    }
}

/// The taskbar: a chip for each floating pane — a hidden one dimmed and
/// saying so — and + to float the focused pane.
struct FloatTaskbar: View {
    @ObservedObject var store: Store

    var body: some View {
        HStack(spacing: 6) {
            Text("FLOATING").font(.ui(size: 10.5, weight: .semibold)).tracking(0.5).foregroundStyle(Theme.muted).padding(.horizontal, 4)
            ForEach(store.layout.floats, id: \.pane) { f in
                let on = store.layout.floatFocus == f.pane
                Button { store.toggleFloat(f.pane) } label: {
                    HStack(spacing: 6) {
                        FloatMark(store: store, pane: f.pane)
                        Text(store.pane(f.pane)?.displayName ?? f.pane).lineLimit(1)
                            .foregroundStyle(f.hidden ? Theme.muted : Theme.text)
                        if f.hidden { Text("hidden").font(.ui(size: 10.5)).foregroundStyle(Theme.muted) }
                    }
                    .font(.ui(size: 12))
                    .padding(.horizontal, 10).padding(.vertical, 3)
                    .background(RoundedRectangle(cornerRadius: 7).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: 7).stroke(on ? Theme.accent : Theme.line2))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help(f.hidden ? "Show it" : on ? "Hide it" : "Bring it to the front")
            }
            Button { store.floatPane() } label: {
                Text("+").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 8).padding(.vertical, 3)
                    .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(Theme.line2, style: StrokeStyle(lineWidth: 1, dash: [3, 2])))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain).help("Float the focused pane ⌥⌘L").accessibilityLabel("Float the focused pane")
        }
        .padding(.horizontal, 6).padding(.vertical, 5)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.side.opacity(0.94)))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
        .fixedSize()
    }
}
