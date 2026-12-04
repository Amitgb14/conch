import Foundation
import Testing
@testable import ConchKit

/// A listening unix socket standing in for attach: what it is sent, line
/// by line, from its first connection.
private final class FakeAttach: @unchecked Sendable {
    let path: String
    private let fd: Int32
    private let lock = NSLock()
    private var got = ""

    init(path: String) {
        self.path = path
        unlink(path)
        fd = socket(AF_UNIX, SOCK_STREAM, 0)
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        withUnsafeMutableBytes(of: &addr.sun_path) { buf in
            for (i, b) in path.utf8.enumerated() { buf[i] = b }
        }
        _ = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(self.fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) }
        }
        listen(self.fd, 4)
        let listening = fd
        Thread { [weak self] in
            let c = accept(listening, nil, nil)
            guard c >= 0 else { return }
            var buf = [UInt8](repeating: 0, count: 4096)
            while true {
                let n = read(c, &buf, buf.count)
                if n <= 0 { break }
                self?.add(String(decoding: buf[0..<n], as: UTF8.self))
            }
            close(c)
        }.start()
    }

    private func add(_ s: String) { lock.lock(); got += s; lock.unlock() }
    var text: String { lock.lock(); defer { lock.unlock() }; return got }

    func stop() {
        close(fd)
        unlink(path)
    }
}

private func waitUntil(_ seconds: Double = 5, _ ok: () -> Bool) -> Bool {
    let end = Date().addingTimeInterval(seconds)
    while Date() < end {
        if ok() { return true }
        usleep(10_000)
    }
    return ok()
}

@Test func attachControlsFromUsage() {
    #expect(attachControls("usage: conch attach [-hold] [-raw] [-view] [-control SOCKET] PANE"))
    #expect(!attachControls("usage: conch attach [-hold] [-raw] [-view] PANE"))
    #expect(!attachControls(""))
}

@Test func attachControlSocketPathIsShort() {
    let p = attachControlSocketPath()
    #expect(p.utf8.count < 104)
    #expect(p.hasSuffix(".sock"))
    #expect(attachControlSocketPath() != p)
    // A temporary folder too deep for a socket: /tmp instead.
    let deep = attachControlSocketPath(tmp: "/" + String(repeating: "d", count: 120))
    #expect(deep.hasPrefix("/tmp/conch-a-"))
}

@Test func attachLinkKeepsWhatIsSentBeforeAttachListens() {
    let path = attachControlSocketPath()
    let link = AttachLink(path: path, retry: 0.01)
    defer { link.close() }
    link.send("one")
    link.send("two")
    #expect(waitUntil(1) { link.waitingCount == 2 })
    #expect(!link.connected)
    // attach starts listening: both arrive, in order, and then the rest.
    let fake = FakeAttach(path: path)
    defer { fake.stop() }
    #expect(waitUntil { fake.text == "one\ntwo\n" })
    link.send("three")
    #expect(waitUntil { fake.text == "one\ntwo\nthree\n" })
    #expect(link.connected)
    #expect(link.waitingCount == 0)
}

@Test func attachLinkKeepsOnlyTheNewest() {
    let link = AttachLink(path: attachControlSocketPath(), retry: 0.01)
    defer { link.close() }
    for i in 0..<(AttachLink.keep + 5) { link.send("m\(i)") }
    #expect(waitUntil(1) { link.waitingCount == AttachLink.keep })
}

@Test func attachLinkGivesUpOnAnAttachThatNeverListens() {
    let link = AttachLink(path: attachControlSocketPath(), retry: 0.01, patience: 0.05)
    defer { link.close() }
    link.send("lost")
    #expect(waitUntil(2) { link.waitingCount == 0 })
    #expect(!link.connected)
}

@Test func attachLinkSendsNothingAfterClose() {
    let path = attachControlSocketPath()
    let link = AttachLink(path: path, retry: 0.01)
    link.send("before")
    link.close()
    link.send("after")
    let fake = FakeAttach(path: path)
    defer { fake.stop() }
    usleep(100_000)
    #expect(fake.text.isEmpty)
    #expect(link.waitingCount == 0)
}

@Test func newPaneSizeForTabsAndSplits() {
    let full = (cols: 160, rows: 48)
    let pane = (cols: 101, rows: 41)
    // A tab of its own: the full tab, whatever is focused.
    #expect(newPaneSize(full: full, splitting: pane, axis: nil).map { [$0.cols, $0.rows] } == [160, 48])
    // Beside the focused pane: half its width, less the divider.
    #expect(newPaneSize(full: full, splitting: pane, axis: .horizontal).map { [$0.cols, $0.rows] } == [50, 41])
    // Below it: half its height.
    #expect(newPaneSize(full: full, splitting: pane, axis: .vertical).map { [$0.cols, $0.rows] } == [101, 20])
    // Nothing focused that is a pane (a git tab): half the full tab.
    #expect(newPaneSize(full: full, splitting: nil, axis: .horizontal).map { [$0.cols, $0.rows] } == [79, 48])
    // Nothing known at all, or too small to say.
    #expect(newPaneSize(full: nil, splitting: nil, axis: .vertical) == nil)
    #expect(newPaneSize(full: nil, splitting: nil, axis: nil) == nil)
    #expect(newPaneSize(full: nil, splitting: (cols: 1, rows: 1), axis: .horizontal) == nil)
    // Tiny but splittable: never under two cells.
    #expect(newPaneSize(full: nil, splitting: (cols: 3, rows: 3), axis: .horizontal).map { [$0.cols, $0.rows] } == [2, 3])
}
