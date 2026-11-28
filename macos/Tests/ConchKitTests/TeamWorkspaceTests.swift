import ConchKit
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
}
