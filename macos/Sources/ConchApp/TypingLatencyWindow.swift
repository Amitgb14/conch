import AppKit
import Combine
import ConchKit
import SwiftUI

/// Window → Typing Latency: how long a key takes to come back on screen
/// in this app, through conch and without it (ConchKit/TypingLatency.swift
/// says how). It starts one pane of its own on this computer for the
/// time it measures, and closes it after; it types into nothing else.

/// The window, made once and brought forward again.
@MainActor
final class TypingLatencyWindow {
    private var window: NSWindow?
    private let probe: LatencyProbe
    private let store: Store
    private var look: AnyCancellable?

    init(store: Store) {
        self.store = store
        probe = LatencyProbe(store: store)
    }

    func show() {
        if window == nil {
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 980, height: 760),
                             styleMask: [.titled, .closable, .resizable, .miniaturizable], backing: .buffered, defer: false)
            w.title = "Typing Latency"
            w.isReleasedWhenClosed = false
            w.minSize = NSSize(width: 760, height: 560)
            w.contentView = NSHostingView(rootView: TypingLatencyView(probe: probe, look: store.look).noFocusRings())
            look = store.look.$theme.sink { [weak w] t in
                w?.appearance = NSAppearance(named: t.light ? .aqua : .darkAqua)
                w?.backgroundColor = Theme.ns(t.chrome)
            }
            let probe = probe
            NotificationCenter.default.addObserver(forName: NSWindow.willCloseNotification, object: w, queue: .main) { _ in
                MainActor.assumeIsolated { probe.stop() }
            }
            w.center()
            w.setFrameAutosaveName("conch.typing")
            window = w
        }
        if UserDefaults.standard.bool(forKey: "background") { window?.orderBack(nil) } else { window?.makeKeyAndOrderFront(nil) }
    }

    /// Measures, and writes the report to a file once done.
    func measure(reportTo path: String) {
        probe.start { report in try? report.write(toFile: path, atomically: true, encoding: .utf8) }
    }
}

/// One measurement: the two terminals, the keys typed into them and what
/// the trace said.
@MainActor
final class LatencyProbe: ObservableObject {
    enum Phase: Equatable {
        case idle
        case starting(String)
        case running(done: Int, of: Int)
        case finished
        case failed(String)
    }

    @Published var phase: Phase = .idle
    @Published var keys = 200
    @Published private(set) var direct: [LatencySample] = []
    @Published private(set) var conch: [LatencySample] = []
    @Published private(set) var breakdown: [(LatencyStage, LatencyStats)] = []
    /// A pane fed straight into Ghostty, no attach (DirectPane.swift): only
    /// with a libghostty that has the manual backend.
    @Published private(set) var link: [LatencySample] = []
    @Published private(set) var linkBreakdown: [(LatencyStage, LatencyStats)] = []
    @Published private(set) var note: String?
    @Published private(set) var tracePath: String?
    /// The terminals while they are measured: Ghostty alone, and through conch.
    @Published private(set) var terminals: [NSView] = []

    private let store: Store
    private var task: Task<Void, Never>?
    /// Keys typed into each before any is timed: the first through a new
    /// pane pay for things only a first key does.
    private let warm = 5
    /// How long a key's echo is waited for before it counts as never shown.
    private let patience: Int64 = 2_000_000

    init(store: Store) { self.store = store }

    var running: Bool { task != nil }

    var report: String {
        latencyReport(direct: direct, conch: conch, breakdown: breakdown, link: link, linkBreakdown: linkBreakdown,
                      typing: KeyDelays.shared.stats, note: note)
    }

    func start(then done: ((String) -> Void)? = nil) {
        guard task == nil else { return }
        task = Task { [weak self] in
            guard let self else { return }
            await self.measure()
            self.task = nil
            done?(self.phase == .finished ? self.report : "failed: \(self.failure ?? "stopped")")
        }
    }

    func stop() { task?.cancel() }

    private var failure: String? {
        if case .failed(let why) = phase { return why }
        return nil
    }

    private func measure() async {
        direct = []
        conch = []
        breakdown = []
        link = []
        linkBreakdown = []
        note = nil
        #if GHOSTTY
        guard GhosttyRuntime.shared.app != nil else {
            phase = .failed("This build of Conch.app draws panes with SwiftTerm, not Ghostty; the measurement is of Ghostty's.")
            return
        }
        guard let binary = store.binary else {
            phase = .failed("conch is not installed where this app can find it.")
            return
        }
        phase = .starting("Waiting for this computer's server…")
        var conn: Connection?
        for i in 0..<200 where !Task.isCancelled {
            if let c = store.connection("local"), c.hello != nil { conn = c; break }
            // No server after a few seconds: started, as the app's own
            // Start button does — the measurement needs one.
            if i == 30 { store.startServer() }
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        guard let c = conn else {
            phase = .failed("Not connected to this computer's server.")
            return
        }
        guard serverRaws(c.hello?.capabilities) else {
            phase = .failed("This computer's server does not stream a pane's own output (pane.raw.v1), which every Ghostty pane here is shown by. Reload the server.")
            return
        }
        let path = (NSTemporaryDirectory() as NSString)
            .appendingPathComponent("conch-typing-\(UUID().uuidString.prefix(8))\(latencyTraceSuffix)")
        FileManager.default.createFile(atPath: path, contents: nil, attributes: [.posixPermissions: 0o600])
        tracePath = path

        phase = .starting("Starting the probe's pane…")
        struct Create: Encodable {
            var name: String
            var command: [String]
            var env: [String]
            var no_project: Bool
            var cols: Int
            var rows: Int
        }
        let pane: PaneInfo
        do {
            pane = try await c.call("pane.create", Create(name: "Typing latency probe", command: latencyProbeCommand,
                                                          env: ["\(latencyTraceEnv)=\(path)"], no_project: true, cols: 60, rows: 16),
                                    as: PaneInfo.self)
        } catch {
            phase = .failed("The probe's pane would not start: \(error)")
            return
        }
        // Ghostty runs its command through a shell, as a pane's attach is.
        let alone = GhosttyPaneView(command: latencyProbeCommand.map(shellQuote).joined(separator: " "),
                                    environment: conchEnvironment(), raw: true, fontSize: 0)
        var env = conchEnvironment()
        // Without the control token a pane's own attach is given: with it,
        // attach waits to be told the room and the pane keeps the size it
        // was made at, so its replay into a shorter terminal scrolled the
        // ready marker out of view. Without, attach sizes the pane to its
        // terminal first, as from the command line. Typing takes the same
        // way either way.
        env[attachControlEnv] = nil
        env[latencyTraceEnv] = path
        let through = GhosttyPaneView(command: ([binary, "attach", "-raw", pane.id]).map(shellQuote).joined(separator: " "),
                                      environment: env, raw: true, fontSize: 0)
        var views = [alone, through]
        var linkPane: PaneInfo?
        #if GHOSTTY_MANUAL
        // A pane of its own, so its echo never changes what the other two
        // are watching.
        if let p = try? await c.call("pane.create", Create(name: "Typing latency probe (direct)", command: latencyProbeCommand,
                                                          env: ["\(latencyTraceEnv)=\(path)"], no_project: true, cols: 60, rows: 16),
                                     as: PaneInfo.self),
           let l = try? DirectLink(socket: conchSocketPath(), pane: p.id, tracePath: path) {
            linkPane = p
            let v = GhosttyPaneView(link: l, fontSize: 0)
            views.append(v)
            do { try await l.start() } catch { note = "The direct pane would not start: \(error)" }
        }
        #endif
        terminals = views
        func finish() {
            views.forEach { $0.free() }
            terminals = []
            Task {
                try? await c.call("pane.close", PaneRefParams(id: pane.id))
                if let p = linkPane { try? await c.call("pane.close", PaneRefParams(id: p.id)) }
            }
        }

        phase = .starting("Waiting for the terminals…")
        for (v, name) in zip(views, ["Ghostty alone", "the conch pane", "the direct pane"]) {
            guard await waitFor(v, seconds: 10, { $0.contains(latencyProbeReady) }) else {
                finish()
                phase = .failed(Task.isCancelled ? "Stopped." : "\(name) never showed the probe ready.")
                return
            }
        }

        let total = keys
        for i in 0..<(warm + total) {
            if Task.isCancelled { break }
            let key = latencyProbeKeys[i % latencyProbeKeys.count]
            // Each key goes to both, in turns, so whatever else the machine
            // is doing falls on both alike.
            let a = await press(alone, key)
            let b = await press(through, key)
            let l = views.count > 2 ? await press(views[2], key) : nil
            if i >= warm {
                direct.append(a)
                conch.append(b)
                if let l { link.append(l) }
                phase = .running(done: i - warm + 1, of: total)
            }
            // A pause, varied, so no key lands in the same instant of a
            // frame or a timer every time.
            try? await Task.sleep(nanoseconds: UInt64.random(in: 15_000_000...40_000_000))
        }
        let stopped = Task.isCancelled
        finish()
        // attach and the pane write their last steps as the echo goes by;
        // a moment for them to land.
        try? await Task.sleep(nanoseconds: 200_000_000)
        let steps = parseLatencyTrace((try? String(contentsOfFile: path, encoding: .utf8)) ?? "")
        breakdown = latencyBreakdown(conch, steps, pane: pane.id)
        if let p = linkPane { linkBreakdown = latencyBreakdown(link, steps, pane: p.id, link: true) }
        if !steps.contains(where: { $0.at.hasPrefix("attach.") }) {
            note = "conch attach wrote no steps: the conch this app runs (\(binary)) is from before the measurement, so the conch side is not split."
        } else if !steps.contains(where: { $0.pane == pane.id }) {
            note = "The server wrote no steps: it is from before the measurement. Reload the server (its panes carry on) to split its part."
        }
        phase = stopped ? .failed("Stopped after \(conch.count) keys.") : .finished
        #else
        phase = .failed("This build of Conch.app draws panes with SwiftTerm, not Ghostty; the measurement is of Ghostty's.")
        #endif
    }

    #if GHOSTTY
    /// Types one key and waits for what is in view to change: its echo.
    private func press(_ v: GhosttyPaneView, _ key: Character) async -> LatencySample {
        let before = v.viewportText()
        let typed = latencyNow()
        v.typeForProbe(String(key))
        while latencyNow() - typed < patience {
            if v.viewportText() != before { return LatencySample(key: key, typed: typed, shown: latencyNow()) }
            // A short wait, so the main thread stays free for Ghostty: what
            // it costs is in the figures, alike on both sides.
            try? await Task.sleep(nanoseconds: 200_000)
        }
        return LatencySample(key: key, typed: typed, shown: nil)
    }

    private func waitFor(_ v: GhosttyPaneView, seconds: Double, _ ok: (String) -> Bool) async -> Bool {
        let end = Date().addingTimeInterval(seconds)
        while Date() < end, !Task.isCancelled {
            if ok(v.viewportText() ?? "") { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return false
    }
    #endif
}

/// A terminal the probe made, in the window while it is measured.
private struct ProbeTerminal: NSViewRepresentable {
    let view: NSView

    func makeNSView(context: Context) -> NSView {
        let box = NSView()
        hold(box)
        return box
    }

    func updateNSView(_ box: NSView, context: Context) {
        if view.superview !== box { hold(box) }
    }

    private func hold(_ box: NSView) {
        box.subviews.forEach { $0.removeFromSuperview() }
        view.frame = box.bounds
        view.autoresizingMask = [.width, .height]
        box.addSubview(view)
    }
}

struct TypingLatencyView: View {
    @ObservedObject var probe: LatencyProbe
    /// Watched so its failure and warning colours follow the theme.
    @ObservedObject var look: ShownTheme

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Types keys into two Ghostty terminals running the same program — the terminal's own echo, so no program's time is in it — and times each key until Ghostty has its echo. One runs the program directly; the other shows a conch pane through conch attach -raw, the way every pane in this app is shown. The difference is what conch adds. A pane named “Typing latency probe” is started for the run and closed after.")
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                controls
                if probe.terminals.count >= 2 {
                    HStack(spacing: 12) {
                        terminal("Ghostty alone", probe.terminals[0])
                        terminal("Through conch", probe.terminals[1])
                        if probe.terminals.count > 2 { terminal("Direct (no attach)", probe.terminals[2]) }
                    }
                }
                if !probe.direct.isEmpty || !probe.conch.isEmpty { results }
                if !probe.breakdown.isEmpty { stages }
                ownKeys
                if let note = probe.note {
                    Label(note, systemImage: "info.circle").foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                }
                if probe.phase == .finished || !probe.conch.isEmpty, !probe.running {
                    HStack {
                        Button("Copy Report") {
                            NSPasteboard.general.clearContents()
                            NSPasteboard.general.setString(probe.report, forType: .string)
                        }
                        if let p = probe.tracePath, FileManager.default.fileExists(atPath: p) {
                            Button("Show Trace in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: p)]) }
                        }
                    }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private var controls: some View {
        HStack(spacing: 16) {
            Stepper("Keys: \(probe.keys)", value: $probe.keys, in: 50...300, step: 50)
                .disabled(probe.running)
                .fixedSize()
            Button(probe.running ? "Stop" : "Measure") {
                if probe.running { probe.stop() } else { probe.start() }
            }
            .keyboardShortcut(.defaultAction)
            Text(status).foregroundStyle(failed ? Theme.err : .secondary)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private var failed: Bool {
        if case .failed = probe.phase { return true }
        return false
    }

    private var status: String {
        switch probe.phase {
        case .idle: return "Keep this window in front while it runs."
        case .starting(let s): return s
        case .running(let done, let of): return "Key \(done) of \(of)…"
        case .finished: return "Done."
        case .failed(let why): return why
        }
    }

    private func terminal(_ title: String, _ v: NSView) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.caption).foregroundStyle(.secondary)
            ProbeTerminal(view: v)
                .frame(minWidth: 300, maxWidth: .infinity, minHeight: 200, maxHeight: 240)
                .clipShape(RoundedRectangle(cornerRadius: 6))
        }
    }

    private func ms(_ x: Double) -> String { String(format: "%.2f", x) }

    private var results: some View {
        let d = LatencyStats(probe.direct.compactMap(\.ms))
        let c = LatencyStats(probe.conch.compactMap(\.ms))
        return VStack(alignment: .leading, spacing: 8) {
            Text("Key to echo, milliseconds").font(.headline)
            Grid(alignment: .trailing, horizontalSpacing: 18, verticalSpacing: 6) {
                GridRow {
                    Text("").gridColumnAlignment(.leading)
                    ForEach(["p50", "p95", "p99", "max", "mean", "keys"], id: \.self) { Text($0).foregroundStyle(.secondary) }
                }
                row("Ghostty alone", d)
                row("Through conch", c)
                if !probe.link.isEmpty { row("Direct (no attach)", LatencyStats(probe.link.compactMap(\.ms))) }
                if let d, let c {
                    GridRow {
                        Text("conch adds").fontWeight(.semibold)
                        Text(ms(c.p50 - d.p50)).fontWeight(.semibold)
                        Text(ms(c.p95 - d.p95)).fontWeight(.semibold)
                        Text(ms(c.p99 - d.p99))
                        Text(ms(c.max - d.max))
                        Text(ms(c.mean - d.mean))
                        Text("")
                    }
                }
            }
            .font(.system(.body, design: .monospaced))
            let lost = probe.direct.filter { $0.shown == nil }.count + probe.conch.filter { $0.shown == nil }.count
            if lost > 0 { Text("\(lost) keys were never shown within 2 seconds.").foregroundStyle(Theme.warn) }
        }
    }

    @ViewBuilder private func row(_ name: String, _ s: LatencyStats?) -> some View {
        GridRow {
            Text(name)
            if let s {
                Text(ms(s.p50))
                Text(ms(s.p95))
                Text(ms(s.p99))
                Text(ms(s.max))
                Text(ms(s.mean))
                Text("\(s.count)")
            } else {
                Text("—")
                Text("")
                Text("")
                Text("")
                Text("")
                Text("0")
            }
        }
    }

    /// The person's own keys in any Ghostty pane: how long each waited
    /// before the app's main thread took it, which the probe above does
    /// not see. Read again every second while the window is open.
    private var ownKeys: some View {
        TimelineView(.periodic(from: .now, by: 1)) { _ in
            VStack(alignment: .leading, spacing: 8) {
                Text("Your own keys, waiting for the app").font(.headline)
                Text("From when macOS took each key you typed in a pane to when the app's main thread handled it, for the last \(KeyDelays.shared.capacity) keys. The measurement above starts after this, so a busy window shows here and not there.")
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                if let s = KeyDelays.shared.stats {
                    Grid(alignment: .trailing, horizontalSpacing: 18, verticalSpacing: 6) {
                        GridRow {
                            Text("").gridColumnAlignment(.leading)
                            ForEach(["p50", "p95", "p99", "max", "keys"], id: \.self) { Text($0).foregroundStyle(.secondary) }
                        }
                        GridRow {
                            Text("Key to the app")
                            Text(ms(s.p50))
                            Text(ms(s.p95))
                            Text(ms(s.p99))
                            Text(ms(s.max))
                            Text("\(s.count)")
                        }
                    }
                    .font(.system(.body, design: .monospaced))
                } else {
                    Text("No keys yet: type in any pane, then come back.").foregroundStyle(.secondary)
                }
            }
        }
    }

    private var stages: some View {
        VStack(alignment: .leading, spacing: 16) {
            stageTable("Through conch, step by step", probe.breakdown)
            if !probe.linkBreakdown.isEmpty { stageTable("Direct, step by step", probe.linkBreakdown) }
        }
    }

    private func stageTable(_ title: String, _ rows: [(LatencyStage, LatencyStats)]) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title).font(.headline)
            Grid(alignment: .trailing, horizontalSpacing: 18, verticalSpacing: 6) {
                GridRow {
                    Text("").gridColumnAlignment(.leading)
                    Text("p50").foregroundStyle(.secondary)
                    Text("p95").foregroundStyle(.secondary)
                    Text("max").foregroundStyle(.secondary)
                }
                ForEach(Array(rows.enumerated()), id: \.offset) { _, item in
                    GridRow {
                        Text(item.0.name)
                        Text(ms(item.1.p50))
                        Text(ms(item.1.p95))
                        Text(ms(item.1.max))
                    }
                }
            }
            .font(.system(.body, design: .monospaced))
        }
    }
}
