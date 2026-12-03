import AppKit
import Combine
import ConchKit
import SwiftUI

/// Window → Launch Time: how long a new terminal or agent takes to be
/// ready (ConchKit/LaunchTime.swift says how). Each launch starts a pane
/// of its own on this computer, shows it in a Ghostty terminal through
/// conch attach -raw as every pane here is shown, waits for its screen to
/// settle and closes it. It types into nothing.

@MainActor
final class LaunchTimeWindow {
    private var window: NSWindow?
    private let probe: LaunchProbe
    private let store: Store
    private var look: AnyCancellable?

    init(store: Store) {
        self.store = store
        probe = LaunchProbe(store: store)
    }

    func show() {
        if window == nil {
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 860, height: 680),
                             styleMask: [.titled, .closable, .resizable, .miniaturizable], backing: .buffered, defer: false)
            w.title = "Launch Time"
            w.isReleasedWhenClosed = false
            w.minSize = NSSize(width: 680, height: 520)
            w.contentView = NSHostingView(rootView: LaunchTimeView(probe: probe, look: store.look).noFocusRings())
            look = store.look.$theme.sink { [weak w] t in
                w?.appearance = NSAppearance(named: t.light ? .aqua : .darkAqua)
                w?.backgroundColor = Theme.ns(t.chrome)
            }
            let probe = probe
            NotificationCenter.default.addObserver(forName: NSWindow.willCloseNotification, object: w, queue: .main) { _ in
                MainActor.assumeIsolated { probe.stop() }
            }
            w.center()
            w.setFrameAutosaveName("conch.launchtime")
            window = w
        }
        if UserDefaults.standard.bool(forKey: "background") { window?.orderBack(nil) } else { window?.makeKeyAndOrderFront(nil) }
    }

    /// Measures what -launchKind and -launchFolder say (a terminal in the
    /// home folder otherwise), and writes the report to a file once done.
    func measure(reportTo path: String) {
        let d = UserDefaults.standard
        if let k = d.string(forKey: "launchKind"), !k.isEmpty, k != "terminal" { probe.agent = k }
        if let f = d.string(forKey: "launchFolder"), !f.isEmpty { probe.folder = f }
        if d.integer(forKey: "launchCount") > 0 { probe.count = d.integer(forKey: "launchCount") }
        probe.start { report in try? report.write(toFile: path, atomically: true, encoding: .utf8) }
    }
}

@MainActor
final class LaunchProbe: ObservableObject {
    enum Phase: Equatable {
        case idle
        case running(String)
        case finished
        case failed(String)
    }

    @Published var phase: Phase = .idle
    @Published var count = 5
    /// "" for a terminal, else the agent started.
    @Published var agent = ""
    @Published var folder = NSHomeDirectory()
    @Published private(set) var samples: [LaunchSample] = []
    /// The terminal of the launch being measured.
    @Published private(set) var terminal: NSView?

    private let store: Store
    private var task: Task<Void, Never>?
    /// How long a screen must stay the same to count as ready.
    private let quiet: Int64 = 700_000
    /// How long a launch is waited for, start-up and all.
    private let patience: Int64 = 60_000_000
    /// Between launches: time for a spare to start behind the last one,
    /// as there would be between somebody's own.
    private let between: UInt64 = 2_500_000_000

    init(store: Store) { self.store = store }

    var running: Bool { task != nil }

    var kindName: String { agent.isEmpty ? "Terminal" : agent }

    /// The agents installed on this computer, to choose from.
    var agents: [String] { (store.agents["local"] ?? []).filter(\.installed).map(\.name) }

    var report: String { launchReport(kind: kindName, folder: folder, samples: samples) }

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
        samples = []
        #if GHOSTTY
        guard GhosttyRuntime.shared.app != nil else {
            phase = .failed(GhosttyRuntime.shared.failure ?? "Ghostty did not start, and the measurement is of Ghostty's.")
            return
        }
        guard let binary = store.binary else {
            phase = .failed("conch is not installed where this app can find it.")
            return
        }
        phase = .running("Waiting for this computer's server…")
        var conn: Connection?
        for _ in 0..<200 where !Task.isCancelled {
            if let c = store.connection("local"), c.hello != nil { conn = c; break }
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        guard let c = conn else {
            phase = .failed("Not connected to this computer's server.")
            return
        }
        guard serverRaws(c.hello?.capabilities) else {
            phase = .failed("This computer's server does not stream a pane's own output (pane.raw.v1). Reload the server.")
            return
        }
        struct Create: Encodable {
            var agent: String?
            var cwd: String
            var cols: Int
            var rows: Int
        }
        let total = count
        for i in 0..<total {
            if Task.isCancelled { break }
            phase = .running("Launch \(i + 1) of \(total)…")
            var s = LaunchSample(requested: latencyNow())
            let pane: PaneInfo
            do {
                pane = try await c.call("pane.create", Create(agent: agent.isEmpty ? nil : agent, cwd: folder, cols: 100, rows: 30),
                                        as: PaneInfo.self)
            } catch {
                phase = .failed("The pane would not start: \(error)")
                return
            }
            s.replied = latencyNow()
            s.fromSpare = launchFromSpare(created: pane.created, requested: s.requested)
            var env = conchEnvironment()
            env[attachControlEnv] = nil // attach sizes the pane to its terminal, as from the command line
            let v = GhosttyPaneView(command: [binary, "attach", "-raw", pane.id].map(shellQuote).joined(separator: " "),
                                    environment: env, raw: true, fontSize: 0)
            terminal = v
            var settle = ScreenSettle(quiet: quiet)
            while latencyNow() - s.requested < patience, !Task.isCancelled {
                let now = latencyNow()
                let text = v.viewportText()
                if s.firstInk == nil, let t = text, !t.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { s.firstInk = now }
                if let at = settle.look(text, at: now) {
                    s.settled = at
                    break
                }
                try? await Task.sleep(nanoseconds: 5_000_000)
            }
            samples.append(s)
            v.free()
            terminal = nil
            try? await c.call("pane.close", PaneRefParams(id: pane.id))
            if i < total - 1 { try? await Task.sleep(nanoseconds: between) }
        }
        phase = Task.isCancelled ? .failed("Stopped after \(samples.count) launches.") : .finished
        #else
        phase = .failed("This build of Conch.app draws panes with SwiftTerm, not Ghostty; the measurement is of Ghostty's.")
        #endif
    }
}

/// The terminal being measured, in the window.
private struct LaunchTerminal: NSViewRepresentable {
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

struct LaunchTimeView: View {
    @ObservedObject var probe: LaunchProbe
    @ObservedObject var look: ShownTheme

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Starts a terminal or an agent the way the app does, a few times, and times each from asking to its screen settling: the server's answer, the first thing Ghostty draws, and ready. Most of it is the program's own start-up — your shell's configuration, the agent loading — which a warm spare takes away: turn on Keep a spare started in Settings, and launches after the first come from one. Each pane is closed once measured; nothing is typed into it.")
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                controls
                if let v = probe.terminal {
                    LaunchTerminal(view: v)
                        .frame(minWidth: 400, maxWidth: .infinity, minHeight: 220, maxHeight: 260)
                        .clipShape(RoundedRectangle(cornerRadius: 6))
                }
                if !probe.samples.isEmpty { results }
                if !probe.samples.isEmpty, !probe.running {
                    Button("Copy Report") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(probe.report, forType: .string)
                    }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private var controls: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 16) {
                Picker("Start", selection: $probe.agent) {
                    Text("Terminal").tag("")
                    ForEach(probe.agents, id: \.self) { Text($0).tag($0) }
                }
                .fixedSize()
                Stepper("Launches: \(probe.count)", value: $probe.count, in: 1...20)
                    .fixedSize()
            }
            .disabled(probe.running)
            HStack(spacing: 8) {
                Text("In").foregroundStyle(.secondary)
                Text(probe.folder).lineLimit(1).truncationMode(.middle)
                Button("Choose…") {
                    let p = NSOpenPanel()
                    p.canChooseDirectories = true
                    p.canChooseFiles = false
                    p.directoryURL = URL(fileURLWithPath: probe.folder)
                    if p.runModal() == .OK, let u = p.url { probe.folder = u.path }
                }
                .disabled(probe.running)
            }
            HStack(spacing: 16) {
                Button(probe.running ? "Stop" : "Measure") {
                    if probe.running { probe.stop() } else { probe.start() }
                }
                .keyboardShortcut(.defaultAction)
                Text(status).foregroundStyle(failed ? Theme.err : .secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private var failed: Bool {
        if case .failed = probe.phase { return true }
        return false
    }

    private var status: String {
        switch probe.phase {
        case .idle: return ""
        case .running(let s): return s
        case .finished: return "Done."
        case .failed(let why): return why
        }
    }

    private func ms(_ x: Double?) -> String { x.map { String(format: "%.0f", $0) } ?? "—" }

    private var results: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Milliseconds from asking").font(.headline)
            Grid(alignment: .trailing, horizontalSpacing: 18, verticalSpacing: 6) {
                GridRow {
                    Text("").gridColumnAlignment(.leading)
                    ForEach(["server", "first ink", "ready", "spare"], id: \.self) { Text($0).foregroundStyle(.secondary) }
                }
                ForEach(Array(probe.samples.enumerated()), id: \.offset) { i, s in
                    GridRow {
                        Text("Launch \(i + 1)")
                        Text(ms(s.createMs))
                        Text(ms(s.inkMs))
                        Text(ms(s.readyMs)).fontWeight(.semibold)
                        Text(s.fromSpare ? "yes" : "no").foregroundStyle(s.fromSpare ? Theme.ok : .secondary)
                    }
                }
            }
            .font(.system(.body, design: .monospaced))
            let lost = probe.samples.filter { $0.settled == nil }.count
            if lost > 0 { Text("\(lost) never settled within a minute.").foregroundStyle(Theme.warn) }
        }
    }
}
