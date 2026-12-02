import Testing
@testable import ConchKit

// A chat's text is set larger than the rest of the window's, which it
// reads beside: 13 points is a message's body, 15 in a chat, and each of
// its sizes in step, to the half point.
struct ChatTextSizeTests {
    @Test func larger() {
        #expect(chatFontSize(13) == 15)
        #expect(chatFontSize(12) == 14)
        #expect(chatFontSize(12.5) == 14.5)
        #expect(chatFontSize(11) == 12.5)
        #expect(chatFontSize(14) == 16)
    }

    @Test func inStep() {
        // Bigger stays bigger: no two sizes trade places.
        let sizes: [Double] = [9, 10, 10.5, 11, 11.5, 12, 12.5, 13, 13.5, 14, 15, 16]
        let chat = sizes.map(chatFontSize)
        #expect(chat == chat.sorted())
        #expect(zip(sizes, chat).allSatisfy { $1 >= $0 })
    }
}
