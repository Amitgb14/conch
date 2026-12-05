import ConchKit
import Foundation
import Testing

// A pane's live folder (pane.dir.v1), and where it started standing in for
// it from an older server.

private func pane(_ json: String) throws -> PaneInfo {
    try conchDecoder().decode(PaneInfo.self, from: Data(json.utf8))
}

@Test func liveFolderIsRead() throws {
    let p = try pane(#"{"id":"p3","name":"zsh","cwd":"/w/conch-demo","dir":"/Users/a","state":"running"}"#)
    #expect(p.dir == "/Users/a")
    #expect(p.cwd == "/w/conch-demo")
    #expect(p.whereNow == "/Users/a")
}

@Test func olderServerFallsBackToCwd() throws {
    let p = try pane(#"{"id":"p3","name":"zsh","cwd":"/w/conch-demo","state":"running"}"#)
    #expect(p.dir == nil)
    #expect(p.whereNow == "/w/conch-demo")
    #expect(try pane(#"{"id":"p3","name":"zsh","cwd":"/w","dir":"","state":"running"}"#).whereNow == "/w")
    #expect(try pane(#"{"id":"p3","name":"zsh","state":"running"}"#).whereNow == nil)
}
