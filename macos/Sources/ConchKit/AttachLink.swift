import Foundation

// The app's control messages to a pane's `conch attach -raw`, by a socket
// attach listens on (-control SOCKET), rather than pasted into the pane's
// terminal. Until attach has started and put that terminal into raw mode
// the terminal echoes what it is sent, and the app tells a new pane its
// room at its first layout — before attach is running — so the paste was
// printed on the screen of every new terminal and agent. A message sent
// here before attach listens waits for it instead (cmd/conch/attachsock.go).

/// Whether `conch attach` takes -control, from its usage line.
public func attachControls(_ usage: String) -> Bool { usage.contains("[-control") }

/// A path for a pane's control socket: short, since macOS keeps a unix
/// socket's path under 104 bytes, and in this user's own temporary folder.
public func attachControlSocketPath(tmp: String = NSTemporaryDirectory()) -> String {
    let name = "conch-a-\(UUID().uuidString.prefix(8)).sock"
    let path = (tmp as NSString).appendingPathComponent(name)
    return path.utf8.count < 100 ? path : "/tmp/" + name
}

/// One pane's link to its attach. Lines are sent in order; those sent
/// before attach is listening are kept and sent once it is. Every method
/// may be called from any thread.
public final class AttachLink: @unchecked Sendable {
    public let path: String
    private let queue = DispatchQueue(label: "conch.attach-link")
    private let retry: TimeInterval
    private let patience: TimeInterval
    // On queue only.
    private var fd: Int32 = -1
    private var pending: [String] = []
    private var closed = false
    private var waiting = false
    private var since: Date?

    /// retry is how often attach is looked for; patience how long after
    /// the first message it is looked for at all — an attach that never
    /// listens (an older conch, one that failed) is not looked for for
    /// ever, and what was kept is dropped.
    public init(path: String, retry: TimeInterval = 0.03, patience: TimeInterval = 30) {
        self.path = path
        self.retry = retry
        self.patience = patience
    }

    /// The most kept while attach is not yet listening: the newest, since
    /// a room said later replaces one said before.
    public static let keep = 32

    /// Sends one message (attachControlBody), a line of its own.
    public func send(_ body: String) {
        queue.async { [self] in
            guard !closed else { return }
            pending.append(body + "\n")
            if pending.count > Self.keep { pending.removeFirst(pending.count - Self.keep) }
            flush()
        }
    }

    /// Whether attach is reached.
    public var connected: Bool { queue.sync { fd >= 0 } }

    /// Messages waiting for attach.
    public var waitingCount: Int { queue.sync { pending.count } }

    /// Sends nothing more; after it returns nothing is written.
    public func close() {
        queue.sync {
            closed = true
            pending = []
            if fd >= 0 { Darwin.close(fd); fd = -1 }
        }
    }

    deinit {
        if fd >= 0 { Darwin.close(fd) }
    }

    // On queue.

    private func flush() {
        guard !closed, !pending.isEmpty else { return }
        if fd < 0 {
            fd = unixConnect(path)
            if fd < 0 {
                later()
                return
            }
            since = nil
        }
        while let line = pending.first {
            if writeAll(fd, Array(line.utf8)) {
                pending.removeFirst()
            } else {
                // attach went (its pane ended, or it restarted): what is
                // left goes to the next one listening there, if any.
                Darwin.close(fd)
                fd = -1
                later()
                return
            }
        }
    }

    private func later() {
        let start = since ?? Date()
        since = start
        if Date().timeIntervalSince(start) > patience {
            pending = []
            since = nil
            return
        }
        guard !waiting else { return }
        waiting = true
        queue.asyncAfter(deadline: .now() + retry) { [self] in
            waiting = false
            flush()
        }
    }
}

/// A connected unix socket, or -1.
func unixConnect(_ path: String) -> Int32 {
    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    let bytes = Array(path.utf8)
    guard bytes.count < MemoryLayout.size(ofValue: addr.sun_path) else { return -1 }
    let fd = socket(AF_UNIX, SOCK_STREAM, 0)
    guard fd >= 0 else { return -1 }
    withUnsafeMutableBytes(of: &addr.sun_path) { buf in
        for (i, b) in bytes.enumerated() { buf[i] = b }
        buf[bytes.count] = 0
    }
    let ok = withUnsafePointer(to: &addr) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
            connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
        }
    }
    guard ok == 0 else {
        Darwin.close(fd)
        return -1
    }
    noSigPipe(fd)
    return fd
}

private func writeAll(_ fd: Int32, _ bytes: [UInt8]) -> Bool {
    var off = 0
    while off < bytes.count {
        let n = bytes[off...].withUnsafeBytes { write(fd, $0.baseAddress, $0.count) }
        if n < 0 {
            if errno == EINTR { continue }
            return false
        }
        off += n
    }
    return true
}
