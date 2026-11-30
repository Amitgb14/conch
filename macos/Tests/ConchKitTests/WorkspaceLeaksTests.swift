import Foundation
import Testing
@testable import ConchKit

// What one workspace shows must not leak into another: its review queue,
// its tree, where a new task or scratch layer goes, a moved agent, ⌘K's
// artifacts. Two workspaces: the first has api (r1) by default, the second
// was given web (r2) and a pane of api's (p9) started in it.

private let leaksUI = #"{"spaces":[{"id":"w1","name":"two","projects":["r2"],"panes":["local|p9"]}]}"#

private func leaksFixture() -> (Snapshot, [Workspace]) {
    var api = ProjectInfo(id: "r1", name: "api", path: "/src/api", branches: [BranchInfo(name: "main"), BranchInfo(name: "feat", baseAhead: 2)])
    api.base = "main"
    var web = ProjectInfo(id: "r2", name: "web", path: "/src/web", branches: [BranchInfo(name: "main"), BranchInfo(name: "ui", baseAhead: 1)])
    web.base = "main"
    let done = PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .done), projectID: "r1")
    let waits = PaneInfo(id: "p2", name: "codex", agent: AgentStatus(name: "codex", state: .blocked), projectID: "r2")
    let loose = PaneInfo(id: "p9", name: "started-in-two", agent: AgentStatus(name: "claude", state: .working), projectID: "r1")
    return (Snapshot(panes: [done, waits, loose], projects: [api, web]), Workspace.load(uiJSON: Data(leaksUI.utf8)))
}

private func titles(_ n: TreeNode) -> [String] { [n.title] + (n.children ?? []).flatMap(titles) }

@Test func reviewQueueKeepsToItsWorkspace() {
    let (snap, ws) = leaksFixture()
    let machines = [(id: "local", snapshot: snap)]
    let two = reviewQueue(machines, in: ws[1])
    #expect(two.map { $0.pane.isEmpty ? $0.branch : $0.pane } == ["p2", "ui"], "workspace 1's agent and branch are not owed a decision in 2")
    let one = reviewQueue(machines, in: ws[0])
    #expect(one.map { $0.pane.isEmpty ? $0.branch : $0.pane } == ["p1", "feat"])
    #expect(reviewQueue(machines).count == 4, "nil: everything")
}

@Test func paneInAProjectTheWorkspaceLacksIsInCLI() {
    let (snap, ws) = leaksFixture()
    let tree = snap.tree(in: ws[1])
    let cli = tree.children?.first { $0.title == "CLI" }
    #expect(cli.map(titles)?.contains("started-in-two") == true, "listed in workspace 2, in api, which 2 does not show")
    #expect(cli?.badge == "1")
    // In the first, which shows api, it is under api and not in CLI.
    let first = snap.tree(in: ws[0])
    #expect(first.children?.first { $0.title == "CLI" } == nil)
    #expect(titles(first).contains("started-in-two"))
}

@Test func newTaskGoesToAProjectOfTheWorkspace() {
    let (snap, ws) = leaksFixture()
    let local = [(id: "local", snapshot: snap)]
    #expect(Workspace.firstProject(in: ws[1], machines: local) == "local|r2")
    #expect(Workspace.firstProject(in: ws[0], machines: local) == "local|r1")
    #expect(Workspace.firstProject(in: nil, machines: local) == "local|r1")
    // This computer first, then the others; a machine with none is passed.
    let far = Snapshot(projects: [ProjectInfo(id: "r5", name: "far", path: "/far")])
    #expect(Workspace.firstProject(in: nil, machines: [(id: "busybox", snapshot: far), (id: "local", snapshot: snap)]) == "local|r1")
    #expect(Workspace.firstProject(in: nil, machines: [(id: "busybox", snapshot: far), (id: "local", snapshot: Snapshot())]) == "busybox|r5")
    // A workspace showing no project: none, rather than another's.
    let empty = Workspace.load(uiJSON: Data(#"{"spaces":[{"id":"w1","projects":["r1","r2"]},{"id":"w2"}]}"#.utf8))
    #expect(Workspace.firstProject(in: empty[2], machines: local) == nil)
    #expect(Workspace.firstProject(in: nil, machines: []) == nil)
}

@Test func scratchLayerIsPerWorkspace() {
    let ui = #"{"spaces":[{"id":"w1","projects":["r2"],"panes":["local|s2"]}]}"#
    let ws = Workspace.load(uiJSON: Data(ui.utf8))
    let first = PaneInfo(id: "s1", name: scratchName)
    let two = PaneInfo(id: "s2", name: scratchName)
    let web = PaneInfo(id: "s3", name: scratchName, projectID: "r2")
    let snap = Snapshot(panes: [first, two, web], projects: [ProjectInfo(id: "r2", name: "web", path: "/src/web")])
    #expect(scratchPane(snap, in: ws[0], machine: "local", project: nil)?.id == "s1")
    #expect(scratchPane(snap, in: ws[1], machine: "local", project: nil)?.id == "s2", "not workspace 1's")
    #expect(scratchPane(snap, in: ws[1], machine: "local", project: "r2")?.id == "s3")
    #expect(scratchPane(snap, in: ws[0], machine: "local", project: "r2") == nil, "web is workspace 2's")
    let bare = Snapshot(panes: [first])
    #expect(scratchPane(bare, in: ws[1], machine: "local", project: nil) == nil, "a new one, started in 2")
    #expect(scratchPane(bare, in: nil, machine: "local", project: nil)?.id == "s1")
}

@Test func movedAgentKeepsItsWorkspace() throws {
    let ui = #"{"first_space":{"panes":["local|p1","local|p9"]},"spaces":[{"id":"w1","panes":["local|p5","local|p9"]},{"id":"w2","panes":["local|p9"]},{"id":"w3"}],"expanded":{"x":true}}"#
    let out = try #require(Workspace.replacingPane("local|p9", with: "local|p20", in: Data(ui.utf8)))
    let ws = Workspace.load(uiJSON: out)
    #expect(ws[0].panes == ["local|p1", "local|p20"])
    #expect(ws[1].panes == ["local|p20", "local|p5"] && ws[2].panes == ["local|p20"] && ws[3].panes.isEmpty)
    let obj = try #require(JSONSerialization.jsonObject(with: out) as? [String: Any])
    #expect((obj["expanded"] as? [String: Bool]) == ["x": true], "nothing else changed")
    // The new pane is shown where the old one was.
    let snap = Snapshot(panes: [PaneInfo(id: "p20", name: "claude", agent: AgentStatus(name: "claude", state: .working))])
    #expect(snap.shown(in: ws[2]).map(\.id) == ["p20"])
    // Nothing to write: listed nowhere, the same key, no file, not JSON.
    #expect(Workspace.replacingPane("local|p7", with: "local|p8", in: Data(ui.utf8)) == nil)
    #expect(Workspace.replacingPane("local|p9", with: "local|p9", in: Data(ui.utf8)) == nil)
    #expect(Workspace.replacingPane("local|p9", with: "local|p20", in: nil) == nil)
    #expect(Workspace.replacingPane("local|p9", with: "local|p20", in: Data("{".utf8)) == nil)
    // Already listed as well: listed once.
    let both = #"{"spaces":[{"id":"w1","panes":["local|p9","local|p20"]}]}"#
    #expect(Workspace.load(uiJSON: Workspace.replacingPane("local|p9", with: "local|p20", in: Data(both.utf8)))[1].panes == ["local|p20"])
}

@Test func shownKeysAreTheWorkspaces() {
    let (snap, ws) = leaksFixture()
    let far = Snapshot(panes: [PaneInfo(id: "p4", name: "zsh")])
    let snaps = ["local": snap, "busybox": far]
    #expect(Workspace.shownKeys(snaps, in: ws[1]) == ["local|p2", "local|p9"])
    #expect(Workspace.shownKeys(snaps, in: ws[0]) == ["local|p1", "local|p9", "busybox|p4"])
    #expect(Workspace.shownKeys(snaps, in: nil).count == 4)
    #expect(Workspace.shownKeys([:], in: ws[0]).isEmpty)
}

@Test func paletteArtifactsKeepToTheWorkspace() {
    let (snap, ws) = leaksFixture()
    var shelf = ArtifactShelf()
    let t = Date(timeIntervalSince1970: 1_000)
    shelf.load("local", [
        Artifact(url: "https://claude.ai/artifact/a1", title: "by p1", updated: t.addingTimeInterval(5), panes: ["p1"]),
        Artifact(url: "https://claude.ai/artifact/a2", title: "by p2", updated: t.addingTimeInterval(4), panes: ["p2"]),
        Artifact(url: "https://claude.ai/artifact/a3", title: "web's", updated: t.addingTimeInterval(3), panes: ["gone"], project: "r2"),
        Artifact(url: "https://claude.ai/artifact/a4", title: "nobody's", updated: t.addingTimeInterval(2)),
        Artifact(url: "https://claude.ai/artifact/a5", title: "closed", updated: t.addingTimeInterval(1), panes: ["gone"]),
        Artifact(url: "https://claude.ai/artifact/a6", title: "p9 in api", updated: t, panes: ["p9"], project: "r1"),
    ])
    func titles(_ w: Workspace?) -> [String] {
        artifactPaletteItems(shelf, machines: ["local"], snapshots: ["local": snap], in: w, label: { _ in nil }, agent: { _, _ in nil }, now: t).map(\.title)
    }
    #expect(titles(ws[1]) == ["by p2", "web's", "p9 in api"], "its panes and its project, not workspace 1's")
    #expect(titles(ws[0]) == ["by p1", "nobody's", "closed", "p9 in api"])
    #expect(titles(nil).count == 6)
}
