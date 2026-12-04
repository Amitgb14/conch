import AppKit
import ConchKit
import SwiftUI

/// The keyboard's place in the Activity popover: the chip it shows and the
/// row it is on. A class, so the key monitor and the view share it.
@MainActor
final class ActivityKeys: ObservableObject {
    @Published var filter: ActivityFilter = .all
    @Published var selection: String?
    var monitor: Any?
}

/// Activity: every agent waiting, working or finished and not yet seen, on
/// every machine the window shows — opened from the toolbar's counts or
/// ⇧⌘. A waiting agent is answered here with the Needs you card's own
/// buttons (ChoiceButtons, store.answer); a row opens its pane.
struct ActivityPopover: View {
    @ObservedObject var store: Store
    let close: () -> Void
    @StateObject private var keys = ActivityKeys()

    var body: some View {
        let board = store.activity
        let sel = board.selected(keys.selection, filter: keys.filter)
        VStack(alignment: .leading, spacing: 6) {
            header(board)
            chips(board)
            let sections = board.sections(keys.filter)
            if sections.isEmpty {
                empty
            } else {
                list(sections, selected: sel)
            }
            ForEach(board.away, id: \.id) { AwayRow(store: store, away: $0) }
            if !sections.isEmpty { footer }
        }
        .padding(12).frame(width: 460)
        // The sidebar's colour, as the mock draws it, rather than the
        // system's grey, which read as another app's panel in a dark theme.
        .presentationBackground(Theme.side)
        .environment(\.conchTheme, store.themeLook)
        .onAppear { watchKeys() }
        .onDisappear { unwatchKeys() }
    }

    func header(_ b: ActivityBoard) -> some View {
        HStack(spacing: 8) {
            Text("Activity").font(.ui(size: 13.5, weight: .semibold)).foregroundStyle(Theme.text)
            KeyCap(text: "⇧⌘.")
            Spacer(minLength: 8)
            if b.counts.waiting > 0 {
                Text("⌘. goes to the next waiting").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            }
        }
    }

    func chips(_ b: ActivityBoard) -> some View {
        HStack(spacing: 6) {
            ForEach(ActivityFilter.allCases, id: \.self) { f in
                let on = keys.filter == f
                Button { keys.filter = f } label: {
                    Text(f.chip(b.counts)).font(.ui(size: 12, weight: on ? .semibold : .regular))
                        .foregroundStyle(on ? Theme.text : Theme.text2)
                        .padding(.horizontal, 10).padding(.vertical, 2)
                        .background(Capsule().fill(on ? Theme.accentDeep.opacity(0.75) : .clear))
                        .overlay(Capsule().strokeBorder(on ? Theme.accent.opacity(0.6) : Theme.line2))
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
            }
            Spacer(minLength: 6)
            if store.machines.count > 1 {
                Text("every machine").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            }
        }
        .padding(.bottom, 2)
    }

    @ViewBuilder func list(_ sections: [ActivitySection], selected: String?) -> some View {
        let content = VStack(alignment: .leading, spacing: 6) {
            ForEach(sections, id: \.group) { s in
                heading(s)
                ForEach(s.rows) { r in
                    ActivityRowView(store: store, row: r, selected: r.key == selected, open: { open(r.key) })
                        .id(r.key)
                }
            }
        }
        let n = sections.reduce(0) { $0 + $1.rows.count }
        if n > 6 {
            ScrollViewReader { proxy in
                ScrollView { content }
                    .frame(height: 470)
                    .onChange(of: keys.selection) { _, k in if let k { proxy.scrollTo(k) } }
            }
        } else {
            content
        }
    }

    func heading(_ s: ActivitySection) -> some View {
        HStack(spacing: 8) {
            Text(s.group.title).font(.ui(size: 11, weight: .semibold)).tracking(0.5).foregroundStyle(color(s.group))
            Text("\(s.rows.count)").font(.ui(size: 11, weight: .medium)).foregroundStyle(Theme.muted)
            Spacer(minLength: 4)
            if s.group == .done {
                Button("Mark All Seen") { store.markSeen(s.rows.map(\.key)) }
                    .buttonStyle(.plain).font(.ui(size: 11, weight: .medium)).foregroundStyle(Theme.accent)
                    .help("Take every finished agent as seen without opening it")
            } else if s.group == .unknown {
                Text("an older server").font(.ui(size: 11)).foregroundStyle(Theme.muted)
            }
        }
        .padding(.horizontal, 2).padding(.top, 8).padding(.bottom, 2)
    }

    @MainActor func color(_ g: ActivityGroup) -> Color {
        switch g {
        case .waiting: return Theme.warn
        case .working: return Theme.work
        case .done: return Theme.ok
        case .unknown: return Theme.muted
        }
    }

    var empty: some View {
        VStack(spacing: 6) {
            Text("✓").font(.ui(size: 22)).foregroundStyle(Theme.ok)
            Text(emptyTitle).font(.ui(size: 13, weight: .semibold)).foregroundStyle(Theme.text)
            Text(emptyLine).font(.ui(size: 12)).foregroundStyle(Theme.muted).multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity).padding(.top, 26).padding(.bottom, 20)
    }

    var emptyTitle: String {
        switch keys.filter {
        case .all: return "Nothing needs you"
        case .waiting: return "Nobody is waiting"
        case .working: return "Nothing is working"
        case .done: return "Nothing finished unseen"
        }
    }

    var emptyLine: String {
        switch keys.filter {
        case .all: return "No agent is waiting, working or finished and unseen."
        case .waiting: return "No agent is waiting for you."
        case .working: return "No agent is working."
        case .done: return "Every agent that finished has been seen."
        }
    }

    var footer: some View {
        VStack(spacing: 6) {
            Rectangle().fill(Theme.line).frame(height: 1)
            HStack(spacing: 14) {
                Text("↑↓ move")
                Text("↩ open")
                Text("1–3 answer")
                Text("⌫ mark seen")
                Spacer(minLength: 4)
                Text("esc close")
            }
            .font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
        }
        .padding(.top, 4)
    }

    func open(_ k: String) {
        store.open(k)
        close()
    }

    // MARK: keys

    /// ↑↓ ↩ 1–9 ⌫ esc while the popover is up, wherever AppKit sends them:
    /// the popover holds nothing that takes the keyboard of its own.
    func watchKeys() {
        unwatchKeys()
        let keys = self.keys
        keys.monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak store] e in
            // ⌘, ⌃ and ⌥ keys stay the menus', ⇧⌘. among them.
            guard e.modifierFlags.intersection([.command, .control, .option]).isEmpty else { return e }
            let taken = MainActor.assumeIsolated { () -> Bool in
                guard let store, store.activityOpen else { return false }
                return ActivityPopover.key(e, store: store, keys: keys, close: close)
            }
            return taken ? nil : e
        }
    }

    func unwatchKeys() {
        if let m = keys.monitor { NSEvent.removeMonitor(m) }
        keys.monitor = nil
    }

    static func key(_ e: NSEvent, store: Store, keys: ActivityKeys, close: () -> Void) -> Bool {
        let board = store.activity
        let sel = board.selected(keys.selection, filter: keys.filter)
        switch e.keyCode {
        case 125: keys.selection = board.move(from: sel, by: 1, filter: keys.filter); return true // ↓
        case 126: keys.selection = board.move(from: sel, by: -1, filter: keys.filter); return true // ↑
        case 36, 76: // ↩
            guard let k = sel else { return true }
            store.open(k)
            close()
            return true
        case 51, 117: // ⌫, ⌦: a finished agent seen
            guard let k = sel, let r = board.rows.first(where: { $0.key == k }), r.group == .done else {
                NSSound.beep()
                return true
            }
            // The keyboard goes on to the next row, or back at the last.
            let next = board.move(from: k, by: 1, filter: keys.filter)
            keys.selection = next != k ? next : board.move(from: k, by: -1, filter: keys.filter).flatMap { $0 == k ? nil : $0 }
            store.markSeen([k])
            return true
        case 53: close(); return true // esc
        default: break
        }
        guard let ch = e.charactersIgnoringModifiers, let n = Int(ch), (1...9).contains(n) else { return false }
        guard let k = sel, let q = store.questions[k], let c = activityChoice(q, number: n) else {
            NSSound.beep()
            return true
        }
        store.answer(k, q, c)
        return true
    }
}

/// A key as the popover's header names its shortcut.
struct KeyCap: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let text: String
    var body: some View {
        let _ = look
        return Text(text).font(.ui(size: 10.5, weight: .medium)).foregroundStyle(Theme.text2)
            .padding(.horizontal, 4)
            .overlay(RoundedRectangle(cornerRadius: 4).stroke(Theme.line2))
    }
}

/// One agent on the list: its mark, name and place, what it is doing and
/// for how long; a waiting one's question and answers under it.
struct ActivityRowView: View {
    @ObservedObject var store: Store
    let row: ActivityRow
    let selected: Bool
    let open: () -> Void
    @State private var hovering = false

    var body: some View {
        let p = row.pane
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 8) {
                Mark(agent: p.agent?.name)
                Text(p.displayName).font(.ui(size: 13, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                Text(row.place).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1).truncationMode(.middle)
                Spacer(minLength: 6)
                if let pr = row.progress {
                    ProgressBar(value: pr).frame(width: 60, height: 5).help("\(pr)%")
                }
                // Ticks while it is on screen, so "40s" keeps counting.
                TimelineView(.periodic(from: .now, by: 1)) { ctx in
                    Text(row.detail(now: ctx.date)).font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
                }
                .fixedSize()
            }
            if !sub.isEmpty {
                Text(sub).font(.ui(size: 11.5, design: .monospaced)).foregroundStyle(Theme.text2).lineLimit(2)
                    .padding(.leading, 24)
            }
            if row.group == .waiting { answers.padding(.leading, 24) }
        }
        .padding(.horizontal, 10).padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: 8).fill(hovering ? Theme.raise : Theme.raise.opacity(0.7)))
        .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(edge, lineWidth: selected ? 1.5 : 1))
        .contentShape(RoundedRectangle(cornerRadius: 8))
        .onHover { hovering = $0 }
        .onTapGesture { open() }
        .accessibilityElement(children: .contain)
        .accessibilityAction { open() }
    }

    var edge: Color {
        if selected { return Theme.accent }
        return row.group == .waiting ? Theme.warn.opacity(0.55) : Theme.line
    }

    /// The line under it: the question, as the Needs you card words it;
    /// else what the agent last said.
    var sub: String {
        let msg = row.pane.agent?.message ?? ""
        guard row.group == .waiting else { return row.group == .unknown ? "" : msg }
        let q = store.questions[row.key] ?? store.answered.question(row.key)
        return cardText(q?.text.isEmpty == false ? q!.text : msg, choices: q?.choices ?? [])
    }

    @ViewBuilder var answers: some View {
        HStack(alignment: .top, spacing: 6) {
            if let q = store.questions[row.key], !q.choices.isEmpty {
                ChoiceButtons(store: store, pane: row.key, question: q)
            } else if store.answered.answering(row.key) {
                Text("Sending your answer…").font(.ui(size: 11.5)).foregroundStyle(Theme.muted)
            }
            Spacer(minLength: 6)
            Button { open() } label: {
                Text("Open ↗").font(.ui(size: 11.5, weight: .medium)).foregroundStyle(Theme.accent)
            }
            .buttonStyle(.plain).help("Open the agent to answer it there")
        }
    }
}

/// A working agent's reported progress.
struct ProgressBar: View {
    /// Read so this is drawn again when the theme changes (ThemeLook).
    @Environment(\.conchTheme) private var look
    let value: Int
    var body: some View {
        let _ = look
        return GeometryReader { g in
            ZStack(alignment: .leading) {
                Capsule().fill(Theme.line)
                Capsule().fill(Theme.work).frame(width: g.size.width * CGFloat(value) / 100)
            }
        }
    }
}

/// A machine that cannot be reached: when it last answered, that its
/// agents keep running, and Reconnect.
struct AwayRow: View {
    @ObservedObject var store: Store
    let away: ActivityAway

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 8) {
                Circle().fill(Theme.err).frame(width: 7, height: 7)
                Text(away.label).font(.ui(size: 13, weight: .semibold)).foregroundStyle(Theme.text).lineLimit(1)
                TimelineView(.periodic(from: .now, by: 30)) { ctx in
                    Text(away.headline(now: ctx.date)).font(.ui(size: 11.5)).foregroundStyle(Theme.err.opacity(0.85)).lineLimit(1)
                }
                Spacer(minLength: 6)
                Button { store.reconnect(away.id) } label: {
                    Text("Reconnect").font(.ui(size: 11.5)).foregroundStyle(Theme.text)
                        .padding(.horizontal, 10).padding(.vertical, 2)
                        .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Theme.err.opacity(0.5)))
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain).help("Try to reach \(away.label) again now")
            }
            Text(away.detail).font(.ui(size: 11.5)).foregroundStyle(Theme.text2).padding(.leading, 15)
        }
        .padding(.horizontal, 10).padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.err.opacity(0.1)))
        .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Theme.err.opacity(0.4)))
    }
}
