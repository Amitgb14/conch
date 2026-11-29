import ConchKit
import SwiftUI

// config.toml's tables in Settings: an array of tables ([[actions]],
// [[permissions]]) as a list of cards — each headed by what it does in a
// few words, opened to its own fields, moved up or down (the first
// permission rule that matches decides) and removed — and tables keyed by
// name ([sandbox.daytona]) as a card each, added from the names conch
// knows or typed. Every change is the form's, saved with the rest.

/// An array of tables, as cards.
struct TableList: View {
    @ObservedObject var model: SettingsModel
    let section: SettingsSection
    let field: SettingsField
    @State private var open: Set<Int> = []
    @Environment(\.conchTheme) private var theme

    var rows: [[String: JSONValue]] { model.form?.rows(section, field) ?? [] }
    /// The order matters only for rules: the first that matches decides.
    var ordered: Bool { field.key == "permissions" }
    var noun: String { field.key == "permissions" ? "rule" : field.key == "actions" ? "action" : field.key == "teams" ? "team" : "entry" }
    var nouns: String { noun == "entry" ? "entries" : noun + "s" }

    var body: some View {
        let _ = theme
        let rs = rows
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Text(field.label.uppercased()).font(.ui(size: 11, weight: .semibold)).tracking(0.6).foregroundStyle(Theme.text2)
                Text("\(rs.count + (field.key == "teams" ? handTeams(rs).count : 0))").font(.ui(size: 11, weight: .semibold)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 6).padding(.vertical, 1).background(Capsule().fill(Theme.well))
                Spacer()
                Button {
                    withAnimation(.easeOut(duration: 0.15)) {
                        if let i = model.form?.addRow(section, field) { open.insert(i) }
                    }
                } label: {
                    Label("Add \(noun)", systemImage: "plus").font(.ui(size: 12, weight: .medium))
                }
                .buttonStyle(.plain).foregroundStyle(Theme.accent)
            }
            if ordered && rs.count > 1 {
                Text("Checked from the top: the first rule that matches answers.").font(.ui(size: 12)).foregroundStyle(Theme.muted)
            }
            if rs.isEmpty && (field.key != "teams" || handTeams(rs).isEmpty) {
                VStack(spacing: 6) {
                    Image(systemName: field.key == "permissions" ? "lock.open" : "bolt").font(.system(size: 18)).foregroundStyle(Theme.muted)
                    Text("No \(nouns) yet").font(.ui(size: 13, weight: .medium)).foregroundStyle(Theme.text2)
                    Text(section.description).font(.ui(size: 12)).foregroundStyle(Theme.muted).multilineTextAlignment(.center)
                }
                .frame(maxWidth: .infinity).padding(.vertical, 22)
                .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raise))
                .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line, style: StrokeStyle(lineWidth: 1, dash: [4, 3])))
            }
            ForEach(Array(rs.enumerated()), id: \.offset) { i, row in
                rowCard(i, row, count: rs.count)
            }
            if field.key == "teams" {
                ForEach(handTeams(rs), id: \.self) { name in handTeamCard(name) }
            }
        }
    }

    /// Teams agents were put in from their menu that config.toml does not
    /// list: shown so the page has every team in use.
    func handTeams(_ rs: [[String: JSONValue]]) -> [String] {
        let listed = rs.compactMap { $0["name"]?.string?.trimmingCharacters(in: .whitespaces) }
        return teamsOnlyOnAgents(listed: listed, panes: model.store.teamCandidates.map(\.pane))
    }

    func handTeamCard(_ name: String) -> some View {
        HStack(spacing: 10) {
            RoundedRectangle(cornerRadius: 3).fill(Theme.color(model.store.teamColor(name))).frame(width: 10, height: 10)
            VStack(alignment: .leading, spacing: 1) {
                Text(name).font(.ui(size: 13, weight: .medium)).foregroundStyle(Theme.text).lineLimit(1)
                Text("on its agents only · not in config.toml").font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
            }
            Spacer(minLength: 8)
            TeamAgentMarks(store: model.store, team: name)
            TeamWorkspaceMenu(store: model.store, team: name)
            Button("Give It a Colour and Rules") {
                withAnimation(.easeOut(duration: 0.15)) {
                    guard let i = model.form?.addRow(section, field),
                          let nameField = field.fields?.first(where: { $0.key == "name" }) else { return }
                    model.form?.set(section, nameField, at: .row(table: field.key, index: i), .string(name))
                    open.insert(i)
                }
            }
            .font(.ui(size: 12)).help("Adds it to config.toml with this name; the agents in it stay in it.")
        }
        .padding(.horizontal, 14).padding(.vertical, 10)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raise))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line, style: StrokeStyle(lineWidth: 1, dash: [4, 3])))
    }

    func rowCard(_ i: Int, _ row: [String: JSONValue], count: Int) -> some View {
        let isOpen = open.contains(i)
        return VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                if ordered {
                    Text("\(i + 1)").font(.ui(size: 11, weight: .bold, design: .monospaced)).foregroundStyle(Theme.muted)
                        .frame(width: 20, height: 20).background(Circle().fill(Theme.well))
                }
                Image(systemName: "chevron.right").font(.system(size: 10, weight: .bold)).foregroundStyle(Theme.muted)
                    .rotationEffect(.degrees(isOpen ? 90 : 0))
                if field.key == "permissions" {
                    let deny = row["action"]?.string == "deny"
                    Text(deny ? "deny" : "allow").font(.ui(size: 10.5, weight: .semibold)).foregroundStyle(deny ? Theme.err : Theme.ok)
                        .padding(.horizontal, 6).padding(.vertical, 1)
                        .overlay(Capsule().stroke((deny ? Theme.err : Theme.ok).opacity(0.5)))
                }
                VStack(alignment: .leading, spacing: 1) {
                    Text(title(row)).font(.ui(size: 13, weight: .medium, design: field.key == "permissions" ? .monospaced : .default))
                        .foregroundStyle(Theme.text).lineLimit(1)
                    let d = settingsRowDetail(field.key, row)
                    if !d.isEmpty { Text(d).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1) }
                }
                Spacer(minLength: 8)
                if field.key == "teams", let name = row["name"]?.string, !name.isEmpty {
                    TeamAgentMarks(store: model.store, team: name)
                    TeamWorkspaceMenu(store: model.store, team: name)
                }
                if ordered {
                    iconButton("arrow.up", "Move up", disabled: i == 0) { model.form?.moveRow(section, field, at: i, by: -1); swap(i, i - 1) }
                    iconButton("arrow.down", "Move down", disabled: i == count - 1) { model.form?.moveRow(section, field, at: i, by: 1); swap(i, i + 1) }
                }
                iconButton("trash", "Remove") { model.form?.removeRow(section, field, at: i); removed(i) }
            }
            .padding(.horizontal, 14).padding(.vertical, 10)
            .contentShape(Rectangle())
            .onTapGesture { withAnimation(.easeOut(duration: 0.15)) { if isOpen { open.remove(i) } else { open.insert(i) } } }
            if isOpen {
                ForEach(field.fields ?? [], id: \.key) { sub in
                    FieldRow(model: model, section: section, field: sub, place: .row(table: field.key, index: i))
                }
            }
        }
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raise))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(isOpen ? Theme.line2 : Theme.line, lineWidth: 1))
    }

    /// The heading of a row: the words for it, its command for an action
    /// without a name.
    func title(_ row: [String: JSONValue]) -> String {
        let t = settingsRowTitle(field.key, row)
        return field.key == "permissions" ? String(t.drop(while: { $0 != " " }).dropFirst()) : t
    }

    func iconButton(_ name: String, _ help: String, disabled: Bool = false, _ act: @escaping () -> Void) -> some View {
        Button { withAnimation(.easeOut(duration: 0.15)) { act() } } label: {
            Image(systemName: name).font(.system(size: 11, weight: .medium)).frame(width: 24, height: 24).contentShape(Rectangle())
        }
        .buttonStyle(.plain).foregroundStyle(disabled ? Theme.muted.opacity(0.4) : Theme.text2).disabled(disabled).help(help)
    }

    /// Keeps a row open as it moves.
    func swap(_ a: Int, _ b: Int) {
        let ao = open.contains(a), bo = open.contains(b)
        open.remove(a); open.remove(b)
        if ao { open.insert(b) }
        if bo { open.insert(a) }
    }

    /// The rows after one removed move up, and stay as open as they were.
    func removed(_ i: Int) {
        open = Set(open.compactMap { $0 == i ? nil : $0 > i ? $0 - 1 : $0 })
    }
}

/// Tables keyed by name, as cards: a sandbox provider each.
struct KeyedList: View {
    @ObservedObject var model: SettingsModel
    let section: SettingsSection
    let field: SettingsField
    @State private var open: Set<String> = []
    @State private var naming = false
    @State private var name = ""
    @Environment(\.conchTheme) private var theme

    var names: [String] { model.form?.entries(section, field) ?? [] }

    var body: some View {
        let _ = theme
        let ns = names
        let offer = entrySuggestions(field, have: ns)
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Text(field.label.uppercased()).font(.ui(size: 11, weight: .semibold)).tracking(0.6).foregroundStyle(Theme.text2)
                Text("\(ns.count)").font(.ui(size: 11, weight: .semibold)).foregroundStyle(Theme.muted)
                    .padding(.horizontal, 6).padding(.vertical, 1).background(Capsule().fill(Theme.well))
                Spacer()
                Menu {
                    ForEach(offer, id: \.self) { n in Button(n) { add(n) } }
                    if !offer.isEmpty { Divider() }
                    Button("Another, by Name…") { naming = true }
                } label: {
                    Label("Add \((field.keyLabel ?? "entry").lowercased())", systemImage: "plus").font(.ui(size: 12, weight: .medium))
                }
                .menuStyle(.borderlessButton).fixedSize().foregroundStyle(Theme.accent)
            }
            if naming {
                HStack(spacing: 8) {
                    TextField(field.keyLabel ?? "Name", text: $name).textFieldStyle(.plain).font(.ui(size: 12.5))
                        .padding(.horizontal, 10).frame(width: 220, height: 30)
                        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.well))
                        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.accent))
                        .onSubmit { add(name) }
                    Button("Add") { add(name) }.disabled(name.trimmingCharacters(in: .whitespaces).isEmpty || ns.contains(name.trimmingCharacters(in: .whitespaces)))
                    Button("Cancel") { naming = false; name = "" }.buttonStyle(.plain).foregroundStyle(Theme.text2)
                }
                .font(.ui(size: 12))
            }
            if ns.isEmpty && !naming {
                VStack(spacing: 6) {
                    Image(systemName: "shippingbox").font(.system(size: 18)).foregroundStyle(Theme.muted)
                    Text("No \((field.keyLabel ?? "entrie").lowercased())s set up").font(.ui(size: 13, weight: .medium)).foregroundStyle(Theme.text2)
                    if !offer.isEmpty {
                        Text("conch knows " + offer.joined(separator: ", ") + ".").font(.ui(size: 12)).foregroundStyle(Theme.muted)
                    }
                }
                .frame(maxWidth: .infinity).padding(.vertical, 22)
                .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raise))
                .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line, style: StrokeStyle(lineWidth: 1, dash: [4, 3])))
            }
            ForEach(ns, id: \.self) { n in card(n) }
        }
        .onReceive(model.$openEntry) { n in
            // names, not ns: the entry was added a moment ago, after this
            // list last drew.
            guard let n, names.contains(n) else { return }
            withAnimation(.easeOut(duration: 0.15)) { _ = open.insert(n) }
            model.openEntry = nil
        }
    }

    func add(_ n: String) {
        let t = n.trimmingCharacters(in: .whitespaces)
        withAnimation(.easeOut(duration: 0.15)) {
            if model.form?.addEntry(section, field, t) == true { open.insert(t) }
        }
        naming = false
        name = ""
    }

    /// An entry's fields. A sandbox provider's are what its file declares
    /// — a region, an image, a size — with its choices offered, beside
    /// conch's own; every field until the file has been read.
    func entryFields(_ n: String) -> [SettingsField] {
        let all = field.fields ?? []
        guard section.key == "sandbox", let info = model.sandboxSettings[n] else { return all }
        return all.compactMap { sub in
            var value: String?
            if case .string(let v)? = model.form?.value(section, sub, at: .entry(table: field.key, name: n)) { value = v }
            guard info.shows(sub.key, value: value) else { return nil }
            var f = sub
            if let s = info.suggestions(sub.key) { f.suggest = s }
            return f
        }
    }

    func card(_ n: String) -> some View {
        let isOpen = open.contains(n)
        let known = (field.suggest ?? []).contains(n)
        return VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                Image(systemName: "chevron.right").font(.system(size: 10, weight: .bold)).foregroundStyle(Theme.muted)
                    .rotationEffect(.degrees(isOpen ? 90 : 0))
                Image(systemName: "shippingbox").font(.system(size: 12)).foregroundStyle(Theme.accent)
                Text(n).font(.ui(size: 13, weight: .medium)).foregroundStyle(Theme.text)
                if !known {
                    Text("not a provider this conch knows").font(.ui(size: 10.5)).foregroundStyle(Theme.warn)
                        .padding(.horizontal, 6).padding(.vertical, 1).overlay(Capsule().stroke(Theme.warn.opacity(0.5)))
                }
                Spacer()
                Button { withAnimation(.easeOut(duration: 0.15)) { model.form?.removeEntry(section, field, n); open.remove(n) } } label: {
                    Image(systemName: "trash").font(.system(size: 11, weight: .medium)).frame(width: 24, height: 24).contentShape(Rectangle())
                }
                .buttonStyle(.plain).foregroundStyle(Theme.text2).help("Remove")
            }
            .padding(.horizontal, 14).padding(.vertical, 10)
            .contentShape(Rectangle())
            .onTapGesture { withAnimation(.easeOut(duration: 0.15)) { if isOpen { open.remove(n) } else { open.insert(n) } } }
            if isOpen {
                ForEach(entryFields(n), id: \.key) { sub in
                    FieldRow(model: model, section: section, field: sub, place: .entry(table: field.key, name: n))
                }
            }
        }
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raise))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(isOpen ? Theme.line2 : Theme.line, lineWidth: 1))
    }
}

/// A team's agents as their marks, one per kind with how many, not
/// their names: a spinner round a mark while any of that kind works.
/// Which workspace a team is: teams are config.toml's, for every
/// workspace, and this one Settings page lists them all — so each says
/// which workspace it is offered in, and moves to another from here.
/// Nothing while there is one workspace.
struct TeamWorkspaceMenu: View {
    @ObservedObject var store: Store
    let team: String

    var body: some View {
        let spaces = store.workspaces
        if spaces.count > 1 {
            let at = teamWorkspace(team, in: spaces)
            Menu {
                ForEach(Array(spaces.enumerated()), id: \.offset) { i, ws in
                    Button((i == at ? "✓ " : "") + workspaceTitle(ws, at: i)) { store.moveTeam(team, to: i) }
                }
            } label: {
                Text(workspaceTitle(spaces[at], at: at)).font(.ui(size: 11.5)).foregroundStyle(Theme.text2)
            }
            .menuStyle(.borderlessButton).fixedSize()
            .help("The workspace this team is offered in; pick another to move it")
        }
    }
}

struct TeamAgentMarks: View {
    @ObservedObject var store: Store
    let team: String

    var body: some View {
        let panes = teamMembers(team, teams: store.teams, panes: store.teamCandidates).compactMap { store.pane($0) }
        let counts = teamAgentCounts(panes)
        HStack(spacing: 10) {
            ForEach(counts, id: \.agent) { c in
                HStack(spacing: 4) {
                    Mark(agent: c.agent)
                        .frame(width: 14, height: 14)
                        .frame(width: 20, height: 20)
                        .overlay { if c.working > 0 { TeamSpinner() } }
                    Text(c.working > 0 ? "\(c.count) · \(c.working) working" : "\(c.count)")
                        .font(.ui(size: 12, weight: .medium)).foregroundStyle(c.working > 0 ? Theme.work : Theme.text2)
                        .monospacedDigit()
                }
                .help("\(c.count) \(c.agent) open" + (c.working > 0 ? ", \(c.working) working" : ""))
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(counts.map { "\($0.count) \($0.agent)" + ($0.working > 0 ? ", \($0.working) working" : "") }.joined(separator: "; "))
    }
}

/// A ring turning round an agent's mark while it works.
struct TeamSpinner: View {
    @Environment(\.conchTheme) private var look

    var body: some View {
        let _ = look
        return TimelineView(.animation) { ctx in
            Circle().trim(from: 0, to: 0.7)
                .stroke(Theme.work, style: StrokeStyle(lineWidth: 1.6, lineCap: .round))
                .rotationEffect(.degrees(ctx.date.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: 0.9) / 0.9 * 360))
        }
    }
}
