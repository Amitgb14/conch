import Testing
@testable import ConchKit

@Test func anAnswerGrowingPastTheFoldIsStillFollowed() {
    var f = ChatFollow()
    // The reply streams in and pushes the end below the fold before the
    // chat scrolls to it: nobody scrolled, so it keeps following.
    f.endHidden()
    #expect(f.following)
    f.endShown()
    #expect(f.following && f.endVisible)
}

@Test func scrollingUpStopsFollowingAndScrollingBackStartsIt() {
    var f = ChatFollow()
    f.personBegan()
    f.endHidden()
    #expect(!f.following)
    f.personEnded()
    #expect(!f.following, "ended away from the end")
    // New output while they read above: still not followed.
    f.endHidden()
    #expect(!f.following)
    // They scroll back down to the end.
    f.personBegan()
    f.endShown()
    f.personEnded()
    #expect(f.following)
}

@Test func aScrollThatEndsAtTheEndKeepsFollowing() {
    var f = ChatFollow()
    f.personBegan()
    f.endHidden()
    f.endShown()
    f.personEnded()
    #expect(f.following)
}

@Test func sendingOrLatestFollowsAgain() {
    var f = ChatFollow()
    f.personBegan()
    f.endHidden()
    f.personEnded()
    f.jump()
    #expect(f.following)
    // Growth while jumping does not undo it.
    f.endHidden()
    #expect(f.following)
}
