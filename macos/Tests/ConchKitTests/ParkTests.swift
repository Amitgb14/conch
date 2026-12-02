import ConchKit
import Foundation
import Testing

// A parked agent (agent.park.v1): its program ended to save memory, its
// pane kept to resume it in. The tree says "parked" rather than passing
// it off as an idle agent still running.

@Test func aParkedPaneSaysSo() throws {
    let json = """
    {"id":"p4","name":"claude","state":"running","agent":{"name":"claude","state":"idle"},
     "parked":{"agent":"claude","session":"s1","since":"2026-12-01T10:00:00Z"}}
    """
    let dec = JSONDecoder()
    dec.dateDecodingStrategy = .iso8601
    var p = try dec.decode(PaneInfo.self, from: Data(json.utf8))
    #expect(p.parked == ParkedAgent(agent: "claude", session: "s1", since: ISO8601DateFormatter().date(from: "2026-12-01T10:00:00Z")))
    #expect(paneEndBadge(p) == BadgePart("parked", .muted))
    // Woken: an idle agent again, with no badge of its own.
    p.parked = nil
    #expect(paneEndBadge(p) == nil)
    // An older server never says it.
    let old = try dec.decode(PaneInfo.self, from: Data(#"{"id":"p4","name":"claude","state":"running","agent":{"name":"claude","state":"idle"}}"#.utf8))
    #expect(old.parked == nil)
}

// The toolbar's sleep count: parked panes only, never an idle agent that
// is still running, and nothing at all from an empty snapshot.
@Test func parkedPanesAreCounted() throws {
    let dec = JSONDecoder()
    dec.dateDecodingStrategy = .iso8601
    func pane(_ json: String) throws -> PaneInfo { try dec.decode(PaneInfo.self, from: Data(json.utf8)) }
    var s = Snapshot()
    #expect(s.parkedCount() == 0)
    s.panes = [
        try pane(#"{"id":"p1","name":"a","state":"running","agent":{"name":"claude","state":"idle"},"parked":{"agent":"claude"}}"#),
        try pane(#"{"id":"p2","name":"b","state":"running","agent":{"name":"claude","state":"idle"}}"#),
        try pane(#"{"id":"p3","name":"c","state":"running","agent":{"name":"codex","state":"done"},"parked":{"agent":"codex"}}"#),
    ]
    #expect(s.parkedCount() == 2)
}
