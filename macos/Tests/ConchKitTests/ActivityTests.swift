import ConchKit
import Foundation
import Testing

// The Activity list (⇧⌘.): every agent waiting, working or finished and
// not yet seen, on every machine the window shows, grouped and ordered;
// machines that cannot be reached said so with how many agents they hold.

private let t0 = Date(timeIntervalSince1970: 1_800_000_000)

private func agent(_ id: String, _ state: AgentState, ago: TimeInterval? = nil, project: String? = nil,
                   name: String = "claude", message: String? = nil, progress: Int? = nil, running: Bool = true) -> PaneInfo {
    var a = AgentStatus(name: name, state: state, message: message, since: ago.map { t0.addingTimeInterval(-$0) })
    a.progress = progress
    return PaneInfo(id: id, name: id, state: running ? "running" : "exited", agent: a, projectID: project)
}

private let local = ActivityMachine(id: "local", label: "local")

@Test func activityOfNothingIsEmpty() {
    let b = ActivityBoard(machines: [], snapshots: [:])
    #expect(b.rows.isEmpty && b.away.isEmpty)
    #expect(b.counts == ActivityCounts())
    #expect(b.sections(.all).isEmpty)
    #expect(b.move(from: nil, by: 1, filter: .all) == nil)
    // A machine with no snapshot yet (still connecting) is nothing either.
    let c = ActivityBoard(machines: [ActivityMachine(id: "local", label: "local", state: "connecting")], snapshots: [:])
    #expect(c.rows.isEmpty && c.away.isEmpty)
}

@Test func activityGroupsOneMachine() {
    let s = Snapshot(panes: [
        agent("p1", .blocked, ago: 40, project: "pr1", message: "Claude needs your permission"),
        agent("p2", .working, ago: 72, project: "pr1", progress: 40),
        agent("p3", .done, ago: 180),
        agent("p4", .idle, ago: 999),                          // nothing to say
        PaneInfo(id: "p5", name: "zsh"),                        // a terminal
        agent("p6", .blocked, ago: 10, running: false),        // ended
    ], projects: [ProjectInfo(id: "pr1", name: "conch-demo", path: "/x")])
    let b = ActivityBoard(machines: [local], snapshots: ["local": s])
    #expect(b.rows.map(\.key) == ["local|p1", "local|p2", "local|p3"])
    #expect(b.rows.map(\.group) == [.waiting, .working, .done])
    #expect(b.counts == ActivityCounts(waiting: 1, working: 1, done: 1))
    #expect(b.rows[0].place == "conch-demo · local")
    #expect(b.rows[2].place == "local") // no project
    #expect(b.rows[1].progress == 40)
    #expect(b.rows[0].progress == nil)
    #expect(b.sections(.all).map(\.group) == [.waiting, .working, .done])
}

@Test func activityAcrossMachinesLocalFirst() {
    let here = Snapshot(panes: [agent("p1", .blocked, ago: 40), agent("p2", .working, ago: 60)])
    let there = Snapshot(panes: [agent("p1", .blocked, ago: 180), agent("p2", .working, ago: 60)],
                         projects: [ProjectInfo(id: "b", name: "billing", path: "/b")])
    var there2 = there
    there2.panes[0].projectID = "b"
    let b = ActivityBoard(machines: [local, ActivityMachine(id: "bb", label: "busybox")],
                          snapshots: ["local": here, "bb": there2])
    // Longest waiting first, whichever machine; a tie goes to this computer.
    #expect(b.rows.map(\.key) == ["bb|p1", "local|p1", "local|p2", "bb|p2"])
    #expect(b.rows[0].place == "billing · busybox")
    #expect(b.counts.waiting == 2 && b.counts.working == 2)
}

@Test func activityOrdersByAgeOldestFirst() {
    let s = Snapshot(panes: [
        agent("new", .done, ago: 5), agent("old", .done, ago: 500), agent("none", .done), agent("mid", .done, ago: 50),
    ])
    let b = ActivityBoard(machines: [local], snapshots: ["local": s])
    // An agent that never said when sorts last rather than first.
    #expect(b.rows.map(\.pane.id) == ["old", "mid", "new", "none"])
}

@Test func activityMachineThatCannotBeReached() {
    let stale = Snapshot(panes: [agent("p1", .blocked, ago: 40), agent("p2", .working), PaneInfo(id: "p3", name: "zsh")])
    let seen = t0.addingTimeInterval(-240)
    let b = ActivityBoard(machines: [local, ActivityMachine(id: "bb", label: "busybox", state: "offline", lastSeen: seen)],
                          snapshots: ["local": Snapshot(), "bb": stale])
    // Its last snapshot is not shown as if current, nor counted.
    #expect(b.rows.isEmpty)
    #expect(b.counts == ActivityCounts())
    #expect(b.away == [ActivityAway(id: "bb", label: "busybox", state: "offline", lastSeen: seen, agents: 2)])
    #expect(b.away[0].headline(now: t0) == "can't be reached · last seen 4m ago")
    #expect(b.away[0].detail == "Its 2 agents keep running there; they show here again once it answers.")
    // Never reached, one agent, a stopped sandbox: each said as it is.
    let one = ActivityAway(id: "s", label: "s", state: "stopped", lastSeen: nil, agents: 1)
    #expect(one.headline(now: t0) == "is stopped")
    #expect(one.detail == "Its agent keeps running there; it shows here again once it answers.")
    let none = ActivityAway(id: "s", label: "s", state: "offline", lastSeen: nil, agents: 0)
    #expect(none.headline(now: t0) == "can't be reached")
    #expect(none.detail == "What runs there shows here once it answers.")
    // Never reached, so no snapshot at all: still said.
    let never = ActivityBoard(machines: [ActivityMachine(id: "bb", label: "busybox", state: "offline")], snapshots: [:])
    #expect(never.away == [ActivityAway(id: "bb", label: "busybox", state: "offline", lastSeen: nil, agents: 0)])
    // Connecting is not unreachable: it is on its way.
    let c = ActivityBoard(machines: [ActivityMachine(id: "bb", label: "busybox", state: "connecting")], snapshots: ["bb": stale])
    #expect(c.away.isEmpty)
}

@Test func activityKeepsAgentsWithNoState() throws {
    // An older server's agent with a state this app does not know (or
    // none): listed as state unknown, never dropped and never a crash.
    let dec = JSONDecoder()
    let p = try dec.decode(PaneInfo.self, from: Data(#"{"id":"p9","name":"old","state":"running","agent":{"name":"claude","state":""}}"#.utf8))
    #expect(p.agent?.state == .unknown)
    let b = ActivityBoard(machines: [local], snapshots: ["local": Snapshot(panes: [p, agent("p1", .working, ago: 1)])])
    #expect(b.rows.map(\.group) == [.working, .unknown])
    #expect(b.counts.unknown == 1)
    // Only All shows them: they are none of the three.
    #expect(b.rows(.all).count == 2)
    #expect(b.rows(.working).map(\.pane.id) == ["p1"])
    #expect(ActivityGroup.unknown.title == "STATE UNKNOWN")
}

@Test func activityFilterChipsCount() {
    let s = Snapshot(panes: [
        agent("w1", .blocked, ago: 3), agent("w2", .blocked, ago: 2), agent("k1", .working, ago: 1), agent("d1", .done, ago: 9),
    ])
    let b = ActivityBoard(machines: [local], snapshots: ["local": s])
    #expect(b.counts.count(.all) == 4)
    #expect(b.counts.count(.waiting) == 2)
    #expect(b.counts.count(.working) == 1)
    #expect(b.counts.count(.done) == 1)
    #expect(b.rows(.waiting).map(\.pane.id) == ["w1", "w2"])
    #expect(b.sections(.done).map(\.group) == [.done])
    #expect(b.sections(.working).first?.rows.map(\.pane.id) == ["k1"])
    #expect(ActivityFilter.allCases.map { $0.chip(b.counts) } == ["All", "Waiting 2", "Working 1", "Done 1"])
    // The done keys, for Mark all seen.
    #expect(b.doneKeys == ["local|d1"])
}

@Test func activitySelectionMovesPastGroupEdges() {
    let s = Snapshot(panes: [agent("w1", .blocked, ago: 3), agent("k1", .working, ago: 1), agent("d1", .done, ago: 9)])
    let b = ActivityBoard(machines: [local], snapshots: ["local": s])
    // Nothing picked: down takes the first, up the last.
    #expect(b.move(from: nil, by: 1, filter: .all) == "local|w1")
    #expect(b.move(from: nil, by: -1, filter: .all) == "local|d1")
    // Out of WAITING into WORKING, out of WORKING into DONE.
    #expect(b.move(from: "local|w1", by: 1, filter: .all) == "local|k1")
    #expect(b.move(from: "local|k1", by: 1, filter: .all) == "local|d1")
    // The ends hold rather than wrap.
    #expect(b.move(from: "local|d1", by: 1, filter: .all) == "local|d1")
    #expect(b.move(from: "local|w1", by: -1, filter: .all) == "local|w1")
    // A row the filter hides, or one that went: start again from the top.
    #expect(b.move(from: "local|k1", by: 1, filter: .done) == "local|d1")
    #expect(b.move(from: "local|gone", by: 0, filter: .all) == "local|w1")
    // The picked row, kept while it is still there.
    #expect(b.selected("local|k1", filter: .all) == "local|k1")
    #expect(b.selected("local|gone", filter: .all) == "local|w1")
    #expect(b.selected(nil, filter: .all) == "local|w1")
    #expect(ActivityBoard(machines: [], snapshots: [:]).selected(nil, filter: .all) == nil)
}

@Test func activityAnswersByNumber() {
    let q = Question(id: "q", text: "Run swift test?", choices: [
        Choice(choice: "1", label: "Yes"), Choice(choice: "2", label: "Always"), Choice(choice: "3", label: "No"),
    ])
    #expect(activityChoice(q, number: 1)?.label == "Yes")
    #expect(activityChoice(q, number: 3)?.label == "No")
    #expect(activityChoice(q, number: 0) == nil)
    #expect(activityChoice(q, number: 4) == nil)
    #expect(activityChoice(q, number: -1) == nil)
    #expect(activityChoice(nil, number: 1) == nil)
    #expect(activityChoice(Question(id: "q", text: "", choices: []), number: 1) == nil)
}

@Test func activityDurations() {
    #expect(activityDuration(nil, now: t0) == "")
    #expect(activityDuration(t0.addingTimeInterval(5), now: t0) == "0s") // a clock ahead
    #expect(activityDuration(t0.addingTimeInterval(-40), now: t0) == "40s")
    #expect(activityDuration(t0.addingTimeInterval(-72), now: t0) == "1m 12s")
    #expect(activityDuration(t0.addingTimeInterval(-120), now: t0) == "2m")
    #expect(activityDuration(t0.addingTimeInterval(-360), now: t0) == "6m")
    #expect(activityDuration(t0.addingTimeInterval(-3600 - 300), now: t0) == "1h 5m")
    #expect(activityDuration(t0.addingTimeInterval(-7200), now: t0) == "2h")
    #expect(activityDuration(t0.addingTimeInterval(-86400 * 3), now: t0) == "3d")
}

@Test func activityRowsSayWhatTheyAre() {
    let s = Snapshot(panes: [
        agent("w", .blocked, ago: 40, message: "Claude needs your permission to use Bash"),
        agent("q", .blocked, ago: 180, message: "Claude is waiting for your input"),
        agent("k", .working, ago: 72),
        agent("d", .done, ago: 180),
        agent("u", .unknown),
    ])
    let b = ActivityBoard(machines: [local], snapshots: ["local": s])
    func row(_ id: String) -> ActivityRow { b.rows.first { $0.pane.id == id }! }
    #expect(row("w").detail(now: t0) == "permission · 40s")
    #expect(row("q").detail(now: t0) == "question · 3m")
    #expect(row("k").detail(now: t0) == "1m 12s")
    #expect(row("d").detail(now: t0) == "3m ago")
    #expect(row("u").detail(now: t0) == "state unknown")
}

@Test func activityIsInThePalette() {
    let c = paletteCommands.first { $0.id == "activity" }
    #expect(c?.keys == "⇧⌘.")
    // ⌘. stays the next waiting agent.
    #expect(paletteCommands.first { $0.id == "nextWaiting" }?.keys == "⌘.")
    #expect(paletteCommands.filter { $0.keys == "⇧⌘." }.count == 1)
}

@Test func activitySaysWhatAWaitingAgentWants() throws {
    let dec = JSONDecoder()
    func status(_ json: String) throws -> AgentStatus { try dec.decode(AgentStatus.self, from: Data(json.utf8)) }
    // The program said permission itself; its message says nothing of it.
    #expect(activityKind(try status(#"{"name":"claude","state":"blocked","reason":"program:permission","message":"Run swift test?"}"#)) == "permission")
    #expect(activityKind(try status(#"{"name":"claude","state":"blocked","reason":"program:question"}"#)) == "question")
    // A hook's reason, or a program's that is not a kind: the message decides.
    #expect(activityKind(try status(#"{"name":"claude","state":"blocked","reason":"hook:notification","message":"Claude needs your permission"}"#)) == "permission")
    #expect(activityKind(try status(#"{"name":"claude","state":"blocked","reason":"program:blocked","message":"hm"}"#)) == "waiting")
    // An older server sends no reason.
    #expect(activityKind(try status(#"{"name":"claude","state":"blocked"}"#)) == "waiting")
    #expect(activityKind(nil) == "waiting")
    // The progress decodes, and is clamped on the row.
    let p = try status(#"{"name":"codex","state":"working","progress":140}"#)
    #expect(p.progress == 140)
    var pane = PaneInfo(id: "p1", name: "x", agent: p)
    let b = ActivityBoard(machines: [ActivityMachine(id: "local", label: "local")], snapshots: ["local": Snapshot(panes: [pane])])
    #expect(b.rows.first?.progress == 100)
    pane.agent?.state = .blocked
    let w = ActivityBoard(machines: [ActivityMachine(id: "local", label: "local")], snapshots: ["local": Snapshot(panes: [pane])])
    #expect(w.rows.first?.progress == nil) // only a working agent's
}
