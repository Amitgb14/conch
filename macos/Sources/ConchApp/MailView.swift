import AppKit
import ConchKit
import SwiftUI

// A project's mail, in a tab of its own (Mail+Store.swift): what its
// agents sent each other and what the person sent them, each saying what
// it waits for. A held message can be typed in now or cancelled; any open
// one answered; and the person sends their own, held until the agent is
// free. As drawn in the mock (artboard 1, the Mail panel).

struct MailView: View {
    @Environment(\.conchTheme) private var look
    @ObservedObject var store: Store
    let key: String
    @State private var picked: String?
    @State private var reply = ""
    @State private var draft = ""
    @State private var to = ""
    @State private var busy = false

    var place: (machine: String, project: String) { parseMailKey(key) ?? ("local", "") }

    var body: some View {
        let _ = look
        let (m, pid) = place
        let panes = store.mailPanes(m, pid)
        let list = store.mailBook.forProject(m, panes: Set(panes.map(\.id)))
        let sel = list.first { $0.id == picked } ?? list.first
        VStack(spacing: 0) {
            header(list)
            Rectangle().fill(Theme.line).frame(height: 1)
            if let why = store.mailBook.unsupported[m] {
                note("circle-alert", why, tone: Theme.warn)
            } else if list.isEmpty {
                note("mail", "No mail in this project yet. Agents mail each other with conch mail send; you can send one below.", tone: Theme.muted)
            } else {
                ScrollView {
                    LazyVStack(spacing: 2) {
                        ForEach(list) { row($0, on: $0.id == sel?.id) }
                    }
                    .padding(6)
                }
                .frame(maxHeight: 260)
                if let sel {
                    Rectangle().fill(Theme.line).frame(height: 1).padding(.horizontal, 12)
                    ScrollView { detail(sel, machine: m) }
                }
            }
            Spacer(minLength: 0)
            composer(m, recipients: mailRecipients(panes))
        }
        .background(Theme.window)
        .clipShape(RoundedRectangle(cornerRadius: 9))
        .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
        .onChange(of: sel?.id) { _ in reply = "" }
    }

    func header(_ list: [Mail]) -> some View {
        let (m, pid) = place
        let name = store.snapshots[m]?.project(pid)?.name ?? pid
        let held = list.filter(\.isHeld).count
        return HStack(spacing: 10) {
            LucideIcon("mail", color: Theme.accent, size: 14)
            Text("Mail").font(.ui(size: 13, weight: .semibold))
            Text(name).font(.ui(size: 12)).foregroundStyle(Theme.text2)
            Spacer()
            Text(held == 0 ? "\(list.count) in all" : "\(held) held · \(list.count) in all")
                .font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            Button { store.loadMail(m) } label: { LucideIcon("refresh-cw", size: 12) }.buttonStyle(.plain).help("Read it again")
        }
        .padding(.horizontal, 12).frame(height: 40)
        .background(Theme.paneHeader)
    }

    func note(_ icon: String, _ text: String, tone: Color) -> some View {
        VStack(spacing: 10) {
            Spacer()
            LucideIcon(icon, color: tone, size: 20)
            Text(text).font(.ui(size: 12.5)).foregroundStyle(Theme.text2).multilineTextAlignment(.center)
            Spacer()
        }
        .padding(24).frame(maxWidth: .infinity)
    }

    func chipColors(_ t: MailChip.Tone) -> (Color, Color) {
        switch t {
        case .held: return (Theme.warn.opacity(0.18), Theme.warn)
        case .open: return (Theme.work.opacity(0.16), Theme.work)
        case .done: return (Theme.ok.opacity(0.16), Theme.ok)
        case .quiet: return (Theme.raise, Theme.text2)
        case .bad: return (Theme.err.opacity(0.14), Theme.err)
        }
    }

    func chip(_ m: Mail) -> some View {
        let c = mailChip(m)
        let (bg, fg) = chipColors(c.tone)
        return Text(c.text).font(.ui(size: 11, weight: .semibold)).foregroundStyle(fg)
            .padding(.horizontal, 7).padding(.vertical, 1)
            .background(Capsule().fill(bg))
            .fixedSize()
    }

    func row(_ m: Mail, on: Bool) -> some View {
        Button { picked = m.id } label: {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(m.id).font(.ui(size: 11, design: .monospaced)).foregroundStyle(Theme.muted)
                    Text(shortLabel(m.fromLabel)).font(.ui(size: 12, weight: .semibold)).lineLimit(1)
                    Text("→").foregroundStyle(Theme.muted)
                    Text(m.to).font(.ui(size: 12, weight: .semibold)).lineLimit(1)
                    Spacer(minLength: 6)
                    chip(m)
                }
                Text(m.text.split(whereSeparator: \.isNewline).joined(separator: " "))
                    .font(.ui(size: 12)).foregroundStyle(Theme.text2).lineLimit(1).truncationMode(.tail)
            }
            .padding(.horizontal, 8).padding(.vertical, 7)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 6).fill(on ? Theme.accentDeep.opacity(0.35) : .clear))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(m.id) from \(m.fromLabel) to \(m.to), \(mailChip(m).text)")
    }

    /// "api" of "api (codex · task api, p7)": the row has little room.
    func shortLabel(_ s: String) -> String {
        guard let i = s.firstIndex(of: " "), s.hasSuffix(")") else { return s }
        return String(s[..<i])
    }

    func detail(_ m: Mail, machine: String) -> some View {
        let acts = mailActions(m)
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Text(m.id).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.muted)
                Text("\(m.fromLabel) → \(m.to)").font(.ui(size: 12.5, weight: .semibold)).lineLimit(2)
            }
            Text(m.text).font(.ui(size: 12.5)).textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 10).padding(.vertical, 8)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.well))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.line2))
            ForEach(Array(mailSteps(m).enumerated()), id: \.offset) { _, s in
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Circle().fill(stepColor(s.tone)).frame(width: 7, height: 7)
                    Text(s.at.map { $0.formatted(date: .omitted, time: .standard) } ?? "")
                        .font(.ui(size: 11, design: .monospaced)).foregroundStyle(Theme.muted)
                        .lineLimit(1).fixedSize().frame(minWidth: 84, alignment: .leading)
                    Text(s.text).font(.ui(size: 12)).foregroundStyle(Theme.text2).fixedSize(horizontal: false, vertical: true)
                }
            }
            ForEach(Array((m.replies ?? []).enumerated()), id: \.offset) { _, r in
                VStack(alignment: .leading, spacing: 3) {
                    Text(r.heading).font(.ui(size: 11.5, weight: .semibold)).foregroundStyle(Theme.ok)
                    Text(r.text).font(r.screen == true ? .ui(size: 11.5, design: .monospaced) : .ui(size: 12.5)).textSelection(.enabled)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 10).padding(.vertical, 8)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.ok.opacity(0.1)))
            }
            if acts.deliverNow || acts.cancel {
                HStack(spacing: 8) {
                    if acts.deliverNow {
                        Button("Deliver Now") { act { await store.deliverMailNow(machine, m.id) } }
                            .buttonStyle(.borderedProminent).controlSize(.small)
                            .help("Type it in while the agent works, as you would. Never over a question it is asking.")
                    }
                    if acts.cancel {
                        Button("Cancel") { act { await store.cancelMail(machine, m.id) } }.controlSize(.small)
                    }
                }
                .disabled(busy)
            }
            if acts.reply {
                HStack(spacing: 6) {
                    TextField(m.toPerson ? "Reply" : "Reply as you", text: $reply)
                        .textFieldStyle(.roundedBorder).font(.ui(size: 12.5))
                        .onSubmit { sendReply(machine, m.id) }
                    Button("Reply") { sendReply(machine, m.id) }.controlSize(.small)
                        .disabled(busy || reply.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        }
        .padding(.horizontal, 14).padding(.vertical, 12)
    }

    func stepColor(_ t: MailStep.Tone) -> Color {
        switch t {
        case .quiet: return Theme.muted
        case .held: return Theme.warn
        case .open: return Theme.work
        case .done: return Theme.ok
        case .bad: return Theme.err
        }
    }

    func composer(_ machine: String, recipients: [MailRecipient]) -> some View {
        let target = recipients.first { $0.id == to }?.id ?? recipients.first?.id ?? ""
        return VStack(alignment: .leading, spacing: 6) {
            Rectangle().fill(Theme.line).frame(height: 1)
            HStack(spacing: 6) {
                Picker("To", selection: Binding(get: { target }, set: { to = $0 })) {
                    ForEach(recipients) { Text($0.label).tag($0.id) }
                }
                .labelsHidden().frame(maxWidth: 170).disabled(recipients.isEmpty)
                TextField(recipients.isEmpty ? "No agent running in this project" : "Message, sent when it is free", text: $draft)
                    .textFieldStyle(.roundedBorder).font(.ui(size: 12.5))
                    .onSubmit { send(machine, to: target) }
                    .disabled(recipients.isEmpty)
                Button("Send") { send(machine, to: target) }.controlSize(.small)
                    .disabled(busy || target.isEmpty || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            .padding(.horizontal, 10).padding(.bottom, 8)
        }
    }

    func act(_ f: @escaping () async -> Void) {
        busy = true
        Task {
            await f()
            busy = false
        }
    }

    func sendReply(_ machine: String, _ id: String) {
        let text = reply
        guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        act { if await store.replyMail(machine, id, text) { reply = "" } }
    }

    func send(_ machine: String, to target: String) {
        let text = draft
        guard !target.isEmpty, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        act {
            if await store.sendMail(machine, to: target, text) {
                draft = ""
            }
        }
    }
}

/// An agent's held mail on its row: how many messages wait for its turn
/// to end. A click opens its project's Mail tab.
struct MailCount: View {
    @ObservedObject var store: Store
    let pane: String
    var dim: Color

    var body: some View {
        let (m, id) = unkey(pane)
        let n = store.mailBook.held(m, pane: id)
        if n > 0 {
            HStack(spacing: 3) {
                LucideIcon("mail", color: dim, size: 10).frame(width: 10)
                Text("\(n)").font(.tree(size: 10.5)).foregroundStyle(dim)
            }
            .padding(.horizontal, 4).padding(.vertical, 1)
            .background(RoundedRectangle(cornerRadius: 4).fill(Theme.raise))
            .fixedSize()
            .help(n == 1 ? "1 message waits for its turn to end" : "\(n) messages wait for its turn to end")
            .accessibilityLabel(n == 1 ? "1 message held" : "\(n) messages held")
            .onTapGesture {
                if let pid = store.pane(pane)?.projectID { store.openMail(machine: m, project: pid) }
            }
        }
    }
}
