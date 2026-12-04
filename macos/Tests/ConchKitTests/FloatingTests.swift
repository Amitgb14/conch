import CoreGraphics
import Foundation
import Testing
@testable import ConchKit

// Floating panes: any pane taken out of its split to float over the
// splits, several at once; a pane is still shown in one place.

private let a = key("local", "p1"), b = key("local", "p2"), c = key("busybox", "p3")

@Test func floatingTakesAPaneOutOfItsSplit() {
    var l = Layout()
    l.open(a)
    l.split(.horizontal, with: b)
    #expect(l.focused == b)
    let floated = l.float(b)
    #expect(floated)
    #expect(l.tabs.count == 1 && l.tabs[0].root == .leaf(a), "its split closed")
    #expect(l.floats.map(\.pane) == [b])
    #expect(l.focused == b, "floated with the keyboard")
    #expect(l.current?.focused == a, "the tab's own focus moves to the split beside it")
    #expect(l.tab(showing: b) == nil && l.shows(b) && l.isFloating(b))
    #expect(l.allPanes == [a, b])
}

@Test func floatingTheLastSplitClosesItsTab() {
    var l = Layout()
    l.open(a)
    l.open(b)
    l.select(0)
    let floated = l.float(a)
    #expect(floated)
    #expect(l.tabs.map(\.root) == [.leaf(b)], "the tab went, as closing its last split does")
    #expect(l.active == 0)
    #expect(l.focused == a)
    var one = Layout()
    one.open(a)
    one.float(a)
    #expect(one.tabs.isEmpty && one.current == nil)
    #expect(one.focused == a, "the keyboard is the floating pane's with no tab at all")
}

@Test func severalFloatAndTheClickedOneComesToTheFront() {
    var l = Layout()
    l.open(a)
    l.split(.horizontal, with: b)
    l.split(.vertical, with: c)
    l.float(b)
    l.float(c) // another machine's pane floats like this one's
    #expect(l.floats.map(\.pane) == [b, c])
    #expect(l.focused == c)
    l.focus(b)
    #expect(l.floats.map(\.pane) == [c, b], "clicked: to the front")
    #expect(l.focused == b)
    l.focus(a)
    #expect(l.focused == a && l.floatFocus == nil, "a split clicked takes the keyboard back")
    #expect(l.floats.map(\.pane) == [c, b], "and the order stays")
    #expect(l.frontFloat == b)
}

@Test func hideShowAndTheTaskbarChip() {
    var l = Layout()
    l.open(a)
    l.float(b)
    l.float(c)
    l.hideFloat(c)
    #expect(l.floatFocus == nil, "hidden: the keyboard goes back to the splits")
    #expect(l.focused == a)
    #expect(l.shownFloats.map(\.pane) == [b])
    #expect(l.isFloating(c) && l.shows(c), "hidden is still floating")
    #expect(l.frontFloat == b)
    l.toggleFloat(c) // hidden: shown, in front, with the keyboard
    #expect(l.shownFloats.map(\.pane) == [b, c] && l.focused == c)
    l.toggleFloat(b) // shown but not focused: to the front
    #expect(l.floats.last?.pane == b && l.focused == b && l.floats.allSatisfy { !$0.hidden })
    l.toggleFloat(b) // shown and focused: hidden
    #expect(l.floats.first { $0.pane == b }?.hidden == true && l.focused == a)
    l.toggleFloat(key("local", "p9")) // not floating: nothing
    l.hideFloat(key("local", "p9"))
    #expect(l.floats.count == 2)
    l.open(b) // opened from the sidebar: shown where it is, floating
    #expect(l.focused == b && l.tabs.count == 1 && l.floats.first { $0.pane == b }?.hidden == false)
}

@Test func dockingPutsItBackAsASplitOrATab() {
    var l = Layout()
    l.open(a)
    l.split(.horizontal, with: b)
    l.float(b, frame: CGRect(x: 10, y: 10, width: 400, height: 300))
    l.dock(b)
    #expect(l.floats.isEmpty && l.floatFocus == nil)
    #expect(l.tabs[0].root == .split(.horizontal, [.leaf(a), .leaf(b)]))
    #expect(l.focused == b)
    l.float(b)
    l.dock(b, beside: a, before: true)
    #expect(l.tabs[0].root == .split(.horizontal, [.leaf(b), .leaf(a)]), "dropped on the left half: ahead of it")
    l.float(a)
    l.floatToTab(a)
    #expect(l.tabs.count == 2 && l.tabs[1].root == .leaf(a) && l.active == 1 && l.floats.isEmpty)
    // With no tab at all, docking makes one.
    var none = Layout()
    none.float(c)
    none.dock(c)
    #expect(none.tabs.map(\.root) == [.leaf(c)] && none.floats.isEmpty)
    // Docking what does not float does nothing.
    var same = l
    same.dock(key("local", "p9"))
    same.floatToTab(key("local", "p9"))
    #expect(same == l)
}

@Test func aPaneIsInOnePlace() {
    var l = Layout()
    l.open(a)
    l.float(b)
    l.split(.horizontal, with: b) // put in a split by any other way: no longer floating
    #expect(l.floats.isEmpty && l.tabs[0].root.panes == [a, b])
    l.float(b)
    l.gather([a, b], name: "team")
    #expect(l.floats.isEmpty && l.floatFocus == nil && l.current?.root.panes == [a, b], "gathered: in the team's tab")
    l.float(c)
    l.float(c) // floating already: shown, not twice
    #expect(l.floats.map(\.pane) == [c])
    // A TUI's tab with a pane floating here leaves it floating.
    l.adopt(ViewState(tabs: [ViewTab(panes: ["p3"])]), machine: "busybox", alive: [c])
    #expect(l.isFloating(c) && l.tab(showing: c) == nil)
}

@Test func aWorkbenchsPartsDoNotFloat() {
    var l = Layout()
    l.open(a)
    l.split(.horizontal, with: b)
    l.tabs[0].bench = .ide
    let floated = l.float(b)
    #expect(!floated)
    #expect(l.floats.isEmpty && l.tabs[0].root.panes == [a, b])
}

@Test func aFloatingPaneThatGoesLeavesTheFloat() {
    var l = Layout()
    l.open(a)
    l.float(b)
    l.float(c)
    l.close(c)
    #expect(l.floats.map(\.pane) == [b] && l.floatFocus == nil)
    l.keep(only: [a])
    #expect(l.floats.isEmpty)
    l.float(a)
    l.rename(leaves: [a: key("local", "p8")])
    #expect(l.floats.map(\.pane) == [key("local", "p8")] && l.focused == key("local", "p8"))
}

@Test func movingTheKeyboardFromAFloatGoesBackToTheSplits() {
    var l = Layout()
    l.open(a)
    l.split(.horizontal, with: b)
    l.float(c)
    let moved = l.move(.left)
    #expect(moved, "back to the split the keyboard left")
    #expect(l.focused == b)
    l.float(c)
    l.nextSplit()
    #expect(l.focused == b)
    l.float(c)
    l.step(1)
    #expect(l.floatFocus == nil)
    l.float(c)
    l.select(0)
    #expect(l.floatFocus == nil)
}

// MARK: frames

@Test func framesStayInTheArea() {
    let area = CGSize(width: 1000, height: 700)
    let r = clampFloatFrame(CGRect(x: 900, y: 650, width: 400, height: 300), to: area)
    #expect(r == CGRect(x: 600, y: 400, width: 400, height: 300), "a window that shrank leaves it in reach")
    #expect(clampFloatFrame(CGRect(x: -50, y: -20, width: 400, height: 300), to: area).origin == .zero)
    #expect(clampFloatFrame(CGRect(x: 10, y: 10, width: 20, height: 10), to: area).size == floatMinSize, "no smaller than a title bar and a few lines")
    #expect(clampFloatFrame(CGRect(x: 0, y: 0, width: 5000, height: 5000), to: area) == CGRect(origin: .zero, size: area))
    // Smaller than the least size: the whole area, never past it.
    let tiny = CGSize(width: 100, height: 50)
    #expect(clampFloatFrame(CGRect(x: 40, y: 40, width: 400, height: 300), to: tiny) == CGRect(origin: .zero, size: tiny))
    #expect(clampFloatFrame(CGRect(x: 4, y: 4, width: 10, height: 10), to: .zero) == .zero)
    #expect(clampFloatFrame(CGRect(x: 4, y: 4, width: 10, height: 10), to: CGSize(width: -5, height: -5)) == .zero)
    let odd = clampFloatFrame(CGRect(x: CGFloat.nan, y: .infinity, width: .nan, height: 300), to: area)
    #expect(odd.minX >= 0 && odd.maxX <= area.width && odd.minY >= 0 && odd.maxY <= area.height)
}

@Test func whereANewFloatGoes() {
    let area = CGSize(width: 1150, height: 750)
    let first = defaultFloatFrame(index: 0, area: area)
    #expect(abs(first.midX - area.width / 2) < 1, "centred")
    #expect(first.minY > 0 && first.width < area.width && first.height < area.height)
    let second = defaultFloatFrame(index: 1, area: area)
    #expect(second.minX > first.minX && second.minY > first.minY, "a step down and right, so none hides another")
    for n in [0, 1, 7, 8, 50] {
        let r = defaultFloatFrame(index: n, area: area)
        #expect(r.maxX <= area.width && r.maxY <= area.height)
    }
    for s in [CGSize(width: 1, height: 1), CGSize(width: 20, height: 5), CGSize(width: 300, height: 120), .zero] {
        let r = defaultFloatFrame(index: 3, area: s)
        #expect(r.minX >= 0 && r.minY >= 0 && r.maxX <= s.width && r.maxY <= s.height, "\(s)")
    }
    let moved = FloatingPane(pane: a, frame: CGRect(x: 2000, y: 2000, width: 400, height: 300))
    #expect(placedFloatFrame(moved, index: 0, area: area) == CGRect(x: 750, y: 450, width: 400, height: 300))
    #expect(placedFloatFrame(FloatingPane(pane: a), index: 0, area: area) == first)
}

@Test func resizingByAnEdge() {
    let area = CGSize(width: 1000, height: 700)
    let r = CGRect(x: 100, y: 100, width: 400, height: 300)
    #expect(resizeFloatFrame(r, edges: .right, by: CGSize(width: 50, height: 99), area: area) == CGRect(x: 100, y: 100, width: 450, height: 300))
    #expect(resizeFloatFrame(r, edges: .left, by: CGSize(width: -50, height: 0), area: area) == CGRect(x: 50, y: 100, width: 450, height: 300))
    #expect(resizeFloatFrame(r, edges: [.top, .left], by: CGSize(width: 20, height: 30), area: area) == CGRect(x: 120, y: 130, width: 380, height: 270))
    #expect(resizeFloatFrame(r, edges: .bottom, by: CGSize(width: 0, height: 5000), area: area).maxY == 700, "no further than the area")
    #expect(resizeFloatFrame(r, edges: .left, by: CGSize(width: -5000, height: 0), area: area).minX == 0)
    let small = resizeFloatFrame(r, edges: .left, by: CGSize(width: 5000, height: 0), area: area)
    #expect(small.width == floatMinSize.width && small.maxX == r.maxX, "the far edge stays put")
    let flat = resizeFloatFrame(r, edges: .top, by: CGSize(width: 0, height: 5000), area: area)
    #expect(flat.height == floatMinSize.height && flat.maxY == r.maxY)
    #expect(resizeFloatFrame(r, edges: [], by: CGSize(width: 40, height: 40), area: area) == r)
    let tiny = CGSize(width: 100, height: 60)
    let t = resizeFloatFrame(CGRect(origin: .zero, size: tiny), edges: .right, by: CGSize(width: -80, height: 0), area: tiny)
    #expect(t == CGRect(origin: .zero, size: tiny), "an area under the least size: all of it")
}

// MARK: docking by drag

@Test func dropZonesFromWhereThePointerIs() {
    let area = CGSize(width: 1148, height: 750)
    var t = Tab(pane: a)
    t.root = .split(.horizontal, [.leaf(a), .leaf(b)])
    let splits = t.frames()
    let z = dockZones(area: area, splits: splits, focused: a, at: CGPoint(x: 900, y: 100))
    #expect(z.split == b, "the split under the pointer")
    #expect(z.target(at: CGPoint(x: 1100, y: 100)) == .beside(b, before: false))
    #expect(z.target(at: CGPoint(x: 600, y: 100)) == .beside(b, before: true))
    #expect(z.target(at: CGPoint(x: 574, y: 375)) == .tab, "the middle of the area: its own tab, looked at first")
    #expect(z.target(at: CGPoint(x: 200, y: 100)) == nil, "over another split's zone: not this one's")
    #expect(z.target(at: CGPoint(x: -10, y: 100)) == nil)
    #expect(z.left!.maxX <= z.right!.minX)
    let off = dockZones(area: area, splits: splits, focused: a, at: CGPoint(x: -40, y: -40))
    #expect(off.split == a, "the pointer over no split: the focused one")
    #expect(off.target(at: CGPoint(x: 50, y: 50)) == .beside(a, before: true))
    // No tab, or a workbench: the whole area is its own tab.
    let empty = dockZones(area: area, splits: [:], focused: nil, at: CGPoint(x: 10, y: 10))
    #expect(empty.split == nil && empty.left == nil && empty.right == nil)
    #expect(empty.target(at: CGPoint(x: 20, y: 20)) == .tab)
    #expect(empty.target(at: CGPoint(x: 2000, y: 20)) == nil)
    let gone = dockZones(area: area, splits: splits, focused: key("local", "p9"), at: CGPoint(x: -1, y: -1))
    #expect(gone.split == nil, "a focused pane with no split: no halves")
    // Tiny areas give zones inside them, never negative.
    for s in [CGSize(width: 1, height: 1), CGSize(width: 20, height: 5), .zero] {
        let z = dockZones(area: s, splits: splits, focused: a, at: .zero)
        for r in [z.left, z.right, z.tab].compactMap({ $0 }) {
            #expect(r.width >= 0 && r.height >= 0 && r.minX >= 0 && r.minY >= 0, "\(s) \(r)")
        }
    }
}

// MARK: saved

@Test func floatingPanesAreSavedWithTheLayout() throws {
    var l = Layout()
    l.open(a)
    l.split(.horizontal, with: b)
    l.float(b, frame: CGRect(x: 430, y: 60, width: 560, height: 300))
    l.float(c)
    l.hideFloat(c)
    let saved = SavedLayout(l)
    let data = try JSONEncoder().encode(saved)
    let back = try JSONDecoder().decode(SavedLayout.self, from: data)
    #expect(back == saved)
    let r = back.layout()
    #expect(r.floats == [FloatingPane(pane: b, frame: CGRect(x: 430, y: 60, width: 560, height: 300)), FloatingPane(pane: c, hidden: true)])
    #expect(r.floatFocus == nil, "the keyboard comes back to the splits")
    #expect(r.tabs.map(\.root) == [.leaf(a)])
    // The first window keeps only its browsers — and its floating panes,
    // which the TUI does not have.
    #expect(saved.onlyBrowsers.layout().floats.map(\.pane) == [b, c])
    #expect(saved.onlyBrowsers.layout().tabs.isEmpty)
    // None floating: nothing written, as before panes floated.
    let plain = String(decoding: try JSONEncoder().encode(SavedLayout(Layout())), as: UTF8.self)
    #expect(!plain.contains("floating"))
    // Only panes float back: a browser key that somehow floated does not.
    var odd = Layout()
    odd.floats = [FloatingPane(pane: browserKey("https://example.com"))]
    #expect(SavedLayout(odd).floating == nil)
}

@Test func anOlderSavedLayoutStillLoads() throws {
    // Saved by a build before panes floated: no floating field.
    let old = Data(#"[{"id":"w-a","workspace":"w1","layout":{"active":0,"tabs":[{"root":{"pane":"local|p1"},"focused":"local|p1"}]}}]"#.utf8)
    let w = loadSavedWindows(old)
    #expect(w.count == 1)
    #expect(w[0].layout.floating == nil && w[0].layout.layout().floats.isEmpty)
    // One that does not read is left out, not the window; one already in
    // a tab does not float as well; a frame not all there is a new one's.
    let odd = Data(#"{"active":0,"tabs":[{"root":{"pane":"local|p1"},"focused":"local|p1"}],"floating":[{"pane":"local|p1"},{"nope":1},{"pane":"local|p2","x":1,"y":2},{"pane":"busybox|p3","x":5,"y":6,"w":0,"h":10,"hidden":true}]}"#.utf8)
    let s = try JSONDecoder().decode(SavedLayout.self, from: odd)
    let l = s.layout()
    #expect(l.floats == [FloatingPane(pane: b), FloatingPane(pane: c, hidden: true)])
    let bad = Data(#"{"active":0,"tabs":[],"floating":"what"}"#.utf8)
    #expect(try JSONDecoder().decode(SavedLayout.self, from: bad).floating == nil)
}

@Test func whichWindowHoldsAFloatingPane() {
    var main = Layout(), two = Layout()
    main.open(a)
    two.open(b)
    two.float(c)
    let shown = [(id: "main", layout: main), (id: "w2", layout: two)]
    #expect(windowHolding(c, in: shown) == "w2", "a floating pane is shown there")
    let places = [WindowPlace(id: "main", workspace: nil, layout: main), WindowPlace(id: "w2", workspace: nil, layout: two)]
    #expect(windowFor(pane: c, snapshot: Snapshot(), in: places, key: "main") == "w2")
}

// One key floats a pane everywhere it is named: the menu, ⌘K and the
// status bar. ⌥⌘F, the mock's, is Find and Replace in File.
@Test func floatingKeysAreTheMenus() throws {
    let dir = (#filePath as NSString).deletingLastPathComponent + "/../../Sources/ConchApp"
    let menu = try String(contentsOfFile: dir + "/main.swift", encoding: .utf8)
    #expect(menu.contains(#"item("Float Pane", "l", [.command, .option], "floatPane")"#))
    #expect(menu.contains(#"item("Show or Hide Scratch Layer", " ", .option, "scratch")"#))
    #expect(menu.contains(#"item("Dock Floating Pane as a Split", "\r", [.command, .option], "dockFloat")"#))
    #expect(menu.contains(#"item("Make Floating Pane a Tab", "t", [.command, .option], "floatTab")"#))
    #expect(menu.contains(#"item("Find and Replace in File…", "f", [.command, .option], "replaceInFile")"#))
    #expect(menu.components(separatedBy: #""l", [.command, .option]"#).count == 2, "⌥⌘L is on one item only")
    let palette = Dictionary(uniqueKeysWithValues: paletteCommands.map { ($0.id, $0.keys) })
    #expect(palette["floatPane"] == "⌥⌘L")
    #expect(palette["scratch"] == "⌥Space")
    #expect(palette["dockFloat"] == "⌥⌘↩")
    #expect(palette["floatTab"] == "⌥⌘T")
    let views = try String(contentsOfFile: dir + "/Views.swift", encoding: .utf8)
    #expect(views.contains(#"("⌥⌘L", "float")"#), "the status bar's hint")
    // The scratch layer's old command names still do what they did.
    let store = try String(contentsOfFile: dir + "/Store.swift", encoding: .utf8)
    #expect(store.contains(#"case "dockFloat", "dockScratch": dockFloat()"#))
    #expect(store.contains(#"case "floatTab", "scratchTab": floatToTab()"#))
}

// Copy mode and find are the pane's, wherever it is drawn: a floating
// pane's card has to carry them as the split's does, or ⇧⌘C on a
// floating pane turns copy mode on with nothing to show it.
@Test func aFloatingPaneShowsCopyModeAndFind() throws {
    let dir = (#filePath as NSString).deletingLastPathComponent + "/../../Sources/ConchApp"
    for file in ["Views.swift", "Floating.swift"] {
        let src = try String(contentsOfFile: dir + "/" + file, encoding: .utf8)
        #expect(src.contains("CopyModeView(store: store"), "\(file) draws copy mode")
        #expect(src.contains("CopyToast(text:"), "\(file) says what was copied")
        #expect(src.contains("CopyBadge()"), "\(file) shows the COPY badge")
        #expect(src.contains("FindBar(store: store"), "\(file) draws find")
    }
}
