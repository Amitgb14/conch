import ConchKit
import Foundation
import Testing

// The Mail tab's ConchKit half: what the server's mail decodes to, the
// tab's key, the book mail.changed keeps, which messages a project's tab
// lists and in what order, the tree's held counts, and what each message
// says and offers.

private let now = Date(timeIntervalSince1970: 1_795_700_000)

private func mail(_ id: String, from: String? = nil, to: String = "p2", pane: String? = "p2", state: String = Mail.held,
                  why: String? = nil, wait: TimeInterval? = nil, replies: [Mail.Reply]? = nil, delivered: Date? = nil) -> Mail {
    Mail(id: id, from: from, fromLabel: from.map { "\($0) (claude)" } ?? "you", to: to, pane: pane, text: "which field?",
         sent: now.addingTimeInterval(-120), waitUntil: wait.map { now.addingTimeInterval($0) }, state: state, why: why,
         delivered: delivered, replies: replies)
}

@Test func theServersMailDecodes() throws {
    let json = #"""
    {"mail":[
     {"id":"m4","from":"p7","from_label":"api (codex · task api, p7)","from_created":"2026-11-30T10:00:00Z","to":"@ui","pane":"p8","pane_created":"2026-11-30T10:01:00Z","run":"r1","task":"ui","text":"which field?","sent":"2026-11-30T10:41:02.5Z","wait_until":"2026-11-30T10:51:02Z","state":"replied","delivered":"2026-11-30T10:42:30Z","replies":[{"from":"p8","from_label":"ui (claude, p8)","text":"total","at":"2026-11-30T10:42:53Z"}],"reply_taken":true},
     {"id":"m5","from_label":"you","to":"p8","pane":"p8","text":"hi","sent":"2026-11-30T10:43:00Z","wait_until":"0001-01-01T00:00:00Z","state":"held","why":"claude is working","delivered":"0001-01-01T00:00:00Z"}
    ]}
    """#
    let l = try conchDecoder().decode(MailList.self, from: Data(json.utf8))
    let a = try #require(l.mail?.first)
    #expect(a.id == "m4" && a.from == "p7" && a.fromLabel == "api (codex · task api, p7)" && a.to == "@ui" && a.pane == "p8")
    #expect(a.run == "r1" && a.task == "ui" && a.state == Mail.replied && a.replyTaken == true)
    #expect(a.replies?.first?.fromLabel == "ui (claude, p8)" && a.replies?.first?.text == "total")
    #expect(mailDate(a.waitUntil) != nil && mailDate(a.delivered) != nil)
    let b = try #require(l.mail?.last)
    #expect(b.fromPerson && !b.toPerson && b.isHeld && b.isOpen)
    // An older server sends unset times as year 1: they are not dates.
    #expect(mailDate(b.waitUntil) == nil && mailDate(b.delivered) == nil)
    #expect(!b.waiting(at: Date()))
    // A list with nothing in it, and one from a server that sent no list.
    #expect(try conchDecoder().decode(MailList.self, from: Data(#"{"mail":[]}"#.utf8)).mail?.isEmpty == true)
    #expect(try conchDecoder().decode(MailList.self, from: Data("{}".utf8)).mail == nil)
}

@Test func theTabsKey() {
    #expect(mailKey("local", "pr1") == "mail|local|pr1")
    #expect(parseMailKey("mail|busybox|pr1")! == ("busybox", "pr1"))
    #expect(parseMailKey("mail|local|") == nil && parseMailKey("mail||pr1") == nil && parseMailKey("mail|local") == nil)
    #expect(parseMailKey("sessions|local|pr1") == nil && parseMailKey("local|p1") == nil)
    // A view of the app's own, on its machine, shown by its project's row.
    #expect(!isPaneKey("mail|local|pr1") && !isTerminalKey("mail|local|pr1"))
    #expect(machine(ofKey: "mail|busybox|pr1") == "busybox")
    #expect(treeRow(forTab: "mail|busybox|pr1") == "p:busybox|pr1")
}

@Test func theBookFollowsChanges() {
    var b = MailBook()
    b.load("local", [mail("m1"), mail("m2", state: Mail.replied)])
    #expect(b.held("local") == 1 && b.held("local", pane: "p2") == 1 && b.held("local", pane: "p9") == 0)
    // mail.changed: a message delivered, then one new.
    var m1 = mail("m1", state: Mail.deliveredState)
    let changed = b.apply("local", m1)
    let again = b.apply("local", m1)
    #expect(changed && !again, "the same message again changes nothing")
    #expect(b.held("local") == 0)
    m1.state = Mail.replied
    b.apply("local", m1)
    b.apply("local", mail("m3"))
    #expect(b.get("local", "m3")?.isHeld == true && b.held("local", pane: "p2") == 1)
    // Another machine's mail is its own.
    b.apply("busybox", mail("m1"))
    #expect(b.held("busybox") == 1 && b.get("local", "m1")?.state == Mail.replied)
    // A machine whose server has no mail says so, and holds none.
    b.markUnsupported("busybox", "older")
    #expect(b.unsupported["busybox"] == "older" && b.held("busybox") == 0)
    b.load("busybox", [])
    #expect(b.unsupported["busybox"] == nil)
    b.forget("local")
    #expect(b.held("local") == 0 && b.get("local", "m3") == nil)
    // A list naming one id twice keeps one.
    b.load("local", [mail("m1"), mail("m1", state: Mail.cancelled)])
    #expect(b.get("local", "m1")?.state == Mail.cancelled)
}

@Test func aProjectsMailOpenFirstThenNewest() {
    var b = MailBook()
    b.load("local", [
        mail("m1", from: "p1", state: Mail.replied),
        mail("m2", from: "p1"),
        mail("m10", pane: "p2", state: Mail.cancelled),
        mail("m3", from: "p9", to: "p8", pane: "p8"), // another project's
        mail("m4", to: "@tests", pane: nil),          // a task with no worker yet: nobody's pane
        mail("m5", from: "p2", to: "you", pane: nil, state: Mail.deliveredState),
        mail("m12"),
    ])
    let ids = b.forProject("local", panes: ["p1", "p2"]).map(\.id)
    #expect(ids == ["m12", "m5", "m2", "m10", "m1"])
    #expect(b.forProject("local", panes: []).isEmpty)
    #expect(b.forProject("nowhere", panes: ["p1"]).isEmpty)
}

@Test func whatAMessageSays() {
    #expect(mailChip(mail("m1"), now: now) == MailChip(text: "held", tone: .held))
    #expect(mailChip(mail("m1", state: Mail.deliveredState, wait: 60), now: now).text == "delivered · awaiting reply")
    #expect(mailChip(mail("m1", state: Mail.deliveredState, wait: -60), now: now).text == "delivered")
    var u = mail("m1", state: Mail.deliveredState)
    u.unconfirmed = true
    #expect(mailChip(u, now: now) == MailChip(text: "delivered?", tone: .held))
    let two = [Mail.Reply(fromLabel: "ui", text: "a"), Mail.Reply(fromLabel: "you", text: "b")]
    #expect(mailChip(mail("m1", state: Mail.replied, replies: two), now: now).text == "2 replies")
    #expect(mailChip(mail("m1", state: Mail.replied, replies: [two[0]]), now: now) == MailChip(text: "replied", tone: .done))
    #expect(mailChip(mail("m1", state: Mail.cancelled), now: now).tone == .quiet)
    #expect(mailChip(mail("m1", state: Mail.undeliverable), now: now).tone == .bad)
    #expect(mailChip(mail("m1", state: "something new"), now: now).text == "something new", "a state from a newer server is shown as it is")
}

@Test func aMessagesStory() {
    let held = mailSteps(mail("m4", from: "p7", why: "claude is working", wait: 300), now: now)
    #expect(held.map(\.text) == ["Sent by p7 (claude), waiting for a reply", "Held: claude is working"])
    #expect(held.map(\.tone) == [.quiet, .held])
    #expect(mailSteps(mail("m4"), now: now)[1].text == "Held: waiting for its turn to end", "a held message with no reason still says one")

    let done = mailSteps(mail("m4", from: "p7", state: Mail.replied, wait: -10,
                              replies: [Mail.Reply(fromLabel: "ui (claude, p8)", text: "total", at: now)],
                              delivered: now.addingTimeInterval(-60)), now: now)
    #expect(done.map(\.text) == ["Sent by p7 (claude), who has stopped waiting for a reply", "Delivered at the end of the agent's turn", "Replied by ui (claude, p8)"])

    var cut = mail("m4", state: Mail.deliveredState, why: "the server stopped while typing it in; it may not have arrived", delivered: now)
    #expect(mailSteps(cut, now: now).last?.tone == .held)
    cut.why = nil
    cut.unconfirmed = true
    #expect(mailSteps(cut, now: now).last?.text.contains("may not have arrived") == true)

    #expect(mailSteps(mail("m4", state: Mail.cancelled, why: "cancelled by its sender"), now: now).last?.text == "Cancelled by its sender")
    #expect(mailSteps(mail("m4", state: Mail.undeliverable, why: "pane p8 has ended"), now: now).last?.text == "Undeliverable: pane p8 has ended")
    #expect(mailSteps(mail("m4", to: "you", pane: nil, state: Mail.deliveredState, delivered: now), now: now)[1].text == "For you, so shown here")
}

@Test func whatThePersonMayDo() {
    #expect(mailActions(mail("m1")) == MailActions(deliverNow: true, cancel: true, reply: true))
    #expect(mailActions(mail("m1", to: "@tests", pane: nil)) == MailActions(deliverNow: false, cancel: true, reply: true), "nobody to type it into yet")
    #expect(mailActions(mail("m1", pane: "")) .deliverNow == false)
    #expect(mailActions(mail("m1", state: Mail.deliveredState)) == MailActions(deliverNow: false, cancel: false, reply: true))
    #expect(mailActions(mail("m1", state: Mail.replied)).reply)
    #expect(mailActions(mail("m1", state: Mail.cancelled)) == MailActions(deliverNow: false, cancel: false, reply: false))
    #expect(mailActions(mail("m1", state: Mail.undeliverable)) == MailActions(deliverNow: false, cancel: false, reply: false))
}

@Test func whoCanBeMailed() {
    let panes = [
        PaneInfo(id: "p10", name: "tests", agent: AgentStatus(name: "claude", state: .idle), projectID: "r1"),
        PaneInfo(id: "p2", name: "ui", agent: AgentStatus(name: "claude", state: .working), projectID: "r1"),
        PaneInfo(id: "p3", name: "zsh", projectID: "r1"),                                                                 // a terminal
        PaneInfo(id: "p4", name: "old", state: "exited", agent: AgentStatus(name: "codex", state: .done), projectID: "r1"), // ended
    ]
    let r = mailRecipients(panes)
    #expect(r.map(\.id) == ["p2", "p10"])
    #expect(r.first?.label.contains("claude") == true && r.first?.label.contains("p2") == true)
    #expect(mailRecipients([]).isEmpty)
}

@Test func anAnswerTakenFromTheAgent() throws {
    let json = #"{"id":"m1","from_label":"you","to":"p13","pane":"p13","text":"what is status?","sent":"2026-12-02T08:25:07Z","state":"delivered","delivered":"2026-12-02T08:25:07Z","turn":4}"#
    var m = try conchDecoder().decode(Mail.self, from: Data(json.utf8))
    #expect(m.turn == 4)
    #expect(mailChip(m, now: now) == MailChip(text: "awaiting answer", tone: .open))
    #expect(mailSteps(m, now: now).last?.text == "Waiting for its answer: it comes back when the agent's turn ends")

    // Answered: from its conversation, or read off its screen.
    m.state = Mail.replied
    m.turn = nil
    m.replies = [Mail.Reply(from: "p13", fromLabel: "p13 (grok)", text: "green", answer: true)]
    #expect(mailSteps(m, now: now).last?.text == "Answered by p13 (grok)")
    #expect(m.replies?[0].heading == "Answer from p13 (grok)")
    #expect(Mail.Reply(fromLabel: "p13 (grok)", text: "x", answer: true, screen: true).heading == "Answer from p13 (grok), read off its screen")
    #expect(Mail.Reply(fromLabel: "ui", text: "x").heading == "Reply from ui")
    let r = try conchDecoder().decode(Mail.Reply.self, from: Data(#"{"from_label":"p13 (grok)","text":"x","at":"2026-12-02T08:26:00Z","answer":true,"screen":true}"#.utf8))
    #expect(r.answer == true && r.screen == true)

    // No answer to take: the reason, on a delivered message no longer awaited.
    var gone = Mail(id: "m2", to: "p13", pane: "p13", text: "q", state: Mail.deliveredState, why: "its pane ended before it answered", delivered: now)
    #expect(mailSteps(gone, now: now).last?.text == "Its pane ended before it answered")
    gone.why = nil
    #expect(mailSteps(gone, now: now).last?.text == "Delivered at the end of the agent's turn")
}

@Test func theTabSharesItsRoom() {
    // Wide: side by side, the list a column of its own.
    #expect(mailLayout(width: 900, height: 600, rows: 3) == MailLayout(sideBySide: true, list: 300))
    #expect(mailLayout(width: 720, height: 600, rows: 3).sideBySide)
    #expect(mailLayout(width: 720, height: 600, rows: 3).list == 300)
    // Narrow (the screenshot's 470): stacked, the list what its rows need…
    let three = mailLayout(width: 470, height: 700, rows: 3)
    #expect(!three.sideBySide && three.list == 3 * MailLayout.rowHeight + 12)
    // …but never more than 42% of the room, so the message has the rest.
    let many = mailLayout(width: 470, height: 700, rows: 40)
    #expect(many.list == 700 * 0.42)
    // Tiny: still a row and a bit; none at all is laid out as one.
    #expect(mailLayout(width: 300, height: 100, rows: 40).list == MailLayout.rowHeight * 1.5)
    #expect(mailLayout(width: 300, height: 700, rows: 0).list == MailLayout.rowHeight + 12)
}

@Test func howLongAgo() {
    #expect(mailAgo(now.addingTimeInterval(-5), now: now) == "now")
    #expect(mailAgo(now.addingTimeInterval(-4 * 60 - 10), now: now) == "4m")
    #expect(mailAgo(now.addingTimeInterval(-2 * 3600), now: now) == "2h")
    #expect(mailAgo(now.addingTimeInterval(-3 * 86400), now: now) == "3d")
    #expect(mailAgo(now.addingTimeInterval(30), now: now) == "now", "a clock a little ahead is now")
    #expect(mailAgo(nil, now: now) == "" && mailAgo(Date(timeIntervalSince1970: -1), now: now) == "")
}
