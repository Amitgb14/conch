@testable import ConchKit
import Foundation
import Testing

// A team made in workspace 2 is that workspace's: with nobody in it, its
// row is offered there and not in workspace 1, as a host saved there is.
// Teams are config.toml's, for every workspace; which workspace made one
// is ui.json's (`teams` beside `hosts`), and a team none made — one from
// before, or made in Settings — stays in the first.
@Suite struct TeamWorkspaceTests {
    func agentsRows(_ s: Snapshot, teams: [AgentTeam], in ws: Workspace?) -> [String] {
        let tree = s.tree(machine: "local", in: ws, teams: teams)
        func find(_ n: TreeNode) -> TreeNode? {
            if case .section("Agents") = n.kind { return n }
            for c in n.children ?? [] { if let f = find(c) { return f } }
            return nil
        }
        return (find(tree)?.children ?? []).map(\.title)
    }

    let ui = #"""
    {"first_space":{"projects":["r1"]},
     "spaces":[{"id":"s2","name":"two","projects":["r1"],"panes":["p2"],"teams":["Docs"]}]}
    """#

    @Test func anEmptyTeamShowsOnlyInItsWorkspace() throws {
        let spaces = Workspace.load(uiJSON: Data(ui.utf8))
        let one = spaces[0], two = spaces[1]
        #expect(two.shows(team: "Docs") && !one.shows(team: "Docs"))
        #expect(one.shows(team: "Old") && !two.shows(team: "Old")) // made before, or in Settings: the first's
        var p1 = PaneInfo(id: "p1", name: "p1", agent: AgentStatus(name: "claude", state: .idle), projectID: "r1", branch: "a")
        p1.team = "Old"
        let s = Snapshot(panes: [p1], projects: [ProjectInfo(id: "r1", name: "conch", path: "/c")])
        let teams = [AgentTeam(name: "Old"), AgentTeam(name: "Docs")]
        // Both workspaces list project r1, so its agent (in Old) shows in
        // both; Docs, made in workspace 2 with nobody in it, only there.
        #expect(agentsRows(s, teams: teams, in: one) == ["Old"])
        #expect(agentsRows(s, teams: teams, in: two) == ["Old", "Docs"])
    }

    @Test func aTeamWithAgentsHereShowsWhereverItWasMade() throws {
        // An agent of workspace 2 put in the first's team: the row is
        // there, since the agent is — only an empty row follows the team.
        let spaces = Workspace.load(uiJSON: Data(ui.utf8))
        var p2 = PaneInfo(id: "p2", name: "p2", agent: AgentStatus(name: "claude", state: .idle), projectID: "r1", branch: "b")
        p2.team = "Old"
        let s = Snapshot(panes: [p2], projects: [ProjectInfo(id: "r1", name: "conch", path: "/c")])
        #expect(agentsRows(s, teams: [AgentTeam(name: "Old")], in: spaces[1]).contains("Old"))
    }

    @Test func joiningRenamingAndRemovingATeamsWorkspace() throws {
        var data = try joiningTeam("API", workspace: "s2", in: Data(ui.utf8))
        var spaces = Workspace.load(uiJSON: data)
        #expect(spaces[1].teams == ["Docs", "API"] && !spaces[0].shows(team: "API"))
        data = try changingInSpaces("teams", "API", to: "Backend", in: data)
        spaces = Workspace.load(uiJSON: data)
        #expect(spaces[1].teams == ["Docs", "Backend"] && !spaces[0].shows(team: "Backend"))
        data = try changingInSpaces("teams", "Backend", to: nil, in: data)
        data = try changingInSpaces("teams", "Docs", to: nil, in: data)
        spaces = Workspace.load(uiJSON: data)
        #expect(spaces[1].teams.isEmpty)
        let obj = try #require(try JSONSerialization.jsonObject(with: data) as? [String: Any])
        let s2 = try #require((obj["spaces"] as? [[String: Any]])?.first)
        #expect(s2["teams"] == nil && s2["projects"] as? [String] == ["r1"]) // the rest kept
        // A team in no list: the workspaces' lists as they were.
        let same = Workspace.load(uiJSON: try changingInSpaces("teams", "Nobody", to: "X", in: Data(ui.utf8)))
        #expect(same.map(\.teams) == Workspace.load(uiJSON: Data(ui.utf8)).map(\.teams))
    }

    // An agent's Team ▸ in a workspace lists that workspace's teams only:
    // made there, or with its agents in them, and the agent's own.
    @Test func theTeamMenuListsThisWorkspacesTeams() throws {
        let spaces = Workspace.load(uiJSON: Data(#"""
        {"first_space":{"projects":["r1"]},
         "spaces":[{"id":"s2","projects":["r2"],"teams":["Docs"]}]}
        """#.utf8))
        func agent(_ id: String, _ project: String, team: String? = nil) -> PaneInfo {
            var p = PaneInfo(id: id, name: id, agent: AgentStatus(name: "claude", state: .idle), projectID: project, branch: "b")
            p.team = team
            return p
        }
        let s = Snapshot(panes: [agent("p1", "r1", team: "Backend"), agent("p2", "r2"), agent("p3", "r2", team: "Shared")],
                         projects: [ProjectInfo(id: "r1", name: "api", path: "/a"), ProjectInfo(id: "r2", name: "web", path: "/w")])
        let teams = [AgentTeam(name: "Backend"), AgentTeam(name: "Docs"), AgentTeam(name: "Old")]
        func menu(_ pane: String, _ ws: Workspace?) -> [String] {
            let node = TreeNode(id: "pane:\(pane)", kind: .agent("local|\(pane)"), title: pane)
            let items: [RowMenuItem] = s.menu(for: node, machine: "local", teams: teams, canTeam: true, in: ws)
            let team: RowMenuItem? = items.first { $0.title == "Team" }
            let titles: [String] = (team?.children ?? []).map { $0.title }
            return titles.filter { !$0.isEmpty }
        }
        // Workspace 2: its own Docs, and Shared (one of its agents is in it); not Backend or Old.
        #expect(menu("p2", spaces[1]) == ["Docs", "Shared", "New Team…"])
        // An agent here already in a team of the other workspace keeps seeing it, ticked.
        #expect(menu("p3", spaces[1]).contains("✓ Shared"))
        // Workspace 1: Backend (its agent), Old (no workspace claims it); not Docs.
        let one = menu("p1", spaces[0])
        #expect(one.contains("✓ Backend") && one.contains("Old") && !one.contains("Docs"))
        // No workspace given: every team, as before.
        #expect(menu("p2", nil).filter { $0 != "New Team…" && $0 != "No Team" && $0 != "By Rule" }.sorted() == ["Backend", "Docs", "Old", "Shared"])
    }

    // Settings → Teams says each team's workspace, and moves one: out of
    // every list, into the one picked; to the first, out of the others.
    @Test func aTeamsWorkspaceIsSaidAndMoved() throws {
        let ui = #"""
        {"first_space":{"name":"main","projects":["r1"]},
         "spaces":[{"id":"s2","teams":["Docs"]},{"id":"s3","name":"ops"}]}
        """#
        var spaces = Workspace.load(uiJSON: Data(ui.utf8))
        #expect(teamWorkspace("Docs", in: spaces) == 1)
        #expect(teamWorkspace("ok", in: spaces) == 0) // none made it: the first's
        #expect(spaces.indices.map { workspaceTitle(spaces[$0], at: $0) } == ["main", "Workspace 2", "ops"])

        var data = try movingTeam("ok", to: "s3", in: Data(ui.utf8))
        spaces = Workspace.load(uiJSON: data)
        #expect(teamWorkspace("ok", in: spaces) == 2 && !spaces[0].shows(team: "ok") && spaces[2].shows(team: "ok"))
        data = try movingTeam("Docs", to: "first", in: data)
        spaces = Workspace.load(uiJSON: data)
        #expect(teamWorkspace("Docs", in: spaces) == 0 && spaces[0].shows(team: "Docs") && !spaces[1].shows(team: "Docs"))
        data = try movingTeam("ok", to: "s2", in: data) // from one later workspace to another
        spaces = Workspace.load(uiJSON: data)
        #expect(spaces[1].teams == ["ok"] && spaces[2].teams.isEmpty)
        // A workspace that has gone (closed meanwhile): the team is the first's again.
        spaces = Workspace.load(uiJSON: try movingTeam("ok", to: "gone", in: data))
        #expect(teamWorkspace("ok", in: spaces) == 0)
    }

    // A workspace that lists no projects keeps its agents under CLI, and
    // there they go under their teams too: an agent of workspace 2 put in
    // "ok" is under an "ok" row, not lost among the others.
    @Test func cliAgentsAreGroupedByTeam() throws {
        let spaces = Workspace.load(uiJSON: Data(#"""
        {"first_space":{"projects":["r1"]},
         "spaces":[{"id":"s2","panes":["local|p2","local|p3"]}]}
        """#.utf8))
        var p2 = PaneInfo(id: "p2", name: "p2", agent: AgentStatus(name: "claude", state: .idle), projectID: "r1", branch: "x")
        p2.team = "ok"
        let p3 = PaneInfo(id: "p3", name: "p3", agent: AgentStatus(name: "codex", state: .idle), projectID: "r1", branch: "y")
        let s = Snapshot(panes: [p2, p3], projects: [ProjectInfo(id: "r1", name: "conch", path: "/c")])
        let teams = [AgentTeam(name: "ok"), AgentTeam(name: "Empty")]
        let tree = s.tree(machine: "local", in: spaces[1], teams: teams)
        func cliAgents(_ n: TreeNode) -> TreeNode? {
            if case .cliSection(_, .agents) = n.kind { return n }
            for c in n.children ?? [] { if let f = cliAgents(c) { return f } }
            return nil
        }
        let agents = try #require(cliAgents(tree))
        let kids = agents.children ?? []
        #expect(kids.map(\.title) == ["ok", "No team"]) // no empty "Empty" row: CLI has no project to start one in
        #expect(kids[0].agentKeys == ["local|p2"] && kids[1].agentKeys == ["local|p3"])
        #expect(kids[0].kind == .team(project: "local|cli", name: "ok"))
        // Nobody in a team: CLI's list as it always was.
        let plain = Snapshot(panes: [p3], projects: [ProjectInfo(id: "r1", name: "conch", path: "/c")])
        let flat = try #require(cliAgents(plain.tree(machine: "local", in: spaces[1], teams: teams)))
        #expect((flat.children ?? []).allSatisfy { if case .agent = $0.kind { return true }; return false })
        // Its row menu: shown side by side under the team's name alone; no start, no project.
        let menu = s.menu(for: kids[0], machine: "local", teams: teams, canTeam: true, in: spaces[1]).map(\.title)
        #expect(menu.contains("Show Side by Side") && !menu.contains("Start an Agent in This Team"))
    }
}
