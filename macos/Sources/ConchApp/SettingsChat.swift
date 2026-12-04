import ConchKit
import SwiftUI

/// Settings → Agents › Chat, as board 21 of the Agent Chat canvas draws
/// it: how a chat reads, what a new one starts with, what happens while it
/// works, and checkpoints and switching. Open new sessions as is [agents]'
/// and Switching Agents the app's own, drawn here because this is where a
/// chat is set up. Full access asks first (board 22).
struct ChatSettingsPage: View {
    @ObservedObject var model: SettingsModel
    let section: SettingsSection
    /// [agents], for Open new sessions as.
    let agents: SettingsSection?
    @State private var askingFull = false
    @Environment(\.conchTheme) private var theme

    func field(_ key: String) -> SettingsField? { section.fields.first { $0.key == key } }
    func row(_ key: String, first: Bool = false) -> some View {
        Group { if let f = field(key) { FieldRow(model: model, section: section, field: f, first: first) } }
    }

    var permission: String { field("permission").flatMap { model.form?.value(section, $0)?.string } ?? "" }

    var body: some View {
        let _ = theme
        VStack(alignment: .leading, spacing: 16) {
            SettingsCard(title: "Text") {
                if let f = field("style") { ChatStyleCards(model: model, section: section, field: f) }
                row("text_size")
                row("width")
            }
            if let a = agents, let f = a.fields.first(where: { $0.key == "opens_as" }) {
                OpensAsCard(model: model, section: a, field: f)
            }
            SettingsCard(title: "New Chats") {
                if let f = field("permission") { modeRow(f) }
                if permission == "full" {
                    fullNote
                    row("full_agents")
                }
            }
            // MapList is a card of its own, with its own title and help.
            if let f = field("models") { MapList(model: model, section: section, field: f, offer: chatAgents) }
            SettingsCard(title: "While It Works") {
                row("follow_up", first: true)
                row("queue_max")
                row("thinking")
            }
            SettingsCard(title: "Checkpoints") {
                row("no_checkpoints", first: true)
            }
            SwitchAnimationCard()
        }
        // Open new sessions as and Model's offer need this Mac's agents,
        // which only the Agents page asked for.
        .onAppear { if model.store.agentStatus["local"] == nil { model.store.checkAgents(on: "local") } }
        .sheet(isPresented: $askingFull) { FullAccessSheet(cancel: { askingFull = false }, confirm: {
            askingFull = false
            if let f = field("permission") { model.form?.set(section, f, .string("full")) }
        }) }
    }

    /// Default mode, as segments; Full access asks first.
    func modeRow(_ f: SettingsField) -> some View {
        let saved = model.form.map { SettingsForm($0.payload).value(section, f)?.string ?? "" } ?? ""
        return SettingsRow(label: f.label, help: f.help, changed: permission != saved, first: true) {
            Segments(options: (f.options ?? []).map { o in
                SettingsOption(value: o.value, label: o.value == "" ? "Ask" : o.value == "full" ? "⚠ Full access" : o.label)
            }, value: Binding(get: { permission }, set: { v in
                if v == "full" && permission != "full" {
                    askingFull = true
                } else {
                    model.form?.set(section, f, v.isEmpty ? nil : .string(v))
                }
            }))
        }
    }

    /// Board 22's line under Full access, in board 23's quieter red.
    var fullNote: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text("New chats bypass every permission").font(.ui(size: 13)).foregroundStyle(Theme.full)
            Text("Commands, edits, deletes and pushes run without asking. Claude Code starts with bypass permissions, Codex with no approvals and no sandbox; an ACP agent takes its own \u{201C}allow everything\u{201D} mode. Your Permission Rules still answer first.")
                .font(.ui(size: 12)).foregroundStyle(Theme.full.opacity(0.85))
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 16).padding(.vertical, 10)
        .background(Theme.fullTint)
        .overlay(alignment: .top) { Rectangle().fill(Theme.line).frame(height: 1) }
    }

    /// The agents on this Mac that can be a chat, for Model's list.
    var chatAgents: [(key: String, label: String)] {
        let store = model.store
        return (store.agentStatus["local"] ?? store.agents["local"] ?? [])
            .filter { $0.installed && !($0.chat ?? "").isEmpty }
            .map { (key: $0.name, label: $0.title) }
    }
}

/// The three text styles, each drawn in its own faces (board 18's pairs).
struct ChatStyleCards: View {
    @ObservedObject var model: SettingsModel
    let section: SettingsSection
    let field: SettingsField
    @Environment(\.conchTheme) private var theme

    var current: ChatStyle { ChatStyle(rawValue: model.form?.value(section, field)?.string ?? "") ?? .geist }

    func face(_ name: String, _ size: CGFloat) -> Font {
        Font.families.contains(name) ? .custom(name, fixedSize: size) : .system(size: size, design: name.contains("Mono") ? .monospaced : .default)
    }

    var body: some View {
        let _ = theme
        VStack(alignment: .leading, spacing: 6) {
            Text(field.label).font(.ui(size: 13)).foregroundStyle(Theme.text)
            if let h = field.help { Text(h).font(.ui(size: 12)).foregroundStyle(Theme.muted) }
            HStack(alignment: .top, spacing: 10) {
                ForEach(ChatStyle.allCases, id: \.self) { s in
                    let on = s == current
                    Button {
                        model.form?.set(section, field, s.setting.isEmpty ? nil : .string(s.setting))
                    } label: {
                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 7) {
                                Circle().strokeBorder(on ? Theme.accent : Theme.line2, lineWidth: on ? 4 : 1.5).frame(width: 13, height: 13)
                                Text(s.title).font(.ui(size: 12.5, weight: .semibold)).foregroundStyle(Theme.text)
                            }
                            Text(s.detail).font(.ui(size: 11)).foregroundStyle(Theme.muted).padding(.leading, 20)
                            Text("The retry waits on the real clock, so CI\u{2019}s budget runs out.")
                                .font(face(s.sans, 14)).foregroundStyle(Theme.text).lineSpacing(3)
                                .fixedSize(horizontal: false, vertical: true)
                            HStack(spacing: 6) {
                                Text("BASH").font(face(s.mono, 9.5)).foregroundStyle(.white)
                                    .padding(.horizontal, 5).padding(.vertical, 1).background(RoundedRectangle(cornerRadius: 4).fill(Theme.text))
                                Text("$ go test ./auth").font(face(s.mono, 11.5)).foregroundStyle(Theme.text)
                            }
                            .padding(.horizontal, 8).padding(.vertical, 5)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(RoundedRectangle(cornerRadius: 7).fill(Theme.text.opacity(0.045)))
                        }
                        .padding(12)
                        .frame(maxWidth: .infinity, alignment: .topLeading)
                        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.window))
                        .overlay(RoundedRectangle(cornerRadius: 10).stroke(on ? Theme.accent : Theme.line2, lineWidth: on ? 1.5 : 1))
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
            }
        }
        .padding(.horizontal, 16).padding(.vertical, 12)
    }
}

/// Board 22: choosing Full access as every new chat's mode asks first.
struct FullAccessSheet: View {
    let cancel: () -> Void
    let confirm: () -> Void
    @Environment(\.conchTheme) private var theme

    var body: some View {
        let _ = theme
        return VStack(alignment: .leading, spacing: 10) {
            LucideIcon("shield-alert", color: Theme.full, size: 18)
                .frame(width: 36, height: 36).background(RoundedRectangle(cornerRadius: 9).fill(Theme.fullTint))
            Text("Start Every New Chat with Full Access?").font(.ui(size: 16, weight: .semibold))
            Text("A chat started this way never stops to ask. It can:").font(.ui(size: 13)).foregroundStyle(Theme.text2)
            VStack(alignment: .leading, spacing: 4) {
                ForEach(["run any command in its checkout and beyond it",
                         "change and delete files, commit, push and open pull requests",
                         "reach the network with your keys and tokens"], id: \.self) { l in
                    HStack(alignment: .top, spacing: 8) {
                        Text("✕").foregroundStyle(Theme.full)
                        Text(l).foregroundStyle(Theme.text2)
                    }
                    .font(.ui(size: 12.5))
                }
            }
            .padding(.horizontal, 12).padding(.vertical, 10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raise))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
            Text("Chats already open keep their mode. An agent starting a chat from its own pane still gets Ask. The pill in the box stays tinted so you always see it.")
                .font(.ui(size: 13)).foregroundStyle(Theme.text2).fixedSize(horizontal: false, vertical: true)
            HStack(spacing: 8) {
                Spacer()
                Button("Cancel", action: cancel).keyboardShortcut(.cancelAction)
                Button("Use Full Access", action: confirm)
            }
            .padding(.top, 8)
        }
        .padding(24)
        .frame(width: 470)
    }
}
