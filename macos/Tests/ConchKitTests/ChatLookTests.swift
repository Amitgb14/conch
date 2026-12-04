import Testing
@testable import ConchKit

@Test func chatLookReadsChatTable() {
    let toml = """
    [app]
    text_size = 120
    [chat]
    style = "plex"
    text_size = "large"
    width = "wide"
    thinking = "shown"
    [chat.models]
    claude = "claude-haiku-5-5"
    """
    let l = ChatLook(toml: toml)
    #expect(l.style == .plex && l.size == .large && l.wide && l.thinkingShown)
    #expect(l.column == nil)
}

@Test func chatLookDefaults() {
    // Nothing set, unknown values, and [app]'s text_size are not the chat's.
    for toml in [nil, "", "[chat]\nstyle = \"comic\"\ntext_size = \"huge\"\nwidth = \"narrow\"\n", "[app]\ntext_size = 140\n"] {
        let l = ChatLook(toml: toml)
        #expect(l == ChatLook())
        #expect(l.column == ChatType.column)
    }
}

@Test func chatTextSizesAre14_15_17() {
    #expect(ChatType.body * ChatTextSize.small.scale == 14)
    #expect(ChatType.body * ChatTextSize.normal.scale == 15)
    #expect(ChatType.body * ChatTextSize.large.scale == 17)
    #expect(ChatTextSize.normal.setting == "" && ChatStyle.geist.setting == "")
}

@Test func chatFacesFallBackToGeistThenSystem() {
    let all: Set = ["Geist", "Geist Mono", "IBM Plex Sans", "IBM Plex Mono", "Inter", "JetBrains Mono"]
    #expect(chatFace(monospaced: false, terminalStyle: false, available: all, style: .plex) == "IBM Plex Sans")
    #expect(chatFace(monospaced: true, terminalStyle: false, available: all, style: .inter) == "JetBrains Mono")
    // The Terminal style is mono everywhere, in the style's mono.
    #expect(chatFace(monospaced: false, terminalStyle: true, available: all, style: .plex) == "IBM Plex Mono")
    // A style whose faces are missing is set in Geist; with no Geist, the system's.
    #expect(chatFace(monospaced: false, terminalStyle: false, available: ["Geist"], style: .inter) == "Geist")
    #expect(chatFace(monospaced: true, terminalStyle: false, available: [], style: .plex) == nil)
    // As before for Geist itself.
    #expect(chatFace(monospaced: false, terminalStyle: false, available: all) == "Geist")
}
