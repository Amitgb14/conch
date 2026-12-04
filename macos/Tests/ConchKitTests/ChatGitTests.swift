import Foundation
import Testing
@testable import ConchKit

@Test func chatGitBadgeSaysWhatMattersMost() {
    var pr = PRInfo(number: 130, state: "OPEN", checks: "fail")
    // Changes and a pull request whose checks fail.
    var b = chatGitBadge(added: 16, deleted: 5, pr: pr, conflicts: [], operation: nil)
    #expect(b.text == "+16 −5 · #130" && b.tone == .plain && b.ciFailing)
    // Conflicts with the base come first.
    b = chatGitBadge(added: 16, deleted: 5, pr: pr, conflicts: ["a.go", "b.go"], operation: nil)
    #expect(b.text == "⚠ 2 conflicts · #130" && b.tone == .warn)
    #expect(chatGitBadge(added: 0, deleted: 0, pr: nil, conflicts: ["a.go"], operation: nil).text == "⚠ 1 conflict")
    // GitHub's word alone, when conch could not try the merge.
    pr.conflicting = true
    #expect(chatGitBadge(added: 1, deleted: 0, pr: pr, conflicts: [], operation: nil).text == "⚠ #130 conflicts")
    // Stopped mid-rebase: what is left.
    b = chatGitBadge(added: 1, deleted: 0, pr: pr, conflicts: ["a.go"], operation: "rebase")
    #expect(b.text == "Rebase · 1 conflict left" && b.tone == .err)
    #expect(chatGitBadge(added: 0, deleted: 0, pr: nil, conflicts: [], operation: "merge").text == "Merge · ready to continue")
    // Nothing at all.
    #expect(chatGitBadge(added: 0, deleted: 0, pr: nil, conflicts: [], operation: nil).text == "Git")
}

@Test func chatStoppedTitleSaysWhatIsLeft() {
    #expect(chatStoppedTitle("rebase", left: 2) == "Rebase stopped · 2 files in conflict")
    #expect(chatStoppedTitle("cherry-pick", left: 1) == "Cherry-pick stopped · 1 file in conflict")
    #expect(chatStoppedTitle("merge", left: 0) == "Merge stopped · ready to continue")
    #expect(chatClock(Date(timeIntervalSince1970: 0), timeZone: TimeZone(identifier: "UTC")!) == "00:00")
}

@Test func conflictSidesAreNamedForAPerson() {
    let b = ConflictBlock(line: 1, oursLabel: "HEAD", theirsLabel: "59f812b (notes: hi from feat)", ours: ["x"], theirs: ["y"])
    let r = conflictSides(b, operation: "rebase", branch: "feat", base: "master")
    #expect(r.first == "master (rebasing onto)" && r.second == "feat · 59f812b (notes: hi from feat)")
    let m = conflictSides(ConflictBlock(line: 1, oursLabel: "HEAD", theirsLabel: "master", ours: [], theirs: []), operation: "merge", branch: "feat", base: "master")
    #expect(m.first == "feat (this branch)" && m.second == "master")
}

@Test func chatRelativePathFromTheCheckout() {
    #expect(chatRelativePath("/private/tmp/cr/work/notes.txt", root: "/tmp/cr/work") == "notes.txt")
    #expect(chatRelativePath("/tmp/cr/work/a/b.go", root: "/private/tmp/cr/work/") == "a/b.go")
    #expect(chatRelativePath("/elsewhere/x.go", root: "/tmp/cr/work") == "/elsewhere/x.go")
    #expect(chatRelativePath("a/b.go", root: "/tmp/cr/work") == "a/b.go")
    #expect(chatRelativePath("/tmp/cr/workshop/x", root: "/tmp/cr/work") == "/tmp/cr/workshop/x")
    #expect(chatRelativePath("/x", root: nil) == "/x")
}

@Test func chatBaseMovedOnlyWhenConflictsAppear() {
    #expect(chatBaseMoved(was: [], now: ["a.go"]))
    // First seen: not news, the panel already says so.
    #expect(!chatBaseMoved(was: nil, now: ["a.go"]))
    #expect(!chatBaseMoved(was: ["a.go"], now: ["a.go", "b.go"]))
    #expect(!chatBaseMoved(was: ["a.go"], now: []))
}

private let conflicted = """
package a
<<<<<<< HEAD
clock := fakeclock.New()
r := NewRetrier(3, time.Second, clock)
=======
r := NewRetrier(3, time.Second, WithJitter(0.2))
>>>>>>> master
func x() {}
<<<<<<< ours
a
||||||| base
old
=======
b
>>>>>>> theirs

"""

@Test func conflictBlocksAreRead() {
    let blocks = conflictBlocks(conflicted)
    #expect(blocks.count == 2)
    #expect(blocks[0].ours == ["clock := fakeclock.New()", "r := NewRetrier(3, time.Second, clock)"])
    #expect(blocks[0].theirs == ["r := NewRetrier(3, time.Second, WithJitter(0.2))"])
    #expect(blocks[0].oursLabel == "HEAD" && blocks[0].theirsLabel == "master")
    #expect(blocks[0].line == 2)
    // diff3's base section is not a side.
    #expect(blocks[1].ours == ["a"] && blocks[1].theirs == ["b"])
    #expect(conflictBlocks("no conflict\n").isEmpty)
    // An unfinished block is not taken for one.
    #expect(conflictBlocks("<<<<<<< HEAD\nx\n").isEmpty)
}

@Test func aConflictIsResolvedOnItsOwn() {
    let theirs = resolveConflict(conflicted, index: 0, .theirs)
    #expect(theirs?.contains("WithJitter(0.2))\nfunc x() {}") == true)
    #expect(theirs.map(conflictBlocks)?.count == 1)
    let both = resolveConflict(conflicted, index: 1, .both)!
    #expect(both.contains("func x() {}\na\nb\n"))
    #expect(conflictBlocks(both).count == 1)
    let ours = resolveConflict(resolveConflict(conflicted, index: 0, .ours)!, index: 0, .ours)!
    #expect(conflictBlocks(ours).isEmpty && ours.hasSuffix("func x() {}\na\n") && !ours.contains("<<<<<<<"))
    #expect(resolveConflict(conflicted, index: 5, .ours) == nil)
}

@Test func chatPanelWidthLeavesTheChatRoom() {
    #expect(chatPanelWidth(total: 1600, wide: false) == 520)
    #expect(chatPanelWidth(total: 1600, wide: true) == 992)
    // The chat keeps 560 for its composer.
    #expect(chatPanelWidth(total: 1130, wide: true) == 570)
    #expect(chatPanelWidth(total: 1000, wide: false) == 440)
    // Tiny: the panel's 300 still.
    #expect(chatPanelWidth(total: 600, wide: true) == 300)
}

@Test func splitRowsPairRemovedWithAdded() {
    let d = parseDiff("@@ -1,4 +1,4 @@\n keep\n-old a\n-old b\n+new a\n same\n+only added\n")
    let rows = splitRows(d.filter { $0.kind != .meta })
    // A hunk line and context on both sides; removed beside added in order.
    #expect(rows.map { ($0.left?.text ?? "∅") + "|" + ($0.right?.text ?? "∅") }
            == ["@@ -1,4 +1,4 @@|@@ -1,4 +1,4 @@", "keep|keep", "old a|new a", "old b|∅", "same|same", "∅|only added"])
    #expect(splitRows([]).isEmpty)
}

@Test func chatNotesBecomeOneMessage() {
    let notes = [
        ChatLineNote(path: "retry.go", line: 45, code: "case <-r.clock.After(r.wait):", text: "Use the context's deadline here too."),
        ChatLineNote(path: "login_test.go", line: 12, code: "clock := fakeclock.New()", text: "Name the fake clock."),
        ChatLineNote(path: "retry.go", line: 41, code: "if err := f(); err == nil {", text: "  "),
    ]
    let m = chatNotesMessage(notes, turn: 2)
    #expect(m == """
    Notes on what you changed in turn 2:

    - login_test.go:12 `clock := fakeclock.New()` — Name the fake clock.
    - retry.go:45 `case <-r.clock.After(r.wait):` — Use the context's deadline here too.

    Make these changes, then say what you did for each.
    """)
    #expect(chatNotesMessage([], turn: 1).isEmpty)
    // A blank note is no note.
    #expect(chatNotesMessage([notes[2]], turn: 1).isEmpty)
    // A line of code with a backtick in it, or very long, still quotes cleanly.
    let odd = chatNotesMessage([ChatLineNote(path: "a.md", line: 1, code: "use `x` " + String(repeating: "y", count: 200), text: "ok")], turn: 1)
    #expect(odd.contains("- a.md:1 `use 'x' yyy") && odd.contains("…` — ok"))
}

@Test func chatPRDraftFromTheCommitAndTheChat() {
    let files = [FileChange(path: "internal/auth/retry.go", code: "M", added: 4, deleted: 2),
                 FileChange(path: "internal/auth/login_test.go", code: "A", added: 12, deleted: 0)]
    let d = chatPRDraft(message: "Fix the login retry flake\n\nWait on the injected clock after a failure,\nnot before the first try.",
                        asked: ["The login test is flaky on CI — find out why and fix it.", "continue", "   "], files: files)
    #expect(d.title == "Fix the login retry flake")
    #expect(d.body == """
    Wait on the injected clock after a failure,
    not before the first try.

    ## Changes

    - `internal/auth/login_test.go` (new) +12 −0
    - `internal/auth/retry.go` +4 −2

    ## Asked in the chat

    > The login test is flaky on CI — find out why and fix it.
    """)
    // A one-line message: no paragraph of its own; nothing asked: no section.
    let short = chatPRDraft(message: "Bump the version", asked: [], files: [])
    #expect(short.title == "Bump the version" && short.body.isEmpty)
    // A long first line is cut for a title.
    #expect(chatPRDraft(message: String(repeating: "x", count: 120), asked: [], files: []).title.count == 72)
}

@Test func chatCIPromptFromTheServerOrItsOwn() {
    // The server's own words when it gives them.
    #expect(chatCIPrompt(prompt: "Fix this: …", workflow: "ci", job: nil, url: nil, log: "x", branch: "feat") == "Fix this: …")
    // An older server: the end of the log, and where the run is.
    let log = (1...80).map { "line \($0)" }.joined(separator: "\n")
    let p = chatCIPrompt(prompt: nil, workflow: "ci", job: "test (macos)", url: "https://x/runs/4", log: log, branch: "feat")
    #expect(p.hasPrefix("CI failed on feat (ci · test (macos)). The end of its log:\n\n```\nline 41\n"))
    #expect(p.contains("line 80\n```"))
    #expect(p.hasSuffix("Find why, fix it, and run that check again here.\n\nThe run: https://x/runs/4"))
    #expect(!chatCIPrompt(prompt: "", workflow: nil, job: nil, url: nil, log: "", branch: "b").isEmpty)
}

@Test func gitButtonInEitherView() {
    // An agent in a project's checkout: the button as a chat and as its
    // terminal alike; a Chat session showing its terminal too.
    #expect(paneShowsGitButton(inProject: true, agent: true, chatSession: false))
    #expect(paneShowsGitButton(inProject: true, agent: false, chatSession: true))
    #expect(paneShowsGitButton(inProject: true, agent: true, chatSession: true))
    // A plain shell, or anything outside a project: none.
    #expect(!paneShowsGitButton(inProject: true, agent: false, chatSession: false))
    #expect(!paneShowsGitButton(inProject: false, agent: true, chatSession: false))
    #expect(!paneShowsGitButton(inProject: false, agent: false, chatSession: true))
}
