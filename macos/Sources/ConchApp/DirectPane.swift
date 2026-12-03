#if GHOSTTY_MANUAL
import AppKit
import ConchKit
import GhosttyKit

// A pane fed straight into Ghostty: the app is the server's client and the
// surface runs no command (libghostty's manual backend, macos/ghostty-
// manual.patch). What a raw pane otherwise takes — Ghostty's own pty, a
// `conch attach -raw` process reading it, JSON calls answered one at a
// time — is one connection here: output from the server goes into the
// surface on this link's own queue, never the main thread, and keys go
// out as notifications, in order, without waiting for a reply.
//
// A spike, measured by Window → Typing Latency: no letterbox, no hold for
// the pane's size, and what Ghostty writes is all sent as typing (attach
// tells the terminal's own answers apart; a pane here would need that too).

final class DirectLink: @unchecked Sendable {
    let paneID: String
    private let conn: Connection
    private let queue: DispatchQueue
    /// Touched on queue only.
    private var surface: ghostty_surface_t?
    private var closed = false
    private let trace: LatencyTraceWriter?

    init(socket: String, pane: String, tracePath: String?) throws {
        paneID = pane
        queue = DispatchQueue(label: "conch.direct.\(pane)", qos: .userInteractive)
        conn = try Connection(path: socket, client: "conch-mac-direct", queue: queue)
        trace = tracePath.flatMap { LatencyTraceWriter(path: $0) }
        conn.onEvent = { [weak self] name, data in self?.event(name, data) }
    }

    /// The surface output goes into, once it is made.
    func attach(_ s: ghostty_surface_t?) { queue.sync { surface = s } }

    /// Joins the pane: its replay first, then its output as it comes.
    func start() async throws {
        try await conn.handshake()
        struct Ref: Encodable { var id: String }
        struct Start: Decodable { var replay: Data? }
        let start = try await conn.call("pane.raw", Ref(id: paneID), as: Start.self)
        queue.async { [self] in feed(Data(Self.clear.utf8) + (start.replay ?? Data())) }
    }

    /// Stops feeding before the surface goes: after this returns nothing
    /// touches it.
    func close() {
        queue.sync {
            closed = true
            surface = nil
        }
        conn.shutdown()
        trace?.close()
    }

    // Called by Ghostty on its IO thread.

    func typed(_ p: UnsafePointer<CChar>?, _ n: UInt) {
        guard let p, n > 0 else { return }
        let bytes = UnsafeRawBufferPointer(start: p, count: Int(n))
        trace?.mark("link.in", bytes)
        struct Send: Encodable { var id: String; var text: String }
        conn.notify("pane.send_text", Send(id: paneID, text: String(decoding: bytes, as: UTF8.self)))
        trace?.mark("link.sent", bytes)
    }

    func resized(cols: UInt16, rows: UInt16) {
        guard cols > 0, rows > 0 else { return }
        struct Resize: Encodable { var id: String; var cols: Int; var rows: Int }
        conn.notify("pane.resize", Resize(id: paneID, cols: Int(cols), rows: Int(rows)))
    }

    // On queue.

    private func event(_ name: String, _ data: Data) {
        guard name == "pane.output" else { return }
        struct Output: Decodable { var id: String; var data: Data?; var reset: Bool? }
        guard let o = try? JSONDecoder().decode(Output.self, from: data), o.id == paneID, let d = o.data else { return }
        trace?.mark("link.out", d)
        feed(o.reset == true ? Data(Self.clear.utf8) + d : d)
        trace?.mark("link.fed", d)
    }

    private func feed(_ d: Data) {
        guard !closed, let s = surface, !d.isEmpty else { return }
        d.withUnsafeBytes { b in
            ghostty_surface_process_output(s, b.baseAddress?.assumingMemoryBound(to: CChar.self), UInt(b.count))
        }
    }

    /// As attach's rawClear: a soft reset, the screen and scrollback
    /// cleared, so a replay sets everything there is.
    static let clear = "\u{1b}[!p\u{1b}[H\u{1b}[2J\u{1b}[3J"
}
#endif
