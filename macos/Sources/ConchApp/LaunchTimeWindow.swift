import AppKit
import Charts
import Combine
import ConchKit
import SwiftUI
import UniformTypeIdentifiers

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
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 980, height: 820),
                             styleMask: [.titled, .closable, .resizable, .miniaturizable], backing: .buffered, defer: false)
            w.title = "Launch Time"
            w.isReleasedWhenClosed = false
            w.minSize = NSSize(width: 760, height: 560)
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
        probe.checkSpare()
    }

    #if DEBUG
    /// The window as a measurement of these launches leaves it (ChatDrive).
    func showForDrive(_ samples: [LaunchSample]) { probe.showForDrive(samples) }
    func showHistoryForDrive() { probe.showingHistory = true }
    func keepSpareForDrive() { probe.keepSpare() }
    #endif

    /// Measures what -launchKind and -launchFolder say (a terminal in the
    /// home folder otherwise), and writes the report to a file once done.
    func measure(reportTo path: String) {
        let d = UserDefaults.standard
        if let k = d.string(forKey: "launchKind"), !k.isEmpty, k != "terminal" { probe.agent = k }
        if let f = d.string(forKey: "launchFolder"), !f.isEmpty { probe.folder = f }
        if d.integer(forKey: "launchCount") > 0 { probe.count = d.integer(forKey: "launchCount") }
        probe.compare = d.bool(forKey: "launchCompare")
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
    @Published var agent = "" { didSet { if agent != oldValue { checkSpare() } } }
    @Published var folder = NSHomeDirectory()
    /// Measure each launch twice over: without a spare, then with one.
    @Published var compare = false
    /// Earlier Runs, open over the window.
    @Published var showingHistory = false
    @Published private(set) var samples: [LaunchSample] = []
    /// The terminal of the launch being measured.
    @Published private(set) var terminal: NSView?
    /// The launch being measured, as far as it has got.
    @Published private(set) var current: LaunchSample?
    /// How many launches this measurement makes, and when it began.
    @Published private(set) var planned = 0
    @Published private(set) var began: Date?
    /// Whether config.toml keeps a spare of the chosen kind; nil until read.
    @Published private(set) var spareKept: Bool?
    @Published private(set) var spareNote = ""
    @Published private(set) var history: [LaunchRun] = []

    private let store: Store
    private var task: Task<Void, Never>?
    /// How long a screen must stay the same to count as ready.
    private let quiet: Int64 = 700_000
    /// How long a launch is waited for, start-up and all.
    private let patience: Int64 = 60_000_000
    /// Between launches: time for a spare to start behind the last one,
    /// as there would be between somebody's own.
    private let between: UInt64 = 2_500_000_000

    init(store: Store) {
        self.store = store
        history = launchHistory(FileManager.default.contents(atPath: historyFile))
    }

    var running: Bool { task != nil }

    var kindName: String { agent.isEmpty ? "Terminal" : agent }

    /// The agents installed on this computer, to choose from.
    var agents: [String] { (store.agents["local"] ?? []).filter(\.installed).map(\.name) }

    var report: String { launchReport(kind: kindName, folder: folder, samples: samples) }

    private var historyFile: String { (store.conchDir as NSString).appendingPathComponent("launch-history.json") }

    func start(then done: ((String) -> Void)? = nil) {
        guard task == nil else { return }
        task = Task { [weak self] in
            guard let self else { return }
            await self.measure()
            self.task = nil
            self.current = nil
            done?(self.phase == .finished ? self.report : "failed: \(self.failure ?? "stopped")")
        }
    }

    func stop() { task?.cancel() }

    #if DEBUG
    func showForDrive(_ s: [LaunchSample]) {
        samples = s
        phase = .finished
    }
    #endif

    private var failure: String? {
        if case .failed(let why) = phase { return why }
        return nil
    }

    // MARK: the spare setting

    /// The settings page's /api/config, as Settings reads and saves it.
    private func configRequest(_ method: String, body: Data? = nil) async -> URLRequest? {
        guard let u = await store.settingsPage(), let t = settingsToken(u),
              var c = URLComponents(url: u, resolvingAgainstBaseURL: false) else { return nil }
        c.fragment = nil
        c.path = "/api/config"
        guard let url = c.url else { return nil }
        var r = URLRequest(url: url)
        r.httpMethod = method
        r.setValue(t, forHTTPHeaderField: "X-Conch-Token")
        if let body {
            r.httpBody = body
            r.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        return r
    }

    private func readConfig() async -> SettingsPayload? {
        guard let r = await configRequest("GET"), let (data, _) = try? await URLSession.shared.data(for: r) else { return nil }
        return try? JSONDecoder().decode(SettingsPayload.self, from: data)
    }

    /// Reads whether a spare of the chosen kind is kept.
    func checkSpare() {
        let kind = agent
        Task {
            guard let p = await readConfig() else { return }
            if kind == agent { spareKept = launchSpareKept(p.config, agent: kind) }
        }
    }

    /// Keep a Spare: the one setting for this kind, and nothing else.
    func keepSpare() {
        let kind = agent
        spareNote = ""
        Task {
            struct Save: Encodable {
                var version: String
                var config: [String: JSONValue]
            }
            // Read, change, write; a file changed in between is read again once.
            for _ in 0..<2 {
                guard let p = await readConfig() else { break }
                let body = try? JSONEncoder().encode(Save(version: p.version, config: launchKeepingSpare(p.config, agent: kind)))
                guard let r = await configRequest("PUT", body: body),
                      let (_, resp) = try? await URLSession.shared.data(for: r) else { break }
                let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
                if code == 409 { continue }
                if code == 200 {
                    if kind == agent { spareKept = true }
                    spareNote = "Kept from the next launch on: the first starts it."
                    return
                }
                break
            }
            spareNote = "config.toml could not be changed — Settings can."
        }
    }

    /// Settings, at the section that holds this kind's spare.
    func openSettings() { store.openSettings(agent.isEmpty ? "shell" : "agents") }

    // MARK: history

    func clearHistory() {
        history = []
        try? FileManager.default.removeItem(atPath: historyFile)
    }

    private func keep(_ run: LaunchRun) {
        history = launchHistory(history, adding: run)
        if let d = launchHistoryData(history) { FileManager.default.createFile(atPath: historyFile, contents: d) }
    }

    // MARK: measuring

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
            var env: [String]?
        }
        // Read now, not when the window opened: the setting is what this
        // run is measured under, and kept with it.
        if let p = await readConfig() { spareKept = launchSpareKept(p.config, agent: agent) }
        // Comparing: the same launches without a spare first, then as
        // asked for, when a spare is taken; the first of those starts it.
        let comparing = compare && spareKept == true
        let plan = (comparing ? [true] : []) + [false]
        let total = count * plan.count
        planned = total
        began = Date()
        let kept = spareKept ?? false
        let startedAt = Date()
        var n = 0
        launches: for skip in plan {
            for _ in 0..<count {
                if Task.isCancelled { break launches }
                n += 1
                phase = .running(skip ? "Launch \(n) of \(total), without a spare…" : "Launch \(n) of \(total)…")
                var s = LaunchSample(requested: latencyNow(), spareSkipped: skip)
                current = s
                let pane: PaneInfo
                do {
                    pane = try await c.call("pane.create", Create(agent: agent.isEmpty ? nil : agent, cwd: folder, cols: 100, rows: 30,
                                                                  env: skip ? launchColdEnv : nil),
                                            as: PaneInfo.self)
                } catch {
                    phase = .failed("The pane would not start: \(error)")
                    return
                }
                s.replied = latencyNow()
                s.fromSpare = launchFromSpare(created: pane.created, requested: s.requested)
                current = s
                var env = conchEnvironment()
                env[attachControlEnv] = nil // attach sizes the pane to its terminal, as from the command line
                let v = GhosttyPaneView(command: [binary, "attach", "-raw", pane.id].map(shellQuote).joined(separator: " "),
                                        environment: env, raw: true, fontSize: 0)
                terminal = v
                var settle = ScreenSettle(quiet: quiet)
                while latencyNow() - s.requested < patience, !Task.isCancelled {
                    let now = latencyNow()
                    let text = v.viewportText()
                    if s.firstInk == nil, let t = text, !t.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        s.firstInk = now
                        current = s
                    }
                    if let at = settle.look(text, at: now) {
                        s.settled = at
                        break
                    }
                    try? await Task.sleep(nanoseconds: 5_000_000)
                }
                samples.append(s)
                current = nil
                v.free()
                terminal = nil
                try? await c.call("pane.close", PaneRefParams(id: pane.id))
                if n < total { try? await Task.sleep(nanoseconds: between) }
            }
        }
        if Task.isCancelled {
            phase = .failed("Stopped after \(samples.count) launches.")
            return
        }
        phase = .finished
        keep(LaunchRun(started: startedAt, kind: kindName, folder: folder, build: c.hello?.build, spareKept: kept, samples: samples))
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

/// The steps' colours, the same in every chart and legend here.
@MainActor
enum LaunchColor {
    static var server: Color { Theme.color(RGB("#6B8AFD")) }
    static var ink: Color { Theme.color(RGB("#B48CF2")) }
    static var ready: Color { Theme.color(RGB("#F2A65A")) }
    static var spare: Color { Theme.color(RGB("#4CC38A")) }
}

nonisolated func launchMs(_ x: Double?) -> String { x.map { String(format: "%.0f ms", $0) } ?? "—" }

struct LaunchTimeView: View {
    @ObservedObject var probe: LaunchProbe
    @ObservedObject var look: ShownTheme
    @State private var hovered: Int?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Starts a terminal or an agent the way the app does, a few times, and times each from asking to its screen settling. Each pane is closed once measured; nothing is typed into it.")
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                controls
                if probe.spareKept == false { spareOff }
                if probe.spareKept == true, !probe.spareNote.isEmpty { Text(probe.spareNote).foregroundStyle(Theme.ok) }
                if probe.running { runningView }
                if case .failed(let why) = probe.phase { Text(why).foregroundStyle(Theme.err) }
                if !probe.samples.isEmpty, !probe.running { results }
                if probe.samples.isEmpty, !probe.running, probe.phase == .idle { empty }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .sheet(isPresented: $probe.showingHistory) { LaunchHistoryView(probe: probe, look: look, done: { probe.showingHistory = false }) }
    }

    // MARK: controls

    private var controls: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 18) {
                Picker("Start", selection: $probe.agent) {
                    Text("Terminal").tag("")
                    ForEach(probe.agents, id: \.self) { Text($0).tag($0) }
                }
                .fixedSize()
                Stepper("Launches: \(probe.count)", value: $probe.count, in: 1...20)
                    .fixedSize()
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
                }
            }
            .disabled(probe.running)
            HStack(spacing: 14) {
                Toggle("Compare with and without a spare", isOn: $probe.compare)
                    .disabled(probe.running || probe.spareKept != true)
                    .help(probe.spareKept == true
                          ? "Each launch is measured twice over: first asked for so that no spare is taken, then as usual. Your settings are not changed."
                          : "Needs a spare kept for this kind.")
                Spacer()
                Button("Earlier Runs (\(probe.history.count))") { probe.showingHistory = true }
                    .disabled(probe.history.isEmpty)
                Button(probe.running ? "Stop" : (probe.samples.isEmpty ? "Measure" : "Measure Again")) {
                    if probe.running { probe.stop() } else { probe.start() }
                }
                .keyboardShortcut(.defaultAction)
            }
        }
        .padding(14)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
    }

    private var spareOff: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: "bolt.slash").foregroundStyle(Theme.warn).font(.system(size: 18))
            VStack(alignment: .leading, spacing: 6) {
                Text("No \(probe.kindName) spare is kept").font(.headline)
                Text("Most of a launch is the program's own start-up. With a spare kept, conch starts the next one ahead of time in the folder you last used, and it is on screen at once.")
                    .foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                HStack(spacing: 10) {
                    Button("Keep a \(probe.kindName) Spare") { probe.keepSpare() }
                    Button(probe.agent.isEmpty ? "Open Settings › Terminals" : "Open Settings › Agents") { probe.openSettings() }
                        .buttonStyle(.link)
                    if !probe.spareNote.isEmpty { Text(probe.spareNote).foregroundStyle(.secondary) }
                }
                .disabled(probe.running)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.warn.opacity(0.10)))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.warn.opacity(0.35)))
    }

    private var empty: some View {
        VStack(spacing: 6) {
            Image(systemName: "stopwatch").font(.system(size: 26)).foregroundStyle(.secondary)
            Text("Measure to see how long each launch takes, step by step.").foregroundStyle(.secondary)
        }
        .frame(maxWidth: .infinity, minHeight: 160)
    }

    // MARK: while it measures

    private var runningView: some View {
        let done = probe.samples.count
        let total = max(probe.planned, 1)
        let left = probe.began.flatMap { launchTimeLeft(done: done, total: total, elapsed: Date().timeIntervalSince($0)) }
        return VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 12) {
                ProgressView(value: Double(done), total: Double(total)).frame(maxWidth: .infinity)
                Text(left.map { "about \(Int($0.rounded(.up))) s left" } ?? "").foregroundStyle(.secondary).monospacedDigit()
            }
            if case .running(let s) = probe.phase { Text(s).foregroundStyle(.secondary) }
            HStack(alignment: .top, spacing: 16) {
                Group {
                    if let v = probe.terminal {
                        LaunchTerminal(view: v)
                    } else {
                        Color.black.opacity(0.25).overlay(Text("between launches").foregroundStyle(.secondary))
                    }
                }
                .frame(minWidth: 360, maxWidth: .infinity, minHeight: 220, maxHeight: 240)
                .clipShape(RoundedRectangle(cornerRadius: 6))
                VStack(alignment: .leading, spacing: 8) {
                    Text("This launch").font(.headline)
                    let c = probe.current
                    step("Server", c?.createMs, LaunchColor.server)
                    step("First ink", c?.inkMs, LaunchColor.ink)
                    step("Ready", c?.readyMs, c?.fromSpare == true ? LaunchColor.spare : LaunchColor.ready)
                    if let c, c.replied != nil {
                        Text(c.fromSpare ? "from a spare" : (c.spareSkipped ? "without a spare, on purpose" : "started when asked"))
                            .foregroundStyle(c.fromSpare ? Theme.ok : .secondary)
                    }
                }
                .frame(width: 210, alignment: .leading)
            }
            if !probe.samples.isEmpty {
                Text("So far").font(.headline)
                waterfall
            }
        }
    }

    private func step(_ name: String, _ ms: Double?, _ color: Color) -> some View {
        HStack {
            Circle().fill(color).frame(width: 8, height: 8)
            Text(name)
            Spacer()
            Text(ms.map { String(format: "%.0f ms", $0) } ?? "…").monospacedDigit().foregroundStyle(ms == nil ? .secondary : .primary)
        }
    }

    // MARK: results

    private var results: some View {
        let sum = LaunchSummary(probe.samples)
        return VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .top, spacing: 12) {
                tile("From a spare", launchMs(sum.spare), sum.spare == nil ? "no launch came from one" : "ready, median", LaunchColor.spare)
                tile("Without a spare", launchMs(sum.asked), sum.asked == nil ? "every launch came from one" : "ready, median", LaunchColor.ready)
                tile("A spare saves", sum.saves.map { String(format: "%.0f ms", $0) } ?? "—",
                     sum.sooner.map { String(format: "%.1f× sooner", $0) } ?? "needs launches of both kinds", Theme.text)
                partsTile(sum)
            }
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("Each launch").font(.headline)
                    Spacer()
                    legend("Server", LaunchColor.server)
                    legend("First ink", LaunchColor.ink)
                    legend("Ready", LaunchColor.ready)
                    legend("From a spare", LaunchColor.spare)
                }
                waterfall
                Text(hoverNote ?? "Point at a launch for its figures.")
                    .foregroundStyle(.secondary).font(.callout).monospacedDigit()
            }
            .padding(14)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
            let lost = probe.samples.filter { $0.settled == nil }.count
            if lost > 0 { Text("\(lost) never settled within a minute.").foregroundStyle(Theme.warn) }
            HStack(spacing: 10) {
                Button("Copy Report") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(probe.report, forType: .string)
                }
                Button("Save as CSV…") { saveCSV() }
                Spacer()
                if let kept = probe.spareKept {
                    Text(kept ? "A \(probe.kindName) spare is kept." : "No \(probe.kindName) spare is kept.")
                        .foregroundStyle(.secondary)
                }
            }
        }
    }

    private func tile(_ title: String, _ value: String, _ note: String, _ color: Color) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).foregroundStyle(.secondary)
            Text(value).font(.system(size: 26, weight: .semibold)).monospacedDigit().foregroundStyle(color)
            Text(note).foregroundStyle(.secondary).font(.callout).lineLimit(2)
        }
        .padding(12)
        .frame(maxWidth: .infinity, minHeight: 96, alignment: .topLeading)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
    }

    private func partsTile(_ sum: LaunchSummary) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Where the time goes").foregroundStyle(.secondary)
            if let p = sum.parts {
                GeometryReader { g in
                    HStack(spacing: 1) {
                        LaunchColor.server.frame(width: g.size.width * p.server)
                        LaunchColor.ink.frame(width: g.size.width * p.ink)
                        LaunchColor.ready.frame(width: g.size.width * p.startup)
                    }
                    .clipShape(RoundedRectangle(cornerRadius: 3))
                }
                .frame(height: 12)
                VStack(alignment: .leading, spacing: 2) {
                    share("server", p.server, LaunchColor.server)
                    share("to first ink", p.ink, LaunchColor.ink)
                    share("program's start-up", p.startup, LaunchColor.ready)
                }
            } else {
                Text("needs a launch without a spare").foregroundStyle(.secondary).font(.callout)
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, minHeight: 96, alignment: .topLeading)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
    }

    private func share(_ name: String, _ x: Double, _ color: Color) -> some View {
        HStack(spacing: 5) {
            Circle().fill(color).frame(width: 6, height: 6)
            Text("\(Int((x * 100).rounded()))% \(name)").font(.caption).foregroundStyle(.secondary)
        }
    }

    private func legend(_ name: String, _ color: Color) -> some View {
        HStack(spacing: 5) {
            RoundedRectangle(cornerRadius: 2).fill(color).frame(width: 10, height: 10)
            Text(name).font(.caption).foregroundStyle(.secondary)
        }
    }

    private var hoverNote: String? {
        guard let i = hovered, probe.samples.indices.contains(i) else { return nil }
        let s = probe.samples[i]
        var parts = ["Launch \(i + 1)", "server \(launchMs(s.createMs))"]
        if let ink = s.inkMs { parts.append("first ink \(launchMs(ink)) (+\(launchMs(ink - (s.createMs ?? 0))))") }
        if let r = s.readyMs { parts.append("ready \(launchMs(r)) (+\(launchMs(r - (s.inkMs ?? 0))))") } else { parts.append("never settled") }
        parts.append(s.fromSpare ? "from a spare" : (s.spareSkipped ? "without a spare, on purpose" : "started when asked"))
        return parts.joined(separator: " · ")
    }

    /// A bar a launch, each step its own colour, all on one scale.
    private var waterfall: some View {
        let samples = probe.samples
        let scale = max(samples.compactMap { $0.readyMs ?? $0.inkMs ?? $0.createMs }.max() ?? 1, 1)
        let grouped = samples.contains(where: \.spareSkipped)
        return VStack(alignment: .leading, spacing: 5) {
            ForEach(Array(samples.enumerated()), id: \.offset) { i, s in
                if grouped, i == 0 || samples[i - 1].spareSkipped != s.spareSkipped {
                    Text(s.spareSkipped ? "Without a spare" : "With a spare")
                        .font(.caption.weight(.semibold)).foregroundStyle(.secondary).padding(.top, i == 0 ? 0 : 6)
                }
                bar(i, s, scale: scale)
            }
        }
    }

    private func bar(_ i: Int, _ s: LaunchSample, scale: Double) -> some View {
        let server = s.createMs ?? 0
        let ink = max((s.inkMs ?? server) - server, 0)
        let ready = max((s.readyMs ?? s.inkMs ?? server) - (s.inkMs ?? server), 0)
        return HStack(spacing: 10) {
            Text("Launch \(i + 1)").frame(width: 70, alignment: .leading).monospacedDigit()
            Text(s.fromSpare ? "spare" : "cold")
                .font(.caption2.weight(.semibold))
                .foregroundStyle(s.fromSpare ? LaunchColor.spare : .secondary)
                .padding(.horizontal, 5).padding(.vertical, 1)
                .background(Capsule().stroke(s.fromSpare ? LaunchColor.spare.opacity(0.6) : Theme.line))
                .frame(width: 44)
            GeometryReader { g in
                let w = g.size.width / scale
                HStack(spacing: 0) {
                    LaunchColor.server.frame(width: max(server * w, server > 0 ? 1 : 0))
                    LaunchColor.ink.frame(width: ink * w)
                    (s.fromSpare ? LaunchColor.spare : LaunchColor.ready).frame(width: ready * w)
                    if s.settled == nil {
                        Rectangle().stroke(style: StrokeStyle(lineWidth: 1, dash: [3])).foregroundStyle(Theme.warn)
                            .frame(width: max(g.size.width - (server + ink + ready) * w, 0))
                    }
                }
                .frame(height: 14)
                .clipShape(RoundedRectangle(cornerRadius: 3))
                .frame(maxHeight: .infinity)
            }
            .frame(height: 18)
            Text(s.readyMs.map { String(format: "%.0f ms", $0) } ?? "never settled")
                .monospacedDigit().frame(width: 96, alignment: .trailing)
                .foregroundStyle(s.settled == nil ? Theme.warn : .primary)
        }
        .padding(.vertical, 1)
        .background(RoundedRectangle(cornerRadius: 4).fill(hovered == i ? Theme.line.opacity(0.5) : .clear))
        .contentShape(Rectangle())
        .onHover { inside in
            if inside { hovered = i } else if hovered == i { hovered = nil }
        }
    }

    private func saveCSV() {
        let p = NSSavePanel()
        p.nameFieldStringValue = "launch-time-\(probe.kindName.lowercased()).csv"
        p.allowedContentTypes = [.commaSeparatedText]
        if p.runModal() == .OK, let u = p.url {
            try? launchCSV(probe.samples).write(to: u, atomically: true, encoding: .utf8)
        }
    }
}

/// Earlier Runs: each measurement kept, its median on a chart, and two
/// chosen side by side.
struct LaunchHistoryView: View {
    @ObservedObject var probe: LaunchProbe
    /// Watched so the sheet takes a new theme's colours too.
    @ObservedObject var look: ShownTheme
    let done: () -> Void
    @State private var chosen = Set<LaunchRun.ID>()
    @State private var clearing = false

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("Earlier Runs").font(.title3.weight(.semibold))
                Spacer()
                Text("median ready time of each measurement").foregroundStyle(.secondary)
            }
            Chart {
                ForEach(probe.history) { r in
                    if let y = r.askedP50 {
                        LineMark(x: .value("Run", r.started), y: .value("ms", y), series: .value("Kind", "without"))
                            .foregroundStyle(LaunchColor.ready.opacity(0.6))
                        PointMark(x: .value("Run", r.started), y: .value("ms", y))
                            .foregroundStyle(LaunchColor.ready).symbolSize(chosen.contains(r.id) ? 130 : 50)
                    }
                    if let y = r.spareP50 {
                        LineMark(x: .value("Run", r.started), y: .value("ms", y), series: .value("Kind", "spare"))
                            .foregroundStyle(LaunchColor.spare.opacity(0.6))
                        PointMark(x: .value("Run", r.started), y: .value("ms", y))
                            .foregroundStyle(LaunchColor.spare).symbolSize(chosen.contains(r.id) ? 130 : 50)
                    }
                }
            }
            .chartYAxisLabel("ms")
            .frame(height: 180)
            HStack(spacing: 14) {
                HStack(spacing: 5) { Circle().fill(LaunchColor.spare).frame(width: 8, height: 8); Text("from a spare").font(.caption) }
                HStack(spacing: 5) { Circle().fill(LaunchColor.ready).frame(width: 8, height: 8); Text("without a spare").font(.caption) }
            }
            .foregroundStyle(.secondary)
            Table(probe.history.reversed(), selection: $chosen) {
                TableColumn("Started") { r in Text(r.started.formatted(date: .abbreviated, time: .shortened)) }
                    .width(min: 130, ideal: 150)
                TableColumn("Start") { r in Text(r.kind) }.width(min: 60, ideal: 80)
                TableColumn("In") { r in Text((r.folder as NSString).abbreviatingWithTildeInPath).lineLimit(1).truncationMode(.middle) }
                    .width(min: 60, ideal: 120)
                TableColumn("Spare") { r in Text(r.spareKept ? "kept" : "off").foregroundStyle(r.spareKept ? Theme.ok : .secondary) }
                    .width(44)
                TableColumn("First ink") { r in Text(launchMs(r.inkP50)).monospacedDigit() }.width(64)
                TableColumn("From a spare") { r in Text(launchMs(r.spareP50)).monospacedDigit().foregroundStyle(LaunchColor.spare) }.width(84)
                TableColumn("Without") { r in Text(launchMs(r.askedP50)).monospacedDigit().foregroundStyle(LaunchColor.ready) }.width(64)
                TableColumn("Max") { r in Text(launchMs(r.readyMax)).monospacedDigit() }.width(64)
                TableColumn("Build") { r in Text(r.build.map { String($0.prefix(8)) } ?? "—").monospaced().foregroundStyle(.secondary) }
                    .width(min: 60, ideal: 70)
            }
            .frame(minHeight: 180)
            Text(comparison).foregroundStyle(.secondary).monospacedDigit()
            HStack {
                Button("Clear History…") { clearing = true }
                    .disabled(probe.history.isEmpty)
                Spacer()
                Button("Done", action: done).keyboardShortcut(.defaultAction)
            }
        }
        .padding(20)
        .frame(minWidth: 900, minHeight: 560)
        .confirmationDialog("Clear every earlier run?", isPresented: $clearing) {
            Button("Clear History", role: .destructive) { probe.clearHistory(); chosen = [] }
        }
    }

    /// What choosing two runs says: how much sooner or later the newer is
    /// ready, from a spare and without one.
    private var comparison: String {
        let runs = probe.history.filter { chosen.contains($0.id) }
        guard runs.count == 2 else { return "Choose two runs (⌘-click) to compare them." }
        let (a, b) = (runs[0], runs[1]) // oldest first, as kept
        let d = launchDifference(a, b)
        func say(_ x: Double?, _ what: String) -> String? {
            guard let x else { return nil }
            if abs(x) < 0.5 { return "\(what): the same" }
            return String(format: "%@: %.0f ms %@", what, abs(x), x < 0 ? "sooner" : "later")
        }
        let parts = [say(d.spare, "from a spare"), say(d.asked, "without a spare")].compactMap { $0 }
        guard !parts.isEmpty else { return "These two have no launches of the same kind to compare." }
        return "The run of \(b.started.formatted(date: .abbreviated, time: .shortened)), against the earlier one — " + parts.joined(separator: "; ") + "."
    }
}
