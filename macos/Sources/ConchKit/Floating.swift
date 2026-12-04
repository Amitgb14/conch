import CoreGraphics
import Foundation

// Floating panes, after Rex's floating layers: any pane can be taken out of
// its split and shown over the splits in a window of its own inside the
// window, several at once. The scratch layer (⌥Space) is one of them. A
// pane is shown in exactly one place, so floating one takes it out of its
// tab, and docking it — as a split, or a tab of its own — takes it out of
// the float. What is decided here: the floating set and its order, where
// each one is (clamped to the room there is), which one has the keyboard,
// where a drop docks one, and what is saved of them with the layout.

/// A pane floating over the splits.
public struct FloatingPane: Equatable, Sendable {
    /// Its key, as a tab's leaf is named ("machine|id").
    public var pane: String
    /// Where it is in the pane area, in points from its top left; nil
    /// until it is moved or resized, where a new one goes (defaultFloatFrame).
    public var frame: CGRect?
    /// Put away: still floating, and still running, but not drawn.
    public var hidden = false

    public init(pane: String, frame: CGRect? = nil, hidden: Bool = false) {
        self.pane = pane
        self.frame = frame
        self.hidden = hidden
    }
}

extension Layout {
    /// Every pane the window shows: in its tabs, then floating.
    public var allPanes: [String] { tabs.flatMap(\.root.panes) + floats.map(\.pane) }

    /// Whether the window shows pane anywhere — a tab, or floating.
    public func shows(_ pane: String) -> Bool { tab(showing: pane) != nil || isFloating(pane) }

    public func isFloating(_ pane: String) -> Bool { floats.contains { $0.pane == pane } }

    /// The floating panes drawn, back to front.
    public var shownFloats: [FloatingPane] { floats.filter { !$0.hidden } }

    /// The floating pane commands act on (dock, make a tab, hide): the one
    /// with the keyboard, else the one in front.
    public var frontFloat: String? { floatFocus ?? shownFloats.last?.pane }

    /// Floats a pane, in front and with the keyboard, taking it out of the
    /// tab it was in — a tab left with nothing closes, as closing its last
    /// split does, while the pane goes on. One floating already is shown.
    /// A workbench's own parts stay where they are: it draws its own
    /// arrangement. false when nothing floated.
    @discardableResult
    public mutating func float(_ pane: String, frame: CGRect? = nil) -> Bool {
        if isFloating(pane) {
            showFloat(pane)
            if let frame, let i = floats.firstIndex(where: { $0.pane == pane }) { floats[i].frame = frame }
            return true
        }
        if let i = tab(showing: pane) {
            guard tabs[i].bench == nil else { return false }
            close(pane)
        }
        floats.append(FloatingPane(pane: pane, frame: frame))
        floatFocus = pane
        return true
    }

    /// A floating pane shown, brought to the front and given the keyboard.
    public mutating func showFloat(_ pane: String) {
        guard let i = floats.firstIndex(where: { $0.pane == pane }) else { return }
        var f = floats.remove(at: i)
        f.hidden = false
        floats.append(f)
        floatFocus = pane
    }

    /// A floating pane put away; the keyboard goes back to the splits.
    public mutating func hideFloat(_ pane: String) {
        guard let i = floats.firstIndex(where: { $0.pane == pane }) else { return }
        floats[i].hidden = true
        if floatFocus == pane { floatFocus = nil }
    }

    /// A taskbar chip clicked: a hidden one shown, one that has the
    /// keyboard hidden, any other brought to the front.
    public mutating func toggleFloat(_ pane: String) {
        guard let f = floats.first(where: { $0.pane == pane }) else { return }
        if !f.hidden && floatFocus == pane { hideFloat(pane) } else { showFloat(pane) }
    }

    /// Where a floating pane is now, after a move or a resize.
    public mutating func moveFloat(_ pane: String, to frame: CGRect) {
        guard let i = floats.firstIndex(where: { $0.pane == pane }) else { return }
        floats[i].frame = frame
    }

    /// A floating pane docked as a split beside another — the focused
    /// split unless beside names one — ahead of it with before; a tab of its
    /// own when there is none to be beside.
    public mutating func dock(_ pane: String, beside: String? = nil, before: Bool = false) {
        guard isFloating(pane) else { return }
        removeFloat(pane)
        split(.horizontal, with: pane, beside: beside ?? current?.focused, before: before)
    }

    /// A floating pane made a tab of its own.
    public mutating func floatToTab(_ pane: String) {
        guard isFloating(pane) else { return }
        removeFloat(pane)
        open(pane)
    }

    /// Floating panes saved with the layout, after the ones here: none
    /// shown already, since a pane is in one place.
    public mutating func addFloats(_ more: [FloatingPane]) {
        for f in more where !shows(f.pane) { floats.append(f) }
    }

    @discardableResult
    mutating func removeFloat(_ pane: String) -> Bool {
        guard let i = floats.firstIndex(where: { $0.pane == pane }) else { return false }
        floats.remove(at: i)
        if floatFocus == pane { floatFocus = nil }
        return true
    }
}

// MARK: where one is

/// The smallest a floating pane is made: room for a title bar and a few
/// lines of a terminal.
public let floatMinSize = CGSize(width: 260, height: 140)

/// Where the nth floating pane goes before it is moved: a little over half
/// the area, near the top and centred, each one after the first a step
/// down and to the right so none hides another whole.
public func defaultFloatFrame(index: Int, area: CGSize) -> CGRect {
    let w = min(max(area.width * 0.55, 480), 980)
    let h = min(max(area.height * 0.5, 280), 640)
    let step = CGFloat(max(index, 0) % 8) * 28
    let r = CGRect(x: (area.width - w) / 2 + step, y: 48 + step, width: w, height: h)
    return clampFloatFrame(r, to: area)
}

/// A frame kept inside the area: no smaller than min where the area has
/// the room, no bigger than the area, and wholly in it — a window that
/// shrank leaves no floating pane out of reach.
public func clampFloatFrame(_ r: CGRect, to area: CGSize, min least: CGSize = floatMinSize) -> CGRect {
    let aw = area.width.isFinite ? max(area.width, 0) : 0
    let ah = area.height.isFinite ? max(area.height, 0) : 0
    func fin(_ v: CGFloat, _ or: CGFloat) -> CGFloat { v.isFinite ? v : or }
    let w = min(max(fin(r.width, least.width), least.width), aw)
    let h = min(max(fin(r.height, least.height), least.height), ah)
    let x = min(max(fin(r.origin.x, 0), 0), aw - w)
    let y = min(max(fin(r.origin.y, 0), 0), ah - h)
    return CGRect(x: x, y: y, width: w, height: h)
}

/// Where a floating pane is drawn: where it was put, else where the nth
/// goes, inside the area either way.
public func placedFloatFrame(_ f: FloatingPane, index: Int, area: CGSize) -> CGRect {
    clampFloatFrame(f.frame ?? defaultFloatFrame(index: index, area: area), to: area)
}

/// The edges a resize drags: one side, or two at a corner.
public struct FloatEdges: OptionSet, Hashable, Sendable {
    public let rawValue: Int
    public init(rawValue: Int) { self.rawValue = rawValue }
    public static let left = FloatEdges(rawValue: 1)
    public static let right = FloatEdges(rawValue: 2)
    public static let top = FloatEdges(rawValue: 4)
    public static let bottom = FloatEdges(rawValue: 8)
}

/// A frame with edges dragged by d: the edges not dragged stay where they
/// are, the frame no smaller than min and no further than the area.
public func resizeFloatFrame(_ r: CGRect, edges: FloatEdges, by d: CGSize, area: CGSize, min least: CGSize = floatMinSize) -> CGRect {
    var minX = r.minX, maxX = r.maxX, minY = r.minY, maxY = r.maxY
    let lw = min(least.width, max(area.width, 0)), lh = min(least.height, max(area.height, 0))
    if edges.contains(.left) { minX = min(max(r.minX + d.width, 0), maxX - lw) }
    if edges.contains(.right) { maxX = max(min(r.maxX + d.width, area.width), minX + lw) }
    if edges.contains(.top) { minY = min(max(r.minY + d.height, 0), maxY - lh) }
    if edges.contains(.bottom) { maxY = max(min(r.maxY + d.height, area.height), minY + lh) }
    return clampFloatFrame(CGRect(x: minX, y: minY, width: maxX - minX, height: maxY - minY), to: area, min: least)
}

// MARK: docking by drag

/// Where a floating pane dropped on the layout goes.
public enum DockTarget: Equatable, Sendable {
    /// A split beside that pane: ahead of it (its left half) or after it.
    case beside(String, before: Bool)
    /// A tab of its own.
    case tab
}

/// The places a dragged floating pane can be dropped, in the pane area's
/// points: the left and right halves of the split under the pointer (the
/// focused one when the pointer is over none), and "As its own tab" in the
/// middle of the area, which is looked at first.
public struct DockZones: Equatable, Sendable {
    /// The split the halves are of; nil with none to dock beside.
    public var split: String?
    public var left: CGRect?
    public var right: CGRect?
    public var tab: CGRect

    /// What a drop at p does; nil outside every zone, where it stays
    /// floating.
    public func target(at p: CGPoint) -> DockTarget? {
        if tab.contains(p) { return .tab }
        if let s = split {
            if left?.contains(p) == true { return .beside(s, before: true) }
            if right?.contains(p) == true { return .beside(s, before: false) }
        }
        return nil
    }
}

/// The drop zones for the pointer at p over an area whose splits are
/// where splits says, each in a unit square as Tab.frames gives them.
/// With no split to dock beside (no tab, a workbench), the whole area is
/// "As its own tab".
public func dockZones(area: CGSize, splits: [String: CGRect], focused: String?, at p: CGPoint, inset: CGFloat = 8) -> DockZones {
    let aw = max(area.width, 0), ah = max(area.height, 0)
    func scaled(_ u: CGRect) -> CGRect { CGRect(x: u.minX * aw, y: u.minY * ah, width: u.width * aw, height: u.height * ah) }
    let under = splits.sorted { $0.key < $1.key }.first { scaled($0.value).contains(p) }?.key
    guard let s = under ?? focused.flatMap({ splits[$0] != nil ? $0 : nil }), let u = splits[s] else {
        return DockZones(split: nil, left: nil, right: nil, tab: CGRect(x: 0, y: 0, width: aw, height: ah).insetBy(dx: min(inset, aw / 2), dy: min(inset, ah / 2)))
    }
    let r = scaled(u).insetBy(dx: min(inset, aw / 4), dy: min(inset, ah / 4))
    let half = max(r.width / 2 - inset / 2, 0)
    let left = CGRect(x: r.minX, y: r.minY, width: half, height: r.height)
    let right = CGRect(x: r.maxX - half, y: r.minY, width: half, height: r.height)
    let tw = min(380, aw * 0.4), th = min(200, ah * 0.3)
    let tab = CGRect(x: (aw - tw) / 2, y: (ah - th) / 2, width: tw, height: th)
    return DockZones(split: s, left: left, right: right, tab: tab)
}

// MARK: what is saved

/// A floating pane as saved with its window's layout.
public struct SavedFloat: Codable, Equatable, Sendable {
    public var pane: String
    public var x: Double?
    public var y: Double?
    public var w: Double?
    public var h: Double?
    public var hidden: Bool?

    public init(_ f: FloatingPane) {
        pane = f.pane
        if let r = f.frame, [r.minX, r.minY, r.width, r.height].allSatisfy(\.isFinite) {
            x = Double(r.minX)
            y = Double(r.minY)
            w = Double(r.width)
            h = Double(r.height)
        }
        hidden = f.hidden ? true : nil
    }

    /// It again; a frame only when all of it was saved and reads as one.
    public var floating: FloatingPane {
        var frame: CGRect?
        if let x, let y, let w, let h, [x, y, w, h].allSatisfy(\.isFinite), w > 0, h > 0 {
            frame = CGRect(x: x, y: y, width: w, height: h)
        }
        return FloatingPane(pane: pane, frame: frame, hidden: hidden ?? false)
    }
}
