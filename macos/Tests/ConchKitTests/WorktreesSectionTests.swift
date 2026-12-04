import Foundation
import Testing
@testable import ConchKit

/// A project's worktrees beside its agents and branches: the section says
/// what copy-on-write saved across them, a row each its own, and the main
/// checkout — the project itself — is not one of them.
@Test func worktreesSectionSaysWhatClonesSaved() throws {
    var s = fixture()
    s.projects[0].worktrees?[1].saved = 3 << 30
    s.projects[0].worktrees?.append(WorktreeInfo(path: "/src/api-fix", branch: "fix", saved: 1 << 30))
    s.projects[0].worktrees?.append(WorktreeInfo(path: "/tmp/triage", branch: nil)) // detached: the server's
    let api = try #require(s.tree().children?.first?.children?.first)
    #expect(api.children?.map(\.title) == ["Agents", "Branches", "Worktrees", "Terminals", "Files"])
    let wts = try #require(api.children?.first { $0.title == "Worktrees" })
    #expect(wts.kind == .section("Worktrees") && wts.id == "s:local|r1:worktrees")
    #expect(wts.badge == "2" && wts.detail == "4.0G")
    #expect(wts.fold == "p:r1/worktrees" && !wts.foldDefault) // folded, as the TUI keeps it
    let rows = wts.children ?? []
    #expect(rows.map(\.title) == ["feat", "fix"])
    #expect(rows[0].id == "w:local|r1:/src/api-feat")
    #expect(rows[0].kind == .branch(project: "local|r1", name: "feat", checkedOut: true))
    #expect(rows[0].parts.last == BadgePart("3.0G", .ok))
    #expect(rows[1].parts == [BadgePart("1.0G", .ok)])
}

@Test func worktreesSectionWithoutSavings() throws {
    // An older server, or a disk without clones: the worktrees, no figure.
    let api = try #require(fixture().tree().children?.first?.children?.first)
    let wts = try #require(api.children?.first { $0.title == "Worktrees" })
    #expect(wts.badge == "1" && wts.detail.isEmpty)
    #expect(wts.children?.first?.parts.contains { $0.tone == .ok } == false)

    // The main checkout alone: no section.
    var s = fixture()
    s.projects[0].worktrees = [WorktreeInfo(path: "/src/api", branch: "main", main: true)]
    let only = try #require(s.tree().children?.first?.children?.first)
    #expect(only.children?.contains { $0.title == "Worktrees" } == false)
}

@Test func savedSizes() {
    #expect(savedShort(0) == "0B")
    #expect(savedShort(900) == "900B")
    #expect(savedShort(2048) == "2.0K")
    #expect(savedShort(410 << 20) == "410M")
    #expect(savedShort(1288 << 20) == "1.3G")
    #expect(savedShort(12 << 30) == "12G")
}
