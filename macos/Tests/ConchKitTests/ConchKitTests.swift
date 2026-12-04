import Foundation
import Testing
@testable import ConchKit

// A fixture like the TUI tests' a1Fixture: a project with a task branch,
// an agent in it, a terminal, and a pane that belongs to no project.
func fixture() -> Snapshot {
    let api = ProjectInfo(id: "r1", name: "api", path: "/src/api",
                          worktrees: [WorktreeInfo(path: "/src/api", branch: "main", main: true),
                                      WorktreeInfo(path: "/src/api-feat", branch: "feat")],
                          branches: [BranchInfo(name: "main"), BranchInfo(name: "feat", baseAhead: 2, worktree: "/src/api-feat")])
    return Snapshot(panes: [
        PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .working), title: "Add health check", projectID: "r1", branch: "feat"),
        PaneInfo(id: "p2", name: "zsh", projectID: "r1"),
        PaneInfo(id: "p3", name: "bash"),
        PaneInfo(id: "p4", name: "codex", agent: AgentStatus(name: "codex", state: .blocked, since: Date(timeIntervalSince1970: 20)), projectID: "r1"),
    ], projects: [api])
}

@Test func decodesTheServersPanes() throws {
    let json = """
    {"panes":[{"id":"p1","name":"claude","command":["claude"],"cwd":"/src","cols":80,"rows":24,"pid":1,
      "state":"running","exit_code":0,"created":"2026-11-01T12:00:00.123456789-07:00",
      "agent":{"name":"claude","state":"blocked","since":"2026-11-01T12:00:00.5Z","message":"Allow?"},
      "title":"Fix it","project_id":"r1","branch":"feat","future_field":{"x":1}},
     {"id":"p2","name":"zsh","state":"exited","exit_code":3,"agent":{"name":"x","state":"something-new","since":"0001-01-01T00:00:00Z"}}]}
    """
    let list = try conchDecoder().decode(PaneList.self, from: Data(json.utf8))
    #expect(list.panes.count == 2)
    #expect(list.panes[0].agent?.state == .blocked)
    let half = ISO8601DateFormatter()
    half.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    #expect(list.panes[0].agent?.since == half.date(from: "2026-11-01T12:00:00.500Z"))
    #expect(list.panes[0].displayName == "Fix it")
    #expect(list.panes[0].projectID == "r1")
    #expect(list.panes[1].exitCode == 3 && !list.panes[1].running)
    #expect(list.panes[1].agent?.state == .unknown) // a state from a newer server is not an error
}

@Test func displayNameIsTheTitleUnlessRenamed() {
    var p = PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .idle), title: "Task")
    #expect(p.displayName == "Task")
    p.customName = true
    #expect(p.displayName == "claude")
    p = PaneInfo(id: "p2", name: "zsh", title: "~/src")
    #expect(p.displayName == "zsh") // a terminal's title is its prompt, not a name
}

@Test func socketPath() {
    #expect(conchSocketPath(env: ["CONCH_SOCKET": "/s.sock"], home: "/h") == "/s.sock")
    #expect(conchSocketPath(env: ["CONCH_HOME": "/c"], home: "/h") == "/c/conch.sock")
    #expect(conchSocketPath(env: ["CONCH_HOME": ""], home: "/h") == "/h/.config/conch/conch.sock")
}

@Test func conchBinaryIsFound() {
    let has: (Set<String>) -> (String) -> Bool = { set in { set.contains($0) } }
    #expect(conchBinary(env: ["CONCH_BIN": "/x/conch"], exists: has([])) == "/x/conch")
    #expect(conchBinary(env: ["HOME": "/h", "PATH": "/usr/bin:/opt/bin"], exists: has(["/opt/bin/conch", "/h/.local/bin/conch"])) == "/h/.local/bin/conch")
    #expect(conchBinary(env: ["HOME": "/h", "PATH": "/opt/bin"], exists: has(["/opt/bin/conch"])) == "/opt/bin/conch")
    #expect(conchBinary(env: ["HOME": "/h", "PATH": ""], exists: has([])) == nil)
}

@Test func environmentLeavesThePaneOut() {
    let env = conchEnvironment(["CONCH_PANE_ID": "p3", "CONCH_TOKEN": "conch_p_x_y_z", "CONCH_SOCKET": "/s", "TERM": "dumb"])
    #expect(env["CONCH_PANE_ID"] == nil)
    #expect(env["CONCH_TOKEN"] == nil) // the pane's token, refused once the pane is gone
    #expect(env["CONCH_SOCKET"] == "/s") // the same server is the point
    #expect(env["TERM"] == "xterm-256color")
}

// What Ghostty does: start a program from this process's environment, not
// from the dictionary it was given — so leaving the pane out of that was
// not enough, and an app launched from pane p6 could not open p6.
@Test func launchForgetsThePaneForEveryChild() throws {
    setenv("CONCH_PANE_ID", "p6", 1)
    setenv("CONCH_TOKEN", "conch_p_x_y_z", 1)
    setenv("CONCH_SOCKET_KEPT_BY_TEST", "/s", 1)
    defer { unsetenv("CONCH_SOCKET_KEPT_BY_TEST") }
    forgetLaunchingPane()
    #expect(getenv("CONCH_PANE_ID") == nil)
    #expect(getenv("CONCH_TOKEN") == nil)
    let p = Process()
    p.executableURL = URL(fileURLWithPath: "/usr/bin/env") // inherits, as a pane's command does
    let out = Pipe()
    p.standardOutput = out
    try p.run()
    let text = String(decoding: out.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
    p.waitUntilExit()
    #expect(!text.contains("CONCH_PANE_ID="))
    #expect(!text.contains("CONCH_TOKEN="))
    #expect(text.contains("CONCH_SOCKET_KEPT_BY_TEST=/s")) // the rest is left alone
    forgetLaunchingPane() // twice, or with nothing set, is fine
    #expect(getenv("CONCH_PANE_ID") == nil)
}

@Test func treeIsTheTUIsForOneMachine() {
    let tree = fixture().tree()
    #expect(tree.title == "local" && tree.kind == .machine("local"))
    #expect(tree.badge == "⠋1 ⚑1") // one working, one waiting
    let top = tree.children ?? []
    // The projects under Workspace, the CLI group beside it: the TUI's tree.
    #expect(top.map(\.title) == ["Workspace", "CLI"])
    #expect(top[0].kind == .workspace("local") && top[0].id == "ws:local" && top[0].badge == "1" && top[0].fold == "m:local/workspace")
    #expect(top[0].children?.map(\.title) == ["api"])
    let api = top[0].children![0]
    #expect(api.badge == "⠋1 ⚑1") // working and waiting, as the TUI counts them
    #expect(api.children?.map(\.title) == ["Agents", "Branches", "Worktrees", "Terminals", "Files"]) // the TUI's order, Files after
    #expect(agents0(api)?.kind == .agent("local|p1"))
    let agents = api.children?[0].children ?? []
    #expect(agents.map(\.title) == ["Add health check", "codex"])
    #expect(agents.map(\.badge) == ["working", "waiting"])
    // The main checkout's branch first, as the TUI lists it, then the task branch.
    #expect(api.children?[1].children?.map(\.title) == ["main", "feat"])
    #expect(api.children?[1].children?.last?.kind == .branch(project: "local|r1", name: "feat", checkedOut: true))
    #expect(api.children?[1].children?.last?.badge == "↑2")
    #expect(top[1].children?.map(\.title) == ["Terminals"])
    #expect(top[1].children?[0].children?.map(\.title) == ["bash"])
}

func agents0(_ project: TreeNode) -> TreeNode? { project.children?.first?.children?.first }

/// A machine's projects.
func projects(_ machine: TreeNode) -> [TreeNode] {
    (machine.children?.first { if case .workspace = $0.kind { return true }; return false }?.children ?? [])
}

@Test func treeOfNothing() {
    let tree = Snapshot().tree()
    #expect((tree.children ?? []).isEmpty && tree.badge.isEmpty)
}

// Another machine's tree names everything with its machine, under the
// label it is shown by: its p1 is not this computer's p1.
@Test func treeOfAnotherMachine() {
    let t = fixture().tree(machine: "box", label: "busybox", sessions: ["box|r1": 16])
    #expect(t.title == "busybox" && t.id == "m:box")
    let api = projects(t).first
    #expect(api?.kind == .project("box|r1"))
    #expect(agents0(api!)?.kind == .agent("box|p1"))
    // The saved conversations, counted, as the TUI lists them.
    #expect(api?.children?.last?.kind == .sessions("box|r1") && api?.children?.last?.badge == "16")
    #expect(projects(fixture().tree(sessions: ["local|r1": 0])).first?.children?.contains { $0.title == "Sessions" } == false)
}

@Test func keys() {
    #expect(key("box", "p3") == "box|p3")
    #expect(unkey("box|p3") == ("box", "p3"))
    #expect(unkey("p3") == ("local", "p3"))
    #expect(unkey("local|p3").machine == "local")
}

@Test func machinesFile() {
    let json = """
    {"machines": [{"id": "10-0-0-115", "label": "10.0.0.115", "target": "aghadge@10.0.0.115", "enabled": true},
                  {"id": "off", "label": "off", "enabled": false},
                  {"id": "sbx", "label": "sandbox", "target": "x", "provider": "daytona"}]}
    """
    let ms = MachineEntry.load(machinesJSON: Data(json.utf8))
    #expect(ms.map(\.id) == ["10-0-0-115", "sbx"]) // the disabled one is left out; an unknown field is fine
    #expect(MachineEntry.load(machinesJSON: nil).isEmpty)
    #expect(MachineEntry.load(machinesJSON: Data("{".utf8)).isEmpty)
}

// The branches listed, as the TUI lists them: the main checkout's, those
// in a worktree, the base and those a pane works on, then the ones
// committed to in the last two weeks up to the limit; the rest hidden and
// counted, every one listed when asked.
@Test func listedBranches() {
    let now = Date()
    var pr = fixture().projects[0]
    pr.base = "main"
    func recent(_ n: String, days: Double) -> BranchInfo {
        var b = BranchInfo(name: n)
        b.committed = now.addingTimeInterval(-days * 86400)
        return b
    }
    pr.branches = [BranchInfo(name: "main"), recent("old", days: 30), recent("fresh", days: 1)]
        + (1...13).map { recent("r\($0)", days: 2) } + [BranchInfo(name: "feat", baseAhead: 2), BranchInfo(name: "worked")]
    let s = Snapshot(projects: [pr])
    let worker = PaneInfo(id: "p9", name: "x", branch: "worked")
    let (list, hidden) = s.listedBranches(pr, panes: [worker], now: now)
    #expect(list.map(\.name) == ["main", "feat", "worked", "fresh"] + (1...11).map { "r\($0)" })
    #expect(hidden == 3) // r12, r13 past the twelve recent; old past two weeks
    #expect(list[0].worktree == "/src/api" && list[1].worktree == "/src/api-feat" && list[2].worktree == nil)
    let every = s.listedBranches(pr, panes: [worker], all: true, now: now)
    #expect(every.list.count == pr.branches!.count && every.hidden == 0)
    // A worktree the server has not listed a branch for yet is listed.
    var lone = pr
    lone.branches = []
    #expect(s.listedBranches(lone, now: now).list.map(\.name) == ["feat"])

    // The tree says what is hidden, and puts it away again when shown.
    let tree = s.tree(now: now)
    let branches = projects(tree).first?.children?.first { $0.title == "Branches" }
    #expect(branches?.badge == "\(pr.branches!.count)")
    #expect(branches?.children?.last?.kind == .more(project: "local|r1", count: 4) && branches?.children?.last?.title == "… 4 more") // no pane: worked is hidden too
    let open = projects(s.tree(allBranches: ["local|r1"], now: now)).first?.children?.first { $0.title == "Branches" }
    #expect(open?.children?.last?.kind == .more(project: "local|r1", count: 0) && open?.children?.last?.title == "Show fewer")
    #expect(open?.children?.count == pr.branches!.count + 1)
    // Nothing hidden: no row either way.
    var few = pr
    few.branches = [BranchInfo(name: "main"), BranchInfo(name: "feat")]
    let fs = Snapshot(projects: [few])
    for all in [Set<String>(), ["local|r1"]] {
        let rows = projects(fs.tree(allBranches: all, now: now)).first?.children?.first { $0.title == "Branches" }?.children ?? []
        #expect(!rows.contains { if case .more = $0.kind { return true }; return false })
    }
}

@Test func inboxAndNextAttention() {
    var s = fixture()
    #expect(s.inbox() == (1, 0))
    s.upsert(PaneInfo(id: "p5", name: "gemini", agent: AgentStatus(name: "gemini", state: .done, since: Date(timeIntervalSince1970: 5))))
    s.upsert(PaneInfo(id: "p6", name: "claude", agent: AgentStatus(name: "claude", state: .blocked, since: Date(timeIntervalSince1970: 10))))
    #expect(s.inbox() == (2, 1))
    // Waiting first, oldest first; then done; round again.
    #expect(s.nextAttention(after: nil) == "p6")
    #expect(s.nextAttention(after: "p6") == "p4")
    #expect(s.nextAttention(after: "p4") == "p5")
    #expect(s.nextAttention(after: "p5") == "p6")
    #expect(Snapshot().nextAttention(after: nil) == nil)
    // The done count's: finished agents only, the first to finish first.
    s.upsert(PaneInfo(id: "p7", name: "codex", agent: AgentStatus(name: "codex", state: .done, since: Date(timeIntervalSince1970: 2))))
    #expect(s.nextDone(after: nil) == "p7")
    #expect(s.nextDone(after: "p7") == "p5")
    #expect(s.nextDone(after: "p5") == "p7")
    #expect(s.nextDone(after: "p6") == "p7") // from a waiting one: the first done
    #expect(Snapshot().nextDone(after: nil) == nil)
}

@Test func upsertAndRemove() {
    var s = fixture()
    var p = s.pane("p2")!
    p.name = "renamed"
    s.upsert(p)
    #expect(s.panes.count == 4 && s.pane("p2")?.name == "renamed")
    s.remove(pane: "p2")
    #expect(s.pane("p2") == nil)
    s.remove(project: "r1")
    #expect(s.projects.isEmpty)
    // Its panes now belong to no project the window knows: under CLI.
    // No projects, so no Workspace row either.
    #expect(s.tree().children?.map(\.title) == ["CLI"])
}

@Test func workspaces() throws {
    let ui = """
    {"spaces":[{"name":"review","projects":["r1","busybox~r9"],"panes":["local|p3"]},{}],"expanded":{}}
    """
    let ws = Workspace.load(uiJSON: Data(ui.utf8))
    #expect(ws.count == 3)
    #expect(Workspace.label(0, ws[0]) == "1" && Workspace.label(1, ws[1]) == "2 review" && Workspace.label(2, ws[2]) == "3")
    let s = fixture()
    // Each shows only what it has: review claims api and bash, so the first
    // — which has whatever no later one claims — has none of it now.
    #expect(ws[0].first && ws[0].id == "first" && ws[1].id == "w1" && ws[2].id == "w2")
    #expect((s.tree(in: ws[0]).children ?? []).isEmpty)
    let review = s.tree(in: ws[1]).children ?? []
    #expect(review.map(\.title) == ["Workspace", "CLI"])
    #expect(projects(s.tree(in: ws[1])).map(\.title) == ["api"])
    #expect(review[1].children?.map(\.title) == ["Terminals"])
    #expect(review[1].children?[0].children?.map(\.title) == ["bash"])
    #expect((s.tree(in: ws[2]).children ?? []).isEmpty)
    // A project of another machine is kept as the TUI writes it.
    #expect(ws[1].shows(ProjectInfo(id: "r9", name: "x", path: "/"), machine: "busybox"))
    #expect(!ws[1].shows(ProjectInfo(id: "r9", name: "x", path: "/")))
    #expect(s.inbox(in: ws[2]) == (0, 0))
    // No file, or one from before workspaces: just the first.
    #expect(Workspace.load(uiJSON: nil).count == 1)
    #expect(Workspace.load(uiJSON: Data("not json".utf8)).count == 1)
}

@Test func paletteListsWaitingFirstThenPanesPlacesCommands() {
    let items = fixture().paletteItems()
    #expect(items.first?.title == "codex" && items.first?.waiting == true)
    #expect(items.contains { $0.action == .branch(project: "local|r1", name: "feat") })
    #expect(!items.contains { $0.action == .branch(project: "local|r1", name: "main") })
    #expect(items.last?.action == .command("openTUI"))
    // Named as the conch menu names it.
    #expect(items.last?.title == "Run in Terminal")
    #expect(items.first { $0.action == .pane("local|p1") }?.detail == "api · feat · p1")
    // Another machine's items say which machine.
    let (_, panes, _) = fixture().paletteItems(machine: "box", label: "busybox")
    #expect(panes.first { $0.action == .pane("box|p1") }?.detail == "api · feat · busybox:p1")
    // A label another machine shares: the pane goes by the machine's ID,
    // and the label is still shown.
    let among = [MachineEntry(id: "box", label: "busybox"), MachineEntry(id: "box-2", label: "busybox")]
    let (_, shared, _) = fixture().paletteItems(machine: "box", label: "busybox", among: among)
    #expect(shared.first { $0.action == .pane("box|p1") }?.detail == "api · feat · busybox · box:p1")
}

@Test func paletteFilter() {
    let items = fixture().paletteItems()
    #expect(filterPalette(items, query: "") == items)
    let split = filterPalette(items, query: "split")
    #expect(split.map(\.title) == ["Split Right", "Split Down", "Split Right with Browser", "Split Down with Browser", "Split Right with Agent", "Close Split"])
    #expect(filterPalette(items, query: "down split").map(\.title) == ["Split Down", "Split Down with Browser"])
    #expect(filterPalette(items, query: "HEALTH").first?.title == "Add health check")
    #expect(filterPalette(items, query: "zzqq").isEmpty)
}

@Test func layoutOpensSplitsAndCloses() {
    var l = Layout()
    l.open("p1")
    l.open("p2")
    #expect(l.tabs.count == 2 && l.active == 1)
    l.open("p1") // already shown: goes there
    #expect(l.tabs.count == 2 && l.active == 0)
    l.split(.horizontal, with: "p3")
    #expect(l.current?.root == .split(.horizontal, [.leaf("p1"), .leaf("p3")]))
    #expect(l.focused == "p3")
    l.split(.horizontal, with: "p4") // the same way: a sibling, not a nested split
    #expect(l.current?.root == .split(.horizontal, [.leaf("p1"), .leaf("p3"), .leaf("p4")]))
    l.split(.vertical, with: "p5")
    #expect(l.current?.root == .split(.horizontal, [.leaf("p1"), .leaf("p3"), .split(.vertical, [.leaf("p4"), .leaf("p5")])]))
    // Splitting in a pane shown elsewhere moves it: one place only.
    l.split(.vertical, with: "p2")
    #expect(l.tabs.count == 1 && l.current!.root.panes.contains("p2"))
    l.close("p5")
    l.close("p2")
    #expect(l.current?.root == .split(.horizontal, [.leaf("p1"), .leaf("p3"), .leaf("p4")]))
    #expect(l.focused == "p4")
    l.keep(only: ["p1"])
    #expect(l.current?.root == .leaf("p1"))
    l.close("p1")
    #expect(l.tabs.isEmpty && l.current == nil && l.focused == nil)
    l.split(.horizontal, with: "p9") // nothing to split: a tab
    #expect(l.tabs.count == 1 && l.focused == "p9")
}

@Test func layoutStepsAndSelects() {
    var l = Layout()
    l.step(1) // no tabs: nothing
    for p in ["a", "b", "c"] { l.open(p) }
    l.step(1)
    #expect(l.active == 0)
    l.step(-1)
    #expect(l.active == 2)
    l.select(7)
    #expect(l.active == 2)
    l.select(1)
    l.close("b")
    #expect(l.active == 0 && l.tabs.count == 2)
    l.select(1)
    l.close("c") // the last tab, active: the one before it
    #expect(l.active == 0)
}

// Opening a task branch reuses what is there: its agent, else a terminal
// in its worktree; a second click must not start a second shell.
@Test func paneForBranch() {
    var s = fixture()
    #expect(s.paneFor(branch: "feat", project: "r1") == "p1") // its agent
    s.remove(pane: "p1")
    #expect(s.paneFor(branch: "feat", project: "r1") == nil) // nothing: start one
    s.upsert(PaneInfo(id: "p9", name: "zsh", projectID: "r1", cwd: "/src/api-feat/internal"))
    #expect(s.paneFor(branch: "feat", project: "r1") == "p9") // a terminal inside it
    s.upsert(PaneInfo(id: "p9", name: "zsh", state: "exited", projectID: "r1", cwd: "/src/api-feat"))
    #expect(s.paneFor(branch: "feat", project: "r1") == nil) // an ended one is no use
    s.upsert(PaneInfo(id: "p10", name: "zsh", projectID: "r1", cwd: "/src/api-feature"))
    #expect(s.paneFor(branch: "feat", project: "r1") == nil) // a sibling folder is not inside it
    #expect(s.paneFor(branch: "nope", project: "r1") == nil)
    #expect(s.paneFor(branch: "feat", project: "r9") == nil)
}

@Test func questionDecodes() throws {
    let json = #"{"id":"q_1","text":"Allow command?","choices":[{"choice":"1","label":"Yes","default":true},{"choice":"2","label":"No"}]}"#
    let q = try JSONDecoder().decode(Question.self, from: Data(json.utf8))
    #expect(q.choices.count == 2 && q.choices[0].default == true && q.choices[1].default == nil)
}

// The client against a server of its own: hello, a call, an error, an
// event, and the connection going.
@Test func connectionTalksNDJSON() async throws {
    let dir = try FileManager.default.url(for: .itemReplacementDirectory, in: .userDomainMask,
                                          appropriateFor: URL(fileURLWithPath: "/tmp"), create: true)
    let path = "/tmp/conch-test-\(UUID().uuidString.prefix(8)).sock"
    defer { unlink(path); try? FileManager.default.removeItem(at: dir) }
    let server = try FakeServer(path: path) { msg in
        switch msg["method"] as? String {
        case "hello": return ["result": ["version": "0.1.9", "capabilities": ["x"]]]
        case "pane.list": return ["result": ["panes": [["id": "p1", "name": "zsh", "state": "running"]]], "event": true]
        default: return ["error": ["code": "unknown_method", "message": "no such method"]]
        }
    }
    let events = EventBox()
    let c = try Connection(path: path, queue: DispatchQueue(label: "t"))
    c.onEvent = { name, data in events.add(name, data) }
    try await c.handshake()
    #expect(c.hello?.capabilities == ["x"])
    let list = try await c.call("pane.list", as: PaneList.self)
    #expect(list.panes.map(\.id) == ["p1"])
    await #expect(throws: ConchError.self) { try await c.call("nope", as: PaneList.self) }
    for _ in 0..<200 where events.count == 0 { try await Task.sleep(nanoseconds: 5_000_000) }
    #expect(events.first?.0 == "pane.updated")
    server.stop()
    await #expect(throws: (any Error).self) { try await c.call("pane.list", as: PaneList.self) }
}

final class EventBox: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [(String, Data)] = []
    func add(_ n: String, _ d: Data) { lock.lock(); items.append((n, d)); lock.unlock() }
    var count: Int { lock.lock(); defer { lock.unlock() }; return items.count }
    var first: (String, Data)? { lock.lock(); defer { lock.unlock() }; return items.first }
}

/// A unix-socket server answering each line with reply(msg); a reply with
/// "event": true also pushes a pane.updated event first.
final class FakeServer: @unchecked Sendable {
    let fd: Int32
    var client: Int32 = -1
    init(path: String, reply: @escaping @Sendable ([String: Any]) -> [String: Any]) throws {
        fd = socket(AF_UNIX, SOCK_STREAM, 0)
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        withUnsafeMutableBytes(of: &addr.sun_path) { buf in
            for (i, b) in path.utf8.enumerated() { buf[i] = b }
        }
        _ = withUnsafePointer(to: &addr) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) } }
        listen(fd, 1)
        let lfd = fd
        Thread { [weak self] in
            let c = accept(lfd, nil, nil)
            self?.client = c
            var acc = Data()
            var buf = [UInt8](repeating: 0, count: 4096)
            while true {
                let n = read(c, &buf, buf.count)
                if n <= 0 { return }
                acc.append(contentsOf: buf[0..<n])
                while let nl = acc.firstIndex(of: 0x0a) {
                    let line = acc[acc.startIndex..<nl]
                    acc.removeSubrange(acc.startIndex...nl)
                    guard let msg = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any] else { continue }
                    var r = reply(msg)
                    if r.removeValue(forKey: "event") != nil {
                        Self.send(c, ["event": "pane.updated", "data": ["id": "p1", "name": "zsh", "state": "running"]])
                    }
                    r["id"] = msg["id"]
                    Self.send(c, r)
                }
            }
        }.start()
    }
    static func send(_ c: Int32, _ obj: [String: Any]) {
        var d = try! JSONSerialization.data(withJSONObject: obj)
        d.append(0x0a)
        _ = d.withUnsafeBytes { write(c, $0.baseAddress, $0.count) }
    }
    func stop() {
        if client >= 0 { shutdown(client, SHUT_RDWR); close(client) }
        close(fd)
    }
}

// The themes are the TUI's: the same names and palettes, conch first.
@Test func themesMatchTheTUI() throws {
    let go = try String(contentsOfFile: #filePath.replacingOccurrences(of: "macos/Tests/ConchKitTests/ConchKitTests.swift", with: "internal/tui/theme.go"), encoding: .utf8)
    let tui = go.split(separator: "\n").compactMap { line -> (String, String, String)? in
        guard let n = line.range(of: "{name: \""), let a = line.range(of: "accent: \"") else { return nil }
        let name = line[n.upperBound...].prefix { $0 != "\"" }
        let accent = line[a.upperBound...].prefix { $0 != "\"" }
        let bgLine = go[go.range(of: String(line))!.upperBound...].split(separator: "\n").first ?? ""
        let bg = bgLine.range(of: "bg: \"").map { bgLine[$0.upperBound...].prefix { $0 != "\"" } } ?? ""
        return (String(name), String(accent), String(bg))
    }
    #expect(tui.count == ConchTheme.all.count)
    for (i, (name, accent, bg)) in tui.enumerated() {
        let t = ConchTheme.all[i]
        #expect(t.id == name && t.accent.hex == accent.uppercased() && t.bg.hex == bg.uppercased(), "theme \(name)")
    }
    #expect(ConchTheme.all.filter(\.light).map(\.id) == ["github-light", "solarized-light", "catppuccin-latte", "ink", "meadow", "terminal-light", "jetbrains-light", "vscode-light-modern", "vscode-light-plus"])
    // VS Code's: its own values, and each dark one follows macOS to its light one.
    let dm = ConchTheme.named("vscode-dark-modern"), lm = ConchTheme.named("vscode-light-modern")
    #expect(dm.bg.hex == "#1F1F1F" && dm.fg.hex == "#CCCCCC" && dm.accent.hex == "#0078D4" && dm.border.hex == "#2B2B2B" && !dm.light)
    #expect(lm.bg.hex == "#FFFFFF" && lm.fg.hex == "#3B3B3B" && lm.accent.hex == "#005FB8" && lm.light)
    #expect(ConchTheme.forAppearance(dm, dark: false).id == "vscode-light-modern")
    #expect(ConchTheme.forAppearance(ConchTheme.named("vscode-dark-plus"), dark: false).id == "vscode-light-plus")
    #expect(ConchTheme.forAppearance(lm, dark: true).id == "vscode-light-modern")
    for id in ["vscode-dark-modern", "vscode-light-modern", "vscode-dark-plus", "vscode-light-plus"] {
        let t = ConchTheme.named(id)
        #expect(t.id == id && Set([t.accent.hex, t.work.hex, t.ok.hex, t.warn.hex]).count == 4, "theme \(id): a commit graph's first lanes must differ")
    }
    // conch's own four: a commit graph's first lanes take accent, working,
    // ok and warning in turn, so none of them may repeat another.
    for id in ["ink", "meadow", "firefly", "cel"] {
        let t = ConchTheme.named(id)
        #expect(t.id == id && Set([t.accent.hex, t.work.hex, t.ok.hex, t.warn.hex]).count == 4, "theme \(id)")
    }
    #expect(Set(ConchTheme.all.map(\.id)).count == ConchTheme.all.count)
}

@Test func themeNamedAndConfigured() {
    #expect(ConchTheme.named("Nord").id == "nord")
    #expect(ConchTheme.named(" tokyo-night ").id == "tokyo-night")
    #expect(ConchTheme.named("no-such").id == "conch")
    #expect(ConchTheme.named(nil).id == "conch")
    let toml = """
    [keys]
    theme = "not this one"
    [ui]
      mouse = true
      theme = "catppuccin"   # a comment
      accent = ""
    [notify]
    theme = "nor this"
    """
    #expect(ConchTheme.configured(in: toml) == "catppuccin")
    #expect(ConchTheme.configured(in: "[ui]\ntheme='nord'\n") == "nord")
    #expect(ConchTheme.configured(in: "[ui]\ntheme = \"\"\n") == nil)
    #expect(ConchTheme.configured(in: "[ui]\nthemes = \"x\"\n") == nil)
    #expect(ConchTheme.configured(in: "[ui\ntheme =") == nil) // broken: no theme, not a crash
    #expect(ConchTheme.configured(in: nil) == nil)
}

@Test func derivedColours() {
    let c = ConchTheme.conch
    // The toolbar is the measured title bar: #15191E lifted 5%.
    #expect(c.chrome.hex == "#212529") // the TUI's lighten(bg, 0.05): the title bar measured #20242A
    #expect(c.line.hex == "#2AA5B5")
    let light = ConchTheme.named("github-light")
    #expect(light.chrome.luminance < light.bg.luminance) // a light window is taken down, not up
    #expect(light.well.hex == "#FFFFFF")
    // Text on a warn pill reads: dark on a bright warn, light on a dark one.
    #expect(ConchTheme.named("dracula").onWarn.luminance < 0.3)
    #expect(light.onWarn.hex == "#FFFFFF")
    #expect(RGB("#000000").mix(RGB("#FFFFFF"), 0.5).hex == "#808080")
    #expect(c.ghosttyColors.contains("background = #15191E"))
}

@Test func changesDecode() throws {
    let json = """
    {"project_id":"r1","branch":"feat/login","base":"main","worktree":"/src/api-login","watched":true,
     "files":[{"path":"internal/auth/login.go","code":"M","added":48,"deleted":6},
              {"path":"web/new.tsx","code":"?","added":9,"deleted":0,"unstaged":true},
              {"path":"logo.png","code":"A","added":0,"deleted":0,"binary":true}],
     "commits":[{"hash":"9f3c1a2","subject":"rate limit login","author":"a","time":"2026-11-01T12:00:00Z"}],
     "committed_files":[{"path":"internal/auth/session.go","code":"M","added":12,"deleted":2}]}
    """
    let c = try conchDecoder().decode(Changes.self, from: Data(json.utf8))
    #expect(c.files.count == 3 && c.files[2].binary == true && c.worktree == "/src/api-login")
    #expect(c.totals == (57, 6))
    #expect(c.commits?.first?.subject == "rate limit login")
    #expect(c.committedFiles?.first?.path == "internal/auth/session.go")
    // An older server's answer, with no commits or worktree, still reads.
    let old = try conchDecoder().decode(Changes.self, from: Data(#"{"project_id":"r1","branch":"x","base":"main","files":[]}"#.utf8))
    #expect(old.commits == nil && old.files.isEmpty)
}

@Test func diffParses() {
    let diff = """
    diff --git a/a.go b/a.go
    index 1..2 100644
    --- a/a.go
    +++ b/a.go
    @@ -10,4 +10,5 @@ func Login() {
     	var req loginRequest
    -	old()
    +	new()
    +	more()
     	return
    \\ No newline at end of file
    """
    let lines = parseDiff(diff)
    #expect(lines.prefix(4).allSatisfy { $0.kind == .meta })
    #expect(lines[4].kind == .hunk)
    #expect(lines[5] == DiffLine(id: 5, kind: .context, text: "\tvar req loginRequest", old: 10, new: 10))
    #expect(lines[6].kind == .removed && lines[6].old == 11 && lines[6].text == "\told()")
    #expect(lines[7].kind == .added && lines[7].new == 11)
    #expect(lines[8].kind == .added && lines[8].new == 12)
    #expect(lines[9].kind == .context && lines[9].old == 12 && lines[9].new == 13)
    #expect(lines[10].kind == .meta)
    #expect(parseDiff("").isEmpty)
    // Two files: the second's header is not a line of the first's hunk.
    let two = parseDiff("@@ -1 +1 @@\n-a\n+b\ndiff --git a/c b/c\n--- a/c\n+++ b/c\n@@ -1 +1 @@\n-x\n+y\n")
    #expect(two.map(\.kind) == [.hunk, .removed, .added, .meta, .meta, .meta, .hunk, .removed, .added])
}

@Test func changesKeys() {
    let k = changesKey("box", "r1", "feat/login|x")
    #expect(parseChangesKey(k)! == ("box", "r1", "feat/login|x"))
    #expect(parseChangesKey("box|p3") == nil)
    #expect(parseChangesKey("changes|box|r1|") == nil)
}

// Rows fold as the TUI folds them: its saved state by its ids, its
// defaults where nothing is saved, and a choice made here over both.
@Test func foldsFollowTheTUI() {
    let s = fixture()
    let t = s.tree()
    #expect(t.fold == "m:local")
    let api = projects(t)[0]
    #expect(api.fold == "p:r1" && api.foldDefault) // a project with panes starts open
    #expect(api.children!.map(\.fold) == ["p:r1/agents", "p:r1/branches", "p:r1/worktrees", "p:r1/terminals", nil]) // Files folds nothing
    #expect(t.children![1].fold == "m:local/cli")
    #expect(projects(Snapshot(projects: s.projects).tree())[0].foldDefault == false) // none: folded
    #expect(projects(s.tree(machine: "box"))[0].fold == "p:box~r1")

    let tui = loadFolds(uiJSON: Data(#"{"expanded":{"p:r1/terminals":false,"m:local":true},"tabs":[]}"#.utf8))
    let terminals = api.children![3]
    #expect(!isOpen(terminals, app: [:], tui: tui))
    #expect(!isOpen(api.children![2], app: [:], tui: tui)) // Worktrees: folded until opened, as the TUI has it
    #expect(isOpen(terminals, app: ["p:r1/terminals": true], tui: tui))
    #expect(isOpen(api.children![0], app: [:], tui: tui)) // nothing saved: the default
    #expect(loadFolds(uiJSON: nil).isEmpty && loadFolds(uiJSON: Data("x".utf8)).isEmpty)
}

@Test func sandboxes() {
    #expect(MachineEntry(id: "s1", label: "sandbox", target: "daytona:abc123").sandboxProvider == "daytona")
    #expect(MachineEntry(id: "s1", label: "sandbox", target: "daytona:abc123").displayLabel == "sandbox · daytona")
    #expect(MachineEntry(id: "b", label: "busybox", target: "aghadge@10.0.0.115").sandboxProvider == nil)
    #expect(MachineEntry(id: "b", label: "box", target: "unknown:x").sandboxProvider == nil)
    #expect(MachineEntry(id: "b", label: "box", target: "daytona:").sandboxProvider == nil)
    #expect(MachineEntry(id: "b", label: "box", target: "boat:a/b").sandboxProvider == nil)
    #expect(MachineEntry(id: "b", label: "box").displayLabel == "box")
}








// A row's name and its right side share the width as the TUI's do: a long
// name cannot squeeze a branch away, nor a long branch the name.
@Test func rowWidthsShare() {
    #expect(rowWidths(name: 50, right: 40, room: 200) == (160, 40)) // both fit
    #expect(rowWidths(name: 300, right: 120, room: 200) == (120, 80)) // both cut: the right keeps 40%
    #expect(rowWidths(name: 300, right: 30, room: 200) == (170, 30)) // a short right side stays whole
    #expect(rowWidths(name: 100, right: 150, room: 200) == (100, 100)) // the name whole, the right what is left
    #expect(rowWidths(name: 10, right: 10, room: -5) == (0, 0)) // no room
}

// The app's + adds a workspace to ui.json as the TUI's does, leaving the
// rest of the file alone, so a running TUI merges it in by its id.
@Test func addingAWorkspace() throws {
    let ui = #"{"spaces":[{"name":"review","projects":["r1"]},{"id":"sabc","name":"x"}],"expanded":{"m:local":true},"tabs":[{"name":"t"}]}"#
    let out = try Workspace.adding(id: "snew", to: Data(ui.utf8))
    let obj = try #require(try JSONSerialization.jsonObject(with: out) as? [String: Any])
    let spaces = try #require(obj["spaces"] as? [[String: Any]])
    #expect(spaces.map { $0["id"] as? String } == ["w1", "sabc", "snew"]) // older ones named by place, as the TUI does
    #expect(spaces[0]["projects"] as? [String] == ["r1"] && spaces[2]["name"] == nil)
    #expect((obj["expanded"] as? [String: Bool]) == ["m:local": true] && (obj["tabs"] as? [Any])?.count == 1)
    let ws = Workspace.load(uiJSON: out)
    #expect(ws.count == 4 && ws[3].name == "" && ws[3].projects == [])
    // No file yet: just the one.
    #expect(Workspace.load(uiJSON: try Workspace.adding(name: "mine", to: nil)).map(\.name) == ["", "mine"])
    #expect(Workspace.load(uiJSON: try Workspace.adding(to: Data())).count == 2)
    // Not conch's: left alone.
    #expect(throws: ConchError.self) { try Workspace.adding(to: Data("[1,2]".utf8)) }
    #expect(throws: (any Error).self) { try Workspace.adding(to: Data("{half".utf8)) }
    let id = Workspace.newID()
    #expect(id.count == 13 && id.hasPrefix("s") && id != Workspace.newID())
}

// A row's right-click menu offers what the TUI's row menu does, for what
// the app can do itself, named by machine.
@Test func rowMenus() {
    var s = fixture()
    var p1 = s.pane("p1")!
    p1.cwd = "/src/api-feat"
    s.upsert(p1)
    let t = s.tree(machine: "box")
    let api = projects(t)[0]
    let titles = { (items: [RowMenuItem]) in items.map(\.title) }

    // An agent: open, rename, prompt, start beside it, its branch, close.
    let agent = api.children![0].children![0]
    let am = s.menu(for: agent, machine: "box")
    #expect(titles(am) == ["Open", "Rename…", "Prompt…", "Open Workbench", "", "Start an Agent Here", "New Terminal Here", "View Changes on feat", "", "Copy Pane ID (box:p1)", "Redraw", "Close Agent…"])
    #expect(am[3].action == .workbench(pane: "box|p1"))
    #expect(am[5].action == .startAgent(machine: "box", cwd: "/src/api-feat", inProject: true) && am[5].picksAgent)
    #expect(am[7].action == .changes(project: "box|r1", branch: "feat"))
    #expect(am.last?.action == .close(pane: "box|p1"))
    // A terminal: no prompt, a plain Close; one in no project starts things outside any.
    let cli = t.children!.first { $0.kind == .cli("box") }!
    let bm = s.menu(for: cli.children![0].children![0], machine: "box") // CLI → Terminals → bash
    #expect(!titles(bm).contains("Prompt…") && bm.last?.title == "Close")
    #expect(bm.first { $0.picksAgent }?.action == .startAgent(machine: "box", cwd: nil, inProject: false))
    // An exited agent is not prompted, and closes without asking.
    var gone = s.pane("p4")!
    gone.state = "exited"
    s.upsert(gone)
    let gm = s.menu(for: TreeNode(id: "pane:box|p4", kind: .agent("box|p4"), title: "codex"), machine: "box")
    #expect(!titles(gm).contains("Prompt…") && gm.last?.title == "Close")

    // A branch checked out: start there; one that is not: checked out first.
    // In a worktree of its own: removed (the worktree) or deleted (the branch).
    let feat = api.children![1].children![1]
    let fm = s.menu(for: feat, machine: "box")
    #expect(titles(fm) == ["View Changes", "Start an Agent on This Branch", "Open Terminal on This Branch", "New Task in Project…", "Show in Commit Graph",
                           "Agent Setup Here", "", "Copy Branch Name", "", "Remove Worktree…", "Delete Branch…"])
    #expect(fm[5].action == .agentSetup(project: "box|r1", dir: "/src/api-feat"))
    #expect(fm[4].action == .commits(project: "box|r1", branch: "feat"))
    #expect(fm[1].action == .startAgent(machine: "box", cwd: "/src/api-feat", inProject: true))
    #expect(fm[9].action == .removeWorktree(project: "box|r1", path: "/src/api-feat") && fm[10].action == .deleteBranch(project: "box|r1", branch: "feat"))
    // Not checked out: checked out in a worktree, then an agent (which
    // one is asked) or a terminal; no worktree to remove.
    let old = TreeNode(id: "b:box|r1:old", kind: .branch(project: "box|r1", name: "old", checkedOut: false), title: "old")
    let om = s.menu(for: old, machine: "box")
    #expect(titles(om) == ["View Changes", "Check Out and Start an Agent", "Check Out and Open Terminal", "New Task in Project…", "Show in Commit Graph", "", "Copy Branch Name", "", "Delete Branch…"])
    #expect(om[1].action == .checkOut(project: "box|r1", branch: "old", then: .agent) && om[1].picksAgent)
    #expect(om[2].action == .checkOut(project: "box|r1", branch: "old", then: .terminal) && !om[2].picksAgent)
    // Offline, nothing is checked out.
    #expect(!titles(s.menu(for: old, machine: "box", machineOnline: false)).contains { $0.hasPrefix("Check Out") })
    // The main checkout's branch, and the base, are never taken away; offline, nothing is.
    let mainRow = api.children![1].children![0]
    #expect(!titles(s.menu(for: mainRow, machine: "box")).contains("Delete Branch…"))
    var based = s
    var bp = s.project("r1")!
    bp.base = "old"
    based.upsert(bp)
    #expect(!titles(based.menu(for: old, machine: "box")).contains("Delete Branch…"))
    #expect(!titles(s.menu(for: feat, machine: "box", machineOnline: false)).contains { $0.hasPrefix("Remove") || $0.hasPrefix("Delete") })
    // A pull request with a web address opens; one with another scheme does not.
    var withPR = s
    var pp = s.project("r1")!
    pp.branches = pp.branches?.map { b in var b = b; if b.name == "feat" { b.pr = PRInfo(number: 7, url: "https://github.com/o/r/pull/7") }; return b }
    withPR.upsert(pp)
    #expect(withPR.menu(for: feat, machine: "box").contains { $0.action == .openURL("https://github.com/o/r/pull/7") })
    pp.branches = pp.branches?.map { b in var b = b; b.pr?.url = "file:///etc/passwd"; return b }
    withPR.upsert(pp)
    #expect(!withPR.menu(for: feat, machine: "box").contains { $0.title == "Open Pull Request" })

    // A project, a machine, the Workspace row.
    let pm = s.menu(for: api, machine: "box")
    #expect(pm[0].action == .newTask(project: "box|r1") && pm[1].action == .startAgent(machine: "box", cwd: "/src/api", inProject: true))
    #expect(pm.contains { $0.action == .copy("/src/api") } && pm.last?.action == .removeProject(project: "box|r1"))
    #expect(pm.contains { $0.action == .commits(project: "box|r1", branch: nil) })
    // A folder that is not a repository has no commits to graph.
    var plain = s
    var np = s.project("r1")!
    np.git = false
    plain.upsert(np)
    #expect(!plain.menu(for: api, machine: "box").contains { if case .commits = $0.action { return true }; return false })
    #expect(s.menu(for: t, machine: "box").map(\.action) == [.startAgent(machine: "box", cwd: nil, inProject: false), .newTerminal(machine: "box", cwd: nil, inProject: false),
                                                             .broadcast(.machine("box")), .divider, .addProject(machine: "box"), .addMachine, .newSandbox,
                                                             .skillsSettings(machine: "box"), .divider, .reconnect(machine: "box"), .reloadServer(machine: "box"),
                                                             .upgrade(machine: "box"), .removeMachine(machine: "box")])
    // This computer is neither upgraded nor removed from here; its CLI
    // group carries none of a machine's own.
    let lm = s.menu(for: s.tree(), machine: "local").map(\.action)
    #expect(lm.contains(.reloadServer(machine: "local")) && lm.contains(.reconnect(machine: "local")))
    #expect(!lm.contains(.upgrade(machine: "local")) && !lm.contains(.removeMachine(machine: "local")))
    #expect(!s.menu(for: t.children!.first { $0.kind == .cli("box") }!, machine: "box").map(\.action).contains(.reconnect(machine: "box")))
    // This computer also offers ssh to a host, as the TUI's H; its CLI group too.
    let local = s.tree()
    #expect(s.menu(for: local, machine: "local").map(\.action).contains(.sshToHost))
    #expect(s.menu(for: local.children!.first { $0.kind == .cli("local") }!, machine: "local").map(\.action).contains(.sshToHost))
    #expect(!s.menu(for: t.children!.first { $0.kind == .cli("box") }!, machine: "box").map(\.action).contains(.sshToHost))
    // Offline: nothing that starts anything; a pane can still be opened or closed.
    // Adding another needs no connection here; an offline machine is
    // reconnected, upgraded or removed, never reloaded.
    #expect(s.menu(for: t, machine: "box", machineOnline: false).map(\.action) == [.addMachine, .newSandbox, .divider, .reconnect(machine: "box"),
                                                                                   .upgrade(machine: "box"), .removeMachine(machine: "box")])
    #expect(s.menu(for: api, machine: "box", machineOnline: false).isEmpty)
    #expect(titles(s.menu(for: agent, machine: "box", machineOnline: false)) == ["Open", "Rename…", "Prompt…", "Open Workbench", "View Changes on feat", "", "Copy Pane ID (box:p1)", "Close Agent…"])
    // A section offers a broadcast to those in it, offline nothing; a pane
    // gone from the snapshot has no menu.
    #expect(s.menu(for: api.children![0], machine: "box").map(\.action) == [.broadcast(.section(project: "box|r1", agents: true))])
    #expect(s.menu(for: api.children![0], machine: "box", machineOnline: false).isEmpty)
    #expect(s.menu(for: TreeNode(id: "x", kind: .agent("box|p99"), title: "x"), machine: "box").isEmpty)
}

// A project's and a machine's buttons: + for what the row is most often
// for, an agent or a terminal started there, and the menu — each also on
// the right-click menu; offline, nothing that starts anything.
@Test func rowButtons() {
    let s = fixture()
    let t = s.tree(machine: "box")
    let api = projects(t)[0]
    let pb = try! #require(s.rowButtons(for: api, machine: "box"))
    #expect(pb.primary?.action == .newTask(project: "box|r1") && pb.primary?.title == "New Task…")
    #expect(pb.start("codex") == .startAgent(machine: "box", cwd: "/src/api", inProject: true))
    #expect(pb.start(nil) == .newTerminal(machine: "box", cwd: "/src/api", inProject: true))
    let menu = s.menu(for: api, machine: "box").map(\.action)
    #expect(menu.contains(pb.primary!.action) && menu.contains(pb.start("codex")!) && menu.contains(pb.start(nil)!))
    // A folder that is not a repository: its task is an agent with a prompt.
    var plain = s
    var np = s.project("r1")!
    np.git = false
    plain.upsert(np)
    #expect(plain.rowButtons(for: api, machine: "box")?.primary?.title == "New Task (an Agent with a Prompt, Here)…")
    // A machine: a project added there, an agent in its home, outside any project.
    let mb = try! #require(s.rowButtons(for: t, machine: "box"))
    #expect(mb.primary?.action == .addProject(machine: "box"))
    #expect(mb.start("claude") == .startAgent(machine: "box", cwd: nil, inProject: false) && mb.start(nil) == .newTerminal(machine: "box", cwd: nil, inProject: false))
    let mm = s.menu(for: t, machine: "box").map(\.action)
    #expect(mm.contains(mb.primary!.action) && mm.contains(mb.start("claude")!))
    // Offline: a machine keeps only its menu (reconnect, upgrade); a project shows none.
    #expect(s.rowButtons(for: t, machine: "box", machineOnline: false) == RowButtons())
    #expect(RowButtons().start(nil) == nil)
    #expect(s.rowButtons(for: api, machine: "box", machineOnline: false) == nil)
    // Nothing on other rows, nor on a project gone from the snapshot.
    #expect(s.rowButtons(for: api.children![0], machine: "box") == nil)
    #expect(s.rowButtons(for: TreeNode(id: "x", kind: .project("box|r9"), title: "x"), machine: "box") == nil)
    // Reveal in Finder only for this Mac's folders.
    #expect(!s.menu(for: api, machine: "box").contains { if case .reveal = $0.action { return true }; return false })
    let lt = s.tree()
    let lapi = projects(lt)[0]
    let lm = s.menu(for: lapi, machine: "local")
    let copy = try! #require(lm.firstIndex { $0.title == "Copy Path" })
    #expect(lm[copy + 1] == RowMenuItem("Reveal in Finder", .reveal("/src/api")))
}

// Every row knows its machine, which is where its menu acts.
@Test func rowMachines() {
    let t = fixture().tree(machine: "box")
    var all: [TreeNode] = []
    func walk(_ n: TreeNode) { all.append(n); n.children?.forEach(walk) }
    walk(t)
    #expect(all.count > 8 && all.allSatisfy { $0.machine == "box" })
    #expect(AgentAvailability(name: "claude", label: "Claude Code").title == "Claude Code" && AgentAvailability(name: "pi").title == "pi")
    let st = try? conchDecoder().decode(AgentStatusList.self, from: Data(#"{"agents":[{"name":"claude","label":"Claude Code","installed":true,"tier":"supported"},{"name":"amp","installed":false}]}"#.utf8))
    #expect(st?.agents?.filter(\.installed).map(\.name) == ["claude"])
}

// A terminal's header shows its checkout's port: the worktree its folder
// is in, the deepest; none for a checkout given no port.
@Test func portOfAPane() {
    var s = fixture()
    s.projects[0].worktrees = [WorktreeInfo(path: "/src/api", branch: "main", main: true, port: 4310),
                               WorktreeInfo(path: "/src/api/nested", branch: "feat", port: 4320),
                               WorktreeInfo(path: "/src/other", branch: "x")]
    var p = PaneInfo(id: "p9", name: "dev-server", projectID: "r1", cwd: "/src/api/cmd")
    #expect(s.port(of: p) == 4310)
    p.cwd = "/src/api/nested/web"
    #expect(s.port(of: p) == 4320)
    p.cwd = "/src/api-other" // a prefix of the name is not inside it
    #expect(s.port(of: p) == nil)
    p.cwd = "/src/other"
    #expect(s.port(of: p) == nil) // no port given yet
    p.cwd = nil
    #expect(s.port(of: p) == nil)
    let wt = try? conchDecoder().decode(WorktreeInfo.self, from: Data(#"{"path":"/x","branch":"b","port":4317}"#.utf8))
    #expect(wt?.port == 4317)
}

// A folded machine lists its agents once each, in order, running ones only.
@Test func foldedMachineAgents() {
    var s = fixture()
    #expect(s.agentNames() == ["claude", "codex"])
    s.upsert(PaneInfo(id: "p7", name: "claude", agent: AgentStatus(name: "claude", state: .idle)))
    s.upsert(PaneInfo(id: "p8", name: "gemini", state: "exited", agent: AgentStatus(name: "gemini", state: .done)))
    #expect(s.agentNames() == ["claude", "codex"])
    let review = Workspace(name: "r", projects: [], panes: ["local|p4"])
    #expect(s.agentNames(in: review) == ["codex"] && Snapshot().agentNames().isEmpty)
}

// Files found become palette items that say where they are, and open on
// their own machine.
@Test func filesInThePalette() throws {
    let found = try conchDecoder().decode(FindResult.self, from: Data(#"{"root":"/src/api","paths":["internal/http/health.go","README.md"],"truncated":true}"#.utf8))
    let items = fileItems(found, machine: "box", project: "api", label: "busybox")
    #expect(items.map(\.title) == ["health.go", "README.md"])
    #expect(items.map(\.detail) == ["api · internal/http · busybox", "api · busybox"])
    #expect(items[0].action == .file(machine: "box", root: "/src/api", path: "internal/http/health.go") && items[0].kind == "file")
    #expect(fileItems(FindResult(root: "/x", paths: nil), machine: "local", project: "x").isEmpty)
}

@Test func sidebarWidths() {
    #expect(clampSidebar(300) == 300 && clampSidebar(10) == 200 && clampSidebar(5000) == 560 && clampSidebar(.nan) == sidebarDefault && sidebarDefault == 260 && sidebarRange.contains(sidebarDefault))
}

// conch's [ui] settings as the app reads them: a key of [ui] and no other.
@Test func uiSettings() {
    #expect(uiSetting("icons", in: "[ui]\ntheme = \"nord\"\n  icons = \"nerd\"\n") == "nerd")
    #expect(uiSetting("icons", in: "[files]\nicons = \"nerd\"\n") == nil)
    #expect(uiSetting("icons", in: "[ui]\nicons_size = \"x\"\n") == nil)
    #expect(uiSetting("icons", in: nil) == nil)
}

// An agent's tokens come off the wire, missing fields as zero.
@Test func tokensDecode() {
    let a = try? conchDecoder().decode(AgentStatus.self, from: Data(#"{"name":"claude","state":"idle","tokens":{"output":12,"cost_usd":1.5}}"#.utf8))
    #expect(a?.tokens == Tokens(output: 12, costUSD: 1.5))
}

// Each agent's dot is its own colour; one conch has none for is muted.
@Test func agentColors() {
    #expect(agentColor("claude") == RGB("#D97757") && agentColor("mine") == nil && agentColor(nil) == nil)
    let names = ["claude", "codex", "gemini", "opencode", "devin", "copilot", "cline", "qwen", "goose", "aider", "amp", "cursor", "grok", "kilo", "pi",
                 "kiro", "crush", "droid", "kimi", "vibe", "antigravity", "auggie", "continue"]
    #expect(Set(names.compactMap { agentColor($0)?.hex }).count == names.count)
}

// The machine and project rows count working, waiting and done.
@Test func treeCounts() {
    var s = fixture()
    s.upsert(PaneInfo(id: "p9", name: "gemini", agent: AgentStatus(name: "gemini", state: .done), projectID: "r1"))
    let t = s.tree()
    #expect(t.badge == "⠋1 ⚑1 ✓1" && projects(t)[0].badge == "⠋1 ⚑1 ✓1")
}

// A tab's panes are laid out as the mock lays them out.
@Test func arrangedSplits() {
    #expect(SplitNode.arranged([]) == nil)
    #expect(SplitNode.arranged(["a"]) == .leaf("a"))
    #expect(SplitNode.arranged(["a", "b"]) == .split(.horizontal, [.leaf("a"), .leaf("b")]))
    #expect(SplitNode.arranged(["a", "b", "c"]) == .split(.horizontal, [.leaf("a"), .split(.vertical, [.leaf("b"), .leaf("c")])]))
    #expect(SplitNode.arranged(["a", "b", "c", "d", "e"]) == .split(.horizontal, [.split(.vertical, [.leaf("a"), .leaf("b"), .leaf("c")]),
                                                                                     .split(.vertical, [.leaf("d"), .leaf("e")])]))
    #expect(SplitNode.arranged(["a", "b", "c", "d", "e"])?.panes == ["a", "b", "c", "d", "e"])
}

// The window opens on the TUI's tabs: only live panes, none twice, the
// TUI's active tab shown and its keyboard's pane focused in its tab.
@Test func adoptTheTUIsTabs() throws {
    let json = #"{"client":"tui","focus":"p3","tabs":[{"name":"one","panes":["p1"]},{"panes":["p2","p3","p9"],"active":true},{"panes":["p9"]},{"panes":["p1","p4"]}],"at":"2026-11-01T12:00:00Z"}"#
    let v = try conchDecoder().decode(ViewState.self, from: Data(json.utf8))
    var l = Layout()
    l.adopt(v, machine: "local", alive: ["local|p1", "local|p2", "local|p3", "local|p4"])
    #expect(l.tabs.map(\.root.panes) == [["local|p1"], ["local|p2", "local|p3"], ["local|p4"]]) // p9 gone, p1 shown once
    #expect(l.active == 1 && l.tabs[1].focused == "local|p3" && l.tabs[0].focused == "local|p1")

    // Another machine's tabs come after, and do not move the window.
    l.adopt(ViewState(tabs: [ViewTab(panes: ["p1"], active: true)]), machine: "box", alive: ["box|p1"])
    #expect(l.tabs.count == 4 && l.tabs[3].root == .leaf("box|p1") && l.active == 1)
    // Nothing alive, or nothing at all: nothing added.
    l.adopt(ViewState(tabs: [ViewTab(panes: ["p7"])]), machine: "local", alive: [])
    l.adopt(ViewState(), machine: "local", alive: ["local|p1"])
    #expect(l.tabs.count == 4)
    // A pane the window already shows stays where it is.
    var mine = Layout()
    mine.open("local|p2")
    mine.adopt(v, machine: "local", alive: ["local|p1", "local|p2", "local|p3"])
    #expect(mine.tabs.map(\.root.panes) == [["local|p2"], ["local|p1"], ["local|p3"]] && mine.active == 0)
}

// Every window a plan reported, under its own name, or the three every
// server sends; and what each is called.
@Test func planWindows() throws {
    let json = #"{"limits":[{"agent":"claude","five_hour":{"used_pct":41,"resets_at":"2026-11-01T23:00:00Z"},"week":{"used_pct":17},"windows":[{"key":"five_hour","used_pct":41},{"key":"seven_day","used_pct":17},{"key":"seven_day_opus","used_pct":3,"resets_at":"2026-11-05T00:00:00Z"}],"at":"2026-11-01T21:00:00Z"},{"agent":"codex","five_hour":{"used_pct":5},"spend":{"used_pct":60}}]}"#
    let l = try conchDecoder().decode(AgentLimitsResult.self, from: Data(json.utf8)).limits ?? []
    #expect(l[0].allWindows.map(\.key) == ["five_hour", "seven_day", "seven_day_opus"] && l[0].allWindows[2].resetsAt != nil)
    #expect(l[0].fiveHour?.resetsAt != nil && l[0].at != nil)
    #expect(l[1].allWindows.map(\.key) == ["five_hour", "spend_limit"]) // an older server's three
    #expect(PlanLimits(agent: "x").allWindows.isEmpty)
    #expect(["five_hour", "seven_day", "seven_day_opus", "spend_limit", "monthly_tokens"].map(PlanLimits.label)
            == ["5 hours", "7 days", "7 days · opus", "Spend", "monthly tokens"])
}

// ps read as the TUI reads it: each field, comm with spaces, bad lines skipped.
@Test func readingPS() {
    let out = """
      1     0  12345 1-02:03:04.50 /sbin/launchd
    200     1   2048     0:01.25 conch server
    201   200    512    01:00 /bin/zsh -l
    bad line
    202   200   x      0:00.00 nope
    """
    let p = parsePS(out)
    #expect(p.count == 3 && p[200]?.comm == "conch server" && p[200]?.cpuSeconds == 1.25 && p[201]?.ppid == 200)
    let day = 93784.5 // a day, two hours, three minutes, 4.5 seconds
    #expect(p[1]?.cpuSeconds == day)
    #expect(parseCPUTime("12:34") == 754 && parseCPUTime("1:00:00") == 3600 && parseCPUTime("x") == nil)
    #expect(parseCPUTime("1:2:3:4") == nil && parseCPUTime("-1:00") == nil && parseCPUTime("1-") == nil)
    #expect(parsePS("").isEmpty)
}

// The monitor's lines, as the TUI's box: this window, the server alone (its
// panes are theirs), "Panes (n)" adding them up, each pane indented and
// largest first, and the total; CPU unknown until a second sample.
@Test func resourceLines() {
    func proc(_ pid: Int, _ ppid: Int, _ rss: Int64, _ cpu: Double, _ comm: String = "x") -> Proc {
        Proc(pid: pid, ppid: ppid, rssKiB: rss, cpuSeconds: cpu, comm: comm)
    }
    let t0 = Date(timeIntervalSince1970: 1000)
    let prev = ProcSample(at: t0, procs: [10: proc(10, 1, 100, 1), 20: proc(20, 1, 200, 5), 21: proc(21, 20, 50, 0, "zsh"),
                                           22: proc(22, 21, 1000, 10, "claude"), 23: proc(23, 20, 10, 0, "zsh")])
    var now = prev.procs
    now[22] = proc(22, 21, 1000, 11, "claude") // one CPU second in two: 50%
    now[20] = proc(20, 1, 200, 5.2)
    let cur = ProcSample(at: t0.addingTimeInterval(2), procs: now)
    let r = resourceRows(prev: prev, cur: cur, app: ("This window", 10), server: 20,
                         panes: [("zsh", 23), ("claude", 21), ("gone", 99)])
    #expect(r.rows.map(\.name) == ["This window", "Server · pid 20", "Panes (2)", "claude", "zsh"])
    #expect(r.rows.map(\.indent) == [false, false, false, true, true])
    #expect(r.rows[1].rssKiB == 200 && abs((r.rows[1].cpuPct ?? 0) - 10) < 0.001) // the server alone
    #expect(r.rows[2].rssKiB == 1060 && abs((r.rows[2].cpuPct ?? 0) - 50) < 0.001)
    #expect(r.rows[3].rssKiB == 1050)
    let total: Int64 = 1360
    #expect(r.total.name == "Total" && r.total.rssKiB == total)
    // One sample: memory, CPU not yet known.
    let first = resourceRows(prev: nil, cur: cur, app: ("w", 10), server: nil, panes: [("zsh", 23)])
    #expect(first.rows.map(\.name) == ["w", "Panes (1)", "zsh"] && first.rows.allSatisfy { $0.cpuPct == nil } && first.total.cpuPct == nil)
    // Past `most`, the rest in one line — but never a lone "1 more".
    var many: [Int: Proc] = [1: proc(1, 0, 1, 0)]
    for i in 0..<5 { many[100 + i] = proc(100 + i, 1, Int64(10 * (i + 1)), 0) }
    let m = resourceRows(prev: nil, cur: ProcSample(at: t0, procs: many), app: ("app", 999), server: nil,
                         panes: (0..<5).map { ("p\($0)", 100 + $0) }, most: 2)
    let rest: Int64 = 60
    #expect(m.rows.map(\.name) == ["app", "Panes (5)", "p4", "p3", "3 more"] && m.rows[4].rssKiB == rest && m.rows[4].indent)
    let four = resourceRows(prev: nil, cur: ProcSample(at: t0, procs: many), app: ("app", 999), server: nil,
                            panes: (0..<3).map { ("p\($0)", 100 + $0) }, most: 2)
    #expect(four.rows.map(\.name) == ["app", "Panes (3)", "p2", "p1", "p0"])
    #expect(formatMemory(812) == "812 KB" && formatMemory(41 * 1024 + 600) == "42 MB" && formatMemory(Int64(1.5 * 1024 * 1024)) == "1.5 GB")
    #expect(cpuLevel(10) == .fine && cpuLevel(80) == .busy && cpuLevel(250) == .hot)
    #expect(cpuCells(0) == 0 && cpuCells(34) == 3 && cpuCells(100) == 10 && cpuCells(300) == 10 && cpuCells(-5) == 0)
}

@Test func settingsPageAddress() {
    #expect(settingsPageURL("conch settings: http://127.0.0.1:5123/#t=abc")?.absoluteString == "http://127.0.0.1:5123/#t=abc")
    #expect(settingsPageURL("Editing /x/config.toml.") == nil && settingsPageURL("") == nil)
}

// Agents are marked as [ui] icons says; the TUI's glyphs under "nerd".
@Test func agentMarksFollowIcons() {
    #expect(IconMode(setting: "nerd") == .nerd && IconMode(setting: " OFF ") == .off && IconMode(setting: nil) == .text && IconMode(setting: "x") == .text)
    #expect(AgentMark.of("claude") == AgentMark(glyph: "\u{f069}", symbol: "asterisk") && AgentMark.of("claude").glyphNeedsNerdFont)
    #expect(AgentMark.of("pi").glyph == "π" && !AgentMark.of("pi").glyphNeedsNerdFont)
    #expect(AgentMark.of("mine").glyph == "\u{f2db}" && AgentMark.of(nil) == AgentMark.of("mine"))
    let names = ["claude", "codex", "gemini", "opencode", "devin", "copilot", "cline", "qwen", "goose", "aider", "amp", "cursor", "grok", "kilo", "pi",
                 "kiro", "crush", "droid", "kimi", "vibe", "antigravity", "auggie", "continue"]
    #expect(Set(names.map { AgentMark.of($0).glyph }).count == names.count)
}

// A file's stamp changes when it is written, and is empty for none.
@Test func fileStamps() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let f = dir.appendingPathComponent("config.toml").path
    #expect(fileStamp(f) == "")
    try "[ui]\ntheme = \"conch\"\n".write(toFile: f, atomically: true, encoding: .utf8)
    let first = fileStamp(f)
    try "[ui]\ntheme = \"night-owl\"\n".write(toFile: f, atomically: true, encoding: .utf8)
    #expect(!first.isEmpty && fileStamp(f) != first) // a different size, at the least
}

// Workspaces isolated as the TUI's are: the first has what it was given
// and whatever no later one claims; a later one only its own; a helper
// follows the agent that started it.
@Test func workspaceIsolation() throws {
    var s = fixture() // api (r1): p1, p2, p4; loose: p3
    s.upsert(PaneInfo(id: "p5", name: "zsh")) // loose, claimed by nobody
    var helper = PaneInfo(id: "p6", name: "helper", agent: AgentStatus(name: "codex", state: .working))
    helper.createdBy = "p3"
    s.upsert(helper)
    let ui = #"{"spaces":[{"id":"sA","panes":["local|p3"]}],"first_space":{"projects":[]}}"#
    let ws = Workspace.load(uiJSON: Data(ui.utf8))
    // The first: api (no one claims it) and p5; not p3, nor the helper p3 started.
    #expect(Set(s.shown(in: ws[0]).map(\.id)) == ["p1", "p2", "p4", "p5"])
    // The later one: p3 and its helper, nothing else.
    #expect(Set(s.shown(in: ws[1]).map(\.id)) == ["p3", "p6"])
    #expect(s.shown(in: nil).count == 6 && s.shown(in: .everything).count == 6)
    // A project both have shows in both.
    let both = #"{"spaces":[{"id":"sA","projects":["r1"]}],"first_space":{"projects":["r1"]}}"#
    let wb = Workspace.load(uiJSON: Data(both.utf8))
    #expect(s.shown(in: wb[0]).contains { $0.id == "p1" } && s.shown(in: wb[1]).contains { $0.id == "p1" })
    // Another machine's panes are named with its machine.
    let remote = Workspace.load(uiJSON: Data(#"{"spaces":[{"id":"sB","panes":["box|p3"]}]}"#.utf8))
    #expect(s.shown(in: remote[1], machine: "box").map(\.id) == ["p3", "p6"] && s.shown(in: remote[1]).isEmpty)
    #expect(s.inbox(in: remote[1], machine: "box") == (0, 0))
    #expect(activeWorkspace(uiJSON: Data(#"{"active_space":2}"#.utf8)) == 2 && activeWorkspace(uiJSON: nil) == 0)
}

// Closing a workspace decides about what it alone shows, as the TUI's
// spaceOnlyPanes: not a pane another workspace shows too, and every pane
// of its own projects, started there or not.
@Test func workspaceOnlyShown() {
    var s = fixture() // api (r1): p1, p2, p4; loose: p3
    var helper = PaneInfo(id: "p6", name: "helper", agent: AgentStatus(name: "codex", state: .working))
    helper.createdBy = "p1"
    s.upsert(helper)
    // sA has api; sB has p3, started in it.
    let ui = #"{"spaces":[{"id":"sA","projects":["r1"]},{"id":"sB","panes":["local|p3"]}],"first_space":{}}"#
    let ws = Workspace.load(uiJSON: Data(ui.utf8))
    // sA: api's panes and the helper an agent there started — none of them listed in its panes.
    #expect(Set(s.onlyShown(by: 1, of: ws).map(\.id)) == ["p1", "p2", "p4", "p6"])
    #expect(Set(s.onlyShown(by: 2, of: ws).map(\.id)) == ["p3"])
    // The same project in two workspaces: closing either ends none of it.
    let both = Workspace.load(uiJSON: Data(#"{"spaces":[{"id":"sA","projects":["r1"]},{"id":"sB","projects":["r1"],"panes":["local|p3"]}]}"#.utf8))
    #expect(s.onlyShown(by: 1, of: both).isEmpty)
    #expect(s.onlyShown(by: 2, of: both).map(\.id) == ["p3"])
    // A pane listed in a workspace but in a project the first also has: kept.
    let shared = Workspace.load(uiJSON: Data(#"{"spaces":[{"id":"sA","panes":["local|p1"]}],"first_space":{"projects":["r1"]}}"#.utf8))
    #expect(s.onlyShown(by: 1, of: shared).isEmpty)
    // The first is never closed; out of range is nothing.
    #expect(s.onlyShown(by: 0, of: ws).isEmpty && s.onlyShown(by: 3, of: ws).isEmpty && s.onlyShown(by: 1, of: []).isEmpty)
    // Another machine's panes are named with its machine.
    let remote = Workspace.load(uiJSON: Data(#"{"spaces":[{"id":"sB","panes":["box|p3"]}]}"#.utf8))
    #expect(s.onlyShown(by: 1, of: remote, machine: "box").map(\.id) == ["p3"] && s.onlyShown(by: 1, of: remote).isEmpty)
}

// A pane started in a workspace is put in it in ui.json, and nothing else
// changes; an unknown workspace or a file without any is said.
@Test func addingAPaneToAWorkspace() throws {
    let ui = #"{"spaces":[{"name":"old"},{"id":"sA","panes":["local|p1"]}],"tabs":[{"name":"t"}]}"#
    let out = try Workspace.addingPane("box|p7", to: "sA", in: Data(ui.utf8))
    let ws = Workspace.load(uiJSON: out)
    #expect(ws[2].panes == ["local|p1", "box|p7"] && ws[1].id == "w1")
    let again = try Workspace.addingPane("box|p7", to: "sA", in: out)
    #expect(Workspace.load(uiJSON: again)[2].panes.count == 2) // once
    #expect(try Workspace.addingPane("local|p2", to: "w1", in: out).count > 0) // an old one by its place
    #expect(throws: ConchError.self) { try Workspace.addingPane("local|p2", to: "nope", in: out) }
    #expect(throws: ConchError.self) { try Workspace.addingPane("local|p2", to: "sA", in: nil) }
    #expect(throws: ConchError.self) { try Workspace.addingPane("local|p2", to: "sA", in: Data("{}".utf8)) }
}

// The sidebar's rows walked as the keyboard walks them: only what is on
// screen, stepping and stopping at the ends, climbing to a parent.
@Test func treeNavigation() {
    let t = fixture().tree()
    let api = projects(t)[0]
    var open: Set<String> = [t.id, "ws:local", api.id, api.children![0].id] // machine, Workspace, project, Agents
    let nav = TreeNav([t], isOpen: { open.contains($0.id) })
    #expect(nav.rows.map(\.title) == ["local", "Workspace", "api", "Agents", "Add health check", "codex", "Branches", "Worktrees", "Terminals", "Files", "CLI"])
    #expect(nav.step(from: nil, by: 1) == t.id)
    #expect(nav.step(from: t.id, by: -1) == t.id) // kept at the top
    #expect(nav.step(from: "pane:local|p1", by: 1) == "pane:local|p4")
    #expect(nav.step(from: nav.rows.last!.id, by: 5) == nav.rows.last!.id)
    #expect(nav.step(from: "gone", by: 1) == t.id) // folded away: the first
    #expect(nav.parent(of: "pane:local|p1") == api.children![0].id && nav.parent(of: t.id) == nil)
    #expect(nav.firstChild(of: api.id) == api.children![0].id)
    #expect(nav.firstChild(of: api.children![1].id) == nil) // Branches is folded
    #expect(nav.row("pane:local|p4")?.title == "codex" && nav.row(nil) == nil)
    open.remove(api.id)
    #expect(TreeNav([t], isOpen: { open.contains($0.id) }).rows.map(\.title) == ["local", "Workspace", "api", "CLI"])
    #expect(TreeNav([], isOpen: { _ in true }).step(from: nil, by: 1) == nil)
}

// Keys as the TUI's tree reads them; anything with ⌘, ⌃ or ⌥ is the menus'.
@Test func treeKeys() {
    #expect(TreeKey(keyCode: 126, characters: nil, modified: false) == .up)
    #expect(TreeKey(keyCode: 36, characters: "\r", modified: false) == .open)
    #expect(TreeKey(keyCode: 49, characters: " ", modified: false) == .fold)
    #expect(TreeKey(keyCode: 0, characters: "t", modified: false) == .task)
    #expect(TreeKey(keyCode: 0, characters: "j", modified: false) == .down)
    #expect(TreeKey(keyCode: 0, characters: "x", modified: false) == .close)
    #expect(TreeKey(keyCode: 0, characters: "t", modified: true) == nil)
    #expect(TreeKey(keyCode: 0, characters: "q", modified: false) == nil)
}

// A workspace is named in ui.json as the TUI keeps names: the first's in
// first_space, the others' in their entry; empty numbers it again; the
// rest of the file is left as it was.
@Test func namingWorkspaces() throws {
    let ui = #"{"spaces":[{"projects":["r1"]},{"id":"sB","name":"old"}],"first_space":{"projects":["r2"]},"tabs":[{"name":"t"}]}"#
    var out = try Workspace.renaming("first", to: " main ", in: Data(ui.utf8))
    out = try Workspace.renaming("w1", to: "review", in: out)
    out = try Workspace.renaming("sB", to: "", in: out)
    let ws = Workspace.load(uiJSON: out)
    #expect(ws.map(\.name) == ["main", "review", ""])
    #expect(ws.enumerated().map { Workspace.label($0.offset, $0.element) } == ["1 main", "2 review", "3"])
    #expect(ws[0].projects == ["r2"] && ws[1].projects == ["r1"] && ws[1].id == "w1") // what each holds kept
    let obj = try #require(try JSONSerialization.jsonObject(with: out) as? [String: Any])
    #expect((obj["tabs"] as? [Any])?.count == 1)
    // The first named with no others yet, and from no file at all.
    #expect(Workspace.load(uiJSON: try Workspace.renaming("first", to: "solo", in: nil)).map(\.name) == ["solo"])
    #expect(throws: ConchError.self) { try Workspace.renaming("nope", to: "x", in: Data(ui.utf8)) }
    #expect(throws: ConchError.self) { try Workspace.renaming("first", to: "x", in: Data("[1]".utf8)) }
}

// The spinner turns through the TUI's frames at its pace, the same frame
// for every view at one moment.
@Test func spinnerFrames() {
    let t0 = Date(timeIntervalSinceReferenceDate: 0)
    #expect(spinnerFrame(at: t0) == "⠋")
    #expect(spinnerFrame(at: t0.addingTimeInterval(0.13)) == "⠙")
    #expect(spinnerFrame(at: t0.addingTimeInterval(0.12 * 10 + 0.01)) == "⠋") // round again
    #expect(spinnerFrame(at: t0.addingTimeInterval(-0.05)) == "⠏") // before the reference, still a frame
    #expect(spinnerFrames.count == 10 && spinnerInterval == 0.12)
}

// Every spinner ticks from one epoch, so their ticks fall together (one
// layout for all of them) and each tick lands on the next frame, none
// skipped or shown twice.
@Test func spinnersShareOneClock() {
    for k in 0..<25 {
        let tick = spinnerEpoch.addingTimeInterval(Double(k) * spinnerInterval + 0.001)
        #expect(spinnerFrame(at: tick) == spinnerFrames[k % spinnerFrames.count], "tick \(k)")
    }
}

// An ssh session is told as the TUI tells one: no agent, and ssh the program.
@Test func sshPanes() throws {
    let json = #"{"panes":[{"id":"p1","name":"ssh","state":"running","command":["/usr/bin/ssh","-t","--","me@box"]},{"id":"p2","name":"zsh","state":"running","command":["/bin/zsh","-l"]},{"id":"p3","name":"claude","state":"running","command":["ssh"],"agent":{"name":"claude","state":"idle"}},{"id":"p4","name":"x","state":"running"}]}"#
    let panes = try conchDecoder().decode(PaneList.self, from: Data(json.utf8)).panes
    #expect(panes.map(\.isSSH) == [true, false, false, false])
    // A session to a host, and a host saved, draw a screen: the globe is
    // the browser's, and the server a machine's row, and an ssh row in
    // the CLI group read as either (#154).
    #expect(panes.map(\.iconName) == ["monitor", "terminal", "terminal", "terminal"])
    #expect(sshHostIcon == "monitor" && sshHostIcon != browserIcon && sshHostIcon != "server")
    #expect(LucideIcons.all[sshHostIcon] != nil && sfSymbols[sshHostIcon] != nil && tileColors[sshHostIcon] != nil)
}

// The Workspace row: its machine, and a new task in each of its projects.
@Test func workspaceRow() {
    let s = fixture()
    let w = s.tree(machine: "box").children![0]
    #expect(w.kind == .workspace("box") && w.machine == "box")
    #expect(s.menu(for: w, machine: "box").map(\.action) == [.addProject(machine: "box"), .broadcast(.machine("box")), .divider, .newTask(project: "box|r1"), .divider, .collapseProjects(machine: "box")])
    #expect(s.menu(for: w, machine: "box", machineOnline: false).isEmpty)
    #expect(Snapshot(panes: s.panes).tree().children?.map(\.title) == ["CLI"]) // no projects, no Workspace row
}

// SVG paths as Lucide writes them: absolute and relative, implicit lines
// after a move, numbers run together, arcs ending exactly where they say.
@Test func svgPaths() {
    func end(_ ops: [PathOp]) -> CGPoint? {
        switch ops.last {
        case .move(let p)?, .line(let p)?: return p
        case .cubic(_, _, let p)?, .quad(_, let p)?: return p
        default: return nil
        }
    }
    #expect(parseSVGPath("M4 17 10 11 4 5") == [.move(CGPoint(x: 4, y: 17)), .line(CGPoint(x: 10, y: 11)), .line(CGPoint(x: 4, y: 5))])
    #expect(parseSVGPath("m7 11 2-2-2-2") == [.move(CGPoint(x: 7, y: 11)), .line(CGPoint(x: 9, y: 9)), .line(CGPoint(x: 7, y: 7))])
    #expect(parseSVGPath("M3 3v5h5") == [.move(CGPoint(x: 3, y: 3)), .line(CGPoint(x: 3, y: 8)), .line(CGPoint(x: 8, y: 8))])
    #expect(parseSVGPath("M1.5.5L-.5 1e1") == [.move(CGPoint(x: 1.5, y: 0.5)), .line(CGPoint(x: -0.5, y: 10))])
    #expect(parseSVGPath("M0 0h2Z").last == .close)
    // A quarter arc ends where it says, and stays on its circle.
    let arc = parseSVGPath("M18 9a9 9 0 0 1-9 9")
    let e = end(arc)!
    #expect(abs(e.x - 9) < 1e-6 && abs(e.y - 18) < 1e-6)
    if case .cubic(_, _, let p) = arc[1] { #expect(abs(hypot(p.x - 9, p.y - 9) - 9) < 0.01) }
    // Flags written together ("0 01"), and a full circle made of two arcs.
    #expect(end(parseSVGPath("M0 0a1 1 0 01 2 0")) == CGPoint(x: 2, y: 0))
    let circle = parseSVGPath(svgCircle(12, 12, 3))
    #expect(end(circle) == CGPoint(x: 9, y: 12) && circle.count > 2)
    // Smooth curves mirror the last control point.
    let s = parseSVGPath("M0 0C1 1 2 1 3 0S5 -1 6 0")
    if case .cubic(let c1, _, _) = s[2] { #expect(c1 == CGPoint(x: 4, y: -1)) }
    // Junk ends the path where it is, rather than failing it.
    #expect(parseSVGPath("M1 1L2 2X3 3").count == 2 && parseSVGPath("").isEmpty)
    #expect(parseSVGPath(svgRect(3, 3, 18, 18, 2)).count > 8 && parseSVGPath(svgRect(0, 0, 4, 4)).last == .close)
}

// Every icon the tree and the settings sections use is there and reads
// to something to draw; an unknown one draws as the cog.
@Test func lucideIconsRead() {
    let names = ["folder", "folder-open", "git-branch", "terminal", "square-terminal", "history", "laptop", "server", "cloud", "globe", "layers",
                 "palette", "keyboard", "bell", "bot", "shield-check", "git-merge", "sparkles", "refresh-cw", "smartphone", "box", "zap", "lock", "ticket", "settings",
                 "plus", "ellipsis", "folder-plus", "key-round", "layout-grid"]
    for n in names {
        #expect(LucideIcons.all[n] != nil, "\(n)")
        let ops = LucideIcons.ops(n)
        #expect(ops.count >= 2, "\(n)")
        // Everything inside the 24×24 box, give or take a stroke.
        for op in ops {
            if case .line(let p) = op { #expect(p.x >= -1 && p.x <= 25 && p.y >= -1 && p.y <= 25, "\(n) \(p)") }
        }
    }
    #expect(LucideIcons.ops("no-such-icon") == LucideIcons.ops("settings"))
}

// The settings page's payload, read and edited as the panel does: values
// by section, defaults for absent keys, the top level for "" sections,
// lists one a line, and a save body that keeps whole numbers whole.
@Test func settingsForm() throws {
    let json = #"""
    {"config":{"ui":{"theme":"night-owl","mouse":true,"cost":false},"notify":{"limit_alerts":[50,80]},"remote":{"timeout":30}},
     "raw":"[ui]\ntheme = \"night-owl\"\n","version":"abc123","path":"/x/config.toml","exists":true,
     "schema":[{"id":"ui","key":"ui","title":"Appearance","description":"d","icon":"palette","fields":[
        {"key":"theme","label":"Theme","kind":"select","options":[{"value":"conch","label":"Conch"},{"value":"night-owl","label":"Night Owl"}]},
        {"key":"mouse","label":"Mouse","kind":"bool"},
        {"key":"hover","label":"Hover","kind":"bool","default":true}]},
      {"id":"notify","key":"notify","title":"Notifications","description":"d","icon":"bell","fields":[{"key":"limit_alerts","label":"At","kind":"ints"}]},
      {"id":"remote","key":"remote","title":"Remote","description":"d","icon":"server","fields":[{"key":"timeout","label":"Timeout","kind":"int"}]},
      {"id":"actions","key":"","title":"Actions","description":"d","icon":"zap","fields":[{"key":"actions","label":"Actions","kind":"tables","fields":[]}]}],
     "problems":["one"]}
    """#
    let p = try JSONDecoder().decode(SettingsPayload.self, from: Data(json.utf8))
    var f = SettingsForm(p)
    let ui = p.schema[0], notify = p.schema[1], remote = p.schema[2], actions = p.schema[3]
    #expect(f.value(ui, ui.fields[0]) == .string("night-owl") && f.value(ui, ui.fields[1]) == .bool(true))
    #expect(f.value(ui, ui.fields[2]) == .bool(true)) // absent: its default
    #expect(listText(f.value(notify, notify.fields[0])) == "50\n80")
    #expect(ui.simple && actions.simple && !f.dirty)
    // A section drawn whole says nothing — tables are lists here, maps
    // pairs; one with a kind the window cannot draw sends you to the file.
    #expect(ui.tableNote == nil && actions.tableNote == nil)
    let map = SettingsField(key: "checks", label: "Checks", kind: "map")
    var withMap = ui
    withMap.fields.append(map)
    #expect(withMap.tableNote == nil)
    let odd = SettingsField(key: "later", label: "Later", kind: "matrix")
    var mixed = ui
    mixed.fields.append(odd)
    #expect(mixed.tableNote == "Some of these are tables, edited in config.toml.")
    var maps = actions
    maps.fields = [odd]
    #expect(maps.tableNote == "These are tables of their own, edited in config.toml.")
    #expect(LucideIcons.all["file-text"] != nil && !LucideIcons.ops("file-text").isEmpty)
    f.set(ui, ui.fields[0], .string("conch"))
    f.set(remote, remote.fields[0], .number(45))
    f.set(notify, notify.fields[0], listValue("50\n 90, ", ints: true))
    f.set(actions, actions.fields[0], .array([]))
    #expect(f.dirty && f.config["actions"] == .array([]) && f.value(notify, notify.fields[0]) == .array([.number(50), .number(90)]))
    let body = String(decoding: try f.saveBody(), as: UTF8.self)
    #expect(body.contains(#""version":"abc123""#) && body.contains(#""timeout":45"#) && !body.contains("45.0"))
    #expect(body.contains(#""theme":"conch""#))
    f.revert()
    #expect(!f.dirty)
    #expect(settingsToken(URL(string: "http://127.0.0.1:5/#t=b7af")!) == "b7af" && settingsToken(URL(string: "http://127.0.0.1:5/")!) == nil)
    #expect(listValue("a\nb,c") == .array([.string("a"), .string("b"), .string("c")]) && listText(nil) == "")
    let half = try JSONEncoder().encode(JSONValue.number(1.5))
    #expect(JSONValue.number(1.5) != .number(1) && half == Data("1.5".utf8))
}

// "Needs you": the waiting agents the workspace shows, the longest waiting
// first, each with where it is and what kind of question it has.
@Test func needsYou() {
    var s = fixture()
    s.upsert(PaneInfo(id: "p6", name: "claude", agent: AgentStatus(name: "claude", state: .blocked, message: "Claude needs your permission to use Bash",
                                                                  since: Date(timeIntervalSince1970: 5)), projectID: "r1", branch: "feat"))
    var gone = PaneInfo(id: "p7", name: "x", state: "exited", agent: AgentStatus(name: "codex", state: .blocked, since: Date(timeIntervalSince1970: 1)))
    gone.projectID = "r1"
    s.upsert(gone)
    #expect(s.needsYou().map(\.id) == ["p6", "p4"]) // p6 has waited longer; an exited one is no question
    #expect(s.place(of: s.pane("p6")!) == "api · feat" && s.place(of: s.pane("p3")!) == "")
    let review = Workspace(name: "r", projects: [], panes: ["local|p4"])
    #expect(s.needsYou(in: review).map(\.id) == ["p4"])
    #expect(questionKind("Claude needs your permission to use Bash") == "permission")
    #expect(questionKind("Claude is waiting for your input") == "question")
    #expect(questionKind(nil) == "waiting" && questionKind("") == "waiting")
}

// A card's question, without the lead-in and the choices the buttons show.
@Test func cardTexts() {
    let c = [Choice(choice: "1", label: "hello", default: true), Choice(choice: "2", label: "hi", default: nil)]
    #expect(cardText(#"answer: Should it say "hi" or "hello"? (hello · hi)"#, choices: c) == #"Should it say "hi" or "hello"?"#)
    #expect(cardText("Do it? (It is fine.)", choices: c) == "Do it? (It is fine.)") // not the choices: kept
    #expect(cardText("  plain  ", choices: []) == "plain")
    #expect(cardText("? Get started How would you like to authenticate?", choices: []) == "Get started How would you like to authenticate?")
    #expect(cardText("?", choices: []) == "?") // a lone mark is the question
    #expect(cardText("pick (hello · other)", choices: c) == "pick (hello · other)")
}

// A project added from a workspace is put in it, as the TUI keys it.
@Test func addingAProjectToAWorkspace() throws {
    let ui = #"{"spaces":[{"id":"sA","projects":["r1"]}],"tabs":[]}"#
    let out = try Workspace.addingProject(Workspace.key(project: "r9", machine: "box"), to: "sA", in: Data(ui.utf8))
    #expect(Workspace.load(uiJSON: out)[1].projects == ["r1", "box~r9"])
    let again = try Workspace.addingProject("r1", to: "sA", in: out)
    #expect(Workspace.load(uiJSON: again)[1].projects.count == 2)
    #expect(Workspace.key(project: "r1", machine: "local") == "r1")
    #expect(throws: ConchError.self) { try Workspace.addingProject("r1", to: "nope", in: out) }
    #expect(throws: ConchError.self) { try Workspace.addingProject("r1", to: "sA", in: nil) }
}

// A project's sessions: read off the wire, keyed in the layout, searched
// by every word, interrupted ones first, then the newest; and how long ago.
@Test func sessionsList() throws {
    let json = #"{"sessions":[{"agent":"claude","id":"a1","dir":"/src/api","branch":"feat","title":"Add health check","updated":"2026-11-01T10:00:00Z","cost_usd":0.4},{"agent":"codex","id":"b2","dir":"/src/api","title":"","updated":"2026-11-01T12:00:00Z","pane_id":"p4"},{"agent":"claude","dir":"/src/api","title":"Fix login","updated":"2026-10-30T10:00:00Z","interrupted":true}],"partial":true}"#
    let r = try conchDecoder().decode(SessionListResult.self, from: Data(json.utf8))
    let list = r.sessions ?? []
    #expect(list.count == 3 && r.partial == true && list[1].paneID == "p4" && list[0].sessionID == "a1" && list[0].costUSD == 0.4)
    #expect(list[1].name == "codex" && list[0].name == "Add health check")
    #expect(filterSessions(list, "").map(\.name) == ["Fix login", "codex", "Add health check"])
    #expect(filterSessions(list, "CLAUDE feat").map(\.name) == ["Add health check"])
    #expect(filterSessions(list, "nothing").isEmpty)
    #expect(Set(list.map(\.id)).count == 3)
    #expect(parseSessionsKey(sessionsKey("box", "r1"))! == ("box", "r1") && parseSessionsKey("changes|box|r1|b") == nil && parseSessionsKey("sessions|box|") == nil)
    let now = Date(timeIntervalSince1970: 1_800_000_000)
    #expect(agoText(now.addingTimeInterval(-30), now: now) == "now" && agoText(now.addingTimeInterval(-300), now: now) == "5m ago")
    #expect(agoText(now.addingTimeInterval(-7200), now: now) == "2h ago" && agoText(now.addingTimeInterval(-3 * 86400), now: now) == "3d ago")
    #expect(agoText(nil) == "" && !agoText(now.addingTimeInterval(-40 * 86400), now: now).isEmpty)
}

// A pane whose program exited closes, as the TUI closes it — but not one
// that failed in its first seconds, nor a check that failed: their output
// is what there is to read.
@Test func panesCloseOnExit() throws {
    let now = Date(timeIntervalSince1970: 1_800_000_000)
    func pane(_ name: String = "zsh", code: Int, age: TimeInterval, state: String = "exited") -> PaneInfo {
        var p = PaneInfo(id: "p1", name: name, state: state)
        p.exitCode = code
        p.created = now.addingTimeInterval(-age)
        return p
    }
    #expect(closesOnExit(pane(code: 0, age: 2), now: now)) // exit at once, cleanly: closes
    #expect(closesOnExit(pane(code: 1, age: 600), now: now)) // an ssh logout after a while, whatever its code
    #expect(!closesOnExit(pane(code: 127, age: 2), now: now)) // failed to start: kept to read
    #expect(closesOnExit(pane(code: 127, age: 11), now: now)) // past the window
    #expect(!closesOnExit(pane("check · feat", code: 1, age: 600), now: now))
    #expect(closesOnExit(pane("check · feat", code: 0, age: 600), now: now))
    #expect(!closesOnExit(pane("sandbox create · Daytona", code: 1, age: 90), now: now)) // set-up failed: the reason stays
    #expect(closesOnExit(pane("sandbox create · Daytona", code: 0, age: 90), now: now))
    #expect(!closesOnExit(pane("Run · beta", code: 1, age: 90), now: now)) // a build that failed: its errors stay
    #expect(closesOnExit(pane("Run · beta", code: 0, age: 90), now: now))
    #expect(closesOnExit(pane("Run · beta", code: 130, age: 90), now: now)) // stopped with Ctrl-C: nothing to read
    #expect(closesOnExit(pane("Run · beta", code: -1, age: 90), now: now)) // the same, when the signal was the program's end
    #expect(!closesOnExit(pane(code: 0, age: 600, state: "running"), now: now))
    var none = PaneInfo(id: "p2", name: "x", state: "exited")
    none.exitCode = 2
    #expect(closesOnExit(none, now: now)) // no start time: not one to keep
    let p = try conchDecoder().decode(PaneInfo.self, from: Data(#"{"id":"p3","name":"zsh","state":"exited","exit_code":0,"created":"2026-11-02T08:00:00Z"}"#.utf8))
    #expect(p.created != nil && p.exitCode == 0)
}

@Test func themeChosenReadsAsTheTUIDoes() {
    #expect(themeChosen("night-owl", "night-owl"))
    #expect(!themeChosen("conch", "night-owl"))
    // No theme set, or one this build has never heard of, is conch's.
    #expect(themeChosen("conch", ""))
    #expect(themeChosen("conch", "  Conch "))
    #expect(themeChosen("conch", "no-such-theme"))
    #expect(!themeChosen("dracula", ""))
    // An option the app has no palette for is chosen only by its own name.
    #expect(themeChosen("from-a-newer-tui", "from-a-newer-tui"))
    #expect(!themeChosen("from-a-newer-tui", ""))
}

@Test func themePreviewShowsWithoutSettling() {
    // Following config.toml, a preview is shown and the config's settled.
    var r = ConchTheme.resolve(choice: "", configured: "nord", preview: "github-light")
    #expect(r.settled.id == "nord" && r.shown.id == "github-light" && r.shown.light)
    // No preview: shown is settled.
    r = ConchTheme.resolve(choice: "", configured: "nord", preview: nil)
    #expect(r.settled.id == "nord" && r.shown.id == "nord")
    // A theme picked in the app wins over the config, and a preview over both.
    r = ConchTheme.resolve(choice: "dracula", configured: "nord", preview: nil)
    #expect(r.settled.id == "dracula" && r.shown.id == "dracula")
    r = ConchTheme.resolve(choice: "dracula", configured: "nord", preview: "ayu")
    #expect(r.settled.id == "dracula" && r.shown.id == "ayu")
    // Nothing set anywhere, or an unknown preview, is conch's.
    r = ConchTheme.resolve(choice: "", configured: nil, preview: "no-such-theme")
    #expect(r.settled.id == "conch" && r.shown.id == "conch")
}

@Test func lightThemeFollowsTheAppearance() {
    let both = "[ui]\ntheme = \"nord\"\nlight_theme = \"github-light\"\n"
    #expect(ConchTheme.configured(in: both, dark: true) == "nord")
    #expect(ConchTheme.configured(in: both, dark: false) == "github-light")
    // No light theme, or an empty one: the theme, light or dark.
    for toml in ["[ui]\ntheme = \"nord\"\n", "[ui]\ntheme = \"nord\"\nlight_theme = \"\"\n"] {
        #expect(ConchTheme.configured(in: toml, dark: false) == "nord")
        #expect(ConchTheme.configured(in: toml, dark: true) == "nord")
    }
    // A light theme alone, with no theme: conch's in dark.
    #expect(ConchTheme.named(ConchTheme.configured(in: "[ui]\nlight_theme = \"github-light\"\n", dark: true)).id == "conch")
    // Outside [ui] it is not the setting.
    #expect(ConchTheme.configured(in: "[other]\nlight_theme = \"github-light\"\n", dark: false) == nil)
    #expect(ConchTheme.configured(in: nil, dark: false) == nil)
}

@Test func offIsChosenOnlyWhenNothingIsSet() {
    #expect(themeChosen("", "", off: true))
    #expect(themeChosen("", "  ", off: true))
    #expect(!themeChosen("conch", "", off: true)) // unlike theme's menu, where empty is conch's
    #expect(themeChosen("github-light", "github-light", off: true))
    #expect(!themeChosen("", "github-light", off: true))
    #expect(themeChosen("conch", "no-such-theme", off: true)) // the app draws an unknown one as conch's
    #expect(themeChosen("conch", "", off: false))
}

// Text an agent draws for a dark terminal must still read on a light
// theme: every pane's Ghostty settings carry a contrast floor, higher on
// a light theme.
@Test func panesKeepTextReadable() {
    for t in ConchTheme.all {
        let want = t.light ? "minimum-contrast = 3" : "minimum-contrast = 1.1"
        #expect(t.ghosttyColors.contains(want), "\(t.id)")
        #expect(t.ghosttyColors.contains("background = \(t.bg.hex)"))
    }
}

// MARK: commit graph

private func c(_ h: String, _ parents: String...) -> LogCommit { LogCommit(hash: h, parents: parents, subject: h) }

@Test func graphOfAStraightLine() {
    let rows = commitGraph([c("c", "b"), c("b", "a"), c("a")])
    #expect(rows.map(\.lane) == [0, 0, 0])
    #expect(rows[0].into.isEmpty && rows[0].outOf == [0])
    #expect(rows[1].into == [0] && rows[1].outOf == [0] && rows[1].through.isEmpty)
    #expect(rows[2].into == [0] && rows[2].outOf.isEmpty) // a root ends its lane
    #expect(rows.allSatisfy { $0.width == 1 })
}

@Test func graphOfABranchMergedBack() {
    // m merges f2 into main; f2 <- f1 <- a; main: m <- b <- a.
    let rows = commitGraph([c("m", "b", "f2"), c("f2", "f1"), c("b", "a"), c("f1", "a"), c("a")])
    let m = rows[0], f2 = rows[1], b = rows[2], f1 = rows[3], a = rows[4]
    #expect(m.merge && m.lane == 0 && m.outOf == [0, 1])
    #expect(f2.lane == 1 && f2.into == [1] && f2.through == [0])
    #expect(b.lane == 0 && b.through == [1])
    #expect(f1.lane == 1 && f1.outOf == [1])
    // Both lanes wait for a: it takes the first, the other joins it.
    #expect(a.lane == 0 && a.into == [0, 1] && a.outOf.isEmpty)
    // The branch keeps one colour down its lane, unlike main's.
    #expect(f2.colors[1] == f1.colors[1] && f2.colors[1] != m.colors[0])
    #expect(rows.map(\.width).max() == 2)
}

@Test func graphReusesAFreedLane() {
    // Two branch tips off a, one after the other: x's lane closes at a's
    // join, and nothing needs a third lane.
    let rows = commitGraph([c("x", "a"), c("y", "a"), c("a")])
    #expect(rows[0].lane == 0 && rows[1].lane == 1 && rows[2].into == [0, 1])
    #expect(rows.map(\.width) == [1, 2, 2])
}

@Test func graphOfACutShortLog() {
    // A parent beyond the limit runs off the bottom; unrelated roots each
    // get a lane of their own.
    let rows = commitGraph([c("b", "a"), c("z")])
    #expect(rows[0].outOf == [0])
    #expect(rows[1].lane == 1 && rows[1].through == [0])
    #expect(commitGraph([]).isEmpty)
}

@Test func graphMergeIntoAWaitingLane() {
    // A merge whose second parent another lane already waits for points
    // at that lane rather than opening a third.
    let rows = commitGraph([c("t", "p"), c("m", "q", "p"), c("q", "p"), c("p")])
    #expect(rows[1].lane == 1 && rows[1].outOf == [1, 0])
    #expect(rows.map(\.width).max() == 2)
}

@Test func refsParse() {
    let r = CommitRef.parse(["tag: v1", "origin/main", "HEAD -> main", "feat", "origin/HEAD"])
    #expect(r.map(\.name) == ["main", "feat", "origin/main", "v1"])
    #expect(r.map(\.kind) == [.head, .branch, .remote, .tag])
    #expect(CommitRef.parse(["HEAD"]) == [CommitRef(name: "HEAD", kind: .head)])
    #expect(CommitRef.parse(nil).isEmpty)
    // A branch with a slash in its name is a branch, not a remote.
    #expect(CommitRef.parse(["conch/feat"]).first?.kind == .branch)
}

@Test func commitsKeys() {
    #expect(parseCommitsKey(commitsKey("busybox", "p1"))! == ("busybox", "p1"))
    #expect(parseCommitsKey("commits|local|") == nil && parseCommitsKey("sessions|local|p") == nil)
}

@Test func logDecodes() throws {
    let json = #"{"commits":[{"hash":"abc1234567","parents":["def"],"subject":"s","author":"a","time":"2026-11-02T09:00:00Z","refs":["HEAD -> main"]},{"hash":"def","subject":"root","author":"a","time":"2026-11-01T09:00:00Z"}],"more":true}"#
    let d = JSONDecoder()
    d.dateDecodingStrategy = .iso8601
    let r = try d.decode(LogResult.self, from: Data(json.utf8))
    #expect(r.commits?.count == 2 && r.more == true && r.commits?[1].parents == nil && r.commits?[0].short == "abc1234")
}

// The app's style: a saved choice read back, anything unknown standard,
// and Ink drawn for the Ink theme with wider gutters and heavier ink.
@Test func appStyles() {
    #expect(AppStyle(setting: "ink") == .ink && AppStyle(setting: " INK ") == .ink)
    #expect(AppStyle(setting: nil) == .standard && AppStyle(setting: "") == .standard && AppStyle(setting: "manga") == .standard)
    #expect(AppStyle.allCases.map(\.label) == ["Standard", "Ink", "Meadow", "Cel", "Terminal", "JetBrains"])
    // Terminal: today's window — gutters, borders, corners and no roster as
    // Standard — on its own theme, every word in monospace a little smaller,
    // and the sidebar wider for the wider names. Only it is monospace.
    let t = AppStyle(setting: "terminal")
    #expect(t == .terminal && t.theme == "terminal" && ConchTheme.named(t.theme).id == "terminal")
    #expect(t.gutter == AppStyle.standard.gutter && t.border == AppStyle.standard.border && t.corner == AppStyle.standard.corner && !t.roster)
    #expect(t.mono && AppStyle.allCases.filter(\.mono) == [.terminal])
    #expect(t.fontSize(13) == 12 && t.fontSize(11) == 10 && t.fontSize(12.5) == 11.5 && AppStyle.standard.fontSize(13) == 13)
    #expect(t.sidebarWidth(250) == 320 && AppStyle.standard.sidebarWidth(250) == 250)
    #expect(t.paintsTitleBar && AppStyle.meadow.paintsTitleBar && !AppStyle.standard.paintsTitleBar)
    let th = ConchTheme.named("terminal")
    #expect(th.bg.hex == "#0C0E11" && th.border.hex == "#1E232A" && th.accent.hex == "#2AA5B5" && !th.light)
    // Its light one: shown for the dark one under a light Mac, and back;
    // picked by name it stays light; other themes are left as they are.
    let lt = ConchTheme.named("terminal-light")
    #expect(lt.light && lt.bg.hex == "#FBFBFC" && lt.border.hex == "#DADDE2" && lt.accent.hex == "#0F7B8A")
    #expect(ConchTheme.forAppearance(th, dark: false).id == "terminal-light" && ConchTheme.forAppearance(th, dark: true).id == "terminal")
    #expect(ConchTheme.forAppearance(lt, dark: true).id == "terminal-light")
    #expect(ConchTheme.forAppearance(ConchTheme.named("dracula"), dark: false).id == "dracula")
    #expect(ConchTheme.forAppearance(ConchTheme.named("meadow"), dark: true).id == "meadow")
    // conch's teal stays readable as a selection on white: white text on it.
    #expect(lt.selFG.hex == "#FFFFFF")
    #expect(AppStyle.standard.theme == nil && AppStyle.ink.theme == "ink" && ConchTheme.named(AppStyle.ink.theme).id == "ink")
    #expect(AppStyle.ink.gutter > AppStyle.standard.gutter && AppStyle.ink.border > AppStyle.standard.border)
}

// A burst's points: twice as many as its spikes, starting at the top
// middle, alternating out and in, never outside its rect — even for a
// degenerate one.
@Test func burst() {
    let p = burstPoints(width: 120, height: 30, spikes: 9, depth: 0.2)
    #expect(p.count == 18)
    #expect(abs(p[0].x - 60) < 0.001 && abs(p[0].y) < 0.001)
    #expect(p.allSatisfy { $0.x >= 0 && $0.x <= 120 && $0.y >= 0 && $0.y <= 30 })
    let r = { (q: (x: Double, y: Double)) in hypot((q.x - 60) / 60, (q.y - 15) / 15) }
    #expect(r(p[0]) > r(p[1]) && r(p[2]) > r(p[1]))
    #expect(burstPoints(width: 10, height: 10, spikes: 1).count == 6) // at least three spikes
    #expect(burstPoints(width: 0, height: 0).allSatisfy { $0.x == 0 && $0.y == 0 })
    #expect(burstPoints(width: 10, height: 10, depth: 5).allSatisfy { $0.x >= 0 && $0.y >= 0 })
}

// Meadow: drawn for the Meadow theme, rounder than standard, the one style
// that paints its own title bar; its clouds stay in their band and keep
// their places as the band changes width a little.
@Test func meadowStyle() {
    #expect(AppStyle(setting: "meadow") == .meadow && AppStyle.meadow.label == "Meadow")
    #expect(AppStyle.meadow.theme == "meadow" && ConchTheme.named("meadow").light && !ConchTheme.named("firefly").light)
    #expect(AppStyle.meadow.corner > AppStyle.standard.corner && AppStyle.ink.corner == 0)
    #expect(AppStyle.allCases.filter(\.paintsTitleBar) == [.meadow, .terminal, .jetbrains] && AppStyle.allCases.filter(\.roster) == [.cel])
    #expect(AppStyle.meadow.gutter == AppStyle.ink.gutter && AppStyle.meadow.border == AppStyle.standard.border)
    for w in [0.0, 100, 1320, 2560] {
        let c = cloudLayout(width: w)
        #expect(c.count == max(Int(w / 260), 1))
        #expect(c.allSatisfy { $0.x > 0 && $0.x < 1 && $0.y > 0 && $0.y < 1 && $0.h > 0 && $0.w > 0 })
    }
    #expect(cloudLayout(width: 1320).map(\.y) == cloudLayout(width: 1330).map(\.y))
}

// Cel: drawn for the Cel theme; its roster puts what needs you first, then
// what is working, what is done, agents at rest, terminals and what has
// exited, by name within each; each card's bar and word follow its state.
@Test func celRoster() {
    #expect(AppStyle(setting: "cel") == .cel && AppStyle.cel.theme == "cel" && !ConchTheme.named("cel").light)
    #expect(AppStyle.cel.border > AppStyle.standard.border && AppStyle.cel.corner > 0)
    let t0 = Date(timeIntervalSince1970: 1000)
    let cards = [
        RosterCard(key: "local|t1", title: "zsh"),
        RosterCard(key: "local|a1", title: "b idle", agent: "claude", state: .idle, since: t0),
        RosterCard(key: "local|a2", title: "Zed", agent: "codex", state: .working, since: t0.addingTimeInterval(60)),
        RosterCard(key: "local|a3", title: "alpha", agent: "codex", state: .working, since: t0.addingTimeInterval(30)),
        RosterCard(key: "bb|a4", title: "waits", agent: "gemini", state: .blocked, since: t0.addingTimeInterval(120)),
        RosterCard(key: "local|a5", title: "ok", agent: "claude", state: .done, since: t0.addingTimeInterval(90)),
        RosterCard(key: "local|x", title: "gone", agent: "claude", state: .working, since: t0.addingTimeInterval(200), running: false),
    ]
    #expect(roster(cards).map(\.title) == ["waits", "alpha", "Zed", "ok", "b idle", "zsh", "gone"])
    #expect(roster([]).isEmpty)
    #expect(cards[4].bar.word == "waiting on you" && cards[4].bar.fill == 1)
    #expect(cards[2].bar.word == "working" && cards[2].bar.fill > 0 && cards[2].bar.fill < 1)
    #expect(cards[0].bar.word == "terminal" && cards[6].bar == (0, "exited") && cards[1].bar.word == "idle")
    // The log: newest first, terminals left out, the limit kept.
    let log = activity(cards)
    #expect(log.map(\.key) == ["local|x", "bb|a4", "local|a5", "local|a2", "local|a3", "local|a1"])
    #expect(log[0].text == "gone exited" && log[1].text == "waits is waiting on you" && log[2].text == "ok is done")
    #expect(log[3].text == "Zed started working" && log[5].text == "b idle went idle")
    #expect(activity(cards, limit: 2).count == 2 && activity(cards, limit: -1).isEmpty && activity([cards[0]]).isEmpty)
    #expect(shortAgo(t0, t0) == "now" && shortAgo(t0, t0.addingTimeInterval(59)) == "now")
    #expect(shortAgo(t0, t0.addingTimeInterval(240)) == "4m" && shortAgo(t0, t0.addingTimeInterval(3 * 3600)) == "3h")
    #expect(shortAgo(t0, t0.addingTimeInterval(2 * 86400)) == "2d" && shortAgo(t0, t0.addingTimeInterval(-50)) == "now")
    #expect(railLetters("api") == "ap" && railLetters("my-app") == "ma" && railLetters("Web UI") == "wu")
    #expect(railLetters("x") == "x" && railLetters("") == "?" && railLetters("--") == "?")
}

// A commit graph's lanes never repeat a colour in turn: themes that give
// two signals one colour (GitHub Light's accent is its working blue,
// Monokai's and Everforest's accent their ok green) lose the repeat, and
// every theme keeps at least four lane colours.
@Test func lanePalettes() {
    for t in ConchTheme.all {
        let p = lanePalette(t)
        #expect(Set(p.map(\.hex)).count == p.count, "theme \(t.id) repeats a lane colour")
        #expect(p.count >= 4 && p.first?.hex == t.line.hex, "theme \(t.id)")
    }
    let gh = lanePalette(ConchTheme.named("github-light"))
    #expect(gh[0].hex != gh[1].hex && gh.count == 5)
    #expect(lanePalette(ConchTheme.named("monokai")).count == 5 && lanePalette(ConchTheme.named("everforest")).count == 5)
}

// A save that changes the theme (or the light one) is the theme to show;
// one that changes anything else leaves the window as it is.
@Test func savedThemeChanges() {
    let before: [String: JSONValue] = ["ui": .object(["theme": .string("meadow"), "mouse": .bool(true)])]
    #expect(savedThemeChanged(before, ["ui": .object(["theme": .string("conch"), "mouse": .bool(true)])]))
    #expect(!savedThemeChanged(before, ["ui": .object(["theme": .string("meadow"), "mouse": .bool(false)])]))
    #expect(savedThemeChanged(before, ["ui": .object(["theme": .string("meadow"), "mouse": .bool(true), "light_theme": .string("ink")])]))
    #expect(savedThemeChanged(before, [:]) && !savedThemeChanged([:], [:]))
    #expect(!savedThemeChanged(before, before.merging(["remote": .object([:])]) { a, _ in a }))
}

// A small Cel window folds its right column and draws its cards one line
// each, at the thresholds and not before.
@Test func celFolds() {
    #expect(AppStyle.celSideFits(width: 1320) && AppStyle.celSideFits(width: 1080) && !AppStyle.celSideFits(width: 1079) && !AppStyle.celSideFits(width: 760))
    #expect(AppStyle.celRosterWhole(height: 820) && AppStyle.celRosterWhole(height: 620) && !AppStyle.celRosterWhole(height: 619) && !AppStyle.celRosterWhole(height: 440))
    #expect(!AppStyle.celSideFits(width: 0) && !AppStyle.celRosterWhole(height: 0))
}

// A peer gone mid-conversation is an error to the caller, not SIGPIPE: a
// bridge that has exited, and a server socket closed under the client.
// The app does not ignore the signal the way this test runner does, so
// each descriptor must say it never raises it.
@Test func writeToAGonePeer() async throws {
    let bridge = try Connection(command: "/bin/sh", args: ["-c", "exec 0<&-; sleep 0.05"], environment: [:], queue: DispatchQueue(label: "t1"))
    #expect(bridge.writesWithoutSigPipe)
    try await Task.sleep(nanoseconds: 300_000_000)
    await #expect(throws: (any Error).self) { try await bridge.call("pane.list", as: PaneList.self) }

    let path = "/tmp/conch-test-\(UUID().uuidString.prefix(8)).sock"
    defer { unlink(path) }
    let server = try FakeServer(path: path) { _ in ["result": ["version": "x"]] }
    let c = try Connection(path: path, queue: DispatchQueue(label: "t2"))
    #expect(c.writesWithoutSigPipe)
    try await c.handshake()
    server.stop()
    try await Task.sleep(nanoseconds: 100_000_000)
    for _ in 0..<3 { await #expect(throws: (any Error).self) { try await c.call("pane.list", as: PaneList.self) } }
}

// After a reload the app tries this computer's server again soon, then
// less often; and only a pane's key is one a reconnect may close.
@Test func reconnecting() {
    #expect((1...7).map(reconnectDelay) == [1, 2, 4, 8, 15, 15, 15])
    #expect(reconnectDelay(0) == 1 && reconnectDelay(-3) == 1)
    #expect(isPaneKey("local|p3") && isPaneKey("p3") && isPaneKey("busybox|p1"))
    #expect(!isPaneKey(commitsKey("local", "r1")) && !isPaneKey("sessions|local|r1"))
}

// Only the newest request's reply is shown: file A then B clicked, A's
// diff arriving last is dropped.
@Test func latestRequest() {
    var l = Latest()
    let a = l.next(), b = l.next()
    #expect(!l.isLatest(a) && l.isLatest(b) && a != b)
    #expect(!Latest().isLatest(1) && Latest().isLatest(0) == true)
}

// A shallow clone's "grafted" is no ref; a remote of another name is a
// remote when the server names it, and a local branch with a slash stays
// local; the server's remotes decode, and an older server sends none.
@Test func refsWithRemotes() throws {
    let refs = ["HEAD -> main", "fork/main", "fork/HEAD", "conch/feat", "grafted"]
    #expect(CommitRef.parse(refs, remotes: ["fork"]) == [CommitRef(name: "main", kind: .head), CommitRef(name: "conch/feat", kind: .branch), CommitRef(name: "fork/main", kind: .remote)])
    #expect(CommitRef.parse(["origin/x"], remotes: ["fork"]) == [CommitRef(name: "origin/x", kind: .branch)])
    #expect(CommitRef.parse(["grafted"]).isEmpty)
    let r = try JSONDecoder().decode(LogResult.self, from: Data(#"{"commits":[],"remotes":["fork","origin"]}"#.utf8))
    #expect(r.remotes == ["fork", "origin"])
    #expect(try JSONDecoder().decode(LogResult.self, from: Data(#"{"commits":[]}"#.utf8)).remotes == nil)
}

// The window is repainted in place when the theme changes, not rebuilt:
// a view or modifier redraws only when something it depends on changes,
// so every one that reads Theme must also watch the store or the theme
// itself (\.conchTheme, or Settings' ShownTheme) — its own model alone
// does not change with the theme. One that did
// neither kept the last theme's colours — the answer buttons and the
// focused pane's border did, the first time this was tried.
// An answer's box drawn around a plain button, rather than as its label,
// takes a click only on the word: the strip along a waiting agent's card
// did that, and a click on the rest of its Yes went to the card.
@Test func answerBoxesAreTheButtons() throws {
    let dir = (#filePath as NSString).deletingLastPathComponent + "/../../Sources/ConchApp"
    var found = 0
    for f in try FileManager.default.contentsOfDirectory(atPath: dir) where f.hasSuffix(".swift") {
        let lines = try String(contentsOfFile: dir + "/" + f, encoding: .utf8).components(separatedBy: "\n")
        for (i, line) in lines.enumerated() where line.contains(".modifier(AnswerLook(") {
            found += 1
            let button = lines[..<i].last { $0.contains("Button") } ?? ""
            #expect(button.contains("label:"), "\(f):\(i + 1): AnswerLook outside a Button's label")
        }
    }
    #expect(found >= 2)
}

@Test func everyThemedViewRepaints() throws {
    let dir = (#filePath as NSString).deletingLastPathComponent + "/../../Sources/ConchApp"
    let files = try FileManager.default.contentsOfDirectory(atPath: dir).filter { $0.hasSuffix(".swift") }
    #expect(files.count > 5)
    // ThemePreview draws the theme it is given, not the one on screen.
    let drawsItsOwn: Set<String> = ["ThemePreview"]
    var stale: [String] = []
    for f in files {
        let src = try String(contentsOfFile: dir + "/" + f, encoding: .utf8)
        let decl = try Regex(#"\nstruct (\w+): (View|ViewModifier|NSViewRepresentable) \{(.*?)\n\}"#).dotMatchesNewlines()
        for m in src.matches(of: decl) {
            let name = String(m.output[1].substring ?? ""), body = String(m.output[3].substring ?? "")
            // .ui(size:) is the window's face, which the style (Terminal:
            // monospace) changes as the theme changes colours.
            guard body.contains("Theme.") || body.contains(".ui(size") || body.contains(".tree(size"), !drawsItsOwn.contains(name) else { continue }
            // The store, or the theme itself (the environment, or Settings'
            // ShownTheme): a view watching only its own model — a Files tab,
            // a Sessions row — was not drawn again, and kept the old colours.
            let watches = ["@ObservedObject var store", "@EnvironmentObject", "@Environment(\\.conchTheme)", "@ObservedObject var look"]
            if !watches.contains(where: body.contains) {
                stale.append("\(f): \(name)")
            }
        }
    }
    #expect(stale.isEmpty, "read Theme without repainting with it: \(stale.joined(separator: ", "))")
}

// A project's files as rows: folders before files and each by name as a
// person sorts them (file2 before file10), an open folder's entries under
// it one deeper, a closed one's not, and one open but not read yet empty.
@Test func filesTree() throws {
    let dirs: [String: [FSEntry]] = [
        "": [FSEntry(name: "main.go", status: "M"), FSEntry(name: "src", dir: true, status: "A"), FSEntry(name: "docs", dir: true),
             FSEntry(name: "file10.txt"), FSEntry(name: "file2.txt")],
        "src": [FSEntry(name: "app.go"), FSEntry(name: "lib", dir: true)],
    ]
    let closed = fileRows(dirs, open: [])
    #expect(closed.map(\.path) == ["docs", "src", "file2.txt", "file10.txt", "main.go"])
    #expect(closed.allSatisfy { $0.depth == 0 && !$0.open } && closed[1].status == "A" && closed[4].status == "M")
    let opened = fileRows(dirs, open: ["src", "src/lib", "docs"])
    #expect(opened.map(\.path) == ["docs", "src", "src/lib", "src/app.go", "file2.txt", "file10.txt", "main.go"])
    #expect(opened[2].depth == 1 && opened[2].dir && opened[2].open && opened[3].depth == 1)
    #expect(fileRows([:], open: ["x"]).isEmpty)
    #expect(filesKey("local", "r1") == "files|local|r1" && parseFilesKey("files|bb|r2")! == ("bb", "r2"))
    #expect(parseFilesKey("files|local|") == nil && parseFilesKey("sessions|local|r1") == nil && !isPaneKey(filesKey("local", "r1")))
    #expect(fileSize(0) == "0 B" && fileSize(812) == "812 B" && fileSize(4200) == "4.1 KB" && fileSize(2_400_000) == "2.3 MB" && fileSize(50_000_000) == "48 MB")
    let l = try JSONDecoder().decode(FSList.self, from: Data(#"{"path":"/r","home":"/h","entries":[{"name":"a","dir":true,"status":"?"},{"name":"b","size":3,"ignored":true}]}"#.utf8))
    #expect(l.entries?.map(\.name) == ["a", "b"] && l.entries?[0].isDir == true && l.entries?[1].ignored == true)
    let r = try JSONDecoder().decode(FSRead.self, from: Data(#"{"path":"/r/a","size":9,"binary":true,"mime":"image/png"}"#.utf8))
    #expect(r.binary == true && r.data == nil && r.mime == "image/png")
}

// ✦ Ask drives `conch ask` through its own confirmation: the plan shown
// is the one confirmed. A fake conch stands in for it — the brain is never
// asked — printing a plan, asking, and running only on y.
@Test func askSession() async throws {
    #expect(askConfirmCount("thinking…\nRun 2 action(s)? [y/N] ") == 2 && askConfirmCount("thinking (claude)…\n") == nil)
    #expect(askConfirmCount("Run 12 action(s)? [y/N] ") == 12)
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("ask-\(UUID().uuidString.prefix(8))")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    func fake(_ body: String) throws -> String {
        let p = dir.appendingPathComponent("conch-\(UUID().uuidString.prefix(6))").path
        try ("#!/bin/sh\n" + body).write(toFile: p, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: p)
        return p
    }
    func wait(_ s: AskSession, until ok: (AskSession.State) -> Bool) async throws {
        for _ in 0..<400 where !ok(s.state) { try await Task.sleep(nanoseconds: 10_000_000) }
    }
    let plan = """
    echo "thinking (fake)…" >&2
    echo "I'll open a terminal."
    echo "  1. open a terminal in api"
    printf "Run 1 action(s)? [y/N] " >&2
    read a
    [ "$a" = y ] && echo "  1. started p9 in /src/api"
    exit 0
    """
    for yes in [true, false] {
        let s = AskSession(binary: try fake(plan), request: "open a terminal in api", environment: [:])
        s.start()
        // The prompt comes on stderr and the plan on stdout, two pipes
        // read apart: the state can say plan before the plan's line is in.
        // Waiting for both is what a person sees anyway, a moment later.
        for _ in 0..<400 where !(s.state == .plan(1) && s.output.contains("1. open a terminal in api")) {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        #expect(s.state == .plan(1) && s.output.contains("1. open a terminal in api"))
        s.confirm(yes)
        try await wait(s) { $0 == .done }
        #expect(s.state == .done && s.output.contains("started p9") == yes, "confirmed \(yes): \(s.output)")
    }
    let broken = AskSession(binary: try fake("echo 'thinking…' >&2; echo 'conch: no model provider is set' >&2; exit 1"), request: "x", environment: [:])
    broken.start()
    try await wait(broken) { if case .failed = $0 { return true }; return false }
    #expect(broken.state == .failed("conch: no model provider is set"))
    let nothing = AskSession(binary: try fake("echo 'thinking…' >&2; echo 'Nothing needs you.'; exit 0"), request: "x", environment: [:])
    nothing.start()
    try await wait(nothing) { $0 == .done }
    #expect(nothing.state == .done && nothing.output.contains("Nothing needs you"))
    nothing.confirm(true) // no plan to confirm: nothing happens
    #expect(nothing.state == .done)
}

// What conch ask printed last, just before it exited, is still what the
// session ends on: the end is said once both pipes are drained, not when
// the process is seen to exit. Saying it at the exit lost the last line
// to a read still on its way, and askSession failed now and then under
// load with "conch ask failed" in place of why. Many at once, to load it.
@Test func askSessionEndsOnItsLastWords() async throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("ask-last-\(UUID().uuidString.prefix(8))")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let failing = dir.appendingPathComponent("conch-fail").path
    try "#!/bin/sh\necho 'thinking…' >&2\necho 'conch: no model provider is set' >&2\nexit 1\n".write(toFile: failing, atomically: true, encoding: .utf8)
    let fine = dir.appendingPathComponent("conch-ok").path
    try "#!/bin/sh\necho 'thinking…' >&2\necho 'Nothing needs you.'\nexit 0\n".write(toFile: fine, atomically: true, encoding: .utf8)
    for p in [failing, fine] { try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: p) }

    let sessions = (0..<60).map { i in AskSession(binary: i % 2 == 0 ? failing : fine, request: "x", environment: [:]) }
    for s in sessions { s.start() }
    for s in sessions {
        for _ in 0..<1000 where s.state == .thinking { try await Task.sleep(nanoseconds: 10_000_000) }
    }
    for (i, s) in sessions.enumerated() {
        if i % 2 == 0 {
            #expect(s.state == .failed("conch: no model provider is set"))
        } else {
            #expect(s.state == .done && s.output.contains("Nothing needs you"), "\(s.output)")
        }
    }
}

// conch web pair -json, as the pair popover reads it.
@Test func pairInfoDecodes() throws {
    let j = #"{"code":"038-929","permission":"reply","expires":"2026-11-03T09:05:00.123456Z","reach":"it will reach this computer only","url":"https://m.ts.net","link":"https://m.ts.net/#pair=038929","where":"open it","running":false,"can_start":true}"#
    let p = try conchDecoder().decode(PairInfo.self, from: Data(j.utf8))
    #expect(p.code == "038-929" && p.permission == "reply" && p.link?.hasPrefix("https://") == true && p.running == false && p.canStart == true && p.expires != nil)
    let bare = try conchDecoder().decode(PairInfo.self, from: Data(#"{"code":"1","permission":"full","expires":"2026-11-03T09:05:00Z","reach":"","where":"x","running":true,"can_start":false}"#.utf8))
    #expect(bare.link == nil && bare.url == nil && bare.running == true)
    #expect(bare.relayLine == nil)
    // Through a relay: its host, the key's four words, and how the link is.
    let r = try conchDecoder().decode(PairInfo.self, from: Data(#"{"code":"1","permission":"full","expires":"2026-11-03T09:05:00Z","reach":"","where":"x","running":true,"can_start":false,"relay":"https://relay.example.com","relay_connected":true,"key_words":"amber falcon river nine","relay_status":"connected since 09:41"}"#.utf8))
    #expect(r.relayLine == PairRelay(host: "relay.example.com", words: ["amber", "falcon", "river", "nine"], connected: true, status: "connected since 09:41"))
    // An older conch says no status: the window still says connected or not.
    let old = try conchDecoder().decode(PairInfo.self, from: Data(#"{"code":"1","permission":"full","reach":"","where":"x","relay":"https://relay.example.com","key_words":"a b c d"}"#.utf8))
    #expect(old.relayLine?.connected == false && old.relayLine?.status == "not connected" && old.relayLine?.words.count == 4)
    // A relay set to something that isn't a URL is still named.
    let odd = try conchDecoder().decode(PairInfo.self, from: Data(#"{"code":"1","permission":"full","relay":"relay box","relay_connected":true}"#.utf8))
    #expect(odd.relayLine?.host == "relay box" && odd.relayLine?.words == [] && odd.relayLine?.status == "connected")
}

// A theme saved that is right not to show now says where it will:
// light_theme chosen while macOS is dark, or theme while it is light with
// a light_theme set. One that shows now says nothing more.
@Test func themeSaveNotes() {
    func ui(_ theme: String, _ light: String? = nil) -> [String: JSONValue] {
        var o: [String: JSONValue] = ["theme": .string(theme)]
        if let light { o["light_theme"] = .string(light) }
        return ["ui": .object(o)]
    }
    let dark = themeSaveNote(ui("nord"), ui("nord", "github-light"), dark: true)
    #expect(dark?.contains("GitHub Light") == true && dark?.contains("dark now") == true)
    #expect(themeSaveNote(ui("nord"), ui("nord", "github-light"), dark: false) == nil) // shows at once
    let light = themeSaveNote(ui("nord", "meadow"), ui("firefly", "meadow"), dark: false)
    #expect(light?.contains("Firefly") == true && light?.contains("Meadow shows") == true)
    #expect(themeSaveNote(ui("nord"), ui("firefly"), dark: false) == nil)         // no light_theme: theme shows
    #expect(themeSaveNote(ui("nord"), ui("firefly"), dark: true) == nil)
    #expect(themeSaveNote(ui("nord", "meadow"), ui("nord", ""), dark: true) == nil) // Off: theme shows
    #expect(themeSaveNote([:], [:], dark: true) == nil)
}

// Panes an agent started are listed under it, and the subagents it runs
// in its own process under it too, as the TUI lists them: a helper whose
// creator is in another list stays where it was, a loop of creators still
// lists everyone, and an agent that has exited shows no subagents.
@Test func helpersAndSubagents() throws {
    var lead = PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .working))
    lead.agent?.subagents = [Subagent(id: "a1", type: "Explore", description: "Find the flaky test"), Subagent(id: "a2", type: "general-purpose")]
    var helper = PaneInfo(id: "p2", name: "codex", agent: AgentStatus(name: "codex", state: .working))
    helper.createdBy = "p1"
    var grand = PaneInfo(id: "p3", name: "reviewer", agent: AgentStatus(name: "claude", state: .idle))
    grand.createdBy = "p2"
    var stray = PaneInfo(id: "p4", name: "other", agent: AgentStatus(name: "codex", state: .idle))
    stray.createdBy = "p9" // its creator is not in this list
    let s = Snapshot(panes: [lead, helper, grand, stray])
    let forest = s.paneForest([lead, helper, grand, stray], "local")
    #expect(forest.map(\.title) == ["claude", "other"])
    let top = forest[0]
    #expect(top.children?.map(\.title) == ["codex", "Find the flaky test", "general-purpose"])
    #expect(top.fold == "pane:p1" && top.children?[0].children?.map(\.title) == ["reviewer"])
    #expect(top.children?[1].kind == .subagent(pane: "local|p1", id: "a1") && top.children?[1].detail == "Explore")
    #expect(forest[1].children == nil && forest[1].fold == nil)
    // On another machine, the TUI's fold id carries the machine.
    #expect(s.paneForest([lead], "busybox").first?.fold == "pane:busybox~p1")
    // Exited: no subagents under it, so no fold.
    var gone = lead
    gone.state = "exited"
    #expect(s.paneForest([gone], "local").first?.children == nil)
    // A loop of creators: both listed, neither twice.
    var x = PaneInfo(id: "x", name: "x"), y = PaneInfo(id: "y", name: "y")
    x.createdBy = "y"; y.createdBy = "x"
    let loop = s.paneForest([x, y], "local")
    let all = loop.flatMap { [$0.title] + ($0.children ?? []).map(\.title) }
    #expect(Set(all) == ["x", "y"] && all.count == 2)
    #expect(Subagent(id: "z").title == "z" && Subagent(id: "z", type: "Plan").title == "Plan")
    let a = try conchDecoder().decode(AgentStatus.self, from: Data(#"{"name":"claude","state":"working","subagents":[{"id":"a1","type":"Explore","description":"d","since":"2026-11-03T09:00:00Z"}]}"#.utf8))
    #expect(a.subagents?.first?.title == "d")
    #expect(try conchDecoder().decode(AgentStatus.self, from: Data(#"{"name":"claude","state":"idle"}"#.utf8)).subagents == nil)
}

// A section's count is every pane in it, helpers nested under their agent
// included, as the TUI counts it.
@Test func sectionCountsHelpers() {
    let proj = ProjectInfo(id: "r1", name: "api", path: "/src/api")
    var a = PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .working)); a.projectID = "r1"
    var h = PaneInfo(id: "p2", name: "codex", agent: AgentStatus(name: "codex", state: .idle)); h.projectID = "r1"; h.createdBy = "p1"
    let t = Snapshot(panes: [a, h], projects: [proj]).tree()
    let agents = t.children?.first?.children?.first?.children?.first { $0.title == "Agents" }
    #expect(agents?.badge == "2" && agents?.children?.count == 1 && agents?.children?.first?.children?.first?.title == "codex")
}

// "N to review" counts what the TUI's review queue lists: agents waiting
// or finished, branches whose pull request's CI failed, with commits not
// pushed or merged, or uncommitted work — not the base, not a branch long
// untouched, not one whose open pull request is somebody else's move —
// most urgent first, and a row dismissed in the TUI until it changes.
@Test func reviewQueueRules() throws {
    let now = Date(timeIntervalSince1970: 10_000_000)
    func branch(_ name: String, baseAhead: Int = 0, ahead: Int = 0, upstream: String? = nil, pr: PRInfo? = nil,
                worktree: String? = nil, days: Double = 1) -> BranchInfo {
        var b = BranchInfo(name: name, baseAhead: baseAhead, worktree: worktree)
        b.ahead = ahead; b.upstream = upstream; b.pr = pr; b.committed = now.addingTimeInterval(-days * 86400)
        return b
    }
    var proj = ProjectInfo(id: "r1", name: "api", path: "/src/api", branches: [
        branch("main", baseAhead: 3),                                                  // the base: never
        branch("ci", pr: PRInfo(number: 7, state: "OPEN", checks: "fail")),             // CI failed
        branch("waits", pr: PRInfo(number: 8, state: "OPEN", checks: "pass")),          // open PR, pushed: not yours
        branch("local", baseAhead: 2),                                                  // 2 commits not pushed
        branch("ahead", baseAhead: 4, ahead: 1, upstream: "origin/ahead"),              // ahead of its upstream
        branch("pushed", baseAhead: 4, upstream: "origin/pushed"),                      // not merged
        branch("edits", worktree: "/src/api-edits"),                                    // uncommitted
        branch("old", baseAhead: 5, days: 30),                                          // untouched a month, nowhere
        branch("agent", baseAhead: 9),                                                  // its agent's row stands for it
    ])
    proj.base = "main"
    var w = WorktreeInfo(path: "/src/api-edits", branch: "edits"); w.status = GitStatus(files: 3)
    proj.worktrees = [w]
    var waiting = PaneInfo(id: "p1", name: "codex", agent: AgentStatus(name: "codex", state: .blocked, since: now.addingTimeInterval(-60)))
    waiting.projectID = "r1"; waiting.branch = "agent"
    var done = PaneInfo(id: "p2", name: "claude", agent: AgentStatus(name: "claude", state: .done, since: now.addingTimeInterval(-30)))
    done.projectID = "r1"
    let idle = PaneInfo(id: "p3", name: "claude", agent: AgentStatus(name: "claude", state: .idle))
    let snap = Snapshot(panes: [waiting, done, idle], projects: [proj])
    let q = reviewQueue([(id: "local", snapshot: snap)], now: now)
    #expect(q.map { $0.branch.isEmpty ? $0.pane : $0.branch } == ["agent", "ci", "p2", "local", "ahead", "pushed", "edits"])
    #expect(q.map(\.band) == [.waiting, .failed, .done, .unshipped, .unshipped, .unshipped, .dirty])
    #expect(q[0].detail == "waiting for an answer" && q[1].detail == "CI failed on #7" && q[3].detail == "2 commits not pushed")
    #expect(q[4].detail == "1 commit ahead of origin/ahead" && q[5].detail == "4 commits not merged into main" && q[6].detail == "3 files uncommitted")
    // A dismissal hides a row until its band or its time changes.
    let key = q[3].key, at = Int(q[3].since!.timeIntervalSince1970)
    #expect(!reviewQueue([(id: "local", snapshot: snap)], dismissed: [key: "3|2 commits not pushed|\(at)"], now: now).contains { $0.key == key })
    #expect(reviewQueue([(id: "local", snapshot: snap)], dismissed: [key: "3|x|\(at - 5)"], now: now).contains { $0.key == key })
    #expect(reviewQueue([(id: "local", snapshot: snap)], dismissed: [key: "garbled"], now: now).count == q.count)
    #expect(reviewQueue([], now: now).isEmpty)
    let ui = #"{"queue_dismissed":{"local|r1|local|":"3|2 commits not pushed|9913600"},"expanded":{}}"#
    #expect(loadQueueDismissed(uiJSON: Data(ui.utf8)) == ["local|r1|local|": "3|2 commits not pushed|9913600"])
    #expect(loadQueueDismissed(uiJSON: nil).isEmpty && loadQueueDismissed(uiJSON: Data("{".utf8)).isEmpty)
    let b = try conchDecoder().decode(BranchInfo.self, from: Data(#"{"name":"x","upstream":"origin/x","ahead":2,"base_ahead":3,"committed":"2026-11-01T10:00:00Z"}"#.utf8))
    #expect(b.upstream == "origin/x" && b.ahead == 2 && b.committed != nil)
}

// A dropped file is pasted as a terminal pastes it: escaped so a shell or
// an agent reads one path, spaces between several and one after; a
// machine's upload is read back as where each landed.
@Test func droppedPaths() {
    #expect(shellEscapedPath("/Users/a/Desktop/shot.png") == "/Users/a/Desktop/shot.png")
    #expect(shellEscapedPath("/Users/a/Screen Shot 2026-11-03 at 9.41.12 AM.png") == "/Users/a/Screen\\ Shot\\ 2026-11-03\\ at\\ 9.41.12\\ AM.png")
    #expect(shellEscapedPath("/tmp/it's (1)&$x.txt") == "/tmp/it\\'s\\ \\(1\\)\\&\\$x.txt")
    #expect(dropText(["/a b", "/c"]) == "/a\\ b /c " && dropText([]) == "")
    #expect(uploadedPaths("/home/x/uploads/shot.png\n/home/x/uploads/a b.txt\n") == ["/home/x/uploads/shot.png", "/home/x/uploads/a b.txt"])
    #expect(uploadedPaths("uploading…\n~/uploads/x\n\n").count == 1 && uploadedPaths("").isEmpty)
}

// The agents with a logo draw it: each reads to a shape whose every
// point is inside its 24×24 box; any other agent keeps its mark.
@Test func agentLogos() {
    for agent in ["claude", "codex", "gemini", "Claude", "grok", "devin", "amp", "kilo", "opencode", "cursor", "copilot", "cline", "qwen", "goose"] {
        guard let ops = AgentLogos.ops(agent) else { Issue.record("no logo for \(agent)"); continue }
        // A fill closes what is left open (Gemini's path ends without z).
        #expect(ops.count > 4 && ops.contains { if case .move = $0 { return true }; return false }, "\(agent)")
        var pts: [CGPoint] = []
        for op in ops {
            switch op {
            case .move(let p), .line(let p): pts.append(p)
            case .cubic(let a, let b, let c): pts += [a, b, c]
            case .quad(let a, let b): pts += [a, b]
            case .close: break
            }
        }
        #expect(pts.allSatisfy { $0.x >= -0.5 && $0.x <= 24.5 && $0.y >= -0.5 && $0.y <= 24.5 }, "\(agent) leaves its box")
        let xs = pts.map(\.x), ys = pts.map(\.y)
        // Most of its box one way, a good part the other (OpenCode's is a tall block).
        let w = xs.max()! - xs.min()!, h = ys.max()! - ys.min()!
        #expect(max(w, h) > 18 && min(w, h) > 12, "\(agent) fills its box: \(w)×\(h)")
    }
    for agent in ["aider", "pi", "", "no-such"] { #expect(AgentLogos.ops(agent) == nil, "\(agent)") }
    // LobeHub's are drawn even-odd, as they are made; Simple Icons' are not.
    #expect(AgentLogos.logo("grok")?.evenOdd == true && AgentLogos.logo("claude")?.evenOdd == false)
    #expect(AgentLogos.ops(nil) == nil)
    // Read once and kept: the same shape the path text reads to, whatever
    // case the agent is named in.
    for (agent, logo) in AgentLogos.logos {
        #expect(AgentLogos.ops(agent) == parseSVGPath(logo.path), "\(agent)")
        #expect(AgentLogos.ops(agent.uppercased()) == AgentLogos.ops(agent), "\(agent)")
    }
}

// A mark too close to the background to see is drawn in the theme's text
// colour; every other keeps the agent's own.
@Test func markColours() {
    let white = RGB("#FFFFFF"), dark = RGB("#15191E"), ink = RGB("#1F2328"), fg = RGB("#C9D1D9")
    #expect(abs(contrast(white, RGB("#000000")) - 21) < 0.01 && abs(contrast(white, white) - 1) < 0.001)
    #expect(markColor("claude", on: white, text: ink)?.hex == agentColor("claude")?.hex) // terracotta reads on white
    #expect(markColor("claude", on: dark, text: fg)?.hex == agentColor("claude")?.hex)
    for a in ["grok", "cursor"] where agentColor(a) != nil && contrast(agentColor(a)!, white) < 1.6 {
        #expect(markColor(a, on: white, text: ink)?.hex == ink.hex, "\(a) on white")
    }
    #expect(markColor(nil, on: white, text: ink) == nil && markColor("no-such", on: white, text: ink) == nil)
}

// An agent needing you is told once, as the TUI tells it: on coming to
// wait or finish, not while you look at it, within [notify] and outside
// quiet hours; [notify] read with the TUI's defaults.
@Test func attentionAlerts() {
    func pane(_ s: AgentState, msg: String? = nil, failed: Bool = false) -> PaneInfo {
        var p = PaneInfo(id: "p1", name: "Fix flaky tests", agent: AgentStatus(name: "codex", state: s, message: msg))
        p.agent?.failed = failed
        return p
    }
    let on = NotifySettings()
    let noon = Calendar.current.date(bySettingHour: 12, minute: 0, second: 0, of: Date())!
    #expect(attentionAlert(old: pane(.working), new: pane(.blocked, msg: "Allow command?"), machine: nil, viewing: false, settings: on, now: noon)
        == Alert(title: "conch · codex", body: "Allow command?"))
    #expect(attentionAlert(old: pane(.working), new: pane(.blocked), machine: "busybox", viewing: false, settings: on, now: noon)
        == Alert(title: "conch · codex on busybox", body: "Fix flaky tests is waiting for you"))
    #expect(attentionAlert(old: pane(.working), new: pane(.done), machine: nil, viewing: false, settings: on, now: noon)?.body == "Fix flaky tests finished")
    #expect(attentionAlert(old: pane(.working), new: pane(.done, msg: "429", failed: true), machine: nil, viewing: false, settings: on, now: noon)?.body == "Fix flaky tests stopped: 429")
    #expect(attentionAlert(old: pane(.blocked), new: pane(.blocked), machine: nil, viewing: false, settings: on, now: noon) == nil) // said already
    #expect(attentionAlert(old: pane(.working), new: pane(.blocked), machine: nil, viewing: true, settings: on, now: noon) == nil)  // looking at it
    #expect(attentionAlert(old: pane(.blocked), new: pane(.working), machine: nil, viewing: false, settings: on, now: noon) == nil)
    #expect(attentionAlert(old: nil, new: PaneInfo(id: "t", name: "zsh"), machine: nil, viewing: false, settings: on, now: noon) == nil)
    var s = NotifySettings(toml: "[notify]\nwaiting = false\nsound = true\nquiet_start = \"22:00\"\nquiet_end = \"08:00\"\n[ui]\nwaiting = true\n")
    #expect(!s.waiting && s.done && s.sound && s.enabled && s.desktop)
    #expect(attentionAlert(old: pane(.working), new: pane(.blocked), machine: nil, viewing: false, settings: s, now: noon) == nil)
    #expect(attentionAlert(old: pane(.working), new: pane(.done), machine: nil, viewing: false, settings: s, now: noon) != nil)
    let late = Calendar.current.date(bySettingHour: 23, minute: 30, second: 0, of: Date())!
    let early = Calendar.current.date(bySettingHour: 7, minute: 59, second: 0, of: Date())!
    #expect(s.quiet(late) && s.quiet(early) && !s.quiet(noon))
    #expect(attentionAlert(old: pane(.working), new: pane(.done), machine: nil, viewing: false, settings: s, now: late) == nil)
    s.enabled = false
    #expect(attentionAlert(old: pane(.working), new: pane(.done), machine: nil, viewing: false, settings: s, now: noon) == nil)
    let day = NotifySettings(toml: "[notify]\nquiet_start = \"09:00\"\nquiet_end = \"17:00\"\n")
    #expect(day.quiet(noon) && !day.quiet(late) && !NotifySettings(toml: "[notify]\nquiet_start = \"9\"\n").quiet(noon))
    #expect(NotifySettings(toml: nil) == NotifySettings() && dockBadge(0) == "" && dockBadge(3) == "3")
    #expect(tomlSetting("notify", "sound", in: "[ui]\nsound = true\n") == nil && uiSetting("sound", in: "[ui]\nsound = true\n") == "true")
}

// A link a pane printed opens on a click when it is the web's or mail's;
// a file: or custom scheme, or nothing like a link, does not.
@Test func openableLinks() {
    #expect(openableURL("https://claude.ai/oauth/authorize?code=1")?.host == "claude.ai")
    #expect(openableURL(" http://localhost:4317/ ")?.port == 4317)
    #expect(openableURL("mailto:a@b.c") != nil)
    for bad in ["file:///etc/passwd", "vscode://x", "javascript:alert(1)", "https://", "not a link", "", "ssh://host"] {
        #expect(openableURL(bad) == nil, "\(bad)")
    }
}

// A branch row says what the TUI's does, part by part: its agents' state
// worst first, conflicts or changes, its pull request, gone or how far it
// is from the base — the base against its upstream.
@Test func branchBadges() {
    func b(_ name: String, pr: PRInfo? = nil, baseAhead: Int = 0, baseBehind: Int = 0, ahead: Int = 0, behind: Int = 0, gone: Bool = false) -> BranchInfo {
        var x = BranchInfo(name: name, baseAhead: baseAhead)
        x.baseBehind = baseBehind; x.pr = pr; x.ahead = ahead; x.behind = behind; x.gone = gone
        return x
    }
    func w(_ st: GitStatus) -> WorktreeInfo { var x = WorktreeInfo(path: "/w", branch: "f"); x.status = st; return x }
    let texts = { (p: [BadgePart]) in p.map(\.text) }
    #expect(texts(branchBadgeParts(b("f", pr: PRInfo(number: 7, state: "OPEN", checks: "fail"), baseAhead: 2, baseBehind: 1),
                                   worktree: w(GitStatus(files: 2, added: 3, deleted: 1)), isBase: false, agents: [.working, .blocked]))
            == ["!", "+3", "−1", "#7✗", "↑2↓1"])
    #expect(branchBadgeParts(b("f"), worktree: w(GitStatus(files: 3, conflicts: 2)), isBase: false, agents: []) == [BadgePart("⚠2", .err)])
    #expect(texts(branchBadgeParts(b("f"), worktree: w(GitStatus(files: 4)), isBase: false, agents: [.done])) == ["✓", "~4"])
    #expect(branchBadgeParts(b("f", pr: PRInfo(number: 3, state: "MERGED"), gone: true), worktree: nil, isBase: false, agents: [])
            == [BadgePart("#3", .merged), BadgePart("gone", .err)])
    #expect(texts(branchBadgeParts(b("f", pr: PRInfo(number: 4, state: "CLOSED")), worktree: nil, isBase: false, agents: [])) == ["#4×"])
    #expect(branchBadgeParts(b("f", pr: PRInfo(number: 5, state: "OPEN", checks: "pass", draft: true)), worktree: nil, isBase: false, agents: []) == [BadgePart("#5", .muted)])
    #expect(texts(branchBadgeParts(b("f", pr: PRInfo(number: 6, state: "OPEN", checks: "pending")), worktree: nil, isBase: false, agents: [.working])) == ["⠋", "#6●"])
    #expect(texts(branchBadgeParts(b("main", baseAhead: 5, ahead: 1, behind: 2), worktree: nil, isBase: true, agents: [])) == ["⇡1⇣2"])
    #expect(branchBadgeParts(b("f"), worktree: w(GitStatus(files: 0)), isBase: false, agents: [.idle]).isEmpty)
    // Mid-rebase (#230): said before its conflicts.
    var rebasing = w(GitStatus(files: 1, conflicts: 1))
    rebasing.operation = "rebase"
    let rebasingParts = branchBadgeParts(b("main"), worktree: rebasing, isBase: true, agents: [.working])
    #expect(texts(rebasingParts) == ["⠋", "rebasing", "⚠1"])
    #expect(rebasingParts[1].tone == .warn)
    rebasing.operation = ""
    #expect(texts(branchBadgeParts(b("main"), worktree: rebasing, isBase: true, agents: [])) == ["⚠1"])
}

@Test func operationWords() {
    #expect(operationWord("rebase") == "rebasing")
    #expect(operationWord("cherry-pick") == "cherry-picking")
    #expect(operationWord("am") == "applying patches")
    #expect(operationWord("bisect") == "bisect")
}

// An older server sends no operation; a newer one's decodes.
@Test func worktreeOperationDecodes() throws {
    let old = try JSONDecoder().decode(WorktreeInfo.self, from: Data(#"{"path":"/r","branch":"main"}"#.utf8))
    #expect(old.operation == nil)
    let mid = try JSONDecoder().decode(WorktreeInfo.self, from: Data(#"{"path":"/r","branch":"main","detached":true,"operation":"rebase"}"#.utf8))
    #expect(mid.operation == "rebase" && mid.branch == "main")
}

// A pane row says how it ended — exited, or exit N and failed in red — or
// a terminal's activity or silence; an agent at work keeps its state pill.
@Test func paneEndBadges() {
    var p = PaneInfo(id: "p1", name: "zsh")
    #expect(paneEndBadge(p) == nil)
    p.alert = "activity"; #expect(paneEndBadge(p) == BadgePart("# output", .warn))
    p.alert = "silence"; #expect(paneEndBadge(p) == BadgePart("~ quiet", .warn))
    p.state = "exited"; p.exitCode = 0; #expect(paneEndBadge(p) == BadgePart("exited", .muted))
    p.exitCode = 2; #expect(paneEndBadge(p) == BadgePart("exit 2", .err))
    var a = PaneInfo(id: "p2", name: "claude", agent: AgentStatus(name: "claude", state: .done, failed: true))
    #expect(paneEndBadge(a) == BadgePart("failed", .err))
    a.agent?.failed = false; #expect(paneEndBadge(a) == nil)
    a.agent?.state = .working; a.agent?.failed = true; #expect(paneEndBadge(a) == nil) // working: its pill
    a.alert = "activity"; a.agent?.failed = false; #expect(paneEndBadge(a) == nil)    // alerts are a terminal's
}

// Splits: even until dragged, a drag holding each side to a minimum; the
// keyboard moving to the split beside, by where splits sit; zoom showing
// the focused one alone, until a split is added or gone.
@Test func splitSizesFocusAndZoom() {
    // a | (b over c)
    var t = Tab(pane: "a")
    t.root = .split(.horizontal, [.leaf("a"), .split(.vertical, [.leaf("b"), .leaf("c")])])
    #expect(t.shares("", 2) == [0.5, 0.5] && t.shares("1", 2) == [0.5, 0.5])
    t.resize("", n: 2, after: 0, by: 0.2)
    #expect(abs(t.shares("", 2)[0] - 0.7) < 1e-9 && abs(t.shares("", 2)[1] - 0.3) < 1e-9)
    t.resize("", n: 2, after: 0, by: 0.5)
    #expect(abs(t.shares("", 2)[1] - 0.12) < 1e-9) // held to the minimum
    t.resize("", n: 2, after: 1, by: 0.1) // no boundary after the last: nothing
    #expect(abs(t.shares("", 2)[1] - 0.12) < 1e-9)
    t.weights = [:]
    let f = t.frames()
    #expect(f["a"] == CGRect(x: 0, y: 0, width: 0.5, height: 1) && f["c"] == CGRect(x: 0.5, y: 0.5, width: 0.5, height: 0.5))
    t.focused = "a"
    #expect(t.neighbor(.right) == "b" && t.neighbor(.left) == nil && t.neighbor(.up) == nil)
    t.focused = "c"
    #expect(t.neighbor(.up) == "b" && t.neighbor(.left) == "a" && t.neighbor(.down) == nil && t.neighbor(.right) == nil)
    // Zoom, and what ends it.
    var l = Layout()
    l.open("a"); l.split(.horizontal, with: "b")
    #expect(l.current?.focused == "b")
    l.toggleZoom(); #expect(l.current?.zoomed == true)
    l.toggleZoom(); #expect(l.current?.zoomed == false)
    l.toggleZoom(); l.split(.vertical, with: "c")
    #expect(l.current?.zoomed == false && l.current?.root.panes == ["a", "b", "c"]) // a split added: unzoomed
    #expect(l.move(.up) && l.current?.focused == "b" && !l.move(.up))
    #expect(l.move(.left) && l.current?.focused == "a")
    var one = Layout(); one.open("x"); one.toggleZoom()
    #expect(one.current?.zoomed == false) // one split: nothing to zoom
    l.tabs[0].resize("", n: 2, after: 0, by: 0.1); l.close("c")
    #expect(l.tabs[0].weights.isEmpty) // structure changed: even again
}

@Test func paneFindLooksFromTheEndAndFollowsMatches() throws {
    var f = PaneFind(pane: "local|p3")
    f.query = "error"
    // First look: from past the end, backwards.
    #expect(f.params(id: "p3", back: true) == PaneSearchParams(id: "p3", query: "error", line: PaneFind.end, col: 0, backward: true))
    #expect(f.params(id: "p3", back: false).backward == nil)
    let show = f.took(PaneSearchResult(found: true, line: 40, col: 7, history: 100), back: true)
    #expect(show == AttachControl(find: "error", line: 40, history: 100))
    #expect(f.note == "")
    // The next look starts at the match.
    #expect(f.params(id: "p3", back: true).line == 40)
    #expect(f.params(id: "p3", back: true).col == 7)
    _ = f.took(PaneSearchResult(found: true, line: 90, col: 0, history: 100, wrapped: true), back: true)
    #expect(f.note == "Went round from the bottom")
    _ = f.took(PaneSearchResult(found: true, line: 1, history: 100, wrapped: true), back: false)
    #expect(f.note == "Went round from the top")
    // Nothing found: told to mark nothing, and said so.
    #expect(f.took(PaneSearchResult(history: 100), back: true) == AttachControl(clear: true))
    #expect(f.note == "Not found")
    // A match on the oldest line comes without a line: it is line 0.
    #expect(f.took(PaneSearchResult(found: true, history: 122), back: true) == AttachControl(find: "error", line: 0, history: 122))
    #expect(f.params(id: "p3", back: true).line == 0)
    // A new query starts from the end again, with nothing said.
    f.query = "warn"
    #expect(f.params(id: "p3", back: true).line == PaneFind.end)
    #expect(f.note == "")
    // The same query set again keeps its place.
    _ = f.took(PaneSearchResult(found: true, line: 5, history: 9), back: true)
    f.query = "warn"
    #expect(f.params(id: "p3", back: true).line == 5)
}

@Test func attachControlBodyIsOneLineWithTheToken() throws {
    let b = attachControlBody(token: "tok", AttachControl(find: "a\nb\u{1b}\"/", line: 3, history: 9))
    #expect(b.hasPrefix("\u{2063}conch-attach:tok {"))
    #expect(!b.contains("\n") && !b.contains("\u{1b}"))
    let json = try JSONSerialization.jsonObject(with: Data(b.dropFirst("\u{2063}conch-attach:tok ".count).utf8)) as? [String: Any]
    #expect(json?["find"] as? String == "a\nb\u{1b}\"/")
    #expect(json?["line"] as? Int == 3 && json?["history"] as? Int == 9 && json?["clear"] == nil)
    #expect(attachControlBody(token: "t", AttachControl(clear: true)) == "\u{2063}conch-attach:t {\"clear\":true}")
}

// A server lacks what this app's conch has when it is older; a newer one
// lacks nothing, and one that said no capabilities lacks them all.
@Test func serverBehindTheApp() {
    #expect(capabilitiesBehind(server: ["a", "b", "c"], app: ["a", "b"]).isEmpty)
    #expect(capabilitiesBehind(server: ["a"], app: ["a", "b", "c"]) == ["b", "c"])
    #expect(capabilitiesBehind(server: nil, app: ["a"]) == ["a"])
    // One a server of this build may leave out (no Keychain there) is not behind.
    #expect(capabilitiesBehind(server: ["a"], app: ["a", "agent.library.keychain.v1", "b"], optional: ["agent.library.keychain.v1"]) == ["b"])
    #expect((try? JSONDecoder().decode(BuildInfo.self, from: Data(#"{"capabilities":["a"],"optional":["x"]}"#.utf8)))?.optional == ["x"])
    #expect(capabilitiesBehind(server: [], app: []).isEmpty)
    let info = try? JSONDecoder().decode(BuildInfo.self, from: Data(#"{"version":"0.1.9","build":"x","capabilities":["fs.v1"]}"#.utf8))
    #expect(info?.capabilities == ["fs.v1"])
}

// The status bar says an error for longer than a note, and the jobs
// running as the first and how many more.
@Test func flashAndJobs() {
    #expect(Flash("x", .err).lasts > Flash("x").lasts)
    #expect(Flash("x").id != Flash("x").id)
    #expect(jobSummary([]) == nil)
    #expect(jobSummary(["Pushing"]) == "Pushing…")
    #expect(jobSummary(["Pushing", "Merging", "Upgrading"]) == "Pushing… and 2 more")
}

// What deleting a branch loses, as the dry run says it.
@Test func branchDiscardLoss() {
    #expect(BranchDiscardResult().loss == nil)
    #expect(BranchDiscardResult(uncommitted: [], unmerged: 0).loss == nil)
    #expect(BranchDiscardResult(uncommitted: ["a.go"]).loss == "This loses 1 uncommitted file (a.go).")
    #expect(BranchDiscardResult(unmerged: 1).loss == "This loses 1 commit in neither the base nor its upstream.")
    let many = BranchDiscardResult(uncommitted: (1...7).map { "f\($0)" }, unmerged: 3).loss
    #expect(many == "This loses 7 uncommitted files (f1, f2, f3, f4, f5, …) and 3 commits in neither the base nor its upstream.")
    let d = try? JSONDecoder().decode(BranchDiscardResult.self, from: Data(#"{"worktree":"/w","uncommitted":["x"],"unmerged":2}"#.utf8))
    #expect(d == BranchDiscardResult(worktree: "/w", uncommitted: ["x"], unmerged: 2))
}

// A row dismissed here is written as the TUI's x writes it, the rest of
// ui.json kept, and stays out of the queue until its band or start moves.
@Test func reviewDismissal() throws {
    let since = Date(timeIntervalSince1970: 1_790_000_000)
    let it = ReviewItem(band: .failed, machine: "local", project: "r1", projectName: "api", branch: "feat", pane: "",
                        detail: "CI failed on #7", since: since)
    #expect(it.dismissState == "1|CI failed on #7|1790000000")
    #expect(it.canFix)
    let data = try dismissing(it, in: Data(#"{"spaces":[{"id":"w2","name":"x"}],"queue_dismissed":{"old|k":"0|w|1"}}"#.utf8))
    let back = loadQueueDismissed(uiJSON: data)
    #expect(back["local|r1|feat|"] == "1|CI failed on #7|1790000000" && back["old|k"] == "0|w|1")
    let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any]
    #expect((obj?["spaces"] as? [[String: Any]])?.first?["name"] as? String == "x")
    #expect(loadQueueDismissed(uiJSON: try dismissing(it, in: nil)).count == 1)
    #expect(throws: ConchError.self) { try dismissing(it, in: Data("[1]".utf8)) }
    // A finished agent is fixed only when its pull request's CI failed.
    var done = it
    done.band = .done
    done.detail = "finished"
    #expect(!done.canFix)
    done.detail = "finished · CI failed on #7"
    #expect(done.canFix)
}

// A commit takes the files ticked that are still uncommitted, or every
// file when none is ticked; a branch merges when it has commits of its own.
@Test func commitPickedFilesAndMerge() throws {
    let json = #"{"project_id":"r1","branch":"feat","base":"main","worktree":"/w","files":[{"path":"a.go","code":"M","added":1,"deleted":0},{"path":"b.go","code":"A","added":2,"deleted":0}],"commits":[{"hash":"abc","subject":"x"}]}"#
    let ch = try JSONDecoder().decode(Changes.self, from: Data(json.utf8))
    #expect(ch.commitFiles(picked: []) == nil)
    #expect(ch.commitFiles(picked: ["b.go"]) == ["b.go"])
    #expect(ch.commitFiles(picked: ["b.go", "a.go"]) == ["a.go", "b.go"]) // in the list's order
    #expect(ch.commitFiles(picked: ["gone.go"]) == []) // nothing, not everything
    #expect(ch.canMerge)
    var base = ch
    base.branch = "main"
    #expect(!base.canMerge)
    var none = ch
    none.commits = []
    #expect(!none.canMerge)
}

// Tabs move and keep the one on screen on screen; a name is set, cleared,
// and taken in from the TUI.
@Test func tabsMoveAndAreNamed() {
    var l = Layout()
    l.open("a"); l.open("b"); l.open("c")
    #expect(l.tabs.map(\.focused) == ["a", "b", "c"] && l.active == 2)
    l.moveTab(from: 2, to: 0)
    #expect(l.tabs.map(\.focused) == ["c", "a", "b"] && l.active == 0) // c still on screen
    l.select(1)
    l.moveTab(from: 0, to: 2)
    #expect(l.tabs.map(\.focused) == ["a", "b", "c"] && l.active == 0) // a still on screen
    l.moveTab(from: 0, to: 9); l.moveTab(from: 1, to: 1)
    #expect(l.tabs.map(\.focused) == ["a", "b", "c"])
    l.rename(1, to: "  review  ")
    #expect(l.tabs[1].name == "review")
    l.rename(1, to: " ")
    #expect(l.tabs[1].name == nil)
    l.rename(7, to: "x") // no such tab: nothing
    var t = Layout()
    t.adopt(ViewState(tabs: [ViewTab(name: "build", panes: ["p1"]), ViewTab(name: "", panes: ["p2"])]), machine: "local", alive: ["local|p1", "local|p2"])
    #expect(t.tabs.map(\.name) == ["build", nil])
}

// A terminal is watched for going quiet or printing, as the TUI's ctrl+b M
// and A: the menu says which is on, a toggle turns one kind alone, the
// quiet time is [notify] silence, and an alert raised is a notification
// worded as the TUI's.
@Test func paneMonitoring() throws {
    let m = PaneMonitor()
    #expect(m.toggled(quiet: true, seconds: 45) == PaneMonitor(silence: 45))
    #expect(PaneMonitor(activity: true, silence: 45).toggled(quiet: true, seconds: 45) == PaneMonitor(activity: true))
    #expect(m.toggled(quiet: false, seconds: 45) == PaneMonitor(activity: true))
    #expect(PaneMonitor(activity: true).toggled(quiet: false, seconds: 9) == PaneMonitor())
    #expect(silenceAfter(toml: "") == 30)
    #expect(silenceAfter(toml: "[notify]\nsilence = 90\n") == 90)
    #expect(silenceAfter(toml: "[notify]\nsilence = 0\n") == 30)
    #expect(silenceAfter(toml: "[notify]\nsilence = \"x\"\n") == 30)
    let info = try JSONDecoder().decode(PaneInfo.self, from: Data(#"{"id":"p3","name":"make","state":"running","monitor":{"silence":30},"alert":"silence"}"#.utf8))
    #expect(info.monitor == PaneMonitor(silence: 30) && info.alert == "silence")

    // The menu: a running terminal has both, ticked when on; an agent has neither.
    var s = fixture()
    var t = s.panes.first { $0.agent == nil }!
    t.monitor = PaneMonitor(silence: 30)
    s.upsert(t)
    let k = key("box", t.id)
    let titles = s.menu(for: TreeNode(id: "pane:" + k, kind: .terminal(k), title: t.name), machine: "box").map(\.title)
    #expect(titles.contains("✓ Alert When It Goes Quiet") && titles.contains("Alert on Output"))
    #expect(!s.menu(for: TreeNode(id: "x", kind: .terminal(k), title: ""), machine: "box", machineOnline: false).contains { $0.title.contains("Alert") })
    let agent = s.panes.first { $0.agent != nil }!
    #expect(!s.menu(for: TreeNode(id: "a", kind: .agent(key("box", agent.id)), title: ""), machine: "box").contains { $0.title.contains("Alert") })

    // The notification: once, when raised, unseen, worded as the TUI's.
    let on = NotifySettings(toml: "")
    var quiet = info
    quiet.alert = nil
    #expect(attentionAlert(old: quiet, new: info, machine: nil, viewing: false, settings: on)?.body == "make has been quiet for 30s")
    #expect(attentionAlert(old: quiet, new: info, machine: "box", viewing: false, settings: on)?.title == "conch · terminal on box")
    #expect(attentionAlert(old: info, new: info, machine: nil, viewing: false, settings: on) == nil) // said already
    #expect(attentionAlert(old: quiet, new: info, machine: nil, viewing: true, settings: on) == nil)
    var printed = info
    printed.alert = "activity"
    #expect(attentionAlert(old: quiet, new: printed, machine: nil, viewing: false, settings: on)?.body == "make printed something")
}

// A broadcast goes to the running panes of the row it was asked from,
// agents first; agents start ticked unless waiting on an answer, and
// terminals only when a Terminals section was asked from.
@Test func broadcastTargets() {
    var s = fixture()
    let agents = s.panes.filter { $0.agent != nil && $0.running }
    let terms = s.panes.filter { $0.agent == nil && $0.running }
    let all = s.broadcastTargets(.machine("box"))
    #expect(all.count == agents.count + terms.count)
    #expect(all.prefix(agents.count).allSatisfy { $0.agent != nil })
    for t in all where t.agent == nil { #expect(!t.ticked) }
    for t in all where t.agent != nil { #expect(t.ticked == !t.waiting) }
    #expect(all.allSatisfy { $0.key.hasPrefix("box|") })
    // A project's Terminals: its terminals alone, ticked.
    let pr = s.projects[0]
    let tsec = s.broadcastTargets(.section(project: key("box", pr.id), agents: false))
    #expect(tsec.allSatisfy { $0.agent == nil && $0.ticked })
    let asec = s.broadcastTargets(.section(project: key("box", pr.id), agents: true))
    #expect(asec.allSatisfy { $0.agent != nil })
    // An exited pane is nobody to send to.
    for p in s.panes { var q = p; q.state = "exited"; s.upsert(q) }
    #expect(s.broadcastTargets(.machine("box")).isEmpty)
    #expect(!s.menu(for: s.tree(machine: "box"), machine: "box").contains { if case .broadcast = $0.action { return true }; return false })

    #expect(broadcastSummary([BroadcastOutcome(id: "p1", sent: true), BroadcastOutcome(id: "p2", sent: true)]) == ("Sent to 2 panes", false))
    let mixed = broadcastSummary([BroadcastOutcome(id: "p1", sent: true), BroadcastOutcome(id: "p2", sent: false, error: "not running"),
                                  BroadcastOutcome(id: "p3", sent: false)], names: ["p2": "build"])
    #expect(mixed == ("Sent to 1 pane · 2 not: build — not running, …", true))
}

// conch doctor's report as the app reads it — kept when it exits 1, which
// is when a check failed — and the shortcuts sheet's keys.
@Test func doctorAndShortcuts() async throws {
    let json = #"[{"name":"server","status":"ok","detail":"running"},{"name":"gh","status":"warn","detail":"not logged in","fix":"gh auth login"},{"name":"git","status":"fail","detail":"missing"}]"#
    let c = try JSONDecoder().decode([DoctorCheck].self, from: Data(json.utf8))
    #expect(c.map(\.mark) == ["✓", "!", "✗"] && c[1].fix == "gh auth login")
    #expect(doctorSummary(c) == "1 problem to fix, and 1 to look at.")
    #expect(doctorSummary(Array(c.prefix(2))) == "1 thing to look at; nothing stops conch working.")
    #expect(doctorSummary([c[0]]) == "Everything conch needs is in order.")
    #expect(doctorSummary([]) == "Everything conch needs is in order.")

    // A conch that fails its checks still has its report read.
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("doc-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let fake = dir.appendingPathComponent("conch")
    try "#!/bin/sh\necho '\(json)'\nexit 1\n".write(to: fake, atomically: true, encoding: .utf8)
    try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: fake.path)
    let out = try await runConchAnyExit(fake.path, ["doctor", "-json"])
    #expect(try JSONDecoder().decode([DoctorCheck].self, from: out).count == 3)

    #expect(shortcutLabel(key: "f", command: true, shift: false, option: false, control: false) == "⌘F")
    #expect(shortcutLabel(key: "\r", command: true, shift: true, option: false, control: false) == "⇧⌘↩")
    #expect(shortcutLabel(key: String(UnicodeScalar(0xF702)!), command: true, shift: false, option: true, control: false) == "⌥⌘←")
    #expect(shortcutLabel(key: "s", command: true, shift: false, option: false, control: true) == "⌃⌘S")
    #expect(shortcutLabel(key: "/", command: true, shift: false, option: false, control: false) == "⌘/")
}

// What agents spend, as the TUI's cost.go says it: a cost when reported,
// else output, else input; summed over a row's agents; a pane header's
// context against the window. [ui] cost turns it off.
@Test func usageChips() throws {
    func agent(_ t: Tokens?) -> PaneInfo { PaneInfo(id: "p", name: "a", agent: AgentStatus(name: "claude", state: .working, tokens: t)) }
    #expect(usage(of: []).chip == "")
    #expect(usage(of: [agent(nil), PaneInfo(id: "t", name: "zsh")]).chip == "") // no agent with usage
    #expect(usage(of: [agent(Tokens(input: 500))]).chip == "500 in")
    #expect(usage(of: [agent(Tokens(input: 10, cacheRead: 20_000, output: 1500))]).chip == "1.5k out")
    #expect(usage(of: [agent(Tokens(output: 90, costUSD: 0.004))]).chip == "<$0.01")
    #expect(usage(of: [agent(Tokens(output: 90, costUSD: 1.25)), agent(Tokens(output: 10, costUSD: 0.5))]).chip == "$1.75")
    #expect(usage(of: [agent(Tokens(output: 2_500_000))]).chip == "2.5M out")
    #expect(usage(of: [agent(Tokens(output: 42_000))]).chip == "42k out")

    let t = try JSONDecoder().decode(Tokens.self, from: Data(#"{"input":1,"output":1234,"context":45000,"context_size":200000,"cost_usd":0.42}"#.utf8))
    #expect(tokenSummary(t) == "ctx 45k/200k · out 1.2k · $0.42")
    #expect(tokenSummary(Tokens(output: 7)) == "out 7")
    var noWindow = t
    noWindow.contextSize = 0
    #expect(tokenSummary(noWindow).hasPrefix("ctx 45k · "))

    #expect(showsCost(toml: ""))
    #expect(showsCost(toml: "[ui]\ncost = true\n"))
    #expect(!showsCost(toml: "[ui]\ncost = false\n"))

    // [agents] hide_branch: shown unless turned on, and only that table's key counts.
    #expect(showsAgentBranch(toml: ""))
    #expect(showsAgentBranch(toml: "[agents]\nhide_branch = false\n"))
    #expect(!showsAgentBranch(toml: "[agents]\nhide_branch = true\n"))
    #expect(!showsAgentBranch(toml: "[agents]\ndefault = \"codex\"\nhide_branch = true # long names\n"))
    #expect(showsAgentBranch(toml: "[ui]\nhide_branch = true\n"))
}

// Sessions: interrupted, then starred, then newest; "resume all" takes the
// interrupted ones not open anywhere; a query of three letters or more
// looks inside the conversations; a search's snippet and a star decode.
@Test func sessionsStarSearchResume() throws {
    let now = Date()
    var a = SessionInfo(agent: "claude", sessionID: "a", dir: "/d", title: "old", updated: now.addingTimeInterval(-900))
    var b = SessionInfo(agent: "claude", sessionID: "b", dir: "/d", title: "new", updated: now)
    let c = SessionInfo(agent: "codex", sessionID: "c", dir: "/d", title: "cut", updated: now.addingTimeInterval(-9999), interrupted: true)
    let open = SessionInfo(agent: "codex", sessionID: "o", dir: "/d", title: "cut, open", paneID: "p4", interrupted: true)
    #expect(orderSessions([a, b, c]).map(\.sessionID) == ["c", "b", "a"])
    a.starred = true
    #expect(orderSessions([a, b, c]).map(\.sessionID) == ["c", "a", "b"])
    #expect(filterSessions([a, b, c], "").map(\.sessionID) == ["c", "a", "b"])
    b.interrupted = true
    #expect(resumable([a, b, c, open]).map(\.sessionID) == ["b", "c"])
    #expect(!searchesContents("ab") && !searchesContents("  a ") && searchesContents("race"))
    let s = try conchDecoder().decode(SessionInfo.self, from: Data(#"{"agent":"claude","id":"x","dir":"/d","title":"t","starred":true,"snippet":"…the race in…"}"#.utf8))
    #expect(s.starred == true && s.snippet == "…the race in…")
}

// Rows are keyed on id, so the same session under two accounts, and two
// interrupted runs with no session id, must not share one (#346).
@Test func sessionIDsAreUnique() throws {
    let now = Date()
    let mine = SessionInfo(agent: "claude", sessionID: "s1", dir: "/d", title: "t")
    let work = SessionInfo(agent: "claude", account: "work", sessionID: "s1", dir: "/d", title: "t")
    #expect(mine.id != work.id)
    let r1 = SessionInfo(agent: "codex", dir: "/d", title: "run", updated: now, interrupted: true)
    let r2 = SessionInfo(agent: "codex", dir: "/d", title: "run", updated: now.addingTimeInterval(-60), interrupted: true)
    #expect(r1.id != r2.id)
    let d = try conchDecoder().decode(SessionInfo.self, from: Data(#"{"agent":"claude","account":"work","id":"s1","dir":"/d","title":"t"}"#.utf8))
    #expect(d.account == "work" && d.id == work.id)
}

// A conch's attach takes -hold only when its usage says so: one from
// before it would refuse the flag, and every pane with it.
@Test func attachHoldIsAskedFor() throws {
    #expect(attachHolds("conch: usage: conch attach [-hold] PANE"))
    #expect(!attachHolds("conch: usage: conch attach PANE"))
    #expect(!attachHolds(""))
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("hold-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let fake = dir.appendingPathComponent("conch")
    try "#!/bin/sh\necho 'conch: usage: conch attach [-hold] PANE' >&2\nexit 1\n".write(to: fake, atomically: true, encoding: .utf8)
    try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: fake.path)
    #expect(attachHolds(attachUsageLine(fake.path)))
    #expect(attachUsageLine(dir.appendingPathComponent("missing").path) == "")
}

// Custom actions: read from config.toml as the TUI reads them, half-written
// ones left out, offered by kind of row, placed where the row is.
@Test func customActions() {
    let toml = #"""
    [ui]
    theme = "conch"

    [[actions]]
    name = "Run tests"
    run = "go test ./... # not a comment inside"   # a comment after
    on = ["branch", 'project']

    [[actions]]
    name = 'Deploy'
    run = """
    make deploy
    echo "done \\o/"
    """
    keep = false

    [[actions]]
    name = "No command"

    [[actions]]
    run = "no name"

    [notify]
    silence = 40
    """#
    let a = parseActions(toml: toml)
    #expect(a.map(\.name) == ["Run tests", "Deploy"])
    #expect(a[0].run == "go test ./... # not a comment inside" && a[0].on == ["branch", "project"] && a[0].keep)
    #expect(a[1].run == "make deploy\necho \"done \\o/\"\n" && !a[1].keep && a[1].on.isEmpty) // \\ read as one \
    #expect(a[0].offers("branch") && a[0].offers("project") && !a[0].offers("pane"))
    #expect(a[1].offers("pane") && a[1].offers("machine"))
    #expect(parseActions(toml: "").isEmpty && parseActions(toml: "[[actions]]\nname = \"x\"\nrun = \"unclosed\n").isEmpty)

    let s = fixture()
    let t = s.tree(machine: "box")
    let api = projects(t)[0]
    let (place, at) = s.actionPlace(api, machine: "box", home: "/home/me")!
    #expect(place == "project" && at.dir == "/src/api" && at.project == "api" && at.branch == "main" && !at.loose)
    #expect(at.label == "api") // named by the project, as the TUI names it; CONCH_BRANCH still says main
    #expect(at.env["CONCH_WORKTREE"] == "/src/api" && at.env["CONCH_PANE"] == "" && at.env["CONCH_MACHINE"] == "box")
    let feat = api.children![1].children!.first { $0.title == "feat" }!
    #expect(s.actionPlace(feat, machine: "box", home: nil)?.at.dir == "/src/api-feat")
    let gone = TreeNode(id: "b", kind: .branch(project: "box|r1", name: "old", checkedOut: false), title: "old")
    #expect(s.actionPlace(gone, machine: "box", home: nil)?.at.dir == nil) // nowhere to run: said, not guessed
    let (mp, mat) = s.actionPlace(t, machine: "box", home: "/home/me")!
    #expect(mp == "machine" && mat.dir == "/home/me" && mat.loose && mat.label == "box")
    #expect(s.actionPlace(api.children![0], machine: "box", home: nil) == nil) // a section has none
}

// The task sheet's When and Issue become `conch task`'s flags.
@Test func taskWhenAndIssue() throws {
    #expect(taskWhenArgs("") == [] && taskWhenArgs(" now ") == [])
    #expect(taskWhenArgs("queue") == ["-queue"])
    #expect(taskWhenArgs("after api/model") == ["-after", "api/model"])
    #expect(taskWhenArgs("Every 1d") == ["-every", "1d"])
    #expect(taskWhenArgs("14:05") == ["-at", "14:05"] && taskWhenArgs("+30m") == ["-at", "+30m"])
    #expect(taskArgs(dir: "/src/api", prompt: " fix it ", agent: "codex", branch: "", issue: nil, when: "+1h")
            == ["task", "-cwd", "/src/api", "-agent", "codex", "-at", "+1h", "fix it"])
    #expect(taskArgs(dir: "/d", prompt: "", agent: "claude", branch: "b", issue: 42, when: "")
            == ["task", "-cwd", "/d", "-agent", "claude", "-branch", "b", "-issue", "42"]) // the issue is the prompt
    #expect(!taskArgs(dir: "/d", prompt: "x", agent: "a", branch: "", issue: 0, when: "").contains("-issue"))
    let i = try JSONDecoder().decode([IssueInfo].self, from: Data(#"[{"number":7,"title":"Crash on start","url":"https://x","labels":["bug"]}]"#.utf8))
    #expect(i == [IssueInfo(number: 7, title: "Crash on start")] || i.first?.number == 7)
}

// A Linear or Jira ticket picked in the task sheet becomes -ticket, named
// with its tracker so a project with both set up still reads the right
// one; a list from project.tickets reads as the server sends it.
@Test func taskFromATicket() throws {
    #expect(taskArgs(dir: "/d", prompt: "", agent: "claude", branch: "", issue: nil, ticket: "linear:ENG-7", when: "")
            == ["task", "-cwd", "/d", "-agent", "claude", "-ticket", "linear:ENG-7"])
    #expect(taskArgs(dir: "/d", prompt: " keep it small ", agent: "codex", branch: "", issue: nil, ticket: "jira:P-2", when: "queue")
            == ["task", "-cwd", "/d", "-agent", "codex", "-ticket", "jira:P-2", "-queue", "keep it small"])
    // Blank is none; an issue and a ticket both is the ticket alone, since conch task refuses both.
    #expect(!taskArgs(dir: "/d", prompt: "x", agent: "a", branch: "", issue: nil, ticket: "  ", when: "").contains("-ticket"))
    let both = taskArgs(dir: "/d", prompt: "", agent: "a", branch: "", issue: 4, ticket: "linear:ENG-7", when: "")
    #expect(both.contains("-ticket") && !both.contains("-issue"))

    let list = try JSONDecoder().decode(TicketList.self, from: Data(#"{"tracker":"linear","tickets":[{"tracker":"linear","key":"ENG-7","title":"Export as CSV","status":"Todo","url":"https://linear.app/a/issue/ENG-7"},{"tracker":"linear","key":"ENG-9","title":"Dark mode"}]}"#.utf8))
    #expect(list.tracker == "linear" && list.tickets.count == 2)
    let t = list.tickets[0]
    #expect(t.ref == "linear:ENG-7" && t.id == "linear:ENG-7" && t.status == "Todo")
    #expect(t.label == "ENG-7 Export as CSV · Todo" && list.tickets[1].label == "ENG-9 Dark mode")
    // An empty reply, and one with no tickets at all.
    #expect(try JSONDecoder().decode(TicketList.self, from: Data(#"{}"#.utf8)).tickets.isEmpty)
}

// Forgetting a host takes it out of its folder and every workspace's list
// too, as the TUI's forgetSSH does, and leaves the other hosts, folders
// and workspaces as they were (#311).
@Test func forgettingAHostLeavesNoTrace() throws {
    let ui = #"""
    {"saved_ssh":["busybox","dev"],
     "folders":{"local/ssh":[{"name":"lab","members":[{"host":"busybox"},{"host":"dev"}]},{"name":"old","members":[{"host":"busybox"}]}],
                "r1/4":[{"name":"eng","members":[{"id":"p1"}]}]},
     "first_space":{"hosts":["busybox","dev"]},
     "spaces":[{"id":"w2","hosts":["busybox"]},{"hosts":["dev"]}]}
    """#
    let out = try savingHost(SavedHost(host: "busybox"), save: false, in: Data(ui.utf8))
    let obj = try #require(try JSONSerialization.jsonObject(with: out) as? [String: Any])
    #expect(loadSavedHosts(uiJSON: out).map(\.host) == ["dev"])
    let folders = try #require(obj["folders"] as? [String: Any])
    let ssh = try #require(folders["local/ssh"] as? [[String: Any]])
    #expect((ssh[0]["members"] as? [[String: Any]])?.compactMap { $0["host"] as? String } == ["dev"])
    #expect(ssh[1]["name"] as? String == "old" && ssh[1]["members"] == nil) // the folder stays, empty
    #expect(((folders["r1/4"] as? [[String: Any]])?.first?["members"] as? [[String: Any]])?.first?["id"] as? String == "p1")
    #expect((obj["first_space"] as? [String: Any])?["hosts"] as? [String] == ["dev"])
    let spaces = try #require(obj["spaces"] as? [[String: Any]])
    #expect(spaces[0]["id"] as? String == "w2" && spaces[0]["hosts"] == nil)
    #expect(spaces[1]["hosts"] as? [String] == ["dev"] && spaces[1]["id"] == nil) // no id written in
    // Saving it again does not bring the old folder or workspaces back.
    let again = try savingHost(SavedHost(host: "busybox"), in: out)
    #expect(!String(decoding: again, as: UTF8.self).contains(#"{"host":"busybox"}"#) && !String(decoding: again, as: UTF8.self).contains(#""host" : "busybox""#))
}

// Saved ssh hosts as the TUI keeps them in ui.json: read in order with
// their names and options, saved and forgotten leaving the rest of the
// file, listed under this computer's CLI while no session is open to them.
@Test func savedSSHHosts() throws {
    let ui = #"{"saved_ssh":["busybox","-bad","busybox","dev@10.0.0.9"],"ssh_hosts":{"busybox":{"name":"Busybox","args":["-p","2222"]}},"spaces":[{"id":"w2"}]}"#
    let hosts = loadSavedHosts(uiJSON: Data(ui.utf8))
    #expect(hosts == [SavedHost(host: "busybox", name: "Busybox", args: ["-p", "2222"]), SavedHost(host: "dev@10.0.0.9")])
    #expect(hosts[0].title == "Busybox" && hosts[1].title == "dev@10.0.0.9")
    #expect(loadSavedHosts(uiJSON: nil).isEmpty && loadSavedHosts(uiJSON: Data("[]".utf8)).isEmpty)

    let saved = try savingHost(SavedHost(host: "new", args: ["-J", "bastion"]), in: Data(ui.utf8))
    #expect(loadSavedHosts(uiJSON: saved).map(\.host) == ["busybox", "dev@10.0.0.9", "new"])
    #expect(loadSavedHosts(uiJSON: saved).last?.args == ["-J", "bastion"])
    let obj = try JSONSerialization.jsonObject(with: saved) as? [String: Any]
    #expect((obj?["spaces"] as? [[String: Any]])?.first?["id"] as? String == "w2")
    let forgot = try savingHost(SavedHost(host: "busybox"), save: false, in: saved)
    #expect(loadSavedHosts(uiJSON: forgot).map(\.host) == ["dev@10.0.0.9", "new"])
    let none = try savingHost(SavedHost(host: "x"), save: false, in: nil)
    #expect(loadSavedHosts(uiJSON: none).isEmpty)
    #expect(throws: ConchError.self) { try savingHost(SavedHost(host: "x"), in: Data("[1]".utf8)) }

    var ssh = PaneInfo(id: "p7", name: "ssh")
    ssh.command = ["ssh", "-p", "2222", "--", "busybox"]
    #expect(ssh.sshTarget == "busybox" && ssh.sshArgs == ["-p", "2222"])
    var plain = PaneInfo(id: "p8", name: "zsh")
    plain.command = ["/bin/zsh"]
    #expect(plain.sshTarget == nil && plain.sshArgs.isEmpty)
    #expect(idleSavedHosts(hosts, panes: [ssh]).map(\.host) == ["dev@10.0.0.9"])
    var gone = ssh
    gone.state = "exited"
    #expect(idleSavedHosts(hosts, panes: [gone]).count == 2) // a failed login lists the host to try again

    let s = Snapshot(panes: [ssh])
    let cli = s.tree(machine: "local", savedHosts: hosts).children?.first { $0.kind == .cli("local") }
    // Both under CLI → SSH: the session, then the host it is not open to.
    #expect(cli?.children?.map(\.kind) == [.cliSection(machine: "local", section: .ssh)])
    let sshRows = cli?.children?.first?.children ?? []
    #expect(sshRows.last?.kind == .savedHost("dev@10.0.0.9") && sshRows.last?.badge == "saved")
    #expect(cli?.badge == "2") // the session and the saved host it lists
    #expect(!sshRows.contains { $0.kind == .savedHost("busybox") }) // a session is open to it
    // Only this computer lists them; with none and no terminals, no CLI.
    #expect(Snapshot().tree(machine: "box", savedHosts: hosts).children?.contains { $0.kind == .cli("box") } != true)
    #expect(Snapshot().tree(machine: "local", savedHosts: hosts).children?.first?.kind == .cli("local"))
    #expect(Snapshot().tree(machine: "local", savedHosts: hosts).children?.first?.badge == "2") // never 0 beside what it lists
    let row = TreeNode(id: "host:dev@10.0.0.9", kind: .savedHost("dev@10.0.0.9"), title: "dev")
    let hm = s.menu(for: row, machine: "local", savedHosts: hosts)
    #expect(hm.map(\.title) == ["Connect", "Copy ssh Command", "", "Move to Folder", "Edit Host (Name, Folder, Options)…",
                                "Set Up Login Without a Password…", "Add as a Machine (conch There Too)…", "", "Forget This Host"])
    #expect(hm[1].action == .copy("ssh dev@10.0.0.9") && hm.last?.action == .forgetHost("dev@10.0.0.9"))
    #expect(hm[3].children.map(\.action) == [.moveToNewFolder(.host("dev@10.0.0.9"))]) // no folders yet
    #expect(row.machine == "local")
    let sessionRow = TreeNode(id: "pane:local|p7", kind: .terminal("local|p7"), title: "ssh")
    // A session to a host not saved offers to save it, with what it was
    // started with; one to a saved host edits that host.
    let sm = s.menu(for: sessionRow, machine: "local")
    #expect(sm.contains { $0.action == .editHost(host: "busybox", args: ["-p", "2222"]) && $0.title == "Save This Host…" })
    #expect(sm.contains { $0.action == .anotherSession(pane: "local|p7") })
    #expect(sm.contains { $0.action == .copyKey(host: "busybox", args: ["-p", "2222"]) })
    #expect(sm.contains { $0.action == .copy("ssh -p 2222 busybox") })
    let smMove: RowAction? = sm.first { $0.title == "Move to Folder" }?.children.last?.action
    #expect(smMove == .moveToNewFolder(.pane("local|p7")))
    let savedMenu = s.menu(for: sessionRow, machine: "local", savedHosts: hosts)
    #expect(savedMenu.contains { $0.title == "Edit Host (Name, Folder, Options)…" && $0.action == .editHost(host: "busybox", args: ["-p", "2222"]) })
    #expect(savedMenu.contains { $0.title == "Another Session to Busybox" })
    // In a folder as its host: the host is what moves.
    let savedMove: RowAction? = savedMenu.first { $0.title == "Move to Folder" }?.children.last?.action
    #expect(savedMove == .moveToNewFolder(.host("busybox")))
    // Offline, nothing new is started there.
    let offline = s.menu(for: sessionRow, machine: "local", machineOnline: false).map(\.action)
    #expect(!offline.contains(.anotherSession(pane: "local|p7")))
}

// A sandbox's menu: start one not running, stop one that is, its cost and
// delete either way; stop and delete pass -y, since the app asked first.
@Test func sandboxMenus() {
    #expect(sandboxMenu(machine: "sbx", running: true).map(\.action) == [.divider, .sandbox(machine: "sbx", verb: "stop"),
                                                                        .sandbox(machine: "sbx", verb: "usage"), .sandbox(machine: "sbx", verb: "rm")])
    #expect(sandboxMenu(machine: "sbx", running: false)[1].action == .sandbox(machine: "sbx", verb: "start"))
    #expect(sandboxArgs(provider: "daytona", verb: "stop", machine: "sbx") == ["sandbox", "-provider", "daytona", "stop", "-y", "sbx"])
    #expect(sandboxArgs(provider: "boat", verb: "rm", machine: "sbx") == ["sandbox", "-provider", "boat", "rm", "-y", "sbx"])
    #expect(sandboxArgs(provider: "boat", verb: "start", machine: "sbx") == ["sandbox", "-provider", "boat", "start", "sbx"])
    #expect(sandboxArgs(provider: "devin", verb: "usage", machine: "sbx") == ["sandbox", "-provider", "devin", "usage", "sbx"])
}

// The agent setup tab: its key round-trips with a directory holding any
// character, and agent.setup's answer reads with what each agent loads.
@Test func agentSetupTab() throws {
    let k = setupKey("box", "r1", dir: "/src/api|odd")
    #expect(parseSetupKey(k)! == ("box", "r1", "/src/api|odd"))
    #expect(parseSetupKey("setup|box|r1|") == nil && parseSetupKey("files|box|r1") == nil && parseSetupKey("setup|box||/d") == nil)
    #expect(!isPaneKey(k) && !isTerminalKey(k))
    let json = #"{"dir":"/w","worktree":"/w","main":"/m","local_files":[{"path":".env","state":"missing"}],"agents":[{"agent":"claude","label":"Claude Code","groups":[{"title":"Instructions","items":[{"name":"CLAUDE.md","scope":"project","path":"/w/CLAUDE.md"},{"name":"AGENTS.md","scope":"project","missing":true}]},{"title":"MCP servers","items":[]}],"notes":["reads AGENTS.md through CLAUDE.md"]}]}"#
    let r = try JSONDecoder().decode(AgentSetupResult.self, from: Data(json.utf8))
    #expect(r.agents?.first?.loaded == 1 && r.localFiles?.first?.state == "missing")
    #expect(localFileNote("missing") == "not copied here" && localFileNote("odd") == "odd")
    let s = fixture()
    let api = projects(s.tree(machine: "box"))[0]
    #expect(s.menu(for: api, machine: "box").contains { $0.action == .agentSetup(project: "box|r1", dir: "/src/api") })
}

// A reload refused is said; only the connection closing under it means the
// server is reloading — reporting success for a refusal was a real bug.
@Test func reloadRefusalIsSaid() {
    #expect(reloadUnderway(ConchError(code: "closed", message: "the connection to conch's server closed")))
    #expect(!reloadUnderway(ConchError(code: "bad_request", message: "the server already runs build abc")))
    #expect(!reloadUnderway(ConchError(code: "connect", message: "not answering")))
    struct Other: Error {}
    #expect(!reloadUnderway(Other()))
}


@Test func askSuggestionsFromConch() throws {
    // As `conch ask -suggest` prints them (cmd/conch/ask.go).
    let json = """
    {"context": "pane p3 on machine local", "provider": "claude", "fast": true,
     "counts": {"agents": 2, "waiting": 1, "working": 1, "done": 0},
     "summary": "2 agents · 1 waiting · 1 working",
     "suggestions": [
      {"text": "what is waiting for me?", "note": "1 waiting · instant"},
      {"text": "tell claude to …", "note": "type the message · instant"},
      {"text": "show zsh", "note": "instant", "recent": true}]}
    """
    let s = try conchDecoder().decode(AskSuggestions.self, from: Data(json.utf8))
    #expect(s.provider == "claude" && s.fast == true && s.summary == "2 agents · 1 waiting · 1 working" && s.suggestions.count == 3)
    let tell = s.suggestions[1]
    #expect(tell.fill && tell.stem == "tell claude to " && !tell.isRecent)
    #expect(!s.suggestions[0].fill && s.suggestions[0].stem == "what is waiting for me?")
    #expect(s.suggestions[2].isRecent)
    // Fields a newer or older conch leaves out are optional.
    let bare = try conchDecoder().decode(AskSuggestions.self, from: Data(#"{"suggestions": [{"text": "x"}]}"#.utf8))
    #expect(bare.provider == nil && bare.suggestions == [AskSuggestion(text: "x")] && bare.suggestions[0].note == nil)

    // Narrowed by what is typed, as the TUI narrows its own.
    #expect(askMatching(s.suggestions, typed: "") == s.suggestions)
    #expect(askMatching(s.suggestions, typed: "  ") == s.suggestions)
    #expect(askMatching(s.suggestions, typed: "TELL").map(\.text) == ["tell claude to …"])
    #expect(askMatching(s.suggestions, typed: "show zsh").isEmpty) // already typed
    #expect(askMatching(s.suggestions, typed: "nothing like it").isEmpty)
    #expect(askMatching([], typed: "x").isEmpty)
}

@Test func askArgumentsAndHistory() {
    #expect(askArguments(request: "fix it", pane: nil) == ["ask", "fix it"])
    #expect(askArguments(request: "fix it", pane: "") == ["ask", "fix it"])
    #expect(askArguments(request: "fix it", pane: "p3") == ["ask", "-pane", "p3", "fix it"])
    // Earlier requests go after --, the newest four, oldest first.
    #expect(askSuggestArguments(pane: nil, history: []) == ["ask", "-suggest", "--"])
    #expect(askSuggestArguments(pane: "p1", history: ["a", "b", "c", "d", "-e"]) == ["ask", "-suggest", "-pane", "p1", "--", "b", "c", "d", "-e"])

    var h: [String] = []
    h = askRemember(h, "  ")
    #expect(h.isEmpty)
    h = askRemember(h, " show zsh ")
    h = askRemember(h, "show zsh")
    #expect(h == ["show zsh"])
    h = askRemember(h, "fix it")
    h = askRemember(h, "show zsh")
    #expect(h == ["show zsh", "fix it", "show zsh"])
    for i in 0..<60 { h = askRemember(h, "r\(i)") }
    #expect(h.count == 50 && h.first == "r10" && h.last == "r59")
}

@Test func askSessionPassesThePaneAndSaysWhenFast() async throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("askp-\(UUID().uuidString.prefix(8))")
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    let p = dir.appendingPathComponent("conch").path
    try """
    #!/bin/sh
    echo "args: $*"
    [ "$2" = -pane ] && echo "planned without the model (-model asks it)" >&2
    exit 0
    """.write(toFile: p, atomically: true, encoding: .utf8)
    try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: p)
    for pane in ["p3", nil] as [String?] {
        let s = AskSession(binary: p, request: "show zsh", pane: pane, environment: [:])
        s.start()
        for _ in 0..<400 where s.state != .done { try await Task.sleep(nanoseconds: 10_000_000) }
        #expect(s.state == .done)
        #expect(s.output.contains(pane == nil ? "args: ask show zsh" : "args: ask -pane p3 show zsh"), "\(s.output)")
        #expect(s.fast == (pane != nil))
    }
}

// The sidebar's cursor follows the tab in front: every kind of tab names a
// row the tree really has, on this computer and on another machine.
@Test func eachTabNamesItsSidebarRow() {
    func ids(_ n: TreeNode) -> Set<String> { [n.id].reduce(into: Set<String>()) { $0.insert($1) }.union((n.children ?? []).flatMap(ids)) }
    for (m, tree) in [("local", fixture().tree()), ("box", fixture().tree(machine: "box", label: "busybox", sessions: ["box|r1": 16]))] {
        let rows = ids(tree)
        let tabs = [key(m, "p1"), changesKey(m, "r1", "feat"), filesKey(m, "r1"), commitsKey(m, "r1"), setupKey(m, "r1", dir: "/src/api")]
        for t in tabs {
            let r = treeRow(forTab: t)
            #expect(r.map(rows.contains) == true, "\(t) → \(r ?? "nil") on \(m)")
        }
        if m == "box" { #expect(rows.contains(treeRow(forTab: sessionsKey(m, "r1"))!)) } // Sessions shows once it has some
    }
    #expect(treeRow(forTab: browserKey("http://localhost:3000")) == nil) // a page has no row
}

// A project taken out of one workspace stays in the others, and nothing
// else in ui.json changes.
@Test func removingAProjectFromAWorkspace() throws {
    let ui = #"{"spaces":[{"id":"sA","projects":["r1","box~r9"],"panes":["local|p3"]},{"id":"sB","projects":["r1"]}],"tabs":[],"expanded":{"x":true}}"#
    let out = try Workspace.removingProject("r1", from: "sA", in: Data(ui.utf8))
    let ws = Workspace.load(uiJSON: out)
    #expect(ws[1].projects == ["box~r9"] && ws[1].panes == ["local|p3"])
    #expect(ws[2].projects == ["r1"]) // the other workspace keeps it
    #expect(String(data: out, encoding: .utf8)!.contains("expanded"))
    // Taking out one it doesn't have changes nothing; unknown workspaces and no file throw.
    #expect(Workspace.load(uiJSON: try Workspace.removingProject("r7", from: "sA", in: out))[1].projects == ["box~r9"])
    #expect(throws: ConchError.self) { try Workspace.removingProject("r1", from: "nope", in: out) }
    #expect(throws: ConchError.self) { try Workspace.removingProject("r1", from: "sA", in: nil) }
}

// Remove Project leaves only this workspace when another shows the project
// too; otherwise conch forgets it — and the first workspace, which shows
// whatever no other claims, never leaves one on its own.
@Test func whatRemovingAProjectDoes() {
    let api = ProjectInfo(id: "r1", name: "api", path: "/src/api")
    let a = Workspace(id: "sA", name: "a", projects: ["r1"])
    let b = Workspace(id: "sB", name: "b", projects: ["r1"])
    let c = Workspace(id: "sC", name: "c", projects: ["r2"])
    // The first shows what no later workspace claims, as Workspace.load sets it.
    func firstWith(_ later: Workspace...) -> Workspace {
        var f = Workspace(name: "main", first: true)
        f.claimedProjects = later.reduce(into: []) { $0.formUnion($1.projects) }
        return f
    }
    let first = Workspace(name: "main", first: true)
    #expect(projectRemoval(api, machine: "local", workspaces: [first], current: 0) == .removeFromConch)
    #expect(projectRemoval(api, machine: "local", workspaces: [firstWith(a, b), a, b], current: 1) == .leaveWorkspace(id: "sA"))
    #expect(projectRemoval(api, machine: "local", workspaces: [firstWith(a, c), a, c], current: 1) == .removeFromConch) // only here
    #expect(projectRemoval(api, machine: "local", workspaces: [firstWith(c), c], current: 0) == .removeFromConch) // on the first
    #expect(projectRemoval(api, machine: "local", workspaces: [firstWith(a), a], current: 5) == .removeFromConch) // out of range
    // Another machine's project is keyed machine~id.
    let remote = Workspace(id: "sR", name: "r", projects: ["box~r1"])
    let s2 = Workspace(id: "sS", name: "s", projects: ["box~r1"])
    #expect(projectRemoval(api, machine: "box", workspaces: [firstWith(remote, s2), remote, s2], current: 1) == .leaveWorkspace(id: "sR"))
    #expect(projectRemoval(api, machine: "box", workspaces: [firstWith(remote, a), remote, a], current: 1) == .removeFromConch) // a has local r1, not box's
}

// A git project can be moved to another machine; a plain folder can't.
@Test func projectMenuOffersMove() {
    var snap = fixture()
    let node = TreeNode(id: "p:local|r1", kind: .project("local|r1"), title: "api")
    let i = snap.projects.firstIndex { $0.id == "r1" }!
    snap.projects[i].git = true
    let items = snap.menu(for: node, machine: "local", offerCloud: true)
    let move = items.firstIndex(of: RowMenuItem("Move to Another Machine…", .moveProject(project: "local|r1")))
    // Next to it, this Mac's projects can go to Conch Cloud (when offered).
    #expect(move != nil && items[move! + 1] == RowMenuItem("Move to Conch Cloud…", .moveToCloud(project: "local|r1")))
    let there = TreeNode(id: "p:box|r1", kind: .project("box|r1"), title: "api")
    #expect(!snap.menu(for: there, machine: "box", offerCloud: true).contains { if case .moveToCloud = $0.action { return true }; return false })
    snap.projects[i].git = false
    #expect(!snap.menu(for: node, machine: "local").contains { if case .moveProject = $0.action { return true }; return false })
    #expect(!snap.menu(for: node, machine: "local", offerCloud: true).contains { if case .moveToCloud = $0.action { return true }; return false })
}

// A project row's menu ends with Remove Project.
@Test func projectMenuOffersRemove() {
    let snap = fixture()
    let items = snap.menu(for: TreeNode(id: "p:local|r1", kind: .project("local|r1"), title: "api"), machine: "local")
    #expect(items.last == RowMenuItem("Remove Project…", .removeProject(project: "local|r1")))
    #expect(snap.menu(for: TreeNode(id: "p:local|r1", kind: .project("local|r1"), title: "api"), machine: "local", machineOnline: false).isEmpty)
}

// The phone icon: on while a phone is, amber while conch web runs off its
// relay, else quiet; and each phone's line in the list.
@Test func phonesInfo() throws {
    let j = #"{"running":true,"relay":"wss://relay.example.com","relay_connected":true,"relay_status":"connected since 09:41","devices":[{"id":"d1","name":"Amit's iPhone","permission":"full","machines":["busybox"],"created":"2026-11-07T10:00:00Z","connected":true,"route":"relay","since":"2026-11-08T09:00:00Z","last_seen":"2026-11-08T09:00:00Z"},{"id":"d2","name":"Pixel 9","permission":"reply","created":"2026-10-30T10:00:00Z","route":"direct","last_seen":"2026-11-08T07:00:00Z"},{"id":"d3","name":"iPad","permission":"view","created":"2026-09-30T10:00:00Z"}]}"#
    let p = try conchDecoder().decode(PhonesInfo.self, from: Data(j.utf8))
    #expect(p.devices?.count == 3 && p.onNow.map(\.id) == ["d1"] && p.icon == .on(1))
    #expect(p.tooltip == "On now: Amit's iPhone (through the relay)")
    let d = p.devices!
    #expect(d[0].reach == "reaches this Mac, busybox" && d[2].reach == "reaches this Mac")
    let now = ISO8601DateFormatter().date(from: "2026-11-08T09:30:00Z")!
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = TimeZone(identifier: "UTC")!
    #expect(d[0].seen(now: now, calendar: cal) == "via relay")
    #expect(d[1].seen(now: now, calendar: cal) == "2 h ago" && d[2].seen(now: now, calendar: cal) == "never connected")
    var x = d[1]
    x.lastSeen = now.addingTimeInterval(-30)
    #expect(x.seen(now: now, calendar: cal) == "just now")
    x.lastSeen = now.addingTimeInterval(-600)
    #expect(x.seen(now: now, calendar: cal) == "10 min ago")
    x.lastSeen = now.addingTimeInterval(-86400 * 1.2)
    #expect(x.seen(now: now, calendar: cal) == "yesterday")
    x.lastSeen = now.addingTimeInterval(-86400 * 9)
    #expect(x.seen(now: now, calendar: cal) == "9 days ago")
    x.connected = true
    #expect(x.seen(now: now, calendar: cal) == "direct")

    // Two on: counted, and both named.
    var two = p
    two.devices![1].connected = true
    #expect(two.icon == .on(2) && two.tooltip == "2 on now: Amit's iPhone (through the relay), Pixel 9 (direct)")
    // None on and the relay down while conch web runs: amber, saying why.
    let down = PhonesInfo(running: true, relay: "wss://r", relayConnected: false, relayStatus: "not connected: connection refused", devices: [])
    #expect(down.icon == .relayDown && down.tooltip.contains("connection refused"))
    // conch web stopped, or no relay: nothing to warn about here.
    #expect(PhonesInfo(running: false, relay: "wss://r", devices: []).icon == .idle)
    #expect(PhonesInfo(running: true, devices: []).icon == .idle && PhonesInfo().icon == .idle)
    // An empty list, and an older conch's bare one.
    let none = try conchDecoder().decode(PhonesInfo.self, from: Data(#"{"running":false,"devices":[]}"#.utf8))
    #expect(none.onNow.isEmpty && none.icon == .idle && none.tooltip.hasPrefix("Pair a phone"))
}

// New Sandbox… reads `conch sandbox providers -json` and runs `conch sandbox
// -provider P create` as the TUI's dialog does: numbers only for a
// provider that takes them, a named size for one whose machines come in
// them, a region where its file offers one, and nothing at all for one
// without its key.
@Test func newSandbox() throws {
    let j = #"[{"name":"daytona","label":"Daytona","ready":true,"adapted":false},{"name":"boat","label":"boat.dev","ready":false,"why":"set $BOAT_API_KEY","sizes":["small","default","large"]},{"name":"acme","label":"Acme","ready":true,"adapted":true,"file":"/x/acme.toml"}]"#
    let ps = try JSONDecoder().decode([SandboxProviderInfo].self, from: Data(j.utf8))
    #expect(ps.map(\.name) == ["daytona", "boat", "acme"])
    #expect(ps[0].takes == .snapshot && ps[1].takes == .sizes(["small", "default", "large"]))
    // Every provider is a file: from the registry, or one of your own.
    #expect(ps[0].origin == "registry" && ps[2].origin == "your file")
    #expect(ps[1].offersSetKey && !ps[0].offersSetKey)

    var f = NewSandboxForm(provider: "daytona")
    #expect(try f.arguments(for: ps[0]).get() == ["sandbox", "-provider", "daytona", "create"])
    f.label = " fix-login "
    f.snapshot = "conch-dev"
    f.region = "eu"
    f.cpu = "2"
    f.memory = " 4 "
    #expect(try f.arguments(for: ps[0]).get() == ["sandbox", "-provider", "daytona", "create", "-label", "fix-login", "-snapshot", "conch-dev", "-region", "eu", "-cpu", "2", "-memory", "4"])
    for bad in ["0", "-1", "two", "1.5"] {
        f.cpu = bad
        #expect(throws: NewSandboxError.self) { try f.arguments(for: ps[0]).get() }
    }

    // Not set up: refused, saying what to set.
    let b = NewSandboxForm(provider: "boat")
    if case .failure(let e) = b.arguments(for: ps[1]) { #expect(e.message == "set $BOAT_API_KEY") } else { Issue.record("boat without its key was sent") }

    // A named size goes as -size, and no numbers; a size it has not is refused.
    var ready = ps[1]
    ready.ready = true
    var n = NewSandboxForm(provider: "boat")
    n.size = "large"
    n.cpu = "8"
    #expect(try n.arguments(for: ready).get() == ["sandbox", "-provider", "boat", "create", "-size", "large"])
    n.size = "xlarge"
    #expect(throws: NewSandboxError.self) { try n.arguments(for: ready).get() }
    // The wrong provider's info is not used.
    #expect(throws: NewSandboxError.self) { try n.arguments(for: ps[0]).get() }
}

// What a provider's file lets be chosen (`conch sandbox -provider P
// settings -json`): its card in Settings shows those fields and offers
// their choices; the older keys only while they hold something.
@Test func sandboxSettingsFromTheFile() throws {
    let j = #"{"name":"daytona","label":"Daytona","key_env":"DAYTONA_API_KEY","ready":true,"settings":[{"key":"region","label":"Region","choices":[{"value":"us"},{"value":"eu"}]},{"key":"image","label":"Default image","free":true,"choices":[],"error":"answered 500"}],"size":{"cpu":[1,4],"memory_gib":[1,8],"disk_gib":[1,10]},"chosen":{"region":"eu","cpu":2},"can":{"snapshots":true}}"#
    let d = try JSONDecoder().decode(SandboxSettingsInfo.self, from: Data(j.utf8))
    #expect(d.setting("region")?.values == ["us", "eu"] && d.setting("image")?.error == "answered 500")
    #expect(d.chosen.region == "eu" && d.chosen.cpu == 2 && d.size.limits)
    for key in ["region", "image", "cpu", "memory", "disk", "api_key", "env", "idle_stop"] { #expect(d.shows(key), "\(key)") }
    #expect(!d.shows("size") && !d.shows("target") && d.shows("target", value: "eu") && !d.shows("snapshot", value: ""))
    #expect(d.suggestions("region") == ["us", "eu"] && d.suggestions("image") == nil)

    let b = try JSONDecoder().decode(SandboxSettingsInfo.self, from: Data(#"{"name":"boat","label":"boat.dev","ready":false,"why":"set $BOAT_API_KEY","settings":[],"size":{"names":["small","default","large"]},"chosen":{}}"#.utf8))
    #expect(!b.shows("region") && !b.shows("image") && b.shows("size") && !b.shows("cpu") && !b.size.limits)
    #expect(b.suggestions("size") == ["small", "default", "large"])
}

// "choices": null (choices that could not be read, from an older conch)
// must not fail the whole decode: the sheet would lose region, image and size.
@Test func sandboxSettingsToleratesNullChoices() throws {
    let j = #"{"name":"d","label":"D","ready":true,"settings":[{"key":"region","label":"Region","choices":null,"error":"answered 500"},{"key":"image","label":"Image","choices":[{"value":"ubuntu"}]}],"size":{"names":["small"]},"chosen":{}}"#
    let d = try JSONDecoder().decode(SandboxSettingsInfo.self, from: Data(j.utf8))
    #expect(d.setting("region")?.choices == [] && d.setting("region")?.error == "answered 500")
    #expect(d.setting("image")?.values == ["ubuntu"] && d.suggestions("region") == nil && d.suggestions("size") == ["small"])
}

// A pane is named as conch's commands take it: p12 here, busybox:p12 on
// another machine (its ID when the label can't be typed). The row menu
// copies it, and the palette finds a pane by it.
@Test func paneRefs() throws {
    #expect(paneRef(machine: "local", label: nil, pane: "p3") == "p3")
    #expect(paneRef(machine: "", label: "x", pane: "p3") == "p3")
    #expect(paneRef(machine: "busybox-1", label: "busybox", pane: "p3") == "busybox:p3")
    #expect(paneRef(machine: "lab-2", label: "lab box", pane: "p3") == "lab-2:p3")
    #expect(paneRef(machine: "odd", label: "a:b", pane: "p3") == "odd:p3")
    #expect(paneRef(machine: "gone", label: nil, pane: "p3") == "gone:p3")
    #expect(paneRef(machine: "gone", label: "", pane: "p3") == "gone:p3")

    // A label the commands would not find this machine by is not used:
    // shared with another (two logins to one host), "local", another's
    // ID, with any space in it, or shared with a disabled machine.
    let among = [MachineEntry(id: "devbox", label: "devbox"), MachineEntry(id: "devbox-2", label: "devbox"),
                 MachineEntry(id: "loc", label: "local"), MachineEntry(id: "bb", label: "busybox"),
                 MachineEntry(id: "x", label: "bb"), MachineEntry(id: "old", label: "gpu", enabled: false),
                 MachineEntry(id: "gpu-1", label: "gpu")]
    #expect(paneRef(machine: "devbox", label: "devbox", pane: "p3", among: among) == "devbox:p3")
    #expect(paneRef(machine: "devbox-2", label: "devbox", pane: "p3", among: among) == "devbox-2:p3")
    #expect(paneRef(machine: "loc", label: "local", pane: "p3", among: among) == "loc:p3")
    #expect(paneRef(machine: "loc", label: "local", pane: "p3") == "loc:p3")
    #expect(paneRef(machine: "bb", label: "busybox", pane: "p3", among: among) == "busybox:p3")
    #expect(paneRef(machine: "x", label: "bb", pane: "p3", among: among) == "x:p3")
    #expect(paneRef(machine: "gpu-1", label: "gpu", pane: "p3", among: among) == "gpu-1:p3")
    #expect(paneRef(machine: "tab", label: "lab\tbox", pane: "p3") == "tab:p3")
    #expect(paneRef(machine: "nl", label: "lab\nbox", pane: "p3") == "nl:p3")
    let all = MachineEntry.all(machinesJSON: Data(#"{"machines":[{"id":"a","label":"a"},{"id":"b","label":"b","enabled":false},{"id":"local","label":"x"}]}"#.utf8))
    #expect(all.map(\.id) == ["a", "b"])
    #expect(MachineEntry.load(machinesJSON: Data(#"{"machines":[{"id":"a","label":"a"},{"id":"b","label":"b","enabled":false}]}"#.utf8)).map(\.id) == ["a"])
    #expect(MachineEntry.all(machinesJSON: nil).isEmpty)

    let s = fixture()
    let local = s.menu(for: TreeNode(id: "pane:local|p1", kind: .agent("local|p1"), title: "claude"), machine: "local")
    #expect(local.contains { $0.title == "Copy Pane ID (p1)" && $0.action == .copy("p1") })
    let remote = s.menu(for: TreeNode(id: "pane:bb|p2", kind: .terminal("bb|p2"), title: "zsh"), machine: "bb", label: "busybox")
    #expect(remote.contains { $0.title == "Copy Pane ID (busybox:p2)" && $0.action == .copy("busybox:p2") })
    let shared = s.menu(for: TreeNode(id: "pane:bb|p2", kind: .terminal("bb|p2"), title: "zsh"), machine: "devbox-2", label: "devbox", among: among)
    #expect(shared.contains { $0.title == "Copy Pane ID (devbox-2:p2)" && $0.action == .copy("devbox-2:p2") })
    // Close stays last.
    #expect(remote.last.map { if case .close = $0.action { return true } else { return false } } == true)

    // The palette: the ID in each pane's detail, and typing it finds it.
    let (_, here, _) = s.paletteItems(machine: "local")
    #expect(here.first { $0.title == "zsh" }?.detail == "api · p2")
    #expect(filterPalette(here, query: "p3").first?.title == "bash")
    let (_, there, _) = s.paletteItems(machine: "bb", label: "busybox")
    #expect(there.first { $0.title == "bash" }?.detail == "busybox:p3")
    #expect(there.first { $0.title == "zsh" }?.detail == "api · busybox:p2")
    let (_, odd, _) = s.paletteItems(machine: "lab-2", label: "lab box")
    #expect(odd.first { $0.title == "bash" }?.detail == "lab box · lab-2:p3")
}

// A skill from GitHub: told from a folder as the server tells it, its
// source kept through a save, and a fetch's answer read.
@Test func librarySkillFromGitHub() throws {
    for yes in ["anthropics/skills", "anthropics/skills/skills/pdf", "anthropics/skills/skills/pdf@v1", "https://github.com/anthropics/skills/tree/main/skills/pdf", "github.com/o/r"] {
        #expect(isGitHubSkill(yes), "\(yes)")
    }
    for no in ["~/skills/review", "/opt/x", "./x/y", "justone", "", "https://gitlab.com/o/r", "o/r/../x", "o r/x"] {
        #expect(!isGitHubSkill(no), "\(no)")
    }
    let lib = try Library(servers: [], skills: []).addingSkill(name: "pdf", path: "/h/.config/conch/library/skills/pdf", agents: ["claude"], source: "anthropics/skills/skills/pdf")
    #expect(lib.skills.first?.source == "anthropics/skills/skills/pdf")
    // Saved and read back, the source is still there; a folder has none.
    let back = try JSONDecoder().decode(Library.self, from: JSONEncoder().encode(try lib.addingSkill(name: "mine", path: "~/s/mine", agents: [])))
    #expect(back.skills.first { $0.name == "pdf" }?.source == "anthropics/skills/skills/pdf")
    #expect(back.skills.first { $0.name == "mine" }?.source == nil)
    #expect(!String(decoding: try JSONEncoder().encode(back.skills.first { $0.name == "mine" }!), as: UTF8.self).contains("source"))
    let several = try JSONDecoder().decode(LibraryFetchResult.self, from: Data(#"{"source":"acme/many","found":["acme/many/skills/pdf","acme/many/skills/xlsx"]}"#.utf8))
    #expect(several.found?.count == 2 && several.path == nil)
}

// MARK: - CLI folders

/// A pane started by `conch ssh host`, as the server lists one.
func sshPane(_ id: String, _ host: String, args: [String] = []) -> PaneInfo {
    var p = PaneInfo(id: id, name: host)
    p.command = ["ssh"] + args + ["--", host]
    return p
}

// ui.json's folders as the TUI writes them: by section key, in order,
// members by id and name or by host; nameless folders and odd shapes
// dropped rather than failing the rest.
@Test func foldersLoad() {
    let ui = #"{"folders":{"/3":[{"name":"research","members":[{"id":"p1","name":"docs"}]},{"name":""}],"/11":[{"name":"prod","members":[{"host":"db-1"}]}],"busybox~/4":[{"name":"logs"}],"bad":7}}"#
    let fs = loadFolders(uiJSON: Data(ui.utf8))
    #expect(fs["/3"] == [Folder(name: "research", members: [FolderMember(name: "docs", id: "p1")])])
    #expect(fs["/11"]?.first?.hosts == ["db-1"])
    #expect(fs["busybox~/4"] == [Folder(name: "logs")])
    #expect(fs["bad"] == nil)
    #expect(loadFolders(uiJSON: nil).isEmpty && loadFolders(uiJSON: Data("[]".utf8)).isEmpty)
    #expect(folderKey(machine: "local", section: .ssh) == "/11" && folderKey(machine: "busybox", section: .agents) == "busybox~/3")
    #expect(folderFold("/11", "prod") == "folder:/11/prod")
}

// A folder holds a pane by id, only while the name written down agrees
// (an id handed out again to another pane is not it), and a pane is in one
// folder: the first that claims it.
@Test func folderClaims() {
    let a = PaneInfo(id: "p1", name: "zsh"), b = PaneInfo(id: "p2", name: "zsh"), c = PaneInfo(id: "p3", name: "vim")
    let f = Folder(name: "f", members: [FolderMember(name: "zsh", id: "p2"), FolderMember(name: "other", id: "p3"), FolderMember(id: "p9")])
    var taken: Set<String> = []
    #expect(f.claim([a, b, c], taken: &taken).map(\.id) == ["p2"])
    #expect(Folder(name: "g", members: [FolderMember(id: "p2"), FolderMember(id: "p1")]).claim([a, b], taken: &taken).map(\.id) == ["p1"])
    #expect(Folder(name: "e").claim([a], taken: &taken).isEmpty)
}

// Making, renaming and removing folders, and moving things in and out,
// leave the rest of ui.json alone; a bad name or a clash is refused, and a
// file that is not conch's is never written over.
@Test func folderEdits() throws {
    let ui = #"{"expanded":{"x":true},"spaces":[{"id":"w2","folders":["/3\nold"]}],"first_space":{"name":"Home"}}"#
    var d = try FolderEdit.adding(" eng ", key: "/3", workspace: "w2", in: Data(ui.utf8))
    #expect(loadFolders(uiJSON: d)["/3"]?.map(\.name) == ["eng"])
    #expect(Workspace.load(uiJSON: d)[1].folders == ["/3\nold", "/3\neng"])
    #expect(loadFolds(uiJSON: d) == ["x": true])
    #expect(throws: ConchError.self) { try FolderEdit.adding("eng", key: "/3", workspace: "w2", in: d) }
    #expect(throws: ConchError.self) { try FolderEdit.adding("", key: "/3", workspace: "w2", in: d) }
    #expect(throws: ConchError.self) { try FolderEdit.adding("a\u{7}b", key: "/3", workspace: "w2", in: d) }
    #expect(throws: ConchError.self) { try FolderEdit.adding(String(repeating: "x", count: 65), key: "/3", workspace: "w2", in: d) }
    #expect(throws: ConchError.self) { try FolderEdit.adding("x", key: "/3", workspace: "first", in: Data("[1]".utf8)) }
    // Made in the first workspace, it is kept in first_space, beside its name.
    d = try FolderEdit.adding("ops", key: "/4", workspace: "first", in: d)
    #expect(Workspace.load(uiJSON: d)[0].folders == ["/4\nops"] && Workspace.load(uiJSON: d)[0].name == "Home")
    #expect(Workspace.load(uiJSON: d)[0].claimedFolders == ["/3\nold", "/3\neng"])

    // In and out: one of two panes called zsh moves, the other stays.
    let a = PaneInfo(id: "p1", name: "zsh"), b = PaneInfo(id: "p2", name: "zsh")
    d = try FolderEdit.moving(a, to: "eng", key: "/3", panes: [a, b], workspace: "w2", in: d)
    d = try FolderEdit.moving(b, to: "eng", key: "/3", panes: [a, b], workspace: "w2", in: d)
    #expect(loadFolders(uiJSON: d)["/3"]?.first?.members == [FolderMember(name: "zsh", id: "p1"), FolderMember(name: "zsh", id: "p2")])
    d = try FolderEdit.moving(b, to: nil, key: "/3", panes: [a, b], workspace: "w2", in: d)
    #expect(loadFolders(uiJSON: d)["/3"]?.first?.members == [FolderMember(name: "zsh", id: "p1")])
    // To a folder not there yet: made on the way, in that workspace.
    d = try FolderEdit.moving(a, to: "new", key: "/3", panes: [a, b], workspace: "w2", in: d)
    #expect(loadFolders(uiJSON: d)["/3"]?.map(\.name) == ["eng", "new"])
    #expect(loadFolders(uiJSON: d)["/3"]?.first?.members.isEmpty == true) // moved, not copied
    #expect(Workspace.load(uiJSON: d)[1].folders.contains("/3\nnew"))

    // Renamed: members and every workspace's list follow.
    d = try FolderEdit.renaming("new", to: "build", key: "/3", in: d)
    #expect(loadFolders(uiJSON: d)["/3"]?.last == Folder(name: "build", members: [FolderMember(name: "zsh", id: "p1")]))
    #expect(Workspace.load(uiJSON: d)[1].folders.contains("/3\nbuild") && !Workspace.load(uiJSON: d)[1].folders.contains("/3\nnew"))
    #expect(throws: ConchError.self) { try FolderEdit.renaming("build", to: "eng", key: "/3", in: d) }
    #expect(throws: ConchError.self) { try FolderEdit.renaming("gone", to: "x", key: "/3", in: d) }
    #expect(try FolderEdit.renaming("build", to: "build", key: "/3", in: d) == d)

    // Removed: gone from the section and from every workspace; the
    // section's key goes with its last folder.
    d = try FolderEdit.removing("build", key: "/3", in: d)
    d = try FolderEdit.removing("eng", key: "/3", in: d)
    #expect(loadFolders(uiJSON: d)["/3"] == nil && loadFolders(uiJSON: d)["/4"]?.map(\.name) == ["ops"])
    #expect(Workspace.load(uiJSON: d)[1].folders == ["/3\nold"])
    #expect(try FolderEdit.removing("none", key: "/9", in: d) == d)
}

// A saved host goes in an SSH folder as a host, and any session to it held
// in a folder as a pane comes out of there, since a host's sessions follow it.
@Test func folderHosts() throws {
    let s1 = sshPane("p5", "db-1")
    var d = try FolderEdit.adding("staging", key: "/11", workspace: "first", in: nil)
    d = try FolderEdit.moving(s1, to: "staging", key: "/11", panes: [s1], workspace: "first", in: d)
    d = try FolderEdit.movingHost("db-1", to: "prod", key: "/11", sessions: [s1], workspace: "first", in: d)
    let fs = loadFolders(uiJSON: d)["/11"] ?? []
    #expect(fs.map(\.name) == ["staging", "prod"])
    #expect(fs[0].members.isEmpty && fs[1].members == [FolderMember(host: "db-1")])
    d = try FolderEdit.movingHost("db-1", to: "staging", key: "/11", sessions: [s1], workspace: "first", in: d)
    #expect(loadFolders(uiJSON: d)["/11"]?.map(\.hosts) == [["db-1"], []])
    d = try FolderEdit.movingHost("db-1", to: nil, key: "/11", sessions: [s1], workspace: "first", in: d)
    #expect(loadFolders(uiJSON: d)["/11"]?.allSatisfy { $0.hosts.isEmpty } == true)
}

// The CLI as the TUI lists it: Agents, Terminals, SSH, each with its
// folders first (folded until opened) and then what is in none; a saved
// host's sessions in its folder and the host itself while none is open;
// an empty folder still shown, a section with nothing at all left out.
@Test func cliSectionsAndFolders() {
    var agent = PaneInfo(id: "p1", name: "docs", agent: AgentStatus(name: "claude", state: .done))
    agent.customName = true
    let codex = PaneInfo(id: "p2", name: "scratch", agent: AgentStatus(name: "codex", state: .working))
    let zsh = PaneInfo(id: "p3", name: "zsh")
    let api = sshPane("p4", "api-1"), other = sshPane("p6", "loose")
    let s = Snapshot(panes: [agent, codex, zsh, api, other])
    let hosts = [SavedHost(host: "api-1"), SavedHost(host: "db-1", name: "DB"), SavedHost(host: "free")]
    let folders: [String: [Folder]] = [
        "/3": [Folder(name: "research", members: [FolderMember(name: "docs", id: "p1")])],
        "/11": [Folder(name: "prod", members: [FolderMember(host: "api-1"), FolderMember(host: "db-1"), FolderMember(host: "never-saved")]),
                Folder(name: "empty")],
    ]
    let cli = s.tree(machine: "local", savedHosts: hosts, folders: folders).children!.first { $0.kind == .cli("local") }!
    #expect(cli.children!.map(\.title) == ["Agents", "Terminals", "SSH"])
    #expect(cli.children!.map(\.fold) == ["m:local/agents", "m:local/terminals", "m:local/ssh"])
    let agents = cli.children![0].children!
    #expect(agents.map(\.title) == ["research", "scratch"])
    #expect(agents[0].kind == .folder(machine: "local", section: .agents, name: "research"))
    #expect(agents[0].children!.map(\.id) == ["pane:local|p1"] && agents[0].badge == "1")
    #expect(agents[0].fold == "folder:/3/research" && agents[0].foldDefault == false)
    #expect(cli.children![1].children!.map(\.title) == ["zsh"])
    let ssh = cli.children![2].children!
    #expect(ssh.map(\.title) == ["prod", "empty", "loose", "free"])
    #expect(ssh[0].children!.map(\.id) == ["pane:local|p4", "host:db-1"] && ssh[0].badge == "2")
    #expect(ssh[1].children!.isEmpty && ssh[1].badge == "")
    #expect(cli.children![2].badge == "4") // two sessions, two idle hosts
    // Nothing but a folder: the section is there for it, and the CLI too.
    let bare = Snapshot().tree(machine: "local", folders: ["/4": [Folder(name: "ops")]]).children!
    #expect(bare.first?.children?.map(\.title) == ["Terminals"])
    #expect(bare.first?.children?.first?.children?.map(\.title) == ["ops"])
    #expect(bare.first?.children?.first?.badge == "") // nothing in it yet: no 0
    // Another machine's folders are its own.
    #expect(Snapshot(panes: [zsh]).tree(machine: "box", folders: folders).children!.first!.children!.first!.children!.map(\.title) == ["zsh"])
    #expect(cli.children![2].machine == "local" && ssh[0].machine == "local")
}

// A workspace shows the folders made in it; the first, those no other
// made; any workspace, one holding a pane it shows or a saved host it lists.
@Test func foldersInWorkspaces() {
    let zsh = PaneInfo(id: "p3", name: "zsh")
    var w2 = Workspace(id: "w2", name: "b", panes: ["local|p3"])
    w2.folders = ["/4\nmine"]
    var first = Workspace(name: "", first: true)
    first.claimedFolders = ["/4\nmine"]
    let mine = Folder(name: "mine"), loose = Folder(name: "loose")
    let holding = Folder(name: "holding", members: [FolderMember(name: "zsh", id: "p3")])
    let hosting = Folder(name: "hosting", members: [FolderMember(host: "db")])
    #expect(w2.shows(folder: mine, key: "/4", panes: [zsh]) && !w2.shows(folder: loose, key: "/4", panes: []))
    #expect(w2.shows(folder: holding, key: "/4", panes: [zsh]) && !w2.shows(folder: hosting, key: "/11", panes: []))
    var w3 = w2
    w3.hosts = ["db"]
    #expect(w3.shows(folder: hosting, key: "/11", panes: [])) // its host is listed here
    #expect(!first.shows(folder: mine, key: "/4", panes: []) && first.shows(folder: loose, key: "/4", panes: []))
}

// Move to Folder ticks where it is now and offers out of it; the CLI's
// sections and folders have menus of their own.
@Test func folderMenus() {
    let zsh = PaneInfo(id: "p3", name: "zsh")
    let s = Snapshot(panes: [zsh])
    let folders: [String: [Folder]] = ["/4": [Folder(name: "a"), Folder(name: "b", members: [FolderMember(name: "zsh", id: "p3")])]]
    let row = TreeNode(id: "pane:local|p3", kind: .terminal("local|p3"), title: "zsh")
    let move = s.menu(for: row, machine: "local", folders: folders).first { $0.title == "Move to Folder" }!
    #expect(move.children.map(\.title) == ["a", "✓ b", "", "New Folder…", "Out of Any Folder"])
    #expect(move.children[0].action == .moveToFolder(.pane("local|p3"), folder: "a"))
    #expect(move.children.last?.action == .moveToFolder(.pane("local|p3"), folder: nil))
    // A pane in a project has no folder to go in.
    var inProject = zsh
    inProject.projectID = "r1"
    let ps = Snapshot(panes: [inProject], projects: [ProjectInfo(id: "r1", name: "api", path: "/src/api")])
    #expect(!ps.menu(for: row, machine: "local", folders: folders).contains { $0.title == "Move to Folder" })

    let sec = TreeNode(id: "cs:local:11", kind: .cliSection(machine: "local", section: .ssh), title: "SSH")
    #expect(s.menu(for: sec, machine: "local").map(\.action) == [.newFolder(machine: "local", section: .ssh), .sshToHost])
    #expect(s.menu(for: sec, machine: "local", machineOnline: false).map(\.action) == [.newFolder(machine: "local", section: .ssh)])
    let agents = TreeNode(id: "cs:box:3", kind: .cliSection(machine: "box", section: .agents), title: "Agents")
    #expect(s.menu(for: agents, machine: "box").last?.action == .startAgent(machine: "box", cwd: nil, inProject: false))
    let f = TreeNode(id: "folder:local:4:b", kind: .folder(machine: "local", section: .terminals, name: "b"), title: "b")
    #expect(s.menu(for: f, machine: "local").map(\.action) == [.renameFolder(machine: "local", section: .terminals, name: "b"),
                                                               .newFolder(machine: "local", section: .terminals), .divider,
                                                               .removeFolder(machine: "local", section: .terminals, name: "b")])
    #expect(f.machine == "local" && agents.machine == "box")
    // CLI's own menu: a folder in any of its sections.
    let cli = TreeNode(id: "cli:local", kind: .cli("local"), title: "CLI")
    let nf = s.menu(for: cli, machine: "local").last!
    #expect(nf.children.map(\.action) == FolderSection.allCases.map { .newFolder(machine: "local", section: $0) })
}

// Workspace's buttons: Add Project…, and a new task in each project; CLI's:
// a folder menu, agents with a terminal and (here) ssh. Offline, Workspace
// has none and CLI only its folders.
@Test func workspaceAndCLIButtons() {
    let s = Snapshot(panes: [PaneInfo(id: "p3", name: "zsh")], projects: [ProjectInfo(id: "r1", name: "api", path: "/src/api")])
    let ws = TreeNode(id: "ws:local", kind: .workspace("local"), title: "Workspace")
    let wb = s.rowButtons(for: ws, machine: "local")!
    #expect(wb.primary?.action == .addProject(machine: "local") && wb.primaryIcon == "plus")
    #expect(wb.tasks == [RowMenuItem("New Task in api…", .newTask(project: "local|r1"))])
    #expect(s.rowButtons(for: ws, machine: "local", machineOnline: false) == nil)
    let cli = TreeNode(id: "cli:local", kind: .cli("local"), title: "CLI")
    let cb = s.rowButtons(for: cli, machine: "local")!
    #expect(cb.primaryIcon == "folder-plus" && cb.primary?.children.count == 3 && cb.ssh && cb.agentMachine == "local")
    #expect(cb.start(nil) == .newTerminal(machine: "local", cwd: nil, inProject: false))
    #expect(s.rowButtons(for: TreeNode(id: "cli:box", kind: .cli("box"), title: "CLI"), machine: "box")?.ssh == false)
    let off = s.rowButtons(for: cli, machine: "local", machineOnline: false)!
    #expect(off.agentMachine == nil && !off.ssh && off.primary != nil)
}

// A saved host edited keeps its place in the list; the ssh command copied
// is quoted for a shell where a word needs it.
@Test func hostEditsAndCommands() throws {
    let ui = #"{"saved_ssh":["a","b","c"]}"#
    let d = try savingHost(SavedHost(host: "b", name: "Bee", args: ["-p", "22"]), in: Data(ui.utf8))
    #expect(loadSavedHosts(uiJSON: d).map(\.host) == ["a", "b", "c"] && loadSavedHosts(uiJSON: d)[1].name == "Bee")
    #expect(sshCommandLine(host: "me@box", args: ["-p", "2222"]) == "ssh -p 2222 me@box")
    #expect(sshCommandLine(host: "box", args: ["-o", "ProxyCommand=ssh -W %h:%p jump"]) == "ssh -o 'ProxyCommand=ssh -W %h:%p jump' box")
    #expect(sshCommandLine(host: "it's", args: []) == #"ssh 'it'\''s'"#)
}

// A workspace tab's summary: its running agents and terminals, and the
// agents waiting for you — exited panes and other workspaces' left out.
@Test func workspaceSummaries() {
    var gone = PaneInfo(id: "p4", name: "old", agent: AgentStatus(name: "codex", state: .blocked))
    gone.state = "exited"
    let s = Snapshot(panes: [
        PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .blocked)),
        PaneInfo(id: "p2", name: "codex", agent: AgentStatus(name: "codex", state: .working)),
        PaneInfo(id: "p3", name: "zsh"),
        gone,
    ])
    #expect(s.summary(in: nil) == WorkspaceSummary(agents: 2, terminals: 1, waiting: 1))
    let w2 = Workspace(id: "w2", name: "b", panes: ["local|p3"])
    #expect(s.summary(in: w2) == WorkspaceSummary(terminals: 1))
    #expect(Snapshot().summary(in: nil) == WorkspaceSummary())
    #expect(WorkspaceSummary(agents: 2, terminals: 1, waiting: 1).text == "2 agents, 1 terminal · 1 waiting for you")
    #expect(WorkspaceSummary(agents: 1).text == "1 agent")
    #expect(WorkspaceSummary(terminals: 3).text == "3 terminals")
    #expect(WorkspaceSummary().text == "nothing running")
    #expect(WorkspaceSummary(agents: 1, waiting: 1) + WorkspaceSummary(terminals: 2) == WorkspaceSummary(agents: 1, terminals: 2, waiting: 1))
}

// MARK: - Project groups

// Workspace lists each group with its projects under it in the group's
// order, then the projects in none; a project in two groups under both,
// with an id of its own the second time; a group the workspace shows none
// of is left out.
@Test func groupsInTheTree() {
    var s = Snapshot(panes: [PaneInfo(id: "p1", name: "claude", agent: AgentStatus(name: "claude", state: .blocked), projectID: "r2")],
                     projects: [ProjectInfo(id: "r1", name: "spring", path: "/s"), ProjectInfo(id: "r2", name: "web", path: "/w"),
                                ProjectInfo(id: "r3", name: "specs", path: "/x"), ProjectInfo(id: "r4", name: "conch", path: "/c")],
                     groups: [GroupInfo(name: "clinic", projects: ["r3", "r1", "r2", "r9"]), GroupInfo(name: "api", projects: ["r1"])])
    let ws = s.tree(machine: "box").children!.first { $0.kind == .workspace("box") }!
    #expect(ws.children!.map(\.title) == ["clinic", "api", "conch"])
    let clinic = ws.children![0]
    #expect(clinic.kind == .group(machine: "box", name: "clinic") && clinic.machine == "box")
    #expect(clinic.children!.map(\.title) == ["specs", "spring", "web"]) // its order; r9 is not here
    #expect(clinic.detail == "3 repos" && clinic.badge == "⚑1" && clinic.fold == "grp:box:clinic")
    #expect(ws.children![1].children!.map(\.id) == ["p:box|r1@api"]) // listed twice, told apart
    #expect(ws.badge == "4") // projects, not rows
    #expect(s.groups(of: "r1").map(\.name) == ["clinic", "api"])
    // In a workspace that shows none of a group's projects, no group.
    let w2 = Workspace(id: "w2", name: "b", projects: ["r4"])
    #expect(s.tree(machine: "local", in: w2).children!.first!.children!.map(\.title) == ["conch"])
    s.groups = []
    #expect(s.tree(machine: "box").children!.first!.children!.map(\.title) == ["spring", "web", "specs", "conch"])
}

// A project's menu groups it with another or adds it to a group it is not
// in, and takes it out of those it is; Workspace makes a group; a group's
// menu renames it, its notes, adds and takes out projects, and removes it.
// None of it where the server has no groups.
@Test func groupMenus() {
    let s = Snapshot(projects: [ProjectInfo(id: "r1", name: "spring", path: "/s"), ProjectInfo(id: "r2", name: "web", path: "/w"),
                                ProjectInfo(id: "r3", name: "specs", path: "/x")],
                     groups: [GroupInfo(name: "clinic", projects: ["r1", "r2"], notes: "API first")])
    let r3 = TreeNode(id: "p:box|r3", kind: .project("box|r3"), title: "specs")
    let m3 = s.menu(for: r3, machine: "box")
    let with = m3.first { $0.title == "Group With" }!
    #expect(with.children.map(\.title) == ["spring", "web", "", "Add to clinic"])
    #expect(with.children[0].action == .groupWith(project: "box|r3", other: "box|r1"))
    #expect(with.children.last?.action == .addToGroup(project: "box|r3", group: "clinic"))
    #expect(!m3.contains { $0.title.hasPrefix("Take Out of") })
    let m1 = s.menu(for: TreeNode(id: "p:box|r1", kind: .project("box|r1"), title: "spring"), machine: "box")
    #expect(m1.contains { $0.action == .takeOutOfGroup(project: "box|r1", group: "clinic") && $0.title == "Take Out of clinic" })
    #expect(!(m1.first { $0.title == "Group With" }?.children.contains { $0.title == "Add to clinic" } ?? true))
    #expect(!s.menu(for: r3, machine: "box", canGroup: false).contains { $0.title == "Group With" })

    let ws = TreeNode(id: "ws:box", kind: .workspace("box"), title: "Workspace")
    #expect(s.menu(for: ws, machine: "box").contains { $0.action == .newGroup(machine: "box") })
    #expect(!s.menu(for: ws, machine: "box", canGroup: false).contains { $0.action == .newGroup(machine: "box") })
    #expect(!Snapshot(projects: [ProjectInfo(id: "r1", name: "a", path: "/a")]).menu(for: ws, machine: "box").contains { $0.action == .newGroup(machine: "box") })

    let g = TreeNode(id: "grp:box:clinic", kind: .group(machine: "box", name: "clinic"), title: "clinic")
    let gm = s.menu(for: g, machine: "box", canGroupTask: false)
    #expect(s.menu(for: g, machine: "box").first?.action == .newGroupTask(machine: "box", group: "clinic"))
    #expect(!s.menu(for: g, machine: "box", machineOnline: false).contains { $0.action == .newGroupTask(machine: "box", group: "clinic") })
    #expect(gm.map(\.title) == ["Rename Group…", "Edit Notes for the Agents…", "Add a Project", "Take a Project Out", "", "Remove Group (Projects Stay)"])
    #expect(gm[2].children.map(\.action) == [.addToGroup(project: "box|r3", group: "clinic")])
    #expect(gm[3].children.map(\.action) == [.takeOutOfGroup(project: "box|r1", group: "clinic"), .takeOutOfGroup(project: "box|r2", group: "clinic")])
    #expect(gm.last?.action == .removeGroup(machine: "box", name: "clinic"))
    #expect(s.menu(for: TreeNode(id: "grp:box:x", kind: .group(machine: "box", name: "x"), title: "x"), machine: "box").isEmpty)
}

// A group from the server, notes and all; an older server's answer
// without a list is no groups.
@Test func groupListDecodes() throws {
    let l = try JSONDecoder().decode(GroupList.self, from: Data(#"{"groups":[{"name":"clinic","projects":["r1","r2"],"notes":"n"}]}"#.utf8))
    #expect(l.groups == [GroupInfo(name: "clinic", projects: ["r1", "r2"], notes: "n")])
    #expect(try JSONDecoder().decode(GroupList.self, from: Data("{}".utf8)).groups == nil)
}

// A group row's tooltip: each repo with its running agents by state, the
// branches checked out beside the main one, and what is uncommitted —
// exited panes and repos not in the snapshot left out.
@Test func groupRepoSummaries() {
    var gone = PaneInfo(id: "p4", name: "x", agent: AgentStatus(name: "codex", state: .working), projectID: "r1")
    gone.state = "exited"
    var spring = ProjectInfo(id: "r1", name: "spring", path: "/s", worktrees: [WorktreeInfo(path: "/s", branch: "main", main: true),
                                                                                  WorktreeInfo(path: "/s-feat", branch: "feat")])
    spring.worktrees![0].status = GitStatus(files: 1, added: 10, deleted: 2)
    spring.worktrees![1].status = GitStatus(files: 2, added: 30)
    let s = Snapshot(panes: [PaneInfo(id: "p1", name: "a", agent: AgentStatus(name: "claude", state: .working), projectID: "r1"),
                             PaneInfo(id: "p2", name: "b", agent: AgentStatus(name: "codex", state: .blocked), projectID: "r1"),
                             PaneInfo(id: "p3", name: "zsh", projectID: "r2"), gone],
                     projects: [spring, ProjectInfo(id: "r2", name: "web", path: "/w")])
    let rs = s.repoSummaries(GroupInfo(name: "clinic", projects: ["r1", "r2", "r9"]))
    #expect(rs.map(\.name) == ["spring", "web"])
    #expect(rs[0].working == 1 && rs[0].waiting == 1 && rs[0].checkouts == 1 && rs[0].files == 3 && rs[0].added == 40 && rs[0].deleted == 2)
    #expect(rs[0].line == "spring — 1 working, 1 waiting · 1 branch checked out · 3 files changed (+40 −2)")
    #expect(rs[1].line == "web — no agents")
}

// A group's tasks come first under it: each its agent, then the task's
// branch in each repo — that project's own branch row, with its badge —
// and its counts; the task's agent is not listed again in CLI, though it
// belongs to no project. A task's menu pushes, opens pull requests and
// removes it; the group's + starts one.
@Test func groupTasksInTheTree() {
    var spring = ProjectInfo(id: "r1", name: "spring", path: "/s", worktrees: [WorktreeInfo(path: "/s", branch: "main", main: true),
                                                                                  WorktreeInfo(path: "/s.worktrees/add-search", branch: "add-search")])
    spring.branches = [BranchInfo(name: "main"), BranchInfo(name: "add-search", baseAhead: 2)]
    let task = GroupTask(branch: "add-search", folder: "/h/tasks/clinic/add-search", projects: ["r1", "r2"], panes: ["p9"])
    let s = Snapshot(panes: [PaneInfo(id: "p9", name: "claude", agent: AgentStatus(name: "claude", state: .working)),
                             PaneInfo(id: "p3", name: "zsh")],
                     projects: [spring, ProjectInfo(id: "r2", name: "web", path: "/w")],
                     groups: [GroupInfo(name: "clinic", projects: ["r1", "r2"], tasks: [task])])
    let top = s.tree(machine: "box").children!
    let clinic = top.first { $0.kind == .workspace("box") }!.children![0]
    #expect(clinic.children!.map(\.title) == ["add-search", "spring", "web"])
    #expect(clinic.detail == "2 repos" && clinic.badge == "⠋1")
    let t = clinic.children![0]
    #expect(t.kind == .groupTask(machine: "box", group: "clinic", branch: "add-search") && t.machine == "box")
    #expect(t.children!.map(\.id) == ["pane:box|p9", "gtb:box:clinic:add-search:r1", "gtb:box:clinic:add-search:r2"])
    #expect(t.children![1].kind == .branch(project: "box|r1", name: "add-search", checkedOut: true) && t.children![1].title == "spring")
    #expect(t.detail == "2 repos" && t.badge == "⠋1")
    // The task's agent is under its task, not in CLI.
    let cli = top.first { $0.kind == .cli("box") }!
    #expect(cli.badge == "1" && !(cli.children ?? []).flatMap { $0.children ?? [] }.contains { $0.id == "pane:box|p9" })
    #expect(s.groupTask(of: "p9")?.task.branch == "add-search" && s.groupTask(of: "p3") == nil)

    let tm = s.menu(for: t, machine: "box")
    #expect(tm.map(\.title) == ["Open Task Page", "Open Its Agent", "Push add-search in Every Repo", "Open Pull Requests in Every Repo…", "",
                                "Copy Task Folder", "", "Remove Task (Branches Stay)…"])
    #expect(tm[0].action == .openGroupTask(machine: "box", group: "clinic", branch: "add-search"))
    #expect(tm[2].action == .groupTaskPush(machine: "box", group: "clinic", branch: "add-search"))
    #expect(tm.last?.action == .removeGroupTask(machine: "box", group: "clinic", branch: "add-search"))
    #expect(s.menu(for: t, machine: "local").contains { $0.action == .reveal("/h/tasks/clinic/add-search") })
    #expect(!s.menu(for: t, machine: "box", machineOnline: false).contains { $0.action == .groupTaskPush(machine: "box", group: "clinic", branch: "add-search") })
    #expect(s.menu(for: TreeNode(id: "x", kind: .groupTask(machine: "box", group: "clinic", branch: "gone"), title: "gone"), machine: "box").isEmpty)
    #expect(s.rowButtons(for: clinic, machine: "box")?.primary?.action == .newGroupTask(machine: "box", group: "clinic"))
    #expect(s.rowButtons(for: clinic, machine: "box", machineOnline: false) == nil)
}

@Test func groupTaskDecodes() throws {
    let l = try JSONDecoder().decode(GroupList.self, from: Data(#"{"groups":[{"name":"c","projects":["r1"],"tasks":[{"branch":"b","folder":"/f","projects":["r1"],"panes":["p1"],"created":"2026-11-10T00:00:00Z"}]}]}"#.utf8))
    #expect(l.groups?.first?.tasks == [GroupTask(branch: "b", folder: "/f", projects: ["r1"], panes: ["p1"])])
}


// A task page's key carries its machine, group and branch, either of which
// may hold a "|" or a "%"; it is a page, not a pane, on its machine, and
// the sidebar follows it to the task's row.
@Test func taskPageKeys() {
    for (g, b) in [("clinic", "add-search"), ("a|b", "feat/x|y"), ("50%", "%7C")] {
        let k = taskKey("box", g, b)
        let back = parseTaskKey(k)
        #expect(back?.machine == "box" && back?.group == g && back?.branch == b)
        #expect(!isPaneKey(k) && !isTerminalKey(k) && machine(ofKey: k) == "box")
    }
    #expect(treeRow(forTab: taskKey("box", "clinic", "add-search")) == "gt:box:clinic:add-search")
    for bad in ["task|box|clinic", "task||clinic|b", "task|box||b", "task|box|g|", "changes|box|r1|b", "box|p1"] {
        #expect(parseTaskKey(bad) == nil, "\(bad)")
    }
}

// Each repo of a task as its card says it — base and how far ahead,
// uncommitted, pull request, pushing — in Merge All's order once armed,
// a repo the order leaves out last and one no longer here left out; and
// the line under the task's name.
@Test func taskReposAndHeadline() {
    func repo(_ id: String, _ name: String, pr: PRInfo?, ahead: Int, files: Int = 0, upstream: Bool = true, unpushed: Int = 0, checkedOut: Bool = true) -> ProjectInfo {
        var p = ProjectInfo(id: id, name: name, path: "/" + name)
        p.base = "main"
        var b = BranchInfo(name: "feat", baseAhead: ahead)
        b.pr = pr
        if upstream { b.upstream = "origin/feat"; b.ahead = unpushed }
        p.branches = [BranchInfo(name: "main"), b]
        var wt = WorktreeInfo(path: "/\(name)-feat", branch: "feat")
        wt.status = GitStatus(files: files, added: files * 10, deleted: files)
        p.worktrees = [WorktreeInfo(path: "/" + name, branch: "main", main: true)] + (checkedOut ? [wt] : [])
        return p
    }
    var green = PRInfo(number: 88, state: "OPEN", checks: "pass")
    green.review = "APPROVED"
    let s = Snapshot(projects: [repo("r1", "spring", pr: green, ahead: 4),
                                repo("r2", "web", pr: PRInfo(number: 41, state: "OPEN", checks: "pending"), ahead: 3, files: 2, unpushed: 1),
                                repo("r3", "specs", pr: nil, ahead: 1, upstream: false)])
    let t = GroupTask(branch: "feat", folder: "/t", projects: ["r1", "r2", "r3", "gone"])
    let rs = s.taskRepos(t)
    #expect(rs.map(\.name) == ["spring", "web", "specs"])
    #expect(rs[0].line == "into main · ↑4 · clean" && rs[0].pushLine == "up to date with its upstream" && rs[0].pr?.number == 88)
    #expect(rs[1].line == "into main · ↑3 · 2 uncommitted" && rs[1].pushLine == "1 commit not pushed" && rs[1].added == 20 && rs[1].deleted == 2)
    #expect(rs[2].line == "into main · ↑1 · clean" && rs[2].pushLine == "not pushed" && rs[2].unpushed == nil)
    #expect(taskHeadline(rs) == "2 of 3 pull requests open · checks: 1 passed, 1 running · 2 files uncommitted")

    // Armed in another order, specs merged: specs first, web left out of
    // the order comes last, and the headline counts what merged.
    var armed = t
    armed.merge = GroupTaskMerge(order: ["r3", "r1"], merged: ["r3"], state: "merging")
    let ordered = s.taskRepos(armed)
    #expect(ordered.map(\.name) == ["specs", "spring", "web"] && ordered[0].merged && ordered[0].line == "into main · ↑1 · merged")
    #expect(taskHeadline(ordered) == "2 of 3 pull requests open · 1 merged · checks: 1 passed, 1 running · 2 files uncommitted")
    #expect(mergeBanner(armed.merge, repos: ordered)! == ("Merging — 1 of 3 merged; spring #88 next.", .merging))

    // A pull request GitHub says is merged counts, merged by hand or not.
    var byHand = s
    byHand.projects[1].branches![1].pr = PRInfo(number: 41, state: "MERGED", checks: "pass")
    #expect(byHand.taskRepos(t)[1].merged && byHand.taskRepos(t)[1].pushLine == "merged")

    // Not checked out; nothing here; everything merged.
    let away = Snapshot(projects: [repo("r1", "spring", pr: nil, ahead: 0, upstream: false, checkedOut: false)])
    let one = away.taskRepos(GroupTask(branch: "feat", folder: "/t", projects: ["r1"]))
    #expect(one[0].line == "into main · not checked out" && taskHeadline(one) == "no pull requests yet")
    #expect(taskHeadline([]) == "none of its repos are here")
    var done = rs
    for i in done.indices { done[i].merged = true }
    #expect(taskHeadline(done) == "all 3 merged")
    var failing = rs
    failing[1].pr?.checks = "fail"
    #expect(taskHeadline(failing).contains("checks: 1 passed, 1 failed"))
}

// What the banner says of Merge All in each state, and nothing when it
// was never armed.
@Test func mergeBanners() {
    let rs = [TaskRepo(id: "r1", name: "spring"), TaskRepo(id: "r2", name: "web")]
    #expect(mergeBanner(nil, repos: rs) == nil)
    #expect(mergeBanner(GroupTaskMerge(order: ["r1", "r2"], state: "waiting"), repos: rs)! == ("Armed: merges all 2 in order once every pull request is green.", .waiting))
    #expect(mergeBanner(GroupTaskMerge(order: ["r1", "r2"], state: "waiting", why: "web #2 has a failing check"), repos: rs)!
        == ("Waiting: web #2 has a failing check, so nothing is merged yet.", .held))
    var one = rs
    one[0].merged = true
    #expect(mergeBanner(GroupTaskMerge(order: ["r1", "r2"], state: "merging", why: "web: its pull request is a draft"), repos: one)!
        == ("Merging, 1 of 2 merged — waiting: web: its pull request is a draft.", .held))
    #expect(mergeBanner(GroupTaskMerge(order: ["r1", "r2"], state: "merging"), repos: one)! == ("Merging — 1 of 2 merged; web next.", .merging))
    #expect(mergeBanner(GroupTaskMerge(order: ["r1", "r2"], state: "stopped", why: "GitHub would not merge web #9: no"), repos: one)!
        == ("Merge All stopped: GitHub would not merge web #9: no.", .stopped))
    #expect(mergeBanner(GroupTaskMerge(order: ["r1", "r2"], state: "merged"), repos: rs)! == ("All 2 merged.", .merged))
    #expect(GroupTaskMerge(order: [], state: "waiting").armed && GroupTaskMerge(order: [], state: "merging").armed)
    #expect(!GroupTaskMerge(order: [], state: "stopped").armed && !GroupTaskMerge(order: [], state: "merged").armed)
}

// A task's Merge All decodes from the server, and a task without one (an
// older server) still does; the sidebar says a task all merged is merged.
@Test func groupTaskMergeDecodes() throws {
    let l = try JSONDecoder().decode(GroupList.self, from: Data(#"{"groups":[{"name":"c","projects":["r1"],"tasks":[{"branch":"b","folder":"/f","projects":["r1"],"created":"2026-11-10T00:00:00Z","merge":{"order":["r1"],"merged":["r1"],"state":"merged","remove_task":true,"armed":"2026-11-10T00:00:00Z"}}]}]}"#.utf8))
    let t = try #require(l.groups?.first?.tasks?.first)
    #expect(t.merge == GroupTaskMerge(order: ["r1"], merged: ["r1"], state: "merged", removeTask: true))
    let s = Snapshot(projects: [ProjectInfo(id: "r1", name: "spring", path: "/s")], groups: [GroupInfo(name: "c", projects: ["r1"], tasks: [t])])
    let task = s.tree(machine: "local").children!.first { $0.kind == .workspace("local") }!.children![0].children![0]
    #expect(task.kind == .groupTask(machine: "local", group: "c", branch: "b") && task.detail == "merged")
}

// A server's token is kept under CONCH_MCP_<NAME>_TOKEN; typed in the
// Token field or pasted into a header, it leaves the server referring to
// that variable and nothing else, and a header is never left holding it.
@Test func tokensKeptForServers() throws {
    #expect(tokenVariable(for: "wiki") == "CONCH_MCP_WIKI_TOKEN")
    #expect(tokenVariable(for: "my-docs.v2") == "CONCH_MCP_MY_DOCS_V2_TOKEN")

    // Typed: a URL's Authorization header is made to refer to it.
    var url = LibraryServer(name: "wiki", url: "https://wiki.example/mcp", agents: ["claude"])
    var k = try keepingToken(url, token: "  tok-123 \n")
    #expect(k.token == "tok-123" && k.variable == "CONCH_MCP_WIKI_TOKEN")
    #expect(k.server.headers == ["Authorization": "Bearer ${CONCH_MCP_WIKI_TOKEN}"] && k.server.usesKeptToken)

    // Pasted into the header, with a scheme or without one.
    url.headers = ["Authorization": "Bearer tok-456"]
    k = try keepingToken(url, token: "")
    #expect(k.token == "tok-456" && k.server.headers == ["Authorization": "Bearer ${CONCH_MCP_WIKI_TOKEN}"])
    url.headers = ["X-API-Key": "tok-789"]
    k = try keepingToken(url, token: "")
    #expect(k.token == "tok-789" && k.server.headers == ["X-API-Key": "${CONCH_MCP_WIKI_TOKEN}"])

    // A header that already names a variable is left alone, and with no
    // token there is nothing to keep.
    url.headers = ["Authorization": "Bearer ${OWN_TOKEN}"]
    k = try keepingToken(url, token: "")
    #expect(k.token == nil && k.server.headers == ["Authorization": "Bearer ${OWN_TOKEN}"] && !k.server.usesKeptToken)
    url.headers = ["X-Key": "${CONCH_MCP_WIKI_TOKEN}"]
    k = try keepingToken(url, token: "new")
    #expect(k.token == "new" && k.server.headers == ["X-Key": "${CONCH_MCP_WIKI_TOKEN}"])

    // Two tokens, or one pasted and another typed, or one the Keychain is
    // not handed here, are refused.
    url.headers = ["A": "one", "B": "two"]
    #expect(throws: LibraryFormError.self) { try keepingToken(url, token: "") }
    url.headers = ["Authorization": "Bearer one"]
    #expect(throws: LibraryFormError.self) { try keepingToken(url, token: "two") }
    url.headers = nil
    #expect(throws: LibraryFormError.self) { try keepingToken(url, token: "a\"b") }

    // A command has to say where it reads the token.
    var cmd = LibraryServer(name: "jira", command: "npx", args: ["jira-mcp"], agents: ["claude"])
    #expect(throws: LibraryFormError.self) { try keepingToken(cmd, token: "t") }
    cmd.env = ["JIRA_TOKEN": "${CONCH_MCP_JIRA_TOKEN}"]
    k = try keepingToken(cmd, token: "t")
    #expect(k.token == "t" && k.server.env == ["JIRA_TOKEN": "${CONCH_MCP_JIRA_TOKEN}"] && k.server.usesKeptToken)
}

// Kept in plain text instead, as the person chose: the token is written in
// where the variable was, the server says plain, and an edit takes it back
// out of the header into the Token field rather than showing it.
@Test func tokensWrittenPlain() throws {
    let url = LibraryServer(name: "wiki", url: "https://wiki.example/mcp", agents: ["claude"])
    let p = writingTokenPlain(try keepingToken(url, token: "tok-$1"))
    #expect(p.plain == true && p.headers == ["Authorization": "Bearer tok-$1"] && !p.usesKeptToken)
    let back = formOfPlain(p)
    #expect(back.token == "tok-$1" && back.server.headers == ["Authorization": "Bearer ${CONCH_MCP_WIKI_TOKEN}"])
    #expect(writingTokenPlain(try keepingToken(back.server, token: back.token ?? "")) == p)

    // A command's: where its environment names the variable.
    let cmd = LibraryServer(name: "jira", command: "npx", args: ["jira-mcp"], env: ["JIRA_TOKEN": "${CONCH_MCP_JIRA_TOKEN}", "MODE": "ro"], agents: ["codex"])
    let c = writingTokenPlain(try keepingToken(cmd, token: "t-9"))
    #expect(c.env == ["JIRA_TOKEN": "t-9", "MODE": "ro"] && c.plain == true && c.args == ["jira-mcp"])

    // No token: nothing written and nothing marked.
    let none = writingTokenPlain(try keepingToken(url, token: ""))
    #expect(none.plain == nil && none.headers == nil)

    // On the wire: plain only when it is, so an older server is sent what it knows.
    let wire = String(decoding: try JSONEncoder().encode(url), as: UTF8.self)
    #expect(!wire.contains("plain"))
    #expect(String(decoding: try JSONEncoder().encode(p), as: UTF8.self).contains(#""plain":true"#))
    let decoded = try JSONDecoder().decode(LibraryServer.self, from: Data(#"{"name":"w","url":"https://w","headers":{"Authorization":"Bearer x"},"agents":[],"plain":true}"#.utf8))
    #expect(decoded.plain == true)
}

/// A saved ssh host belongs to the workspace it was saved in, as in the
/// TUI (hasHost): workspace 2's host is not listed in workspace 1, nor its
/// folder, and the first lists only what no later workspace has.
@Test func savedHostsBelongToTheirWorkspace() throws {
    let k = folderKey(machine: "local", section: .ssh)
    let ui = """
    {"saved_ssh":["one","two","both","old"],
     "first_space":{"hosts":["one","both"]},
     "spaces":[{"id":"w2","hosts":["two","both"],"folders":["\(k)\\nlab"]}],
     "folders":{"\(k)":[{"name":"lab","members":[{"host":"two"}]}]}}
    """
    let data = Data(ui.utf8)
    let ws = Workspace.load(uiJSON: data)
    let hosts = loadSavedHosts(uiJSON: data)
    let folders = loadFolders(uiJSON: data)
    #expect(ws[0].hosts == ["one", "both"] && ws[0].claimedHosts == ["two", "both"])
    #expect(ws[1].hosts == ["two", "both"])
    // "old", saved before workspaces kept hosts, is the first's: no later one claims it.
    #expect(["one", "both", "old"].allSatisfy(ws[0].shows(host:)) && !ws[0].shows(host: "two"))
    #expect(["two", "both"].allSatisfy(ws[1].shows(host:)) && !ws[1].shows(host: "one") && !ws[1].shows(host: "old"))

    func listed(_ w: Workspace) -> (hosts: [String], folders: [String]) {
        let cli = Snapshot().tree(machine: "local", in: w, savedHosts: hosts, folders: folders).children?.first { $0.kind == .cli("local") }
        var hs: [String] = [], fs: [String] = []
        func walk(_ n: TreeNode) {
            if case .savedHost(let h) = n.kind { hs.append(h) }
            if case .folder(_, _, let name) = n.kind { fs.append(name) }
            n.children?.forEach(walk)
        }
        cli.map(walk)
        return (hs.sorted(), fs)
    }
    #expect(listed(ws[0]).hosts == ["both", "old", "one"])
    #expect(listed(ws[0]).folders.isEmpty) // lab is w2's, and holds w2's host only
    #expect(listed(ws[1]).hosts == ["both", "two"])
    #expect(listed(ws[1]).folders == ["lab"])
    // No workspaces at all: every host, as before.
    #expect(listed(Workspace.everything).hosts == ["both", "old", "one", "two"])

    // Saving a host in workspace 2 lists it there and not in the first.
    let saved = try joiningHost("new", workspace: "w2", keepInFirst: false, in: savingHost(SavedHost(host: "new"), in: data))
    let after = Workspace.load(uiJSON: saved)
    #expect(after[1].shows(host: "new") && !after[0].shows(host: "new"))
    // Saved again in w2 while the first listed it: the first keeps it.
    let kept = try joiningHost("old", workspace: "w2", keepInFirst: true, in: data)
    let k2 = Workspace.load(uiJSON: kept)
    #expect(k2[0].shows(host: "old") && k2[1].shows(host: "old"))
    // In the first; and once only, however often.
    let first = try joiningHost("x", workspace: "first", keepInFirst: false, in: joiningHost("x", workspace: "first", keepInFirst: false, in: data))
    #expect(Workspace.load(uiJSON: first)[0].hosts == ["one", "both", "x"])
    // A workspace that is not there changes nothing; nor does an empty file break.
    #expect(Workspace.load(uiJSON: try joiningHost("y", workspace: "w9", keepInFirst: false, in: data))[1].hosts == ["two", "both"])
    #expect(Workspace.load(uiJSON: try joiningHost("y", workspace: "first", keepInFirst: false, in: nil))[0].shows(host: "y"))
    #expect(throws: ConchError.self) { try joiningHost("y", workspace: "first", keepInFirst: false, in: Data("[1]".utf8)) }
}

/// What the app asks before a paste Ghostty holds back.
@Test func pasteWarningCountsLines() {
    #expect(pasteWarning("ls -la\n").title == "Paste this line?") // its own newline is not a second line
    #expect(pasteWarning("ls -la\n").info.hasPrefix("It ends in a line break"))
    #expect(pasteWarning("a\nb\nc").title == "Paste 3 lines?")
    #expect(pasteWarning("a\r\nb\r\n").title == "Paste 2 lines?")
    #expect(pasteWarning("\n").title == "Paste this line?")
    #expect(pasteWarning("").title == "Paste this line?")
    let long = (1...9).map { "line \($0)" }.joined(separator: "\n")
    let w = pasteWarning(long)
    #expect(w.title == "Paste 9 lines?" && w.info.hasSuffix("line 4\n…") && !w.info.contains("line 5"))
    #expect(pasteWarning(String(repeating: "x", count: 200) + "\n").info.contains(String(repeating: "x", count: 79) + "…"))
    #expect(pasteWarning("a\u{1b}[201~rm -rf x\n").info.contains("end-of-paste"))
}

/// A machine is listed where the TUI lists it (hasMachine): this computer
/// everywhere; one added in a workspace there; one holding a workspace's
/// project or pane there; and the first, whatever no later one lists.
@Test func machinesBelongToTheirWorkspace() throws {
    let ui = #"{"spaces":[{"id":"w2","machines":["box"],"projects":["dev~r1"]},{"id":"w3","panes":["pi|p5"]}],"first_space":{"machines":["shared"]}}"#
    let all = Workspace.load(uiJSON: Data(ui.utf8))
    let (first, w2, w3) = (all[0], all[1], all[2])
    #expect(w2.machines == ["box"] && first.machines == ["shared"] && first.claimedMachines == ["box"])
    let empty = Snapshot()
    let dev = Snapshot(projects: [ProjectInfo(id: "r1", name: "api", path: "/r1")])
    let pi = Snapshot(panes: [PaneInfo(id: "p5", name: "zsh")])
    func shows(_ m: String, _ s: Snapshot, _ w: Workspace) -> Bool { workspaceShows(machine: m, snapshot: s, in: w, all: all) }
    // This computer, everywhere, even with nothing on it.
    #expect(all.allSatisfy { shows("local", empty, $0) })
    // Added in w2: there, even empty; not in the first, which another claims it from.
    #expect(shows("box", empty, w2) && !shows("box", empty, first) && !shows("box", empty, w3))
    // Holding w2's project, w3's pane: there, and not in the first.
    #expect(shows("dev", dev, w2) && !shows("dev", dev, first) && !shows("dev", dev, w3))
    #expect(shows("pi", pi, w3) && !shows("pi", pi, first) && !shows("pi", pi, w2))
    // A pane on pi no later workspace has: the first shows pi too, for it.
    var more = pi
    more.panes.append(PaneInfo(id: "p6", name: "zsh"))
    #expect(shows("pi", more, first) && shows("pi", more, w3))
    // A machine nobody lists, or the first listed itself: the first's.
    #expect(shows("new", empty, first) && !shows("new", empty, w2))
    #expect(shows("shared", empty, first) && !shows("shared", empty, w3))
    // One workspace: every machine.
    #expect(workspaceShows(machine: "box", snapshot: empty, in: nil, all: []))
    #expect(workspaceShows(machine: "box", snapshot: empty, in: .everything, all: [.everything]))

    // Brought into w3, keeping it in the first that showed it.
    let brought = try joiningMachine("new", workspace: "w3", keepInFirst: true, in: Data(ui.utf8))
    let after = Workspace.load(uiJSON: brought)
    #expect(after[2].machines == ["new"] && after[0].machines == ["shared", "new"])
    #expect(workspaceShows(machine: "new", snapshot: empty, in: after[0], all: after))
    #expect(workspaceShows(machine: "new", snapshot: empty, in: after[2], all: after))
    // Added in w2 from scratch: only there.
    let added = Workspace.load(uiJSON: try joiningMachine("fresh", workspace: "w2", keepInFirst: false, in: Data(ui.utf8)))
    #expect(!workspaceShows(machine: "fresh", snapshot: empty, in: added[0], all: added))
    #expect(workspaceShows(machine: "fresh", snapshot: empty, in: added[1], all: added))
}

// The paste question is answered only on the terminal that asked.
@Test func pasteAnsweredOnlyWhereAsked() {
    var a = 1, b = 2
    let pa = withUnsafeMutablePointer(to: &a) { OpaquePointer($0) }
    let pb = withUnsafeMutablePointer(to: &b) { OpaquePointer($0) }
    #expect(pasteStillWanted(asked: pa, now: pa))
    #expect(!pasteStillWanted(asked: pa, now: nil), "freed while the question was up")
    #expect(!pasteStillWanted(asked: pa, now: pb), "replaced by another terminal")
}

// InstaBox's settings: the sizes its plan allows, read live; a template;
// and no disk, which it takes none of at create. The form sends the
// template and the chosen size as numbers.
@Test func instaboxSettingsAndForm() throws {
    let j = #"{"name":"instabox","label":"InstaBox","ready":true,"settings":[{"key":"template","label":"Template","default":"agent-browser","choices":[{"value":"agent-browser","name":"Agent browser"},{"value":"ci"}]}],"size":{},"sizes":[{"cpu":2,"memory":4},{"cpu":4,"memory":8}],"takes":["cpu","memory"],"chosen":{"template":"ci","cpu":4,"memory":8}}"#
    let st = try JSONDecoder().decode(SandboxSettingsInfo.self, from: Data(j.utf8))
    #expect(st.sizeChoices.map(\.words) == ["2 vCPU · 4 GiB", "4 vCPU · 8 GiB"])
    #expect(st.chosen.template == "ci" && st.setting("template")?.values == ["agent-browser", "ci"])
    #expect(st.shows("template") && st.shows("cpu") && st.shows("memory") && !st.shows("disk") && !st.shows("region"))
    #expect(st.suggestions("template") == ["agent-browser", "ci"])
    #expect(st.takesPart("memory") && !st.takesPart("disk"))
    // A size that could not be read is said; an older conch's says nothing.
    let bad = try JSONDecoder().decode(SandboxSettingsInfo.self, from: Data(#"{"name":"instabox","label":"InstaBox","ready":true,"settings":[],"size":{},"size_error":"answered 500","chosen":{}}"#.utf8))
    #expect(bad.sizeError == "answered 500" && bad.sizeChoices.isEmpty && bad.takesPart("disk"))

    let p = SandboxProviderInfo(name: "instabox", label: "InstaBox", ready: true)
    var f = NewSandboxForm(provider: "instabox")
    f.template = "agent-browser"
    f.cpu = "2"
    f.memory = "4"
    #expect(try f.arguments(for: p).get() == ["sandbox", "-provider", "instabox", "create", "-template", "agent-browser", "-cpu", "2", "-memory", "4"])
}

@Test func paneIDChipSaysItWasCopied() {
    #expect(paneIDChipText("p669", copied: false) == "p669")
    #expect(paneIDChipText("p669", copied: true) == "✓ p669")
    #expect(paneIDChipText("busybox:p3", copied: true) == "✓ busybox:p3")
    #expect(paneIDChipText("", copied: true) == "✓ ")
    #expect(paneIDCopiedFor > 0 && paneIDCopiedFor <= 3)
}

// A sandbox's menu offers only what its provider can do; a provider that
// said nothing offers everything, as before.
@Test func sandboxMenuFollowsCapabilities() {
    let some = IntegrationCapabilities(operations: ["create", "get", "list", "stop", "delete"])
    #expect(sandboxMenu(machine: "sbx", running: true, capabilities: some).map(\.action) ==
            [.divider, .sandbox(machine: "sbx", verb: "stop"), .sandbox(machine: "sbx", verb: "rm")])
    // Stopped, with no start: nothing to start it with.
    #expect(!sandboxMenu(machine: "sbx", running: false, capabilities: some).contains { $0.action == .sandbox(machine: "sbx", verb: "start") })
    // Nothing it can do here: no divider on its own either.
    #expect(sandboxMenu(machine: "sbx", running: false, capabilities: IntegrationCapabilities(operations: ["create"])).isEmpty)
    #expect(sandboxMenu(machine: "sbx", running: false, capabilities: nil).count == 4)
}

// conch's JSON for a provider's capabilities reads, an off one too, and an
// integration's card and page carry them.
@Test func capabilitiesDecode() throws {
    let box = try JSONDecoder().decode(IntegrationCapabilities.self, from: Data("""
    {"operations":["create","get","list","start","stop","delete"],"ssh":{"key":"none","access":true,"port":"reply"},
     "create":["auto_stop_secs","cpu","env","memory_mb","name","snapshot"],"settings":[],"lifetime":false,
     "states":["error"],"list":{"paged":true,"all_mine":false},"auth":{"type":"header","header":"X-API-Key"},"needs":["key"]}
    """.utf8))
    #expect(box.can("start") && !box.can("preview") && box.takesPart("memory") && !box.takesPart("disk") && box.takes("snapshot"))
    #expect(box.sshWords == "a token the provider gives for each connection, on the port its API names" && box.extras.isEmpty)
    let off = try JSONDecoder().decode(IntegrationCapabilities.self, from: Data(#"{"operations":["create"],"ssh":null}"#.utf8))
    #expect(off.ssh == nil && off.sshWords == "no ssh yet" && !off.takes("cpu"))
    let listed = try JSONDecoder().decode([IntegrationListed].self, from: Data("""
    [{"kind":"sandbox","name":"archil","version":1,"hosts":{"api":"a"},"off":true,"capabilities":{"operations":["create"]}},
     {"kind":"ci","name":"x","version":1,"hosts":{"api":"b"}}]
    """.utf8))
    #expect(listed[0].off == true && listed[0].capabilities?.can("create") == true && listed[1].capabilities == nil)
}

// New Sandbox asks for what the provider's create takes and no more.
@Test func newSandboxFieldsFollowCapabilities() throws {
    func settings(_ json: String) throws -> SandboxSettingsInfo {
        try JSONDecoder().decode(SandboxSettingsInfo.self, from: Data(json.utf8))
    }
    // InstaBox before its sizes are read: a snapshot, vCPU and memory, no disk.
    let insta = IntegrationCapabilities(operations: ["create"], create: ["cpu", "memory_mb", "snapshot", "name"], settings: [])
    let p = SandboxProviderInfo(name: "instabox", label: "InstaBox", ready: true, capabilities: insta)
    var f = NewSandboxFields(provider: p, settings: nil)
    #expect(f.image && f.imageLabel == "Snapshot" && f.size == .numbers(["cpu", "memory"]))
    // Read: the plan's sizes.
    let st = try settings(#"{"name":"instabox","label":"InstaBox","ready":true,"settings":[],"size":{},"chosen":{},"sizes":[{"cpu":4,"memory":8}],"capabilities":{"operations":["create"],"create":["cpu","memory_mb"]}}"#)
    f = NewSandboxFields(provider: p, settings: st)
    #expect(!f.image && f.size == .plan)
    // A provider that takes neither an image nor a size: just the name.
    let bare = SandboxProviderInfo(name: "hetzner", label: "Hetzner", ready: true, capabilities: IntegrationCapabilities(operations: ["create"], create: ["name"]))
    f = NewSandboxFields(provider: bare, settings: nil)
    #expect(!f.image && f.size == .none)
    // Daytona: its image setting, limits for all three.
    let day = try settings(#"{"name":"daytona","label":"Daytona","ready":true,"settings":[{"key":"image","label":"Image","choices":[]}],"size":{"cpu":[1,4]},"chosen":{},"capabilities":{"operations":["create"],"create":["cpu","memory_gib","disk_gib","image"],"settings":["image"],"size":"limits"}}"#)
    f = NewSandboxFields(provider: SandboxProviderInfo(name: "daytona", label: "Daytona", ready: true), settings: day)
    #expect(f.image && f.imageLabel == "Image" && f.size == .numbers(["cpu", "memory", "disk"]))
    // Named sizes win.
    f = NewSandboxFields(provider: SandboxProviderInfo(name: "boat", label: "boat.dev", ready: true, sizes: ["small", "large"]), settings: nil)
    #expect(f.size == .names(["small", "large"]))
    // A conch that said nothing: the fields there always were.
    f = NewSandboxFields(provider: SandboxProviderInfo(name: "old", label: "Old", ready: true), settings: nil)
    #expect(f.image && f.size == .numbers(["cpu", "memory", "disk"]))

    // A disk Settings once chose is not sent to a provider whose create takes none.
    var form = NewSandboxForm(provider: "instabox")
    form.cpu = "4"; form.memory = "8"; form.disk = "20"
    #expect(try form.arguments(for: p).get() == ["sandbox", "-provider", "instabox", "create", "-cpu", "4", "-memory", "8"])
}

// A card says what a provider can do from its capabilities; a disabled one
// is marked and never wanted, and a capability's user need shows in its chip.
@Test func cardsFromCapabilities() throws {
    let listed = try JSONDecoder().decode([IntegrationListed].self, from: Data("""
    [{"kind":"sandbox","name":"boat","version":1,"hosts":{"api":"boat.dev"},
      "capabilities":{"operations":["create","start","snapshot_save","preview"],"ssh":{"key":"authorize","port":"endpoint"}}},
     {"kind":"sandbox","name":"archil","version":1,"hosts":{"api":"a"},"off":true,"capabilities":{"operations":["create"],"ssh":null}},
     {"kind":"ci","name":"jenkins","version":1,"hosts":{"api":"j"},"capabilities":{"operations":["runs","failed_log"],"needs":["base_url","key","user"]}},
     {"kind":"sandbox","name":"old","version":1,"hosts":{"api":"o"}}]
    """.utf8))
    let use = try JSONDecoder().decode(IntegrationUse.self, from: Data(#"{"name":"archil","label":"Archil","kind":"ci","why":"x","installed":false}"#.utf8))
    let uses = ["app": [use]]
    let cards = IntegrationCatalog.cards(here: nil, listed: listed, uses: uses)
    let boat = try #require(cards.first { $0.name == "boat" })
    #expect(boat.summary == "Sandboxes conch makes, starts and stops, with snapshots and preview links. ssh: a key conch hands it, through the provider's forwarder." && !boat.off)
    let archil = try #require(cards.first { $0.name == "archil" })
    #expect(archil.off && !archil.wanted && archil.summary.contains("not installable yet"))
    let jenkins = try #require(cards.first { $0.name == "jenkins" })
    #expect(jenkins.auth == "user + token" && jenkins.summary.contains("failed job"))
    #expect(cards.first { $0.name == "old" }?.summary == "")
}

// The toolbar's counts and machine are read on any theme. A count disabled
// at zero was dimmed again by AppKit, and text bare on the toolbar took
// its glass's tint: "0 waiting", "0 done", "N to review" and "This Mac"
// went unreadable, most of all in a light theme (2026-11-16). None is
// disabled, each is drawn on a fill, and none is the muted colour.
@Test func toolbarCountsAreReadable() throws {
    let src = try String(contentsOfFile: (#filePath as NSString).deletingLastPathComponent + "/../../Sources/ConchApp/Views.swift", encoding: .utf8)
    func body(of decl: String) throws -> Substring {
        let start = try #require(src.firstRange(of: decl), "\(decl) not found")
        let end = try #require(src[start.upperBound...].firstRange(of: "\n}\n"))
        return src[start.upperBound..<end.lowerBound]
    }
    let counts = try body(of: "struct Counts: View {")
    // Waiting, working and done open Activity together (⌘. is still the
    // next waiting agent, from the menu).
    #expect(counts.contains("store.activityOpen.toggle()") && counts.contains("ActivityPopover("))
    #expect(!counts.contains(".disabled("), "a count disabled at zero is dimmed past reading")
    let pills = counts.components(separatedBy: "\n").filter { $0.contains("Pill(text:") }
    #expect(pills.count == 3)
    for p in pills { #expect(!p.contains("Theme.muted"), "a count drawn in the muted colour: \(p)") }
    let review = try #require(counts.range(of: "to review\")"))
    let reviewLabel = counts[review.lowerBound...].prefix(600)
    #expect(reviewLabel.contains(".background(") && !reviewLabel.prefix(200).contains("Theme.muted"), "to review drawn bare on the toolbar")

    let chip = try body(of: "struct MachineChip: View {")
    #expect(!chip.contains("p.kind == .local ? Color.clear"), "this Mac's chip drawn bare on the toolbar")
    #expect(!chip.contains("p.kind == .local ? Theme.muted : Theme.text2"), "this Mac's name in the muted colour")
}

@Test func anEndedPaneClosesWhenItsViewEnds() {
    #expect(!closesWhenViewEnds(nil), "a pane already gone")
    #expect(!closesWhenViewEnds(PaneInfo(id: "p1", name: "zsh")), "still running: only the view ended")
    #expect(closesWhenViewEnds(PaneInfo(id: "p1", name: "sandbox create · instabox", state: "exited")),
            "a failed setup kept open to be read, then a key pressed")
    #expect(closesWhenViewEnds(PaneInfo(id: "p1", name: "zsh", state: "exited")))
    #expect(!closesWhenViewEnds(PaneInfo(id: "p1", name: "zsh", state: "starting")))
}

@Test func everyInstalledProvidersMachineIsASandbox() {
    // InstaBox is a provider file, not one of the old built-ins: its
    // machine was taken for an ssh host, with no Delete Sandbox.
    let box = MachineEntry(id: "ib", label: "web", target: "instabox:m_agq7tsac25mgywba63lsvhzhhu")
    let known = MachineEntry.builtInSandboxProviders.union(["instabox"])
    #expect(box.sandboxProvider(known: known) == "instabox")
    #expect(box.sandboxProvider(known: MachineEntry.builtInSandboxProviders) == nil, "not installed: not a sandbox conch can act on")
    #expect(MachineEntry(id: "d", label: "d", target: "daytona:abc").sandboxProvider(known: []) == nil)
    // conch: is Conch Cloud's, even were a provider file named so.
    #expect(MachineEntry(id: "c", label: "c", target: "conch:m_i806gqdxqcmoyx2y").sandboxProvider(known: ["conch"]) == nil)
    // An ssh host with a port, or a user, is never one.
    #expect(MachineEntry(id: "h", label: "h", target: "instabox:22").sandboxProvider(known: known) == "instabox",
            "a host named like a provider, with a port, reads as that provider's sandbox — as conch's own parser reads it")
    #expect(MachineEntry(id: "h", label: "h", target: "me@instabox:22").sandboxProvider(known: known) == nil)
    #expect(MachineEntry(id: "h", label: "h", target: "instabox:").sandboxProvider(known: known) == nil)
    #expect(MachineEntry(id: "h", label: "h", target: nil).sandboxProvider(known: known) == nil)
}

@Test func installedProvidersAreTheFilesInTheFolder() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: dir.appendingPathComponent("drafts"), withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: dir) }
    for n in ["instabox.toml", "daytona.toml", "registry.json", "Bad Name.toml", ".toml", "hetzner-cloud.toml"] {
        try Data("x".utf8).write(to: dir.appendingPathComponent(n))
    }
    #expect(installedSandboxProviders(dir: dir.path) == ["instabox", "daytona", "hetzner-cloud"])
    #expect(installedSandboxProviders(dir: dir.appendingPathComponent("missing").path).isEmpty)
}
