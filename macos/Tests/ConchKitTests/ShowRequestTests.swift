import ConchKit
import Foundation
import Testing

// `conch show`, `conch browse` and the commands that end in -show (view.show
// and browser.open): what the window does with an agent's request to put
// something in front of the person.

@Test func aShowRequestDecodesWithEveryFieldOptional() throws {
    let r = try JSONDecoder().decode(ShowRequest.self, from: Data(#"{"url":"localhost:3000","split":"right","beside":"p7","why":"claude"}"#.utf8))
    #expect(r.url == "localhost:3000" && r.beside == "p7" && r.axis == .horizontal)
    let old = try JSONDecoder().decode(ShowRequest.self, from: Data(#"{"panes":["p1"]}"#.utf8))
    #expect(old.panes == ["p1"] && old.axis == nil, "an older server's view.show has no direction")
    #expect(ShowRequest(split: "down").axis == .vertical)
    #expect(ShowRequest(split: "sideways").axis == nil, "a word it does not know is a tab of its own")
}

@Test func panesSplitInBesideTheAskerOneAfterAnother() {
    var l = Layout()
    l.open("local|p1") // the agent asking
    l.open("local|p9") // the person has moved on to another tab
    l.show(["local|p3", "local|p4"], name: "tests", axis: .horizontal, beside: "local|p1")
    #expect(l.tabs.count == 2)
    #expect(l.tabs[0].root.panes == ["local|p1", "local|p3", "local|p4"])
    #expect(l.active == 0 && l.focused == "local|p4")
    #expect(l.tabs[0].name == "tests")
}

@Test func besideAPaneNotShownIsBesideTheFocusedOne() {
    var l = Layout()
    l.open("local|p1")
    l.show(["local|p3"], name: nil, axis: .vertical, beside: "local|gone")
    #expect(l.tabs.count == 1)
    #expect(l.tabs[0].root == .split(.vertical, [.leaf("local|p1"), .leaf("local|p3")]))
}

@Test func withoutADirectionOneIsShownAndSeveralGathered() {
    var l = Layout()
    l.open("local|p1")
    l.show(["local|p1"], name: nil, axis: nil, beside: nil)
    #expect(l.tabs.count == 1, "shown where it is, not opened twice")
    l.show(["local|p2", "local|p3", "local|p2"], name: "pair", axis: nil, beside: nil)
    #expect(l.tabs.count == 2)
    #expect(l.tabs[1].root.panes == ["local|p2", "local|p3"] && l.tabs[1].name == "pair")
    l.show([], name: nil, axis: .horizontal, beside: nil)
    #expect(l.tabs.count == 2, "nothing asked for changes nothing")
}

@Test func aPaneBesideItselfStaysPut() {
    var l = Layout()
    l.open("local|p1")
    l.show(["local|p1"], name: nil, axis: .horizontal, beside: "local|p1")
    #expect(l.tabs.count == 1 && l.tabs[0].root == .leaf("local|p1"))
}

// The browsers a window tells a server of (conch browse ls): an ID that
// stays put while it is open and differs between windows, the page in
// front, and only that machine's panes in the same tab.
@Test func browserIDsAreStableAndPerWindow() {
    let k = browserKey("https://google.com")
    #expect(browserID(window: "main", key: k) == browserID(window: "main", key: k))
    #expect(browserID(window: "main", key: k) != browserID(window: "w2", key: k))
    #expect(browserID(window: "main", key: k).hasPrefix("b") && browserID(window: "main", key: k).count == 7)
}

@Test func aWindowsBrowsersNameThePanesBesideThem() {
    var l = Layout()
    l.open("local|p60")
    let g = browserKey("https://google.com")
    l.split(.horizontal, with: g)
    l.split(.vertical, with: "busybox|p3")
    let lone = browserKey("https://example.com")
    l.open(lone)
    let list = l.browsers(window: "main", machine: "local") { k in k == g ? (url: "https://www.youtube.com/", title: "YouTube") : nil }
    #expect(list.count == 2)
    #expect(list[0].url == "https://www.youtube.com/" && list[0].title == "YouTube")
    #expect(list[0].panes == ["p60"], "another machine's pane is not this server's to name")
    #expect(list[0].shown == nil && list[1].shown == true)
    #expect(list[1].url == "https://example.com" && list[1].panes == nil && list[1].title == nil)
    #expect(l.browserKey(id: list[0].id, window: "main") == g)
    #expect(l.browserKey(id: list[0].id, window: "w2") == nil)
    #expect(Layout().browsers(window: "main", machine: "local") { _ in nil }.isEmpty)
}

@Test func aBrowserActionDecodes() throws {
    let r = try JSONDecoder().decode(ShowRequest.self, from: Data(#"{"url":"https://youtube.com","action":"go","browser":"b1a2b3"}"#.utf8))
    #expect(r.action == "go" && r.browser == "b1a2b3")
}
