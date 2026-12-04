import Foundation
import Testing
@testable import ConchKit

@Test func fenceNamesALanguage() {
    #expect(CodeLanguage(fence: "go") == .go)
    #expect(CodeLanguage(fence: "golang") == .go)
    #expect(CodeLanguage(fence: "TypeScript") == .typescript)
    #expect(CodeLanguage(fence: "tsx") == .typescript)
    #expect(CodeLanguage(fence: "js") == .typescript)
    #expect(CodeLanguage(fence: "bash") == .shell)
    #expect(CodeLanguage(fence: "console") == .shell)
    #expect(CodeLanguage(fence: "py") == .python)
    #expect(CodeLanguage(fence: "yml") == .yaml)
    #expect(CodeLanguage(fence: "cpp") == .c)
    #expect(CodeLanguage(fence: "go title=main.go") == .go)
    #expect(CodeLanguage(fence: "") == .plain)
    #expect(CodeLanguage(fence: "brainfuck") == .plain)
}

@Test func longCodeFolds() {
    let short = (1...10).map { "line \($0)" }.joined(separator: "\n")
    #expect(codeFold(short) == (short, 0))
    let long = (1...40).map { "line \($0)" }.joined(separator: "\n")
    let f = codeFold(long)
    #expect(f.hidden == 16)
    #expect(f.shown.split(separator: "\n").count == 24)
    #expect(f.shown.hasSuffix("line 24"))
    // Folding one line away is no fold.
    let edge = (1...25).map { "line \($0)" }.joined(separator: "\n")
    #expect(codeFold(edge).hidden == 0)
}
