import Foundation

// The ssh hosts kept in the TUI's tree (internal/tui/ssh.go, sshhosts.go):
// ui.json's saved_ssh, the plain list older builds read, with a host's
// name and ssh options beside it in ssh_hosts. A saved host is listed under
// CLI while no session to it is running, and a click logs in to it again.

public struct SavedHost: Equatable, Sendable {
    public var host: String
    public var name: String?
    public var args: [String]

    public init(host: String, name: String? = nil, args: [String] = []) {
        self.host = host
        self.name = name
        self.args = args
    }

    public var title: String { (name ?? "").isEmpty ? host : name! }
}

/// The saved hosts in a ui.json, in its order, each once; a word ssh would
/// read as an option rather than a host is left out, as the TUI leaves it.
public func loadSavedHosts(uiJSON data: Data?) -> [SavedHost] {
    guard let data, let ui = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return [] }
    let info = ui["ssh_hosts"] as? [String: [String: Any]] ?? [:]
    var out: [SavedHost] = []
    for case let h as String in ui["saved_ssh"] as? [Any] ?? [] {
        let host = h.trimmingCharacters(in: .whitespaces)
        guard !host.isEmpty, !host.hasPrefix("-"), !host.contains(" "), !out.contains(where: { $0.host == host }) else { continue }
        out.append(SavedHost(host: host, name: info[host]?["name"] as? String, args: info[host]?["args"] as? [String] ?? []))
    }
    return out
}

/// ui.json with a host saved (its name and options with it), in its place
/// when it was saved already, or, save false, forgotten — the rest of the
/// file as it was.
public func savingHost(_ h: SavedHost, save: Bool = true, in data: Data?) throws -> Data {
    var ui: [String: Any] = [:]
    if let data, !data.isEmpty {
        guard let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw ConchError(code: "ui.json", message: "ui.json is not what conch writes; not changing it")
        }
        ui = obj
    }
    var saved = (ui["saved_ssh"] as? [String]) ?? []
    var info = ui["ssh_hosts"] as? [String: Any] ?? [:]
    // One saved already keeps its place in the list.
    let at = saved.firstIndex(of: h.host)
    saved.removeAll { $0 == h.host }
    info.removeValue(forKey: h.host)
    if save {
        saved.insert(h.host, at: min(at ?? saved.count, saved.count))
        var i: [String: Any] = [:]
        if let n = h.name, !n.isEmpty { i["name"] = n }
        if !h.args.isEmpty { i["args"] = h.args }
        if !i.isEmpty { info[h.host] = i }
    }
    ui["saved_ssh"] = saved
    if info.isEmpty { ui.removeValue(forKey: "ssh_hosts") } else { ui["ssh_hosts"] = info }
    if !save { forgetHostEverywhere(h.host, in: &ui) }
    return try JSONSerialization.data(withJSONObject: ui, options: [.prettyPrinted, .sortedKeys])
}

/// A forgotten host out of every folder and every workspace's list too, as
/// the TUI's forgetSSH does: left there, a host saved again later came
/// back in its old folder and in workspaces it had been taken out of.
func forgetHostEverywhere(_ host: String, in ui: inout [String: Any]) {
    if var all = ui["folders"] as? [String: Any] {
        for (key, v) in all {
            guard var list = v as? [[String: Any]] else { continue }
            for i in list.indices {
                guard var mems = list[i]["members"] as? [[String: Any]] else { continue }
                mems.removeAll { $0["host"] as? String == host }
                if mems.isEmpty { list[i].removeValue(forKey: "members") } else { list[i]["members"] = mems }
            }
            all[key] = list
        }
        ui["folders"] = all
    }
    func drop(_ space: inout [String: Any]) {
        guard var hosts = space["hosts"] as? [String] else { return }
        hosts.removeAll { $0 == host }
        if hosts.isEmpty { space.removeValue(forKey: "hosts") } else { space["hosts"] = hosts }
    }
    if var first = ui["first_space"] as? [String: Any] {
        drop(&first)
        ui["first_space"] = first
    }
    if var spaces = ui["spaces"] as? [[String: Any]] {
        for i in spaces.indices { drop(&spaces[i]) }
        ui["spaces"] = spaces
    }
}

/// ui.json with saved host h listed in workspace ws ("first" for the
/// first), as the TUI's joinHost: a host saved in workspace 2 is that
/// workspace's, not every one's. keepInFirst keeps it in the first too
/// when the first listed it before, so saving it again elsewhere does not
/// take it away from there.
public func joiningHost(_ h: String, workspace ws: String, keepInFirst: Bool, in data: Data?) throws -> Data {
    try joiningSpace("hosts", h, workspace: ws, keepInFirst: keepInFirst, in: data)
}

/// ui.json with machine id listed in workspace ws, as the TUI's
/// joinMachineTo: a machine added in workspace 2, or brought there, shows
/// there; keepInFirst as for a host.
public func joiningMachine(_ id: String, workspace ws: String, keepInFirst: Bool, in data: Data?) throws -> Data {
    try joiningSpace("machines", id, workspace: ws, keepInFirst: keepInFirst, in: data)
}

func joiningSpace(_ field: String, _ item: String, workspace ws: String, keepInFirst: Bool, in data: Data?) throws -> Data {
    var ui = try FolderEdit.read(data)
    func add(_ l: inout [String]) { if !l.contains(item) { l.append(item) } }
    if ws != "first" && keepInFirst { FolderEdit.editSpaceList(&ui, workspace: "first", field: field, add) }
    FolderEdit.editSpaceList(&ui, workspace: ws, field: field, add)
    return try FolderEdit.write(ui)
}

/// ui.json with team t listed in workspace ws ("first" for the first): a
/// team made there is offered, with nobody in it, only there.
public func joiningTeam(_ t: String, workspace ws: String, in data: Data?) throws -> Data {
    try joiningSpace("teams", t, workspace: ws, keepInFirst: false, in: data)
}

/// ui.json with item renamed in every workspace's list field — a team
/// renamed is still the same workspace's — or, to nil, taken out of all of
/// them. Nothing else changes; a workspace without an id is not given one.
public func changingInSpaces(_ field: String, _ item: String, to new: String?, in data: Data?) throws -> Data {
    var ui = try FolderEdit.read(data)
    func edit(_ space: inout [String: Any]) {
        guard var list = space[field] as? [String], list.contains(item) else { return }
        list.removeAll { $0 == item }
        if let new, !list.contains(new) { list.append(new) }
        if list.isEmpty { space.removeValue(forKey: field) } else { space[field] = list }
    }
    if var first = ui["first_space"] as? [String: Any] {
        edit(&first)
        ui["first_space"] = first
    }
    if var spaces = ui["spaces"] as? [[String: Any]] {
        for i in spaces.indices { edit(&spaces[i]) }
        ui["spaces"] = spaces
    }
    return try FolderEdit.write(ui)
}

/// The workspace team t belongs to: the first later one that lists it,
/// else the first (index 0) — a team none made, from before teams were
/// kept per workspace, or made in Settings, is the first's.
public func teamWorkspace(_ t: String, in spaces: [Workspace]) -> Int {
    spaces.indices.dropFirst().first { spaces[$0].teams.contains(t) } ?? 0
}

/// ui.json with team t moved to workspace ws ("first" for the first): out
/// of every workspace's list, then into ws's, unless that is the first,
/// which has every team no other workspace lists.
public func movingTeam(_ t: String, to ws: String, in data: Data?) throws -> Data {
    let out = try changingInSpaces("teams", t, to: nil, in: data)
    return ws == "first" ? out : try joiningTeam(t, workspace: ws, in: out)
}

/// What a workspace is called where it is picked: its name, else its
/// place ("Workspace 2").
public func workspaceTitle(_ ws: Workspace, at i: Int) -> String {
    ws.name.trimmingCharacters(in: .whitespaces).isEmpty ? "Workspace \(i + 1)" : ws.name
}

extension PaneInfo {
    /// The host an ssh session is logged in to: the word after `--`, last
    /// on its command, as conch ssh starts one (the TUI's sshTarget).
    public var sshTarget: String? {
        guard isSSH, let c = command, c.count >= 2, c[c.count - 2] == "--" else { return nil }
        return c.last
    }

    /// The ssh options a session was started with, between ssh and `--`.
    public var sshArgs: [String] {
        guard isSSH, let c = command, let dash = c.lastIndex(of: "--"), dash >= 1 else { return [] }
        return Array(c[1..<dash])
    }
}

/// The saved hosts no running session is logged in to.
public func idleSavedHosts(_ saved: [SavedHost], panes: [PaneInfo]) -> [SavedHost] {
    saved.filter { h in !panes.contains { $0.running && $0.sshTarget == h.host } }
}
