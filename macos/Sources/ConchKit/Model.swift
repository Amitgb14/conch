import Foundation

/// What the server has said about this machine: its panes and projects,
/// kept up to date from events. Everything the window shows is worked out
/// from this, so it is a value the tests can build by hand.
public struct Snapshot: Equatable, Sendable {
    public var panes: [PaneInfo] = []
    public var projects: [ProjectInfo] = []
    /// Its server's project groups (group.list), empty for one too old.
    public var groups: [GroupInfo] = []

    public init(panes: [PaneInfo] = [], projects: [ProjectInfo] = [], groups: [GroupInfo] = []) {
        self.panes = panes
        self.projects = projects
        self.groups = groups
    }

    /// The groups a project is in, in their order.
    public func groups(of project: String) -> [GroupInfo] { groups.filter { $0.projects.contains(project) } }

    public func pane(_ id: String) -> PaneInfo? { panes.first { $0.id == id } }
    public func project(_ id: String) -> ProjectInfo? { projects.first { $0.id == id } }

    /// A pane was created or changed: replace it where it is, or add it.
    public mutating func upsert(_ p: PaneInfo) {
        if let i = panes.firstIndex(where: { $0.id == p.id }) {
            panes[i] = p
        } else {
            panes.append(p)
        }
    }

    public mutating func remove(pane id: String) { panes.removeAll { $0.id == id } }

    public mutating func upsert(_ p: ProjectInfo) {
        if let i = projects.firstIndex(where: { $0.id == p.id }) {
            projects[i] = p
        } else {
            projects.append(p)
        }
    }

    public mutating func remove(project id: String) { projects.removeAll { $0.id == id } }

    /// The panes a workspace shows on this machine, as the TUI's
    /// spaceShown: those in its projects, those started in it, and what
    /// they started in turn — a helper is in its agent's workspace — and,
    /// in the first, every pane no later workspace shows. nil is every pane.
    public func shown(in ws: Workspace?, machine: String = "local") -> [PaneInfo] {
        guard let ws else { return panes }
        let known = Set(projects.map(\.id))
        func members(_ projs: Set<String>, _ own: Set<String>) -> Set<String> {
            var in_: Set<String> = []
            for p in panes {
                if let pr = p.projectID, known.contains(pr), projs.contains(Workspace.projectKey(machine, pr)) { in_.insert(p.id) }
                if own.contains(key(machine, p.id)) { in_.insert(p.id) }
            }
            // What a pane in it started is in it too.
            var grew = true
            while grew {
                grew = false
                for p in panes where !in_.contains(p.id) {
                    if let by = p.createdBy, in_.contains(by) {
                        in_.insert(p.id)
                        grew = true
                    }
                }
            }
            return in_
        }
        var in_ = members(ws.projects, ws.panes)
        if ws.first {
            // Everything the later workspaces do not show is the first's:
            // a project of theirs it was given too is in its own set above.
            let elsewhere = members(ws.claimedProjects, ws.claimedPanes)
            let unclaimedProjects = Set(projects.map { Workspace.projectKey(machine, $0.id) }).subtracting(ws.claimedProjects)
            in_.formUnion(members(unclaimedProjects, []))
            for p in panes where !elsewhere.contains(p.id) { in_.insert(p.id) }
        }
        return panes.filter { in_.contains($0.id) }
    }

    /// The panes on this machine workspace i shows and no other does, as
    /// the TUI's spaceOnlyPanes: what closing it decides about. A pane in
    /// a project another workspace also has, or started by an agent in one,
    /// keeps running there, so it is not this workspace's to end; and a
    /// pane in one of its own projects is its, whether or not it was
    /// started in it. Asked of the workspaces as they are before the close.
    public func onlyShown(by i: Int, of spaces: [Workspace], machine: String = "local") -> [PaneInfo] {
        guard i > 0, spaces.indices.contains(i) else { return [] }
        var others: Set<String> = []
        for j in spaces.indices where j != i {
            others.formUnion(shown(in: spaces[j], machine: machine).map(\.id))
        }
        return shown(in: spaces[i], machine: machine).filter { !others.contains($0.id) }
    }

    /// Waiting for you, and finished while nobody looked — the counts in
    /// the toolbar, as the TUI's status bar counts them (inboxCount).
    public func inbox(in ws: Workspace? = nil, machine: String = "local") -> (waiting: Int, done: Int) {
        var waiting = 0, done = 0
        for p in shown(in: ws, machine: machine) {
            switch p.agent?.state {
            case .blocked: waiting += 1
            case .done: done += 1
            default: break
            }
        }
        return (waiting, done)
    }

    /// How many agents shown are parked (agent.park.v1): ended to save
    /// memory, resumed when opened or sent anything.
    public func parkedCount(in ws: Workspace? = nil, machine: String = "local") -> Int {
        shown(in: ws, machine: machine).filter { $0.parked != nil }.count
    }

    /// What a workspace holds that is running, for its tab: agents,
    /// terminals, and the agents waiting for you.
    public func summary(in ws: Workspace?, machine: String = "local") -> WorkspaceSummary {
        var out = WorkspaceSummary()
        for p in shown(in: ws, machine: machine) where p.running {
            if let a = p.agent {
                out.agents += 1
                if a.state == .blocked { out.waiting += 1 }
            } else {
                out.terminals += 1
            }
        }
        return out
    }

    /// The agent to go to next: waiting ones first, then finished ones, each
    /// oldest first (attentionOrder), after the one given.
    public func nextAttention(after current: String?, in ws: Workspace? = nil, machine: String = "local") -> String? {
        func rank(_ p: PaneInfo) -> Int? {
            switch p.agent?.state {
            case .blocked: return 0
            case .done: return 1
            default: return nil
            }
        }
        let order = shown(in: ws, machine: machine).filter { rank($0) != nil }.sorted {
            let (a, b) = (rank($0)!, rank($1)!)
            if a != b { return a < b }
            return ($0.agent?.since ?? .distantPast) < ($1.agent?.since ?? .distantPast)
        }
        guard !order.isEmpty else { return nil }
        if let cur = current, let i = order.firstIndex(where: { $0.id == cur }) {
            return order[(i + 1) % order.count].id
        }
        return order[0].id
    }

    /// The finished agent after current, in the order they finished — what
    /// a click on the toolbar's done count goes to — round again at the end.
    public func nextDone(after current: String?, in ws: Workspace? = nil, machine: String = "local") -> String? {
        let order = shown(in: ws, machine: machine).filter { $0.agent?.state == .done }
            .sorted { ($0.agent?.since ?? .distantPast) < ($1.agent?.since ?? .distantPast) }
        guard !order.isEmpty else { return nil }
        if let cur = current, let i = order.firstIndex(where: { $0.id == cur }) {
            return order[(i + 1) % order.count].id
        }
        return order[0].id
    }
}

// MARK: - Machines

/// A pane, project or branch is named within its machine — this computer's
/// p3 and busybox's p3 are different panes — so the window names them
/// "machine|id". A name without a machine is this computer's.
public func key(_ machine: String, _ id: String) -> String { "\(machine)|\(id)" }

public func unkey(_ k: String) -> (machine: String, id: String) {
    guard let bar = k.firstIndex(of: "|") else { return ("local", k) }
    return (String(k[..<bar]), String(k[k.index(after: bar)...]))
}

/// A machine conch reaches besides this computer (machines.json), as the
/// TUI lists it.
public struct MachineEntry: Equatable, Sendable, Decodable {
    public var id: String
    public var label: String
    public var target: String?
    public var enabled: Bool?

    public init(id: String, label: String, target: String? = nil, enabled: Bool? = true) {
        self.id = id
        self.label = label
        self.target = target
        self.enabled = enabled
    }

    /// The providers whose machines are sandboxes: the ones conch once had
    /// built in (a machine they made still opens), devin (dropped, but its
    /// machine still says so rather than becoming an ssh host), and every
    /// provider file installed, which the app adds as it reads machines.json
    /// (installedSandboxProviders). A fixed list here once left InstaBox's
    /// machines plain ssh hosts: no Stop, Start or Delete Sandbox.
    public static let builtInSandboxProviders: Set<String> = ["daytona", "boat", "devin", "tensorlake"]
    nonisolated(unsafe) public static var sandboxProviders: Set<String> = builtInSandboxProviders

    /// The provider when this machine is a hosted sandbox (its target is
    /// "provider:id", as remote.ParseSandboxTarget reads it: a provider
    /// conch knows), else nil.
    public var sandboxProvider: String? { sandboxProvider(known: Self.sandboxProviders) }

    public func sandboxProvider(known: Set<String>) -> String? {
        guard let t = target, let colon = t.firstIndex(of: ":") else { return nil }
        let p = String(t[..<colon]), id = t[t.index(after: colon)...]
        // conch: is a Conch Cloud machine, never a provider's.
        guard p != "conch", known.contains(p), !id.isEmpty, !id.contains(where: { "@/: ".contains($0) }) else { return nil }
        return p
    }

    /// Its Conch Cloud machine id when it is a cloud machine (target
    /// "conch:m_…", as remote.ParseCloudTarget reads it), else nil. It is
    /// reached like any machine, through `conch machine bridge`.
    public var cloudID: String? {
        guard let t = target, t.hasPrefix("conch:") else { return nil }
        let id = String(t.dropFirst("conch:".count))
        guard id.hasPrefix("m_"), id.count == 18, id.dropFirst(2).allSatisfy({ ($0 >= "a" && $0 <= "z") || ($0 >= "0" && $0 <= "9") }) else { return nil }
        return id
    }

    /// What the sidebar calls it: a sandbox says which provider's it is,
    /// as the mock's "sandbox · daytona", and a cloud machine that it is.
    public var displayLabel: String {
        if cloudID != nil { return "\(label) · cloud" }
        return sandboxProvider.map { "\(label) · \($0)" } ?? label
    }

    /// A cloud machine's state from why its bridge ended ("box is asleep;
    /// run: conch cloud machine wake box"): asleep, sleeping or archived —
    /// a state of its own, as a stopped sandbox's is — else nil.
    public static func cloudState(fromReason reason: String) -> String? {
        for s in ["asleep", "sleeping", "archived"] where reason.contains(" is \(s)") { return s }
        return nil
    }

    /// The enabled machines in a machines.json; none for a file that is
    /// missing or will not read.
    public static func load(machinesJSON data: Data?) -> [MachineEntry] {
        all(machinesJSON: data).filter { $0.enabled != false }
    }

    /// Every machine in a machines.json, disabled ones too: what conch's
    /// commands look a machine's name up in.
    public static func all(machinesJSON data: Data?) -> [MachineEntry] {
        struct File: Decodable { var machines: [MachineEntry]? }
        guard let data, let f = try? JSONDecoder().decode(File.self, from: data) else { return [] }
        return (f.machines ?? []).filter { $0.id != "local" && !$0.id.isEmpty }
    }
}

/// A workspace as the TUI keeps it (ui.json): what was added to it — its
/// projects and the panes started in it — and, for the first, everything
/// no later workspace has claimed (the TUI's spaceShown). The app reads
/// them, switches between them, and makes one by adding it to the file
/// (adding), which every TUI running merges in by its id
/// (internal/tui/uisync.go).
public struct Workspace: Equatable, Sendable {
    /// Its id in ui.json; "first" for the first, which has none there.
    public var id: String
    public var name: String
    /// Projects added to it, as the TUI keys them: an id on this computer,
    /// "machine~id" elsewhere.
    public var projects: Set<String>
    /// Panes started in it outside its projects, as "machine|id".
    public var panes: Set<String>
    /// The first: it also shows whatever no later workspace has.
    public var first: Bool
    /// For the first, what the later ones have between them.
    public var claimedProjects: Set<String> = []
    public var claimedPanes: Set<String> = []
    /// The folders made in it, as spaceFolder names them (key, a newline,
    /// the name); for the first, those the later ones made between them.
    public var folders: Set<String> = []
    public var claimedFolders: Set<String> = []
    /// The saved ssh hosts listed in it (the TUI's space.hosts); for the
    /// first, those the later ones list between them.
    public var hosts: Set<String> = []
    public var claimedHosts: Set<String> = []
    /// The machines added in it (the TUI's space.machines), shown even
    /// with nothing of its on them; for the first, those the later ones
    /// list between them.
    public var machines: Set<String> = []
    public var claimedMachines: Set<String> = []
    /// The agent teams made in it: a team with nobody in it yet is offered
    /// only in its own workspace, as a host saved there is. For the first,
    /// those the later ones list between them.
    public var teams: Set<String> = []
    public var claimedTeams: Set<String> = []

    public init(id: String = "first", name: String, projects: Set<String> = [], panes: Set<String> = [], first: Bool = false) {
        self.id = id
        self.name = name
        self.projects = projects
        self.panes = panes
        self.first = first
    }

    /// The first workspace while it is the only one: everything.
    public static let everything = Workspace(name: "", first: true)

    static func projectKey(_ machine: String, _ id: String) -> String {
        machine == "local" ? id : "\(machine)~\(id)"
    }

    /// Whether it lists saved host h (the TUI's hasHost): one saved in it,
    /// or, in the first, one no later workspace lists.
    public func shows(host h: String) -> Bool {
        hosts.contains(h) || first && !claimedHosts.contains(h)
    }

    /// Whether it offers team t with nobody in it: one made in it, or —
    /// for the first — one no other workspace made (a team from before
    /// teams were kept per workspace, or made in Settings).
    public func shows(team t: String) -> Bool {
        teams.contains(t) || first && !claimedTeams.contains(t)
    }

    public func shows(_ p: ProjectInfo, machine: String = "local") -> Bool {
        shows(project: p.id, machine: machine)
    }

    /// Whether it lists the project with that id on machine.
    public func shows(project id: String, machine: String = "local") -> Bool {
        let k = Self.projectKey(machine, id)
        return projects.contains(k) || first && !claimedProjects.contains(k)
    }

    /// Every pane ws shows across machines, as key(machine, id): what the
    /// sidebar's cards about single panes — an agent being moved, one that
    /// can move back — are narrowed to. ws nil is every pane.
    public static func shownKeys(_ snapshots: [String: Snapshot], in ws: Workspace?) -> Set<String> {
        var out: Set<String> = []
        for (m, snap) in snapshots { for p in snap.shown(in: ws, machine: m) { out.insert(ConchKit.key(m, p.id)) } }
        return out
    }

    /// The workspaces in a ui.json: the first, then those saved after it,
    /// each with its id as the TUI names it ("w1"… for one saved before
    /// ids). The first knows what the others claim.
    public static func load(uiJSON data: Data?) -> [Workspace] {
        struct Saved: Decodable {
            var id: String?
            var name: String?
            var projects: [String]?
            var panes: [String]?
            var folders: [String]?
            var hosts: [String]?
            var machines: [String]?
            var teams: [String]?
        }
        struct UI: Decodable {
            var spaces: [Saved]?
            var first_space: Saved?
        }
        let ui = data.flatMap { try? JSONDecoder().decode(UI.self, from: $0) }
        let later = (ui?.spaces ?? []).enumerated().map { i, s in
            var w = Workspace(id: (s.id ?? "").isEmpty ? "w\(i + 1)" : s.id!, name: s.name ?? "",
                              projects: Set(s.projects ?? []), panes: Set(s.panes ?? []))
            w.folders = Set(s.folders ?? [])
            w.hosts = Set(s.hosts ?? [])
            w.machines = Set(s.machines ?? [])
            w.teams = Set(s.teams ?? [])
            return w
        }
        var first = Workspace(name: ui?.first_space?.name ?? "", first: true)
        if let f = ui?.first_space { first.folders = Set(f.folders ?? []) }
        if !later.isEmpty, let f = ui?.first_space {
            first.projects = Set(f.projects ?? [])
            first.panes = Set(f.panes ?? [])
            first.hosts = Set(f.hosts ?? [])
            first.machines = Set(f.machines ?? [])
            first.teams = Set(f.teams ?? [])
        }
        first.claimedProjects = later.reduce(into: []) { $0.formUnion($1.projects) }
        first.claimedPanes = later.reduce(into: []) { $0.formUnion($1.panes) }
        first.claimedFolders = later.reduce(into: []) { $0.formUnion($1.folders) }
        first.claimedHosts = later.reduce(into: []) { $0.formUnion($1.hosts) }
        first.claimedMachines = later.reduce(into: []) { $0.formUnion($1.machines) }
        first.claimedTeams = later.reduce(into: []) { $0.formUnion($1.teams) }
        return [first] + later
    }

    /// ui.json with an empty workspace added after the rest, as the TUI's
    /// + makes one, and nothing else changed. Workspaces saved before they
    /// had ids are given the ids the TUI gives them by place ("w1"…), so
    /// both name them alike. A file that does not parse is not written
    /// over: that throws.
    public static func adding(name: String = "", id: String = newID(), to data: Data?) throws -> Data {
        var ui: [String: Any] = [:]
        if let data, !data.isEmpty {
            guard let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                throw ConchError(code: "ui.json", message: "ui.json is not what conch writes; not changing it")
            }
            ui = obj
        }
        var spaces = (ui["spaces"] as? [[String: Any]]) ?? []
        for i in spaces.indices where (spaces[i]["id"] as? String ?? "").isEmpty {
            spaces[i]["id"] = "w\(i + 1)"
        }
        var new: [String: Any] = ["id": id]
        if !name.isEmpty { new["name"] = name }
        spaces.append(new)
        ui["spaces"] = spaces
        return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// ui.json with a pane (key(machine, id)) put in the workspace with
    /// that id, and nothing else changed — a pane started in it, as the
    /// TUI's joinSpace records one. Unknown workspace or unreadable file:
    /// that throws.
    public static func addingPane(_ pane: String, to id: String, in data: Data?) throws -> Data {
        guard let data, !data.isEmpty, var ui = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              var spaces = ui["spaces"] as? [[String: Any]] else {
            throw ConchError(code: "ui.json", message: "ui.json has no workspaces to put the pane in")
        }
        for i in spaces.indices where (spaces[i]["id"] as? String ?? "").isEmpty { spaces[i]["id"] = "w\(i + 1)" }
        guard let i = spaces.firstIndex(where: { $0["id"] as? String == id }) else {
            throw ConchError(code: "ui.json", message: "no workspace \(id) in ui.json")
        }
        var panes = spaces[i]["panes"] as? [String] ?? []
        if !panes.contains(pane) { panes.append(pane) }
        spaces[i]["panes"] = panes.sorted()
        ui["spaces"] = spaces
        return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// ui.json with pane old (key(machine, id)) listed as new wherever a
    /// workspace lists it — the first's included — and nothing else
    /// changed: an agent moved to another account comes back as a new
    /// pane, which without this fell back to the first workspace. nil when
    /// no workspace lists old, or the file does not parse: nothing to write.
    public static func replacingPane(_ old: String, with new: String, in data: Data?) -> Data? {
        guard old != new, let data, !data.isEmpty,
              var ui = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else { return nil }
        var changed = false
        func swap(_ entry: inout [String: Any]) {
            guard var panes = entry["panes"] as? [String], panes.contains(old) else { return }
            panes.removeAll { $0 == old }
            if !panes.contains(new) { panes.append(new) }
            entry["panes"] = panes.sorted()
            changed = true
        }
        if var first = ui["first_space"] as? [String: Any] {
            swap(&first)
            ui["first_space"] = first
        }
        if var spaces = ui["spaces"] as? [[String: Any]] {
            for i in spaces.indices { swap(&spaces[i]) }
            ui["spaces"] = spaces
        }
        guard changed else { return nil }
        return try? JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// ui.json with the workspace of that id named name — "" numbers it
    /// again — and nothing else changed. The first's name is kept in
    /// first_space, where the TUI keeps what the first holds; the others'
    /// in their entry. An unknown workspace or an unreadable file throws.
    public static func renaming(_ id: String, to name: String, in data: Data?) throws -> Data {
        var ui: [String: Any] = [:]
        if let data, !data.isEmpty {
            guard let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                throw ConchError(code: "ui.json", message: "ui.json is not what conch writes; not changing it")
            }
            ui = obj
        }
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        if id == "first" {
            var first = ui["first_space"] as? [String: Any] ?? [:]
            if name.isEmpty { first.removeValue(forKey: "name") } else { first["name"] = name }
            ui["first_space"] = first
        } else {
            var spaces = ui["spaces"] as? [[String: Any]] ?? []
            for i in spaces.indices where (spaces[i]["id"] as? String ?? "").isEmpty { spaces[i]["id"] = "w\(i + 1)" }
            guard let i = spaces.firstIndex(where: { $0["id"] as? String == id }) else {
                throw ConchError(code: "ui.json", message: "no workspace \(id) in ui.json")
            }
            if name.isEmpty { spaces[i].removeValue(forKey: "name") } else { spaces[i]["name"] = name }
            ui["spaces"] = spaces
        }
        return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// ui.json with a project (as the TUI keys one: its id here,
    /// "machine~id" elsewhere) put in the workspace with that id — one
    /// added from that workspace, as the TUI's receiveSpaceProject records
    /// it — and nothing else changed. Unknown workspace: that throws.
    public static func addingProject(_ project: String, to id: String, in data: Data?) throws -> Data {
        guard let data, !data.isEmpty, var ui = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              var spaces = ui["spaces"] as? [[String: Any]] else {
            throw ConchError(code: "ui.json", message: "ui.json has no workspaces to put the project in")
        }
        for i in spaces.indices where (spaces[i]["id"] as? String ?? "").isEmpty { spaces[i]["id"] = "w\(i + 1)" }
        guard let i = spaces.firstIndex(where: { $0["id"] as? String == id }) else {
            throw ConchError(code: "ui.json", message: "no workspace \(id) in ui.json")
        }
        var projects = spaces[i]["projects"] as? [String] ?? []
        if !projects.contains(project) { projects.append(project) }
        spaces[i]["projects"] = projects.sorted()
        ui["spaces"] = spaces
        return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// ui.json with a project taken out of the workspace of that id, as the
    /// TUI's leaveSpace does; the project stays in conch and in the other
    /// workspaces. Unknown workspace: that throws.
    public static func removingProject(_ project: String, from id: String, in data: Data?) throws -> Data {
        guard let data, !data.isEmpty, var ui = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              var spaces = ui["spaces"] as? [[String: Any]] else {
            throw ConchError(code: "ui.json", message: "ui.json has no workspaces to take the project out of")
        }
        for i in spaces.indices where (spaces[i]["id"] as? String ?? "").isEmpty { spaces[i]["id"] = "w\(i + 1)" }
        guard let i = spaces.firstIndex(where: { $0["id"] as? String == id }) else {
            throw ConchError(code: "ui.json", message: "no workspace \(id) in ui.json")
        }
        spaces[i]["projects"] = (spaces[i]["projects"] as? [String] ?? []).filter { $0 != project }
        ui["spaces"] = spaces
        return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// ui.json with the workspace of that id closed, as the TUI's ctrl+b X
    /// does: what it held — projects, panes, folders, machines, hosts —
    /// goes to the first workspace, and its tabs after the first's. With one
    /// workspace left, there are no others to keep apart, so the list goes.
    /// The first workspace is never closed; an unknown one, or a file that
    /// does not parse, throws.
    public static func closing(_ id: String, in data: Data?) throws -> Data {
        guard id != "first" else { throw ConchError(code: "ui.json", message: "the first workspace stays") }
        guard let data, !data.isEmpty, var ui = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              var spaces = ui["spaces"] as? [[String: Any]] else {
            throw ConchError(code: "ui.json", message: "ui.json has no workspaces to close")
        }
        for i in spaces.indices where (spaces[i]["id"] as? String ?? "").isEmpty { spaces[i]["id"] = "w\(i + 1)" }
        guard let i = spaces.firstIndex(where: { $0["id"] as? String == id }) else {
            throw ConchError(code: "ui.json", message: "no workspace \(id) in ui.json")
        }
        let gone = spaces.remove(at: i)
        var first = ui["first_space"] as? [String: Any] ?? [:]
        for k in ["projects", "panes", "folders", "machines", "hosts"] {
            let merged = Set((first[k] as? [String] ?? []) + (gone[k] as? [String] ?? []))
            if !merged.isEmpty { first[k] = merged.sorted() }
        }
        ui["first_space"] = first
        if let tabs = gone["tabs"] as? [Any], !tabs.isEmpty {
            ui["tabs"] = (ui["tabs"] as? [Any] ?? []) + tabs
        }
        if spaces.isEmpty {
            ui.removeValue(forKey: "spaces")
            ui.removeValue(forKey: "active_space")
        } else {
            ui["spaces"] = spaces
            // The active one counts the first as 0: past the closed one it
            // moves down, and on the closed one it goes to the first.
            if let a = ui["active_space"] as? Int {
                ui["active_space"] = a == i + 1 ? 0 : a > i + 1 ? a - 1 : a
            }
        }
        return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
    }

    /// A project's key in ui.json, as the TUI writes it.
    public static func key(project id: String, machine: String) -> String { projectKey(machine, id) }

    /// The first project ws shows, as key(machine, id): this computer's
    /// before the others', for a task started with nothing focused. A
    /// project in another workspace is not where one started here goes.
    public static func firstProject(in ws: Workspace?, machines: [(id: String, snapshot: Snapshot)]) -> String? {
        let ordered = machines.filter { $0.id == "local" } + machines.filter { $0.id != "local" }
        for (m, snap) in ordered {
            if let pr = snap.projects.first(where: { ws?.shows($0, machine: m) ?? true }) { return ConchKit.key(m, pr.id) }
        }
        return nil
    }

    /// A fresh id, as the TUI's newSpaceID makes them: "s" and twelve hex.
    public static func newID() -> String {
        "s" + (0..<6).map { _ in String(format: "%02x", UInt8.random(in: 0...255)) }.joined()
    }

    /// What a workspace's button says: its number, and its name when it
    /// has one (the TUI's spaceLabel).
    public static func label(_ i: Int, _ ws: Workspace) -> String {
        ws.name.isEmpty ? String(i + 1) : "\(i + 1) \(ws.name)"
    }
}

// MARK: - The sidebar

public enum NodeKind: Equatable, Sendable {
    case machine(String)
    case project(String) // key(machine, project)
    case section(String) // "Agents", "Branches", "Terminals"
    case agent(String) // key(machine, pane)
    case terminal(String)
    case branch(project: String, name: String, checkedOut: Bool)
    case sessions(String) // key(machine, project)
    case files(String) // key(machine, project)
    /// An agent's subagent: the key of the pane it runs in, and its id.
    case subagent(pane: String, id: String)
    case cli(String)
    case workspace(String) // a machine's projects, grouped as the TUI groups them
    /// "… N more" under a project's branches (count hidden), or, with
    /// every branch shown, the row that shows fewer again (count 0).
    case more(project: String, count: Int)
    /// A saved ssh host with no session open to it (this computer's CLI).
    case savedHost(String)
    /// The CLI's Agents, Terminals or SSH, on a machine.
    case cliSection(machine: String, section: FolderSection)
    /// A folder of your own in one of those (Folders.swift).
    case folder(machine: String, section: FolderSection, name: String)
    /// A project group under Workspace, its projects under it.
    case group(machine: String, name: String)
    /// A task across a group's repos: its agents, then its branch in each.
    case groupTask(machine: String, group: String, branch: String)
    /// A team's agents in a project's Agents (Teams.swift); name "" is
    /// the agents in no team.
    case team(project: String, name: String)
}

public struct TreeNode: Identifiable, Equatable, Sendable {
    public var id: String
    public var kind: NodeKind
    public var title: String
    public var detail: String = ""
    public var badge: String = ""
    /// The badge in coloured parts, where a row has more to say than one
    /// colour (a branch's state, changes, pull request and distance).
    public var parts: [BadgePart] = []
    public var children: [TreeNode]? = nil
    /// The TUI's id for the row's fold (ui.json "expanded"), and whether it
    /// is open when nothing is saved — the TUI's own defaults, so the two
    /// fold alike.
    public var fold: String? = nil
    public var foldDefault = true
}

/// The rows the TUI keeps open or folded (ui.json "expanded"), by its ids.
public func loadFolds(uiJSON data: Data?) -> [String: Bool] {
    struct UI: Decodable { var expanded: [String: Bool]? }
    guard let data, let ui = try? JSONDecoder().decode(UI.self, from: data) else { return [:] }
    return ui.expanded ?? [:]
}

/// Whether a row is open: what was chosen here, else what the TUI keeps,
/// else the TUI's default for it.
public func isOpen(_ node: TreeNode, app: [String: Bool], tui: [String: Bool]) -> Bool {
    guard let f = node.fold else { return true }
    return app[f] ?? tui[f] ?? node.foldDefault
}

/// How many branches a project lists before the rest are left to the TUI:
/// the task branches always, then the most recent others up to this.
/// How many branches committed to lately the tree lists besides those
/// checked out, the base and those a pane works on; and how lately (the
/// TUI's maxListedBranches and recentBranchAge).
public let branchesRecent = 12
public let branchRecentAge: TimeInterval = 14 * 24 * 3600

/// Whether workspace ws lists machine id, as the TUI's hasMachine: this
/// computer always; one added in it; one holding a project or pane it
/// shows; and, in the first, any no later workspace lists. snapshot is
/// what the machine holds; all is every workspace. nil is every machine.
public func workspaceShows(machine id: String, snapshot: Snapshot, in ws: Workspace?, all: [Workspace]) -> Bool {
    guard let ws else { return true }
    func has(_ w: Workspace) -> Bool {
        id == "local" || w.machines.contains(id)
            || snapshot.projects.contains { w.shows($0, machine: id) } || !snapshot.shown(in: w, machine: id).isEmpty
    }
    if has(ws) { return true }
    return ws.first && !all.contains { !$0.first && has($0) }
}

extension Snapshot {
    /// One machine in the sidebar: its projects with their agents, branches,
    /// terminals and saved sessions, and the CLI group for what belongs to
    /// no project — the TUI's tree. sessions counts each project's saved
    /// conversations, when they have been read.
    public func tree(machine: String = "local", label: String? = nil, in ws: Workspace? = nil,
                     sessions: [String: Int] = [:], allBranches: Set<String> = [], savedHosts: [SavedHost] = [],
                     folders: [String: [Folder]] = [:], teams: [AgentTeam] = [], now: Date = Date()) -> TreeNode {
        let shown = self.shown(in: ws, machine: machine)
        var projectNodes: [TreeNode] = []
        for pr in projects where ws?.shows(pr, machine: machine) ?? true {
            let pk = key(machine, pr.id)
            let tui = "p:" + (machine == "local" ? pr.id : "\(machine)~\(pr.id)") // the TUI's projectNodeID
            let mine = shown.filter { $0.projectID == pr.id }
            let agentPanes = mine.filter(\.isAgentPane), terminalPanes = mine.filter { !$0.isAgentPane }
            let agents = paneForest(agentPanes, machine)
            let terminals = paneForest(terminalPanes, machine)
            let all = allBranches.contains(pk)
            let (listed, hidden) = listedBranches(pr, panes: mine, all: all, now: now)
            var branches = listed.map { b in
                TreeNode(id: "b:\(pk):\(b.name)", kind: .branch(project: pk, name: b.name, checkedOut: b.worktree != nil),
                         title: b.name, badge: branchBadge(b),
                         parts: branchBadgeParts(b, worktree: pr.worktrees?.first { $0.branch == b.name }, isBase: b.name == pr.base,
                                                 agents: mine.filter { $0.branch == b.name && $0.running }.compactMap { $0.agent?.state }))
            }
            // What is left out is said, as the TUI's "… N more", and a
            // click lists it; listed, a click puts it away again.
            if hidden > 0 {
                branches.append(TreeNode(id: "more:\(pk)", kind: .more(project: pk, count: hidden), title: "… \(hidden) more"))
            } else if all, listedBranches(pr, panes: mine, all: false, now: now).hidden > 0 {
                branches.append(TreeNode(id: "more:\(pk)", kind: .more(project: pk, count: 0), title: "Show fewer"))
            }
            var sections: [TreeNode] = []
            if !agents.isEmpty {
                // Every agent, helpers nested under theirs included, as the TUI counts.
                sections.append(TreeNode(id: "s:\(pk):agents", kind: .section("Agents"), title: "Agents", badge: "\(agentPanes.count)",
                                         children: byTeam(agents, panes: agentPanes, machine: machine, project: pk, name: pr.name,
                                                          teams: teams, fold: tui + "/agents", in: ws),
                                         fold: tui + "/agents"))
            }
            if !branches.isEmpty {
                let count = max(pr.branches?.count ?? 0, listed.count)
                sections.append(TreeNode(id: "s:\(pk):branches", kind: .section("Branches"), title: "Branches", badge: "\(count)", children: branches, fold: tui + "/branches"))
            }
            // Each checkout of its own and what clones saved, the TUI's
            // Worktrees: folded until opened, since its line is the figure
            // and its rows repeat branches listed just above.
            let linked = linkedWorktrees(pr)
            if !linked.isEmpty {
                let rows = linked.map { w in
                    TreeNode(id: "w:\(pk):\(w.path)", kind: .branch(project: pk, name: w.branch ?? "", checkedOut: true),
                             title: w.branch ?? "", parts: worktreeBadgeParts(w))
                }
                let total = linked.reduce(Int64(0)) { $0 + ($1.saved ?? 0) }
                sections.append(TreeNode(id: "s:\(pk):worktrees", kind: .section("Worktrees"), title: "Worktrees",
                                         detail: total > 0 ? savedShort(total) : "", badge: "\(linked.count)",
                                         children: rows, fold: tui + "/worktrees", foldDefault: false))
            }
            if !terminals.isEmpty {
                sections.append(TreeNode(id: "s:\(pk):terminals", kind: .section("Terminals"), title: "Terminals", badge: "\(terminalPanes.count)", children: terminals, fold: tui + "/terminals"))
            }
            // Its files, as the TUI lists them, before its sessions.
            sections.append(TreeNode(id: "s:\(pk):files", kind: .files(pk), title: "Files"))
            if let n = sessions[pk], n > 0 {
                sections.append(TreeNode(id: "s:\(pk):sessions", kind: .sessions(pk), title: "Sessions", badge: "\(n)"))
            }
            projectNodes.append(TreeNode(id: "p:\(pk)", kind: .project(pk), title: pr.name,
                                         badge: attention(mine),
                                         children: sections, fold: tui, foldDefault: !mine.isEmpty))
        }
        // A group task's agent works at the task's folder, in no project,
        // and is listed under its task rather than in CLI. A pane this
        // workspace shows in a project it does not is under no project row
        // here, so it is in CLI, as the TUI's machineRows puts it.
        let taskPanes = Set(groups.flatMap { ($0.tasks ?? []).flatMap { $0.panes ?? [] } })
        let loose = shown.filter { p in
            guard !taskPanes.contains(p.id) else { return false }
            guard let id = p.projectID, let pr = project(id) else { return true }
            return !(ws?.shows(pr, machine: machine) ?? true)
        }
        // The projects under a Workspace row, the CLI group beside it: the
        // TUI's tree (kindWorkspace, open unless folded).
        var top: [TreeNode] = []
        let workspaceRows = grouped(projectNodes, machine: machine, shown: shown)
        if !workspaceRows.isEmpty {
            top.append(TreeNode(id: "ws:\(machine)", kind: .workspace(machine), title: "Workspace", badge: "\(projectNodes.count)",
                                children: workspaceRows, fold: "m:\(machine)/workspace"))
        }
        // This computer's saved ssh hosts with no session open, after its
        // own terminals, as the TUI lists them under CLI → SSH.
        // Each workspace lists the hosts saved in it, as the TUI's does.
        let listedHosts = machine == "local" ? savedHosts.filter { ws?.shows(host: $0.host) ?? true } : []
        let idle = idleSavedHosts(listedHosts, panes: panes)
        let cli = cliSections(loose: loose, idle: idle, saved: Set(listedHosts.map(\.host)),
                              machine: machine, ws: ws, shown: shown, folders: folders, teams: teams)
        if !cli.isEmpty {
            // Its count is what it lists: panes and saved hosts both.
            top.append(TreeNode(id: "cli:\(machine)", kind: .cli(machine), title: "CLI", badge: "\(loose.count + idle.count)",
                                children: cli, fold: "m:\(machine)/cli"))
        }
        return TreeNode(id: "m:\(machine)", kind: .machine(machine), title: label ?? machine,
                        badge: attention(shown),
                        children: top, fold: "m:\(machine)")
    }

    /// Workspace's rows: each group with its projects under it, in the
    /// group's order, then the projects in none, in their own. A project in
    /// two groups is listed under both, its row's id made its own the
    /// second time so the tree can tell them apart. A group none of whose
    /// projects the workspace shows is left out.
    func grouped(_ projectNodes: [TreeNode], machine: String, shown: [PaneInfo]) -> [TreeNode] {
        let byKey = Dictionary(projectNodes.compactMap { n -> (String, TreeNode)? in
            if case .project(let pk) = n.kind { return (pk, n) }
            return nil
        }, uniquingKeysWith: { a, _ in a })
        var out: [TreeNode] = [], placed: Set<String> = []
        for g in groups {
            var kids: [TreeNode] = []
            for id in g.projects {
                let pk = key(machine, id)
                guard var n = byKey[pk] else { continue }
                if placed.contains(pk) { n.id += "@" + g.name }
                placed.insert(pk)
                kids.append(n)
            }
            guard !kids.isEmpty else { continue }
            let repoCount = kids.count
            kids = (g.tasks ?? []).map { taskNode($0, group: g.name, machine: machine, shown: shown) } + kids
            let taskPanes = Set((g.tasks ?? []).flatMap { $0.panes ?? [] })
            let mine = shown.filter { ($0.projectID.map(g.projects.contains) ?? false) || taskPanes.contains($0.id) }
            out.append(TreeNode(id: "grp:\(machine):\(g.name)", kind: .group(machine: machine, name: g.name), title: g.name,
                                detail: "\(repoCount) repos", badge: attention(mine), children: kids, fold: "grp:\(machine):\(g.name)"))
        }
        return out + projectNodes.filter { n in
            if case .project(let pk) = n.kind { return !placed.contains(pk) }
            return true
        }
    }

    /// Each repo of a group as its row's tooltip says it: its agents by
    /// state, its checkouts beside the main one, and what is uncommitted
    /// across its worktrees — for the panes the workspace shows.
    public func repoSummaries(_ g: GroupInfo, in ws: Workspace? = nil, machine: String = "local") -> [RepoSummary] {
        let shown = self.shown(in: ws, machine: machine)
        return g.projects.compactMap { id -> RepoSummary? in
            guard let pr = project(id) else { return nil }
            var r = RepoSummary(name: pr.name)
            for p in shown where p.projectID == id && p.running {
                switch p.agent?.state {
                case .working: r.working += 1
                case .blocked: r.waiting += 1
                case .done: r.done += 1
                default: break
                }
            }
            for w in pr.worktrees ?? [] {
                if w.main != true { r.checkouts += 1 }
                r.files += w.status?.files ?? 0
                r.added += w.status?.added ?? 0
                r.deleted += w.status?.deleted ?? 0
            }
            return r
        }
    }

    /// A task across a group's repos: its agents (those still listed),
    /// then the task's branch in each repo — the project's own branch, so
    /// a click opens that repo's changes and its badge says its pull
    /// request — and its counts.
    func taskNode(_ t: GroupTask, group: String, machine: String, shown: [PaneInfo]) -> TreeNode {
        let ids = Set(t.panes ?? [])
        let agents = paneForest(shown.filter { ids.contains($0.id) }, machine)
        let repos = t.projects.compactMap { id -> TreeNode? in
            guard let pr = project(id) else { return nil }
            let pk = key(machine, id)
            let b = pr.branches?.first { $0.name == t.branch } ?? BranchInfo(name: t.branch)
            return TreeNode(id: "gtb:\(machine):\(group):\(t.branch):\(id)", kind: .branch(project: pk, name: t.branch, checkedOut: true),
                            title: pr.name, badge: branchBadge(b),
                            parts: branchBadgeParts(b, worktree: pr.worktrees?.first { $0.branch == t.branch }, isBase: false,
                                                    agents: shown.filter { $0.projectID == id && $0.branch == t.branch && $0.running }.compactMap { $0.agent?.state }))
        }
        let mine = shown.filter { ids.contains($0.id) || ($0.projectID.map(t.projects.contains) ?? false) && $0.branch == t.branch }
        return TreeNode(id: "gt:\(machine):\(group):\(t.branch)", kind: .groupTask(machine: machine, group: group, branch: t.branch),
                        title: t.branch, detail: t.merge?.state == "merged" ? "merged" : "\(t.projects.count) repos", badge: attention(mine), children: agents + repos,
                        fold: "gt:\(machine):\(group):\(t.branch)")
    }

    /// The group task a pane belongs to, by its group and branch.
    public func groupTask(of pane: String) -> (group: String, task: GroupTask)? {
        for g in groups {
            if let t = (g.tasks ?? []).first(where: { ($0.panes ?? []).contains(pane) }) { return (g.name, t) }
        }
        return nil
    }

    /// The CLI's sections, as the TUI splits it (tree.go): Agents,
    /// Terminals and SSH, each holding its folders — those the workspace
    /// shows, folded until opened — and then what is in none. An SSH folder
    /// holds saved hosts as well as sessions: a host's sessions are listed
    /// in its folder, and the host itself while none is open, and a host's
    /// place is settled before any session's (sshSectionRows). A section
    /// with nothing in it, not even an empty folder, is left out.
    func cliSections(loose: [PaneInfo], idle: [SavedHost], saved: Set<String>, machine: String, ws: Workspace?, shown: [PaneInfo],
                     folders: [String: [Folder]], teams: [AgentTeam] = []) -> [TreeNode] {
        let agents = loose.filter(\.isAgentPane)
        let ssh = loose.filter { !$0.isAgentPane && $0.isSSH }
        let terms = loose.filter { !$0.isAgentPane && !$0.isSSH }
        func listed(_ sec: FolderSection) -> [Folder] {
            let k = folderKey(machine: machine, section: sec)
            return (folders[k] ?? []).filter { ws?.shows(folder: $0, key: k, panes: shown) ?? true }
        }
        func folderNode(_ sec: FolderSection, _ f: Folder, _ kids: [TreeNode], count: Int) -> TreeNode {
            let k = folderKey(machine: machine, section: sec)
            return TreeNode(id: "folder:\(machine):\(sec.rawValue):\(f.name)", kind: .folder(machine: machine, section: sec, name: f.name),
                            title: f.name, badge: count > 0 ? "\(count)" : "", children: kids,
                            fold: folderFold(k, f.name), foldDefault: false)
        }
        func hostNode(_ h: SavedHost) -> TreeNode {
            TreeNode(id: "host:\(h.host)", kind: .savedHost(h.host), title: h.title, detail: h.host, badge: "saved")
        }
        var out: [TreeNode] = []
        func section(_ sec: FolderSection, _ kids: [TreeNode], count: Int) {
            guard !kids.isEmpty else { return }
            let word = sec == .ssh ? "ssh" : sec == .agents ? "agents" : "terminals"
            out.append(TreeNode(id: "cs:\(machine):\(sec.rawValue)", kind: .cliSection(machine: machine, section: sec), title: sec.title,
                                badge: count > 0 ? "\(count)" : "", children: kids, fold: "m:\(machine)/\(word)"))
        }
        for (sec, panes) in [(FolderSection.agents, agents), (.terminals, terms)] {
            var taken: Set<String> = []
            var kids: [TreeNode] = []
            for f in listed(sec) {
                let mine = f.claim(panes, taken: &taken)
                kids.append(folderNode(sec, f, paneForest(mine, machine), count: mine.count))
            }
            let rest = paneForest(panes.filter { !taken.contains($0.id) }, machine)
            // CLI's agents under their teams too, as a project's are: an
            // agent of a project the workspace does not show is listed
            // here, and its team was nowhere in the workspace's tree.
            kids += sec == .agents
                ? byTeam(rest, panes: panes, machine: machine, project: key(machine, "cli"), name: nil, teams: teams,
                         fold: "m:\(machine)/agents", in: ws)
                : rest
            section(sec, kids, count: panes.count)
        }
        // SSH: a saved host's folder first, then each folder's own panes.
        let fs = listed(.ssh)
        var folderOf: [String: Int] = [:]
        for (i, f) in fs.enumerated() {
            for h in f.hosts where folderOf[h] == nil && saved.contains(h) { folderOf[h] = i }
        }
        var taken: Set<String> = []
        var mine = Array(repeating: [PaneInfo](), count: fs.count)
        for p in ssh {
            if let t = p.sshTarget, let i = folderOf[t] {
                mine[i].append(p)
                taken.insert(p.id)
            }
        }
        for (i, f) in fs.enumerated() { mine[i] += f.claim(ssh, taken: &taken) }
        var kids: [TreeNode] = []
        for (i, f) in fs.enumerated() {
            let hosts = idle.filter { folderOf[$0.host] == i }
            kids.append(folderNode(.ssh, f, paneForest(mine[i], machine) + hosts.map(hostNode), count: mine[i].count + hosts.count))
        }
        kids += paneForest(ssh.filter { !taken.contains($0.id) }, machine)
        kids += idle.filter { folderOf[$0.host] == nil }.map(hostNode)
        section(.ssh, kids, count: ssh.count + idle.count)
        return out
    }

    /// A machine or project row's counts, as the TUI's attentionBadge:
    /// working, waiting for you, done.
    func attention(_ panes: [PaneInfo]) -> String {
        let working = panes.filter { $0.agent?.state == .working }.count
        let (w, d) = Snapshot(panes: panes).inbox()
        return [working > 0 ? "⠋\(working)" : "", w > 0 ? "⚑\(w)" : "", d > 0 ? "✓\(d)" : ""].filter { !$0.isEmpty }.joined(separator: " ")
    }

    /// A project's agents under their teams, in config.toml's order, then
    /// any team put on a pane by hand, then "No team" — or as they are
    /// when none of them is in a team, so a project nobody sorted looks
    /// as it always did. Helpers stay under the agent that started them.
    /// name nil: CLI's agents, each in its own project (or none) and
    /// matched by that; a team is drawn there only with an agent in it,
    /// since a CLI team row has no project to start a new agent in.
    func byTeam(_ roots: [TreeNode], panes: [PaneInfo], machine: String, project pk: String, name: String?,
                teams: [AgentTeam], fold: String, in ws: Workspace? = nil) -> [TreeNode] {
        let byKey = Dictionary(panes.map { (key(machine, $0.id), $0) }, uniquingKeysWith: { a, _ in a })
        func team(_ n: TreeNode) -> String? {
            guard case .agent(let k) = n.kind, let p = byKey[k] else { return nil }
            let projectName = name ?? p.projectID.flatMap { project($0)?.name }
            return teamFor(teams, set: p.team, project: projectName, branch: p.branch)
        }
        let placed = roots.map { (node: $0, team: team($0)) }
        guard placed.contains(where: { $0.team != nil }) else { return roots }
        func count(_ n: TreeNode) -> Int {
            var c = 0
            if case .agent = n.kind { c = 1 }
            return c + (n.children ?? []).reduce(0) { $0 + count($1) }
        }
        // A team in config.toml with nobody here yet is shown too, so an
        // agent can be started in it — unless its rules name other projects,
        // or it was made in another workspace: teams are config.toml's, for
        // every workspace, and one made in workspace 2 was offered in 1.
        func belongs(_ t: String) -> Bool {
            guard let name else { return false } // CLI: only teams with agents here
            if let ws, !ws.shows(team: t) { return false }
            guard let rule = teams.first(where: { $0.name == t }) else { return false }
            return rule.projects.isEmpty || rule.projects.contains { $0.caseInsensitiveCompare(name) == .orderedSame }
        }
        var out: [TreeNode] = []
        for t in teamNames(teams, panes: panes) + [""] {
            let mine = placed.filter { ($0.team ?? "") == t }.map(\.node)
            guard !mine.isEmpty || (!t.isEmpty && belongs(t)) else { continue }
            out.append(TreeNode(id: "t:\(pk):\(t)", kind: .team(project: pk, name: t), title: t.isEmpty ? "No team" : t,
                                badge: "\(mine.reduce(0) { $0 + count($1) })", children: mine, fold: fold + "/team:" + t))
        }
        return out
    }

    /// Panes as the TUI lists them (tree.go paneRows): each one an agent
    /// started under that agent, when both are in the same list, and an
    /// agent's subagents under it. A pane whose creator is listed elsewhere
    /// stays where it would have been; one descending from itself stops.
    public func paneForest(_ panes: [PaneInfo], _ machine: String) -> [TreeNode] {
        let here = Set(panes.map(\.id))
        var kids: [String: [PaneInfo]] = [:]
        for p in panes {
            if let by = p.createdBy, by != p.id, here.contains(by) { kids[by, default: []].append(p) }
        }
        var seen: Set<String> = []
        func node(_ p: PaneInfo) -> TreeNode? {
            guard seen.insert(p.id).inserted else { return nil }
            var n = paneNode(p, machine)
            let k = key(machine, p.id)
            var under = (kids[p.id] ?? []).compactMap(node)
            if p.running {
                under += (p.agent?.subagents ?? []).map { a in
                    TreeNode(id: "sub:\(k):\(a.id)", kind: .subagent(pane: k, id: a.id), title: a.title,
                             detail: a.description?.isEmpty == false ? (a.type ?? "") : "")
                }
            }
            if !under.isEmpty {
                n.children = under
                n.fold = "pane:" + (machine == "local" ? p.id : "\(machine)~\(p.id)") // the TUI's paneNodeID
            }
            return n
        }
        let roots = panes.filter { p in p.createdBy == nil || p.createdBy == p.id || !here.contains(p.createdBy!) }
        var out = roots.compactMap(node)
        // A pane caught in a loop of creators belongs to no root: still listed.
        out += panes.filter { !seen.contains($0.id) }.compactMap(node)
        return out
    }

    func paneNode(_ p: PaneInfo, _ machine: String) -> TreeNode {
        let k = key(machine, p.id)
        let kind: NodeKind = p.isAgentPane ? .agent(k) : .terminal(k)
        var badge = ""
        switch p.parked == nil ? p.agent?.state : nil {
        case .working: badge = "working"
        case .blocked: badge = "waiting"
        case .done: badge = "done"
        default: badge = p.running ? (p.parked == nil ? "" : "parked") : "exited"
        }
        return TreeNode(id: "pane:\(k)", kind: kind, title: p.displayName, detail: p.branch ?? "", badge: badge)
    }

    /// What opening a task branch shows: its agent, else a terminal already
    /// running in its worktree, else nil — and only then is a new terminal
    /// started there. Clicking the branch again must not start another.
    public func paneFor(branch name: String, project: String) -> String? {
        if let p = panes.first(where: { $0.projectID == project && $0.branch == name && $0.agent != nil && $0.running }) {
            return p.id
        }
        guard let path = self.project(project)?.worktrees?.first(where: { $0.branch == name })?.path else { return nil }
        return panes.first(where: { p in
            guard p.running, let cwd = p.cwd else { return false }
            return cwd == path || cwd.hasPrefix(path + "/")
        })?.id
    }

    /// Branches checked out in a worktree of their own: where an agent's
    /// work is. The main checkout is the project itself.
    public func taskBranches(_ pr: ProjectInfo) -> [BranchInfo] {
        let main = Set((pr.worktrees ?? []).filter { $0.main == true }.compactMap(\.branch))
        let task = (pr.worktrees ?? []).filter { $0.main != true }.compactMap(\.branch)
        let byName = Dictionary((pr.branches ?? []).map { ($0.name, $0) }, uniquingKeysWith: { a, _ in a })
        return task.filter { !main.contains($0) }.map {
            var b = byName[$0] ?? BranchInfo(name: $0)
            if b.worktree == nil { b.worktree = pr.worktrees?.first(where: { w in w.branch == b.name })?.path }
            return b
        }
    }

    /// The branches the sidebar lists, as the TUI picks them (tree.go's
    /// listedBranches): the main checkout's first, then those checked out
    /// in a worktree, the base and those a pane works on, then the ones
    /// committed to in the last two weeks, up to branchesRecent of them,
    /// newest first as the server sends them. all lists every one; hidden
    /// counts what was left out.
    public func listedBranches(_ pr: ProjectInfo, panes: [PaneInfo] = [], all: Bool = false, now: Date = Date()) -> (list: [BranchInfo], hidden: Int) {
        let main = (pr.worktrees ?? []).first { $0.main == true }?.branch
        let worked = Set(panes.compactMap(\.branch))
        let checkedOut = Set((pr.worktrees ?? []).compactMap(\.branch))
        func rank(_ b: BranchInfo) -> Int {
            if b.name == main { return 0 }
            if b.worktree != nil || checkedOut.contains(b.name) { return 1 }
            if b.name == pr.base || worked.contains(b.name) { return 2 }
            return 3
        }
        // A worktree's branch the server has not listed yet is still one.
        var branches = pr.branches ?? []
        let named = Set(branches.map(\.name))
        for w in pr.worktrees ?? [] where w.main != true {
            if let n = w.branch, !named.contains(n) { branches.append(BranchInfo(name: n, worktree: w.path)) }
        }
        let ranked = branches.enumerated().sorted { (rank($0.element), $0.offset) < (rank($1.element), $1.offset) }.map(\.element)
        var list: [BranchInfo] = [], hidden = 0, recent = 0
        for var b in ranked {
            if b.worktree == nil { b.worktree = pr.worktrees?.first { $0.branch == b.name }?.path }
            var keep = all || rank(b) < 3
            if !keep, let c = b.committed, now.timeIntervalSince(c) < branchRecentAge, recent < branchesRecent {
                keep = true
                recent += 1
            }
            if keep { list.append(b) } else { hidden += 1 }
        }
        return (list, hidden)
    }

    func branchBadge(_ b: BranchInfo) -> String {
        var parts: [String] = []
        if let pr = b.pr {
            parts.append("#\(pr.number)" + (pr.checks == "pass" ? "✓" : pr.checks == "fail" ? "✗" : ""))
        }
        if let a = b.baseAhead, a > 0 { parts.append("↑\(a)") }
        return parts.joined(separator: " ")
    }
}

// MARK: - The palette

public enum PaletteAction: Equatable, Sendable {
    /// A file of a checkout, opened in that machine's $EDITOR.
    case file(machine: String, root: String, path: String)
    case pane(String) // key(machine, pane)
    case project(String) // key(machine, project)
    case branch(project: String, name: String)
    case command(String) // a menu command's identifier
    /// A claude.ai artifact, opened in its agent's Artifacts tab.
    case artifact(machine: String, url: String)
}

public struct PaletteItem: Equatable, Sendable {
    public var title: String
    public var detail: String
    public var kind: String // "agent name", "terminal", "project", "branch", or a shortcut
    public var action: PaletteAction
    public var waiting: Bool = false
}

/// The commands the palette lists, by identifier, with their shortcut.
public let paletteCommands: [(id: String, title: String, keys: String)] = [
    ("newTask", "New Task (Branch, Worktree and Agent)…", "⌘N"),
    ("startAgent", "Start an Agent Here", "⇧⌘N"),
    ("newTab", "New Terminal Tab", "⌘T"),
    ("addProject", "Add Project…", "⌘O"),
    ("sshToHost", "SSH to a Host…", "⇧⌘H"),
    ("addMachine", "Add Machine…", "⇧⌘M"),
    ("newSandbox", "New Sandbox (a Machine in the Cloud)…", ""),
    ("splitRight", "Split Right", "⌘D"),
    ("splitDown", "Split Down", "⇧⌘D"),
    ("splitRightBrowser", "Split Right with Browser", "⌥⌘D"),
    ("splitDownBrowser", "Split Down with Browser", "⌥⇧⌘D"),
    ("artifacts", "Show Artifacts of This Agent", "⌥⌘A"),
    ("artifactsAll", "Show Artifacts on This Mac", ""),
    ("splitRightAgent", "Split Right with Agent", ""),
    ("closeSplit", "Close Split", "⌘W"),
    ("floatPane", "Float the Focused Pane", "⌥⌘L"),
    ("scratch", "Show or Hide the Scratch Layer", "⌥Space"),
    ("dockFloat", "Dock the Floating Pane Beside the Focused One", "⌥⌘↩"),
    ("floatTab", "Make the Floating Pane a Tab", "⌥⌘T"),
    ("hideFloat", "Hide the Floating Pane", ""),
    ("workbench", "Open Workbench (Files, Terminal, Chat and Agent)", "⌥⌘B"),
    ("bench:ide", "Workbench: IDE Layout", "⌥⌘1"),
    ("bench:chat", "Workbench: Chat First Layout", "⌥⌘2"),
    ("bench:agent", "Workbench: Agent Layout", "⌥⌘3"),
    ("bench:jetbrains", "Workbench: JetBrains Layout", "⌥⌘4"),
    ("nextWaiting", "Next Agent Waiting for You", "⌘."),
    ("activity", "Activity: Every Agent Waiting, Working or Done", "⇧⌘."),
    ("copyMode", "Copy Mode (Select a Pane's History from the Keyboard)", "⇧⌘C"),
    ("nextTab", "Next Tab", "⇧⌘]"),
    ("previousTab", "Previous Tab", "⇧⌘["),
    ("toggleSidebar", "Show or Hide the Sidebar", "⌃⌘S"),
    ("focusSidebar", "Go to the Sidebar (its keys: ↑↓ ⏎ t c n)", "⌘0"),
    ("biggerFont", "Terminal Text Bigger / Smaller / Default", "⌘+ ⌘− ⌃⌘0"),
    ("biggerText", "Window Text Bigger / Smaller / Default", "⇧⌘+ ⇧⌘− ⌃⇧⌘0"),
    ("checkForUpdates", "Check for Updates…", ""),
    ("systemMonitor", "System Monitor (CPU, Memory, Processes)", "⌥⌘M"),
    ("integrations", "Integrations (CircleCI, GitLab CI, trackers…)", ""),
    ("openTUI", "Run in Terminal", ""),
]

/// ⌘K's commands; without the workbench's chat (chatEnabled), not its
/// Chat First layout.
public func paletteCommandItems(chat: Bool = true) -> [PaletteItem] {
    paletteCommands.filter { chat || $0.id != "bench:" + BenchLayout.chat.rawValue }
        .map { c in
            let title = chat || c.id != "workbench" ? c.title : "Open Workbench (Files, Terminal and Agent)"
            return PaletteItem(title: title, detail: "", kind: c.keys, action: .command(c.id))
        }
}

extension Snapshot {
    /// What one machine gives the palette: agents waiting for you, the other
    /// panes, then the projects and their task branches. label names the
    /// machine in each item's detail, for a window showing more than one.
    /// among is every machine in machines.json, for paneRef.
    public func paletteItems(machine: String = "local", label: String? = nil, in ws: Workspace? = nil,
                             among: [MachineEntry] = [])
        -> (waiting: [PaletteItem], panes: [PaletteItem], places: [PaletteItem]) {
        var waiting: [PaletteItem] = [], others: [PaletteItem] = [], places: [PaletteItem] = []
        let names = Dictionary(projects.map { ($0.id, $0.name) }, uniquingKeysWith: { a, _ in a })
        for p in shown(in: ws, machine: machine) {
            // Its ID last, as the commands take it: typing p12 finds it. On
            // another machine that is busybox:p12, which names the machine
            // already.
            let ref = paneRef(machine: machine, label: label, pane: p.id, among: among)
            let shownLabel = label.map { ref.hasPrefix($0 + ":") ? "" : $0 }
            let detail = [p.projectID.flatMap { names[$0] }, p.branch, shownLabel, ref]
                .compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
            var item = PaletteItem(title: p.displayName, detail: detail, kind: p.agent?.name ?? "terminal", action: .pane(key(machine, p.id)))
            if p.agent?.state == .blocked {
                item.waiting = true
                waiting.append(item)
            } else {
                others.append(item)
            }
        }
        for pr in projects where ws?.shows(pr, machine: machine) ?? true {
            let pk = key(machine, pr.id)
            places.append(PaletteItem(title: pr.name, detail: label ?? "", kind: "project", action: .project(pk)))
            for b in taskBranches(pr) {
                places.append(PaletteItem(title: b.name, detail: [pr.name, label].compactMap { $0 }.joined(separator: " · "),
                                          kind: "branch", action: .branch(project: pk, name: b.name)))
            }
        }
        return (waiting, others, places)
    }

    /// Everything the palette lists for this one machine, then the commands.
    public func paletteItems(in ws: Workspace? = nil) -> [PaletteItem] {
        let (w, p, pl) = paletteItems(machine: "local", label: nil, in: ws)
        return w + p + pl + paletteCommandItems()
    }
}

/// Narrows the palette to what matches: every word of the query somewhere
/// in an item, and a title that starts with the query (or has a word
/// starting with it) before one that only contains it — as the TUI's
/// palette does.
public func filterPalette(_ items: [PaletteItem], query: String) -> [PaletteItem] {
    let q = query.trimmingCharacters(in: .whitespaces).lowercased()
    if q.isEmpty { return items }
    let words = q.split(separator: " ").map(String.init)
    var hits: [(rank: Int, i: Int)] = []
    for (i, it) in items.enumerated() {
        let hay = "\(it.title) \(it.detail) \(it.kind)".lowercased()
        guard words.allSatisfy({ hay.contains($0) }) else { continue }
        let title = it.title.lowercased()
        let rank = title.hasPrefix(q) || title.contains(" " + q) ? 0 : title.contains(q) ? 1 : 2
        hits.append((rank, i))
    }
    return hits.sorted { $0.rank != $1.rank ? $0.rank < $1.rank : $0.i < $1.i }.map { items[$0.i] }
}

extension Snapshot {
    /// The port a pane's checkout is given (CONCH_PORT), for its header:
    /// the worktree the pane's folder is in, the deepest if several hold
    /// it; nil for none, or one not given a port yet.
    public func port(of p: PaneInfo) -> Int? {
        guard let cwd = p.cwd, !cwd.isEmpty else { return nil }
        var best: WorktreeInfo?
        for pr in projects {
            for wt in pr.worktrees ?? [] where (wt.port ?? 0) > 0 && (cwd == wt.path || cwd.hasPrefix(wt.path + "/")) {
                if wt.path.count > (best?.path.count ?? -1) { best = wt }
            }
        }
        return best?.port
    }

    /// The agents running on a machine, each once, in the order the tree
    /// lists them: what a folded machine's row shows of what it holds.
    public func agentNames(in ws: Workspace? = nil, machine: String = "local") -> [String] {
        var seen: Set<String> = []
        var out: [String] = []
        for p in shown(in: ws, machine: machine) where p.running {
            if let a = p.agent?.name, seen.insert(a).inserted { out.append(a) }
        }
        return out
    }
}

/// Palette items for files fs.find found in a project's checkout: the name
/// first, then where it is. label names the machine, for a window showing
/// more than one.
public func fileItems(_ found: FindResult, machine: String, project: String, label: String? = nil) -> [PaletteItem] {
    (found.paths ?? []).map { path in
        let name = (path as NSString).lastPathComponent
        let dir = (path as NSString).deletingLastPathComponent
        let where_ = [project + (dir.isEmpty ? "" : " · " + dir), label ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
        return PaletteItem(title: name, detail: where_, kind: "file", action: .file(machine: machine, root: found.root, path: path))
    }
}

/// How wide the sidebar may be dragged: wide enough for a name and its
/// branch, never so wide the panes have nothing.
public let sidebarRange: ClosedRange<Double> = 200...560

/// The sidebar's width until it is dragged: the mock's.
public let sidebarDefault: Double = 260

public func clampSidebar(_ w: Double) -> Double {
    guard w.isFinite else { return sidebarDefault }
    return min(max(w, sidebarRange.lowerBound), sidebarRange.upperBound)
}

/// The workspace a ui.json's TUI was last on (active_space): 0, the first,
/// when it says none.
public func activeWorkspace(uiJSON data: Data?) -> Int {
    struct UI: Decodable { var active_space: Int? }
    return data.flatMap { try? JSONDecoder().decode(UI.self, from: $0) }?.active_space ?? 0
}

extension Snapshot {
    /// The agents waiting for you here — direction C's "Needs you" — those
    /// the workspace shows, the longest waiting first.
    public func needsYou(in ws: Workspace? = nil, machine: String = "local") -> [PaneInfo] {
        shown(in: ws, machine: machine).filter { $0.agent?.state == .blocked && $0.running }
            .sorted { ($0.agent?.since ?? .distantPast) < ($1.agent?.since ?? .distantPast) }
    }

    /// Where a waiting agent is, for its card: its project and branch.
    public func place(of p: PaneInfo) -> String {
        [p.projectID.flatMap { project($0)?.name } ?? "", p.branch ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

/// What a waiting agent's card calls its question, from what the agent
/// said it wants: a permission, an answer, or just waiting.
public func questionKind(_ message: String?) -> String {
    let m = (message ?? "").lowercased()
    if m.contains("permission") || m.contains("allow") || m.contains("approve") { return "permission" }
    if m.contains("input") || m.contains("question") || m.contains("answer") { return "question" }
    return "waiting"
}

/// A waiting agent's question as its card says it: without the "answer:"
/// an agent's notification starts with, and without the choices listed at
/// its end — "(hello · hi)" — which the card's buttons already are.
public func cardText(_ text: String, choices: [Choice]) -> String {
    var t = text.trimmingCharacters(in: .whitespacesAndNewlines)
    // "answer:" is how an agent's notification starts; "? " how Gemini CLI
    // heads a question.
    for lead in ["answer:", "Answer:", "? "] where t.hasPrefix(lead) {
        t = String(t.dropFirst(lead.count)).trimmingCharacters(in: .whitespaces)
    }
    if t.hasSuffix(")"), let open = t.range(of: " (", options: .backwards) {
        let inside = t[open.upperBound..<t.index(before: t.endIndex)]
        let parts = inside.components(separatedBy: " · ").map { $0.trimmingCharacters(in: .whitespaces) }
        let labels = Set(choices.map(\.label))
        if parts.count >= 2, !labels.isEmpty, parts.allSatisfy({ labels.contains($0) }) {
            t = String(t[..<open.lowerBound])
        }
    }
    return t
}

/// How long after it starts a pane that fails is kept, so its error can be
/// read: the TUI's launchWindow.
public let launchWindow: TimeInterval = 10

/// Whether a pane whose program has just exited should be closed, as the
/// TUI closes one (model.go, EventPaneExited): a shell's exit, an ssh
/// logout, an agent's /exit — anything but a failure in its first seconds,
/// which stays so its error can be read, and a check that failed, whose
/// output is its report.
public func closesOnExit(_ p: PaneInfo, now: Date = Date()) -> Bool {
    guard p.state == "exited" else { return false }
    let code = p.exitCode ?? 0
    if code != 0, let c = p.created, now.timeIntervalSince(c) < launchWindow { return false }
    // A check, or a sandbox New Sandbox… is making, that failed: its last
    // lines say why, and a sandbox that failed to set up ran for a minute
    // first — past the launch window — so its tab closed with the reason.
    if code != 0, p.name.hasPrefix("check · ") || p.name.hasPrefix("sandbox create · ") { return false }
    // ▶ Run's build that failed: its errors are what the status bar points
    // to. Not one stopped with Ctrl-C (130, or -1 from the signal itself).
    if code > 0, code != 130, p.name.hasPrefix("Run · ") { return false }
    return true
}

/// One part of a row's badge, and what it says, which sets its colour.
public struct BadgePart: Equatable, Sendable {
    public enum Tone: Equatable, Sendable { case muted, ok, warn, err, work, merged, added, removed }
    public var text: String
    public var tone: Tone
    public init(_ text: String, _ tone: Tone) {
        self.text = text
        self.tone = tone
    }
}

/// A project's checkouts other than the main one that are on a branch,
/// as the TUI lists them under Worktrees: a detached one (a triage run's)
/// is the server's, not somebody's work.
public func linkedWorktrees(_ pr: ProjectInfo) -> [WorktreeInfo] {
    (pr.worktrees ?? []).filter { $0.main != true && !($0.branch ?? "").isEmpty }
}

/// A worktree's row under Worktrees: its changes, then what its clones
/// saved, in green — the TUI's.
public func worktreeBadgeParts(_ w: WorktreeInfo) -> [BadgePart] {
    var out: [BadgePart] = []
    if let st = w.status, (st.files ?? 0) > 0 {
        if let a = st.added, a > 0 { out.append(BadgePart("+\(a)", .added)) }
        if let d = st.deleted, d > 0 { out.append(BadgePart("−\(d)", .removed)) }
    }
    if let n = w.saved, n > 0 { out.append(BadgePart(savedShort(n), .ok)) }
    return out
}

/// A size for a tree row, the TUI's savedShort: one decimal only while
/// it says something.
public func savedShort(_ n: Int64) -> String {
    let units: [(Int64, String)] = [(1 << 40, "T"), (1 << 30, "G"), (1 << 20, "M"), (1 << 10, "K")]
    for (size, unit) in units where n >= size {
        let v = Double(n) / Double(size)
        return v < 10 ? String(format: "%.1f%@", v, unit) : String(format: "%.0f%@", v, unit)
    }
    return "\(n)B"
}

/// What git left unfinished, in a word beside the branch (gitx.OperationWord).
public func operationWord(_ op: String) -> String {
    switch op {
    case "rebase": return "rebasing"
    case "merge": return "merging"
    case "cherry-pick": return "cherry-picking"
    case "revert": return "reverting"
    case "am": return "applying patches"
    default: return op
    }
}

/// A branch row's badge, as the TUI's (view.go branchParts): its agents'
/// state, worst first; a rebase or merge in progress; conflicts or uncommitted changes; its pull request
/// (merged, closed, draft, its checks); gone, or how far it is ahead of
/// and behind the base (the base itself against its upstream).
public func branchBadgeParts(_ b: BranchInfo, worktree w: WorktreeInfo?, isBase: Bool, agents: [AgentState]) -> [BadgePart] {
    var out: [BadgePart] = []
    if agents.contains(.blocked) { out.append(BadgePart("!", .warn)) }
    else if agents.contains(.working) { out.append(BadgePart("⠋", .work)) }
    else if agents.contains(.done) { out.append(BadgePart("✓", .ok)) }
    if let op = w?.operation, !op.isEmpty { out.append(BadgePart(operationWord(op), .warn)) }
    if let st = w?.status {
        if let c = st.conflicts, c > 0 {
            out.append(BadgePart("⚠\(c)", .err))
        } else if let f = st.files, f > 0 {
            let add = st.added ?? 0, del = st.deleted ?? 0
            if add > 0 { out.append(BadgePart("+\(add)", .added)) }
            if del > 0 { out.append(BadgePart("−\(del)", .removed)) }
            if add == 0 && del == 0 { out.append(BadgePart("~\(f)", .warn)) }
        }
    }
    if let pr = b.pr {
        let n = "#\(pr.number)"
        switch (pr.state ?? "", pr.draft ?? false, pr.checks ?? "") {
        case ("MERGED", _, _): out.append(BadgePart(n, .merged))
        case ("CLOSED", _, _): out.append(BadgePart(n + "×", .muted))
        case (_, true, _): out.append(BadgePart(n, .muted))
        case (_, _, "pass"): out.append(BadgePart(n + "✓", .ok))
        case (_, _, "fail"): out.append(BadgePart(n + "✗", .err))
        case (_, _, "pending"): out.append(BadgePart(n + "●", .warn))
        default: out.append(BadgePart(n, .work))
        }
    }
    if b.gone == true {
        out.append(BadgePart("gone", .err))
    } else if !isBase, (b.baseAhead ?? 0) > 0 || (b.baseBehind ?? 0) > 0 {
        let a = b.baseAhead ?? 0, d = b.baseBehind ?? 0
        out.append(BadgePart((a > 0 ? "↑\(a)" : "") + (d > 0 ? "↓\(d)" : ""), .muted))
    } else if isBase, (b.ahead ?? 0) > 0 || (b.behind ?? 0) > 0 {
        out.append(BadgePart("⇡\(b.ahead ?? 0)⇣\(b.behind ?? 0)", .muted))
    }
    return out
}

/// Whether a pane whose terminal view has ended — `conch attach` exits on
/// any key once the program is over ("· any key closes") — should now be
/// closed: its program has exited, so the key was the person closing it.
/// A pane still running had only its view end (a reload, a dropped
/// connection), and gets a fresh view instead.
public func closesWhenViewEnds(_ p: PaneInfo?) -> Bool {
    guard let p else { return false }
    return !p.running && p.state == "exited"
}

/// A pane row's badge when it is not an agent at work (the TUI's
/// paneGlyph): how it ended — exited, or exit N and failed in red — or a
/// terminal's activity or silence alert; nil leaves the state pill.
public func paneEndBadge(_ p: PaneInfo) -> BadgePart? {
    if !p.running {
        let code = p.exitCode ?? 0
        return code == 0 ? BadgePart("exited", .muted) : BadgePart("exit \(code)", .err)
    }
    if let a = p.agent {
        // Parked: its program ended to save memory; opening it brings it back.
        if p.parked != nil { return BadgePart("parked", .muted) }
        if a.failed == true && (a.state == .done || a.state == .idle) { return BadgePart("failed", .err) }
        return nil
    }
    switch p.alert {
    case "activity": return BadgePart("# output", .warn)
    case "silence": return BadgePart("~ quiet", .warn)
    default: return nil
    }
}

/// A workspace's running panes, for its tab in the toolbar: its tooltip
/// says them, and a tab whose agent waits for you carries a dot.
public struct WorkspaceSummary: Equatable, Sendable {
    public var agents = 0
    public var terminals = 0
    public var waiting = 0

    public init(agents: Int = 0, terminals: Int = 0, waiting: Int = 0) {
        self.agents = agents
        self.terminals = terminals
        self.waiting = waiting
    }

    public static func + (a: Self, b: Self) -> Self {
        Self(agents: a.agents + b.agents, terminals: a.terminals + b.terminals, waiting: a.waiting + b.waiting)
    }

    /// "2 agents, 1 terminal · 1 waiting for you", or "nothing running".
    public var text: String {
        func n(_ c: Int, _ w: String) -> String { "\(c) \(w)\(c == 1 ? "" : "s")" }
        var parts: [String] = []
        if agents > 0 { parts.append(n(agents, "agent")) }
        if terminals > 0 { parts.append(n(terminals, "terminal")) }
        guard !parts.isEmpty else { return "nothing running" }
        return parts.joined(separator: ", ") + (waiting > 0 ? " · \(waiting) waiting for you" : "")
    }
}

/// One repo of a group, for the group row's tooltip.
public struct RepoSummary: Equatable, Sendable {
    public var name: String
    public var working = 0, waiting = 0, done = 0
    /// Worktrees besides the main checkout: branches being worked on.
    public var checkouts = 0
    public var files = 0, added = 0, deleted = 0

    public init(name: String) { self.name = name }

    /// "spring — 2 working, 1 waiting · 1 branch checked out · 3 files changed (+40 −2)".
    public var line: String {
        var agents: [String] = []
        if working > 0 { agents.append("\(working) working") }
        if waiting > 0 { agents.append("\(waiting) waiting") }
        if done > 0 { agents.append("\(done) done") }
        var parts = [agents.isEmpty ? "no agents" : agents.joined(separator: ", ")]
        if checkouts > 0 { parts.append("\(checkouts) branch\(checkouts == 1 ? "" : "es") checked out") }
        if files > 0 { parts.append("\(files) file\(files == 1 ? "" : "s") changed (+\(added) −\(deleted))") }
        return name + " — " + parts.joined(separator: " · ")
    }
}

/// The providers installed as files in a providers folder
/// ($CONCH_HOME/providers/NAME.toml), by name: what makes a machine
/// "NAME:ID" a sandbox, as sandbox.Known does in conch. A name that is
/// not one conch would take is left out.
public func installedSandboxProviders(dir: String, fm: FileManager = .default) -> Set<String> {
    guard let names = try? fm.contentsOfDirectory(atPath: dir) else { return [] }
    var out: Set<String> = []
    for n in names where n.hasSuffix(".toml") {
        let p = String(n.dropLast(".toml".count))
        if !p.isEmpty, p.allSatisfy({ ($0 >= "a" && $0 <= "z") || ($0 >= "0" && $0 <= "9") || $0 == "-" || $0 == "_" }) {
            out.insert(p)
        }
    }
    return out
}
