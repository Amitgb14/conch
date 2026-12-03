import Foundation

/// Whether a chat keeps its end in view as it grows. The end's marker
/// leaving the screen is not enough to stop: an answer streaming in pushes
/// it below the fold before the chat has scrolled to it, and taking that as
/// the person scrolling away left every reply to be scrolled to by hand.
/// So only the person scrolling stops it — a scroll they make that leaves
/// the end out of sight — and reaching the end, sending, or Latest starts it
/// again.
public struct ChatFollow: Equatable, Sendable {
    public private(set) var following = true
    /// The end's marker is on screen.
    public private(set) var endVisible = true
    /// The person is scrolling this chat now.
    public private(set) var personScrolling = false

    public init() {}

    public mutating func endShown() {
        endVisible = true
        following = true
    }

    public mutating func endHidden() {
        endVisible = false
        if personScrolling { following = false }
    }

    public mutating func personBegan() { personScrolling = true }

    /// A scroll of theirs ended: followed again if it ended at the end.
    public mutating func personEnded() {
        personScrolling = false
        following = endVisible
    }

    /// Sent, or Latest pressed: back to the end and following.
    public mutating func jump() { following = true }
}
