import AppKit
import WebKit
import Combine
import ConchKit
import Foundation
import UniformTypeIdentifiers

/// A machine the window shows: this computer, or one from machines.json
/// reached through `conch machine bridge`.
struct MachineLink: Identifiable, Equatable {
    var id: String
    var label: String
    /// "" when online; otherwise what it is doing or why it is not.
    var state = "connecting"
    /// Why it is offline, in the bridge's or the socket's own words.
    var why = ""
    /// A hosted sandbox: stopped is a state of its own, not a fault.
    var sandbox = false
    /// Its provider (daytona, boat, devin), for conch sandbox.
    var provider: String?
    /// A Conch Cloud machine: asleep is a state of its own, not a fault.
    var cloud = false
    var version = ""
    /// Capabilities this app's conch has that the server lacks: it is from
    /// an older build, and a reload (or an upgrade, elsewhere) brings them.
    var behind: [String] = []
    /// When it last answered, kept as it goes away: what Activity says of
    /// a machine that cannot be reached.
    var lastSeen: Date?

    var online: Bool { state.isEmpty }
}

/// A broadcast being written: where from, to whom, and what.
struct BroadcastDraft: Identifiable {
    let id = UUID()
    var scope: BroadcastScope
    var title: String
    var targets: [BroadcastTarget]
    var text = ""
}

/// The window's state: what each machine's server says (a Snapshot each),
/// how the tabs are laid out, and the terminal views — kept here so a view
/// moved between splits keeps its terminal and the program in it.
///
/// Panes, projects and branches are named "machine|id" throughout
/// (ConchKit.key): this computer's p3 is not busybox's p3.
@MainActor
final class Store: ObservableObject {
    @Published var machines: [MachineLink] = [MachineLink(id: "local", label: "local")]
    /// Every machine in machines.json, disabled ones too, as last read:
    /// what conch's commands look a name up in, for paneRef.
    @Published var catalog: [MachineEntry] = []
    /// Each machine's panes and projects. Not @Published: a working agent
    /// sends pane.updated as its title and tokens move, and each publish
    /// redrew the whole window — every tree row holds the store — so a
    /// click waited behind the redraws. The value is current at once; the
    /// views hear of it at most ten times a second (snapshotsChanged,
    /// Coalescer.paneRedraw).
    var snapshots: [String: Snapshot] = [:] {
        didSet {
            rosterMemo = nil
            reviewMemo = nil
            treeMemo = nil
            needsYouMemo = nil
            snapshotsChanged.mark()
        }
    }
    private lazy var snapshotsChanged = Coalescer(delay: Coalescer.paneRedraw) { [weak self] in self?.objectWillChange.send() }
    /// The agents each machine has installed, for starting one.
    @Published var agents: [String: [AgentAvailability]] = [:]
    /// Every agent each machine reports, installed or not, for Settings →
    /// Agents; nil for a machine not asked yet or that could not say.
    @Published var agentStatus: [String: [AgentAvailability]] = [:]
    /// The agents whose installer is running, key(machine, agent).
    @Published var installingAgents: Set<String> = []
    /// Each machine's agent accounts (account.list), for Settings →
    /// Agents; nil for a machine not asked yet or that could not say.
    @Published var agentAccounts: [String: AgentAccountList] = [:]
    /// Each machine's usage by account, with its hours and days
    /// (usage.history.accounts.v1), for the usage panel and Settings.
    @Published var accountUsage: [String: UsageHistory] = [:]
    /// Moves the servers have scheduled (agent.moving), by pane key, until
    /// they happen or are called off.
    @Published var movingAgents: [String: AgentMoving] = [:]
    /// Each machine's agents' accounts ranked for a move (account.suggest),
    /// by "machine|agent".
    @Published var accountRanks: [String: [AccountRank]] = [:]
    /// When each "machine|agent"'s ranks were last asked for; not
    /// published, since nothing is drawn from it.
    var ranksAsked: [String: Date] = [:]
    /// The move asked for by hand, while its sheet is up.
    @Published var moveAsk: MoveAsk?
    /// The agent switch being decided, while its card is up; the switches
    /// servers hold for a turn to end (agent.switching), by pane key; the
    /// switch banners put away (switchBannerKey); and Choose… from the
    /// card, while its sheet is up (AgentSwitch+Store.swift).
    @Published var switchCard: SwitchAsk?
    @Published var switchingAgents: [String: AgentSwitching] = [:]
    @Published var bannerGone: Set<String> = []
    @Published var switchPick: SwitchPick?
    /// Another agent offered at a plan limit, while its card is up
    /// (AgentSwitchLimit+Store.swift).
    @Published var limitCard: LimitOffer?
    /// Move-back offers put off with Later, by pane key, for this session.
    @Published var backLater: Set<String> = []
    /// The task being written, while its sheet is up.
    @Published var taskDraft: TaskDraft?
    /// Counts the autopilot's notes from each machine, so a feed showing
    /// that machine's reads its list again when one arrives.
    @Published var autopilotTick: [String: Int] = [:]
    /// The machines whose TUI tabs this launch has taken in.
    private var viewAdopted: Set<String> = []
    /// Files the palette's search found, for the query they were found for.
    @Published private(set) var fileHits: [PaletteItem] = []
    private var fileQuery = ""
    private var fileSearch: Task<Void, Never>?
    @Published var layout = Layout() {
        // A tab came to the front — from ⌘K, a click in the review queue, a
        // port chip, ⌘1–9: the sidebar's cursor goes to its row rather than
        // staying on the row last clicked.
        didSet {
            if layout.focused != oldValue.focused, let f = layout.focused { treeCursor = treeRow(forTab: f) }
            // The chat off: no workbench tab shows it, however the tab came
            // (restored, another workspace's, opened again). Setting layout
            // here does not run didSet again.
            if !offersChat, layout.showsChat { layout.hideChat() }
            claimPanes(since: oldValue)
            // After this turn: a move takes a pane out and puts it back,
            // and a workspace's tabs are put away, all within one.
            if !browserViews.isEmpty { DispatchQueue.main.async { [weak self] in self?.endClosedBrowsers() } }
        }
    }
    @Published var workspaces: [Workspace] = [Workspace(name: "")]
    /// The workspace on screen. Each has tabs of its own, as in the TUI:
    /// switching puts this one's away and brings that one's back.
    @Published var workspace = 0 {
        didSet { swapTabs() }
    }
    /// Each workspace's tabs while another is on screen, by its id.
    var parkedTabs: [String: Layout] = [:]
    /// The workspace whose tabs `layout` holds.
    var tabsOwner = "first"
    /// The workspace the TUI was last on (ui.json's active_space): where
    /// the tabs it shows are put.
    private var tuiWorkspace = "first"
    @Published var questions: [String: Question] = [:]
    /// The Activity popover (⇧⌘., the toolbar's counts) is open.
    @Published var activityOpen = false
    @Published var sessions: [String: Int] = [:]
    /// Projects whose sessions are to be counted again (Sessions+Store).
    var sessionRecounts = SessionRecounts()
    var sessionRecountTask: Task<Void, Never>?
    /// The TUI's folds (ui.json), and the ones chosen here, which are kept
    /// apart: ui.json is the running TUI's to write.
    @Published var tuiFolds: [String: Bool] = [:]
    /// The CLI's folders (ui.json's, Folders.swift), by section.
    @Published var folders: [String: [Folder]] = [:]
    /// Whether each ssh host logs in with this computer's key, as far as
    /// the app has asked (checkKeys); and the hosts it has asked.
    @Published var keyLogin: [String: Bool] = [:]
    var keyAsked: Set<String> = []
    @Published var folds: [String: Bool] = (UserDefaults.standard.dictionary(forKey: "folds") as? [String: Bool]) ?? [:]
    /// Each machine's plans, as its own server heard them (agent.limits).
    @Published var plans = MachinePlans() { didSet { alertLimits() } }
    /// Plan limit alerts already raised (limitCrossings), kept with the
    /// app's preferences so a restart does not raise them again.
    private var limitSeen: [String: Int] = (UserDefaults.standard.dictionary(forKey: "conch.limitSeen") as? [String: Int]) ?? [:]
    @Published var status: String = "Connecting to conch…"
    @Published var paletteOpen = false
    /// Find in Chats (⌥⇧⌘F): every chat's journal searched (chat.search).
    @Published var chatSearchOpen = false
    /// Words it opens with (the test drive's; a search started elsewhere).
    @Published var chatSearchSeed = ""
    /// Help → Keyboard Shortcuts and Help → Check conch… on screen.
    @Published var helpOpen = false
    /// The welcome (WelcomeSheet): shown when the app opens until it has
    /// been seen, and from Help → Welcome to Conch.
    @Published var welcomeOpen = shouldShowWelcome(seen: UserDefaults.standard.integer(forKey: Store.welcomeKey))
    static let welcomeKey = "conch.welcomeSeen"

    /// The welcome has been seen: it is not shown again when the app opens.
    func welcomeSeen() {
        UserDefaults.standard.set(welcomeVersion, forKey: Store.welcomeKey)
    }
    /// The status bar's ✦ Ask, open (its button, or the prefix and :).
    @Published var askOpen = false
    @Published var doctorOpen = false
    /// The machine Settings → Skills & MCP servers shows: conch's skills
    /// and the library are both per machine.
    @Published var skillsMachine = "local"
    /// Add project…'s sheet, for the machine it adds to.
    @Published var addProjectTarget: AddProjectTarget?
    /// Add an ACP Agent's sheet, opened from an agent menu in the tree.
    @Published var acpSheet: ACPSheetTarget?
    /// Move to another machine…'s sheet, for the project it moves.
    @Published var moveProjectTarget: MoveProjectTarget?
    /// A broadcast being written (BroadcastSheet).
    @Published var broadcastDraft: BroadcastDraft?
    /// The focused pane's find bar, while it is open.
    @Published var find: PaneFind?
    /// Bumped to put the keyboard in the find bar's field.
    @Published var findFocus = 0
    /// Copy mode (⌘⇧C) on the focused pane, while it is on
    /// (CopyMode+Store.swift), and what its last copy said, for a moment.
    @Published var copyMode: CopyMode?
    @Published var copyToast: (pane: String, text: String)?
    var copyWatch: Timer?
    @Published var sidebarVisible = true
    /// What the status bar says for a moment (say), and the long jobs
    /// running (job), oldest first.
    @Published private(set) var flash: Flash?
    @Published private(set) var jobs: [(id: UUID, what: String)] = []
    /// A failure, said in the status bar as an error.
    var error: String? {
        get { flash?.tone == .err ? flash?.text : nil }
        set { if let e = newValue { say(e, .err) } else if flash?.tone == .err { flash = nil } }
    }

    /// Says something in the status bar until it has been there long
    /// enough, or something newer is said.
    func say(_ text: String, _ tone: Flash.Tone = .ok) {
        let f = Flash(text, tone)
        flash = f
        DispatchQueue.main.asyncAfter(deadline: .now() + f.lasts) { [weak self] in
            if self?.flash?.id == f.id { self?.flash = nil }
        }
    }

    func dismissFlash() { flash = nil }

    /// Runs a long job with the status bar saying so, then what came of
    /// it: done (said with done's text) or the error.
    func job(_ what: String, done: String? = nil, _ body: @escaping () async throws -> Void) {
        let id = UUID()
        jobs.append((id, what))
        Task {
            defer { jobs.removeAll { $0.id == id } }
            do {
                try await body()
                if let done { say(done) }
            } catch {
                say("\(what) failed: \(error)", .err)
            }
        }
    }
    /// A job that says how far it has got: shown while what is not nil.
    func progress(_ id: UUID, _ what: String?) {
        guard let what else { return jobs.removeAll { $0.id == id } }
        if let i = jobs.firstIndex(where: { $0.id == id }) {
            if jobs[i].what != what { jobs[i].what = what }
        } else {
            jobs.append((id, what))
        }
    }

    /// Runs body as a long job, the status bar saying what while it runs,
    /// for a caller that waits on it and says what came of it itself.
    func running<T>(_ what: String, _ body: () async throws -> T) async throws -> T {
        let id = UUID()
        jobs.append((id, what))
        defer { jobs.removeAll { $0.id == id } }
        return try await body()
    }
    /// The theme chosen in the app ("" follows conch's own [ui] theme),
    /// and the one in effect.
    @Published private(set) var themeChoice = UserDefaults.standard.string(forKey: "theme") ?? ""
    @Published private(set) var theme = ConchTheme.conch
    @Published private(set) var icons = IconMode.text
    /// How the chrome is drawn (View → Style), the app's own choice.
    @Published private(set) var style = AppStyle(setting: UserDefaults.standard.string(forKey: "style"))
    /// A theme shown while the pointer is on its card in Settings, and the
    /// theme on screen, apart from everything else the store publishes, for
    /// the Settings window to repaint by.
    private(set) var previewing: String?
    let look = ShownTheme()
    /// What the window is drawn in, as one value its views can depend on:
    /// the theme, the style and how agents are marked.
    /// What a view reading Theme or the window's face depends on, handed
    /// down so it redraws when any part changes — the text size included,
    /// or a label watching only this kept its old size.
    var themeLook: String { theme.id + "|" + style.rawValue + "|" + icons.rawValue + "|" + String(appLook.textScale) }

    /// Told when the theme changes, for what SwiftUI does not draw: the
    /// window's own background and appearance.
    var onTheme: ((ConchTheme) -> Void)?

    let binary: String?
    /// Conch.app's own updates (AppUpdater.swift): the app's, one for
    /// every window.
    var updater: AppUpdater { AppUpdater.shared }
    var conns: [String: Connection] = [:]
    private(set) var terminals: [String: PaneTerminal] = [:]
    /// The terminal views made so far, for the debug drive.
    var terminalsByKey: [String: PaneTerminal] { terminals }
    private(set) var changeViews: [String: ChangesModel] = [:]
    private(set) var sessionViews: [String: SessionsModel] = [:]
    private(set) var commitViews: [String: CommitsModel] = [:]
    private var asking: Set<String> = []
    /// Questions just answered from here, not shown again while the agent
    /// takes the answer (AnsweredQuestions).
    private(set) var answered = AnsweredQuestions()

    /// Which window this store is (Windows+Store.swift): "main" for the
    /// first, which also says what is said once for every window — a
    /// notification, the Dock's badge, a plan limit — and takes in the
    /// TUI's tabs at launch.
    let windowID: String
    let primary: Bool
    /// The project this window shows alone ("machine|id"), for a window
    /// opened from a project's row; nil shows a workspace.
    @Published var projectScope: String?
    /// A pull request of this window's that just merged, for the
    /// fireworks over its scene (Store+Scene.swift); nil once they end.
    @Published var celebration: Celebration?
    /// Scenes of your own ($CONCH_HOME/scenes), and what is wrong with
    /// the files that could not be used, read with config.toml.
    @Published var myScenes: [UserScene] = []
    @Published var sceneProblems: [String] = []
    /// Moves on when a scene of yours, or its picture, changes: the scene
    /// behind the window is drawn again.
    @Published var sceneVersion = 0
    private var shownScenes: [UserScene] = []
    private var scenePictures = ""
    /// Its window closed for good: nothing is reached again.
    var windowClosed = false
    /// The clicks and keys it watches, taken away with its window.
    var eventMonitors: [Any?] = []

    init(windowID: String = "main", workspace: String = "first", project: String? = nil, layout saved: Layout? = nil) {
        self.windowID = windowID
        primary = windowID == "main"
        projectScope = project
        tabsOwner = workspace
        binary = conchBinary()
        if let b = binary { AttachUsageCache.shared.warm(b) } // before the first pane opens, off the main thread
        if let saved { layout = saved }
        // The welcome is the app's, said in its first window only.
        if !primary { welcomeOpen = false }
        loadWorkspaces()
        if primary { updater.store = self }
        Theme.style = style
        if style.roster { sidebarVisible = false }
        watchChanges()
        // A new Conch.app starts white (firstLaunchTOML): written before
        // the first theme is read, so the window never shows dark first.
        // New is an app that has kept no preference yet — not merely one
        // that has not seen this welcome, which a Conch.app from before
        // the welcome hasn't either.
        if primary {
            let kept = UserDefaults.standard.persistentDomain(forName: Bundle.main.bundleIdentifier ?? "") ?? [:]
            let toml = (try? String(contentsOfFile: configFile, encoding: .utf8)) ?? ""
            let next = firstLaunchTOML(toml, newInstall: kept.isEmpty)
            if next != toml {
                try? FileManager.default.createDirectory(atPath: conchDir, withIntermediateDirectories: true)
                try? next.write(toFile: configFile, atomically: true, encoding: .utf8)
            }
        }
        loadTheme()
        watchClicks()
        watchConfig()
        watchQuestions()
        watchTreeKeys()
        watchBrowserKeys()
        watchCopyKeys()
        watchAppearance()
    }

    /// Whether macOS is in dark appearance. Read from the system's own
    /// setting, not NSApp's appearance, which the app sets to its theme.
    var systemDark: Bool {
        (CFPreferencesCopyAppValue("AppleInterfaceStyle" as CFString, kCFPreferencesAnyApplication) as? String) == "Dark"
    }

    /// macOS switching between light and dark (by hand, or by the time of
    /// day) switches the theme when config.toml sets a light one.
    private func watchAppearance() {
        DistributedNotificationCenter.default().addObserver(
            forName: Notification.Name("AppleInterfaceThemeChangedNotification"), object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.loadTheme()
                self?.onConfigChange?() // "Same as conch (…)" names the theme now in effect
            }
        }
    }

    /// config.toml as last read, by its modification time and size.
    private var configStamp = ""
    /// config.toml's stamp and the scenes folder's: a scene file added,
    /// edited or removed is read again as a change to the file is.
    private var settingsStamp: String {
        let dir = (conchDir as NSString).appendingPathComponent("scenes")
        let files = ((try? FileManager.default.contentsOfDirectory(atPath: dir)) ?? []).sorted()
        return ([fileStamp(configFile)] + files.map { $0 + "@" + fileStamp((dir as NSString).appendingPathComponent($0)) }).joined(separator: "|")
    }
    private var machinesStamp = ""
    private var machinesFile: String { (conchDir as NSString).appendingPathComponent("machines.json") }
    var configTimer: Timer?
    private var phonesStamp = ""
    private var phonesTick = 0
    private var phonesFile: String { (conchDir as NSString).appendingPathComponent("phone.json") }
    /// Conch Cloud (Settings → Conch Cloud, CloudSettings.swift): the
    /// account as conch last said it, nil until asked — and never asked
    /// while there is no sign-in — its machines, and a sign-in under way.
    @Published var cloud: CloudAccount?
    /// Whether Conch Cloud is offered (ConchKit's cloudEnabled: CONCH_CLOUD,
    /// else [cloud] enabled), read with the theme. Hidden in this release;
    /// a cloud machine already in machines.json keeps working either way.
    @Published var offersCloud = false
    /// Whether the workbench offers its chat (ConchKit's chatEnabled:
    /// CONCH_CHAT, else [app] chat), read with the theme. Off in 0.2.0: the
    /// agent's own terminal takes the chat's place.
    @Published var offersChat = false
    @Published var cloudMachines: [CloudMachine] = []
    @Published var cloudLogin: CloudLoginState = .idle
    @Published var cloudError = ""
    /// The sizes a new cloud machine can be (`conch cloud machine sizes`),
    /// read when a sheet first offers one.
    @Published var cloudSizes: [CloudSize] = []
    var cloudLoginRun: CloudLoginRun?
    var cloudAsking = false

    /// The paired phones, which are on now, and conch web's relay: for the
    /// phone icon and its list. nil until conch first answers.
    @Published var phones: PhonesInfo?
    /// The pair popover, open from the status bar or Settings → Phone.
    @Published var pairOpen = false
    /// The pairing the popover opens with, made before it opens.
    var pairInfo: PairInfo?

    /// conch web stopped and started again, on this app's conch: how a
    /// new build reaches the gateway phones talk to, as the server's
    /// reload does for the server. Phones reconnect by themselves.
    @Published var webRestarting = false
    func restartWeb() {
        guard let b = binary, !webRestarting else { return }
        webRestarting = true
        job("Restarting conch web", done: "conch web restarted") {
            defer { self.webRestarting = false; self.refreshPhones() }
            _ = try await runConch(b, ["web", "stop"])
            _ = try await runConch(b, ["web", "start"])
            // It says it runs once it listens; give it that moment.
            try? await Task.sleep(nanoseconds: 1_500_000_000)
        }
    }

    /// Makes a pairing code, then opens the pair popover with it. A
    /// popover is placed for the size it opens at; opened empty and
    /// filled a moment later, it grew down off the screen from a status
    /// bar at the bottom of it.
    func openPair() {
        guard let b = binary else { return }
        Task {
            if let out = try? await runConch(b, ["web", "pair", "-json", "-permission", "full"]) {
                pairInfo = try? conchDecoder().decode(PairInfo.self, from: out)
            }
            pairOpen = true
        }
    }
    private var phonesAsking = false

    /// Asks conch for the phones again. conch web writes phone.json as a
    /// phone comes and goes, so a change there is when to ask; and every
    /// half minute besides, since a conch web that stops writes nothing.
    func refreshPhones() {
        guard let b = binary, !phonesAsking else { return }
        phonesAsking = true
        Task {
            defer { phonesAsking = false }
            guard let out = try? await runConch(b, ["web", "devices", "-json"]),
                  let p = try? conchDecoder().decode(PhonesInfo.self, from: out) else { return }
            if p != phones { phones = p }
        }
    }

    /// Reads conch's settings again within a second of their changing — a
    /// theme chosen on the settings page, or in the TUI, shows here at
    /// once, not only when the window next comes forward.
    private func watchConfig() {
        configStamp = settingsStamp
        machinesStamp = fileStamp(machinesFile)
        configTimer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                // A machine added (conch machine add, the TUI's M) is
                // reached as soon as machines.json has it.
                let pnow = fileStamp(self.phonesFile)
                self.phonesTick += 1
                if pnow != self.phonesStamp || self.phonesTick >= 30 {
                    self.phonesStamp = pnow
                    self.phonesTick = 0
                    self.refreshPhones()
                }
                let mnow = fileStamp(self.machinesFile)
                if mnow != self.machinesStamp {
                    self.machinesStamp = mnow
                    self.connect()
                }
                let now = self.settingsStamp
                guard now != self.configStamp else { return }
                self.configStamp = now
                self.loadTheme()
                self.onConfigChange?()
            }
        }
    }

    /// Told when conch's settings change, for the theme menu's check mark.
    var onConfigChange: (() -> Void)?

    // MARK: what the window shows

    /// What this window shows: its project alone, for a project's window,
    /// else the workspace on screen. Read by everything that lists; what
    /// writes ui.json goes by homeWs, since a project's window is no
    /// workspace there.
    var ws: Workspace? {
        if let p = projectScope { return projectWorkspace(p, name: scopeName(p)) }
        return homeWs
    }

    /// The workspace on screen, as ui.json has it.
    var homeWs: Workspace? { workspaces.indices.contains(workspace) ? workspaces[workspace] : nil }

    /// What workspace i holds that runs, across every machine, for its tab.
    func workspaceSummary(_ i: Int) -> WorkspaceSummary {
        guard workspaces.indices.contains(i) else { return WorkspaceSummary() }
        let w = workspaces.count > 1 ? workspaces[i] : nil
        return machines.reduce(WorkspaceSummary()) { sum, m in sum + (snapshots[m.id] ?? Snapshot()).summary(in: w, machine: m.id) }
    }

    /// This computer's server answers: the window has something to show.
    var connected: Bool { machines.first?.online == true }
    var serverVersion: String { machines.first?.version ?? "" }

    func connection(_ machine: String) -> Connection? { conns[machine] }

    /// Asks a machine's server to read a project's git and its pull requests
    /// now rather than at its next turn — a minute, or five with no panes in
    /// the project — so a merge on GitHub shows when somebody opens, reopens
    /// or refreshes the graph or a git tab. Its answer comes back as project.updated, which
    /// reads an open graph or git tab again. Only on someone's asking: from
    /// load(), which every project.updated runs, it would ask again at every
    /// answer.
    func refreshProject(machine: String, project: String) {
        guard let c = conns[machine], !project.isEmpty else { return }
        struct Ref: Encodable { var id: String }
        Task { try? await c.call("project.refresh", Ref(id: project)) }
    }

    /// "api · local": where a pane is, for the end of the tab bar.
    func scope(of k: String) -> String {
        // A workbench's chat and terminal are the agent's.
        if let a = parseChatKey(k) ?? parseBenchShellKey(k) { return scope(of: a) }
        if parseBrowserKey(k) != nil { return "Browser · this Mac" } // a page is not any project's
        if let t = parseTaskKey(k) { return [t.group, label(t.machine)].joined(separator: " · ") }
        if let c = parseChangesKey(k) {
            return [snapshots[c.machine]?.project(c.project)?.name ?? "", label(c.machine)].filter { !$0.isEmpty }.joined(separator: " · ")
        }
        if let c = parseSessionsKey(k) ?? parseCommitsKey(k) ?? parseFilesKey(k) ?? parseSetupKey(k).map({ ($0.machine, $0.project) }) ?? parseMobileKey(k) ?? parseMailKey(k) {
            return [snapshots[c.machine]?.project(c.project)?.name ?? "", label(c.machine)].filter { !$0.isEmpty }.joined(separator: " · ")
        }
        let (m, _) = unkey(k)
        let project = pane(k)?.projectID.flatMap { snapshots[m]?.project($0)?.name }
        return [project ?? "CLI", label(m)].joined(separator: " · ")
    }

    /// Whether a pane's terminal has the keyboard, for the status bar's
    /// chip; set as the window's first responder changes.
    @Published var terminalHasKeyboard = false
    /// The TUI's prefix keys, from conch keys -json; armed after the prefix.
    @Published var prefixKeys = PrefixKeys()
    /// What the table was last read for: config.toml's text and whether
    /// prefix keys are on, so it is read again only when that changes.
    var keysStamp: String?
    /// The sidebar row the keyboard is on while no terminal has it.
    @Published var treeCursor: String?

    /// The machine of what is selected — the sidebar's row, else the tab
    /// in front — for the toolbar's chip.
    var selectedPlace: MachinePlace? {
        let row = treeCursor.flatMap { treeNav.row($0)?.machine }
        guard let m = selectedMachine(row: row, focusedTab: layout.focused),
              let link = machines.first(where: { $0.id == m }) else { return nil }
        return machinePlace(id: m, label: link.label, cloud: link.cloud, sandbox: link.sandbox, online: link.online)
    }

    /// The port of the checkout a pane is in (CONCH_PORT), if it has one.
    func port(of k: String) -> Int? {
        let (m, _) = unkey(k)
        guard let p = pane(k) else { return nil }
        return snapshots[m]?.port(of: p)
    }

    /// What a pane opened in a tab of its own will measure (fullTabSize),
    /// or, split beside the focused pane, half of that pane.
    func newPaneSize(split axis: SplitNode.Axis? = nil) -> (cols: Int, rows: Int)? {
        let measured: (String) -> (cols: Int, rows: Int)? = { k in
            guard let p = self.pane(k), let c = p.cols, let r = p.rows else { return nil }
            return (c, r)
        }
        return ConchKit.newPaneSize(full: fullTabSize(layout, size: measured),
                                    splitting: layout.focused.flatMap(measured), axis: axis)
    }

    func pane(_ k: String) -> PaneInfo? {
        let (m, id) = unkey(k)
        return snapshots[m]?.pane(id)
    }

    func label(_ machine: String) -> String { machines.first { $0.id == machine }?.label ?? machine }

    /// The label conch's commands know the machine by: machines.json's,
    /// not the sidebar's ("x · daytona" for a sandbox).
    func refLabel(_ machine: String) -> String? { catalog.first { $0.id == machine }?.label ?? label(machine) }

    /// How conch's commands name the pane at key — p12 here, busybox:p12
    /// elsewhere — or nil when key is not a pane (a git tab, sessions).
    func paneRef(key k: String) -> String? {
        guard isPaneKey(k) else { return nil }
        let (m, id) = unkey(k)
        guard snapshots[m]?.pane(id) != nil else { return nil }
        return ConchKit.paneRef(machine: m, label: refLabel(m), pane: id, among: catalog)
    }

    func copyPaneRef(_ ref: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(ref, forType: .string)
        say("Copied \(ref): conch read \(ref), conch send \(ref) …")
    }

    func isOpen(_ node: TreeNode) -> Bool { ConchKit.isOpen(node, app: folds, tui: tuiFolds) }

    func toggle(_ node: TreeNode) {
        guard let f = node.fold else { return }
        folds[f] = !isOpen(node)
        UserDefaults.standard.set(folds, forKey: "folds")
    }

    /// Projects listing every branch, "… N more" clicked (by key).
    @Published var allBranches: Set<String> = []

    func toggleAllBranches(_ project: String) {
        if allBranches.contains(project) { allBranches.remove(project) } else { allBranches.insert(project) }
    }

    /// The machines the workspace on screen lists, as the TUI's
    /// showsMachine: every one while there is only one workspace.
    var shownMachines: [MachineLink] {
        if let p = projectScope { return machines.filter { $0.id == unkey(p).machine } }
        guard workspaces.count > 1 else { return machines }
        return machines.filter { workspaceShows(machine: $0.id, snapshot: snapshots[$0.id] ?? Snapshot(), in: ws, all: workspaces) }
    }

    /// The machines conch has that the workspace on screen does not list.
    var hiddenMachines: [MachineLink] {
        let shown = Set(shownMachines.map(\.id))
        return machines.filter { !shown.contains($0.id) }
    }

    /// Lists a machine in the workspace on screen; the first keeps it if
    /// it listed it (the TUI's joinMachine).
    func bringMachine(_ id: String) {
        let had = workspaceShows(machine: id, snapshot: snapshots[id] ?? Snapshot(), in: workspaces.first, all: workspaces)
        let w = homeWs?.id ?? "first"
        _ = editUI("show \(id) here") { try joiningMachine(id, workspace: w, keepInFirst: had, in: $0) }
    }

    /// A machine about to be added from the app, and the workspace it was
    /// asked for in: when machines.json gains one, it is listed there, as
    /// the TUI lists a machine it added in the workspace on screen.
    private var addingMachine: (workspace: String, known: Set<String>, at: Date)?

    func expectMachine() {
        guard workspaces.count > 1 else { return }
        addingMachine = (homeWs?.id ?? "first", Set(catalog.map(\.id)), Date())
    }

    /// The sidebar: a tree per machine, this computer first.
    /// Built once per change of the store, as the roster is: the sidebar,
    /// its keyboard navigation, the toolbar's place and each click's focus
    /// all read it, and building it walks every project, pane and branch.
    var tree: [TreeNode] {
        if let t = treeMemo { return t }
        let t = shownMachines.map { m in
            var node = (snapshots[m.id] ?? Snapshot()).tree(machine: m.id, label: m.label, in: ws, sessions: sessions, allBranches: allBranches,
                                                            savedHosts: savedHosts, folders: folders, teams: teams)
            if !m.online { node.badge = m.state }
            return node
        }
        treeMemo = t
        return t
    }
    private var treeMemo: [TreeNode]?

    /// Every agent waiting for you, across the machines, longest first:
    /// the sidebar's Needs you. Built once per change, as tree is.
    var needsYou: [(key: String, pane: PaneInfo, machine: String)] {
        if let n = needsYouMemo { return n }
        typealias Waiting = (key: String, pane: PaneInfo, machine: String)
        let all: [Waiting] = machines.flatMap { m -> [Waiting] in
            (snapshots[m.id] ?? Snapshot()).needsYou(in: ws, machine: m.id).map { (key(m.id, $0.id), $0, m.id) }
        }
        let n = all.sorted { ($0.pane.agent?.since ?? .distantPast) < ($1.pane.agent?.since ?? .distantPast) }
        needsYouMemo = n
        return n
    }
    private var needsYouMemo: [(key: String, pane: PaneInfo, machine: String)]?

    /// The project the Cel roster is narrowed to ("machine|id"), or every one.
    @Published var rosterProject: String?

    /// The Cel roster: every agent and terminal the workspace shows, on
    /// every machine, narrowed to rosterProject when one is picked.
    var rosterCards: [RosterCard] {
        // Once per change of the store, however many views read it: the
        // roster and the log both do, and every card redraws on any change.
        if let c = rosterMemo { return c }
        let cards = buildRoster()
        rosterMemo = cards
        return cards
    }

    /// The review queue rows dismissed in the TUI (ui.json).
    @Published private(set) var queueDismissed: [String: String] = [:]

    /// Puts a review row aside, as the TUI's x: in ui.json, so the TUI
    /// leaves it out too, until it changes.
    func dismiss(_ it: ReviewItem) {
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            let data = try dismissing(it, in: FileManager.default.contents(atPath: path))
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        } catch {
            say("Could not dismiss it: \(error)", .err)
            return
        }
        loadWorkspaces()
        say("Dismissed \([it.projectName, it.branch].filter { !$0.isEmpty }.joined(separator: " · ")); it comes back if it changes", .info)
    }

    /// A branch's failed CI run sent to its agent, or an agent started in
    /// its worktree with it — the TUI's f, as `conch branch fix-ci`.
    func fixCI(_ it: ReviewItem) { fixCI(machine: it.machine, project: it.project, branch: it.branch) }

    func fixCI(machine: String, project: String, branch: String) {
        guard let b = binary, let dir = snapshots[machine]?.project(project)?.path else { return }
        let agent = startable(on: machine).first?.name ?? "claude"
        job("Sending CI's failure on \(branch)", done: "Sent CI's failure on \(branch) to its agent") {
            _ = try await runConch(b, onMachine(machine, ["branch", "fix-ci", "-cwd", dir, "-branch", branch, "-agent", agent]))
        }
    }

    /// One deploy's failed build sent to the branch's agent, or an agent
    /// started on it, worded as a failed CI run is (`conch branch fix-ci
    /// -source S -deploy ID`).
    func fixDeploy(machine: String, project: String, branch: String, source: String, deploy: String) {
        guard let b = binary, let dir = snapshots[machine]?.project(project)?.path else { return }
        let agent = startable(on: machine).first?.name ?? "claude"
        job("Sending the failed build on \(branch)", done: "Sent the failed build on \(branch) to its agent") {
            _ = try await runConch(b, onMachine(machine, fixDeployArguments(dir: dir, branch: branch, agent: agent, source: source, deploy: deploy)))
        }
    }

    /// Runs a red branch's failed CI jobs again: GitHub Actions, or a CI
    /// integration that can (branch.ci_rerun, through the CLI).
    func rerunCI(machine: String, project: String, branch: String) {
        guard let b = binary, let dir = snapshots[machine]?.project(project)?.path else { return }
        job("Re-running the failed jobs on \(branch)", done: "Re-running the failed jobs on \(branch)") {
            _ = try await runConch(b, onMachine(machine, ["branch", "rerun-ci", "-cwd", dir, "-branch", branch]))
        }
    }

    /// What needs a decision in the workspace on screen, across every
    /// machine reached: the TUI's review queue, as its "N to review" counts
    /// it. Built once per change — a switch of workspace is one.
    var reviewItems: [ReviewItem] {
        if let r = reviewMemo { return r }
        let online = machines.filter { $0.state.isEmpty }.map { (id: $0.id, snapshot: snapshots[$0.id] ?? Snapshot()) }
        let r = reviewQueue(online, in: ws, dismissed: queueDismissed)
        reviewMemo = r
        return r
    }
    private var reviewMemo: [ReviewItem]?

    /// The roster as last built; let go whenever the store is about to
    /// change (watchChanges), so the next read builds it afresh.
    private var rosterMemo: [RosterCard]?
    private var memoWatch: AnyCancellable?

    private func watchChanges() {
        memoWatch = objectWillChange.sink { [weak self] _ in
            self?.rosterMemo = nil
            self?.reviewMemo = nil
            self?.treeMemo = nil
            self?.needsYouMemo = nil
        }
    }

    private func buildRoster() -> [RosterCard] {
        let only = rosterFilter
        return roster(machines.flatMap { m -> [RosterCard] in
            let snap = snapshots[m.id] ?? Snapshot()
            return snap.shown(in: ws, machine: m.id)
                .filter { p in only == nil || p.projectID.map { key(m.id, $0) } == only }
                .map { p in
                    let place = [snap.place(of: p), m.id == "local" ? "" : label(m.id)].filter { !$0.isEmpty }.joined(separator: " · ")
                    return RosterCard(key: key(m.id, p.id), pane: p, place: place)
                }
        })
    }

    /// The projects the Cel rail offers: those with a pane the workspace
    /// shows, on every machine, each with its machine's name when there
    /// are several.
    var railProjects: [(key: String, name: String, machine: String)] {
        let many = machines.count > 1
        return machines.flatMap { m -> [(key: String, name: String, machine: String)] in
            let snap = snapshots[m.id] ?? Snapshot()
            let used = Set(snap.shown(in: ws, machine: m.id).compactMap(\.projectID))
            return snap.projects.filter { used.contains($0.id) }.map { (key(m.id, $0.id), $0.name, many ? m.label : "") }
        }
    }

    /// The project the roster is narrowed to, while it is still on the
    /// rail: one whose last pane closed, or one another workspace holds,
    /// leaves the roster showing everything rather than nothing.
    var rosterFilter: String? {
        guard let p = rosterProject, railProjects.contains(where: { $0.key == p }) else { return nil }
        return p
    }

    /// Waiting and done, across every machine.
    var inbox: (waiting: Int, done: Int) {
        machines.reduce((0, 0)) { acc, m in
            let (w, d) = (snapshots[m.id] ?? Snapshot()).inbox(in: ws, machine: m.id)
            return (acc.0 + w, acc.1 + d)
        }
    }

    /// Agents parked on every machine, for the toolbar's sleep count.
    var parkedCount: Int {
        machines.reduce(0) { $0 + (snapshots[$1.id] ?? Snapshot()).parkedCount(in: ws, machine: $1.id) }
    }

    var paletteItems: [PaletteItem] {
        var w: [PaletteItem] = [], p: [PaletteItem] = [], pl: [PaletteItem] = []
        let many = machines.count > 1
        for m in machines {
            let (a, b, c) = (snapshots[m.id] ?? Snapshot()).paletteItems(machine: m.id, label: many ? m.label : nil, in: ws, among: catalog)
            w += a
            p += b
            pl += c
        }
        let arts = artifactPaletteItems(artifactShelf, machines: machines.map(\.id), snapshots: snapshots, in: ws, label: { many ? self.machineLabel($0) : nil },
                                        agent: { m, p in self.pane(key(m, p))?.displayName }, now: Date())
        return w + p + pl + arts + paletteCommandItems(chat: offersChat)
    }

    // MARK: the status bar's own: limits, settings, what conch uses

    /// What the agents on each machine used over the last day, week and
    /// month (usage.history.v1), in the sidebar's order of machines; asked
    /// when the usage popover opens.
    @Published private(set) var usageHistory: [(machine: String, history: UsageHistory)] = []
    @Published private(set) var usageLoading = false
    /// Machines online whose conch is too old to say (no usage.history.v1).
    @Published private(set) var usageTooOld: [String] = []

    func refreshUsageHistory() {
        let online = machines.filter(\.online).map(\.id)
        let able = online.filter { conns[$0]?.hello?.capabilities?.contains("usage.history.v1") == true }
        usageTooOld = online.filter { !able.contains($0) }
        guard !able.isEmpty else { usageHistory = []; return }
        usageLoading = true
        Task {
            var got: [(machine: String, history: UsageHistory)] = []
            for m in able {
                guard let c = conns[m], let h = try? await c.call("usage.history", as: UsageHistory.self) else { continue }
                got.append((m, h))
            }
            usageHistory = got
            usageLoading = false
        }
    }

    /// Asks machine again what each agent's plan has used, as it connects
    /// and as its usage opens: a report from minutes ago is not what anyone
    /// opened it for.
    func refreshLimits(on machine: String) {
        guard let c = conns[machine] else { return }
        guard c.hello?.capabilities?.contains(agentLimitsCapability) == true else {
            plans.set([], on: machine) // not what a newer server there once said
            return
        }
        Task {
            guard let l = try? await c.call("agent.limits", as: AgentLimitsResult.self),
                  conns[machine] === c else { return } // a connection since let go
            plans.set(l.limits ?? [], on: machine)
        }
    }

    /// The System Monitor (SystemMonitor.swift, Store+System.swift): each
    /// machine's newest system.stats, the history held for it, the machine
    /// shown, and why a machine has none to show.
    @Published var systemStats: [String: SystemStats] = [:]
    @Published var systemHistory: [String: SystemHistory] = [:]
    @Published var systemMachine = "local"
    @Published var systemWhy: [String: String] = [:]
    @Published var systemPaused = false
    var systemPoll: Task<Void, Never>?
    var onOpenSystemMonitor: (() -> Void)?
    /// The Typing Latency window (TypingLatencyWindow.swift).
    var onOpenTypingLatency: (() -> Void)?
    /// The Launch Time window (LaunchTimeWindow.swift).
    var onOpenLaunchTime: (() -> Void)?
    /// The Tickets window (TicketsWindow.swift).
    var onOpenTickets: (() -> Void)?
    func openTickets() { onOpenTickets?() }
    /// The Integrations window (IntegrationsWindow.swift).
    /// At a kind, when one is given: Settings → Sandboxes' Browse sandboxes.
    var onOpenIntegrations: ((IntegrationKind?) -> Void)?
    func openIntegrations(kind: IntegrationKind? = nil) { onOpenIntegrations?(kind) }
    /// The Integrations window's install sheet for one, checked in dir.
    var onInstallIntegration: ((String, String?) -> Void)?
    func installIntegration(_ name: String, checkIn dir: String?) { onInstallIntegration?(name, dir) }
    /// A project's integrations (ProjectIntegrationsSheet.swift), by its key.
    var onOpenProjectIntegrations: ((String) -> Void)?
    /// [verify.intake]'s labels: what means ready for conch in Tickets.
    @Published private(set) var intakeLabels: Set<String> = []

    /// What the resource monitor shows, while it is open.
    @Published private(set) var resources: (rows: [ResourceRow], total: ResourceRow)?
    private var monitor: Task<Void, Never>?

    /// Samples ps every two seconds for as long as the monitor is open,
    /// as the TUI's does, and not otherwise.
    func startMonitor() {
        monitor?.cancel()
        monitor = Task { [weak self] in
            var prev: ProcSample?
            while !Task.isCancelled {
                let out = (try? await runProgram("/bin/ps", psArguments)) ?? ""
                let cur = ProcSample(at: Date(), procs: parsePS(out))
                guard let self else { return }
                let rows = resourceRows(prev: prev, cur: cur, app: ("This window (Conch.app)", Int(ProcessInfo.processInfo.processIdentifier)),
                                        server: self.conns["local"]?.hello?.pid,
                                        panes: (self.snapshots["local"]?.panes ?? []).compactMap { p in p.pid.map { (p.displayName, $0) } })
                // Assigned only when it moved: each assignment redraws the window.
                if self.resources.map({ $0.rows != rows.rows || $0.total != rows.total }) ?? true { self.resources = rows }
                // The whole machine for the strip at its top, unless the
                // System Monitor is asking already.
                if self.systemPoll == nil { await self.readSystem("local", summary: true) }
                prev = cur
                try? await Task.sleep(nanoseconds: 2_000_000_000)
            }
        }
    }

    func stopMonitor() {
        monitor?.cancel()
        monitor = nil
        resources = nil
    }

    /// conch's settings page (`conch config web`), started once and opened
    /// again on each press. A TUI that is open takes in what it saves.
    private var settingsPage: Process?
    private var settingsURL: URL?

    /// Opens conch's Settings panel (SettingsWindow.swift).
    /// Opens the Settings window, at a section when one is named.
    var onOpenSettings: ((String?) -> Void)?

    func openSettings(_ section: String? = nil) { onOpenSettings?(section) }

    /// Settings → Skills & MCP servers, showing machine m.
    func openSkillsSettings(_ m: String) {
        skillsMachine = m
        openSettings(SettingsNav.skills)
    }

    /// config.toml in the text editor, for the tables the panel leaves to
    /// it. The file is made first if it is not there yet, since an editor
    /// asked to open a missing file opens nothing.
    func editConfigFile() {
        let fm = FileManager.default
        if !fm.fileExists(atPath: configFile) {
            try? fm.createDirectory(atPath: conchDir, withIntermediateDirectories: true)
            fm.createFile(atPath: configFile, contents: Data())
        }
        let file = URL(fileURLWithPath: configFile)
        if let editor = NSWorkspace.shared.urlForApplication(toOpen: .plainText) {
            NSWorkspace.shared.open([file], withApplicationAt: editor, configuration: NSWorkspace.OpenConfiguration())
        } else {
            NSWorkspace.shared.open(file)
        }
    }

    /// The address of conch's settings API (`conch config web -no-open`),
    /// started once and kept while the app runs; nil when it would not
    /// start. The panel reads and saves through it; nothing opens a browser.
    func settingsPage() async -> URL? {
        if let p = settingsPage, p.isRunning, let u = settingsURL { return u }
        guard let b = binary else { return nil }
        let p = Process()
        p.executableURL = URL(fileURLWithPath: b)
        p.arguments = ["config", "web", "-no-open"]
        p.environment = conchEnvironment()
        let out = Pipe()
        p.standardOutput = out
        p.standardError = FileHandle.nullDevice
        p.standardInput = FileHandle.nullDevice
        do { try p.run() } catch {
            self.error = "Could not start conch's settings: \(error)"
            return nil
        }
        settingsPage = p
        // Its first line names the page: "conch settings: http://127.0.0.1:…#t=token".
        let h = out.fileHandleForReading
        let line = await Task.detached { () -> String in
            var buf = Data()
            while !buf.contains(0x0a) {
                let d = h.availableData
                if d.isEmpty { break }
                buf.append(d)
            }
            return String(data: buf, encoding: .utf8)?.split(separator: "\n").first.map(String.init) ?? ""
        }.value
        guard let u = settingsPageURL(line) else {
            error = "conch's settings page did not start"
            return nil
        }
        settingsURL = u
        return u
    }

    /// Ends what the window started that would outlive it.
    func shutdown() {
        settingsPage?.terminate()
        monitor?.cancel()
    }

    // MARK: files

    /// Whether no machine here can search files: their servers predate
    /// fs.find, and the palette says so rather than finding none.
    var filesUnsearchable: Bool {
        let online = machines.filter(\.online)
        return !online.isEmpty && !online.contains { conns[$0.id]?.hello?.capabilities?.contains("fs.find.v1") == true }
    }

    /// Looks for files matching the palette's query in every project the
    /// workspace shows, on each machine whose server can (fs.find.v1): a
    /// few from each, a moment after the typing stops. A newer query
    /// replaces an older one's answers rather than mixing with them.
    func searchFiles(_ query: String) {
        let q = query.trimmingCharacters(in: .whitespaces)
        fileQuery = q
        fileSearch?.cancel()
        guard q.count >= 2 else {
            fileHits = []
            return
        }
        let many = machines.count > 1
        var asks: [(String, String?, ProjectInfo, Connection)] = []
        for m in machines where m.online {
            guard let c = conns[m.id], c.hello?.capabilities?.contains("fs.find.v1") == true else { continue }
            for pr in snapshots[m.id]?.projects ?? [] where ws?.shows(pr, machine: m.id) ?? true {
                asks.append((m.id, many ? m.label : nil, pr, c))
            }
        }
        fileSearch = Task {
            try? await Task.sleep(nanoseconds: 150_000_000)
            if Task.isCancelled { return }
            struct Params: Encodable { var root: String; var query: String; var limit: Int }
            var hits: [PaletteItem] = []
            for (m, label, pr, c) in asks {
                guard let found = try? await c.call("fs.find", Params(root: pr.path, query: q, limit: 8), as: FindResult.self) else { continue }
                if Task.isCancelled { return }
                hits += fileItems(found, machine: m, project: pr.name, label: label)
            }
            if !Task.isCancelled && fileQuery == q { fileHits = Array(hits.prefix(40)) }
        }
    }

    /// Opens a file in its machine's own $EDITOR, in a terminal tab in the
    /// checkout, as the TUI's files view does with e.
    func edit(machine: String, root: String, path: String) {
        guard let c = conns[machine] else { return }
        struct Create: Encodable {
            var name: String
            var cwd: String
            var command: [String]
            var cols: Int?
            var rows: Int?
        }
        let full = (root as NSString).appendingPathComponent(path)
        let size = newPaneSize()
        let params = Create(name: "edit · " + (path as NSString).lastPathComponent, cwd: root,
                            command: ["/bin/sh", "-lc", #"exec ${VISUAL:-${EDITOR:-vi}} "$1""#, "sh", full], cols: size?.cols, rows: size?.rows)
        Task {
            do {
                let p = try await c.call("pane.create", params, as: PaneInfo.self)
                snapshots[machine, default: Snapshot()].upsert(p)
                joinWorkspace(machine: machine, pane: p)
                layout.open(key(machine, p.id))
                focusTerminal()
            } catch {
                self.error = "Could not open \(path): \(error)"
            }
        }
    }

    // MARK: theme

    /// The theme in effect: the one chosen here, else conch's own setting
    /// in config.toml, so the window matches the TUI until told otherwise.
    func loadTheme() {
        let toml = try? String(contentsOfFile: configFile, encoding: .utf8)
        // How agents are marked follows the TUI's setting, read with the theme.
        let icons = IconMode(setting: uiSetting("icons", in: toml))
        if icons != self.icons {
            self.icons = icons
            Theme.icons = icons
        }
        notifySettings = NotifySettings(toml: toml)
        let offers = cloudEnabled(toml: toml, env: ProcessInfo.processInfo.environment)
        if offers != offersCloud { offersCloud = offers }
        let ready = Set(tomlTableValues("verify", "intake", in: toml))
        if ready != intakeLabels { intakeLabels = ready }
        let chat = chatEnabled(toml: toml, env: ProcessInfo.processInfo.environment)
        if chat != offersChat {
            offersChat = chat
            // Open workbenches follow: the chat hidden in every one, or the
            // one on screen shown its chat.
            if !chat { layout.hideChat() } else if layout.current?.benchAgent != nil { layout.setBench(layout.current?.bench ?? .ide, chat: true) }
        }
        let acts = parseActions(toml: toml ?? "")
        if acts != actions { actions = acts }
        let ts = parseTeams(toml: toml ?? "")
        if ts != teams { teams = ts }
        let cost = showsCost(toml: toml ?? "")
        if cost != showCost { showCost = cost }
        let branch = showsAgentBranch(toml: toml ?? "")
        if branch != showAgentBranch { showAgentBranch = branch }
        // Scenes of your own, read again each time as themes are: one
        // added or changed is offered, and in use, without restarting.
        let scenes = userScenes(in: (conchDir as NSString).appendingPathComponent("scenes"))
        if scenes.scenes != myScenes {
            Theme.userScenes = Dictionary(scenes.scenes.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            myScenes = scenes.scenes
        }
        // A picture changed under the same name is drawn again too.
        let pictures = scenes.scenes.flatMap { [$0.day.image, $0.night.image] }.compactMap { $0 }.map(fileStamp).joined()
        if scenes.scenes != shownScenes || pictures != scenePictures {
            shownScenes = scenes.scenes
            scenePictures = pictures
            sceneVersion += 1
        }
        if scenes.problems != sceneProblems { sceneProblems = scenes.problems }
        var app = AppLook(toml: toml)
        app.scene = SceneLook(toml: toml, mine: scenes.scenes.map(\.id))
        loadKeys(on: app.prefixKeys, stamp: toml ?? "")
        if app != appLook {
            // Before the views redraw: the window's text is read at its size.
            Theme.textScale = app.textScale
            Theme.chat = app.chat
            Theme.scene = app.scene
            appLook = app
            onAppLook?(app)
        }
        // Themes of your own, read again each time: a file added or changed
        // is in the lists, and in use, without restarting.
        let mine = userThemes(in: (conchDir as NSString).appendingPathComponent("themes"))
        if mine.themes != ConchTheme.user {
            ConchTheme.user = mine.themes
            onThemeList?()
        }
        userThemeProblems = mine.problems
        let configured = ConchTheme.configured(in: toml, dark: systemDark)
        let resolved = ConchTheme.resolve(choice: themeChoice, configured: configured, preview: previewing)
        // A theme drawn as a pair (Terminal) follows macOS to its light one;
        // a theme being previewed is shown as it is. [ui] accent over it,
        // as the TUI draws it.
        let next = (previewing == nil ? ConchTheme.forAppearance(resolved.shown, dark: systemDark) : resolved.shown)
            .withAccent(uiSetting("accent", in: toml))
        guard next != theme || Theme.current != next else { return }
        theme = next
        Theme.current = next
        look.theme = next
        for t in terminals.values { t.apply(next) }
        #if GHOSTTY
        GhosttyRuntime.shared.apply(next)
        #endif
        onTheme?(next)
        keepKeyboard()
    }

    /// A new theme or style draws the window again, every terminal's view
    /// put back in a new box, which loses it the keyboard: give it back to
    /// the pane that had it, once the window has been drawn. Within the
    /// main window only, so a Settings window being typed in keeps it.
    private func keepKeyboard() {
        guard terminalHasKeyboard, let p = layout.focused else { return }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.05) {
            guard self.terminalHasKeyboard, self.layout.focused == p, let v = self.terminals[p]?.view, let w = v.window,
                  w === self.mainWindow, w.firstResponder !== v else { return }
            w.makeFirstResponder(v)
        }
    }

    /// Shows a theme without choosing it, or (nil) goes back to the one
    /// settled on.
    func previewTheme(_ id: String?) {
        guard id != previewing else { return }
        previewing = id
        loadTheme()
    }

    /// A style, and the theme it is drawn for (Ink's black on paper); the
    /// theme can be changed after, and going back to standard keeps it.
    func chooseStyle(_ st: AppStyle) {
        style = st
        Theme.style = st
        UserDefaults.standard.set(st.rawValue, forKey: "style")
        // Cel's column of projects stands in for the tree, which is a click
        // away; leaving it brings the tree back.
        sidebarVisible = !st.roster
        rosterProject = nil
        if let t = st.theme { chooseTheme(t) }
        onStyle?(st)
        keepKeyboard()
    }

    /// Told when the style changes, for the menu's tick.
    var onStyle: ((AppStyle) -> Void)?

    func chooseTheme(_ id: String) {
        themeChoice = id
        UserDefaults.standard.set(id, forKey: "theme")
        loadTheme()
        // The menu's tick follows the choice even when what is shown stays
        // the same (pinned to the theme conch already sets, then unpinned).
        onThemeChoice?()
    }

    /// Told when the theme chosen changes, for View → Theme's tick.
    var onThemeChoice: (() -> Void)?

    var conchTheme: ConchTheme {
        ConchTheme.named(ConchTheme.configured(in: try? String(contentsOfFile: configFile, encoding: .utf8), dark: systemDark))
    }

    var conchDir: String {
        ProcessInfo.processInfo.environment["CONCH_HOME"].flatMap { $0.isEmpty ? nil : $0 }
            ?? (NSHomeDirectory() as NSString).appendingPathComponent(".config/conch")
    }

    var configFile: String { (conchDir as NSString).appendingPathComponent("config.toml") }

    /// One [app] setting written to config.toml, the rest of the file kept,
    /// then read back so the window takes it — as the settings page would.
    /// A TUI open meanwhile holds its own copy of the file; the settings
    /// page is the way to change it there.
    private func setAppSetting(_ key: String, _ value: String?) {
        changeConfig(key) { settingTOML($0, section: "app", key: key, value: value) }
    }

    /// config.toml changed by edit, the rest of the file kept, then read
    /// back so the window takes it; what names the setting if it fails.
    func changeConfig(_ what: String, _ edit: (String) -> String) {
        let toml = (try? String(contentsOfFile: configFile, encoding: .utf8)) ?? ""
        let next = edit(toml)
        guard next != toml else { return }
        do {
            try FileManager.default.createDirectory(atPath: conchDir, withIntermediateDirectories: true)
            try next.write(toFile: configFile, atomically: true, encoding: .utf8)
        } catch {
            say("Could not save \(what): \(error.localizedDescription)", .err)
            return
        }
        loadTheme()
    }

    /// The look the welcome asked for, written to config.toml's [ui] so the
    /// TUI and every terminal take it too. A theme pinned for this window
    /// (View → Theme) would hide it, so the pin goes.
    func chooseLook(_ id: WelcomeLookID) {
        changeConfig("the theme") { welcomeLookTOML($0, id) }
        if !themeChoice.isEmpty { chooseTheme("") }
        lookChosen = welcomeLook(in: try? String(contentsOfFile: configFile, encoding: .utf8))
    }

    /// The welcome's look as config.toml has it, for its tick.
    @Published var lookChosen: WelcomeLookID? = nil

    func readLook() {
        lookChosen = welcomeLook(in: try? String(contentsOfFile: configFile, encoding: .utf8))
    }

    /// ⌘+ / ⌘−: the terminal's font a point bigger or smaller; nil, the default.
    func stepFontSize(bigger: Bool?) {
        let pt = bigger.map { AppLook.fontStep(from: appLook.fontSize, bigger: $0) } ?? AppLook.fontDefault
        setAppSetting("font_size", pt == AppLook.fontDefault ? nil : (pt.truncatingRemainder(dividingBy: 1) == 0 ? String(Int(pt)) : String(pt)))
        say("Terminal text \(Int(pt.rounded())) pt", .info)
    }

    /// ⇧⌘+ / ⇧⌘−: the window's text a step bigger or smaller; nil, 100%.
    func stepTextSize(bigger: Bool?) {
        let scale = bigger.map { AppLook.textStep(from: appLook.textScale, bigger: $0) } ?? 1
        let pct = Int((scale * 100).rounded())
        setAppSetting("text_size", pct == 100 ? nil : String(pct))
        say("Window text \(pct)%", .info)
    }

    /// A click in a pane's terminal gives that pane the keyboard: the split
    /// it is in becomes the focused one.
    /// The main window: clicks and tree keys are its, never the Settings
    /// window's — a key there once reached the tree and closed a terminal.
    weak var mainWindow: NSWindow?

    private func watchClicks() {
        eventMonitors += [NSEvent.addLocalMonitorForEvents(matching: .leftMouseDown) { [weak self] e in
            MainActor.assumeIsolated {
                guard let self, let win = e.window, win === self.mainWindow,
                      let hit = win.contentView?.hitTest(e.locationInWindow) else { return }
                var inTerminal = false
                for (pane, t) in self.terminals where hit === t.view || hit.isDescendant(of: t.view) {
                    self.focus(pane)
                    inTerminal = true
                }
                // Only where the click landed: the status bar's buttons and
                // the toolbar leave the keyboard where it was (ClickOwner).
                let saved = UserDefaults.standard.double(forKey: "sidebarWidth")
                let width = self.sidebarVisible ? self.style.sidebarWidth(saved > 0 ? saved : Double(sidebarDefault)) + sidebarExtra(scale: self.appLook.textScale) : nil
                let p = e.locationInWindow
                let toolbar = Double(win.frame.height - win.contentLayoutRect.height)
                switch clickOwner(inTerminal: inTerminal, x: p.x, y: p.y, sidebarWidth: width, statusBar: 28,
                                  windowHeight: Double(win.frame.height), toolbar: toolbar) {
                case .terminal: self.terminalHasKeyboard = true
                case .sidebar: self.terminalHasKeyboard = false
                case .unchanged: break
                }
            }
            return e
        }]
    }

    // MARK: the sidebar from the keyboard

    /// Keys go to the sidebar while nothing else takes them: no terminal
    /// has the keyboard, no palette, sheet or text field is up — the TUI's
    /// tree keys (TreeKey). Everything else passes through.
    private func watchTreeKeys() {
        eventMonitors += [NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] e in
            // The prefix first, wherever the keyboard is: it is how the TUI
            // reaches the tree from a pane, and a key after it is conch's
            // even where the tree would have taken it.
            switch MainActor.assumeIsolated({ self?.prefixKey(e) ?? .pass }) {
            case .taken: return nil
            case .typed: return e
            case .pass: break
            }
            let modified = !e.modifierFlags.intersection([.command, .control, .option]).isEmpty
            guard let k = TreeKey(keyCode: e.keyCode, characters: e.charactersIgnoringModifiers, modified: modified) else { return e }
            let taken = MainActor.assumeIsolated { () -> Bool in
                // The tree's keys need the tree: in the main window, and on
                // screen (Cel hides it behind its column of projects).
                guard let self, !self.terminalHasKeyboard, !self.paletteOpen, self.taskDraft == nil, self.sidebarVisible,
                      let win = NSApp.keyWindow, win === self.mainWindow, win.attachedSheet == nil,
                      !(win.firstResponder is NSText), !(win.firstResponder is NSTextField),
                      !Self.typingInWebPage(win.firstResponder) else { return false }
                self.treeKey(k)
                return true
            }
            return taken ? nil : e
        }]
    }

    /// Whether the keyboard is in a web page — a browser tab's page, its
    /// fields included, which are views inside the WKWebView rather than
    /// NSText. The tree's one-letter keys took them: `t` typed into a
    /// page's search box opened New Task.
    static func typingInWebPage(_ r: NSResponder?) -> Bool {
        var v = r as? NSView
        while let view = v {
            if view is WKWebView { return true }
            v = view.superview
        }
        return false
    }

    /// A browser's keys (⌘T, ⌘W, ⌘L, ⌃Tab…) while one has the keyboard —
    /// its page, its address or find field — ahead of the menus, where ⌘T
    /// and ⌘W are a terminal's. A key without ⌘ or ⌃ is never taken: what
    /// is typed into a page is the page's.
    private func watchBrowserKeys() {
        eventMonitors += [NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] e in
            let f = e.modifierFlags
            guard let a = browserKeyAction(characters: e.charactersIgnoringModifiers ?? "", keyCode: e.keyCode,
                                           command: f.contains(.command), shift: f.contains(.shift),
                                           option: f.contains(.option), control: f.contains(.control)) else { return e }
            let taken = MainActor.assumeIsolated { () -> Bool in
                guard let self, !self.terminalHasKeyboard, !self.paletteOpen,
                      let win = NSApp.keyWindow, win === self.mainWindow, win.attachedSheet == nil,
                      let k = self.layout.focused, parseBrowserKey(k) != nil, let m = self.browserViews[k],
                      m.hasKeyboard(win.firstResponder) else { return false }
                if [.find, .findNext, .findPrevious].contains(a), m.inspectorHasKeyboard(win.firstResponder) { return false }
                return m.perform(a)
            }
            return taken ? nil : e
        }]
    }

    var treeNav: TreeNav { TreeNav(tree, isOpen: { self.isOpen($0) }) }

    /// Takes the keyboard from the terminal for the sidebar, its cursor on
    /// the focused pane's row: Go → Sidebar, as clicking the tree does.
    func focusSidebar() {
        NSApp.keyWindow?.makeFirstResponder(nil)
        terminalHasKeyboard = false
        if treeCursor == nil || treeNav.row(treeCursor) == nil {
            treeCursor = layout.focused.map { "pane:" + $0 } ?? treeNav.step(from: nil, by: 0)
        }
    }

    func treeKey(_ k: TreeKey) {
        let nav = treeNav
        guard let cur = nav.row(treeCursor) else {
            treeCursor = layout.focused.flatMap { nav.row("pane:" + $0)?.id } ?? nav.step(from: nil, by: 0)
            return
        }
        switch k {
        case .up: treeCursor = nav.step(from: cur.id, by: -1)
        case .down: treeCursor = nav.step(from: cur.id, by: 1)
        case .left:
            if cur.children != nil && isOpen(cur) { toggle(cur) } else if let p = nav.parent(of: cur.id) { treeCursor = p }
        case .right:
            if cur.children != nil && !isOpen(cur) { toggle(cur) } else if let c = nav.firstChild(of: cur.id) { treeCursor = c }
        case .fold: if cur.children != nil { toggle(cur) }
        case .open:
            switch cur.kind {
            case .agent(let id), .terminal(let id):
                // ⏎ on a pane is going into it, as in the TUI.
                open(id)
                focusTerminal()
            case .branch(let pr, let name, _): openChanges(project: pr, branch: name)
            case .sessions(let pk): openSessions(project: pk)
            case .files(let pk): openFiles(project: pk)
            case .more(let pk, _): toggleAllBranches(pk)
            case .savedHost(let h): connectSaved(h)
            case .subagent(let pane, _):
                open(pane)
                focusTerminal()
            default: toggle(cur)
            }
        case .task:
            if let a = menu(for: cur).first(where: { if case .newTask = $0.action { return true }; return false }) {
                perform(a.action, on: cur)
            } else {
                newTaskHere()
            }
        case .agent, .terminal:
            let want = { (a: RowAction) -> Bool in
                switch a {
                case .startAgent: return k == .agent
                case .newTerminal: return k == .terminal
                default: return false
                }
            }
            if let a = menu(for: cur).first(where: { want($0.action) }) { perform(a.action, on: cur) }
        case .close:
            if case .agent(let id) = cur.kind { closePane(id) } else if case .terminal(let id) = cur.kind { closePane(id) }
        }
    }

    // MARK: connecting

    /// This computer, and every enabled machine in machines.json.
    func connect() {
        guard !windowClosed else { return }
        let data = FileManager.default.contents(atPath: (conchDir as NSString).appendingPathComponent("machines.json"))
        // Every installed provider's machines are sandboxes, InstaBox's too.
        MachineEntry.sandboxProviders = MachineEntry.builtInSandboxProviders
            .union(installedSandboxProviders(dir: (conchDir as NSString).appendingPathComponent("providers")))
        catalog = MachineEntry.all(machinesJSON: data)
        if let a = addingMachine {
            // An install is watched in a terminal and may take minutes;
            // one not done in an hour was given up on.
            let new = catalog.map(\.id).filter { !a.known.contains($0) }
            if !new.isEmpty || Date().timeIntervalSince(a.at) > 3600 { addingMachine = nil }
            for id in new { _ = editUI("show \(id) here") { try joiningMachine(id, workspace: a.workspace, keepInFirst: false, in: $0) } }
        }
        let entries = MachineEntry.load(machinesJSON: data)
        var next = [machines.first { $0.id == "local" } ?? MachineLink(id: "local", label: "local")]
        for e in entries {
            var link = machines.first { $0.id == e.id } ?? MachineLink(id: e.id, label: e.displayLabel)
            link.sandbox = e.sandboxProvider != nil
            link.provider = e.sandboxProvider
            link.cloud = e.cloudID != nil
            next.append(link)
        }
        // A machine taken out of machines.json is let go: its connection,
        // and the bridge process behind it.
        let kept = Set(next.map(\.id))
        for (id, c) in conns where !kept.contains(id) {
            conns[id] = nil
            c.shutdown()
        }
        machines = next
        plans.keep(only: kept)
        for m in machines where conns[m.id] == nil { Task { await connect(m.id) } }
        if next.contains(where: { $0.provider.map { sandboxCaps[$0] == nil } ?? false }) { loadSandboxCaps() }
    }

    /// What each installed sandbox provider can do, by name: a sandbox's
    /// menu offers that and nothing more. Read when a sandbox machine's
    /// provider's are not known yet, and after an install.
    var sandboxCaps: [String: IntegrationCapabilities] = [:]
    private var sandboxCapsLoading = false

    func loadSandboxCaps() {
        guard !sandboxCapsLoading, let b = binary else { return }
        sandboxCapsLoading = true
        Task {
            defer { sandboxCapsLoading = false }
            guard let out = try? await runConch(b, ["sandbox", "providers", "-json"]),
                  let ps = try? JSONDecoder().decode([SandboxProviderInfo].self, from: out) else { return }
            for p in ps { if let c = p.capabilities { sandboxCaps[p.name] = c } }
        }
    }

    /// Starts conch's server (the way `conch` does) and connects.
    func startServer() {
        guard let b = binary else { return }
        status = "Starting conch's server…"
        Task {
            do { _ = try await runConch(b, ["agent", "status"]) } catch { self.error = "\(error)" }
            await connect("local")
        }
    }

    private func setState(_ machine: String, _ state: String, version: String? = nil) {
        guard let i = machines.firstIndex(where: { $0.id == machine }) else { return }
        if machines[i].online && !state.isEmpty { machines[i].lastSeen = Date() }
        machines[i].state = state
        if let version { machines[i].version = version }
    }

    private func connect(_ machine: String) async {
        guard !windowClosed else { return }
        setState(machine, "connecting")
        do {
            let c: Connection
            if machine == "local" {
                c = try Connection(path: conchSocketPath())
            } else {
                guard let b = binary else { throw ConchError(code: "conch", message: "no conch to reach it with") }
                c = try Connection(command: b, args: ["machine", "bridge", machine], environment: conchEnvironment())
            }
            c.onEvent = { [weak self] name, data in
                MainActor.assumeIsolated { self?.event(machine, name, data) }
            }
            c.onClose = { [weak self, weak c] _ in
                MainActor.assumeIsolated { self?.closed(machine, why: c?.bridgeError ?? "") }
            }
            conns[machine] = c
            try await c.handshake()
            let panes = try await c.call("pane.list", as: PaneList.self)
            let projects = try await c.call("project.list", as: ProjectList.self)
            // Groups from a server that has them; an older one has none.
            let groups = c.hello?.capabilities?.contains("project.groups.v1") == true
                ? (try? await c.call("group.list", as: GroupList.self))?.groups ?? [] : []
            snapshots[machine] = Snapshot(panes: panes.panes, projects: projects.projects, groups: groups)
            setState(machine, "", version: c.hello?.version ?? "")
            await noteBehind(machine, c)
            localRetries = 0
            settle(machine, alive: Set(panes.panes.filter(\.running).map { key(machine, $0.id) }))
            pushAutopilot(machine)
            resubscribeChats(machine)
            updateBadge()
            if machine == "local" {
                error = nil
                status = ""
            }
            refreshLimits(on: machine)
            for p in panes.panes where p.agent?.state == .blocked { ask(key(machine, p.id)) }
            if machine == "local" { detectMobile(projects.projects.flatMap(mobileDirs), force: true) }
            countSessions(machine)
            if let a = try? await c.call("agent.status", as: AgentStatusList.self) {
                agents[machine] = (a.agents ?? []).filter(\.installed)
                agentStatus[machine] = a.agents ?? []
            }
            loadArtifacts(machine)
            loadMail(machine)
            // The tabs the TUI is showing here, once a launch: the window
            // opens on the same work, with nothing given the keyboard.
            if primary, !viewAdopted.contains(machine), c.hello?.capabilities?.contains("view.v1") == true,
               let v = try? await c.call("view.get", as: ViewState.self) {
                viewAdopted.insert(machine)
                // Not what another window shows already: a pane is in one place.
                let alive = Set((snapshots[machine]?.panes ?? []).filter(\.running).map { key(machine, $0.id) })
                    .filter { AppWindows.shared.holder(of: $0, except: self) == nil }
                // Into the workspace the TUI is on, which may not be this one.
                if tuiWorkspace == tabsOwner {
                    layout.adopt(v, machine: machine, alive: alive)
                } else {
                    parkedTabs[tuiWorkspace, default: Layout()].adopt(v, machine: machine, alive: alive)
                }
            }
            // Nothing is opened, and nothing given the keyboard, until a
            // pane is picked: a window that opened on an agent with its
            // terminal focused sent the first key anyone pressed — an Enter
            // — to that agent, which took it as accepting its suggestion.
            // Asked for by name at launch (`-open p3`, `-open busybox|p3`),
            // a pane is shown — still without the keyboard.
            if primary, let o = UserDefaults.standard.string(forKey: "open") {
                if let c = parseChangesKey(o) {
                    if c.machine == machine { layout.open(o) } // a branch's changes
                } else if let c = parseCommitsKey(o) ?? parseSessionsKey(o) ?? parseFilesKey(o) ?? parseSetupKey(o).map({ ($0.machine, $0.project) }) ?? parseMobileKey(o) ?? parseMailKey(o) {
                    if c.machine == machine { layout.open(o) } // a project's commits or sessions
                } else if let t = parseTaskKey(o) {
                    if t.machine == machine { openTask(t.machine, t.group, t.branch) } // a task's page
                } else {
                    let k = o.contains("|") ? o : key("local", o)
                    if unkey(k).machine == machine, pane(k) != nil { layout.open(k) }
                }
            }
        } catch {
            conns[machine]?.shutdown()
            conns[machine] = nil
            closed(machine, why: "\(error)")
        }
    }

    /// A floating pane taken down because its pane is gone — for the
    /// scratch layer, option-space starts a new one.
    func dropFloat(_ k: String) {
        let had = layout.floatFocus == k
        layout.close(k)
        terminals.removeValue(forKey: k)?.stop()
        if had { focusTerminal() }
    }

    /// Back in touch with a machine: tabs on its panes that went while it
    /// was away are closed, in every workspace, and the panes whose attach
    /// ended meanwhile are started again.
    private func settle(_ machine: String, alive: Set<String>) {
        func gone(_ id: String) -> Bool {
            isPaneKey(id) && unkey(id).machine == machine && !alive.contains(id)
        }
        for id in layout.tabs.flatMap(\.root.panes) where gone(id) { layout.close(id) }
        // A chat goes with its agent.
        for id in layout.tabs.flatMap(\.root.panes) {
            if let a = parseChatKey(id), gone(a) { layout.close(id) }
        }
        for f in layout.floats where gone(f.pane) { dropFloat(f.pane) }
        for w in parkedTabs.keys {
            for id in parkedTabs[w]?.allPanes ?? [] where gone(id) { parkedTabs[w]?.close(id) }
        }
        for k in restartOnConnect where unkey(k).machine == machine {
            restartOnConnect.remove(k)
            if alive.contains(k) { restartTerminal(k) } else { terminals.removeValue(forKey: k)?.stop() }
        }
        // Any other attach of this machine's that ended with the old
        // connection is live again too.
        for (k, t) in terminals where unkey(k).machine == machine && t.ended != nil && alive.contains(k) { restartTerminal(k) }
    }

    /// Tries to reach this computer's server again after it went: a
    /// reload comes back within a second or two, a stop does not.
    private var localRetries = 0

    /// The capabilities of this app's own conch, asked once.
    private var appCapabilities: [String]?
    private var appOptional: [String] = []

    /// Whether a server is behind this app's conch, said on its row.
    private func noteBehind(_ machine: String, _ c: Connection) async {
        if appCapabilities == nil, let b = binary, let out = try? await runConch(b, ["version", "--json"]) {
            let info = try? JSONDecoder().decode(BuildInfo.self, from: out)
            appCapabilities = info?.capabilities ?? []
            // An older conch says nothing of these; it knew only file watching.
            appOptional = info?.optional ?? ["worktree.watch.v1"]
        }
        guard let i = machines.firstIndex(where: { $0.id == machine }) else { return }
        machines[i].behind = capabilitiesBehind(server: c.hello?.capabilities, app: appCapabilities ?? [], optional: appOptional)
    }

    /// Machines reloading: their connection is tried again at once when it
    /// goes, not after the usual wait.
    private var reloading: Set<String> = []

    /// Makes a machine's connection again: the old one let go first,
    /// so its going is not taken for this one's.
    func reconnect(_ machine: String) {
        if let old = conns[machine] {
            old.onClose = nil
            old.shutdown()
        }
        conns[machine] = nil
        Task { await connect(machine) }
    }

    /// A machine's server re-exec'd onto its binary, as the TUI's m: its
    /// panes stay, the connection drops and is made again.
    /// onto is the conch to reload onto — the app's own after an update —
    /// or nil for the program the server already runs from.
    func reloadServer(_ machine: String, onto: String? = nil) {
        guard let c = conns[machine] else { return }
        guard c.hello?.capabilities?.contains("server.reload.v1") == true else {
            say("conch on \(label(machine)) is too old to reload from here: run conch server reload there", .err)
            return
        }
        reloading.insert(machine)
        job("Reloading \(label(machine))'s server", done: "\(label(machine))'s server reloaded") {
            struct Params: Encodable { var binary: String? }
            defer { self.reloading.remove(machine) }
            do {
                try await c.call("server.reload", Params(binary: onto))
            } catch {
                // A refusal is said — most often that it already runs this
                // build, so there is nothing to reload onto; the connection
                // closing under the call is the reload itself.
                guard reloadUnderway(error) else { throw error }
            }
            // Back within a second or two; the row says when.
            for _ in 0..<40 {
                try await Task.sleep(nanoseconds: 250_000_000)
                if self.machines.first(where: { $0.id == machine })?.online == true, self.conns[machine] !== c { return }
            }
            throw ConchError(code: "reload", message: "the server did not come back within 10s: see its log (conch server log)")
        }
    }

    /// conch installed on another machine again from this build, then the
    /// machine reached anew — its server is the new one only after that.
    func upgrade(_ machine: String) {
        guard let b = binary else { return }
        job("Upgrading conch on \(label(machine))", done: "conch on \(label(machine)) upgraded") {
            _ = try await runConch(b, ["machine", "upgrade", machine])
            self.reconnect(machine)
        }
    }

    /// Opens the broadcast sheet for a row's running panes.
    func startBroadcast(_ scope: BroadcastScope, title: String) {
        let m = scope.machine
        guard let c = conns[m], let s = snapshots[m] else { return }
        guard c.hello?.capabilities?.contains("agent.broadcast.v1") == true else {
            say("conch on \(label(m)) is too old to broadcast: reload its server", .err)
            return
        }
        broadcastDraft = BroadcastDraft(scope: scope, title: title, targets: s.broadcastTargets(scope, in: ws))
    }

    /// Sends a broadcast to the panes ticked, and says how it went.
    func sendBroadcast(_ d: BroadcastDraft) {
        broadcastDraft = nil
        let m = d.scope.machine
        guard let c = conns[m] else { return }
        let ticked = d.targets.filter(\.ticked)
        let shells = ticked.contains { $0.agent == nil }
        if shells && c.hello?.capabilities?.contains("agent.broadcast.shells.v1") != true {
            say("conch on \(label(m)) is too old to type into terminals: untick them, or reload its server", .err)
            return
        }
        struct P: Encodable { var ids: [String]; var text: String; var shells: Bool? }
        struct R: Decodable { var results: [BroadcastOutcome]? }
        let names = Dictionary(ticked.map { (unkey($0.key).id, $0.name) }, uniquingKeysWith: { a, _ in a })
        Task {
            do {
                let r = try await c.call("agent.broadcast", P(ids: ticked.map { unkey($0.key).id }, text: d.text, shells: shells ? true : nil), as: R.self)
                let (text, failed) = broadcastSummary(r.results ?? [], names: names)
                self.say(text, failed ? .err : .ok)
            } catch {
                self.say("Broadcast failed: \(error)", .err)
            }
        }
    }

    /// A terminal watched, or no longer, for going quiet or printing — the
    /// Ends one job an agent left running, and what it started
    /// (agent.background.stop); the server takes only one it listed.
    func stopJob(_ k: String, pid: Int) {
        let (m, id) = unkey(k)
        guard let c = conns[m], let p = pane(k) else { return }
        guard c.hello?.capabilities?.contains("agent.background.v1") == true else {
            say("conch on \(label(m)) is too old to stop background jobs: reload its server", .err)
            return
        }
        let what = p.agent?.jobs?.first(where: { $0.pid == pid }).map { $0.command.isEmpty ? "pid \(pid)" : $0.command } ?? "pid \(pid)"
        struct P: Encodable { var id: String; var pid: Int }
        Task {
            do {
                try await c.call("agent.background.stop", P(id: id, pid: pid))
                self.say("Stopped \(what)")
            } catch {
                self.say("Could not stop \(what): \(error)", .err)
            }
        }
    }

    /// TUI's ctrl+b M and A (pane.monitor).
    func toggleMonitor(_ k: String, quiet: Bool) {
        let (m, id) = unkey(k)
        guard let c = conns[m], let p = pane(k) else { return }
        guard c.hello?.capabilities?.contains("pane.monitor.v1") == true else {
            say("conch on \(label(m)) is too old to watch a pane: reload its server", .err)
            return
        }
        let toml = (try? String(contentsOfFile: configFile, encoding: .utf8)) ?? ""
        let next = (p.monitor ?? PaneMonitor()).toggled(quiet: quiet, seconds: silenceAfter(toml: toml))
        struct P: Encodable { var id: String; var activity: Bool?; var silence: Int? }
        let what = quiet ? ((next.silence ?? 0) > 0 ? "alert when it is quiet for \(next.silence!)s after output" : "no alert when it goes quiet")
                         : (next.activity == true ? "alert when it prints while you are elsewhere" : "no alert on output")
        Task {
            do {
                try await c.call("pane.monitor", P(id: id, activity: next.activity, silence: next.silence))
                self.say("\(p.displayName): \(what)")
            } catch {
                self.say("Could not watch \(p.displayName): \(error)", .err)
            }
        }
    }

    /// Removes a branch's worktree, keeping the branch; the server refuses
    /// one with uncommitted work, and says so.
    func removeWorktree(project pk: String, path: String) {
        let (m, pid) = unkey(pk)
        guard let c = conns[m] else { return }
        let a = NSAlert()
        a.messageText = "Remove the worktree?"
        a.informativeText = "\(path)\n\nThe branch stays, with its commits. A worktree with uncommitted changes is not removed."
        a.addButton(withTitle: "Remove")
        a.addButton(withTitle: "Cancel")
        guard a.runModal() == .alertFirstButtonReturn else { return }
        struct P: Encodable { var project_id: String; var path: String }
        job("Removing the worktree", done: "Removed \((path as NSString).lastPathComponent)") {
            try await c.call("worktree.remove", P(project_id: pid, path: path))
        }
    }

    /// A project off the sidebar, after asking, as the TUI's x: out of this
    /// workspace when another has it too, else out of conch. Its folder,
    /// branches and worktrees are never touched.
    func removeProject(_ pk: String) {
        let (m, pid) = unkey(pk)
        guard let c = conns[m], let pr = snapshots[m]?.project(pid) else { return }
        let a = NSAlert()
        a.addButton(withTitle: "Remove")
        a.addButton(withTitle: "Cancel")
        switch projectRemoval(pr, machine: m, workspaces: workspaces, current: workspace) {
        case .leaveWorkspace(let id):
            a.messageText = "Take \(pr.name) out of this workspace?"
            a.informativeText = "Other workspaces keep it, and it stays in conch."
            guard a.runModal() == .alertFirstButtonReturn else { return }
            let path = (conchDir as NSString).appendingPathComponent("ui.json")
            do {
                let data = try Workspace.removingProject(Workspace.key(project: pid, machine: m), from: id, in: FileManager.default.contents(atPath: path))
                try data.write(to: URL(fileURLWithPath: path), options: .atomic)
                loadWorkspaces()
                say("Took \(pr.name) out of this workspace", .info)
            } catch {
                self.error = "Could not take the project out of this workspace: \(error)"
            }
        case .removeFromConch:
            // What still runs in it stays unless closed with it, which is
            // said, and offered where the server can.
            let words = removeProjectWords(pr, panes: snapshots[m]?.panes ?? [],
                                           canClose: c.hello?.capabilities?.contains(projectRemoveCloseCapability) == true)
            a.messageText = "Remove \(pr.name) from the sidebar?"
            a.informativeText = words.info
            if let close = words.close { a.addButton(withTitle: close) }
            let answer = a.runModal()
            guard answer == .alertFirstButtonReturn || (words.close != nil && answer == .alertThirdButtonReturn) else { return }
            let closing = answer == .alertThirdButtonReturn
            struct P: Encodable { var id: String; var close: Bool? }
            job("Removing \(pr.name)", done: closing ? "Removed \(pr.name) and closed what ran in it" : "Removed \(pr.name) from the sidebar") {
                try await c.call("project.remove", P(id: pid, close: closing ? true : nil))
            }
        }
    }

    /// Deletes a branch and its worktree, after saying what that loses —
    /// the server's own dry run, so nothing is guessed here.
    func deleteBranch(project pk: String, branch: String) {
        let (m, pid) = unkey(pk)
        guard let c = conns[m] else { return }
        struct P: Encodable { var project_id: String; var branch: String; var dry_run: Bool?; var force: Bool? }
        Task {
            let dry: BranchDiscardResult
            do {
                dry = try await c.call("branch.discard", P(project_id: pid, branch: branch, dry_run: true), as: BranchDiscardResult.self)
            } catch {
                self.say("Could not delete \(branch): \(error)", .err)
                return
            }
            let a = NSAlert()
            a.messageText = "Delete \(branch)?"
            a.informativeText = (dry.worktree.map { "Its worktree goes too: \($0)\n\n" } ?? "") + (dry.loss ?? "Nothing is lost: its work is merged or pushed.")
            a.alertStyle = dry.loss == nil ? .informational : .warning
            a.addButton(withTitle: dry.loss == nil ? "Delete" : "Delete anyway")
            a.addButton(withTitle: "Cancel")
            guard a.runModal() == .alertFirstButtonReturn else { return }
            self.job("Deleting \(branch)", done: "Deleted \(branch)") {
                try await c.call("branch.discard", P(project_id: pid, branch: branch, force: dry.loss == nil ? nil : true))
            }
        }
    }

    /// Takes a machine out of machines.json, after asking; its panes there
    /// keep running, since conch on it is not stopped.
    func removeMachine(_ machine: String) {
        guard let b = binary else { return }
        let a = NSAlert()
        a.messageText = "Remove \(label(machine))?"
        a.informativeText = "conch stops reaching it. Its agents and terminals there keep running, and adding the machine again finds them."
        a.addButton(withTitle: "Remove")
        a.addButton(withTitle: "Cancel")
        guard a.runModal() == .alertFirstButtonReturn else { return }
        let name = label(machine)
        job("Removing \(name)", done: "Removed \(name)") {
            _ = try await runConch(b, ["machine", "rm", machine])
            self.connect() // machines.json changed: let it go now
        }
    }

    /// Gives a machine another label, as `conch machine rename` does; the
    /// sidebar and Settings take it at once.
    func renameMachine(_ machine: String, to name: String) {
        guard let b = binary else { return }
        job("Renaming \(label(machine))", done: "Renamed to \(name)") {
            _ = try await runConch(b, ["machine", "rename", machine, name])
            if let i = self.machines.firstIndex(where: { $0.id == machine }) {
                let sandbox = self.catalog.first { $0.id == machine }?.sandboxProvider
                self.machines[i].label = sandbox.map { "\(name) · \($0)" } ?? name
            }
            self.connect() // machines.json changed: the catalog read again
        }
    }

    /// A machine's connection went: said on its row, and tried again —
    /// this computer's soon and then less often (a reload is back in a
    /// moment), one elsewhere in a while.
    private func closed(_ machine: String, why: String) {
        guard !windowClosed else { return }
        guard conns[machine] != nil || machines.first(where: { $0.id == machine })?.state == "connecting" else { return }
        conns[machine] = nil
        let reason = why.split(separator: "\n").last.map(String.init) ?? ""
        // A sandbox that is not running says so ("sandbox x is stopped"):
        // its state, said as the mock says it, rather than offline. The app
        // never starts one; `conch sandbox start` does.
        let link = machines.first { $0.id == machine }
        var state = "offline"
        if link?.sandbox == true, let r = reason.range(of: #"sandbox .* is (\w+)"#, options: .regularExpression) {
            state = String(reason[r].split(separator: " ").last ?? "stopped")
        }
        // A cloud machine asleep says so too: the bridge does not wake it
        // (that uses the plan's hours); Wake on its menu does.
        if link?.cloud == true, let s = MachineEntry.cloudState(fromReason: reason) { state = s }
        setState(machine, state)
        if let i = machines.firstIndex(where: { $0.id == machine }) { machines[i].why = reason }
        if reloading.contains(machine) {
            // Reloading: back in a moment, so asked again soon.
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in
                guard let self, self.conns[machine] == nil else { return }
                Task { await self.connect(machine) }
            }
            return
        }
        if machine == "local" {
            status = reason.isEmpty ? "The connection to conch's server closed." : reason
            localRetries += 1
            let wait = reconnectDelay(localRetries)
            DispatchQueue.main.asyncAfter(deadline: .now() + wait) { [weak self] in
                guard let self, self.conns["local"] == nil else { return }
                Task { await self.connect("local") }
            }
        } else {
            // A stopped sandbox is looked at less often: asking costs a call
            // to its provider, and it will not start by itself.
            DispatchQueue.main.asyncAfter(deadline: .now() + (state == "offline" ? 30 : 300)) { [weak self] in
                guard let self, self.conns[machine] == nil, self.machines.contains(where: { $0.id == machine }) else { return }
                Task { await self.connect(machine) }
            }
        }
    }

    private func event(_ machine: String, _ name: String, _ data: Data) {
        let dec = conchDecoder()
        var snap = snapshots[machine] ?? Snapshot()
        switch name {
        case "chat.batch":
            chatBatch(machine, data)
            return
        case "pane.created", "pane.updated", "pane.exited":
            guard let p = try? dec.decode(PaneInfo.self, from: data) else { return }
            let k = key(machine, p.id)
            let before = snap.pane(p.id)
            let was = before?.agent?.state
            snap.upsert(p)
            // An agent that stopped working may have saved its first
            // conversation in the project: its Sessions row is counted again.
            if sessionsMayHaveChanged(old: before, new: p), let pr = p.projectID { recountSessions(key(machine, pr)) }
            attention(machine, old: before, new: p)
            // A Terminal session waiting to continue as a chat: its agent at
            // rest is its turn over, whether or not its chat is on screen.
            if p.chat != true, terminalAfterTurn.contains(k), was == .working || was == .blocked,
               let now = p.agent?.state, now != .working, now != .blocked {
                terminalAfterTurn.remove(k)
                continueOtherKind(k, inPlace: true)
            }
            // The scratch layer comes down with its shell; any other
            // floating pane stays, as a split does, until it is closed.
            if layout.isFloating(k), p.name == scratchName, scratchLost(k, pane: p) { dropFloat(k) }
            // Exited on its own — a shell's exit, an ssh logout, an agent's
            // /exit: closed, as the TUI closes it, so it goes from the
            // sidebar and its tab. A TUI open may close it first; the
            // second close finds it gone, which is fine.
            if name == "pane.exited", closesOnExit(p), !keptPanes.contains(key(machine, p.id)), let c = conns[machine] {
                // A TUI open on the machine closes it itself, and knows the
                // panes it keeps that this app cannot tell apart — a custom
                // action's terminal, an installer's — so it is left to it.
                Task {
                    if c.hello?.capabilities?.contains("view.v1") == true,
                       let v = try? await c.call("view.get", as: ViewState.self), !(v.tabs ?? []).isEmpty { return }
                    try? await c.call("pane.close", PaneRefParams(id: p.id))
                }
            }
            if p.agent?.state == .blocked {
                if was != .blocked || questions[k] == nil { ask(k) }
            } else {
                // Not removeValue: on every update of every agent not
                // waiting, that published a change of nothing and redrew
                // the window past snapshotsChanged's coalescing.
                dropValue(k, from: \Store.questions, of: self)
                answered.clear(k)
            }
        case "pane.closed":
            // The server says only which pane ({"id": …}); read as a whole
            // pane it never decoded, and every closed pane stayed — its row,
            // its tab, a dead terminal — until the app started again.
            struct Ref: Decodable { var id: String }
            guard let p = try? dec.decode(Ref.self, from: data) else { return }
            let k = key(machine, p.id)
            snap.remove(pane: p.id)
            let hadFloat = layout.floatFocus == k
            layout.close(k) // its split, or its float
            if hadFloat { focusTerminal() }
            for w in parkedTabs.keys { parkedTabs[w]?.close(k) } // other workspaces' tabs too
            restartOnConnect.remove(k)
            terminals.removeValue(forKey: k)?.stop()
            defer { updateBadge() }
            questions.removeValue(forKey: k)
        case "autopilot.note":
            autopilotTick[machine, default: 0] += 1
        case "artifact.published":
            artifactPublished(machine, data)
            return
        case "mail.changed":
            mailChanged(machine, data)
            return
        case "project.updated":
            if let p = try? dec.decode(ProjectInfo.self, from: data) {
                // A project added since the connection was counted, or one
                // whose worktrees changed (its first read comes after it is
                // added): count it.
                let before = snap.project(p.id)
                if sessionsMayHaveChanged(old: before, new: p) { recountSessions(key(machine, p.id), after: before == nil ? 0 : SessionRecounts.settle) }
                if let m = newlyMerged(old: before, new: p).first { celebrate(m, machine: machine, project: p) }
                // A checkout added or taken away: what the project is may have changed.
                if machine == "local", before.map(mobileDirs) != mobileDirs(p) { detectMobile(mobileDirs(p), force: true) }
                snap.upsert(p)
                // Git moved (a commit, a push): open changes read again.
                for v in changeViews.values where v.machine == machine && v.project == p.id { Task { await v.load() } }
                // And an open commit graph, unless it is already reading.
                for v in commitViews.values where v.machine == machine && v.project == p.id && !v.loading && layout.tab(showing: v.key) != nil { v.load() }
            }
        case "group.changed":
            if let l = try? dec.decode(GroupList.self, from: data) { snap.groups = l.groups ?? [] }
        case "project.removed":
            struct Ref: Decodable { var id: String }
            if let r = try? dec.decode(Ref.self, from: data) {
                snap.remove(project: r.id)
                sessionRecounts.drop(key(machine, r.id))
            }
        case "review.changed":
            // A note answered, sent or resolved elsewhere — an agent's
            // reply above all: the open tab of that branch reads its
            // thread again.
            struct Ref: Decodable { var project_id: String?; var branch: String? }
            if let r = try? dec.decode(Ref.self, from: data) {
                for v in changeViews.values where v.machine == machine && (r.project_id == nil || v.project == r.project_id) && (r.branch == nil || v.branch == r.branch) {
                    Task { await v.loadComments() }
                }
            }
        case "worktree.changed":
            struct Changed: Decodable {
                var project_id: String
                var worktree: String
                var paths: [String]?
            }
            if let ch = try? dec.decode(Changed.self, from: data) {
                // Files written where no app was found yet: one may be being made.
                if machine == "local", !ch.worktree.isEmpty, (mobileKinds[ch.worktree] ?? "").isEmpty { detectMobile([ch.worktree]) }
                for (k, v) in changeViews where v.machine == machine && v.project == ch.project_id && isShown(k) {
                    v.written(ch.paths ?? [], worktree: ch.worktree)
                }
                for (k, v) in fileViews where v.machine == machine && v.project == ch.project_id && isShown(k) {
                    v.written(worktree: ch.worktree)
                }
            }
            return
        case "agent.limits":
            if let l = try? dec.decode(PlanLimits.self, from: data) {
                plans.report(l, on: machine)
                loadRanks(on: machine, agent: l.agent)
            }
            return
        case "agent.moving":
            if let m = try? dec.decode(AgentMoving.self, from: data) { agentMoving(m, on: machine) }
            return
        case "agent.moved":
            if let m = try? dec.decode(AgentMoved.self, from: data) { agentMoved(m, on: machine) }
            return
        case "agent.switching":
            if let s = try? dec.decode(AgentSwitching.self, from: data) { agentSwitching(s, on: machine) }
            return
        case "agent.switched":
            if let r = try? dec.decode(AgentSwitchResult.self, from: data) { agentSwitched(r, on: machine) }
            return
        case "agent.switch.offered":
            if let o = try? dec.decode(AgentSwitchOffer.self, from: data) { agentSwitchOffered(o, on: machine) }
            return
        default:
            return
        }
        // The server sends only what changed, but a reconnect or a second
        // client can say the same again: nothing to redraw.
        if snapshots[machine] != snap { snapshots[machine] = snap }
    }

    /// How many saved conversations each of a machine's projects has, for
    /// the Sessions row.
    private func countSessions(_ machine: String) {
        guard let c = conns[machine] else { return }
        struct List: Encodable {
            var project_id: String
            var limit: Int
        }
        for pr in snapshots[machine]?.projects ?? [] {
            Task {
                if let n = try? await c.call("session.list", List(project_id: pr.id, limit: sessionCountLimit), as: SessionCount.self) {
                    sessions[key(machine, pr.id)] = n.count
                }
            }
        }
    }

    // MARK: answering

    /// Reads what a waiting agent asks, for its answer buttons.
    func ask(_ k: String) {
        guard let b = binary, !asking.contains(k) else { return }
        asking.insert(k)
        let (m, id) = unkey(k)
        Task {
            defer { asking.remove(k) }
            let q = try? await readQuestion(b, pane: id, machine: m)
            // The one just answered, still on the agent's screen: not
            // shown again, or the card's buttons came back for a moment.
            if answered.hides(k, q) { return }
            // Only a change is drawn again: read every tick, most reads
            // find the same question.
            if questions[k] != q { questions[k] = q }
        }
    }

    var questionTimer: Timer?

    /// Reads each waiting agent's question again while it waits. It is
    /// waiting from the moment its hook says so, which is before its menu
    /// is drawn — read only then, the card had no answers and the
    /// paragraph above as its question — and Claude Code asking several
    /// questions stays waiting through all of them, a tab each, so the
    /// first was the only one ever shown.
    private func watchQuestions() {
        questionTimer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                for (m, s) in self.snapshots where self.conns[m] != nil {
                    for p in s.panes where p.running && p.agent?.state == .blocked { self.ask(key(m, p.id)) }
                }
                // A new ssh session's host asked once whether it takes the key.
                self.checkKeys()
            }
        }
    }

    func answer(_ k: String, _ q: Question, _ c: Choice) {
        guard let b = binary else { return }
        answered.note(k, q)
        questions.removeValue(forKey: k) // answered: the buttons go at once
        let (m, id) = unkey(k)
        Task {
            do {
                try await ConchKit.answer(b, pane: id, machine: m, question: q, choice: c)
            } catch {
                self.error = "\(error)"
                answered.clear(k)
                ask(k)
            }
        }
    }

    // MARK: panes and tabs

    func terminal(for k: String) -> PaneTerminal {
        if let t = terminals[k] { return t }
        let t = PaneTerminal(key: k, binary: binary, store: self)
        terminals[k] = t
        return t
    }

    /// Files dropped on a pane, as the TUI takes a drop (drop.go): their
    /// paths pasted in, as a terminal pastes them — on another machine the
    /// files are uploaded there first (conch -m MACHINE upload) and the
    /// paths they landed at pasted instead, so the agent there can open
    /// them. The pane is checked to be there still once the copy is done.
    func drop(_ paths: [String], on k: String) {
        let (machine, id) = unkey(k)
        guard !paths.isEmpty, let c = conns[machine] else { return }
        struct Paste: Encodable { var id: String; var text: String; var paste: Bool }
        func paste(_ p: [String]) {
            Task { try? await c.call("pane.send_text", Paste(id: id, text: dropText(p), paste: true)) }
            focus(k)
            focusTerminal()
        }
        if machine == "local" {
            paste(paths)
            return
        }
        guard let b = binary else { return }
        let label = self.label(machine)
        status = "Copying \(paths.count == 1 ? (paths[0] as NSString).lastPathComponent : "\(paths.count) files") to \(label)…"
        Task {
            do {
                let out = try await runConch(b, onMachine(machine, ["upload"] + paths))
                let there = uploadedPaths(String(decoding: out, as: UTF8.self))
                status = ""
                guard there.count == paths.count, pane(k)?.running == true else {
                    error = there.isEmpty ? "The files did not reach \(label)" : "Copied to \(label), but the pane has closed · nothing pasted"
                    return
                }
                paste(there)
            } catch {
                status = ""
                self.error = "Could not copy to \(label): \(error)"
            }
        }
    }

    /// Hands a machine's server the autopilot policy from config.toml's
    /// [verify] (conch autopilot push), as the TUI does when it connects:
    /// with only this app open, a server acted on whatever a TUI last gave
    /// it, and on nothing where no TUI had run.
    func pushAutopilot(_ machine: String) {
        guard let b = binary, conns[machine]?.hello?.capabilities?.contains("autopilot.v1") == true else { return }
        Task { _ = try? await runConch(b, onMachine(machine, ["autopilot", "push"])) }
    }

    /// The policy to every server reached, after Settings saved a change.
    func pushAutopilotAll() {
        for m in machines where m.state.isEmpty { pushAutopilot(m.id) }
    }

    /// [notify] as config.toml has it, read again with the theme.
    private(set) var notifySettings = NotifySettings()
    /// [ui] cost: what agents spend, on the tree's rows and in pane headers.
    @Published private(set) var showCost = true
    /// [agents] hide_branch turned off: an agent's row in the tree shows its branch.
    @Published private(set) var showAgentBranch = true
    /// config.toml's [app]: where the tabs go, density, glass, ports.
    @Published private(set) var appLook = AppLook()
    /// Told when [app] changes, for what AppKit draws (the toolbar, the
    /// global option-space).
    var onAppLook: ((AppLook) -> Void)?
    /// Told when the themes of your own change, for the Theme menu.
    var onThemeList: (() -> Void)?
    /// What was wrong with the theme files left out, for the Theme menu.
    var userThemeProblems: [String] = []
    /// A floating pane's title bar being dragged (Floating.swift): what
    /// the status bar says and where the drop zones are drawn.
    @Published var floatDrag: FloatDrag?
    /// esc and ⌘ watched while one is dragged.
    var floatDragMonitor: Any?
    /// The room floating panes have: the pane area's size, as last drawn.
    var floatArea: CGSize = .zero
    /// The updates sheet, opened from the status bar's warn-coloured item.
    @Published var updatesOpen = false
    /// The scratch pane being started, so a second option-space while it
    /// starts does not start another.
    var scratchStarting: String?
    /// The query a raw pane's Ghostty search was last given, so Return
    /// moves to the next match rather than searching again.
    var rawSearched: String?

    /// The usage chip for a row's panes ("" with none, or cost turned off).
    func costChip(machine m: String, project: String? = nil, projects: [String]? = nil, agentsOnly: Bool = false, pane: String? = nil) -> String {
        guard showCost, let s = snapshots[m] else { return "" }
        var panes = s.shown(in: ws, machine: m)
        if let project { panes = panes.filter { $0.projectID == project } }
        if let projects { panes = panes.filter { $0.projectID.map(projects.contains) ?? false } }
        if agentsOnly { panes = panes.filter { $0.agent != nil } }
        if let pane { panes = panes.filter { $0.id == pane } }
        return usage(of: panes).chip
    }

    /// Tells you an agent needs you, when it has just come to wait or
    /// finished and you are not looking at it (attentionAlert), and keeps
    /// the Dock's badge. A TUI open on that machine notifies itself, so the
    /// app leaves the notification to it rather than saying it twice.
    func attention(_ machine: String, old: PaneInfo?, new p: PaneInfo) {
        let k = key(machine, p.id)
        // One window says it, for all of them: the first, which every
        // store hears the same events as.
        guard primary else { return }
        let looking = NSApp.isActive && AppWindows.shared.looking(at: k)
        let newly = p.agent?.state == .blocked && old?.agent?.state != .blocked
        defer { updateBadge(newlyWaiting: newly) }
        guard let alert = attentionAlert(old: old, new: p, machine: machine == "local" ? nil : label(machine),
                                         viewing: looking, settings: notifySettings),
              let c = conns[machine] else { return }
        let s = notifySettings
        Task {
            if c.hello?.capabilities?.contains("view.v1") == true,
               let v = try? await c.call("view.get", as: ViewState.self), !(v.tabs ?? []).isEmpty { return }
            Notifier.shared.post(alert, pane: k, sound: s.sound, desktop: s.desktop)
        }
    }

    /// Tells you a plan limit has passed a threshold of [notify] limit_at,
    /// as the TUI does (limitalerts.go): once per threshold per window. The
    /// app used to leave this to the TUI alone, so with only the app open a
    /// plan could reach 90% with nothing said. A TUI open on this computer
    /// raises its own, so the notification is left to it.
    func alertLimits() {
        let s = notifySettings
        guard s.limits, primary else { return }
        let now = Date()
        var seen = pruneLimitAlerts(limitSeen, now: now)
        var alerts: [LimitAlert] = []
        for l in plans.on("local") { alerts += limitCrossings(&seen, machine: "local", l, thresholds: s.limitAt, now: now) }
        if seen != limitSeen {
            limitSeen = seen
            UserDefaults.standard.set(seen, forKey: "conch.limitSeen")
        }
        guard !alerts.isEmpty else { return }
        let texts = alerts.map { $0.text(now: now) }
        // Red from 90% used, whichever threshold was crossed to say it.
        say(texts.joined(separator: " · "), alerts.contains { $0.pct >= 90 } ? .err : .info)
        guard s.enabled, !s.quiet(now), let c = conns["local"] else { return }
        let alert = Alert(title: "conch · plan limit", body: texts.joined(separator: "\n"))
        Task {
            if c.hello?.capabilities?.contains("view.v1") == true,
               let v = try? await c.call("view.get", as: ViewState.self), !(v.tabs ?? []).isEmpty { return }
            Notifier.shared.post(alert, id: "limits", sound: s.sound, desktop: s.desktop)
        }
    }

    /// The Dock's badge: agents waiting, on every machine and workspace.
    func updateBadge(newlyWaiting: Bool = false) {
        guard primary else { return }
        let n = machines.reduce(0) { acc, m in acc + (snapshots[m.id]?.panes.filter { $0.agent?.state == .blocked && $0.running }.count ?? 0) }
        Notifier.shared.badge(waiting: n, newlyWaiting: newlyWaiting)
    }

    /// A boundary between splits dragged (SplitStack).
    // MARK: find in a pane

    /// ⌘F on the focused pane: its find bar, the field taking the keyboard
    /// (FindBar), or the same bar again with what was typed.
    func openFind() {
        guard let k = layout.focused, isTerminalKey(k) else { NSSound.beep(); return }
        if find?.pane != k {
            if let old = find { endFind(old.pane) }
            find = PaneFind(pane: k)
            rawSearched = nil
        }
        findFocus &+= 1
    }

    /// The next match, older (back) or newer, from the last one: the
    /// server searches, and the pane's view is told where to look.
    func findNext(back: Bool) {
        guard let f = find, !f.query.isEmpty else { openFind(); return }
        // A raw pane's history is Ghostty's, and so is the search.
        if let t = terminals[f.pane], t.raw {
            if rawSearched != f.query {
                rawSearched = f.query
                t.search(f.query)
            } else {
                t.searchNext(back: back)
            }
            return
        }
        let (machine, id) = unkey(f.pane)
        guard let c = connection(machine) else { return }
        guard c.hello?.capabilities?.contains("pane.search.v1") == true else {
            find?.failed("conch on \(label(machine)) is too old to search a pane: reload its server")
            return
        }
        let params = f.params(id: id, back: back)
        Task {
            do {
                let r = try await c.call("pane.search", params, as: PaneSearchResult.self)
                // Closed, or another query typed, while it looked.
                guard var now = self.find, now.pane == f.pane, now.query == params.query else { return }
                let show = now.took(r, back: back)
                self.find = now
                self.terminals[f.pane]?.control(show)
            } catch {
                self.find?.failed("\(error)")
            }
        }
    }

    /// The bar closed: nothing marked, and the keyboard back in the pane.
    func closeFind() {
        if let f = find { endFind(f.pane) }
        find = nil
        rawSearched = nil
        focusTerminal()
    }

    /// Nothing marked in a pane any more: Ghostty's search ended for a raw
    /// one, attach's marks cleared otherwise.
    private func endFind(_ pane: String) {
        guard let t = terminals[pane] else { return }
        if t.raw { t.search(nil) } else { t.control(AttachControl(clear: true)) }
    }

    /// Every pane running in every conch server this window reaches: what
    /// quitting leaves running.
    var runningPanes: Int {
        snapshots.values.reduce(0) { $0 + $1.panes.filter(\.running).count }
    }

    /// Names a tab, as the TUI's tab rename does; empty names it by its
    /// pane again.
    func renameTab(_ i: Int) {
        guard layout.tabs.indices.contains(i),
              let name = ask("Rename tab \(i + 1)", info: "Leave it empty to name it by its pane again.", value: layout.tabs[i].name ?? "", button: "Rename")
        else { return }
        layout.rename(i, to: name)
    }

    func resizeSplit(_ path: String, n: Int, after i: Int, by delta: Double) {
        guard layout.tabs.indices.contains(layout.active) else { return }
        layout.tabs[layout.active].resize(path, n: n, after: i, by: delta)
    }

    /// The same, in a split some of whose children are hidden.
    func resizeSplit(_ path: String, n: Int, between a: Int, and b: Int, shown: [Int], by delta: Double) {
        guard layout.tabs.indices.contains(layout.active) else { return }
        layout.tabs[layout.active].resize(path, n: n, between: a, and: b, shown: shown, by: delta)
    }

    /// Whether a tab or split shows k, in this workspace or another's.
    func isShown(_ k: String) -> Bool {
        layout.tab(showing: k) != nil || parkedTabs.values.contains { $0.tab(showing: k) != nil }
    }

    /// Panes whose `conch attach` ended while their machine was away —
    /// a server reloading closes every connection, attach's with it — to
    /// be started again once it is back.
    private var restartOnConnect: Set<String> = []

    /// A pane's `conch attach` ended. If the pane is still there (its
    /// machine reloaded, a bridge dropped) a new one is started, so the
    /// view is live again rather than the last screen for ever. One that
    /// ended within seconds of starting is left ended: restarting it would
    /// only end again, as fast as it can.
    func terminalEnded(_ k: String, lived: TimeInterval) {
        guard lived >= 2, isShown(k) else { return }
        let machine = unkey(k).machine
        guard conns[machine] != nil else {
            restartOnConnect.insert(k)
            return
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in
            guard let self, self.terminals[k]?.ended != nil else { return }
            if self.pane(k)?.running == true {
                self.restartTerminal(k)
            } else if closesWhenViewEnds(self.pane(k)), PaneTerminal.holds(self.binary), let c = self.conns[machine] {
                // Only an attach that holds (-hold) waits for a key; an
                // older one ends with the program, before anyone read it.
                // Over, and a key was pressed under "any key closes": a
                // failed sandbox setup or an early failure, kept open to be
                // read and now read.
                let id = unkey(k).id
                self.terminals.removeValue(forKey: k)?.stop()
                self.layout.close(k)
                Task { try? await c.call("pane.close", PaneRefParams(id: id)) }
            } else {
                self.restartOnConnect.insert(k)
            }
        }
    }

    private func restartTerminal(_ k: String) {
        let hadKeyboard = terminalHasKeyboard && layout.focused == k
        terminals.removeValue(forKey: k)?.stop()
        objectWillChange.send() // its card asks for a new one
        if hadKeyboard { focusTerminal() }
    }

    func open(_ k: String) {
        // Shown in another window: that window comes forward with it,
        // rather than the pane leaving it.
        if layout.tab(showing: k) == nil, let other = AppWindows.shared.holder(of: k, except: self) {
            other.layout.focus(k)
            AppWindows.shared.bringForward(other)
            other.focusTerminal()
            return
        }
        layout.open(k)
        focusTerminal()
    }

    func changes(for k: String) -> ChangesModel {
        if let m = changeViews[k] { return m }
        let m = ChangesModel(key: k, store: self)
        changeViews[k] = m
        return m
    }

    private(set) var fileViews: [String: FilesModel] = [:]
    /// Each workbench's chat, by its key.
    var chatViews: [String: ChatModel] = [:]
    /// Each Chat session drawn as a chat (#428), by its pane's key.
    var agentChats: [String: AgentChatSession] = [:]
    /// The Chat sessions showing their terminal instead (⌘⇧J).
    @Published var chatTerminals: Set<String> = []
    /// Sessions to go on as the other kind when their turn ends: a Chat
    /// session in its agent's terminal (⌘⇧J mid-turn), a Terminal session as
    /// a chat (Continue as Chat mid-turn).
    @Published var terminalAfterTurn: Set<String> = []
    /// The Terminal sessions showing their chat instead (⌘⇧J).
    @Published var chatsShown: Set<String> = []
    /// The next agent started from a menu opens as the other kind than
    /// its own setting — the menu was chosen with ⌥ held.
    var otherKind = false
    /// Why a workbench's terminal did not start, by its agent.
    @Published var benchShellErrors: [String: String] = [:]

    /// The name of the project a pane is in, for a workbench's bar.
    func projectName(of k: String) -> String? {
        let (m, _) = unkey(k)
        guard let pid = pane(k)?.projectID else { return nil }
        return snapshots[m]?.project(pid)?.name
    }

    private var setupViews: [String: SetupModel] = [:]
    func setup(for k: String) -> SetupModel {
        if let m = setupViews[k] { return m }
        let m = SetupModel(key: k, store: self)
        setupViews[k] = m
        return m
    }

    /// What kind of mobile app each of this Mac's project folders holds
    /// (`conch preview detect`), "" for none: which projects are offered
    /// the Mobile Preview and a workbench's phone. Asked when this Mac's
    /// server is reached, when a project's checkouts change, and when files
    /// are written in a checkout not yet known to be one — an agent making
    /// the app is how a project becomes one.
    @Published var mobileKinds: [String: String] = [:]
    private var mobileAsked: [String: Date] = [:]

    /// This Mac's projects that are mobile apps.
    var mobileProjectIDs: Set<String> { mobileProjects(snapshots["local"]?.projects ?? [], kinds: mobileKinds) }

    /// The folder of a project the app is in: its own when it holds one,
    /// else the first checkout that does.
    func mobileDir(project pid: String) -> String? {
        guard let p = snapshots["local"]?.project(pid) else { return nil }
        return mobileDirs(p).first { !(mobileKinds[$0] ?? "").isEmpty }
    }

    /// Asks conch what the folders hold, at most once every few seconds a
    /// folder unless forced (a project's checkouts changed).
    func detectMobile(_ dirs: [String], force: Bool = false) {
        let now = Date()
        let ask = dirs.filter { force || now.timeIntervalSince(mobileAsked[$0] ?? .distantPast) > 5 }
        guard !ask.isEmpty, let b = binary else { return }
        for d in ask { mobileAsked[d] = now }
        Task {
            // Two or more folders, so the answer is a line each with its folder.
            let args = ["preview", "detect"] + ask + (ask.count == 1 ? ask : [])
            guard let out = try? await runConch(b, args) else { return }
            let got = parseDetected(out)
            if got.contains(where: { mobileKinds[$0.key] != $0.value }) { mobileKinds.merge(got) { $1 } }
        }
    }

    private var mobileViews: [String: MobilePreviewModel] = [:]
    func mobilePreview(for k: String) -> MobilePreviewModel {
        if let m = mobileViews[k] { return m }
        let m = MobilePreviewModel(key: k, store: self)
        mobileViews[k] = m
        return m
    }

    /// A project's app on a simulator, in a tab beside its agents; a tab
    /// opened again lists the devices again.
    func openMobilePreview(project pk: String) {
        let (m, pid) = unkey(pk)
        let k = mobileKey(m, pid)
        mobileViews[k]?.reload()
        layout.open(k)
        terminalHasKeyboard = false
    }

    private(set) var browserViews: [String: BrowserModel] = [:]
    /// Every machine's claude.ai artifacts (Artifacts+Store.swift).
    @Published var artifactShelf = ArtifactShelf()
    /// Every machine's mail between agents (Mail+Store.swift).
    @Published var mailBook = MailBook()
    /// A publish said in the window's corner, with Open.
    @Published var artifactToast: ArtifactToast?
    /// Whether Conch's browser holds a claude.ai sign-in, as last looked;
    /// nil before the first look.
    @Published var claudeSignedIn: Bool?
    private var blankBrowsers = 0
    /// Browser panes' tabs as saved, by pane, taken by each pane the first
    /// time it is shown.
    var savedBrowsers: [String: SavedBrowser] = [:]

    /// A pane's browser, to draw; nil for a pane that has been closed.
    func browser(for k: String) -> BrowserModel? {
        if let m = browserViews[k] { return m }
        guard mayMakeBrowser(k, in: layout, windowClosed: windowClosed) else { return nil }
        let m = BrowserModel(key: k, store: self, saved: savedBrowsers.removeValue(forKey: k))
        browserViews[k] = m
        return m
    }

    /// Shuts down every browser whose pane was closed, however it was.
    private func endClosedBrowsers() {
        for k in browsersClosed(made: Set(browserViews.keys), layouts: [layout] + Array(parkedTabs.values)) {
            browserViews.removeValue(forKey: k)?.shutdown()
        }
    }

    /// The window is gone for good: so are its browsers.
    func endBrowsers() {
        for m in browserViews.values { m.shutdown() }
        browserViews = [:]
    }

    /// Every browser pane's tabs, for saving.
    var browserTabs: [String: BrowserTabs] { browserViews.mapValues(\.tabs) }

    /// A browser tab moved out to a pane of its own beside its browser —
    /// a tab of its own in a workbench, which has one browser — with its
    /// page and history.
    func browserTabToOwnPane(from k: String, tab: BrowserTab, page: BrowserPage?) {
        blankBrowsers += 1
        let n = browserKey("about:blank#\(blankBrowsers)")
        let m = BrowserModel(key: n, store: self, moving: tab, page: page)
        browserViews[n] = m
        if let i = layout.tab(showing: k), layout.tabs[i].benchAgent == nil {
            layout.focus(k)
            layout.split(.horizontal, with: n)
        } else {
            layout.open(n)
        }
        m.showActive()
    }

    /// A page in a tab of its own beside the agents; nil for an empty one
    /// to type an address into. A page already open is shown, not opened twice.
    /// Puts tab `from` beside (or below) tab `into`, in one tab.
    func joinTab(_ from: Int, into: Int, _ axis: SplitNode.Axis) {
        layout.join(from, into: into, axis)
        if let f = layout.focused, parseBrowserKey(f) != nil { terminalHasKeyboard = false } else { focusTerminal() }
    }

    /// A browser in a tab of its own, or with `split` beside the focused
    /// pane — an agent on one side, its page on the other.
    func openBrowser(_ url: String?, split: SplitNode.Axis? = nil) {
        let k: String
        if let url {
            k = browserKey(url)
        } else {
            blankBrowsers += 1
            k = browserKey("about:blank#\(blankBrowsers)")
        }
        // Into a workbench a browser goes as one of its parts — a plain
        // split there was taken for its terminal, and could not be shown,
        // hidden or closed from the workbench's bar.
        if split != nil, layout.current?.benchAgent != nil, layout.addBenchBrowser(k, chat: offersChat) {
            terminalHasKeyboard = false
            return
        }
        if let split, layout.focused != k { layout.split(split, with: k) } else { layout.open(k) }
        terminalHasKeyboard = false
    }

    /// The workbench's Browser switch: shows or hides its browser, or opens
    /// one — on the agent's dev server when it listens on a port.
    func toggleBenchBrowser() {
        guard let parts = layout.benchParts(layout.active) else { return }
        if let b = parts.browser {
            layout.toggleHidden(b)
            return
        }
        let port = pane(parts.agent)?.listening?.first
        openBrowser(port.map { "http://localhost:\($0)" }, split: .horizontal)
    }

    /// Closes a browser: out of its workbench, or its split or tab.
    func closeBrowser(_ k: String) {
        if let i = layout.tab(showing: k), layout.tabs[i].benchAgent != nil {
            layout.select(i)
            layout.removeBenchBrowser(chat: offersChat)
        } else {
            layout.close(k)
        }
        browserViews.removeValue(forKey: k)?.shutdown()
    }

    /// A browser out of a workbench or split, in a tab of its own.
    func browserToItsOwnTab(_ k: String) {
        guard let i = layout.tab(showing: k), layout.tabs[i].root.panes.count > 1 else { return }
        if layout.tabs[i].benchAgent != nil {
            layout.select(i)
            layout.removeBenchBrowser(chat: offersChat)
        } else {
            layout.close(k)
        }
        layout.open(k)
    }

    /// Each task's brief being edited, by machine and folder: kept here so
    /// the edits outlive the page that shows them.
    private(set) var briefs: [String: TaskBriefModel] = [:]

    func brief(machine: String, task: GroupTask) -> TaskBriefModel {
        let k = key(machine, task.folder)
        if let b = briefs[k] { return b }
        let b = TaskBriefModel(machine: machine, folder: task.folder, branch: task.branch, store: self)
        briefs[k] = b
        return b
    }

    /// Everything with edits not saved — files open in Files tabs and
    /// workbenches, tasks' briefs — for the question asked before quitting.
    func unsaved() -> [Unsaved] {
        var out = fileViews.keys.sorted().flatMap { fileViews[$0]!.unsaved() }
        for k in briefs.keys.sorted() {
            guard let b = briefs[k], b.draft.dirty else { continue }
            out.append(Unsaved(name: "the brief of \(b.branch)") { [weak b] in await b?.save() ?? true })
        }
        return out
    }

    /// The Files tab in front, if that is what is focused.
    var focusedFiles: FilesModel? {
        guard let k = layout.focused, parseFilesKey(k) != nil else { return nil }
        return fileViews[k]
    }

    func files(for k: String) -> FilesModel {
        if let m = fileViews[k] { return m }
        let m = FilesModel(key: k, store: self)
        fileViews[k] = m
        return m
    }

    /// A project's files, in a tab of their own — what the Files row opens.
    /// A tab opened again reads again.
    func openFiles(project pk: String) {
        let (m, pid) = unkey(pk)
        let k = filesKey(m, pid)
        if let v = fileViews[k] { v.load() }
        layout.open(k)
        terminalHasKeyboard = false
    }

    func sessions(for k: String) -> SessionsModel {
        if let m = sessionViews[k] { return m }
        let m = SessionsModel(key: k, store: self)
        sessionViews[k] = m
        return m
    }

    func commits(for k: String) -> CommitsModel {
        if let m = commitViews[k] { return m }
        let m = CommitsModel(key: k, store: self)
        commitViews[k] = m
        return m
    }

    /// A project's commit graph, in a tab of its own; from a branch's menu,
    /// at that branch's newest commit.
    func openCommits(project pk: String, branch: String? = nil) {
        let (m, pid) = unkey(pk)
        let k = commitsKey(m, pid)
        // A new one reads as it is made, and takes the branch when its
        // reply comes; one kept from before (its tab closed, or open) reads
        // again, or a graph reopened after a commit showed the old history.
        let fresh = commitViews[k] == nil
        let model = commits(for: k)
        model.focusBranch = branch
        if !fresh { model.refresh() } // and ask GitHub: a new one does as it is made
        layout.open(k)
        terminalHasKeyboard = false
    }

    /// A project's saved conversations, in a tab of their own — what the
    /// Sessions row opens, rather than the TUI.
    func openSessions(project pk: String) {
        let (m, pid) = unkey(pk)
        let k = sessionsKey(m, pid)
        if layout.tab(showing: k) != nil { sessionViews[k]?.load() }
        recountSessions(pk, after: 0)
        layout.open(k)
        terminalHasKeyboard = false
    }

    /// A branch's changes, in a tab of their own — what a click on a branch
    /// opens, as in the TUI.
    func openChanges(project pk: String, branch: String) {
        let (m, pid) = unkey(pk)
        let k = changesKey(m, pid, branch)
        // One kept from before is not made again, so it asks here: its pull
        // request as GitHub has it now, not at the server's next turn.
        if changeViews[k] != nil { refreshProject(machine: m, project: pid) }
        layout.open(k)
        terminalHasKeyboard = false
    }

    func focus(_ k: String) {
        if layout.focused != k { layout.focus(k) }
    }

    /// The keyboard to the focused split: its terminal, or — a browser
    /// beside an agent — its page, which takes it from the terminal, so a
    /// key typed after moving between splits goes where the eye is.
    func focusTerminal() {
        guard let p = layout.focused else { return }
        if !leafHasTerminal(p) { terminalHasKeyboard = false }
        // A terminal already in the window takes the keyboard now, in this
        // state change; only one that is not there yet — just made, or in
        // a tab being switched to — waits for the next turn.
        if let v = terminals[p]?.view, let w = v.window, w.makeFirstResponder(v) {
            terminalHasKeyboard = true
            return
        }
        DispatchQueue.main.async {
            if let v = self.terminals[p]?.view, v.window?.makeFirstResponder(v) == true { self.terminalHasKeyboard = true }
            if parseBrowserKey(p) != nil, let w = self.browserViews[p]?.web, let win = w.window, win.firstResponder !== w,
               self.browserViews[p]?.chromeEditing != true {
                win.makeFirstResponder(w)
            }
        }
    }

    /// A split taken out to a tab of its own, keeping what it shows.
    func detachSplit(_ k: String) {
        layout.detach(k)
        focusTerminal()
    }

    /// Tab i put beside pane: one pane alone goes into a split next to
    /// that pane; a tab of splits joins the pane's tab whole.
    func moveTab(_ i: Int, beside pane: String, _ axis: SplitNode.Axis = .horizontal, before: Bool = false) {
        guard layout.tabs.indices.contains(i) else { return }
        if case .leaf = layout.tabs[i].root {
            layout.moveTab(i, beside: pane, axis, before: before)
        } else if let into = layout.tab(showing: pane), layout.canJoin(i, into: into) {
            layout.join(i, into: into, axis)
        }
        focusTerminal()
    }

    /// A new shell where the focused pane is — its machine and its folder,
    /// so its project — in a split beside it or a tab of its own.
    func newTerminal(split axis: SplitNode.Axis?) {
        let from = layout.focused
        let at = terminalPlace(focused: from, tab: layout.current?.root.panes ?? [], agent: layout.current?.benchAgent, window: projectScope)
        let machine = at.machine
        guard let c = conns[machine] else {
            error = "Could not open a terminal: \(label(machine)) is not connected"
            return
        }
        struct Create: Encodable { var cwd: String?; var cols: Int?; var rows: Int? }
        // Made at the size it will be shown at, so the shell never starts
        // at the server's default and is resized as the window shows it.
        let size = newPaneSize(split: axis)
        let cwd = at.pane.flatMap { pane($0)?.cwd }
            ?? at.dir
            ?? from.flatMap { changeViews[$0]?.changes?.worktree } // the branch's checkout, not the project's
            ?? at.project.flatMap { snapshots[machine]?.project($0)?.path }
        Task {
            do {
                let p = try await c.call("pane.create", Create(cwd: cwd, cols: size?.cols, rows: size?.rows), as: PaneInfo.self)
                snapshots[machine, default: Snapshot()].upsert(p)
                joinWorkspace(machine: machine, pane: p)
                let k = key(machine, p.id)
                if let axis { layout.split(axis, with: k) } else { layout.open(k) }
                focusTerminal()
            } catch {
                self.error = "\(error)"
            }
        }
    }

    /// Closes the focused split. The pane keeps running — it is in the
    /// sidebar to open again — since a window closing is not a reason to
    /// stop an agent.
    func closeSplit() {
        guard let p = layout.focused else { return }
        // Closing a split hides a pane, never ends it (closePane does,
        // after asking) — said for an agent, which goes on working out of
        // sight, as the TUI would have asked before ending it.
        if let pi = pane(p), pi.agent != nil, pi.running {
            say("\(pi.displayName) keeps running: open it again from the sidebar", .info)
        }
        layout.close(p)
        terminals.removeValue(forKey: p)?.stop()
        changeViews.removeValue(forKey: p)
        browserViews.removeValue(forKey: p)?.shutdown() // its pages go quiet
        focusTerminal()
    }

    /// Closes every split of the tab on screen — the TUI's ctrl+b &. As a
    /// split closing, its panes keep running, in the sidebar to open again.
    func closeTab() {
        guard let t = layout.current else { return }
        let agents = t.root.panes.compactMap { pane($0) }.filter { $0.agent != nil && $0.running }
        if !agents.isEmpty {
            say(agents.count == 1 ? "\(agents[0].displayName) keeps running: open it again from the sidebar"
                                  : "\(agents.count) agents keep running: open them again from the sidebar", .info)
        }
        for p in t.root.panes {
            layout.close(p)
            terminals.removeValue(forKey: p)?.stop()
            changeViews.removeValue(forKey: p)
        }
        focusTerminal()
    }

    /// The next agent waiting for you, on any machine: waiting ones first,
    /// then the ones that finished, each machine in the sidebar's order.
    /// The done count clicked: the next finished agent in the workspace,
    /// on any machine, round again at the end.
    func nextDone() {
        var order: [String] = []
        for m in machines {
            var seen: Set<String> = []
            var next = snapshots[m.id]?.nextDone(after: nil, in: ws, machine: m.id)
            while let n = next, !seen.contains(n) {
                seen.insert(n)
                order.append(key(m.id, n))
                next = snapshots[m.id]?.nextDone(after: n, in: ws, machine: m.id)
            }
        }
        guard !order.isEmpty else { return }
        let i = layout.focused.flatMap { order.firstIndex(of: $0) }.map { ($0 + 1) % order.count } ?? 0
        open(order[i])
    }

    func nextWaiting() {
        var order: [String] = []
        for m in machines {
            var seen: Set<String> = []
            var next = snapshots[m.id]?.nextAttention(after: nil, in: ws, machine: m.id)
            while let n = next, !seen.contains(n) {
                seen.insert(n)
                order.append(key(m.id, n))
                next = snapshots[m.id]?.nextAttention(after: n, in: ws, machine: m.id)
            }
        }
        guard !order.isEmpty else { return }
        let i = layout.focused.flatMap { order.firstIndex(of: $0) }.map { ($0 + 1) % order.count } ?? 0
        open(order[i])
    }

    /// Worktrees a terminal is being started in, so a second click while
    /// the first is on its way does not start another.
    private var starting: Set<String> = []

    func openBranch(project pk: String, name: String) {
        let (m, pid) = unkey(pk)
        guard let snap = snapshots[m] else { return }
        // Its agent, or a terminal already in its worktree; only failing
        // both, a new terminal there — for a branch that has a worktree.
        if let p = snap.paneFor(branch: name, project: pid) {
            open(key(m, p))
            return
        }
        guard let pr = snap.project(pid) else { return }
        guard let wt = pr.worktrees?.first(where: { $0.branch == name }) else {
            // Checked out nowhere: a worktree for it, then the terminal.
            checkOut(project: pk, branch: name, then: .terminal)
            return
        }
        guard let c = conns[m], !starting.contains(key(m, wt.path)) else { return }
        struct Create: Encodable { var cwd: String }
        starting.insert(key(m, wt.path))
        Task {
            defer { starting.remove(key(m, wt.path)) }
            if let p = try? await c.call("pane.create", Create(cwd: wt.path), as: PaneInfo.self) {
                added(machine: m, pane: p)
                open(key(m, p.id))
            }
        }
    }

    /// Branches being checked out, so a second click does not make a
    /// second worktree while the first is on its way.
    private var checkingOut: Set<String> = []

    /// Gives a branch checked out nowhere a worktree of its own — the
    /// branch as it is, nothing reset — then starts an agent or a terminal
    /// in it, or hands its path to done. Without a worktree an old branch
    /// could be looked at in its git tab and nowhere else: Files could not
    /// show it and nothing could be started on it.
    func checkOut(project pk: String, branch: String, then: CheckOutThen, agent: String? = nil, done: ((String) -> Void)? = nil) {
        let (m, pid) = unkey(pk)
        guard let c = conns[m], !checkingOut.contains(key(pk, branch)) else { return }
        checkingOut.insert(key(pk, branch))
        struct W: Encodable { var project_id: String; var branch: String }
        struct R: Decodable { var path: String }
        Task {
            defer { checkingOut.remove(key(pk, branch)) }
            do {
                let wt = try await c.call("worktree.add", W(project_id: pid, branch: branch), as: R.self)
                say("Checked out \(branch) in a worktree of its own")
                refreshProject(machine: m, project: pid)
                switch then {
                case .agent: newPane(machine: m, cwd: wt.path, inProject: true, agent: agent ?? startable(on: m).first?.name)
                case .terminal: newPane(machine: m, cwd: wt.path, inProject: true, agent: nil)
                case .nothing: break
                }
                done?(wt.path)
            } catch {
                self.error = "Could not check out \(branch): \(error)"
            }
        }
    }

    func openProject(_ pk: String) {
        let (m, pid) = unkey(pk)
        guard let snap = snapshots[m] else { return }
        if let p = snap.panes.first(where: { $0.projectID == pid && $0.agent != nil }) ?? snap.panes.first(where: { $0.projectID == pid }) {
            open(key(m, p.id))
        }
    }

    func run(_ action: PaletteAction) {
        paletteOpen = false
        switch action {
        case .file(let m, let root, let path): edit(machine: m, root: root, path: path)
        case .pane(let p): open(p)
        case .project(let id): openProject(id)
        case .branch(let pr, let name): openChanges(project: pr, branch: name)
        case .command(let id): command(id)
        case .artifact(_, let url): openArtifact(url)
        }
    }

    func command(_ id: String) {
        switch id {
        case let b where b.hasPrefix("browser:"): browserCommand(String(b.dropFirst("browser:".count)))
        case "focusSidebar": focusSidebar()
        case "settings": openSettings()
        case "systemMonitor": openSystemMonitor()
        case "typingLatency": onOpenTypingLatency?()
        case "launchTime": onOpenLaunchTime?()
        case "tickets": openTickets()
        case "integrations": openIntegrations()
        case "addProject": addProject()
        case "sshToHost": sshToHost()
        case "addMachine": addMachine()
        case "newSandbox": newSandboxOpen = true
        case "newTask": newTaskHere()
        case "startAgent": startAgentHere()
        case "newTab": newTerminal(split: nil)
        case "splitRight": newTerminal(split: .horizontal)
        case "splitDown": newTerminal(split: .vertical)
        case "splitRightBrowser": openBrowser(nil, split: .horizontal)
        case "splitDownBrowser": openBrowser(nil, split: .vertical)
        case "splitRightAgent": startAgentHere(split: .horizontal)
        case "splitDownAgent": startAgentHere(split: .vertical)
        case "closeSplit": closeSplit()
        case "nextWaiting": nextWaiting()
        case "activity": activityOpen.toggle()
        case "copyMode": toggleCopyMode()
        case "chatTerminal": flipChatTerminal()
        case "find": if let f = focusedFiles { f.findInFile(replace: false) } else if let c = focusedChat { c.findOpen = true } else { openFind() }
        case "replaceInFile": if let f = focusedFiles { f.findInFile(replace: true) } else { NSSound.beep() }
        case "goToFile": if let f = focusedFiles { f.quickOpen = true } else { NSSound.beep() }
        case "searchFiles":
            if let f = focusedFiles {
                f.side = .search
                f.search.focus &+= 1
            } else { NSSound.beep() }
        case "editWithAgent": if let f = focusedFiles { f.showAgentPanel() } else { NSSound.beep() }
        case "shortcuts": helpOpen = true
        case "welcome": welcomeOpen = true
        case "doctor": doctorOpen = true
        case "skillsSettings": openSkillsSettings("local")
        case "findOlder": if let c = focusedChat { c.findNext(back: true) } else { findNext(back: true) }
        case "findNewer": if let c = focusedChat { c.findNext(back: false) } else { findNext(back: false) }
        case "zoomSplit": layout.toggleZoom(); focusTerminal()
        case "splitLeft": if layout.move(.left) { focusTerminal() }
        case "splitRightward": if layout.move(.right) { focusTerminal() }
        case "splitAbove": if layout.move(.up) { focusTerminal() }
        case "splitBelow": if layout.move(.down) { focusTerminal() }
        case "nextTab": layout.step(1); focusTerminal()
        case "previousTab": layout.step(-1); focusTerminal()
        case "toggleSidebar": sidebarVisible.toggle()
        case "workbench": workbenchForFocused()
        case let b where b.hasPrefix("bench:"):
            let l = BenchLayout(setting: String(b.dropFirst(6)))
            // The workbench on screen rearranged; else the focused agent's
            // opened in it.
            if layout.current?.benchAgent != nil { setBench(l) } else {
                benchLayout = l
                workbenchForFocused()
            }
        case "newBrowser": openBrowser(nil)
        case "artifacts": showArtifacts()
        case "mail": showMail()
        case "artifactsAll": showArtifacts(scope: .machine)
        case "closeWorkspace":
            if workspace > 0 { closeWorkspace(workspace) } else { say("The first workspace stays: it holds what no other has", .info) }
        case "biggerFont": stepFontSize(bigger: true)
        case "smallerFont": stepFontSize(bigger: false)
        case "defaultFont": stepFontSize(bigger: nil)
        case "biggerText": stepTextSize(bigger: true)
        case "smallerText": stepTextSize(bigger: false)
        case "defaultText": stepTextSize(bigger: nil)
        case "openTUI": openTUI()
        case "checkForUpdates": updater.check(manual: true, from: self)
        case "rollBackUpdate": updater.rollBack()
        case "scratch": toggleScratch()
        case "floatPane": floatPane()
        // The scratch layer's names from before any pane floated.
        case "dockFloat", "dockScratch": dockFloat()
        case "floatTab", "scratchTab": floatToTab()
        case "hideFloat": hideFloat()
        default: break
        }
    }

    /// conch's own interface, for what this window does not have yet —
    /// settings, sessions, the git panel: `conch app`, its own window.
    func openTUI() {
        guard let b = binary else { return }
        Task { _ = try? await runConch(b, ["app"]) }
    }

    // MARK: starting agents and tasks, and a row's menu

    /// A row's right-click menu (ConchKit's Snapshot.menu).
    func menu(for node: TreeNode) -> [RowMenuItem] {
        guard let m = node.machine else { return [] }
        let online = machines.first { $0.id == m }?.online ?? false
        let s = snapshots[m] ?? Snapshot()
        var items = s.menu(for: node, machine: m, machineOnline: online, label: refLabel(m), among: catalog,
                           folders: folders, savedHosts: m == "local" ? savedHosts : [], canGroup: canGroup(m),
                           canGroupTask: conns[m]?.hello?.capabilities?.contains("group.task.v1") == true,
                           offerCloud: offersCloud, mobile: m == "local" ? mobileProjectIDs : [],
                           teams: teams, canTeam: conns[m]?.hello?.capabilities?.contains("pane.team.v1") == true,
                           integrations: conns[m]?.hello?.capabilities?.contains("integration.detect.v1") == true,
                           in: ws)
        // An agent's Switch Account ▸, where its server can move it.
        if case .agent(let k) = node.kind, let p = pane(k), p.agent?.name == "claude", p.running, canMoveAgents(on: m) {
            let ranks = accountRanks[m + "|claude"] ?? []
            if ranks.isEmpty { loadRanks(on: m, agent: "claude", fresh: 30) }
            let at = (items.firstIndex { $0.title == "Team" } ?? items.firstIndex { $0.title == "Rename…" }).map { $0 + 1 } ?? items.count
            items.insert(switchAccountMenu(pane: k, agent: "claude", on: p.account, ranks: ranks, movedFrom: p.movedFrom), at: min(at, items.count))
        }
        // Its Switch Agent ▸, beside Switch Account where that is there.
        if case .agent(let k) = node.kind, let sw = switchMenu(for: k) {
            let at = (items.firstIndex { $0.title == "Switch Account" } ?? items.firstIndex { $0.title == "Team" } ?? items.firstIndex { $0.title == "Rename…" })
                .map { $0 + 1 } ?? items.count
            if (agentStatus[m] ?? []).isEmpty { checkAgents(on: m) }
            items.insert(sw, at: min(at, items.count))
        }
        // A Claude agent's Artifacts ▸: what it published, newest first.
        if case .agent(let k) = node.kind, pane(k)?.agent?.name == "claude", listsArtifacts(m) {
            let mine = artifactsShown(artifactShelf.list(m), scope: .agent, pane: unkey(k).id, project: nil)
            let at = items.firstIndex { $0.title == "Open Workbench" }.map { $0 + 1 } ?? min(2, items.count)
            items.insert(artifactsMenu(pane: k, artifacts: mine), at: min(at, items.count))
        }
        // An agent in a project: its project's Mail tab, with its held count.
        if case .agent(let k) = node.kind, pane(k)?.projectID != nil, sendsMail(m) {
            let n = mailBook.held(m, pane: unkey(k).id)
            let at = (items.firstIndex { $0.title == "Artifacts" } ?? items.firstIndex { $0.title == "Open Workbench" }).map { $0 + 1 } ?? min(2, items.count)
            items.insert(RowMenuItem(n > 0 ? "Mail (\(n) held)" : "Mail", .mail(pane: k)), at: min(at, items.count))
        }
        // The machines this workspace does not list, to bring one here.
        if case .machine = node.kind, workspaces.count > 1, !hiddenMachines.isEmpty,
           let at = items.firstIndex(where: { $0.action == .newSandbox }) {
            items.insert(RowMenuItem("Machine Already in conch", .divider,
                                     children: hiddenMachines.map { RowMenuItem($0.label, .bringMachine($0.id)) }), at: at + 1)
        }
        // A sandbox's own: start, stop, delete, what it cost.
        if case .machine = node.kind, let link = machines.first(where: { $0.id == m }), link.sandbox {
            items += sandboxMenu(machine: m, running: link.online, capabilities: link.provider.flatMap { sandboxCaps[$0] })
        }
        if case .machine = node.kind, let link = machines.first(where: { $0.id == m }), link.cloud {
            items += cloudMachineMenu(machine: m, online: link.online)
        }
        // The actions of your own that belong on this kind of row.
        if online, let (place, _) = s.actionPlace(node, machine: m, home: conns[m]?.hello?.home) {
            let mine = actions.filter { $0.offers(place) }
            if !mine.isEmpty { items += [RowMenuItem("", .divider)] + mine.map { RowMenuItem($0.name, .runAction($0.name)) } }
        }
        return items
    }

    /// config.toml's [[actions]], read with the theme.
    @Published private(set) var actions: [CustomAction] = []
    /// config.toml's [[teams]] (Teams.swift), read with it.
    @Published private(set) var teams: [AgentTeam] = []
    /// Panes an action with keep runs in: left open when they exit, so
    /// what the command printed can be read.
    private var keptPanes: Set<String> = []

    /// Runs an action where a row is, in a terminal of its own, as the TUI
    /// does: `sh -lc RUN` in the row's folder with conch's names for it.
    func runCustomAction(_ name: String, on node: TreeNode) {
        guard let a = actions.first(where: { $0.name == name }), let m = node.machine, let c = conns[m],
              let (_, at) = snapshots[m]?.actionPlace(node, machine: m, home: c.hello?.home) else { return }
        guard let dir = at.dir, !dir.isEmpty else {
            say(at.branch.isEmpty ? "Nothing here to run \(a.name) in" : "\(at.branch) has no worktree to run in: open a terminal on it first", .err)
            return
        }
        struct Create: Encodable {
            var name: String
            var cwd: String
            var command: [String]
            var env: [String]
            var no_project: Bool?
            var cols: Int?
            var rows: Int?
        }
        let size = newPaneSize()
        let params = Create(name: a.name + " · " + at.label, cwd: dir, command: ["/bin/sh", "-lc", a.run],
                            env: at.env.sorted { $0.key < $1.key }.map { "\($0.key)=\($0.value)" }, no_project: at.loose ? true : nil,
                            cols: size?.cols, rows: size?.rows)
        Task {
            do {
                let p = try await c.call("pane.create", params, as: PaneInfo.self)
                if a.keep { keptPanes.insert(key(m, p.id)) }
                snapshots[m, default: Snapshot()].upsert(p)
                joinWorkspace(machine: m, pane: p)
                layout.open(key(m, p.id))
                focusTerminal()
            } catch {
                say("Could not run \(a.name): \(error)", .err)
            }
        }
    }

    /// The agents to offer on a machine: those installed there, else the
    /// supported ones by name, so the menu is never empty while the list
    /// is still being asked for.
    func rowButtons(for node: TreeNode) -> RowButtons? {
        guard let m = node.machine else { return nil }
        let online = machines.first { $0.id == m }?.online ?? false
        return (snapshots[m] ?? Snapshot()).rowButtons(for: node, machine: m, machineOnline: online)
    }

    func startable(on machine: String) -> [AgentAvailability] {
        let have = agents[machine] ?? []
        return have.isEmpty ? ["claude", "codex", "gemini", "opencode", "devin"].map { AgentAvailability(name: $0) } : have
    }

    func perform(_ a: RowAction, on node: TreeNode, agent: String? = nil) {
        switch a {
        case .open, .divider: activate(node)
        case .artifacts(let k): showArtifacts(pane: k)
        case .mail(let k):
            if let pid = pane(k)?.projectID { openMail(machine: unkey(k).machine, project: pid) }
        case .openArtifact(let k, let url): openArtifact(url, pane: k)
        case .rename(let k): renamePane(k)
        case .setTeam(let k, let t): setTeam(k, t)
        case .moveAgent(let k, let acct): askMove(k, to: acct)
        case .switchAgent(let k, let to): askSwitch(k, to: to)
        case .cancelSwitch(let k): cancelSwitch(k)
        case .disabled: break
        case .newTeam(let k): newTeam(k)
        case .showTogether(let keys, let name): showTogether(keys, name: name)
        case .renameTeam(let name): renameTeam(name)
        case .deleteTeam(let name): deleteTeam(name)
        case .prompt(let k): promptAgent(k)
        case .workbench(let k): openWorkbench(k)
        case .close(let k): closePane(k)
        case .startAgent(let m, let cwd, let inProject):
            newPane(machine: m, cwd: cwd, inProject: inProject, agent: agent ?? startable(on: m).first?.name)
        case .startTeamAgent(let pk, let team):
            let (m, id) = unkey(pk)
            guard let pr = snapshots[m]?.project(id) else { return }
            newPane(machine: m, cwd: pr.path, inProject: true, agent: agent ?? startable(on: m).first?.name) { [weak self] p in
                self?.setTeam(key(m, p.id), team)
            }
        case .newTerminal(let m, let cwd, let inProject): newPane(machine: m, cwd: cwd, inProject: inProject, agent: nil)
        case .changes(let pr, let b): openChanges(project: pr, branch: b)
        case .checkOut(let pr, let b, let then):
            checkOut(project: pr, branch: b, then: then, agent: then == .agent ? (agent ?? startable(on: unkey(pr).machine).first?.name) : nil)
        case .commits(let pr, let b): openCommits(project: pr, branch: b)
        case .newTask(let pr): newTask(project: pr)
        case .gitInit(let pr): gitInitProject(pr)
        case .openWindow(let pr): AppWindows.shared.openWindow(project: pr, from: self)
        case .copy(let text):
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(text, forType: .string)
            say("Copied \(text.count > 60 ? String(text.prefix(57)) + "…" : text)")
        case .reveal(let path): NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
        case .addProject(let m): addProject(on: m)
        case .sshToHost: sshToHost()
        case .addMachine: addMachine()
        case .bringMachine(let id): bringMachine(id)
        case .newSandbox: newSandboxOpen = true
        case .reconnect(let m): reconnect(m)
        case .reloadServer(let m): reloadServer(m)
        case .upgrade(let m): upgrade(m)
        case .removeMachine(let m): removeMachine(m)
        case .skillsSettings(let m): openSkillsSettings(m)
        case .openURL(let s): if let u = openableURL(s) { NSWorkspace.shared.open(u) }
        case .removeWorktree(let pk, let path): removeWorktree(project: pk, path: path)
        case .removeProject(let pk): removeProject(pk)
        case .moveProject(let pk): moveProjectTarget = MoveProjectTarget(id: pk)
        case .moveToCloud(let pk):
            moveProjectTarget = MoveProjectTarget(id: pk, cloud: true)
            refreshCloud()
        case .deleteBranch(let pk, let b): deleteBranch(project: pk, branch: b)
        case .monitor(let k, let quiet): toggleMonitor(k, quiet: quiet)
        case .broadcast(let scope): startBroadcast(scope, title: node.title)
        case .runAction(let name): runCustomAction(name, on: node)
        case .connectHost(let h): connectSaved(h)
        case .sandbox(let m, let verb): sandbox(m, verb)
        case .cloud(let m, let verb): cloudVerb(m, verb)
        case .mobilePreview(let pk): openMobilePreview(project: pk)
        case .integrations(let pk): onOpenProjectIntegrations?(pk)
        case .agentSetup(let pk, let dir):
            let (m, pid) = unkey(pk)
            let k = setupKey(m, pid, dir: dir)
            setupViews[k]?.load()
            layout.open(k)
            terminalHasKeyboard = false
        case .forgetHost(let h): saveHost(SavedHost(host: h), save: false)
        case .saveHost(let k):
            if let p = pane(k), let h = p.sshTarget { saveHost(SavedHost(host: h, args: p.sshArgs)) }
        case .newFolder(let m, let sec): newFolder(m, sec)
        case .renameFolder(let m, let sec, let name): renameFolder(m, sec, name)
        case .removeFolder(let m, let sec, let name): removeFolder(m, sec, name)
        case .moveToFolder(let item, let folder): move(item, to: folder)
        case .moveToNewFolder(let item): moveToNewFolder(item)
        case .anotherSession(let k): anotherSession(k)
        case .editHost(let h, let args): editHost(h, args)
        case .copyKey(let h, let args): copyKey(h, args)
        case .addAsMachine(let h): addAsMachine(h)
        case .redraw(let k): redraw(k)
        case .collapseProjects(let m): collapseProjects(m)
        case .newGroup(let m): newGroup(m)
        case .groupWith(let pk, let other): groupWith(pk, other)
        case .addToGroup(let pk, let g): addToGroup(pk, g)
        case .takeOutOfGroup(let pk, let g): takeOutOfGroup(pk, g)
        case .renameGroup(let m, let g): renameGroup(m, g)
        case .groupNotes(let m, let g): groupNotes(m, g)
        case .removeGroup(let m, let g): removeGroup(m, g)
        case .newGroupTask(let m, let g): newGroupTask(m, g)
        case .openGroupTask(let m, let g, let b): openTask(m, g, b)
        case .groupTaskPush(let m, let g, let b): groupTaskEach(m, g, b, pr: false)
        case .groupTaskPRs(let m, let g, let b): groupTaskEach(m, g, b, pr: true)
        case .removeGroupTask(let m, let g, let b): removeGroupTask(m, g, b)
        }
    }

    // MARK: projects, ssh hosts and machines

    /// Adds a project, as the TUI's a: on this computer a folder picked in
    /// the Finder's panel; on another machine a path typed in, since a Mac
    /// panel cannot browse it. Added from a workspace after the first, the
    /// project is put in it, as the TUI does.
    /// Add project…: a sheet to open a folder, clone a repository or make
    /// a new one (AddProjectSheet), for that machine.
    func addProject(on machine: String = "local") {
        // A cloud machine asleep is readied by the sheet itself — with
        // Conch Cloud offered; hidden, it is a machine to wake first.
        if offersCloud, conns[machine] == nil, let id = catalog.first(where: { $0.id == machine })?.cloudID {
            addProjectTarget = AddProjectTarget(id: machine, cloud: id)
            refreshCloud()
            return
        }
        guard conns[machine] != nil else {
            error = "\(label(machine)) is not connected"
            return
        }
        addProjectTarget = AddProjectTarget(id: machine)
    }

    /// The sheet's work: project.add, project.clone or project.create, then
    /// the project joins the workspace on screen. Throws what the server
    /// said, for the sheet to show.
    func addProject(machine: String, mode: AddProjectMode, path: String, url: String) async throws {
        guard let c = conns[machine] else { throw ConchError(code: "closed", message: "\(label(machine)) is not connected") }
        struct Add: Encodable { var path: String }
        struct Clone: Encodable { var url: String; var path: String }
        struct Create: Encodable { var path: String; var git: Bool }
        let info: ProjectInfo
        switch mode {
        case .folder: info = try await c.call("project.add", Add(path: path), as: ProjectInfo.self)
        case .clone: info = try await c.call("project.clone", Clone(url: url, path: path), as: ProjectInfo.self)
        case .create: info = try await c.call("project.create", Create(path: path, git: true), as: ProjectInfo.self)
        case .fromMac: throw ConchError(code: "move", message: "a project from this Mac is moved there, not added")
        }
        joinWorkspace(machine: machine, project: info.id)
        status = mode == .clone ? "Cloned and added \(info.name)" : "Added \(info.name)"
    }

    /// A project added from a workspace after the first joins it (ui.json).
    func joinWorkspace(machine: String, project id: String) {
        guard let w = homeWs, !w.first else { return }
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            let data = try Workspace.addingProject(Workspace.key(project: id, machine: machine), to: w.id, in: FileManager.default.contents(atPath: path))
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
            loadWorkspaces()
        } catch {
            self.error = "Could not put the project in this workspace: \(error)"
        }
    }

    /// A terminal here logged in to a host, as the TUI's H: `conch ssh`,
    /// which builds the session the TUI does.
    /// ui.json's saved ssh hosts, as the TUI keeps them.
    @Published private(set) var savedHosts: [SavedHost] = []

    /// A cloud machine woken or put to sleep; woken, it is connected to
    /// again, the bridge waiting while it comes up.
    func cloudVerb(_ m: String, _ verb: String) {
        guard let b = binary else { return }
        let label = machines.first { $0.id == m }?.label ?? m
        if verb == "rm" {
            let a = NSAlert()
            a.messageText = "Delete \(label) for good?"
            a.informativeText = "The cloud machine and its disk are destroyed: its projects, agents and terminals go with it, and work there that is not pushed is lost. Nothing brings it back."
            a.addButton(withTitle: "Delete")
            a.addButton(withTitle: "Cancel")
            a.buttons.first?.hasDestructiveAction = true
            guard a.runModal() == .alertFirstButtonReturn else { return }
            job("Deleting \(label)", done: "Deleted \(label)") {
                let id = self.catalog.first { $0.id == m }?.cloudID ?? m
                _ = try await runConch(b, cloudMachineArgs(verb: "rm", id: id))
                self.connect() // machines.json without it, and its connection gone
                self.refreshCloud()
            }
            return
        }
        job(verb == "wake" ? "Waking \(label)" : "Putting \(label) to sleep", done: verb == "wake" ? "\(label) is awake" : "\(label) is going to sleep") {
            let id = self.catalog.first { $0.id == m }?.cloudID ?? m
            _ = try await runConch(b, cloudMachineArgs(verb: verb, id: id))
            if verb == "wake" {
                self.setState(m, "connecting")
                await self.connect(m)
            }
            self.refreshCloud()
        }
    }

    /// A cloud machine readied for a project to go to: made (`conch cloud
    /// machine new -wait`) or woken, then connected to — the window's own
    /// connection, which a project added there goes through and a moved
    /// one is shown by. say is told each step as it starts. Answers the
    /// machine's id in machines.json.
    func readyCloud(_ pick: CloudPick, say: @escaping (CloudPrep) -> Void) async throws -> String {
        guard let b = binary else { throw ConchError(code: "conch", message: "no conch to reach Conch Cloud with") }
        let id: String, name: String
        switch pick {
        case .new(let n, let size):
            name = n
            say(.making(n))
            _ = try await runConch(b, ["cloud", "machine", "new", n, "-size", size, "-wait"])
            guard let m = try await readCloudMachines(b).first(where: { $0.name == n }) else {
                throw ConchError(code: "cloud", message: "\(n) was made, but Conch Cloud does not list it")
            }
            id = m.id
        case .existing(let cid):
            id = cid
            name = cloudMachines.first { $0.id == cid }?.name ?? cid
            if cloudPrep(pick, machines: cloudMachines).contains(.waking(name)) {
                say(.waking(name))
                _ = try await runConch(b, ["cloud", "machine", "wake", cid])
            }
        }
        say(.connecting(name))
        // conch's machines follow the account's at each ls: one just made
        // is in machines.json once that has run.
        if catalogMachine(forCloud: id, in: catalog) == nil {
            _ = try await readCloudMachines(b)
            connect() // machines.json read again, and the new machine reached
        }
        guard let m = catalogMachine(forCloud: id, in: catalog) else {
            throw ConchError(code: "cloud", message: "\(name) is not among conch's machines yet; try again in a moment")
        }
        // The bridge waits while it comes up, but not for ever: asked again
        // until it answers, for as long as a machine takes to wake.
        let deadline = Date().addingTimeInterval(300)
        while machines.first(where: { $0.id == m })?.online != true {
            if Date() > deadline {
                let why = machines.first { $0.id == m }?.why ?? ""
                throw ConchError(code: "cloud", message: "\(name) did not answer" + (why.isEmpty ? "" : ": \(why)"))
            }
            if conns[m] == nil, machines.first(where: { $0.id == m })?.state != "connecting" {
                await connect(m)
                if machines.first(where: { $0.id == m })?.online == true { break }
            }
            try await Task.sleep(nanoseconds: 2_000_000_000)
        }
        refreshCloud()
        return m
    }

    /// The account's cloud machines, read again (which also brings conch's
    /// machines.json up to date with them).
    private func readCloudMachines(_ b: String) async throws -> [CloudMachine] {
        let out = try await runConch(b, ["cloud", "machine", "ls", "-json"])
        let list = try conchDecoder().decode(CloudMachines.self, from: out).machines
        if list != cloudMachines { cloudMachines = list }
        return list
    }

    /// Reads the sizes a new cloud machine can be, once.
    func refreshCloudSizes() {
        guard cloudSignedIn, offersCloud, cloudSizes.isEmpty, let b = binary else { return }
        Task {
            guard let out = try? await runConch(b, ["cloud", "machine", "sizes", "-json"]),
                  let s = try? conchDecoder().decode(CloudSizes.self, from: out) else { return }
            cloudSizes = s.sizes
        }
    }

    /// A sandbox started, stopped or deleted (after asking), or what it has
    /// cost shown — conch sandbox, which talks to its provider.
    func sandbox(_ m: String, _ verb: String) {
        guard let b = binary, let link = machines.first(where: { $0.id == m }), let p = link.provider else { return }
        let name = link.label
        if verb == "stop" || verb == "rm" {
            let a = NSAlert()
            a.messageText = verb == "rm" ? "Delete \(name) for good?" : "Stop \(name)?"
            a.informativeText = verb == "rm" ? "The sandbox and everything on it are deleted at \(p); nothing brings it back." : "Its agents and terminals stop with it. Starting it again brings the sandbox back, not what was running."
            a.addButton(withTitle: verb == "rm" ? "Delete" : "Stop")
            a.addButton(withTitle: "Cancel")
            if verb == "rm" { a.buttons.first?.hasDestructiveAction = true }
            guard a.runModal() == .alertFirstButtonReturn else { return }
        }
        let args = sandboxArgs(provider: p, verb: verb, machine: m)
        if verb == "usage" {
            job("Asking \(p) what \(name) cost") {
                let out = String(decoding: try await runConch(b, args), as: UTF8.self)
                let a = NSAlert()
                a.messageText = "What \(name) has cost"
                a.informativeText = out.trimmingCharacters(in: .whitespacesAndNewlines)
                a.runModal()
            }
            return
        }
        let doing = ["start": "Starting", "stop": "Stopping", "rm": "Deleting"][verb] ?? verb
        let did = ["start": "Started", "stop": "Stopped", "rm": "Deleted"][verb] ?? verb
        job("\(doing) \(name)", done: "\(did) \(name)") {
            _ = try await runConch(b, args)
            if verb == "start" { self.reconnect(m) } else { self.connect() }
        }
    }

    /// Logs in to a saved host again, with the options it was saved with.
    func connectSaved(_ host: String) {
        guard let b = binary, let h = savedHosts.first(where: { $0.host == host }) else { return }
        Task {
            do {
                let out = try await runConch(b, ["ssh", h.host] + h.args)
                let id = String(decoding: out, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
                guard !id.isEmpty else { return }
                layout.open(key("local", id))
                if let p = pane(key("local", id)) { joinWorkspace(machine: "local", pane: p) }
                focusTerminal()
            } catch {
                say("Could not connect to \(h.title): \(error)", .err)
            }
        }
    }

    /// Saves a host to log in to again (save) or forgets it, in ui.json,
    /// where the TUI lists it too.
    func saveHost(_ h: SavedHost, save: Bool = true) {
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            var data = try savingHost(h, save: save, in: FileManager.default.contents(atPath: path))
            if save { data = try joinHost(h.host, in: data) }
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        } catch {
            say("Could not \(save ? "save" : "forget") \(h.host): \(error)", .err)
            return
        }
        loadWorkspaces()
        say(save ? "Saved \(h.host): it stays under CLI to connect again" : "Forgot \(h.host)")
    }

    /// Another machine, as the TUI's M: `conch machine add` in a terminal of
    /// its own, so the install is watched; the machine shows in the sidebar
    /// when machines.json has it.
    func addMachine(target: String = "") {
        guard let b = binary, let c = conns["local"],
              let (host, label) = askTwo("Add a machine", info: "conch is installed there over ssh, and runs agents there that keep running when you close this.",
                                         first: ("SSH target", "user@host or a host alias"), second: ("Label", "optional, how the sidebar names it"),
                                         button: "Add", firstValue: target) else { return }
        let target = host.trimmingCharacters(in: .whitespaces)
        guard !target.isEmpty else { return }
        expectMachine()
        var command = [b, "machine", "add"]
        let l = label.trimmingCharacters(in: .whitespaces)
        if !l.isEmpty { command += ["-label", l] }
        command.append(target)
        struct Create: Encodable {
            var name: String
            var command: [String]
            var cwd: String
            var no_project: Bool
        }
        Task {
            do {
                let p = try await c.call("pane.create", Create(name: "machine add · " + target, command: command, cwd: NSHomeDirectory(), no_project: true), as: PaneInfo.self)
                snapshots["local", default: Snapshot()].upsert(p)
                joinWorkspace(machine: "local", pane: p)
                layout.open(key("local", p.id))
                focusTerminal()
            } catch {
                self.error = "\(error)"
            }
        }
    }

    /// Brings a pane on this Mac to the front: the agent adapting a
    /// provider, from the sheet that started it.
    func showLocalPane(_ id: String) {
        layout.open(key("local", id))
        focusTerminal()
    }

    /// New Sandbox…, the sheet that makes one (NewSandboxSheet).
    @Published var newSandboxOpen = false
    /// Sandboxes being set up from New Sandbox… (SandboxSetup+Store.swift),
    /// and the one its sheet shows; nil shows the form.
    @Published var sandboxSetups: [SandboxSetupRun] = []
    @Published var sandboxSheetRun: UUID?
    var setupTimer: Timer?

    /// conch run with args in a terminal of its own on this Mac, opened in
    /// a tab, so what it does — an install, a sandbox being made — is
    /// watched and its questions answered.
    func runCLIPane(name: String, args: [String]) {
        guard let b = binary, let c = conns["local"] else { return }
        struct Create: Encodable {
            var name: String
            var command: [String]
            var cwd: String
            var no_project: Bool
            var env: [String]?
        }
        let env = cliPaneEnv()
        Task {
            do {
                let p = try await c.call("pane.create", Create(name: name, command: [b] + args, cwd: NSHomeDirectory(), no_project: true,
                                                               env: env.isEmpty ? nil : env), as: PaneInfo.self)
                snapshots["local", default: Snapshot()].upsert(p)
                joinWorkspace(machine: "local", pane: p)
                layout.open(key("local", p.id))
                focusTerminal()
            } catch {
                self.error = "\(error)"
            }
        }
    }

    /// Two lines from a small dialog, or nil when cancelled.
    private func askTwo(_ title: String, info: String, first: (String, String), second: (String, String), button: String,
                        firstValue: String = "") -> (String, String)? {
        let a = NSAlert()
        a.messageText = title
        a.informativeText = info
        let box = NSStackView(frame: NSRect(x: 0, y: 0, width: 360, height: 110))
        box.orientation = .vertical
        box.alignment = .leading
        box.spacing = 6
        func field(_ label: String, _ hint: String) -> NSTextField {
            box.addArrangedSubview(NSTextField(labelWithString: label))
            let f = NSTextField(frame: NSRect(x: 0, y: 0, width: 360, height: 24))
            f.placeholderString = hint
            f.translatesAutoresizingMaskIntoConstraints = false
            f.widthAnchor.constraint(equalToConstant: 360).isActive = true
            box.addArrangedSubview(f)
            return f
        }
        let one = field(first.0, first.1), two = field(second.0, second.1)
        one.stringValue = firstValue
        a.accessoryView = box
        a.addButton(withTitle: button)
        a.addButton(withTitle: "Cancel")
        a.window.initialFirstResponder = one
        return a.runModal() == .alertFirstButtonReturn ? (one.stringValue, two.stringValue) : nil
    }

    /// What a click on the row does, for the menu's Open.
    func activate(_ node: TreeNode) {
        switch node.kind {
        case .agent(let id), .terminal(let id): open(id)
        case .groupTask(let m, let g, let b):
            if let p = groupTask(m, g, b)?.panes?.first(where: { pane(key(m, $0)) != nil }) { open(key(m, p)) }
        default: break
        }
    }

    /// A pane started from somewhere else (the Files tab's agent), into the
    /// sidebar and the workspace without being put in front.
    func added(machine: String, pane p: PaneInfo) {
        snapshots[machine, default: Snapshot()].upsert(p)
        joinWorkspace(machine: machine, pane: p)
    }

    /// Starts an agent (or, without one, a terminal) and shows it in a tab
    /// of its own, as the TUI's c and n do.
    func newPane(machine: String, cwd: String?, inProject: Bool, agent: String?, prompt: String? = nil,
                 split: SplitNode.Axis? = nil, started: ((PaneInfo) -> Void)? = nil) {
        guard let c = conns[machine] else { return }
        struct Create: Encodable {
            var agent: String?
            var prompt: String?
            var cwd: String?
            var no_project: Bool?
            var cols: Int?
            var rows: Int?
            var chat: Bool?
        }
        let size = newPaneSize(split: split)
        let beside = layout.focused // asked from here, though an install may take a while
        let flip = otherKind
        otherKind = false
        Task {
            if let agent, !(await readyAgent(agent, on: machine)) { return }
            let chat = agent.map { opensAsChat($0, on: machine, flip: flip) } ?? false
            do {
                let p = try await c.call("pane.create", Create(agent: agent, prompt: prompt, cwd: cwd, no_project: inProject ? nil : true,
                                                               cols: size?.cols, rows: size?.rows, chat: chat ? true : nil), as: PaneInfo.self)
                snapshots[machine, default: Snapshot()].upsert(p)
                joinWorkspace(machine: machine, pane: p)
                if let split { layout.split(split, with: key(machine, p.id), beside: beside) } else { layout.open(key(machine, p.id)) }
                focusTerminal()
                started?(p)
            } catch {
                self.error = "Could not start \(agent ?? "a terminal"): \(error)"
            }
        }
    }

    /// Whether agent can be started on machine, installing it first when
    /// the machine does not have it — a new cloud machine has none — with
    /// the status bar saying so. False when the start should not go on;
    /// why has been said.
    func readyAgent(_ agent: String, on machine: String) async -> Bool {
        guard let c = conns[machine] else { return false }
        // Seen installed at connect: nothing to ask.
        if agents[machine]?.contains(where: { $0.name == agent }) == true { return true }
        let status = (try? await c.call("agent.status", as: AgentStatusList.self))?.agents
        if let status { agents[machine] = status.filter(\.installed); agentStatus[machine] = status }
        let canInstall = c.hello?.capabilities?.contains("agent.install.v1") == true
        switch agentReadiness(agent, status: status, canInstall: canInstall, machineName: label(machine)) {
        case .start: return true
        case .missing(let why):
            say(why, .err)
            return false
        case .install: break
        }
        let title = status?.first { $0.name == agent }?.title ?? agent
        let what = agentInstallJob(title, machineName: label(machine))
        do {
            try await running(what) { try await installAgent(agent, title: title, on: machine, c) }
            say("\(title) installed on \(label(machine)); starting it")
            return true
        } catch {
            say("\(what) failed: \(error)", .err)
            return false
        }
    }

    /// Asks machine again which agents it has, for Settings → Agents.
    func checkAgents(on machine: String) {
        guard let c = conns[machine] else { return }
        Task {
            guard let a = try? await c.call("agent.status", as: AgentStatusList.self) else { return }
            // Only a change is published: an open row menu is drawn from
            // these, and asks for them while it is drawn.
            let all = a.agents ?? []
            if agentStatus[machine] != all {
                agents[machine] = all.filter(\.installed)
                agentStatus[machine] = all
                ACPMarks.note(all)
            }
        }
    }

    /// Whether machine's server installs agents (agent.install.v1).
    func installsAgents(on machine: String) -> Bool {
        conns[machine]?.hello?.capabilities?.contains("agent.install.v1") == true
    }

    /// Installs agent on machine from Settings: the status bar says so, and
    /// its terminal opens only when the installer failed.
    func install(agent: String, on machine: String) {
        guard let c = conns[machine] else { return }
        let k = key(machine, agent)
        guard !installingAgents.contains(k) else { return }
        let title = agentStatus[machine]?.first { $0.name == agent }?.title ?? agent
        let what = agentInstallJob(title, machineName: label(machine))
        installingAgents.insert(k)
        Task {
            defer { installingAgents.remove(k) }
            do {
                try await running(what) { try await installAgent(agent, title: title, on: machine, c) }
                say("\(title) installed on \(label(machine))")
            } catch {
                say("\(what) failed: \(error)", .err)
            }
        }
    }

    /// Runs agent's installer on machine in a pane of its own and waits for
    /// it to end. The pane is closed when it worked; when it did not it is
    /// kept and opened, since what the installer said is the explanation.
    private func installAgent(_ agent: String, title: String, on machine: String, _ c: Connection) async throws {
        struct P: Encodable { var agent: String; var cols: Int?; var rows: Int? }
        let size = newPaneSize()
        let p = try await c.call("agent.install", P(agent: agent, cols: size?.cols, rows: size?.rows), as: PaneInfo.self)
        let k = key(machine, p.id)
        keptPanes.insert(k) // a failure is read, not closed after launchWindow
        snapshots[machine, default: Snapshot()].upsert(p)
        let deadline = Date().addingTimeInterval(20 * 60)
        var code = 0
        while true {
            if let q = snapshots[machine]?.pane(p.id), q.state == "exited" { code = q.exitCode ?? 0; break }
            if snapshots[machine]?.pane(p.id) == nil {
                throw ConchError(code: "install", message: "its terminal was closed before it finished")
            }
            if Date() > deadline {
                joinWorkspace(machine: machine, pane: p)
                layout.open(k)
                throw ConchError(code: "install", message: "still running after 20 minutes; its terminal is open")
            }
            try await Task.sleep(nanoseconds: 500_000_000)
        }
        let status = (try? await c.call("agent.status", as: AgentStatusList.self))?.agents
        if let status { agents[machine] = status.filter(\.installed); agentStatus[machine] = status }
        // A machine that could not be asked is taken at the installer's word.
        let found = status?.first { $0.name == agent }?.installed ?? true
        if let why = agentInstallProblem(title, exitCode: code, found: found) {
            if let q = snapshots[machine]?.pane(p.id) {
                joinWorkspace(machine: machine, pane: q)
                layout.open(k)
            }
            throw ConchError(code: "install", message: why)
        }
        keptPanes.remove(k)
        try? await c.call("pane.close", PaneRefParams(id: p.id))
    }

    /// Opens the task sheet for a project (key(machine, project)), with
    /// the machine's first agent chosen.
    func newTask(project: String) {
        let (m, _) = unkey(project)
        taskDraft = TaskDraft(project: project, agent: startable(on: m).first?.name ?? "claude")
    }

    /// The task sheet's project when none was picked: the focused pane's,
    /// else the first project on this computer.
    func newTaskHere() {
        if let f = layout.focused, let p = pane(f), let pr = p.projectID {
            newTask(project: key(unkey(f).machine, pr))
        } else if let pk = Workspace.firstProject(in: ws, machines: machines.filter { $0.state.isEmpty }.map { (id: $0.id, snapshot: snapshots[$0.id] ?? Snapshot()) }) {
            newTask(project: pk)
        } else {
            error = "Add a project to this workspace first (conch project add PATH): a task needs one"
        }
    }

    /// Starts the machine's first agent where the focused pane is (its
    /// folder, in its project), else in this computer's home.
    func startAgentHere(split: SplitNode.Axis? = nil) {
        if let f = layout.focused, let p = pane(f) {
            let m = unkey(f).machine
            newPane(machine: m, cwd: p.cwd, inProject: p.projectID != nil, agent: startable(on: m).first?.name, split: split)
        } else {
            newPane(machine: "local", cwd: nil, inProject: false, agent: startable(on: "local").first?.name, split: split)
        }
    }

    /// Starts the task: a branch, a worktree and an agent given the prompt.
    /// A project's open issues, for the task sheet's picker; none from a
    /// server without project.issues.v1, or a project not on GitHub.
    func issues(for pk: String) async -> [IssueInfo] {
        let (m, pr) = unkey(pk)
        guard let c = conns[m], c.hello?.capabilities?.contains("project.issues.v1") == true else { return [] }
        struct P: Encodable { var project_id: String; var limit: Int }
        struct R: Decodable { var issues: [IssueInfo]? }
        return (try? await c.call("project.issues", P(project_id: pr, limit: 50), as: R.self))?.issues ?? []
    }

    /// A project's open Linear or Jira tickets, for the same picker; none
    /// from a server without tickets.v1, or a machine with no tracker set
    /// up — which is most, so its refusal is not shown.
    func tickets(for pk: String) async -> [TicketInfo] {
        let (m, pr) = unkey(pk)
        guard let c = conns[m], c.hello?.capabilities?.contains("tickets.v1") == true else { return [] }
        struct P: Encodable { var project_id: String; var limit: Int }
        return (try? await c.call("project.tickets", P(project_id: pr, limit: 50), as: TicketList.self))?.tickets ?? []
    }

    /// checked says a plain-folder project has been dealt with: made a git
    /// repository, or the person asked for the folder itself.
    func startTask(_ d: TaskDraft, checked: Bool = false) {
        let (m, pr) = unkey(d.project)
        guard let c = conns[m] else { return }
        guard checked else {
            whenBranchable(machine: m, projects: [pr], inFolder: { self.startTaskInFolder(d) }) { self.startTask(d, checked: true) }
            return
        }
        // A chat when the agent's new sessions are (Settings → Agents),
        // where its machine can start a task as one; said when it can't.
        let asChat = taskChat((agentStatus[m] ?? agents[m] ?? []).first { $0.name == d.agent },
                              capabilities: c.hello?.capabilities, machineName: label(m))
        if let why = asChat.why { say(why, .err) }
        // An issue, a ticket or a time other than now: `conch task`, which
        // reads the issue and the time's words the way the TUI does.
        if (d.issue ?? 0) > 0 || !d.ticket.isEmpty || !taskWhenArgs(d.when).isEmpty {
            guard let b = binary, let dir = snapshots[m]?.project(pr)?.path else { return }
            taskDraft = nil
            let args = onMachine(m, taskArgs(dir: dir, prompt: d.prompt, agent: d.agent, branch: d.branch, issue: d.issue, ticket: d.ticket, when: d.when, team: d.team, chat: asChat.chat))
            job(d.when.isEmpty ? "Starting the task" : "Scheduling the task") {
                let out = String(decoding: try await runConch(b, args), as: UTF8.self)
                let said = out.split(separator: "\n").last.map(String.init) ?? ""
                self.say(said.isEmpty ? "Task started" : said)
            }
            return
        }
        struct Params: Encodable {
            var project_id: String
            var prompt: String
            var agent: String?
            var branch: String?
            var base: String?
            var chat: Bool?
        }
        let branch = d.branch.trimmingCharacters(in: .whitespaces)
        taskDraft = nil
        Task {
            if !d.agent.isEmpty, !(await readyAgent(d.agent, on: m)) { return }
            do {
                let p = try await c.call("task.create", Params(project_id: pr, prompt: d.prompt, agent: d.agent,
                                                               branch: branch.isEmpty ? nil : branch,
                                                               base: d.base.isEmpty ? nil : d.base,
                                                               chat: asChat.chat ? true : nil), as: PaneInfo.self)
                snapshots[m, default: Snapshot()].upsert(p)
                joinWorkspace(machine: m, pane: p)
                layout.open(key(m, p.id))
                focusTerminal()
                if !d.team.isEmpty { setTeam(key(m, p.id), d.team) }
            } catch {
                self.error = "Could not start the task: \(error)"
            }
        }
    }

    /// A pane's program asked to draw its screen again, as the TUI's Redraw.
    func redraw(_ k: String) {
        let (m, id) = unkey(k)
        guard let c = conns[m] else { return }
        struct Params: Encodable { var id: String }
        Task {
            do { try await c.call("pane.redraw", Params(id: id)) } catch { self.error = "\(error)" }
        }
    }

    func renamePane(_ k: String) {
        let (m, id) = unkey(k)
        guard let c = conns[m], let p = pane(k) else { return }
        guard let name = ask("Rename \(p.displayName)", info: "Leave empty to give it its own name back.", value: p.customName == true ? p.name : "", button: "Rename") else { return }
        struct Params: Encodable { var id: String; var name: String }
        Task {
            do { try await c.call("pane.rename", Params(id: id, name: name.trimmingCharacters(in: .whitespaces))) } catch { self.error = "\(error)" }
        }
    }

    /// Asks an agent to resolve a branch's conflict with the base: the
    /// branch's own agent when it has one running (prompted as if typed),
    /// else a new one of `start` in the branch's worktree, given the same
    /// words as its first message.
    func askToResolve(machine: String, project: String, branch: GraphBranch, start: String? = nil) {
        guard let c = conns[machine], let pr = snapshots[machine]?.project(project) else { return }
        let text = resolvePrompt(branch: branch.name, base: pr.base ?? "the base", files: branch.conflicts, stopped: branch.stopped)
        if start == nil, let a = branch.agent {
            guard c.hello?.capabilities?.contains("agent.prompt.v1") == true else {
                error = "The server on \(label(machine)) predates prompting an agent; reload it"
                return
            }
            struct Params: Encodable { var id: String; var text: String }
            Task {
                do {
                    try await c.call("agent.prompt", Params(id: a.id, text: text))
                    self.say("Asked \(a.displayName) to resolve \(branch.name)")
                    self.noteResolving(machine: machine, project: project, branch: branch.name, pane: a.id)
                } catch { self.error = "\(error)" }
            }
            return
        }
        guard let path = branchWorktree(pr, branch.name)?.path else {
            error = "\(branch.name) has no worktree to start an agent in"
            return
        }
        newPane(machine: machine, cwd: path, inProject: true, agent: start ?? startable(on: machine).first?.name, prompt: text) { p in
            self.noteResolving(machine: machine, project: project, branch: branch.name, pane: p.id)
        }
    }

    /// Tells the server which agent is resolving branch's conflict, so the
    /// graph says it is at it — in every client, and after the autopilot
    /// looks. An older server keeps no asks: the graph then goes by an
    /// agent working in the stopped worktree.
    func noteResolving(machine: String, project: String, branch: String, pane: String) {
        guard let c = conns[machine], c.hello?.capabilities?.contains("branch.resolving.v1") == true else { return }
        struct P: Encodable { var project_id: String; var branch: String; var pane_id: String }
        Task {
            do { try await c.call("branch.resolving", P(project_id: project, branch: branch, pane_id: pane)) } catch {
                NSLog("conch: saying %@ resolves %@: %@", pane, branch, "\(error)")
            }
        }
    }

    /// Opens the task sheet to hand a commit to an agent: a new branch
    /// starting at that commit.
    func handCommit(machine: String, project: String, hash: String, subject: String) {
        var d = TaskDraft(project: key(machine, project), agent: startable(on: machine).first?.name ?? "claude")
        d.base = hash
        d.baseLabel = "\(hash.prefix(8)) · \(subject)"
        taskDraft = d
    }

    /// Sends an agent a message, as the TUI's Prompt… does: the server
    /// types it in and submits it.
    func promptAgent(_ k: String) {
        let (m, id) = unkey(k)
        guard let c = conns[m], let p = pane(k) else { return }
        guard c.hello?.capabilities?.contains("agent.prompt.v1") == true else {
            error = "The server on \(label(m)) predates prompting an agent; reload it"
            return
        }
        let waiting = p.agent?.state == .blocked ? " It is waiting for an answer; this goes in as a new message." : ""
        guard let text = ask("Prompt \(p.displayName)", info: "Sent to the agent as if typed and submitted." + waiting, value: "", button: "Send"),
              !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        struct Params: Encodable { var id: String; var text: String }
        Task {
            do { try await c.call("agent.prompt", Params(id: id, text: text)) } catch { self.error = "\(error)" }
        }
    }

    /// Ends a pane, after asking when an agent is running in it.
    func closePane(_ k: String) {
        let (m, id) = unkey(k)
        guard let c = conns[m], let p = pane(k) else { return }
        if p.agent != nil && p.running {
            let a = NSAlert()
            a.messageText = "Close \(p.displayName)?"
            a.informativeText = "The agent stops. Its conversation is saved and can be resumed from Sessions."
            a.addButton(withTitle: "Close")
            a.addButton(withTitle: "Cancel")
            guard a.runModal() == .alertFirstButtonReturn else { return }
        }
        Task {
            do { try await c.call("pane.close", PaneRefParams(id: id)) } catch { self.error = "\(error)" }
        }
    }

    /// A line of text from a small dialog, or nil when cancelled.
    func ask(_ title: String, info: String, value: String, button: String) -> String? {
        let a = NSAlert()
        a.messageText = title
        a.informativeText = info
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 320, height: 24))
        field.stringValue = value
        a.accessoryView = field
        a.addButton(withTitle: button)
        a.addButton(withTitle: "Cancel")
        a.window.initialFirstResponder = field
        return a.runModal() == .alertFirstButtonReturn ? field.stringValue : nil
    }

    // MARK: workspaces

    /// Makes a workspace, as the TUI's + does, and shows it. It goes into
    /// ui.json, where a running TUI takes it in within a second.
    func newWorkspace() {
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            let data = try Workspace.adding(to: FileManager.default.contents(atPath: path))
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        } catch {
            self.error = "Could not add a workspace: \(error)"
            return
        }
        loadWorkspaces()
        workspace = workspaces.count - 1
    }

    /// Names a workspace, as the TUI's ctrl+b $ does: in ui.json, which
    /// the TUI merges, so both show it. Empty numbers it again.
    func renameWorkspace(_ i: Int) {
        guard workspaces.indices.contains(i) else { return }
        let w = workspaces[i]
        guard let name = ask("Name workspace \(i + 1)", info: "As the mock's \u{201C}1 main  2 review\u{201D}. Leave empty to number it; conch's TUI shows the name too.",
                             value: w.name, button: "Name") else { return }
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            let data = try Workspace.renaming(w.id, to: name, in: FileManager.default.contents(atPath: path))
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        } catch {
            self.error = "Could not name the workspace: \(error)"
            return
        }
        loadWorkspaces()
    }

    /// Closes a workspace, as the TUI's ctrl+b X does, after asking: what
    /// it held goes to the first workspace, and an agent or terminal only
    /// it had is moved there too or ended, as asked. ui.json carries it to
    /// the TUI, which drops the workspace within a second.
    func closeWorkspace(_ i: Int) {
        guard i > 0, workspaces.indices.contains(i) else { return }
        let w = workspaces[i]
        let label = Workspace.label(i, w)
        // What only this workspace shows, as the TUI counts it: a pane
        // another workspace shows too is not ended, and one in this
        // workspace's projects is counted though it was not started here.
        let running = machines.flatMap { m in
            (snapshots[m.id] ?? Snapshot()).onlyShown(by: i, of: workspaces, machine: m.id).filter(\.running).map { (m.id, $0) }
        }
        let a = NSAlert()
        a.messageText = "Close workspace \(label)?"
        let agents = running.filter { $0.1.agent != nil }.count
        let what = [agents > 0 ? "\(agents) agent\(agents == 1 ? "" : "s")" : nil,
                    running.count - agents > 0 ? "\(running.count - agents) terminal\(running.count - agents == 1 ? "" : "s")" : nil]
            .compactMap { $0 }.joined(separator: " and ")
        if running.isEmpty {
            a.informativeText = "Its projects, machines, hosts and tabs move to workspace 1. Nothing is running in it."
            a.addButton(withTitle: "Close")
        } else {
            a.informativeText = "Its projects, machines, hosts and tabs move to workspace 1. \(what) run in it."
            a.addButton(withTitle: "Move \(what) to workspace 1")
            a.addButton(withTitle: "End \(what), and close it")
        }
        a.addButton(withTitle: "Cancel")
        let r = a.runModal()
        let end: Bool
        switch r {
        case .alertFirstButtonReturn: end = false
        case .alertSecondButtonReturn where !running.isEmpty: end = true
        default: return
        }
        if end {
            struct Ref: Encodable { var id: String }
            for (m, p) in running {
                guard let c = conns[m] else { continue }
                Task { try? await c.call("pane.close", Ref(id: p.id)) }
            }
        }
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            let data = try Workspace.closing(w.id, in: FileManager.default.contents(atPath: path))
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        } catch {
            self.error = "Could not close the workspace: \(error)"
            return
        }
        let was = workspace
        loadWorkspaces()
        workspace = was == i ? 0 : was > i ? was - 1 : was
        say("Closed workspace \(label)")
    }

    func loadWorkspaces() {
        let data = FileManager.default.contents(atPath: (conchDir as NSString).appendingPathComponent("ui.json"))
        workspaces = Workspace.load(uiJSON: data)
        tuiFolds = loadFolds(uiJSON: data)
        let fs = loadFolders(uiJSON: data)
        if fs != folders { folders = fs }
        let hosts = loadSavedHosts(uiJSON: data)
        if hosts != savedHosts { savedHosts = hosts }
        checkKeys()
        let dismissed = loadQueueDismissed(uiJSON: data)
        if dismissed != queueDismissed { queueDismissed = dismissed }
        let active = activeWorkspace(uiJSON: data)
        tuiWorkspace = workspaces.indices.contains(active) ? workspaces[active].id : "first"
        // The one on screen, found again by its id: the list may have
        // changed under it in the TUI.
        if let i = workspaces.firstIndex(where: { $0.id == tabsOwner }) {
            if workspace != i { workspace = i }
        } else {
            workspace = 0
        }
        swapTabs()
    }

    /// Shows the tabs of the workspace on screen, putting away the ones of
    /// the workspace that was. Nothing is given the keyboard.
    private func swapTabs() {
        let id = homeWs?.id ?? "first"
        guard id != tabsOwner else { return }
        parkedTabs[tabsOwner] = layout
        var next = parkedTabs.removeValue(forKey: id) ?? Layout()
        // What another window took while these were put away stays there.
        for k in next.allPanes where AppWindows.shared.holder(of: k, except: self) != nil { next.close(k) }
        layout = next
        tabsOwner = id
    }

    /// A pane started here in a workspace after the first joins it, as one
    /// started there in the TUI does — unless its project is in it already,
    /// which shows it anyway. Written into ui.json, which the TUI merges.
    func joinWorkspace(machine: String, pane: PaneInfo) {
        guard let w = homeWs, !w.first else { return }
        if let pr = pane.projectID, snapshots[machine]?.project(pr).map({ w.shows($0, machine: machine) }) == true { return }
        let path = (conchDir as NSString).appendingPathComponent("ui.json")
        do {
            let data = try Workspace.addingPane(key(machine, pane.id), to: w.id, in: FileManager.default.contents(atPath: path))
            try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        } catch {
            self.error = "Could not put the pane in this workspace: \(error)"
            return
        }
        loadWorkspaces()
    }
}

/// A task being written in its sheet.
struct TaskDraft: Identifiable {
    let id = UUID()
    var project: String // key(machine, project)
    var prompt = ""
    var agent: String
    var branch = ""
    /// A GitHub issue to work on (its title and body are the prompt).
    var issue: Int?
    /// A Linear or Jira ticket to work on, as tracker:KEY; "" for none.
    var ticket = ""
    /// When it starts: "" now, else as `conch task -at` and the rest take it.
    var when = ""
    /// What its branch starts from: "" for the project's base, else a
    /// commit or branch — a commit handed to an agent from the graph —
    /// and how to name it in the sheet.
    var base = ""
    var baseLabel = ""
    /// The team it joins: a name, "-" for none, "" for its rules'.
    var team = ""
}

struct PaneRefParams: Encodable { var id: String }

/// The theme on screen, apart from the store, so that what observes it is
/// not redrawn by everything else the store publishes.
@MainActor
final class ShownTheme: ObservableObject {
    @Published var theme = ConchTheme.conch
}

// MARK: project groups

/// Project groups (project.groups.v1): projects kept together because
/// they change together. The server keeps them, so each change here is a
/// group.save or group.remove, and its group.changed redraws the tree.
extension Store {
    /// A group row's tooltip: a line for each of its repos.
    func groupTip(_ machine: String, _ name: String) -> String {
        guard let g = group(machine, name), let s = snapshots[machine] else { return name }
        return ([name + " · \(g.projects.count) repos"] + s.repoSummaries(g, in: ws, machine: machine).map(\.line)).joined(separator: "\n")
    }

    func canGroup(_ machine: String) -> Bool {
        conns[machine]?.hello?.capabilities?.contains("project.groups.v1") == true
    }

    private struct GroupSave: Encodable {
        var name: String
        var old: String?
        var projects: [String]
        var notes: String?
    }

    /// group.save, with what the server refused said.
    func saveGroup(_ machine: String, name: String, old: String? = nil, projects: [String], notes: String?, done: String) {
        guard let c = conns[machine] else { return }
        Task {
            do {
                try await c.call("group.save", GroupSave(name: name, old: old, projects: projects, notes: notes))
                say(done)
            } catch {
                say("Could not save the group: \(error)", .err)
            }
        }
    }

    func group(_ machine: String, _ name: String) -> GroupInfo? {
        snapshots[machine]?.groups.first { $0.name == name }
    }

    private func projectName(_ pk: String) -> String {
        let (m, id) = unkey(pk)
        return snapshots[m]?.project(id)?.name ?? id
    }

    /// A project's name, for a window that shows it alone.
    func scopeName(_ pk: String) -> String { projectName(pk) }

    /// A pane's terminal forgotten (Windows+Store.swift's release).
    func dropTerminal(_ k: String) { terminals.removeValue(forKey: k) }

    /// New Project Group…: a name, the projects in it ticked off a list
    /// (two at least), and notes for the agents.
    func newGroup(_ machine: String) {
        let projects = snapshots[machine]?.projects ?? []
        let a = NSAlert()
        a.messageText = "New project group"
        a.informativeText = "Projects that change together. Each stays a project of its own, with its own git, branches and pull requests."
        let box = NSStackView(frame: NSRect(x: 0, y: 0, width: 340, height: CGFloat(110 + 22 * projects.count)))
        box.orientation = .vertical
        box.alignment = .leading
        box.spacing = 6
        box.addArrangedSubview(NSTextField(labelWithString: "Name"))
        let name = NSTextField(frame: NSRect(x: 0, y: 0, width: 340, height: 24))
        name.placeholderString = "clinic"
        box.addArrangedSubview(name)
        box.addArrangedSubview(NSTextField(labelWithString: "Projects"))
        let ticks = projects.map { p -> NSButton in
            let b = NSButton(checkboxWithTitle: "\(p.name)  —  \(p.path)", target: nil, action: nil)
            box.addArrangedSubview(b)
            return b
        }
        box.addArrangedSubview(NSTextField(labelWithString: "Notes for the agents (optional)"))
        let notes = NSTextField(frame: NSRect(x: 0, y: 0, width: 340, height: 24))
        notes.placeholderString = "API in spring, UI in angular-clinic; change the spec first"
        box.addArrangedSubview(notes)
        a.accessoryView = box
        a.addButton(withTitle: "Make Group")
        a.addButton(withTitle: "Cancel")
        a.window.initialFirstResponder = name
        guard a.runModal() == .alertFirstButtonReturn else { return }
        let picked = zip(projects, ticks).filter { $0.1.state == .on }.map(\.0.id)
        let n = name.stringValue.trimmingCharacters(in: .whitespaces)
        guard !n.isEmpty else { say("A group needs a name", .err); return }
        guard picked.count >= 2 else { say("A group needs two projects at least", .err); return }
        saveGroup(machine, name: n, projects: picked, notes: notes.stringValue, done: "Made the group \(n)")
    }

    /// One project grouped with another, asked first: dropped one onto
    /// the other, or Group With ▸. The group is named after the one it was
    /// dropped on, which can be changed here.
    func groupWith(_ pk: String, _ other: String) {
        let (m, id) = unkey(pk), (om, oid) = unkey(other)
        guard m == om, id != oid else { return }
        let a = NSAlert()
        a.messageText = "Group \(projectName(pk)) with \(projectName(other))?"
        a.informativeText = "They stay two projects, each with its own git, branches and pull requests. The group lets one task make the same branch in both, with one agent working in both."
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 300, height: 24))
        field.stringValue = projectName(other)
        field.placeholderString = "Group name"
        a.accessoryView = field
        a.addButton(withTitle: "Make Group")
        a.addButton(withTitle: "Cancel")
        a.window.initialFirstResponder = field
        guard a.runModal() == .alertFirstButtonReturn else { return }
        let n = field.stringValue.trimmingCharacters(in: .whitespaces)
        guard !n.isEmpty else { say("A group needs a name", .err); return }
        if group(m, n) != nil { say("There is a group called \(n) already: drop it on that group instead", .err); return }
        saveGroup(m, name: n, projects: [oid, id], notes: nil, done: "Grouped \(projectName(pk)) with \(projectName(other)) as \(n)")
    }

    func addToGroup(_ pk: String, _ name: String, ask: Bool = false) {
        let (m, id) = unkey(pk)
        guard let g = group(m, name), !g.projects.contains(id) else { return }
        if ask {
            let a = NSAlert()
            a.messageText = "Add \(projectName(pk)) to \(name)?"
            a.informativeText = "It stays a project of its own; tasks across \(name) will include it."
            a.addButton(withTitle: "Add")
            a.addButton(withTitle: "Cancel")
            guard a.runModal() == .alertFirstButtonReturn else { return }
        }
        saveGroup(m, name: name, old: name, projects: g.projects + [id], notes: g.notes, done: "Added \(projectName(pk)) to \(name)")
    }

    /// Out of a group; the last one out takes the group with it, after
    /// asking, since a group of none is no group.
    func takeOutOfGroup(_ pk: String, _ name: String) {
        let (m, id) = unkey(pk)
        guard let g = group(m, name) else { return }
        let rest = g.projects.filter { $0 != id }
        if rest.isEmpty { removeGroup(m, name); return }
        saveGroup(m, name: name, old: name, projects: rest, notes: g.notes, done: "Took \(projectName(pk)) out of \(name)")
    }

    func renameGroup(_ machine: String, _ name: String) {
        guard let g = group(machine, name),
              let n = ask("Rename \(name)", info: "Its projects stay in it.", value: name, button: "Rename")?.trimmingCharacters(in: .whitespaces),
              !n.isEmpty, n != name else { return }
        saveGroup(machine, name: n, old: name, projects: g.projects, notes: g.notes, done: "Renamed \(name) to \(n)")
    }

    func groupNotes(_ machine: String, _ name: String) {
        guard let g = group(machine, name),
              let n = ask("Notes for the agents · \(name)", info: "What an agent working across \(name) should know: which repo holds what, what to change first.", value: g.notes ?? "", button: "Save") else { return }
        saveGroup(machine, name: name, old: name, projects: g.projects, notes: n, done: "Saved the notes of \(name)")
    }

    func removeGroup(_ machine: String, _ name: String) {
        guard let c = conns[machine] else { return }
        let a = NSAlert()
        a.messageText = "Remove the group \(name)?"
        a.informativeText = "Its projects stay, in conch and on disk; only the group goes."
        a.addButton(withTitle: "Remove Group")
        a.addButton(withTitle: "Cancel")
        guard a.runModal() == .alertFirstButtonReturn else { return }
        struct Ref: Encodable { var name: String }
        Task {
            do {
                try await c.call("group.remove", Ref(name: name))
                say("Removed the group \(name): its projects stay")
            } catch {
                say("Could not remove \(name): \(error)", .err)
            }
        }
    }
}

// MARK: tasks across a group's repos

extension Store {
    func groupTask(_ machine: String, _ group: String, _ branch: String) -> GroupTask? {
        self.group(machine, group)?.tasks?.first { $0.branch == branch }
    }

    /// New Task Across Repos…: what to do, the branch made in each repo,
    /// which repos, one agent across them or one each, and which agent.
    func newGroupTask(_ machine: String, _ name: String) {
        guard let g = group(machine, name), let c = conns[machine] else { return }
        guard c.hello?.capabilities?.contains("group.task.v1") == true else {
            say("The server on \(label(machine)) predates tasks across a group: reload it", .err)
            return
        }
        let repos = g.projects.compactMap { snapshots[machine]?.project($0) }
        let a = NSAlert()
        a.messageText = "New task in \(name)"
        a.informativeText = "The same branch in a worktree of each repo ticked, gathered in one task folder."
        let box = NSStackView(frame: NSRect(x: 0, y: 0, width: 380, height: CGFloat(250 + 22 * repos.count)))
        box.orientation = .vertical
        box.alignment = .leading
        box.spacing = 6
        box.addArrangedSubview(NSTextField(labelWithString: "What to do"))
        let prompt = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 60))
        prompt.placeholderString = "Add patient search: an endpoint in the API, a search box in the UI, the contract in the specs"
        prompt.translatesAutoresizingMaskIntoConstraints = false
        prompt.widthAnchor.constraint(equalToConstant: 380).isActive = true
        prompt.heightAnchor.constraint(equalToConstant: 60).isActive = true
        box.addArrangedSubview(prompt)
        box.addArrangedSubview(NSTextField(labelWithString: "Branch (the same in each repo; empty: named from what to do)"))
        let branch = NSTextField(frame: NSRect(x: 0, y: 0, width: 380, height: 24))
        branch.placeholderString = "add-patient-search"
        box.addArrangedSubview(branch)
        box.addArrangedSubview(NSTextField(labelWithString: "Repos"))
        let ticks = repos.map { p -> NSButton in
            let b = NSButton(checkboxWithTitle: p.name + (p.base.map { "  from \($0)" } ?? ""), target: nil, action: nil)
            b.state = .on
            box.addArrangedSubview(b)
            return b
        }
        let one = NSButton(radioButtonWithTitle: "One agent for the whole task, with every repo", target: nil, action: nil)
        let each = NSButton(radioButtonWithTitle: "An agent per repo, each told about the others", target: nil, action: nil)
        one.state = .on
        box.addArrangedSubview(one)
        box.addArrangedSubview(each)
        let pick = NSPopUpButton(frame: NSRect(x: 0, y: 0, width: 200, height: 26), pullsDown: false)
        // The others first, then the agents over ACP, said to be.
        let agents = agentsGroupedFlat(startable(on: machine))
        pick.addItems(withTitles: agents.map { $0.isACP ? $0.title + " · ACP" : $0.title })
        box.addArrangedSubview(pick)
        a.accessoryView = box
        a.addButton(withTitle: "Start Task")
        a.addButton(withTitle: "Cancel")
        a.window.initialFirstResponder = prompt
        guard a.runModal() == .alertFirstButtonReturn else { return }
        let what = prompt.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !what.isEmpty else { say("A task needs something to do", .err); return }
        let picked = zip(repos, ticks).filter { $0.1.state == .on }.map(\.0.id)
        guard !picked.isEmpty else { say("Tick a repo at least", .err); return }
        struct Params: Encodable {
            var group: String, prompt: String, branch: String?, agent: String?, projects: [String], each: Bool, cols: Int, rows: Int
        }
        let agent = agents.indices.contains(pick.indexOfSelectedItem) ? agents[pick.indexOfSelectedItem].name : nil
        let b = branch.stringValue.trimmingCharacters(in: .whitespaces)
        struct Result: Decodable { var panes: [PaneInfo]? }
        // A plain folder among them has no branch to make: made a
        // repository first, after asking.
        whenBranchable(machine: machine, projects: picked) {
            self.say("Starting the task across \(picked.count) repos…", .info)
            Task {
                do {
                    let res = try await c.call("group.task", Params(group: name, prompt: what, branch: b.isEmpty ? nil : b, agent: agent,
                                                                     projects: picked.count == repos.count ? [] : picked, each: each.state == .on, cols: 120, rows: 40),
                                               as: Result.self)
                    for p in res.panes ?? [] {
                        self.snapshots[machine, default: Snapshot()].upsert(p)
                        // In the workspace it was started from, where its tab is.
                        self.joinWorkspace(machine: machine, pane: p)
                        self.layout.open(key(machine, p.id))
                    }
                    self.focusTerminal()
                } catch {
                    self.say("Could not start the task: \(error)", .err)
                }
            }
        }
    }

    /// The task's branch pushed, or its pull request opened, in each of its
    /// repos, one after another; what each said, said.
    func groupTaskEach(_ machine: String, _ group: String, _ branch: String, pr: Bool) {
        guard let t = groupTask(machine, group, branch), let c = conns[machine] else { return }
        let names = t.projects.map { snapshots[machine]?.project($0)?.name ?? $0 }
        struct Push: Encodable { var project_id: String; var branch: String }
        struct PR: Encodable { var project_id: String; var branch: String; var title: String; var body: String }
        Task {
            var done: [String] = [], failed: [String] = []
            for (id, name) in zip(t.projects, names) {
                do {
                    if pr {
                        let others = names.filter { $0 != name }
                        let body = "Part of `\(branch)` across \(group): the same branch in " + (others.isEmpty ? "no other repo." : others.joined(separator: ", ") + ".")
                        try await c.call("branch.pr", PR(project_id: id, branch: branch, title: branch, body: body))
                    } else {
                        try await c.call("branch.push", Push(project_id: id, branch: branch))
                    }
                    done.append(name)
                } catch {
                    failed.append("\(name): \(error)")
                }
            }
            let verb = pr ? "Opened pull requests for" : "Pushed \(branch) in"
            if failed.isEmpty { say("\(verb) \(done.joined(separator: ", "))") } else {
                say((done.isEmpty ? "" : "\(verb) \(done.joined(separator: ", ")); ") + failed.joined(separator: "; "), .err)
            }
        }
    }

    /// The task's page, in a tab of its own: what its row opens.
    func openTask(_ machine: String, _ group: String, _ branch: String) {
        let k = taskKey(machine, group, branch)
        // Each repo's branch read afresh, its pull request as GitHub has it now.
        for id in groupTask(machine, group, branch)?.projects ?? [] {
            let ck = changesKey(machine, id, branch)
            if let m = changeViews[ck] { Task { await m.load() } } else { _ = changes(for: ck) }
        }
        layout.open(k)
        terminalHasKeyboard = false
    }

    /// Merge All When Green armed on a task, its order given (and, after,
    /// the task removed or not), or with stop disarmed.
    func groupTaskMerge(_ machine: String, _ group: String, _ branch: String, order: [String] = [], removeTask: Bool = false, stop: Bool = false) {
        guard let c = conns[machine] else { return }
        guard c.hello?.capabilities?.contains("group.task.merge.v1") == true else {
            say("The server on \(label(machine)) predates Merge All: reload it", .err)
            return
        }
        struct P: Encodable { var group: String; var branch: String; var order: [String]?; var remove_task: Bool?; var stop: Bool? }
        Task {
            do {
                try await c.call("group.task.merge", P(group: group, branch: branch, order: order.isEmpty ? nil : order,
                                                        remove_task: removeTask ? true : nil, stop: stop ? true : nil))
                say(stop ? "Stopped Merge All on \(branch)" : "Merge All armed on \(branch): it merges once every pull request is green")
            } catch {
                say("Could not \(stop ? "stop" : "arm") Merge All: \(error)", .err)
            }
        }
    }

    /// The same words to every agent of a task, as if typed and submitted.
    func sendTaskAgents(_ machine: String, _ panes: [String], text: String) {
        guard let c = conns[machine], !panes.isEmpty else { return }
        struct P: Encodable { var id: String; var text: String }
        Task {
            var failed: [String] = []
            for id in panes {
                do { try await c.call("agent.prompt", P(id: id, text: text)) } catch { failed.append("\(pane(key(machine, id))?.displayName ?? id): \(error)") }
            }
            if failed.isEmpty { say("Told \(panes.count) agent\(panes.count == 1 ? "" : "s")") } else { say(failed.joined(separator: "; "), .err) }
        }
    }

    /// Commit Each…'s one question: the message for every repo's commit,
    /// "" to use each repo's own box; nil when cancelled.
    func askCommitMessage(_ repos: [String]) -> String? {
        ask("Commit in \(repos.joined(separator: ", "))", info: "One message for every repo's commit. Left empty, each repo's own message box is used.",
            value: "", button: "Commit Each")
    }

    /// Message Every Agent…: asked for, then sent to each.
    func messageTaskAgents(_ machine: String, _ panes: [String], what: String) {
        let agents = panes.filter { pane(key(machine, $0))?.agent != nil }
        guard !agents.isEmpty else { return }
        guard let text = ask(what, info: "Sent to each of its \(agents.count) agents as if typed and submitted.", value: "", button: "Send"),
              !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        sendTaskAgents(machine, agents, text: text)
    }

    func removeGroupTask(_ machine: String, _ group: String, _ branch: String) {
        guard let c = conns[machine] else { return }
        let a = NSAlert()
        a.messageText = "Remove the task \(branch)?"
        a.informativeText = "Its folder of links goes. Each repo keeps its worktree and the branch \(branch), to merge or delete as any branch; its agents keep running."
        a.addButton(withTitle: "Remove Task")
        a.addButton(withTitle: "Cancel")
        guard a.runModal() == .alertFirstButtonReturn else { return }
        struct Ref: Encodable { var group: String; var branch: String }
        Task {
            do {
                try await c.call("group.task.remove", Ref(group: group, branch: branch))
                say("Removed the task \(branch); its branches stay")
            } catch {
                say("Could not remove the task: \(error)", .err)
            }
        }
    }
}

